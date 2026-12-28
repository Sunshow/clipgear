package history

import (
	"context"
	"encoding/json"
	"log/slog"
	"time"
)

const tombstoneRetentionMs = 7 * 24 * 3600 * 1000

func (s *DefaultService) StartBackgroundWorkers(ctx context.Context) {
	s.bgWg.Add(2)
	go func() {
		defer s.bgWg.Done()
		s.runThumbnailWorker(ctx)
	}()
	go func() {
		defer s.bgWg.Done()
		s.runMaintenanceLoop(ctx)
	}()
}

// Wait 阻塞等待所有后台异步协程（缩略图队列、定期维护、图标提取与溢出任务）安全退出。
func (s *DefaultService) Wait() {
	s.bgWg.Wait()
}

func (s *DefaultService) processThumbJob(ctx context.Context, job thumbJob) {
	if ctx.Err() != nil {
		return
	}
	updated := func() bool {
		s.blobMu.RLock()
		defer s.blobMu.RUnlock()

		if ctx.Err() != nil {
			return false
		}
		thumbPath, err := s.blobs.GenerateThumbnail(job.blobHash, 240)
		if err != nil {
			slog.Warn("generate thumbnail failed", "blob", job.blobHash, "err", err)
			return false
		}
		thumbHash, err := hashFileSHA256(thumbPath)
		if err != nil {
			slog.Warn("hash thumbnail failed", "blob", job.blobHash, "err", err)
			return false
		}
		if ctx.Err() != nil {
			return false
		}
		job.metaMap["thumbReady"] = true
		job.metaMap["thumbHash"] = thumbHash
		metaBytes, _ := json.Marshal(job.metaMap)
		return s.store.UpdateThumbReady(ctx, job.itemID, string(metaBytes)) == nil
	}()
	if updated {
		s.emitChanged("thumb_ready", job.itemID)
	}
}

func (s *DefaultService) runThumbnailWorker(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case job := <-s.thumbCh:
			if ctx.Err() != nil {
				return
			}
			s.processThumbJob(ctx, job)
		}
	}
}

func (s *DefaultService) runMaintenanceLoop(ctx context.Context) {
	initTimer := time.NewTimer(1 * time.Minute)
	defer initTimer.Stop()

	select {
	case <-ctx.Done():
		return
	case <-initTimer.C:
		_ = s.RunMaintenanceNow(ctx)
	}

	ticker := time.NewTicker(6 * time.Hour)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			_ = s.RunMaintenanceNow(ctx)
		}
	}
}

type staleCaptureStagingCleaner interface {
	CleanStaleCaptureStaging(maxAge time.Duration)
}

func (s *DefaultService) RunMaintenanceNow(ctx context.Context) error {
	if cleaner, ok := any(s.clipboard).(staleCaptureStagingCleaner); ok {
		cleaner.CleanStaleCaptureStaging(10 * time.Minute)
	}
	cfg := s.cfgMgr.Get()
	var purgeCommitted bool
	err := func() error {
		s.blobMu.Lock()
		defer s.blobMu.Unlock()

		refs, err := s.store.RunRetentionAndPurge(
			ctx,
			cfg.RetentionDays,
			cfg.MaxItems,
			tombstoneRetentionMs,
			time.Now().UnixMilli(),
		)
		if err != nil {
			return err
		}
		purgeCommitted = true
		if activeFiles, fErr := s.store.ListActiveFileItemIDs(ctx); fErr == nil {
			_, _ = s.blobs.PruneStagedFiles(activeFiles)
		}
		_, err = s.blobs.DeleteUnreferenced(refs)
		return err
	}()
	if purgeCommitted {
		s.emitChanged("deleted", "")
	}
	return err
}

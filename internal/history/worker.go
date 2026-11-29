package history

import (
	"context"
	"encoding/json"
	"log/slog"
	"time"
)

const tombstoneRetentionMs = 7 * 24 * 3600 * 1000

func (s *DefaultService) StartBackgroundWorkers(ctx context.Context) {
	go s.runThumbnailWorker(ctx)
	go s.runMaintenanceLoop(ctx)
}

func (s *DefaultService) processThumbJob(ctx context.Context, job thumbJob) {
	if ctx.Err() != nil {
		return
	}
	if _, err := s.blobs.GenerateThumbnail(job.blobHash, 240); err != nil {
		slog.Warn("generate thumbnail failed", "blob", job.blobHash, "err", err)
		return
	}
	if ctx.Err() != nil {
		return
	}
	job.metaMap["thumbReady"] = true
	metaBytes, _ := json.Marshal(job.metaMap)
	if err := s.store.UpdateThumbReady(ctx, job.itemID, string(metaBytes)); err == nil {
		s.emitChanged("thumb_ready", job.itemID)
	}
}

func (s *DefaultService) runThumbnailWorker(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case job := <-s.thumbCh:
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

func (s *DefaultService) RunMaintenanceNow(ctx context.Context) error {
	cfg := s.cfgMgr.Get()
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
	_, err = s.blobs.DeleteUnreferenced(refs)
	return err
}

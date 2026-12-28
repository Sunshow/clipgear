package capture

import (
	"context"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"clipgear/internal/config"
	"clipgear/internal/platform"
)

type clipboardImmediatePoller interface {
	PollClipboardNow()
}

type IngestSink interface {
	Ingest(ctx context.Context, payload IngestPayload) error
}

type Coordinator struct {
	cfgMgr    config.Manager
	clipboard platform.ClipboardProvider
	appDetect platform.AppDetector
	sink      IngestSink
	pollMs    int
	processed atomic.Int64
	handling  atomic.Int32
	mu        sync.Mutex
	watchCh   <-chan platform.RawSnapshot
}

func NewCoordinator(
	cfgMgr config.Manager,
	clipboard platform.ClipboardProvider,
	appDetect platform.AppDetector,
	sink IngestSink,
	pollMs int,
) *Coordinator {
	if pollMs <= 0 {
		pollMs = 250
	}
	return &Coordinator{
		cfgMgr:    cfgMgr,
		clipboard: clipboard,
		appDetect: appDetect,
		sink:      sink,
		pollMs:    pollMs,
	}
}

func (c *Coordinator) Run(ctx context.Context) error {
	ch, err := c.clipboard.WatchChanges(ctx, c.pollMs)
	if err != nil {
		return err
	}
	c.mu.Lock()
	c.watchCh = ch
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		if c.watchCh == ch {
			c.watchCh = nil
		}
		c.mu.Unlock()
	}()
	for {
		select {
		case <-ctx.Done():
			return nil
		case snap, ok := <-ch:
			if !ok {
				return nil
			}
			c.handling.Add(1)
			c.handleSnapshot(ctx, snap)
			c.handling.Add(-1)
		}
	}
}

// FlushNow triggers an immediate clipboard sequence check (eliminating the poll
// interval window right after Cmd+C / Ctrl+C) and waits briefly for any queued
// snapshot to finish ingesting before the popup queries SQLite.
func (c *Coordinator) FlushNow() {
	if poller, ok := c.clipboard.(clipboardImmediatePoller); ok {
		poller.PollClipboardNow()
	}
	c.mu.Lock()
	ch := c.watchCh
	c.mu.Unlock()
	if ch == nil && c.handling.Load() == 0 {
		return
	}
	deadline := time.Now().Add(80 * time.Millisecond)
	for time.Now().Before(deadline) {
		if (ch == nil || len(ch) == 0) && c.handling.Load() == 0 {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
}

func (c *Coordinator) ProcessedCount() int64 {
	return c.processed.Load()
}

func (c *Coordinator) handleSnapshot(ctx context.Context, snap platform.RawSnapshot) {
	defer platform.CleanupStagedFiles(snap.StagedFiles)
	defer c.processed.Add(1)

	cfg := c.cfgMgr.Get()
	if cfg.PauseCapture || snap.IsSelfWrite {
		return
	}
	if cfg.IgnoreConcealed && snap.IsSensitive {
		return
	}

	var srcApp platform.AppInfo
	if c.appDetect != nil {
		if info, err := c.appDetect.FrontmostApp(); err == nil && info != nil {
			srcApp = *info
		}
	}
	if srcApp.BundleID != "" && slices.ContainsFunc(cfg.IgnoredAppBundleIDs, func(ig string) bool {
		return strings.EqualFold(strings.TrimSpace(ig), strings.TrimSpace(srcApp.BundleID))
	}) {
		return
	}

	maxBlob := int64(cfg.MaxBlobSizeMB) * 1024 * 1024
	maxText := int64(cfg.MaxTextSizeMB) * 1024 * 1024
	payload, ok, droppedOversize := ClassifySnapshotWithSource(snap, srcApp, maxBlob, maxText)
	if !ok {
		if droppedOversize {
			slog.Warn("clipboard snapshot skipped due to exceeding size limits",
				"maxBlobMB", cfg.MaxBlobSizeMB, "maxTextMB", cfg.MaxTextSizeMB)
		}
		return
	}
	if droppedOversize {
		slog.Warn("oversized secondary clipboard representation skipped")
	}
	payload.SourceApp = srcApp

	if c.sink != nil {
		if err := c.sink.Ingest(ctx, payload); err != nil {
			slog.Warn("ingest clipboard snapshot failed", "err", err)
		}
	}
}

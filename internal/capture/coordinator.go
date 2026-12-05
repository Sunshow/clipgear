package capture

import (
	"context"
	"log/slog"
	"slices"
	"sync/atomic"

	"clipgear/internal/config"
	"clipgear/internal/platform"
)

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
	for {
		select {
		case <-ctx.Done():
			return nil
		case snap, ok := <-ch:
			if !ok {
				return nil
			}
			c.handleSnapshot(ctx, snap)
		}
	}
}

func (c *Coordinator) ProcessedCount() int64 {
	return c.processed.Load()
}

func (c *Coordinator) handleSnapshot(ctx context.Context, snap platform.RawSnapshot) {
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
	if srcApp.BundleID != "" && slices.Contains(cfg.IgnoredAppBundleIDs, srcApp.BundleID) {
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

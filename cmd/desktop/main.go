package main

import (
	"context"
	"io"
	"log"
	"log/slog"
	"os"
	"path/filepath"
	stdsync "sync"
	"time"

	"clipgear"
	"clipgear/internal/app"
	"clipgear/internal/blob"
	"clipgear/internal/capture"
	"clipgear/internal/config"
	"clipgear/internal/history"
	"clipgear/internal/platform/darwin"
	"clipgear/internal/store"
	"clipgear/internal/sync"
)

func waitWithTimeout(fn func(), timeout time.Duration) bool {
	done := make(chan struct{})
	go func() {
		defer close(done)
		fn()
	}()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-done:
		return true
	case <-timer.C:
		return false
	}
}

func main() {
	frontendFS, err := clipgear.FrontendDistFS()
	if err != nil {
		log.Fatalf("load embedded frontend dist: %v", err)
	}
	paths, err := config.ResolveDataPaths()
	if err != nil {
		log.Fatalf("resolve data paths: %v", err)
	}
	logFile, logErr := os.OpenFile(filepath.Join(paths.LogsDir, "clipgear.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if logErr == nil {
		mw := io.MultiWriter(os.Stderr, logFile)
		log.SetOutput(mw)
		slog.SetDefault(slog.New(slog.NewTextHandler(mw, nil)))
	}
	closeLog := func() {
		if logFile != nil {
			log.SetOutput(os.Stderr)
			slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, nil)))
			_ = logFile.Close()
		}
	}

	cfgMgr, err := config.NewFileManager(paths.ConfigPath)
	if err != nil {
		log.Printf("init config manager: %v", err)
		closeLog()
		os.Exit(1)
	}
	blobMgr, err := blob.NewFSManager(paths.BlobsDir, paths.ThumbsDir, paths.IconsDir)
	if err != nil {
		log.Printf("init blob manager: %v", err)
		closeLog()
		os.Exit(1)
	}
	sqliteStore, err := store.OpenSQLiteStore(paths.DBPath)
	if err != nil {
		log.Printf("open sqlite store: %v", err)
		closeLog()
		os.Exit(1)
	}

	darwinAdapter := darwin.NewAdapter()
	darwinAdapter.SetAccessoryPolicy()

	var histSvc *history.DefaultService
	var syncEngine *sync.Engine
	var coordWg stdsync.WaitGroup
	var cleanupOnce stdsync.Once
	ctx, cancel := context.WithCancel(context.Background())
	cleanup := func() {
		cleanupOnce.Do(func() {
			cancel()
			if !waitWithTimeout(coordWg.Wait, time.Second) {
				log.Printf("timed out waiting for capture coordinator shutdown")
			}
			if histSvc != nil && !waitWithTimeout(histSvc.Wait, 2*time.Second) {
				log.Printf("timed out waiting for history background workers shutdown")
			}
			if syncEngine != nil && !waitWithTimeout(syncEngine.Wait, 2*time.Second) {
				log.Printf("timed out waiting for sync engine shutdown")
			}
			_ = sqliteStore.Close()
			closeLog()
		})
	}
	defer cleanup()

	desktop := app.NewDesktopApp(
		frontendFS,
		nil,
		paths.Root,
		cfgMgr,
		blobMgr,
		darwinAdapter,
		cleanup,
		func(emitter history.EventEmitter) history.Service {
			histSvc = history.NewService(cfgMgr, sqliteStore, blobMgr, darwinAdapter, darwinAdapter, darwinAdapter, emitter)
			return histSvc
		},
	)

	syncEngine = sync.NewEngine(cfgMgr, sqliteStore, blobMgr, darwinAdapter, darwinAdapter, desktop)
	blobMgr.SetRemoteProvider(syncEngine)
	desktop.SetSyncController(syncEngine)
	syncEngine.Start(ctx)

	histSvc.StartBackgroundWorkers(ctx)
	coord := capture.NewCoordinator(cfgMgr, darwinAdapter, darwinAdapter, histSvc, 250)
	coordWg.Add(1)
	go func() {
		defer coordWg.Done()
		if err := coord.Run(ctx); err != nil {
			log.Printf("capture coordinator stopped: %v", err)
		}
	}()

	if err := desktop.Run(); err != nil {
		log.Printf("wails app exited with error: %v", err)
		cleanup()
		os.Exit(1)
	}
}

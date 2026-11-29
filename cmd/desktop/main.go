package main

import (
	"context"
	"io"
	"io/fs"
	"log"
	"log/slog"
	"os"
	"path/filepath"
	"sync"

	"clipgear/internal/app"
	"clipgear/internal/blob"
	"clipgear/internal/capture"
	"clipgear/internal/config"
	"clipgear/internal/history"
	"clipgear/internal/platform/darwin"
	"clipgear/internal/store"
)

func resolveFrontendFS() fs.FS {
	exe, err := os.Executable()
	if err == nil {
		bundleDist := filepath.Join(filepath.Dir(exe), "..", "Resources", "dist")
		if st, statErr := os.Stat(bundleDist); statErr == nil && st.IsDir() {
			return os.DirFS(bundleDist)
		}
	}
	return os.DirFS("frontend/dist")
}

func main() {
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

	cfgMgr, err := config.NewFileManager(paths.ConfigPath)
	if err != nil {
		log.Fatalf("init config manager: %v", err)
	}
	blobMgr, err := blob.NewFSManager(paths.BlobsDir, paths.ThumbsDir, paths.IconsDir)
	if err != nil {
		log.Fatalf("init blob manager: %v", err)
	}
	sqliteStore, err := store.OpenSQLiteStore(paths.DBPath)
	if err != nil {
		log.Fatalf("open sqlite store: %v", err)
	}

	darwinAdapter := darwin.NewAdapter()
	darwinAdapter.SetAccessoryPolicy()

	var histSvc *history.DefaultService
	var coordWg sync.WaitGroup
	var cleanupOnce sync.Once
	ctx, cancel := context.WithCancel(context.Background())
	cleanup := func() {
		cleanupOnce.Do(func() {
			cancel()
			coordWg.Wait()
			if histSvc != nil {
				histSvc.Wait()
			}
			_ = sqliteStore.Close()
			if logFile != nil {
				log.SetOutput(os.Stderr)
				slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, nil)))
				_ = logFile.Close()
			}
		})
	}
	defer cleanup()

	desktop := app.NewDesktopApp(
		resolveFrontendFS(),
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
		log.Fatalf("wails app exited with error: %v", err)
	}
}

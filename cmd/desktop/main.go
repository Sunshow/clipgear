package main

import (
	"context"
	"io"
	"log"
	"log/slog"
	"os"
	"path/filepath"
	stdsync "sync"
	"sync/atomic"
	"time"

	"clipgear"
	"clipgear/internal/app"
	"clipgear/internal/blob"
	"clipgear/internal/capture"
	"clipgear/internal/config"
	"clipgear/internal/history"
	"clipgear/internal/platform"
	"clipgear/internal/store"
	"clipgear/internal/sync"
	"clipgear/internal/updater"
)

type desktopPlatform interface {
	platform.ClipboardProvider
	platform.AppDetector
	platform.WindowIntegration
	platform.CredentialStore
	platform.ScreenCapturer
	platform.InputSourceManager
	platform.SleepInhibitor
	PrepareRuntime()
	AcquireSingleInstance(dataRoot string, onActivate func()) (release func(), alreadyRunning bool)
}

// resilientLogWriter writes to primary (log file) first and best-effort mirrors to mirror (stderr).
// On Windows GUI subsystem builds (-H=windowsgui), os.Stderr has no console handle attached and
// returns ERROR_INVALID_HANDLE; standard io.MultiWriter would abort before reaching the log file.
type resilientLogWriter struct {
	primary io.Writer
	mirror  io.Writer
}

func (w *resilientLogWriter) Write(p []byte) (int, error) {
	n, err := w.primary.Write(p)
	if w.mirror != nil {
		_, _ = w.mirror.Write(p)
	}
	return n, err
}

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

	plat := newDesktopPlatform()
	var activeDesktop atomic.Pointer[app.DesktopApp]
	releaseSingleInstance, alreadyRunning := plat.AcquireSingleInstance(paths.Root, func() {
		if d := activeDesktop.Load(); d != nil {
			d.ShowPopup()
		}
	})
	if alreadyRunning {
		return
	}
	defer releaseSingleInstance()

	logFile, logErr := os.OpenFile(filepath.Join(paths.LogsDir, "clipgear.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if logErr == nil {
		mw := &resilientLogWriter{primary: logFile, mirror: os.Stderr}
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

	plat.PrepareRuntime()

	var histSvc *history.DefaultService
	var syncEngine *sync.Engine
	var updateSvc *updater.Service
	var coordWg stdsync.WaitGroup
	var cleanupOnce stdsync.Once
	ctx, cancel := context.WithCancel(context.Background())
	cleanup := func() {
		cleanupOnce.Do(func() {
			activeDesktop.Store(nil)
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
			if updateSvc != nil && !waitWithTimeout(updateSvc.Wait, time.Second) {
				log.Printf("timed out waiting for update service shutdown")
			}
			_ = sqliteStore.Close()
			releaseSingleInstance()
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
		plat,
		cleanup,
		func(emitter history.EventEmitter) history.Service {
			histSvc = history.NewService(cfgMgr, sqliteStore, blobMgr, plat, plat, plat, emitter)
			return histSvc
		},
	)
	activeDesktop.Store(desktop)

	syncEngine = sync.NewEngine(cfgMgr, sqliteStore, blobMgr, plat, plat, desktop)
	blobMgr.SetRemoteProvider(syncEngine)
	desktop.SetSyncController(syncEngine)
	syncEngine.Start(ctx)

	updateSvc = updater.NewService(paths.Root, cfgMgr, desktop, desktop.Quit)
	desktop.SetUpdateController(updateSvc)
	updateSvc.Start(ctx)

	histSvc.StartBackgroundWorkers(ctx)
	coord := capture.NewCoordinator(cfgMgr, plat, plat, histSvc, 250)
	desktop.SetPreShowPopupHook(coord.FlushNow)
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

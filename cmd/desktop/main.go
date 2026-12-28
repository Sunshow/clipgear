package main

import (
	"context"
	"fmt"
	"io"
	"log"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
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
	"clipgear/pkg/model"
)

type ipcSingleInstanceAcquirer interface {
	AcquireSingleInstanceWithIPC(dataRoot string, initialForwardCmd string, onCommand func(cmd string)) (release func(), alreadyRunning bool)
}

type captureStagingConfigurer interface {
	SetCaptureStagingDir(dir string)
	CleanStaleCaptureStaging(maxAge time.Duration)
}

func parseDesktopCLIArgs(args []string) (ipcCmd string, isTransientIPC bool, handledExit bool) {
	if len(args) == 0 {
		return "", false, false
	}
	first := strings.TrimSpace(args[0])
	switch first {
	case "-v", "--version", "version":
		fmt.Printf("ClipGear v%s\n", model.Version)
		return "", false, true
	case "-h", "--help", "help":
		fmt.Println(`ClipGear - Cross-platform Local-first Clipboard Manager

Usage:
  clipgear                     Start background tray daemon (or show popup if already running)
  clipgear toggle              Toggle clipboard popup (ideal for Hyprland bindings.conf)
  clipgear show | hide         Show or hide clipboard popup
  clipgear phrases             Toggle Quick Phrases popup
  clipgear scratchpad          Toggle Scratchpad window
  clipgear screenshot          Start screen capture overlay
  clipgear color-picker        Start screen color picker
  clipgear keep-awake          Toggle sleep inhibition
  clipgear settings            Open Preferences window
  clipgear win-action <action> Trigger window layout action (e.g. left_half, right_half, maximize, center)
  clipgear quit                Quit running ClipGear instance`)
		return "", false, true
	case "toggle":
		return "toggle", false, false
	case "--autostart", "--daemon", "daemon":
		return "autostart", false, false
	case "show":
		return "show", false, false
	case "hide":
		return "hide", true, false
	case "phrases", "toggle-phrases":
		return "phrases", false, false
	case "scratchpad", "toggle-scratchpad":
		return "scratchpad", false, false
	case "screenshot":
		return "screenshot", true, false
	case "color-picker", "colorpicker":
		return "colorpicker", true, false
	case "keep-awake", "toggle-keep-awake", "keepawake":
		return "keepawake", true, false
	case "settings":
		return "settings", false, false
	case "quit":
		return "quit", true, false
	case "win-action":
		if len(args) >= 2 && strings.TrimSpace(args[1]) != "" {
			return "win:" + strings.TrimSpace(args[1]), true, false
		}
	}
	if strings.HasPrefix(first, "--ipc=") {
		return strings.TrimSpace(strings.TrimPrefix(first, "--ipc=")), true, false
	}
	return "", false, false
}

func dispatchDesktopIPCCommand(d *app.DesktopApp, rawCmd string) {
	if d == nil {
		return
	}
	cmd := strings.TrimSpace(rawCmd)
	d.RunOnMainThread(func() {
		switch cmd {
		case "autostart", "daemon", "noop":
			return
		case "", "show":
			d.ShowPopup()
		case "hide":
			d.HidePopup()
		case "toggle", "global", "toggle_popup":
			d.TogglePopup()
		case "phrases", "toggle-phrases", "quick_phrases":
			d.TogglePhrasesPopup()
		case "scratchpad", "toggle-scratchpad":
			d.ToggleScratchpadPopup()
		case "screenshot":
			d.StartScreenshot(false)
		case "colorpicker", "color-picker", "color_picker":
			d.StartColorPicker(false)
		case "keepawake", "keep-awake", "toggle-keep-awake", "keep_awake":
			d.ToggleKeepAwakeFromShortcut()
		case "settings":
			d.OpenSettings()
		case "quit":
			d.Quit()
		case "win_minimize_all":
			d.TriggerWindowAction(model.WindowActionMinimizeAllToggle, false)
		default:
			if strings.HasPrefix(cmd, "win:") {
				action := model.WindowAction(strings.TrimSpace(strings.TrimPrefix(cmd, "win:")))
				d.TriggerWindowAction(action, false)
			} else if strings.HasPrefix(cmd, "win_") {
				action := model.WindowAction(strings.TrimSpace(strings.TrimPrefix(cmd, "win_")))
				d.TriggerWindowAction(action, false)
			}
		}
	})
}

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
	cliCmd, isTransientIPC, handledExit := parseDesktopCLIArgs(os.Args[1:])
	if handledExit {
		return
	}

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
	var releaseSingleInstance func()
	var alreadyRunning bool
	if ipcPlat, ok := plat.(ipcSingleInstanceAcquirer); ok {
		releaseSingleInstance, alreadyRunning = ipcPlat.AcquireSingleInstanceWithIPC(paths.Root, cliCmd, func(cmd string) {
			dispatchDesktopIPCCommand(activeDesktop.Load(), cmd)
		})
	} else {
		releaseSingleInstance, alreadyRunning = plat.AcquireSingleInstance(paths.Root, func() {
			dispatchDesktopIPCCommand(activeDesktop.Load(), cliCmd)
		})
	}
	if alreadyRunning {
		return
	}
	if isTransientIPC {
		// Command such as `clipgear quit` / `--ipc=...` arrived when no daemon was running; exit cleanly without spawning a new daemon.
		releaseSingleInstance()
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
	if stagingCfg, ok := any(plat).(captureStagingConfigurer); ok {
		stagingCfg.SetCaptureStagingDir(paths.CaptureStagingDir)
		stagingCfg.CleanStaleCaptureStaging(0)
	}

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
			if closer, ok := any(plat).(io.Closer); ok {
				_ = closer.Close()
			} else if closer, ok := any(plat).(interface{ Close() }); ok {
				closer.Close()
			}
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
	if cliCmd != "" && cliCmd != "autostart" {
		desktop.SetInitialStartupAction(func() {
			dispatchDesktopIPCCommand(desktop, cliCmd)
		})
	}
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

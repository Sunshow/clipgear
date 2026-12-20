//go:build linux

package linux

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"clipgear/internal/platform"
)

const (
	selfWriteMIME       = "application/x-clipgear-self"
	kdePasswordHintMIME = "x-kde-passwordManagerHint"
)

type CommandRunner func(name string, stdin []byte, args ...string) ([]byte, error)
type LookPathFunc func(file string) (string, error)

func defaultCommandRunner(name string, stdin []byte, args ...string) ([]byte, error) {
	cmd := exec.Command(name, args...)
	if stdin != nil {
		cmd.Stdin = strings.NewReader(string(stdin))
		if len(stdin) > 0 {
			cmd.Stdin = newBytesReader(stdin)
		}
	}
	return cmd.Output()
}

type Option func(*Adapter)

func WithHyprlandSocketPath(sockPath string) Option {
	return func(a *Adapter) {
		a.hypr = newHyprlandClientWithSocket(sockPath)
		a.hasHyprSocketOverride = true
	}
}

func WithHyprlandConfigDir(dir string) Option {
	return func(a *Adapter) {
		a.hyprConfigDir = strings.TrimSpace(dir)
	}
}

func WithWaylandSocketPath(sockPath string) Option {
	return func(a *Adapter) {
		a.waylandSocketOverride = sockPath
	}
}

func WithDisableWaylandDataControl(disable bool) Option {
	return func(a *Adapter) {
		a.disableWaylandDC = disable
	}
}

func WithDBusSessionAddress(addr string) Option {
	return func(a *Adapter) {
		a.dbusSessionAddr = strings.TrimSpace(addr)
	}
}

func WithDisablePortalShortcuts(disable bool) Option {
	return func(a *Adapter) {
		a.disablePortalShortcuts = disable
	}
}

func WithPortalRetryBackoffs(delays ...time.Duration) Option {
	return func(a *Adapter) {
		copied := make([]time.Duration, 0, len(delays))
		for _, d := range delays {
			if d > 0 {
				copied = append(copied, d)
			}
		}
		a.portalRetryBackoffs = copied
	}
}

func WithCommandRunner(runner CommandRunner, lookPath LookPathFunc) Option {
	return func(a *Adapter) {
		if runner != nil {
			a.runCmd = runner
		}
		if lookPath != nil {
			a.lookPath = lookPath
		}
	}
}

func WithDataRoot(dataRoot string) Option {
	return func(a *Adapter) {
		a.dataRoot = strings.TrimSpace(dataRoot)
	}
}

func WithAutostartDir(dir string) Option {
	return func(a *Adapter) {
		a.autostartDir = strings.TrimSpace(dir)
	}
}

func WithExecutablePath(exePath string) Option {
	return func(a *Adapter) {
		a.exePathOverride = strings.TrimSpace(exePath)
	}
}

func WithDesktopSearchDirs(appDirs, iconDirs []string) Option {
	return func(a *Adapter) {
		a.desktopDirsOverride = appDirs
		a.iconDirsOverride = iconDirs
	}
}

type minimizedWinRecord struct {
	Address     string
	WorkspaceID int
	WasFloating bool
}

type floatingPanelSpec struct {
	Title  string
	HasPos bool
	X      int
	Y      int
	W      int
	H      int
	Seq    uint64
}

type Adapter struct {
	dataRoot               string
	autostartDir           string
	hyprConfigDir          string
	hasHyprSocketOverride  bool
	exePathOverride        string
	waylandSocketOverride  string
	dbusSessionAddr        string
	disableWaylandDC       bool
	disablePortalShortcuts bool
	portalRetryBackoffs    []time.Duration
	desktopDirsOverride    []string
	iconDirsOverride       []string

	runCmd   CommandRunner
	lookPath LookPathFunc
	hypr     *hyprlandClient

	// Clipboard state
	clipMu           sync.Mutex
	dcOnce           sync.Once
	dcClient         *waylandDataControlClient
	clipSeq          atomic.Int64
	lastFingerprint  string
	lastSelfWriteSeq atomic.Int64
	lastSelfHash     string
	pollMu           sync.Mutex
	pollNowCh        chan chan struct{}

	// Focus & floating panel tracking
	focusMu               sync.Mutex
	previousWindowAddr    string
	previousWindowClass   string
	previousWindowPID     int
	previousX11WindowID   string
	settingsWindowPtr     uintptr
	settingsOpen          bool
	pasteTargetIsSettings bool
	panelSpecs            map[uintptr]floatingPanelSpec
	nextPanelPos          bool
	nextPanelX            int
	nextPanelY            int
	nextPanelW            int
	nextPanelH            int

	// Desktop metadata & icon cache
	appCacheMu   sync.Mutex
	desktopIndex map[string]desktopAppMeta
	desktopReady bool

	// XDG GlobalShortcuts Portal & IPC action registry
	portalSyncMu    sync.Mutex
	shortcutMu      sync.Mutex
	portalClient    *portalShortcutsClient
	portalWatcher   *portalBusWatcher
	portalSpecs     []platform.PortalShortcutSpec
	portalRetryGen  uint64
	portalStopCh    chan struct{}
	ipcCallbacks    map[string]func()
	onPortalChanged func()
	closed          bool

	// Credential store fallback lock
	credMu sync.Mutex

	// Sleep inhibitor state
	powerMu             sync.Mutex
	screenSaverCookie   uint32
	hasScreenSaverInhib bool
	loginInhibitFD      int
	powerInhibitCmd     *exec.Cmd
	powerActive         bool
	powerPreventDisplay bool

	// Window layout (SizeUp) state
	winMgmtMu      sync.Mutex
	minimizedBatch []minimizedWinRecord
	savedActiveWin string
	minimizedAt    time.Time
}

var (
	_ platform.ClipboardProvider      = (*Adapter)(nil)
	_ platform.AppDetector            = (*Adapter)(nil)
	_ platform.WindowIntegration      = (*Adapter)(nil)
	_ platform.PasteSubmitter         = (*Adapter)(nil)
	_ platform.DirectPhraseTyper      = (*Adapter)(nil)
	_ platform.CredentialStore        = (*Adapter)(nil)
	_ platform.ScreenCapturer         = (*Adapter)(nil)
	_ platform.InputSourceManager     = (*Adapter)(nil)
	_ platform.SleepInhibitor              = (*Adapter)(nil)
	_ platform.WindowLayoutController      = (*Adapter)(nil)
	_ platform.PortalGlobalShortcutManager = (*Adapter)(nil)
)

func NewAdapter(opts ...Option) *Adapter {
	a := &Adapter{
		runCmd:         defaultCommandRunner,
		lookPath:       exec.LookPath,
		hypr:           newHyprlandClientFromEnv(),
		desktopIndex:   make(map[string]desktopAppMeta),
		panelSpecs:     make(map[uintptr]floatingPanelSpec),
		ipcCallbacks:   make(map[string]func()),
		portalStopCh:   make(chan struct{}),
		loginInhibitFD: -1,
	}
	a.clipSeq.Store(1)
	for _, opt := range opts {
		if opt != nil {
			opt(a)
		}
	}
	if a.dataRoot == "" {
		if cfgDir, err := os.UserConfigDir(); err == nil && cfgDir != "" {
			a.dataRoot = filepath.Join(cfgDir, "ClipGear")
		}
	}
	return a
}

func (a *Adapter) SetDataRoot(root string) {
	if trimmed := strings.TrimSpace(root); trimmed != "" {
		a.dataRoot = trimmed
	}
}

func (a *Adapter) PrepareRuntime() {
	// Pre-connect Wayland data-control if running in a Wayland session so initial clipboard sequence is ready.
	if a.isWaylandSession() && !a.disableWaylandDC {
		_ = a.ensureDataControlClient()
	}
}

func (a *Adapter) Close() {
	a.closePortalShortcuts()
	_ = a.SetPreventSleep(false, false)
	if a.dcClient != nil {
		a.dcClient.Close()
	}
}

func (a *Adapter) isWaylandSession() bool {
	if a.waylandSocketOverride != "" || a.dbusSessionAddr != "" {
		return true
	}
	if a.hypr != nil && a.hypr.Available() {
		return true
	}
	if strings.EqualFold(strings.TrimSpace(os.Getenv("XDG_SESSION_TYPE")), "wayland") {
		return true
	}
	return strings.TrimSpace(os.Getenv("WAYLAND_DISPLAY")) != ""
}

func (a *Adapter) isX11Session() bool {
	if a.isWaylandSession() {
		return false
	}
	return strings.TrimSpace(os.Getenv("DISPLAY")) != ""
}

func (a *Adapter) hasCommand(name string) bool {
	if a.lookPath == nil {
		return false
	}
	p, err := a.lookPath(name)
	return err == nil && p != ""
}

func (a *Adapter) resolveExecutablePath() string {
	if a.exePathOverride != "" {
		return a.exePathOverride
	}
	exe, err := os.Executable()
	if err != nil {
		return "clipgear"
	}
	if resolved, evalErr := filepath.EvalSymlinks(exe); evalErr == nil && resolved != "" {
		return resolved
	}
	return exe
}

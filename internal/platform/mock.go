package platform

import (
	"context"
	"errors"
	"image"
	"image/color"
	"slices"
	"strings"
	"sync"
	"time"

	"clipgear/internal/shortcut"
	"clipgear/pkg/model"
)

type WrittenClipboard struct {
	Formats       []FormatData
	FileURLs      []string
	MarkSelfWrite bool
}

type MockPlatform struct {
	mu            sync.Mutex
	watchCh       chan RawSnapshot
	current       RawSnapshot
	frontmost     AppInfo
	accessibility bool
	screenCapture bool
	secrets       map[string][]byte
	mockDisplay   *CapturedDisplay
	mockWindows   map[uint64]*CapturedWindow
	LastWrite                  WrittenClipboard
	WriteHistory               []WrittenClipboard
	PasteCalls                 int
	SimulatedCmdV              bool
	AutoSubmitted              bool
	SimulatedPasteDelay        time.Duration
	PastedSnapshots            []RawSnapshot
	SettingsWindowOpen         bool
	ScreenCaptureStatusChecks  int
	ScreenCaptureRequestCalls  int
	CaptureDisplayCalls        int
	CaptureWindowCalls         int
	InputSources               []model.InputSourceInfo
	CurrentInputSourceID       string
	LastSelectedInputSourceID  string
	SelectInputSourceCalls     int
	SelectInputSourceHistory   []string
	PreventSleepActive         bool
	PreventDisplaySleep        bool
	SetPreventSleepCalls       int
	SetPreventSleepErr         error
	TrayKeepAwakeActive        bool
	TrayTooltip                string
	SetTrayKeepAwakeCalls      int
	WindowActionHistory        []model.WindowAction
	LastWindowActionOpts       model.WindowActionOptions
	WindowActionResultOverride *model.WindowActionResult
	WindowActionErr            error
	MinimizedAllActive         bool
	StartWindowDragCalls       int
	LastDraggedWindowPtr       uintptr
	PollClipboardNowCalls      int
	OnPollClipboardNow         func()
	SpecialShortcuts           map[string]string
	SpecialShortcutCallbacks   map[string]func()
	ShortcutRecordingActive    bool
	FnRecordingObserver        func(down bool)
}

var (
	_ ClipboardProvider  = (*MockPlatform)(nil)
	_ AppDetector        = (*MockPlatform)(nil)
	_ WindowIntegration  = (*MockPlatform)(nil)
	_ PasteSubmitter     = (*MockPlatform)(nil)
	_ CredentialStore    = (*MockPlatform)(nil)
	_ ScreenCapturer     = (*MockPlatform)(nil)
	_ InputSourceManager              = (*MockPlatform)(nil)
	_ SleepInhibitor                  = (*MockPlatform)(nil)
	_ WindowLayoutController          = (*MockPlatform)(nil)
	_ SelectiveGlobalShortcutProvider = (*MockPlatform)(nil)
	_ ShortcutRecordingNotifier       = (*MockPlatform)(nil)
)

func NewMockPlatform() *MockPlatform {
	return &MockPlatform{
		watchCh:       make(chan RawSnapshot, 32),
		current:       RawSnapshot{IsEmpty: true},
		frontmost:     AppInfo{BundleID: "com.apple.Terminal", Name: "Terminal"},
		accessibility: true,
		screenCapture: true,
		secrets:       make(map[string][]byte),
		mockWindows:   make(map[uint64]*CapturedWindow),
		InputSources: []model.InputSourceInfo{
			{ID: "com.apple.keylayout.ABC", Name: "ABC", IsASCII: true},
			{ID: "com.apple.inputmethod.SCIM.ITABC", Name: "简体拼音", IsASCII: false},
		},
		CurrentInputSourceID: "com.apple.inputmethod.SCIM.ITABC",
	}
}

func cloneSnapshot(s RawSnapshot) RawSnapshot {
	formats := make([]FormatData, len(s.Formats))
	for i, f := range s.Formats {
		formats[i] = FormatData{
			UTI:   f.UTI,
			Bytes: slices.Clone(f.Bytes),
		}
	}
	return RawSnapshot{
		ChangeCount: s.ChangeCount,
		IsEmpty:     s.IsEmpty,
		Formats:     formats,
		FileURLs:    slices.Clone(s.FileURLs),
		IsSensitive: s.IsSensitive,
		IsSelfWrite: s.IsSelfWrite,
	}
}

func (m *MockPlatform) SetFrontmostApp(bundleID, name string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.frontmost = AppInfo{BundleID: bundleID, Name: name}
}

func (m *MockPlatform) SetAccessibilityTrusted(trusted bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.accessibility = trusted
}

func (m *MockPlatform) PushSnapshot(s RawSnapshot) {
	cloned := cloneSnapshot(s)
	m.mu.Lock()
	m.current = cloned
	m.mu.Unlock()
	m.watchCh <- cloneSnapshot(s)
}

func (m *MockPlatform) WatchChanges(ctx context.Context, _ int) (<-chan RawSnapshot, error) {
	out := make(chan RawSnapshot, 32)
	go func() {
		defer close(out)
		for {
			select {
			case <-ctx.Done():
				return
			case snap := <-m.watchCh:
				select {
				case out <- snap:
				case <-ctx.Done():
					return
				}
			}
		}
	}()
	return out, nil
}

func (m *MockPlatform) ReadCurrent() (*RawSnapshot, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	cp := cloneSnapshot(m.current)
	return &cp, nil
}

func (m *MockPlatform) WriteFormats(formats []FormatData, fileURLs []string, markSelfWrite bool) error {
	_, err := m.WriteFormatsIfUnchanged(-1, formats, fileURLs, markSelfWrite)
	return err
}

func (m *MockPlatform) WriteFormatsIfUnchanged(expected int64, formats []FormatData, fileURLs []string, markSelfWrite bool) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if expected >= 0 && m.current.ChangeCount != expected {
		return -1, ErrClipboardChanged
	}
	clonedFormats := make([]FormatData, len(formats))
	for i, f := range formats {
		clonedFormats[i] = FormatData{UTI: f.UTI, Bytes: slices.Clone(f.Bytes)}
	}
	m.LastWrite = WrittenClipboard{
		Formats:       clonedFormats,
		FileURLs:      slices.Clone(fileURLs),
		MarkSelfWrite: markSelfWrite,
	}
	m.WriteHistory = append(m.WriteHistory, WrittenClipboard{
		Formats:       cloneSnapshot(RawSnapshot{Formats: clonedFormats}).Formats,
		FileURLs:      slices.Clone(fileURLs),
		MarkSelfWrite: markSelfWrite,
	})
	m.current = RawSnapshot{
		ChangeCount: m.current.ChangeCount + 1,
		IsEmpty:     len(formats) == 0 && len(fileURLs) == 0,
		Formats:     cloneSnapshot(RawSnapshot{Formats: clonedFormats}).Formats,
		FileURLs:    slices.Clone(fileURLs),
		IsSensitive: false,
		IsSelfWrite: markSelfWrite,
	}
	return m.current.ChangeCount, nil
}

func (m *MockPlatform) FrontmostApp() (*AppInfo, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	cp := m.frontmost
	return &cp, nil
}

func (m *MockPlatform) ExtractAppIconPNG(_ string) ([]byte, error) {
	return nil, nil
}

func (m *MockPlatform) ConfigureFloatingPanel(_ uintptr) error { return nil }
func (m *MockPlatform) StartWindowDrag(nw uintptr) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.StartWindowDragCalls++
	m.LastDraggedWindowPtr = nw
	return nil
}

func (m *MockPlatform) PollClipboardNow() {
	m.mu.Lock()
	m.PollClipboardNowCalls++
	hook := m.OnPollClipboardNow
	m.mu.Unlock()
	if hook != nil {
		hook()
	}
}
func (m *MockPlatform) SetSettingsWindowOpen(_ uintptr, open bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.SettingsWindowOpen = open
	return nil
}
func (m *MockPlatform) CapturePreviousApp(_ string) error { return nil }
func (m *MockPlatform) ComputePopupOrigin(_ PopupPosition, _, _ int) (int, int, error) {
	return 100, 100, nil
}
func (m *MockPlatform) IsAccessibilityTrusted(_ bool) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.accessibility
}
func (m *MockPlatform) OpenAccessibilitySettings() error { return nil }
func (m *MockPlatform) SetLaunchAtLogin(_ bool) error    { return nil }
func (m *MockPlatform) RestoreFocusAndPaste(simulateCmdV bool) error {
	return m.RestoreFocusAndPasteWithOptions(simulateCmdV, false)
}

func (m *MockPlatform) RestoreFocusAndPasteWithOptions(simulateCmdV bool, autoSubmit bool) error {
	m.mu.Lock()
	delay := m.SimulatedPasteDelay
	m.mu.Unlock()
	if delay > 0 {
		time.Sleep(delay)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.PasteCalls++
	m.SimulatedCmdV = simulateCmdV
	m.AutoSubmitted = simulateCmdV && autoSubmit
	if simulateCmdV {
		m.PastedSnapshots = append(m.PastedSnapshots, cloneSnapshot(m.current))
	}
	return nil
}

func (m *MockPlatform) SetSecret(account string, secret []byte) error {
	if strings.TrimSpace(account) == "" {
		return errors.New("empty credential account")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.secrets == nil {
		m.secrets = make(map[string][]byte)
	}
	cp := make([]byte, len(secret))
	copy(cp, secret)
	m.secrets[account] = cp
	return nil
}

func (m *MockPlatform) GetSecret(account string) ([]byte, error) {
	if strings.TrimSpace(account) == "" {
		return nil, errors.New("empty credential account")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	val, ok := m.secrets[account]
	if !ok {
		return nil, ErrSecretNotFound
	}
	cp := make([]byte, len(val))
	copy(cp, val)
	return cp, nil
}

func (m *MockPlatform) DeleteSecret(account string) error {
	if strings.TrimSpace(account) == "" {
		return errors.New("empty credential account")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.secrets, account)
	return nil
}

func (m *MockPlatform) SetScreenCaptureTrusted(trusted bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.screenCapture = trusted
}

func (m *MockPlatform) SetMockDisplay(disp *CapturedDisplay) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.mockDisplay = disp
}

func (m *MockPlatform) SetMockWindow(win *CapturedWindow) {
	if win == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.mockWindows == nil {
		m.mockWindows = make(map[uint64]*CapturedWindow)
	}
	m.mockWindows[win.ID] = win
}

func (m *MockPlatform) IsScreenCaptureTrusted() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.ScreenCaptureStatusChecks++
	return m.screenCapture
}

func (m *MockPlatform) RequestScreenCapturePermission() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.ScreenCaptureRequestCalls++
	return m.screenCapture
}

func (m *MockPlatform) OpenScreenCaptureSettings() error {
	return nil
}

func (m *MockPlatform) CaptureActiveDisplay() (*CapturedDisplay, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.CaptureDisplayCalls++
	if !m.screenCapture {
		return nil, errors.New("screen capture permission not granted")
	}
	if m.mockDisplay != nil {
		return m.mockDisplay, nil
	}
	img := image.NewNRGBA(image.Rect(0, 0, 200, 120))
	for y := 0; y < 120; y++ {
		for x := 0; x < 200; x++ {
			img.SetNRGBA(x, y, color.NRGBA{R: uint8(x % 256), G: uint8(y % 256), B: 160, A: 255})
		}
	}
	return &CapturedDisplay{
		LogicalX:    0,
		LogicalY:    0,
		LogicalW:    200,
		LogicalH:    120,
		PhysX:       0,
		PhysY:       0,
		ScaleFactor: 1.0,
		Image:       img,
		Windows: []model.ScreenshotWindowRect{
			{ID: 101, AppName: "MockApp", Title: "Doc", X: 20, Y: 15, W: 100, H: 70},
		},
	}, nil
}

func (m *MockPlatform) CaptureWindow(windowID uint64) (*CapturedWindow, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.CaptureWindowCalls++
	if !m.screenCapture {
		return nil, errors.New("screen capture permission not granted")
	}
	if win, ok := m.mockWindows[windowID]; ok {
		return win, nil
	}
	return nil, errors.New("window not found")
}

func (m *MockPlatform) ConfigureScreenshotWindow(_ uintptr, _ *CapturedDisplay) error {
	return nil
}

func (m *MockPlatform) SetCurrentInputSource(sourceID string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.CurrentInputSourceID = sourceID
}

func (m *MockPlatform) ListInputSources() ([]model.InputSourceInfo, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.InputSources), nil
}

func (m *MockPlatform) CurrentInputSource(_ uintptr) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.CurrentInputSourceID, nil
}

func (m *MockPlatform) SelectInputSource(_ uintptr, sourceID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.SelectInputSourceCalls++
	m.LastSelectedInputSourceID = sourceID
	m.CurrentInputSourceID = sourceID
	m.SelectInputSourceHistory = append(m.SelectInputSourceHistory, sourceID)
	return nil
}

func (m *MockPlatform) SetPreventSleep(active bool, preventDisplay bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.SetPreventSleepCalls++
	if m.SetPreventSleepErr != nil {
		return m.SetPreventSleepErr
	}
	m.PreventSleepActive = active
	if active {
		m.PreventDisplaySleep = preventDisplay
	} else {
		m.PreventDisplaySleep = false
	}
	return nil
}

func (m *MockPlatform) SetTrayKeepAwakeState(active bool, tooltip string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.SetTrayKeepAwakeCalls++
	m.TrayKeepAwakeActive = active
	m.TrayTooltip = tooltip
}

func (m *MockPlatform) PerformWindowAction(action model.WindowAction, opts model.WindowActionOptions) (model.WindowActionResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.accessibility {
		return model.WindowActionResult{}, errors.New("需要辅助功能权限")
	}
	if m.WindowActionErr != nil {
		return model.WindowActionResult{}, m.WindowActionErr
	}
	m.WindowActionHistory = append(m.WindowActionHistory, action)
	m.LastWindowActionOpts = opts
	if m.WindowActionResultOverride != nil {
		return *m.WindowActionResultOverride, nil
	}
	res := model.WindowActionResult{Action: action}
	if action == model.WindowActionMinimizeAllToggle {
		if !m.MinimizedAllActive {
			m.MinimizedAllActive = true
			res.MinimizedCount = 3
		} else {
			m.MinimizedAllActive = false
			res.RestoredCount = 3
		}
	}
	return res, nil
}

func (m *MockPlatform) CanHandleGlobalShortcut(raw string) bool {
	p, ok := shortcut.Parse(raw)
	return ok && p.IsSpecial()
}

func (m *MockPlatform) RegisterSpecialGlobalShortcut(raw string, actionID string, callback func()) error {
	p, ok := shortcut.Parse(raw)
	if !ok || !p.IsSpecial() {
		return errors.New("unsupported special shortcut")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.SpecialShortcuts == nil {
		m.SpecialShortcuts = make(map[string]string)
	}
	if m.SpecialShortcutCallbacks == nil {
		m.SpecialShortcutCallbacks = make(map[string]func())
	}
	m.SpecialShortcuts[actionID] = p.Canonical()
	m.SpecialShortcutCallbacks[actionID] = callback
	return nil
}

func (m *MockPlatform) UnregisterSpecialGlobalShortcut(_ string, actionID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.SpecialShortcuts != nil {
		delete(m.SpecialShortcuts, actionID)
	}
	if m.SpecialShortcutCallbacks != nil {
		delete(m.SpecialShortcutCallbacks, actionID)
	}
	return nil
}

func (m *MockPlatform) SetShortcutRecordingMode(active bool, onFnTransition func(down bool)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.ShortcutRecordingActive = active
	if active {
		m.FnRecordingObserver = onFnTransition
	} else {
		m.FnRecordingObserver = nil
	}
}

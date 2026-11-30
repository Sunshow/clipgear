package platform

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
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
	secrets       map[string][]byte
	LastWrite          WrittenClipboard
	PasteCalls         int
	SimulatedCmdV      bool
	SettingsWindowOpen bool
}

var (
	_ ClipboardProvider = (*MockPlatform)(nil)
	_ AppDetector       = (*MockPlatform)(nil)
	_ WindowIntegration = (*MockPlatform)(nil)
	_ CredentialStore   = (*MockPlatform)(nil)
)

func NewMockPlatform() *MockPlatform {
	return &MockPlatform{
		watchCh:       make(chan RawSnapshot, 32),
		frontmost:     AppInfo{BundleID: "com.apple.Terminal", Name: "Terminal"},
		accessibility: true,
		secrets:       make(map[string][]byte),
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
	m.mu.Lock()
	defer m.mu.Unlock()
	clonedFormats := make([]FormatData, len(formats))
	for i, f := range formats {
		clonedFormats[i] = FormatData{UTI: f.UTI, Bytes: slices.Clone(f.Bytes)}
	}
	m.LastWrite = WrittenClipboard{
		Formats:       clonedFormats,
		FileURLs:      slices.Clone(fileURLs),
		MarkSelfWrite: markSelfWrite,
	}
	return nil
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
	m.mu.Lock()
	defer m.mu.Unlock()
	m.PasteCalls++
	m.SimulatedCmdV = simulateCmdV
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

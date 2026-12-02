package platform

import (
	"context"
	"errors"
	"image"
	"net/url"
	"strings"

	"clipgear/pkg/model"
)

const SyncKeychainService = "com.sunshow.clipgear.sync"

var ErrSecretNotFound = errors.New("secret not found")

type FormatData struct {
	UTI   string
	Bytes []byte
}

type RawSnapshot struct {
	ChangeCount int64
	Formats     []FormatData
	FileURLs    []string
	IsSensitive bool
	IsSelfWrite bool
}

type AppInfo struct {
	BundleID string
	Name     string
}

type PopupPosition string

const (
	PositionTray   PopupPosition = "tray"
	PositionCursor PopupPosition = "cursor"
	PositionCenter PopupPosition = "center"
)

type ClipboardProvider interface {
	WatchChanges(ctx context.Context, pollIntervalMs int) (<-chan RawSnapshot, error)
	ReadCurrent() (*RawSnapshot, error)
	WriteFormats(formats []FormatData, fileURLs []string, markSelfWrite bool) error
}

type AppDetector interface {
	FrontmostApp() (*AppInfo, error)
	ExtractAppIconPNG(bundleID string) ([]byte, error)
}

type WindowIntegration interface {
	ConfigureFloatingPanel(nativeWindowPtr uintptr) error
	SetSettingsWindowOpen(nativeWindowPtr uintptr, open bool) error
	CapturePreviousApp(selfBundleID string) error
	ComputePopupOrigin(pos PopupPosition, winWidth, winHeight int) (x int, y int, err error)
	IsAccessibilityTrusted(promptUser bool) bool
	OpenAccessibilitySettings() error
	SetLaunchAtLogin(enabled bool) error
	RestoreFocusAndPaste(simulateCmdV bool) error
}

type CredentialStore interface {
	SetSecret(account string, secret []byte) error
	GetSecret(account string) ([]byte, error)
	DeleteSecret(account string) error
}

type CapturedDisplay struct {
	LogicalX    int
	LogicalY    int
	LogicalW    int
	LogicalH    int
	PhysX       int
	PhysY       int
	ScaleFactor float64
	Image       *image.NRGBA
	Windows     []model.ScreenshotWindowRect
}

type CapturedWindow struct {
	ID          uint64
	ScaleFactor float64
	Image       *image.NRGBA
}

type ScreenCapturer interface {
	IsScreenCaptureTrusted() bool
	RequestScreenCapturePermission() bool
	OpenScreenCaptureSettings() error
	CaptureActiveDisplay() (*CapturedDisplay, error)
	CaptureWindow(windowID uint64) (*CapturedWindow, error)
	ConfigureScreenshotWindow(nativeWindowPtr uintptr, display *CapturedDisplay) error
}

type InputSourceManager interface {
	ListInputSources() ([]model.InputSourceInfo, error)
	SelectInputSource(nativeWindowPtr uintptr, sourceID string) error
}

func NormalizeServerURL(serverURL string) string {
	s := strings.TrimSpace(serverURL)
	if s == "" {
		return ""
	}
	u, err := url.Parse(s)
	if err == nil && u.Scheme != "" && u.Host != "" {
		u.Scheme = strings.ToLower(u.Scheme)
		u.Host = strings.ToLower(u.Host)
		u.Path = strings.TrimRight(u.Path, "/")
		u.RawPath = ""
		u.RawQuery = ""
		u.Fragment = ""
		return u.String()
	}
	return strings.TrimRight(strings.ToLower(s), "/")
}

func FormatCredentialAccount(serverURL, userID string) string {
	return NormalizeServerURL(serverURL) + "|" + strings.TrimSpace(userID)
}

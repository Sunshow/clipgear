package platform

import "context"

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
	CapturePreviousApp(selfBundleID string) error
	ComputePopupOrigin(pos PopupPosition, winWidth, winHeight int) (x int, y int, err error)
	IsAccessibilityTrusted(promptUser bool) bool
	OpenAccessibilitySettings() error
	SetLaunchAtLogin(enabled bool) error
	RestoreFocusAndPaste(simulateCmdV bool) error
}

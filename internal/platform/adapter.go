package platform

import (
	"context"
	"errors"
	"image"
	"net/url"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"

	"clipgear/pkg/model"
)

const SyncKeychainService = "com.sunshow.clipgear.sync"

var ErrSecretNotFound = errors.New("secret not found")
var ErrClipboardChanged = errors.New("剪贴板内容已更改")

type FormatData struct {
	UTI   string
	Bytes []byte
}

type RawSnapshot struct {
	ChangeCount int64
	IsEmpty     bool // No native formats, including ones ClipGear cannot decode.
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
	// WriteFormatsIfUnchanged checks the sequence immediately before replacement and returns the new sequence.
	// An empty replacement with a non-negative expected sequence restores an empty clipboard.
	WriteFormatsIfUnchanged(expected int64, formats []FormatData, fileURLs []string, markSelfWrite bool) (int64, error)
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

type PasteSubmitter interface {
	RestoreFocusAndPasteWithOptions(simulateCmdV bool, autoSubmit bool) error
}

type DirectPhraseTyper interface {
	// Only (false, nil) requests a clipboard fallback. No input may have been sent in that case.
	TryTypePhrase(text string, autoSubmit bool) (bool, error)
}

// Control characters such as Tab and Return have editing or submit semantics in some targets.
// Longer phrases are more reliably delivered as a single paste.
func CanTypePhraseAsUnicode(text string, maxUnits int) bool {
	if text == "" || !utf8.ValidString(text) {
		return false
	}
	units := 0
	for _, r := range text {
		units += utf16.RuneLen(r)
		if units > maxUnits || unicode.IsControl(r) || r == '\u2028' || r == '\u2029' {
			return false
		}
	}
	return true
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
	CurrentInputSource(nativeWindowPtr uintptr) (string, error)
	SelectInputSource(nativeWindowPtr uintptr, sourceID string) error
}

type SleepInhibitor interface {
	SetPreventSleep(active bool, preventDisplay bool) error
}

type WindowLayoutController interface {
	PerformWindowAction(action model.WindowAction, opts model.WindowActionOptions) (model.WindowActionResult, error)
}

// GlobalShortcutProvider allows a platform adapter to take over individual global shortcut registration.
type GlobalShortcutProvider interface {
	HandlesGlobalShortcuts() bool
	RegisterGlobalShortcut(shortcut string, actionID string, callback func()) error
	UnregisterGlobalShortcut(shortcut string, actionID string) error
}

type PortalShortcutSpec struct {
	PortalID         string
	Description      string
	PreferredTrigger string
	Callback         func()
}

// PortalGlobalShortcutManager allows a Linux Wayland platform adapter to register named
// global shortcuts through org.freedesktop.portal.GlobalShortcuts (matching WeChat Linux 4.x).
type PortalGlobalShortcutManager interface {
	UsesPortalGlobalShortcuts() bool
	SyncPortalGlobalShortcuts(specs []PortalShortcutSpec) error
	GetGlobalShortcutsPortalStatus() model.GlobalShortcutsPortalStatus
	ConfigurePortalGlobalShortcuts() error
	SetOnPortalShortcutsChanged(fn func())
}

// InputSourcesMatch checks whether the active input source state already satisfies targetID.
// Supports exact IDs (macOS TIS IDs) as well as Windows composite tokens ("winstate:<hkl>:<open>:<conv>").
func InputSourcesMatch(currentID, targetID string) bool {
	cur := strings.TrimSpace(currentID)
	tgt := strings.TrimSpace(targetID)
	if cur == "" || tgt == "" {
		return false
	}
	if cur == tgt {
		return true
	}

	curLower := strings.ToLower(cur)
	tgtLower := strings.ToLower(tgt)

	if strings.HasPrefix(curLower, "hkl:") && strings.HasPrefix(tgtLower, "hkl:") {
		cVal, err1 := strconv.ParseUint(strings.TrimSpace(cur[4:]), 16, 32)
		tVal, err2 := strconv.ParseUint(strings.TrimSpace(tgt[4:]), 16, 32)
		return err1 == nil && err2 == nil && uint32(cVal) == uint32(tVal)
	}

	if strings.HasPrefix(curLower, "winstate:") {
		parts := strings.Split(cur[len("winstate:"):], ":")
		if len(parts) < 2 {
			return false
		}
		hklVal64, err := strconv.ParseUint(strings.TrimSpace(parts[0]), 16, 32)
		if err != nil {
			return false
		}
		hklVal := uint32(hklVal64)
		langPrimary := hklVal & 0x03FF
		openToken := strings.TrimSpace(parts[1])
		hasOpen := openToken == "0" || openToken == "1"
		isOpen := openToken == "1"

		switch tgtLower {
		case "win:en":
			if langPrimary == 0x09 {
				return true
			}
			return hasOpen && !isOpen
		case "win:zh":
			return langPrimary == 0x04 && (!hasOpen || isOpen)
		}

		if strings.HasPrefix(tgtLower, "hkl:") {
			tVal64, err := strconv.ParseUint(strings.TrimSpace(tgt[4:]), 16, 32)
			if err != nil {
				return false
			}
			return hklVal == uint32(tVal64)
		}
	}

	// Linux Fcitx5 composite state tokens: "fcitxstate:<state>:<imName>" where state is "1" (inactive/ASCII) or "2" (active).
	if strings.HasPrefix(curLower, "fcitxstate:") {
		parts := strings.SplitN(cur[len("fcitxstate:"):], ":", 2)
		stateTok := strings.TrimSpace(parts[0])
		imName := ""
		if len(parts) == 2 {
			imName = strings.TrimSpace(parts[1])
		}
		switch tgtLower {
		case "fcitx:en", "fcitx:inactive":
			return stateTok == "1" || strings.HasPrefix(strings.ToLower(imName), "keyboard-")
		case "fcitx:zh", "fcitx:active":
			return stateTok == "2" && !strings.HasPrefix(strings.ToLower(imName), "keyboard-")
		}
		if strings.HasPrefix(tgtLower, "fcitxim:") {
			wantIM := strings.TrimSpace(tgt[len("fcitxim:"):])
			return strings.EqualFold(imName, wantIM)
		}
	}

	return false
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

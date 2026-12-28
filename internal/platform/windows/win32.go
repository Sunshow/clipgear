//go:build windows

package windows

import (
	"unsafe"

	xwin "golang.org/x/sys/windows"
)

var (
	modUser32   = xwin.NewLazySystemDLL("user32.dll")
	modKernel32 = xwin.NewLazySystemDLL("kernel32.dll")
	modGdi32    = xwin.NewLazySystemDLL("gdi32.dll")
	modShell32  = xwin.NewLazySystemDLL("shell32.dll")
	modDwmapi   = xwin.NewLazySystemDLL("dwmapi.dll")
	modShcore   = xwin.NewLazySystemDLL("shcore.dll")
	modAdvapi32 = xwin.NewLazySystemDLL("advapi32.dll")
	modVersion  = xwin.NewLazySystemDLL("version.dll")
	modImm32    = xwin.NewLazySystemDLL("imm32.dll")

	// Clipboard (user32)
	procGetClipboardSequenceNumber = modUser32.NewProc("GetClipboardSequenceNumber")
	procCountClipboardFormats      = modUser32.NewProc("CountClipboardFormats")
	procOpenClipboard              = modUser32.NewProc("OpenClipboard")
	procCloseClipboard             = modUser32.NewProc("CloseClipboard")
	procEmptyClipboard             = modUser32.NewProc("EmptyClipboard")
	procIsClipboardFormatAvailable = modUser32.NewProc("IsClipboardFormatAvailable")
	procGetClipboardData           = modUser32.NewProc("GetClipboardData")
	procSetClipboardData           = modUser32.NewProc("SetClipboardData")
	procRegisterClipboardFormatW   = modUser32.NewProc("RegisterClipboardFormatW")

	// Global memory & power (kernel32)
	procGlobalAlloc        = modKernel32.NewProc("GlobalAlloc")
	procGlobalFree         = modKernel32.NewProc("GlobalFree")
	procGlobalLock         = modKernel32.NewProc("GlobalLock")
	procGlobalUnlock       = modKernel32.NewProc("GlobalUnlock")
	procGlobalSize         = modKernel32.NewProc("GlobalSize")
	procGetCurrentTID      = modKernel32.NewProc("GetCurrentThreadId")
	procPowerCreateRequest = modKernel32.NewProc("PowerCreateRequest")
	procPowerSetRequest    = modKernel32.NewProc("PowerSetRequest")
	procPowerClearRequest  = modKernel32.NewProc("PowerClearRequest")

	// Window, focus, monitor, input, icons (user32)
	procGetForegroundWindow      = modUser32.NewProc("GetForegroundWindow")
	procSetForegroundWindow      = modUser32.NewProc("SetForegroundWindow")
	procBringWindowToTop         = modUser32.NewProc("BringWindowToTop")
	procIsWindow                 = modUser32.NewProc("IsWindow")
	procIsWindowVisible          = modUser32.NewProc("IsWindowVisible")
	procIsIconic                 = modUser32.NewProc("IsIconic")
	procIsZoomed                 = modUser32.NewProc("IsZoomed")
	procShowWindow               = modUser32.NewProc("ShowWindow")
	procShowWindowAsync          = modUser32.NewProc("ShowWindowAsync")
	procSetWindowPos             = modUser32.NewProc("SetWindowPos")
	procGetWindow                = modUser32.NewProc("GetWindow")
	procGetWindowLongPtrW        = modUser32.NewProc("GetWindowLongPtrW")
	procSetWindowLongPtrW        = modUser32.NewProc("SetWindowLongPtrW")
	procGetWindowThreadProcessId = modUser32.NewProc("GetWindowThreadProcessId")
	procAttachThreadInput        = modUser32.NewProc("AttachThreadInput")
	procEnumChildWindows         = modUser32.NewProc("EnumChildWindows")
	procGetCursorPos             = modUser32.NewProc("GetCursorPos")
	procMonitorFromPoint         = modUser32.NewProc("MonitorFromPoint")
	procGetMonitorInfoW          = modUser32.NewProc("GetMonitorInfoW")
	procEnumDisplayMonitors      = modUser32.NewProc("EnumDisplayMonitors")
	procSendInput                = modUser32.NewProc("SendInput")
	procGetAsyncKeyState         = modUser32.NewProc("GetAsyncKeyState")
	procPrivateExtractIconsW     = modUser32.NewProc("PrivateExtractIconsW")
	procDestroyIcon              = modUser32.NewProc("DestroyIcon")
	procGetIconInfo              = modUser32.NewProc("GetIconInfo")
	procGetDC                    = modUser32.NewProc("GetDC")
	procReleaseDC                = modUser32.NewProc("ReleaseDC")
	procEnumWindows              = modUser32.NewProc("EnumWindows")
	procGetWindowRect            = modUser32.NewProc("GetWindowRect")
	procGetWindowTextLengthW     = modUser32.NewProc("GetWindowTextLengthW")
	procGetWindowTextW           = modUser32.NewProc("GetWindowTextW")
	procGetClassNameW            = modUser32.NewProc("GetClassNameW")
	procPrintWindow              = modUser32.NewProc("PrintWindow")
	procGetKeyboardLayoutList    = modUser32.NewProc("GetKeyboardLayoutList")
	procGetKeyboardLayout        = modUser32.NewProc("GetKeyboardLayout")
	procActivateKeyboardLayout   = modUser32.NewProc("ActivateKeyboardLayout")
	procPostMessageW             = modUser32.NewProc("PostMessageW")
	procPostThreadMessageW       = modUser32.NewProc("PostThreadMessageW")
	procGetMessageW              = modUser32.NewProc("GetMessageW")
	procTranslateMessage         = modUser32.NewProc("TranslateMessage")
	procDispatchMessageW         = modUser32.NewProc("DispatchMessageW")
	procSetWindowsHookExW        = modUser32.NewProc("SetWindowsHookExW")
	procUnhookWindowsHookEx      = modUser32.NewProc("UnhookWindowsHookEx")
	procCallNextHookEx           = modUser32.NewProc("CallNextHookEx")
	procReleaseCapture           = modUser32.NewProc("ReleaseCapture")
	procSendMessageTimeoutW      = modUser32.NewProc("SendMessageTimeoutW")

	// Kernel32 locale
	procGetLocaleInfoW = modKernel32.NewProc("GetLocaleInfoW")

	// IMM32 (imm32)
	procImmGetContext          = modImm32.NewProc("ImmGetContext")
	procImmReleaseContext      = modImm32.NewProc("ImmReleaseContext")
	procImmGetOpenStatus       = modImm32.NewProc("ImmGetOpenStatus")
	procImmSetOpenStatus       = modImm32.NewProc("ImmSetOpenStatus")
	procImmGetConversionStatus = modImm32.NewProc("ImmGetConversionStatus")
	procImmSetConversionStatus = modImm32.NewProc("ImmSetConversionStatus")
	procImmGetDefaultIMEWnd    = modImm32.NewProc("ImmGetDefaultIMEWnd")

	// GDI (gdi32)
	procGetObjectW             = modGdi32.NewProc("GetObjectW")
	procGetDIBits              = modGdi32.NewProc("GetDIBits")
	procCreateCompatibleDC     = modGdi32.NewProc("CreateCompatibleDC")
	procCreateCompatibleBitmap = modGdi32.NewProc("CreateCompatibleBitmap")
	procSelectObject           = modGdi32.NewProc("SelectObject")
	procBitBlt                 = modGdi32.NewProc("BitBlt")
	procDeleteDC               = modGdi32.NewProc("DeleteDC")
	procDeleteObject           = modGdi32.NewProc("DeleteObject")

	// Shell (shell32)
	procDragQueryFileW   = modShell32.NewProc("DragQueryFileW")
	procSHAppBarMessage  = modShell32.NewProc("SHAppBarMessage")
	procSHGetFileInfoW   = modShell32.NewProc("SHGetFileInfoW")

	// DWM & Shcore (dwmapi / shcore)
	procDwmSetWindowAttribute = modDwmapi.NewProc("DwmSetWindowAttribute")
	procDwmGetWindowAttribute = modDwmapi.NewProc("DwmGetWindowAttribute")
	procGetDpiForMonitor      = modShcore.NewProc("GetDpiForMonitor")

	// Credential Manager (advapi32)
	procCredWriteW  = modAdvapi32.NewProc("CredWriteW")
	procCredReadW   = modAdvapi32.NewProc("CredReadW")
	procCredDeleteW = modAdvapi32.NewProc("CredDeleteW")
	procCredFree    = modAdvapi32.NewProc("CredFree")

	// PE Version Info (version.dll)
	procGetFileVersionInfoSizeW = modVersion.NewProc("GetFileVersionInfoSizeW")
	procGetFileVersionInfoW     = modVersion.NewProc("GetFileVersionInfoW")
	procVerQueryValueW          = modVersion.NewProc("VerQueryValueW")
)

const (
	cfDIB         = 8
	cfUnicodeText = 13
	cfHDrop       = 15
	cfDIBV5       = 17

	gmemMoveable = 0x0002

	swMaximize = 3
	swShow     = 5
	swMinimize = 6
	swRestore  = 9

	gwOwner = 4

	hwndTopmost = ^uintptr(0) // (HWND)-1

	swpNoSize       = 0x0001
	swpNoMove       = 0x0002
	swpNoZOrder     = 0x0004
	swpNoActivate   = 0x0010
	swpFrameChanged = 0x0020
	swpShowWindow   = 0x0040

	gwlStyle      = -16
	wsMaximizeBox = 0x00010000
	wsMinimizeBox = 0x00020000
	wsThickFrame  = 0x00040000
	wsCaption     = 0x00C00000
	wsDisabled    = 0x08000000

	gwlExStyle      = -20
	wsExTransparent = 0x00000020
	wsExToolWindow  = 0x00000080
	wsExAppWindow   = 0x00040000
	wsExLayered     = 0x00080000
	wsExNoActivate  = 0x08000000

	dwmwaExtendedFrameBounds    = 9
	dwmwaCloaked                = 14
	dwmwaWindowCornerPreference = 33
	dwmwaBorderColor            = 34
	dwmwcpDoNotRound            = 1
	dwmwcpRound                 = 2
	dwmColorNone                = 0xFFFFFFFE

	srccopy             = 0x00CC0020
	captureBlt          = 0x40000000
	pwRenderFullContent = 0x00000002

	monitorDefaultToNearest = 0x00000002
	mdtEffectiveDPI         = 0

	abmGetTaskbarPos = 0x00000005
	abeLeft          = 0
	abeTop           = 1
	abeRight         = 2
	abeBottom        = 3

	shgfiIcon      = 0x000000100
	shgfiLargeIcon = 0x000000000

	inputKeyboard    = 1
	keyeventfKeyUp   = 0x0002
	keyeventfUnicode = 0x0004

	vkLButton  = 0x01
	vkReturn   = 0x0D
	vkShift    = 0x10
	vkControl  = 0x11
	vkMenu     = 0x12 // Alt
	vkV        = 0x56
	vkLWin     = 0x5B
	vkRWin     = 0x5C
	vkLShift   = 0xA0
	vkRShift   = 0xA1
	vkLControl = 0xA2
	vkRControl = 0xA3
	vkLMenu    = 0xA4
	vkRMenu    = 0xA5

	wmNCLButtonDown = 0x00A1
	wmQuit          = 0x0012
	wmKeyDown       = 0x0100
	wmKeyUp         = 0x0101
	wmSysKeyDown    = 0x0104
	wmSysKeyUp      = 0x0105
	whKeyboardLL    = 13
	llkhfInjected   = 0x00000010
	htCaption       = 2

	credTypeGeneric         = 1
	credPersistLocalMachine = 2
	credMaxBlobSize         = 5 * 512 // CRED_MAX_CREDENTIAL_BLOB_SIZE = 2560

	powerRequestContextVersion      = 0
	powerRequestContextSimpleString = 0x00000001
	powerRequestDisplayRequired     = 0
	powerRequestSystemRequired      = 1
	powerRequestExecutionRequired   = 3
)

type winPoint struct {
	X int32
	Y int32
}

type winRect struct {
	Left   int32
	Top    int32
	Right  int32
	Bottom int32
}

type monitorInfo struct {
	CbSize    uint32
	RcMonitor winRect
	RcWork    winRect
	DwFlags   uint32
}

type appBarData struct {
	CbSize           uint32
	HWnd             uintptr
	UCallbackMessage uint32
	UEdge            uint32
	Rc               winRect
	LParam           uintptr
}

type shFileInfoW struct {
	HIcon         uintptr
	IIcon         int32
	DwAttributes  uint32
	SzDisplayName [260]uint16
	SzTypeName    [80]uint16
}

type iconInfo struct {
	FIcon    int32
	XHotspot uint32
	YHotspot uint32
	HbmMask  uintptr
	HbmColor uintptr
}

type gdiBitmap struct {
	BmType       int32
	BmWidth      int32
	BmHeight     int32
	BmWidthBytes int32
	BmPlanes     uint16
	BmBitsPixel  uint16
	BmBits       uintptr
}

type bitmapInfoHeader struct {
	BiSize          uint32
	BiWidth         int32
	BiHeight        int32
	BiPlanes        uint16
	BiBitCount      uint16
	BiCompression   uint32
	BiSizeImage     uint32
	BiXPelsPerMeter int32
	BiYPelsPerMeter int32
	BiClrUsed       uint32
	BiClrImportant  uint32
}

type keybdInput struct {
	WVk         uint16
	WScan       uint16
	DwFlags     uint32
	Time        uint32
	DwExtraInfo uintptr
}

// keyboardInputRecord matches Win32 INPUT (sizeof = 40 on 64-bit, 28 on 32-bit).
type keyboardInputRecord struct {
	Type uint32
	Ki   keybdInput
	Pad  [8]byte
}

type credentialW struct {
	Flags              uint32
	Type               uint32
	TargetName         *uint16
	Comment            *uint16
	LastWritten        xwin.Filetime
	CredentialBlobSize uint32
	CredentialBlob     *byte
	Persist            uint32
	AttributeCount     uint32
	Attributes         uintptr
	TargetAlias        *uint16
	UserName           *uint16
}

// powerReasonContext matches Win32 REASON_CONTEXT (sizeof = 32 on 64-bit, 24 on 32-bit).
type powerReasonContext struct {
	Version            uint32
	Flags              uint32
	SimpleReasonString *uint16
	_                  uint32
	_                  uint32
	_                  uintptr
}

func makeKeyInput(vk uint16, keyUp bool) keyboardInputRecord {
	var flags uint32
	if keyUp {
		flags = keyeventfKeyUp
	}
	return keyboardInputRecord{
		Type: inputKeyboard,
		Ki: keybdInput{
			WVk:     vk,
			DwFlags: flags,
		},
	}
}

func isKeyDown(vk int) bool {
	ret, _, _ := procGetAsyncKeyState.Call(uintptr(vk))
	return (uint16(ret) & 0x8000) != 0
}

func registerClipboardFormat(name string) uint32 {
	ptr, err := xwin.UTF16PtrFromString(name)
	if err != nil {
		return 0
	}
	id, _, _ := procRegisterClipboardFormatW.Call(uintptr(unsafe.Pointer(ptr)))
	return uint32(id)
}

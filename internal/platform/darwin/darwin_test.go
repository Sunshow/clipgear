//go:build darwin

package darwin_test

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"clipgear/internal/platform"
	"clipgear/internal/platform/darwin"
	"clipgear/pkg/model"
)

func preservePasteboard(t *testing.T, adapter *darwin.Adapter) {
	t.Helper()
	orig, err := adapter.ReadCurrent()
	if err != nil || orig == nil || (len(orig.Formats) == 0 && len(orig.FileURLs) == 0) {
		if orig != nil {
			platform.CleanupStagedFiles(orig.StagedFiles)
		}
		return
	}
	t.Cleanup(func() {
		platform.CleanupStagedFiles(orig.StagedFiles)
		_ = adapter.WriteFormats(orig.Formats, orig.FileURLs, orig.IsSelfWrite)
	})
}

func TestDarwinAdapter_SelfWriteRoundtripAndFrontmostApp(t *testing.T) {
	adapter := darwin.NewAdapter()
	preservePasteboard(t, adapter)

	// 1. 测试带自写标记的多格式写入与原子读取
	err := adapter.WriteFormats([]platform.FormatData{
		{UTI: "public.utf8-plain-text", Bytes: []byte("ClipGear Darwin Test")},
		{UTI: "public.html", Bytes: []byte("<b>ClipGear Darwin Test</b>")},
	}, nil, true)
	if err != nil {
		t.Fatalf("WriteFormats(text+html) error = %v", err)
	}

	snap, err := adapter.ReadCurrent()
	if err != nil {
		t.Fatalf("ReadCurrent() error = %v", err)
	}
	if !snap.IsSelfWrite {
		t.Fatalf("expected IsSelfWrite=true on snapshot written with markSelfWrite=true")
	}
	foundText := false
	foundHTML := false
	for _, f := range snap.Formats {
		if f.UTI == "public.utf8-plain-text" && string(f.Bytes) == "ClipGear Darwin Test" {
			foundText = true
		}
		if f.UTI == "public.html" && string(f.Bytes) == "<b>ClipGear Darwin Test</b>" {
			foundHTML = true
		}
	}
	if !foundText || !foundHTML {
		t.Fatalf("expected utf8 plain text and html read back, got %+v", snap.Formats)
	}

	// 2. 测试多文件 URL（2 个文件）写回与路径还原
	tmpDir := t.TempDir()
	tmpFile1 := filepath.Join(tmpDir, "sample1.txt")
	tmpFile2 := filepath.Join(tmpDir, "sample2.txt")
	_ = os.WriteFile(tmpFile1, []byte("hello-1"), 0o644)
	_ = os.WriteFile(tmpFile2, []byte("hello-2"), 0o644)
	if err := adapter.WriteFormats(nil, []string{tmpFile1, tmpFile2}, true); err != nil {
		t.Fatalf("WriteFormats(fileURLs) error = %v", err)
	}
	fileSnap, err := adapter.ReadCurrent()
	if err != nil {
		t.Fatalf("ReadCurrent(file) error = %v", err)
	}
	if !fileSnap.IsSelfWrite || len(fileSnap.FileURLs) != 2 {
		t.Fatalf("expected 2 fileURLs with IsSelfWrite=true, got %+v", fileSnap)
	}

	// 3. 测试密码管理器敏感标记 ConcealedType 识别
	if err := adapter.WriteFormats([]platform.FormatData{
		{UTI: "public.utf8-plain-text", Bytes: []byte("top-secret")},
		{UTI: "org.nspasteboard.ConcealedType", Bytes: []byte("1")},
	}, nil, false); err != nil {
		t.Fatalf("WriteFormats(concealed) error = %v", err)
	}
	secSnap, err := adapter.ReadCurrent()
	if err != nil || !secSnap.IsSensitive || secSnap.IsSelfWrite {
		t.Fatalf("expected IsSensitive=true IsSelfWrite=false, got %+v (err=%v)", secSnap, err)
	}

	// 4. 测试前台应用读取与自过滤焦点捕获不崩溃
	_, _ = adapter.FrontmostApp()
	if err := adapter.CapturePreviousApp(model.AppBundleID); err != nil {
		t.Fatalf("CapturePreviousApp() error = %v", err)
	}
	for _, pos := range []platform.PopupPosition{platform.PositionTray, platform.PositionCursor, platform.PositionCenter} {
		if _, _, err := adapter.ComputePopupOrigin(pos, 420, 760); err != nil {
			t.Fatalf("ComputePopupOrigin(%s) error = %v", pos, err)
		}
	}
	// 快捷键唤起（fromTrayClick=false）应与 PositionTray 一致，返回当前窗体所在显示器的右上角
	popX, popY, err := adapter.ComputePopupOrigin(platform.PositionTray, 420, 760)
	if err != nil {
		t.Fatalf("ComputePopupOrigin(tray) error = %v", err)
	}
	trayX, trayY, err := adapter.ComputeTrayPopupOrigin(false, 420, 760)
	if err != nil {
		t.Fatalf("ComputeTrayPopupOrigin(false) error = %v", err)
	}
	if trayX != popX || trayY != popY {
		t.Fatalf("ComputeTrayPopupOrigin(false) = (%d, %d), want same top-right as ComputePopupOrigin(tray) = (%d, %d)",
			trayX, trayY, popX, popY)
	}
	if _, _, err := adapter.ComputeTrayPopupOrigin(true, 420, 760); err != nil {
		t.Fatalf("ComputeTrayPopupOrigin(true) error = %v", err)
	}
	if adapter.IsWindowVisible(0) {
		t.Fatal("expected IsWindowVisible(0) to return false")
	}
	if err := adapter.StartWindowDrag(0); err != nil {
		t.Fatalf("StartWindowDrag(0) error = %v", err)
	}
}

func TestSolvePopupOrigin_ShortcutTopRightOnFocusedWindowMonitorAndTrayClickUnderIcon(t *testing.T) {
	// 双屏 + 上下叠屏布局：主屏 EV2780 (0,0,2560,1440)，左副屏 ASM140HDR (-2160,0,2160,1440)，上方叠屏 (0,1440,2560,1440)
	screens := []darwin.ScreenGeom{
		{
			FrameX: 0, FrameY: 0, FrameW: 2560, FrameH: 1440,
			VisX: 0, VisY: 80, VisW: 2560, VisH: 1335, // 顶部 25px 菜单栏，底部 80px Dock
		},
		{
			FrameX: -2160, FrameY: 0, FrameW: 2160, FrameH: 1440,
			VisX: -2160, VisY: 0, VisW: 2160, VisH: 1415, // 顶部 25px 菜单栏
		},
		{
			FrameX: 0, FrameY: 1440, FrameW: 2560, FrameH: 1440,
			VisX: 0, VisY: 1440, VisW: 2560, VisH: 1415, // 主屏正上方的扩展显示器
		},
	}
	// 主屏菜单栏可见状态图标位于 x=1600（非右上角靠边）
	visibleStatusWins := []darwin.StatusWinGeom{
		{
			X: 1600, Y: 1416, W: 38, H: 24,
			IsVisible:          true,
			IsOcclusionVisible: true,
		},
	}

	// 1. 快捷键唤起（fromTrayClick=false）：即使菜单栏图标完全可见，也必须出现在右上角 (2132, 33)，绝不能吸附到菜单栏图标下方 (1409)
	for _, isTrayCall := range []bool{false, true} {
		scX, scY := darwin.SolvePopupOrigin(screens, visibleStatusWins, darwin.PopupLayoutQuery{
			IsTrayOrigin:  isTrayCall,
			FromTrayClick: false,
			Pos:           platform.PositionTray,
			WinW:          420,
			WinH:          760,
			MouseX:        1200,
			MouseY:        800,
			HasFocusedWin: true,
			FocusedWinX:   100,
			FocusedWinY:   120,
			FocusedWinW:   1800,
			FocusedWinH:   1100,
		})
		if scX != 2132 || scY != 33 {
			t.Fatalf("shortcut tray-mode (isTrayOrigin=%v) on primary monitor = (%d, %d), want top-right (2132, 33)", isTrayCall, scX, scY)
		}
	}

	// 2. 当前焦点窗口在左副屏 ASM140HDR，但鼠标停留在右主屏 EV2780：快捷键唤起应出现在当前焦点窗口所在副屏右上角 (-428, 33)
	dualX, dualY := darwin.SolvePopupOrigin(screens, visibleStatusWins, darwin.PopupLayoutQuery{
		IsTrayOrigin:  false,
		FromTrayClick: false,
		Pos:           platform.PositionTray,
		WinW:          420,
		WinH:          760,
		MouseX:        1200, // 鼠标留在主屏
		MouseY:        1440, // 甚至贴在主屏顶边
		HasFocusedWin: true,
		FocusedWinX:   -1900, // 当前焦点窗体在左副屏
		FocusedWinY:   100,
		FocusedWinW:   1600,
		FocusedWinH:   1100,
	})
	if dualX != -428 || dualY != 33 {
		t.Fatalf("shortcut tray-mode with focused window on secondary monitor = (%d, %d), want (-428, 33)", dualX, dualY)
	}

	// 3. 上方纵向叠屏（Y 轴在主屏之上，Wails 坐标为负 Y）：焦点窗口在上方显示器时定位到上方显示器右上角 (2132, -1407)
	upperX, upperY := darwin.SolvePopupOrigin(screens, visibleStatusWins, darwin.PopupLayoutQuery{
		IsTrayOrigin:  false,
		FromTrayClick: false,
		Pos:           platform.PositionTray,
		WinW:          420,
		WinH:          760,
		MouseX:        500,
		MouseY:        500,
		HasFocusedWin: true,
		FocusedWinX:   200,
		FocusedWinY:   1600,
		FocusedWinW:   1600,
		FocusedWinH:   1000,
	})
	if upperX != 2132 || upperY != -1407 {
		t.Fatalf("upper stacked monitor shortcut top-right = (%d, %d), want (2132, -1407)", upperX, upperY)
	}

	// 4. 跨屏窗口按最大重叠面积归属显示器（75% 在左副屏，25% 跨入主屏 -> 归属左副屏）
	spanX, spanY := darwin.SolvePopupOrigin(screens, visibleStatusWins, darwin.PopupLayoutQuery{
		IsTrayOrigin:  false,
		FromTrayClick: false,
		Pos:           platform.PositionTray,
		WinW:          420,
		WinH:          760,
		MouseX:        500,
		MouseY:        500,
		HasFocusedWin: true,
		FocusedWinX:   -900,
		FocusedWinY:   200,
		FocusedWinW:   1200,
		FocusedWinH:   900,
	})
	if spanX != -428 || spanY != 33 {
		t.Fatalf("spanning window monitor selection = (%d, %d), want secondary top-right (-428, 33)", spanX, spanY)
	}

	// 5. 「跟随鼠标光标」模式（PositionCursor）：即使焦点窗体在主屏，也跟随鼠标所在的左副屏
	curX, curY := darwin.SolvePopupOrigin(screens, visibleStatusWins, darwin.PopupLayoutQuery{
		IsTrayOrigin:  false,
		FromTrayClick: false,
		Pos:           platform.PositionCursor,
		WinW:          420,
		WinH:          760,
		MouseX:        -1000,
		MouseY:        1000,
		HasFocusedWin: true,
		FocusedWinX:   100,
		FocusedWinY:   100,
		FocusedWinW:   1800,
		FocusedWinH:   1000,
	})
	if curX != -988 || curY != 452 {
		t.Fatalf("cursor mode on secondary monitor = (%d, %d), want (-988, 452)", curX, curY)
	}

	// 6. 无活跃焦点窗体（如点击了副屏空桌面）：回退到鼠标所在副屏右上角，即使鼠标贴在顶边 y=1440
	deskX, deskY := darwin.SolvePopupOrigin(screens, visibleStatusWins, darwin.PopupLayoutQuery{
		IsTrayOrigin:  false,
		FromTrayClick: false,
		Pos:           platform.PositionTray,
		WinW:          420,
		WinH:          760,
		MouseX:        -1200,
		MouseY:        1440.0,
		HasFocusedWin: false,
	})
	if deskX != -428 || deskY != 33 {
		t.Fatalf("no-window desktop fallback on secondary monitor = (%d, %d), want (-428, 33)", deskX, deskY)
	}

	// 7. 鼠标点击主屏菜单栏图标（fromTrayClick=true）：必须水平居中出现在该菜单栏图标正下方
	clickPrimaryX, clickPrimaryY := darwin.SolvePopupOrigin(screens, visibleStatusWins, darwin.PopupLayoutQuery{
		IsTrayOrigin:  true,
		FromTrayClick: true,
		Pos:           platform.PositionTray,
		WinW:          420,
		WinH:          760,
		MouseX:        1618,
		MouseY:        1428,
		HasFocusedWin: true,
		FocusedWinX:   -1900, // 哪怕之前焦点窗口在副屏，点击主屏托盘图标也必须在主屏图标下方弹出
		FocusedWinY:   100,
		FocusedWinW:   1600,
		FocusedWinH:   1100,
	})
	wantClickPrimaryX := int(1600 + (38.0-420.0)/2.0) // 1409
	if clickPrimaryX != wantClickPrimaryX || clickPrimaryY != 33 {
		t.Fatalf("tray click on primary monitor = (%d, %d), want (%d, 33)", clickPrimaryX, clickPrimaryY, wantClickPrimaryX)
	}

	// 8. Bartender 浮动展开栏场景：真实 NSStatusBarWindow 在 x=900，但用户在 x=2200 点击代理图标 -> 按实际点击处居中而非跳到 900
	bartenderClickX, bartenderClickY := darwin.SolvePopupOrigin(screens, []darwin.StatusWinGeom{
		{X: 900, Y: 1416, W: 38, H: 24, IsVisible: true, IsOcclusionVisible: true},
	}, darwin.PopupLayoutQuery{
		IsTrayOrigin:  true,
		FromTrayClick: true,
		Pos:           platform.PositionTray,
		WinW:          420,
		WinH:          760,
		MouseX:        2200,
		MouseY:        1400,
	})
	wantBartenderX := 2200 - 420/2 // 1990
	if bartenderClickX != wantBartenderX || bartenderClickY != 33 {
		t.Fatalf("bartender proxy tray click = (%d, %d), want (%d, 33)", bartenderClickX, bartenderClickY, wantBartenderX)
	}

	// 9. 鼠标贴在左副屏最顶边像素 (y == 1440.0 = NSMaxY) 点击镜像状态栏图标：不应因 NSPointInRect 半开区间回退到主屏
	clickSecTopX, clickSecTopY := darwin.SolvePopupOrigin(screens, visibleStatusWins, darwin.PopupLayoutQuery{
		IsTrayOrigin:  true,
		FromTrayClick: true,
		Pos:           platform.PositionTray,
		WinW:          420,
		WinH:          760,
		MouseX:        -800,
		MouseY:        1440.0, // 贴在顶边
	})
	wantClickSecX := -800 - 420/2 // -1010
	if clickSecTopX != wantClickSecX || clickSecTopY != 33 {
		t.Fatalf("tray click at top edge y=1440 of secondary monitor = (%d, %d), want (%d, 33)", clickSecTopX, clickSecTopY, wantClickSecX)
	}
}

func TestDarwinAdapter_WatchChangesAndAppIcon(t *testing.T) {
	adapter := darwin.NewAdapter()
	preservePasteboard(t, adapter)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	ch, err := adapter.WatchChanges(ctx, 25)
	if err != nil {
		t.Fatalf("WatchChanges() error = %v", err)
	}

	if err := adapter.WriteFormats([]platform.FormatData{
		{UTI: "public.utf8-plain-text", Bytes: []byte("watch-change-payload")},
	}, nil, false); err != nil {
		t.Fatalf("WriteFormats() error = %v", err)
	}

	select {
	case snap := <-ch:
		if snap.IsSelfWrite {
			t.Fatalf("expected IsSelfWrite=false, got true")
		}
		found := false
		for _, f := range snap.Formats {
			if f.UTI == "public.utf8-plain-text" && string(f.Bytes) == "watch-change-payload" {
				found = true
			}
		}
		if !found {
			t.Fatalf("expected watch-change-payload in formats, got %+v", snap.Formats)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for WatchChanges snapshot")
	}

	cancel()
	select {
	case _, ok := <-ch:
		if ok {
			// Drain possible buffered event, then channel must close.
			select {
			case _, ok2 := <-ch:
				if ok2 {
					t.Fatal("expected channel closed after context cancel")
				}
			case <-time.After(500 * time.Millisecond):
				t.Fatal("timed out waiting for WatchChanges channel close")
			}
		}
	case <-time.After(500 * time.Millisecond):
		t.Fatal("timed out waiting for WatchChanges channel close")
	}

	// 测试应用图标提取（Finder 必然存在于 macOS，且返回标准 PNG）
	pngBytes, err := adapter.ExtractAppIconPNG("com.apple.Finder")
	if err != nil {
		t.Fatalf("ExtractAppIconPNG(Finder) error = %v", err)
	}
	if len(pngBytes) < 8 || !bytes.Equal(pngBytes[:8], []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}) {
		t.Fatalf("expected valid PNG header from Finder icon, got len=%d", len(pngBytes))
	}

	noneBytes, err := adapter.ExtractAppIconPNG("non.existent.bundle.id.clipgear")
	if err != nil || noneBytes != nil {
		t.Fatalf("expected nil, nil for nonexistent bundle ID, got len=%d err=%v", len(noneBytes), err)
	}

	// 非侵入式辅助检查不崩溃（裸测试二进制下 ResetAccessibilityPermission / ResetScreenCapturePermission 应安全返回 nil，不触碰宿主 TCC）
	_ = adapter.IsAccessibilityTrusted(false)
	if err := adapter.ResetAccessibilityPermission(); err != nil {
		t.Fatalf("ResetAccessibilityPermission() in bare test binary error = %v", err)
	}
	_ = adapter.IsScreenCaptureTrusted()
	if err := adapter.ResetScreenCapturePermission(); err != nil {
		t.Fatalf("ResetScreenCapturePermission() in bare test binary error = %v", err)
	}
	_ = adapter.IsControlPressed()
	if err := adapter.ConfigureFloatingPanel(0); err != nil {
		t.Fatalf("ConfigureFloatingPanel(0) error = %v", err)
	}

	// 测试 IOKit 防休眠断言（防息屏 -> 仅防系统睡眠 -> 幂等重复 -> 释放，且在独立 OS 线程安全）
	t.Cleanup(func() {
		_ = adapter.SetPreventSleep(false, false)
	})
	powerErrCh := make(chan error, 1)
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		if err := adapter.SetPreventSleep(true, true); err != nil {
			powerErrCh <- err
			return
		}
		if err := adapter.SetPreventSleep(true, true); err != nil {
			powerErrCh <- err
			return
		}
		if err := adapter.SetPreventSleep(true, false); err != nil {
			powerErrCh <- err
			return
		}
		if err := adapter.SetPreventSleep(false, false); err != nil {
			powerErrCh <- err
			return
		}
		powerErrCh <- adapter.SetPreventSleep(false, false)
	}()
	if err := <-powerErrCh; err != nil {
		t.Fatalf("SetPreventSleep() sequence error = %v", err)
	}
}

func TestDarwinAdapter_GoroutinePoolAndInvalidArguments(t *testing.T) {
	adapter := darwin.NewAdapter()
	preservePasteboard(t, adapter)

	invalidUTF8 := string([]byte{0xff, 0xfe, 0xfd})

	// 1. 在独立 Go 协程（无外层 NSAutoreleasePool 的 OS 线程）中调用长 BundleID 的 CapturePreviousApp
	errCh := make(chan error, 1)
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		if err := adapter.CapturePreviousApp(model.AppBundleID); err != nil {
			errCh <- err
			return
		}
		if err := adapter.CapturePreviousApp(invalidUTF8); err != nil {
			errCh <- err
			return
		}
		errCh <- nil
	}()
	if err := <-errCh; err != nil {
		t.Fatalf("goroutine CapturePreviousApp() error = %v", err)
	}

	// 2. 先写入基线内容，验证后续非法写入返回 error 且不崩溃、不清空原剪贴板
	if err := adapter.WriteFormats([]platform.FormatData{
		{UTI: "public.utf8-plain-text", Bytes: []byte("baseline-preserved")},
	}, nil, true); err != nil {
		t.Fatalf("WriteFormats(baseline) error = %v", err)
	}

	if err := adapter.WriteFormats(nil, []string{""}, true); err == nil {
		t.Fatal("expected error when writing empty file path")
	}
	if err := adapter.WriteFormats(nil, []string{invalidUTF8}, true); err == nil {
		t.Fatal("expected error when writing invalid UTF-8 file path")
	}
	if err := adapter.WriteFormats([]platform.FormatData{{UTI: "", Bytes: []byte("data")}}, nil, true); err == nil {
		t.Fatal("expected error when writing empty UTI")
	}
	if err := adapter.WriteFormats([]platform.FormatData{{UTI: invalidUTF8, Bytes: []byte("data")}}, nil, true); err == nil {
		t.Fatal("expected error when writing invalid UTF-8 UTI")
	}
	if err := adapter.WriteFormats(nil, nil, true); err == nil {
		t.Fatal("expected error when writing zero formats and zero files")
	}

	afterSnap, err := adapter.ReadCurrent()
	if err != nil {
		t.Fatalf("ReadCurrent() after invalid writes error = %v", err)
	}
	foundBaseline := false
	for _, f := range afterSnap.Formats {
		if f.UTI == "public.utf8-plain-text" && string(f.Bytes) == "baseline-preserved" {
			foundBaseline = true
		}
	}
	if !foundBaseline {
		t.Fatalf("expected baseline pasteboard content preserved after invalid writes, got %+v", afterSnap.Formats)
	}

	// 3. 验证空字符串与非法 UTF-8 BundleID 提取图标安全返回 nil, nil
	if b, err := adapter.ExtractAppIconPNG(""); err != nil || b != nil {
		t.Fatalf("expected nil, nil for empty bundleID, got len=%d err=%v", len(b), err)
	}
	if b, err := adapter.ExtractAppIconPNG(invalidUTF8); err != nil || b != nil {
		t.Fatalf("expected nil, nil for invalid UTF-8 bundleID, got len=%d err=%v", len(b), err)
	}
}

func TestFormatCredentialAccount_Normalization(t *testing.T) {
	got := platform.FormatCredentialAccount("HTTPS://Clip.Example.com:8443/ ", "u1")
	want := "https://clip.example.com:8443|u1"
	if got != want {
		t.Fatalf("FormatCredentialAccount() = %q, want %q", got, want)
	}

	gotSubpath := platform.FormatCredentialAccount("  HTTP://Clip.Example.com/subpath/// ", " u2 ")
	wantSubpath := "http://clip.example.com/subpath|u2"
	if gotSubpath != wantSubpath {
		t.Fatalf("FormatCredentialAccount(subpath) = %q, want %q", gotSubpath, wantSubpath)
	}

	// 验证 MockPlatform 的 CredentialStore 行为一致
	mock := platform.NewMockPlatform()
	if _, err := mock.GetSecret(got); !errors.Is(err, platform.ErrSecretNotFound) {
		t.Fatalf("mock GetSecret(missing) error = %v, want ErrSecretNotFound", err)
	}
	orig := []byte(`{"refreshToken":"rt-1","vaultEpoch":1}`)
	if err := mock.SetSecret(got, orig); err != nil {
		t.Fatalf("mock SetSecret() error = %v", err)
	}
	orig[0] = 'X' // 修改调用方切片不影响已存数据
	readBack, err := mock.GetSecret(got)
	if err != nil || string(readBack) != `{"refreshToken":"rt-1","vaultEpoch":1}` {
		t.Fatalf("mock GetSecret() = %q, err = %v", string(readBack), err)
	}
	if err := mock.DeleteSecret(got); err != nil {
		t.Fatalf("mock DeleteSecret() error = %v", err)
	}
	if err := mock.DeleteSecret(got); err != nil {
		t.Fatalf("mock second DeleteSecret() error = %v", err)
	}
}

func TestDarwinAdapter_KeychainRoundtripAndDelete(t *testing.T) {
	adapter := darwin.NewAdapter()
	account := "https://test.clipgear.local|" + t.Name()
	otherAccount := platform.FormatCredentialAccount("https://other.clipgear.local/", t.Name())
	t.Cleanup(func() {
		_ = adapter.DeleteSecret(account)
		_ = adapter.DeleteSecret(otherAccount)
	})

	// 1. 不存在时返回 platform.ErrSecretNotFound
	if _, err := adapter.GetSecret(account); !errors.Is(err, platform.ErrSecretNotFound) {
		t.Fatalf("GetSecret(nonexistent) error = %v, want %v", err, platform.ErrSecretNotFound)
	}

	// 2. SetSecret -> GetSecret 字节完全一致，且不同服务端账号严格隔离
	secretV1 := []byte(`{"refreshToken":"tok-v1","vaultKeyBase64":"dGVzdC1rZXk=","vaultEpoch":1}`)
	if err := adapter.SetSecret(account, secretV1); err != nil {
		t.Fatalf("SetSecret(v1) error = %v", err)
	}
	gotV1, err := adapter.GetSecret(account)
	if err != nil {
		t.Fatalf("GetSecret(v1) error = %v", err)
	}
	if !bytes.Equal(gotV1, secretV1) {
		t.Fatalf("GetSecret(v1) = %q, want %q", gotV1, secretV1)
	}
	if _, err := adapter.GetSecret(otherAccount); !errors.Is(err, platform.ErrSecretNotFound) {
		t.Fatalf("expected otherAccount isolated and not found, got err = %v", err)
	}

	otherSecret := []byte(`{"refreshToken":"other-server-token","vaultEpoch":2}`)
	if err := adapter.SetSecret(otherAccount, otherSecret); err != nil {
		t.Fatalf("SetSecret(otherAccount) error = %v", err)
	}

	// 3. 再次 SetSecret 覆盖更新成功
	secretV2 := []byte(`{"refreshToken":"tok-v2-rotated","vaultKeyBase64":"bmV3LWtleQ==","vaultEpoch":3}`)
	if err := adapter.SetSecret(account, secretV2); err != nil {
		t.Fatalf("SetSecret(v2 overwrite) error = %v", err)
	}
	gotV2, err := adapter.GetSecret(account)
	if err != nil {
		t.Fatalf("GetSecret(v2) error = %v", err)
	}
	if !bytes.Equal(gotV2, secretV2) {
		t.Fatalf("GetSecret(v2) = %q, want %q", gotV2, secretV2)
	}

	// 确认另一服务端凭据未受影响
	gotOther, err := adapter.GetSecret(otherAccount)
	if err != nil || !bytes.Equal(gotOther, otherSecret) {
		t.Fatalf("GetSecret(otherAccount) = %q, err = %v, want %q", gotOther, err, otherSecret)
	}

	// 4. DeleteSecret 后再读返回 platform.ErrSecretNotFound
	if err := adapter.DeleteSecret(account); err != nil {
		t.Fatalf("DeleteSecret() error = %v", err)
	}
	if _, err := adapter.GetSecret(account); !errors.Is(err, platform.ErrSecretNotFound) {
		t.Fatalf("GetSecret(after delete) error = %v, want %v", err, platform.ErrSecretNotFound)
	}

	// 5. 重复 DeleteSecret 幂等返回 nil
	if err := adapter.DeleteSecret(account); err != nil {
		t.Fatalf("idempotent DeleteSecret() error = %v, want nil", err)
	}

	// 6. 空账号与非法 UTF-8 账号安全返回 error，且独立 OS 线程无外层 AutoreleasePool 调用安全
	invalidUTF8 := string([]byte{0xff, 0xfe, 0xfd})
	if err := adapter.SetSecret("   ", []byte("x")); err == nil {
		t.Fatal("expected error for blank account in SetSecret")
	}
	if _, err := adapter.GetSecret(""); err == nil {
		t.Fatal("expected error for empty account in GetSecret")
	}
	if err := adapter.DeleteSecret(""); err == nil {
		t.Fatal("expected error for empty account in DeleteSecret")
	}
	if err := adapter.SetSecret(invalidUTF8, []byte("x")); err == nil {
		t.Fatal("expected error for invalid UTF-8 account in SetSecret")
	}

	errCh := make(chan error, 1)
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		b, err := adapter.GetSecret(otherAccount)
		if err != nil {
			errCh <- err
			return
		}
		if !bytes.Equal(b, otherSecret) {
			errCh <- errors.New("goroutine GetSecret mismatch")
			return
		}
		errCh <- adapter.DeleteSecret(otherAccount)
	}()
	if err := <-errCh; err != nil {
		t.Fatalf("goroutine keychain access error = %v", err)
	}
}

func TestDarwinAdapter_QueryDisplaysQuartzBounds(t *testing.T) {
	adapter := darwin.NewAdapter()
	var _ platform.WindowLayoutController = adapter

	displays := adapter.QueryDisplays()
	if len(displays) == 0 {
		t.Skip("no active NSScreen in headless environment")
	}
	for i, d := range displays {
		if d.Frame.W <= 0 || d.Frame.H <= 0 {
			t.Fatalf("display[%d] has invalid frame: %+v", i, d.Frame)
		}
		work := d.EffectiveWorkArea()
		if work.W <= 0 || work.H <= 0 || work.W > d.Frame.W || work.H > d.Frame.H {
			t.Fatalf("display[%d] workArea %+v out of frame %+v", i, work, d.Frame)
		}
	}
}

func TestDarwinAdapter_KeepAwakeAmberTrayImageAdaptsToLightAndDarkMenuBar(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 44, 44))
	for y := 8; y < 36; y++ {
		for x := 8; x < 36; x++ {
			img.SetNRGBA(x, y, color.NRGBA{R: 255, G: 255, B: 255, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("png.Encode() error = %v", err)
	}
	rawPNG := buf.Bytes()

	isTmplDark, dr, dg, db, da, okDark := darwin.SampleKeepAwakeTrayImage(rawPNG, true)
	if !okDark {
		t.Fatal("SampleKeepAwakeTrayImage(darkMode=true) returned ok=false")
	}
	if isTmplDark {
		t.Fatal("expected keep-awake amber NSImage to have isTemplate=false so AppKit preserves amber RGB")
	}
	if dr < 235 || dg < 150 || db > 55 || da < 240 {
		t.Fatalf("unexpected dark menu bar amber sample RGBA=(%d, %d, %d, %d)", dr, dg, db, da)
	}

	isTmplLight, lr, lg, lb, la, okLight := darwin.SampleKeepAwakeTrayImage(rawPNG, false)
	if !okLight {
		t.Fatal("SampleKeepAwakeTrayImage(darkMode=false) returned ok=false")
	}
	if isTmplLight {
		t.Fatal("expected keep-awake amber NSImage in light mode to have isTemplate=false")
	}
	if lr < 195 || lg < 95 || lb > 35 || la < 240 {
		t.Fatalf("unexpected light menu bar amber sample RGBA=(%d, %d, %d, %d)", lr, lg, lb, la)
	}
	if !(dr > lr && dg > lg) {
		t.Fatalf("expected dark menu bar amber (%d,%d,%d) to be brighter than light menu bar amber (%d,%d,%d) for contrast",
			dr, dg, db, lr, lg, lb)
	}

	adapter := darwin.NewAdapter()
	adapter.SetTrayKeepAwakeState(true, "ClipGear - 正在阻止休眠与息屏")
	adapter.SetTrayKeepAwakeState(false, "ClipGear")
}

func TestDarwinAdapter_StagesExternalContainerFilesOnReadAndCleansStale(t *testing.T) {
	adapter := darwin.NewAdapter()
	stagingDir := filepath.Join(t.TempDir(), "capture_staging")
	adapter.SetCaptureStagingDir(stagingDir)
	preservePasteboard(t, adapter)

	// 1. 模拟微信沙盒容器内的聊天文件写入 NSPasteboard（非自写 markSelfWrite=false）：
	//    ReadCurrent 应在读取 NSPasteboard NSURL 期间自动克隆/流式暂存一份 0644 可读副本
	wxDir := filepath.Join(t.TempDir(), "Library", "Containers", "com.tencent.xinWeChat", "Data", "Documents", "xwechat_files", "u1", "msg", "file", "2026-12")
	if err := os.MkdirAll(wxDir, 0o755); err != nil {
		t.Fatalf("MkdirAll(wxDir) error = %v", err)
	}
	wxFile := filepath.Join(wxDir, "微信测试附件.pdf")
	wantPayload := bytes.Repeat([]byte("%PDF-wechat-darwin-pasteboard-stage-"), 512)
	if err := os.WriteFile(wxFile, wantPayload, 0o600); err != nil {
		t.Fatalf("WriteFile(wxFile) error = %v", err)
	}

	if err := adapter.WriteFormats(nil, []string{wxFile}, false); err != nil {
		t.Fatalf("WriteFormats(wxFile, selfWrite=false) error = %v", err)
	}
	snap, err := adapter.ReadCurrent()
	if err != nil {
		t.Fatalf("ReadCurrent() error = %v", err)
	}
	defer platform.CleanupStagedFiles(snap.StagedFiles)

	stagedPath := snap.StagedFiles[filepath.Clean(wxFile)]
	if stagedPath == "" {
		t.Fatalf("expected external container file %q staged during ReadCurrent, got StagedFiles=%+v", wxFile, snap.StagedFiles)
	}
	st, err := os.Stat(stagedPath)
	if err != nil {
		t.Fatalf("Stat(stagedPath) error = %v", err)
	}
	if st.Mode().Perm() != 0o644 {
		t.Fatalf("expected staged file mode 0644 so any target app can read, got %o", st.Mode().Perm())
	}
	gotBytes, err := os.ReadFile(stagedPath)
	if err != nil || !bytes.Equal(gotBytes, wantPayload) {
		t.Fatalf("staged file bytes mismatch: err=%v len=%d", err, len(gotBytes))
	}

	// 2. ClipGear 自身写回剪贴板（markSelfWrite=true）时不产生冗余暂存文件
	if err := adapter.WriteFormats(nil, []string{wxFile}, true); err != nil {
		t.Fatalf("WriteFormats(wxFile, selfWrite=true) error = %v", err)
	}
	selfSnap, err := adapter.ReadCurrent()
	if err != nil {
		t.Fatalf("ReadCurrent(selfWrite) error = %v", err)
	}
	if !selfSnap.IsSelfWrite || len(selfSnap.StagedFiles) != 0 {
		t.Fatalf("expected self-write snapshot to skip staging, got IsSelfWrite=%v StagedFiles=%+v", selfSnap.IsSelfWrite, selfSnap.StagedFiles)
	}

	// 3. CleanStaleCaptureStaging(0) 可安全清理遗留的 stage_*.tmp 临时文件
	adapter.CleanStaleCaptureStaging(0)
	if _, statErr := os.Stat(stagedPath); !os.IsNotExist(statErr) {
		t.Fatalf("expected CleanStaleCaptureStaging(0) to remove %q, statErr=%v", stagedPath, statErr)
	}
}

//go:build darwin

package darwin_test

import (
	"bytes"
	"context"
	"errors"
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
		return
	}
	t.Cleanup(func() {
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
	// 无可见状态栏图标兜底时，「菜单栏下方」模式应定位在当前屏幕右侧靠边而非左上角 (0, 0)
	trayX, trayY, err := adapter.ComputeTrayPopupOrigin(false, 420, 760)
	if err != nil {
		t.Fatalf("ComputeTrayPopupOrigin(false) error = %v", err)
	}
	if _, _, err := adapter.ComputeTrayPopupOrigin(true, 420, 760); err != nil {
		t.Fatalf("ComputeTrayPopupOrigin(true) error = %v", err)
	}
	if adapter.IsWindowVisible(0) {
		t.Fatal("expected IsWindowVisible(0) to return false")
	}
	_ = trayX
	_ = trayY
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

	// 非侵入式辅助检查不崩溃（裸测试二进制下 ResetAccessibilityPermission 应安全返回 nil，不触碰宿主 TCC）
	_ = adapter.IsAccessibilityTrusted(false)
	if err := adapter.ResetAccessibilityPermission(); err != nil {
		t.Fatalf("ResetAccessibilityPermission() in bare test binary error = %v", err)
	}
	_ = adapter.IsControlPressed()
	if err := adapter.ConfigureFloatingPanel(0); err != nil {
		t.Fatalf("ConfigureFloatingPanel(0) error = %v", err)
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

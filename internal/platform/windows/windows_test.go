//go:build windows

package windows_test

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows/registry"

	"clipgear/internal/platform"
	winplat "clipgear/internal/platform/windows"
	"clipgear/pkg/model"
)

func preserveClipboard(t *testing.T, adapter *winplat.Adapter) {
	t.Helper()
	orig, err := adapter.ReadCurrent()
	if err != nil {
		if os.Getenv("CI") != "" && strings.Contains(strings.ToLower(err.Error()), "access is denied") {
			t.Skipf("skipping interactive Win32 clipboard test in non-interactive CI session: %v", err)
		}
		return
	}
	if orig == nil || (len(orig.Formats) == 0 && len(orig.FileURLs) == 0) {
		return
	}
	t.Cleanup(func() {
		_ = adapter.WriteFormats(orig.Formats, orig.FileURLs, orig.IsSelfWrite)
	})
}

func TestWindowsAdapter_SelfWriteRoundtripFilesSensitiveAndWindowHelpers(t *testing.T) {
	adapter := winplat.NewAdapter()
	preserveClipboard(t, adapter)

	// 1. Self-write multi-format roundtrip (Unicode text + CF_HTML)
	err := adapter.WriteFormats([]platform.FormatData{
		{UTI: "public.utf8-plain-text", Bytes: []byte("ClipGear Windows Test 你好")},
		{UTI: "public.html", Bytes: []byte("<b>ClipGear Windows Test</b>")},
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
		if f.UTI == "public.utf8-plain-text" && string(f.Bytes) == "ClipGear Windows Test 你好" {
			foundText = true
		}
		if f.UTI == "public.html" && bytes.Contains(f.Bytes, []byte("<b>ClipGear Windows Test</b>")) {
			foundHTML = true
		}
	}
	if !foundText || !foundHTML {
		t.Fatalf("expected utf8 plain text and html read back, got %+v", snap.Formats)
	}

	// 2. Multi-file CF_HDROP roundtrip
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

	// 3. Windows password manager exclusion marker detection
	if err := adapter.WriteFormats([]platform.FormatData{
		{UTI: "public.utf8-plain-text", Bytes: []byte("top-secret-win")},
		{UTI: "ExcludeClipboardContentFromMonitorProcessing", Bytes: []byte{1, 0, 0, 0}},
	}, nil, false); err != nil {
		t.Fatalf("WriteFormats(ExcludeClipboardContentFromMonitorProcessing) error = %v", err)
	}
	secSnap, err := adapter.ReadCurrent()
	if err != nil || !secSnap.IsSensitive || secSnap.IsSelfWrite {
		t.Fatalf("expected IsSensitive=true IsSelfWrite=false, got %+v (err=%v)", secSnap, err)
	}

	// 4. FrontmostApp & popup geometry helpers
	_, _ = adapter.FrontmostApp()
	if err := adapter.CapturePreviousApp(model.AppBundleID); err != nil {
		t.Fatalf("CapturePreviousApp() error = %v", err)
	}
	for _, pos := range []platform.PopupPosition{platform.PositionTray, platform.PositionCursor, platform.PositionCenter} {
		if _, _, err := adapter.ComputePopupOrigin(pos, 420, 760); err != nil {
			t.Fatalf("ComputePopupOrigin(%s) error = %v", pos, err)
		}
	}
	if _, _, err := adapter.ComputeTrayPopupOrigin(false, 420, 760); err != nil {
		t.Fatalf("ComputeTrayPopupOrigin(false) error = %v", err)
	}
	if _, _, err := adapter.ComputeTrayPopupOrigin(true, 420, 760); err != nil {
		t.Fatalf("ComputeTrayPopupOrigin(true) error = %v", err)
	}
	if adapter.IsWindowVisible(0) {
		t.Fatal("expected IsWindowVisible(0) to return false")
	}

	// Power request lifecycle (Display+System -> System-only -> Release) across OS threads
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
		if err := adapter.SetPreventSleep(true, false); err != nil {
			powerErrCh <- err
			return
		}
		powerErrCh <- adapter.SetPreventSleep(false, false)
	}()
	if err := <-powerErrCh; err != nil {
		t.Fatalf("SetPreventSleep() sequence error = %v", err)
	}
	if !adapter.IsAccessibilityTrusted(false) {
		t.Fatal("expected IsAccessibilityTrusted to return true on Windows")
	}
}

func TestWindowsAdapter_WatchChangesAppIconAndInvalidArgs(t *testing.T) {
	adapter := winplat.NewAdapter()
	preserveClipboard(t, adapter)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	ch, err := adapter.WatchChanges(ctx, 25)
	if err != nil {
		t.Fatalf("WatchChanges() error = %v", err)
	}

	if err := adapter.WriteFormats([]platform.FormatData{
		{UTI: "public.utf8-plain-text", Bytes: []byte("win-watch-change-payload")},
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
			if f.UTI == "public.utf8-plain-text" && string(f.Bytes) == "win-watch-change-payload" {
				found = true
			}
		}
		if !found {
			t.Fatalf("expected win-watch-change-payload in formats, got %+v", snap.Formats)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for WatchChanges snapshot")
	}

	cancel()
	select {
	case _, ok := <-ch:
		if ok {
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

	// Extract icon from explorer.exe (always present in C:\Windows)
	pngBytes, err := adapter.ExtractAppIconPNG("explorer.exe")
	if err != nil {
		t.Fatalf("ExtractAppIconPNG(explorer.exe) error = %v", err)
	}
	if len(pngBytes) < 8 || !bytes.Equal(pngBytes[:8], []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}) {
		t.Fatalf("expected valid PNG header from explorer.exe icon, got len=%d", len(pngBytes))
	}

	noneBytes, err := adapter.ExtractAppIconPNG("nonexistent_clipgear_binary_xyz.exe")
	if err != nil || noneBytes != nil {
		t.Fatalf("expected nil, nil for nonexistent app ID, got len=%d err=%v", len(noneBytes), err)
	}

	// Verify invalid arguments preserve existing clipboard content
	invalidUTF8 := string([]byte{0xff, 0xfe, 0xfd})
	if err := adapter.WriteFormats([]platform.FormatData{
		{UTI: "public.utf8-plain-text", Bytes: []byte("win-baseline-preserved")},
	}, nil, true); err != nil {
		t.Fatalf("WriteFormats(baseline) error = %v", err)
	}
	for _, badCall := range []func() error{
		func() error { return adapter.WriteFormats(nil, []string{""}, true) },
		func() error { return adapter.WriteFormats(nil, []string{invalidUTF8}, true) },
		func() error {
			return adapter.WriteFormats([]platform.FormatData{{UTI: "", Bytes: []byte("data")}}, nil, true)
		},
		func() error {
			return adapter.WriteFormats([]platform.FormatData{{UTI: invalidUTF8, Bytes: []byte("data")}}, nil, true)
		},
		func() error { return adapter.WriteFormats(nil, nil, true) },
	} {
		if err := badCall(); err == nil {
			t.Fatal("expected error on invalid WriteFormats input")
		}
	}

	afterSnap, err := adapter.ReadCurrent()
	if err != nil {
		t.Fatalf("ReadCurrent() after invalid writes error = %v", err)
	}
	foundBaseline := false
	for _, f := range afterSnap.Formats {
		if f.UTI == "public.utf8-plain-text" && string(f.Bytes) == "win-baseline-preserved" {
			foundBaseline = true
		}
	}
	if !foundBaseline {
		t.Fatalf("expected baseline clipboard preserved after invalid writes, got %+v", afterSnap.Formats)
	}
}

func TestWindowsAdapter_CredentialManagerAndRegistryAutostart(t *testing.T) {
	adapter := winplat.NewAdapter()
	account := "https://test.clipgear.local|" + t.Name()
	otherAccount := platform.FormatCredentialAccount("https://other.clipgear.local/", t.Name())
	t.Cleanup(func() {
		_ = adapter.DeleteSecret(account)
		_ = adapter.DeleteSecret(otherAccount)
	})

	if _, err := adapter.GetSecret(account); !errors.Is(err, platform.ErrSecretNotFound) {
		t.Fatalf("GetSecret(nonexistent) error = %v, want %v", err, platform.ErrSecretNotFound)
	}

	secretV1 := []byte(`{"refreshToken":"tok-v1","vaultKeyBase64":"dGVzdC1rZXk=","vaultEpoch":1}`)
	if err := adapter.SetSecret(account, secretV1); err != nil {
		t.Fatalf("SetSecret(v1) error = %v", err)
	}
	gotV1, err := adapter.GetSecret(account)
	if err != nil || !bytes.Equal(gotV1, secretV1) {
		t.Fatalf("GetSecret(v1) = %q (err=%v), want %q", gotV1, err, secretV1)
	}
	if _, err := adapter.GetSecret(otherAccount); !errors.Is(err, platform.ErrSecretNotFound) {
		t.Fatalf("expected otherAccount isolated, got err=%v", err)
	}

	secretV2 := []byte(`{"refreshToken":"tok-v2-rotated","vaultKeyBase64":"bmV3LWtleQ==","vaultEpoch":3}`)
	if err := adapter.SetSecret(account, secretV2); err != nil {
		t.Fatalf("SetSecret(v2) error = %v", err)
	}
	gotV2, err := adapter.GetSecret(account)
	if err != nil || !bytes.Equal(gotV2, secretV2) {
		t.Fatalf("GetSecret(v2) = %q (err=%v), want %q", gotV2, err, secretV2)
	}

	// Verify locked OS thread access & deletion idempotency
	errCh := make(chan error, 1)
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		if err := adapter.DeleteSecret(account); err != nil {
			errCh <- err
			return
		}
		errCh <- adapter.DeleteSecret(account)
	}()
	if err := <-errCh; err != nil {
		t.Fatalf("DeleteSecret() error = %v", err)
	}
	if _, err := adapter.GetSecret(account); !errors.Is(err, platform.ErrSecretNotFound) {
		t.Fatalf("GetSecret(after delete) error = %v, want ErrSecretNotFound", err)
	}

	// Test isolated HKCU registry launch-at-login helper without touching real Run key
	testSubKey := `Software\ClipGearTest\` + t.Name()
	t.Cleanup(func() {
		_ = registry.DeleteKey(registry.CURRENT_USER, testSubKey)
	})
	fakeExe := `C:\Program Files\ClipGear\ClipGear.exe`
	if err := winplat.SetLaunchAtLoginRegistry(testSubKey, "ClipGear", fakeExe, true); err != nil {
		t.Fatalf("SetLaunchAtLoginRegistry(enable) error = %v", err)
	}
	k, err := registry.OpenKey(registry.CURRENT_USER, testSubKey, registry.QUERY_VALUE)
	if err != nil {
		t.Fatalf("OpenKey() error = %v", err)
	}
	val, _, err := k.GetStringValue("ClipGear")
	_ = k.Close()
	if err != nil || val != `"`+fakeExe+`"` {
		t.Fatalf("expected quoted registry command %q, got %q (err=%v)", `"`+fakeExe+`"`, val, err)
	}
	if err := winplat.SetLaunchAtLoginRegistry(testSubKey, "ClipGear", fakeExe, false); err != nil {
		t.Fatalf("SetLaunchAtLoginRegistry(disable) error = %v", err)
	}
}

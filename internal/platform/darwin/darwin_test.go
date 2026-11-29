//go:build darwin

package darwin_test

import (
	"bytes"
	"context"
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

	// 非侵入式辅助检查不崩溃
	_ = adapter.IsAccessibilityTrusted(false)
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

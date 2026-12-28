package capture_test

import (
	"context"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"clipgear/internal/capture"
	"clipgear/internal/config"
	"clipgear/internal/platform"
	"clipgear/pkg/model"
)

type sliceSink struct {
	mu    sync.Mutex
	items []capture.IngestPayload
}

func (s *sliceSink) Ingest(_ context.Context, p capture.IngestPayload) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.items = append(s.items, p)
	return nil
}

func (s *sliceSink) snapshot() []capture.IngestPayload {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]capture.IngestPayload, len(s.items))
	copy(out, s.items)
	return out
}

func waitProcessed(t *testing.T, coord *capture.Coordinator, want int64) {
	t.Helper()
	deadline := time.Now().Add(500 * time.Millisecond)
	for time.Now().Before(deadline) {
		if coord.ProcessedCount() >= want {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for ProcessedCount=%d, got %d", want, coord.ProcessedCount())
}

func TestClassifySnapshot_PriorityAndMetadata(t *testing.T) {
	// 1. Finder 复制文件时同时附带图标 TIFF，必须优先识别为 TypeFile
	fileSnap := platform.RawSnapshot{
		FileURLs: []string{"/Users/sunshow/report.pdf"},
		Formats:  []platform.FormatData{{UTI: "public.tiff", Bytes: []byte("fake-icon-tiff")}},
	}
	resFile, ok, _ := capture.ClassifySnapshot(fileSnap, 50*1024*1024, 5*1024*1024)
	if !ok || resFile.PrimaryType != model.TypeFile || resFile.PreviewMeta["firstName"] != "report.pdf" {
		t.Fatalf("expected TypeFile for Finder copy with TIFF icon, got ok=%v %+v", ok, resFile)
	}

	// 2. 纯图片（无 utf8-plain-text，即使含 <img> HTML 也识别为 TypeImage）
	imgSnap := platform.RawSnapshot{
		Formats: []platform.FormatData{
			{UTI: "public.png", Bytes: []byte("png-raw")},
			{UTI: "public.html", Bytes: []byte(`<img src="https://example.com/a.png">`)},
		},
	}
	resImg, ok, _ := capture.ClassifySnapshot(imgSnap, 50*1024*1024, 5*1024*1024)
	if !ok || resImg.PrimaryType != model.TypeImage || string(resImg.RawImageBytes) != "png-raw" {
		t.Fatalf("expected TypeImage, got ok=%v %+v", ok, resImg)
	}

	// 3. 超限纯文本伴随附带 TIFF 时，绝不误判为 TypeImage，且返回 oversized=true
	oversizeTextSnap := platform.RawSnapshot{
		Formats: []platform.FormatData{
			{UTI: "public.utf8-plain-text", Bytes: []byte("exceeds-tiny-limit")},
			{UTI: "public.tiff", Bytes: []byte("tiny-tiff")},
		},
	}
	_, okOver, oversized := capture.ClassifySnapshot(oversizeTextSnap, 1024, 4)
	if okOver || !oversized {
		t.Fatalf("expected oversized text snapshot rejected (not misclassified as image), got ok=%v oversized=%v", okOver, oversized)
	}

	// 4. 链接与颜色识别（同时包含 hex 与 rgba，且多行颜色不误判）
	linkSnap := platform.RawSnapshot{
		Formats: []platform.FormatData{{UTI: "public.utf8-plain-text", Bytes: []byte("https://github.com/Sunshow/clipgear")}},
	}
	resLink, ok, _ := capture.ClassifySnapshot(linkSnap, 50*1024*1024, 5*1024*1024)
	if !ok || resLink.PrimaryType != model.TypeLink || resLink.PreviewMeta["host"] != "github.com" {
		t.Fatalf("expected TypeLink, got ok=%v %+v", ok, resLink)
	}

	colorSnap := platform.RawSnapshot{
		Formats: []platform.FormatData{{UTI: "public.utf8-plain-text", Bytes: []byte("#0A84FF")}},
	}
	resColor, ok, _ := capture.ClassifySnapshot(colorSnap, 50*1024*1024, 5*1024*1024)
	if !ok || resColor.PrimaryType != model.TypeColor || resColor.PreviewMeta["hex"] != "#0A84FF" || resColor.PreviewMeta["rgba"] != "rgba(10, 132, 255, 1)" {
		t.Fatalf("expected TypeColor with hex+rgba, got ok=%v %+v", ok, resColor)
	}

	// 5. HTML 富文本与纯 RTF 颜色表回退提取
	richSnap := platform.RawSnapshot{
		Formats: []platform.FormatData{
			{UTI: "public.utf8-plain-text", Bytes: []byte("Wails v3")},
			{UTI: "public.html", Bytes: []byte(`<span style="color: #f5f5f7; background-color: #1e1e20;">Wails v3</span>`)},
		},
	}
	resRich, ok, _ := capture.ClassifySnapshot(richSnap, 50*1024*1024, 5*1024*1024)
	if !ok || resRich.PrimaryType != model.TypeRichText || resRich.PreviewMeta["bgColor"] != "#1e1e20" {
		t.Fatalf("expected TypeRichText with HTML bgColor, got ok=%v %+v", ok, resRich)
	}

	rtfSample := `{\rtf1\ansi{\colortbl;\red245\green245\blue247;\red30\green30\blue32;}\cf1\cb2 Wails v3}`
	rtfSnap := platform.RawSnapshot{
		Formats: []platform.FormatData{
			{UTI: "public.utf8-plain-text", Bytes: []byte("Wails v3")},
			{UTI: "public.rtf", Bytes: []byte(rtfSample)},
		},
	}
	resRTF, ok, _ := capture.ClassifySnapshot(rtfSnap, 50*1024*1024, 5*1024*1024)
	if !ok || resRTF.PrimaryType != model.TypeRichText || resRTF.PreviewMeta["bgColor"] != "#1E1E20" || resRTF.PreviewMeta["textColor"] != "#F5F5F7" {
		t.Fatalf("expected TypeRichText with RTF colortbl colors, got ok=%v %+v", ok, resRTF)
	}
}

func TestCoordinator_FiltersSelfWriteSensitiveBlacklistAndPause(t *testing.T) {
	cfgMgr, err := config.NewFileManager(filepath.Join(t.TempDir(), "config.json"))
	if err != nil {
		t.Fatalf("NewFileManager() error = %v", err)
	}
	mockPlat := platform.NewMockPlatform()
	sink := &sliceSink{}

	coord := capture.NewCoordinator(cfgMgr, mockPlat, mockPlat, sink, 10)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = coord.Run(ctx) }()

	// 1) 自写回环应被跳过
	mockPlat.SetFrontmostApp("com.apple.Terminal", "Terminal")
	mockPlat.PushSnapshot(platform.RawSnapshot{
		ChangeCount: 1,
		IsSelfWrite: true,
		Formats:     []platform.FormatData{{UTI: "public.utf8-plain-text", Bytes: []byte("self")}},
	})
	waitProcessed(t, coord, 1)

	// 2) 敏感标记（密码管理器）应被跳过
	mockPlat.PushSnapshot(platform.RawSnapshot{
		ChangeCount: 2,
		IsSensitive: true,
		Formats:     []platform.FormatData{{UTI: "public.utf8-plain-text", Bytes: []byte("secret-pwd")}},
	})
	waitProcessed(t, coord, 2)

	// 3) 黑名单应用（1Password）应被跳过（等待处理完再切换前台应用，杜绝测试竞态）
	mockPlat.SetFrontmostApp("com.1password.1password", "1Password")
	mockPlat.PushSnapshot(platform.RawSnapshot{
		ChangeCount: 3,
		Formats:     []platform.FormatData{{UTI: "public.utf8-plain-text", Bytes: []byte("otp-123456")}},
	})
	waitProcessed(t, coord, 3)

	// 4) 暂停采集开关开启时应被跳过
	_, _ = cfgMgr.Update(func(c *config.AppConfig) error {
		c.PauseCapture = true
		return nil
	})
	mockPlat.SetFrontmostApp("com.google.antigravity", "Antigravity")
	mockPlat.PushSnapshot(platform.RawSnapshot{
		ChangeCount: 4,
		Formats:     []platform.FormatData{{UTI: "public.utf8-plain-text", Bytes: []byte("while-paused")}},
	})
	waitProcessed(t, coord, 4)

	// 5) 恢复采集后正常前台应用正常放行
	_, _ = cfgMgr.Update(func(c *config.AppConfig) error {
		c.PauseCapture = false
		return nil
	})
	mockPlat.PushSnapshot(platform.RawSnapshot{
		ChangeCount: 5,
		Formats:     []platform.FormatData{{UTI: "public.utf8-plain-text", Bytes: []byte("valid-clip")}},
	})
	waitProcessed(t, coord, 5)

	got := sink.snapshot()
	if len(got) != 1 || got[0].PlainText != "valid-clip" {
		t.Fatalf("expected exactly 1 valid clip ingested, got count=%d items=%+v", len(got), got)
	}
	if got[0].SourceApp.BundleID != "com.google.antigravity" || got[0].SourceApp.Name != "Antigravity" {
		t.Fatalf("expected source app metadata attached, got %+v", got[0].SourceApp)
	}
}

func TestClassifyTextValue_ColorsLinksAndEdgeCases(t *testing.T) {
	cases := []struct {
		name     string
		input    string
		wantType model.PrimaryType
		wantHex  string
		wantRGBA string
		wantHost string
	}{
		{
			name:     "short hex",
			input:    " #f0a ",
			wantType: model.TypeColor,
			wantHex:  "#FF00AA",
			wantRGBA: "rgba(255, 0, 170, 1)",
		},
		{
			name:     "8-digit hex with alpha",
			input:    "#0A84FF80",
			wantType: model.TypeColor,
			wantHex:  "#0A84FF",
			wantRGBA: "rgba(10, 132, 255, 0.5)",
		},
		{
			name:     "rgb literal",
			input:    "rgb(10, 132, 255)",
			wantType: model.TypeColor,
			wantHex:  "#0A84FF",
			wantRGBA: "rgba(10, 132, 255, 1)",
		},
		{
			name:     "rgba literal",
			input:    "rgba(10, 132, 255, 0.75)",
			wantType: model.TypeColor,
			wantHex:  "#0A84FF",
			wantRGBA: "rgba(10, 132, 255, 0.75)",
		},
		{
			name:     "hsla literal",
			input:    "hsla(0, 100%, 50%, 0.5)",
			wantType: model.TypeColor,
			wantHex:  "#FF0000",
			wantRGBA: "rgba(255, 0, 0, 0.5)",
		},
		{
			name:     "multiline hex not classified as color",
			input:    "#0A84FF\n#FFFFFF",
			wantType: model.TypeText,
		},
		{
			name:     "out of range rgb rejected",
			input:    "rgb(300, 10, 20)",
			wantType: model.TypeText,
		},
		{
			name:     "out of range alpha rejected",
			input:    "rgba(10, 20, 30, 1.5)",
			wantType: model.TypeText,
		},
		{
			name:     "http link with port and query",
			input:    "http://localhost:8080/api/health?v=1",
			wantType: model.TypeLink,
			wantHost: "localhost:8080",
		},
		{
			name:     "url with space is plain text",
			input:    "https://example.com hello",
			wantType: model.TypeText,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gotType, meta := capture.ClassifyTextValue(tc.input)
			if gotType != tc.wantType {
				t.Fatalf("ClassifyTextValue(%q) type = %q, want %q", tc.input, gotType, tc.wantType)
			}
			if tc.wantHex != "" && meta["hex"] != tc.wantHex {
				t.Fatalf("ClassifyTextValue(%q) hex = %v, want %q", tc.input, meta["hex"], tc.wantHex)
			}
			if tc.wantRGBA != "" && meta["rgba"] != tc.wantRGBA {
				t.Fatalf("ClassifyTextValue(%q) rgba = %v, want %q", tc.input, meta["rgba"], tc.wantRGBA)
			}
			if tc.wantHost != "" && meta["host"] != tc.wantHost {
				t.Fatalf("ClassifyTextValue(%q) host = %v, want %q", tc.input, meta["host"], tc.wantHost)
			}
		})
	}
}

func TestClassifySnapshot_PNGPreferredOverTIFFAndLinkKeepsExtraFormats(t *testing.T) {
	// TIFF 在前、PNG 在后时，应优先选取 PNG
	snapImg := platform.RawSnapshot{
		Formats: []platform.FormatData{
			{UTI: "public.tiff", Bytes: []byte("tiff-bytes")},
			{UTI: "public.png", Bytes: []byte("png-bytes")},
		},
	}
	resImg, ok, _ := capture.ClassifySnapshot(snapImg, 1024, 1024)
	if !ok || resImg.PrimaryType != model.TypeImage || string(resImg.RawImageBytes) != "png-bytes" {
		t.Fatalf("expected PNG preferred over TIFF, got ok=%v %+v", ok, resImg)
	}

	// 浏览器复制链接同时携带 HTML 时，主类型为 TypeLink 且保留 ExtraFormats
	snapLink := platform.RawSnapshot{
		Formats: []platform.FormatData{
			{UTI: "public.utf8-plain-text", Bytes: []byte("https://wails.io")},
			{UTI: "public.html", Bytes: []byte(`<a href="https://wails.io">Wails</a>`)},
		},
	}
	resLink, ok, _ := capture.ClassifySnapshot(snapLink, 1024, 1024)
	if !ok || resLink.PrimaryType != model.TypeLink || len(resLink.ExtraFormats) != 1 {
		t.Fatalf("expected TypeLink with preserved HTML format, got ok=%v %+v", ok, resLink)
	}
}

func TestCoordinator_AllowsSensitiveWhenIgnoreConcealedDisabled(t *testing.T) {
	cfgMgr, err := config.NewFileManager(filepath.Join(t.TempDir(), "config.json"))
	if err != nil {
		t.Fatalf("NewFileManager() error = %v", err)
	}
	_, _ = cfgMgr.Update(func(c *config.AppConfig) error {
		c.IgnoreConcealed = false
		return nil
	})

	mockPlat := platform.NewMockPlatform()
	sink := &sliceSink{}
	coord := capture.NewCoordinator(cfgMgr, mockPlat, mockPlat, sink, 0)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- coord.Run(ctx) }()

	mockPlat.PushSnapshot(platform.RawSnapshot{
		ChangeCount: 1,
		IsSensitive: true,
		Formats:     []platform.FormatData{{UTI: "public.utf8-plain-text", Bytes: []byte("allowed-when-disabled")}},
	})
	waitProcessed(t, coord, 1)
	cancel()

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("coord.Run() returned unexpected error: %v", err)
		}
	case <-time.After(500 * time.Millisecond):
		t.Fatal("timed out waiting for coord.Run() to exit after cancel")
	}

	got := sink.snapshot()
	if len(got) != 1 || got[0].PlainText != "allowed-when-disabled" {
		t.Fatalf("expected sensitive item allowed when IgnoreConcealed=false, got %+v", got)
	}
}

func TestClassifySnapshot_DropsUURemoteVirtualPlaceholderFiles(t *testing.T) {
	// 1. 仅含 .uuremote_* 虚拟占位文件（即便伴随文件名纯文本与图标 TIFF），整条快照直接丢弃，绝不降级为文本或图片
	uuOnlySnap := platform.RawSnapshot{
		FileURLs: []string{"/private/var/folders/tmp/.uuremote_aeawu877252028485871"},
		Formats: []platform.FormatData{
			{UTI: "public.utf8-plain-text", Bytes: []byte(".uuremote_aeawu877252028485871")},
			{UTI: "public.tiff", Bytes: []byte("fake-generic-file-icon")},
		},
	}
	if _, ok, oversized := capture.ClassifySnapshot(uuOnlySnap, 50*1024*1024, 5*1024*1024); ok || oversized {
		t.Fatalf("expected .uuremote_* placeholder snapshot dropped completely, got ok=%v oversized=%v", ok, oversized)
	}

	// 2. 混合真实文件与虚拟占位文件时，仅剔除虚拟占位文件并保留真实文件
	mixedSnap := platform.RawSnapshot{
		FileURLs: []string{
			"/private/var/folders/tmp/.uuremote_aeawu877252028485871",
			"/Users/demo/design.sketch",
		},
	}
	res, ok, _ := capture.ClassifySnapshot(mixedSnap, 50*1024*1024, 5*1024*1024)
	if !ok || res.PrimaryType != model.TypeFile || len(res.FileURLs) != 1 || res.PreviewMeta["firstName"] != "design.sketch" {
		t.Fatalf("expected only real file retained, got ok=%v res=%+v", ok, res)
	}
}

func TestClassifySnapshotWithSource_DistinguishesImageCopyWithTempFileFromFinderCopy(t *testing.T) {
	// 1. 聊天/Electron/远控软件复制单张图片时同时附带临时文件路径与原生 PNG（无纯文本文件名） -> 识别为 TypeImage
	chatImgSnap := platform.RawSnapshot{
		FileURLs: []string{`C:\Users\demo\Documents\WeChat Files\wxid_1\FileStorage\MsgAttach\a\Image\2026-12\pic.jpg`},
		Formats: []platform.FormatData{
			{UTI: "public.png", Bytes: []byte("raw-png-payload")},
		},
	}
	resChat, ok, _ := capture.ClassifySnapshotWithSource(
		chatImgSnap,
		platform.AppInfo{BundleID: "exe:C:\\Program Files\\Tencent\\WeChat\\WeChat.exe", Name: "WeChat"},
		50*1024*1024,
		5*1024*1024,
	)
	if !ok || resChat.PrimaryType != model.TypeImage || string(resChat.RawImageBytes) != "raw-png-payload" {
		t.Fatalf("expected chat image copy with file path classified as TypeImage, got ok=%v %+v", ok, resChat)
	}

	// 2. Finder 中显式复制图片文件（带 Finder BundleID、文件名纯文本与图标 TIFF） -> 严格保留为 TypeFile
	finderImgSnap := platform.RawSnapshot{
		FileURLs: []string{"/Users/demo/Desktop/banner.png"},
		Formats: []platform.FormatData{
			{UTI: "public.utf8-plain-text", Bytes: []byte("banner.png")},
			{UTI: "public.tiff", Bytes: []byte("finder-file-icon-tiff")},
		},
	}
	resFinder, ok, _ := capture.ClassifySnapshotWithSource(
		finderImgSnap,
		platform.AppInfo{BundleID: "com.apple.finder", Name: "Finder"},
		50*1024*1024,
		5*1024*1024,
	)
	if !ok || resFinder.PrimaryType != model.TypeFile || resFinder.PreviewMeta["firstName"] != "banner.png" {
		t.Fatalf("expected Finder file copy to remain TypeFile, got ok=%v %+v", ok, resFinder)
	}

	// 3. macOS QQ NT 复制聊天图片：同时携带 nt_data/Pic 路径、public.tiff 以及文件名纯文本兜底 -> 归一为 TypeImage
	qqPicPath := "/Users/sunshow/Library/Containers/com.tencent.qq/Data/Library/Application Support/QQ/nt_qq_d5ba61483ee369a3c6432aec3fa569e8/nt_data/Pic/2026-12/Ori/fa580bcabb4a169c3758f4982abf192d.png"
	qqApp := platform.AppInfo{BundleID: "com.tencent.qq", Name: "QQ"}
	qqTiffSnap := platform.RawSnapshot{
		FileURLs: []string{qqPicPath},
		Formats: []platform.FormatData{
			{UTI: "public.tiff", Bytes: []byte("qq-tiff-bitmap")},
			{UTI: "public.utf8-plain-text", Bytes: []byte("QQ_1796885736842.png")},
			{UTI: "public.html", Bytes: []byte(`<img src="file://` + qqPicPath + `">`)},
		},
	}
	resQQ, ok, _ := capture.ClassifySnapshotWithSource(qqTiffSnap, qqApp, 50*1024*1024, 5*1024*1024)
	if !ok || resQQ.PrimaryType != model.TypeImage || string(resQQ.RawImageBytes) != "qq-tiff-bitmap" {
		t.Fatalf("expected QQ NT chat image with nt_data/Pic + TIFF + filename text classified as TypeImage, got ok=%v %+v", ok, resQQ)
	}

	// 4. QQ 复制携带 public.jpeg 位图与路径 -> 归一为 TypeImage
	qqJpegSnap := platform.RawSnapshot{
		FileURLs: []string{qqPicPath},
		Formats: []platform.FormatData{
			{UTI: "public.jpeg", Bytes: []byte("qq-jpeg-bitmap")},
			{UTI: "public.utf8-plain-text", Bytes: []byte("fa580bcabb4a169c3758f4982abf192d.png")},
		},
	}
	resQQJpeg, ok, _ := capture.ClassifySnapshotWithSource(qqJpegSnap, qqApp, 50*1024*1024, 5*1024*1024)
	if !ok || resQQJpeg.PrimaryType != model.TypeImage || string(resQQJpeg.RawImageBytes) != "qq-jpeg-bitmap" {
		t.Fatalf("expected QQ NT chat image with public.jpeg classified as TypeImage, got ok=%v %+v", ok, resQQJpeg)
	}

	// 5. QQ 接收文件目录（nt_data/File）下仅带图标 TIFF 时，保留为 TypeFile
	qqReceivedFileSnap := platform.RawSnapshot{
		FileURLs: []string{"/Users/sunshow/Library/Containers/com.tencent.qq/Data/Library/Application Support/QQ/nt_qq_1/nt_data/File/2026-12/design.png"},
		Formats: []platform.FormatData{
			{UTI: "public.tiff", Bytes: []byte("file-icon-tiff")},
		},
	}
	resQQFile, ok, _ := capture.ClassifySnapshotWithSource(qqReceivedFileSnap, qqApp, 50*1024*1024, 5*1024*1024)
	if !ok || resQQFile.PrimaryType != model.TypeFile {
		t.Fatalf("expected QQ received file under nt_data/File to remain TypeFile, got ok=%v %+v", ok, resQQFile)
	}

	// 6. QQ 聊天图片夹带真实用户文本时，不盲目丢弃文本强转为纯图片
	qqMixedSnap := platform.RawSnapshot{
		FileURLs: []string{qqPicPath},
		Formats: []platform.FormatData{
			{UTI: "public.tiff", Bytes: []byte("qq-tiff-bitmap")},
			{UTI: "public.utf8-plain-text", Bytes: []byte("请看这张截图里的报错")},
		},
	}
	resQQMixed, ok, _ := capture.ClassifySnapshotWithSource(qqMixedSnap, qqApp, 50*1024*1024, 5*1024*1024)
	if !ok || resQQMixed.PrimaryType != model.TypeFile {
		t.Fatalf("expected QQ snapshot with real user text not blindly promoted to TypeImage, got ok=%v %+v", ok, resQQMixed)
	}

	// 7. 微信 3.x / 4.x 或系统临时目录下复制非图片文档（如 PDF / XLSX）并附带文件图标 TIFF 与文件名文本时：
	//    绝不能误识别为文件图标 TypeImage，必须保留为 TypeFile 并透传 StagedFiles
	wxApp := platform.AppInfo{BundleID: "com.tencent.xinWeChat", Name: "微信"}
	for _, docPath := range []string{
		"/Users/demo/Library/Containers/com.tencent.xinWeChat/Data/Documents/xwechat_files/u1/msg/file/2026-12/合同终版.pdf",
		"/Users/demo/Library/Containers/com.tencent.xinWeChat/Data/Library/Application Support/com.tencent.xinWeChat/2.0b4.0.9/a1/Message/MessageTemp/b2/File/合同终版.pdf",
		"/private/var/folders/xx/T/合同终版.pdf",
	} {
		stagedTmp := "/tmp/stage_mock_contract.tmp"
		wxFileSnap := platform.RawSnapshot{
			FileURLs:    []string{docPath},
			StagedFiles: map[string]string{filepath.Clean(docPath): stagedTmp},
			Formats: []platform.FormatData{
				{UTI: "public.utf8-plain-text", Bytes: []byte("合同终版.pdf")},
				{UTI: "public.tiff", Bytes: []byte("generic-pdf-icon-tiff")},
			},
		}
		resWX, ok, _ := capture.ClassifySnapshotWithSource(wxFileSnap, wxApp, 50*1024*1024, 5*1024*1024)
		if !ok || resWX.PrimaryType != model.TypeFile || resWX.StagedFiles[filepath.Clean(docPath)] != stagedTmp {
			t.Fatalf("expected WeChat document %q preserved as TypeFile with StagedFiles, got ok=%v %+v", docPath, ok, resWX)
		}
	}
}

func TestCoordinator_FlushNowTriggersImmediatePollAndDrainsSnapshot(t *testing.T) {
	cfgMgr, err := config.NewFileManager(filepath.Join(t.TempDir(), "config.json"))
	if err != nil {
		t.Fatalf("NewFileManager() error = %v", err)
	}
	mockPlat := platform.NewMockPlatform()
	mockPlat.OnPollClipboardNow = func() {
		mockPlat.PushSnapshot(platform.RawSnapshot{
			ChangeCount: 99,
			Formats:     []platform.FormatData{{UTI: "public.utf8-plain-text", Bytes: []byte("just-copied-before-summon")}},
		})
	}
	sink := &sliceSink{}
	coord := capture.NewCoordinator(cfgMgr, mockPlat, mockPlat, sink, 250)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = coord.Run(ctx) }()

	deadline := time.Now().Add(300 * time.Millisecond)
	coord.FlushNow()
	for len(sink.snapshot()) == 0 && time.Now().Before(deadline) {
		coord.FlushNow()
		time.Sleep(5 * time.Millisecond)
	}

	if mockPlat.PollClipboardNowCalls == 0 {
		t.Fatal("expected FlushNow to invoke PollClipboardNow on clipboard provider")
	}
	got := sink.snapshot()
	if len(got) == 0 || got[0].PlainText != "just-copied-before-summon" {
		t.Fatalf("expected FlushNow to drain newly polled snapshot immediately, got %+v", got)
	}
}

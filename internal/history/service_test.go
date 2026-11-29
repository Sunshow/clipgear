package history_test

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/image/tiff"

	"clipgear/internal/blob"
	"clipgear/internal/capture"
	"clipgear/internal/config"
	"clipgear/internal/history"
	"clipgear/internal/platform"
	"clipgear/internal/store"
	"clipgear/pkg/model"
)

type recordingEmitter struct {
	mu     sync.Mutex
	events []string
}

func (e *recordingEmitter) Emit(name string, _ any) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.events = append(e.events, name)
}

func (e *recordingEmitter) hasEvent(name string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, ev := range e.events {
		if ev == name {
			return true
		}
	}
	return false
}

func TestHistoryService_ImageAsyncThumb_FilePaste_LargeEdit_AndBenchmark(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	tmp := t.TempDir()
	cfgMgr, _ := config.NewFileManager(filepath.Join(tmp, "config.json"))
	blobMgr, _ := blob.NewFSManager(filepath.Join(tmp, "blobs"), filepath.Join(tmp, "thumbs"), filepath.Join(tmp, "icons"))
	st, err := store.OpenSQLiteStore(filepath.Join(tmp, "clipgear.db"))
	if err != nil {
		t.Fatalf("OpenSQLiteStore() error = %v", err)
	}
	defer st.Close()

	mockPlat := platform.NewMockPlatform()
	emitter := &recordingEmitter{}
	svc := history.NewService(cfgMgr, st, blobMgr, mockPlat, mockPlat, mockPlat, emitter)
	svc.StartBackgroundWorkers(ctx)

	// 1. 入库 TIFF 图片，验证归一化单 PNG 存储 + 异步缩略图最终就绪
	img := image.NewNRGBA(image.Rect(0, 0, 300, 300))
	img.SetNRGBA(10, 10, color.NRGBA{R: 255, A: 255})
	var tiffBuf bytes.Buffer
	_ = tiff.Encode(&tiffBuf, img, nil)

	if err := svc.Ingest(ctx, capture.IngestPayload{
		PrimaryType:   model.TypeImage,
		RawImageBytes: tiffBuf.Bytes(),
		PreviewMeta:   map[string]any{},
		SourceApp:     platform.AppInfo{BundleID: "com.apple.Preview", Name: "Preview"},
	}); err != nil {
		t.Fatalf("Ingest image error = %v", err)
	}

	var imgItemID string
	deadline := time.Now().Add(1 * time.Second)
	for time.Now().Before(deadline) {
		list, _ := svc.ListItems(ctx, model.ListQuery{Filter: model.FilterImage, Limit: 10})
		if len(list.Items) == 1 && strings.Contains(list.Items[0].PreviewMeta, `"thumbReady":true`) {
			imgItemID = list.Items[0].ID
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if imgItemID == "" {
		t.Fatal("expected image ingested and async thumbnail marked thumbReady:true")
	}
	// 再次入库同一张图片，验证保留原 ID 且已生成的缩略图状态 thumbReady 仍保持 true 不会回退为 false
	if err := svc.Ingest(ctx, capture.IngestPayload{
		PrimaryType:   model.TypeImage,
		RawImageBytes: tiffBuf.Bytes(),
		PreviewMeta:   map[string]any{},
		SourceApp:     platform.AppInfo{BundleID: "com.apple.Preview", Name: "Preview"},
	}); err != nil {
		t.Fatalf("re-ingest same image error = %v", err)
	}
	reList, _ := svc.ListItems(ctx, model.ListQuery{Filter: model.FilterImage, Limit: 10})
	if len(reList.Items) != 1 || reList.Items[0].ID != imgItemID || !strings.Contains(reList.Items[0].PreviewMeta, `"thumbReady":true`) {
		t.Fatalf("expected duplicate image re-ingest to keep same ID and thumbReady:true, got %+v", reList.Items)
	}

	// 2. 入库多文件引用（1 个存在，1 个不存在），验证详情探测与无辅助权限时的降级粘贴
	realFile := filepath.Join(tmp, "exists.txt")
	_ = os.WriteFile(realFile, []byte("ok"), 0o644)
	missingFile := filepath.Join(tmp, "missing.txt")

	if err := svc.Ingest(ctx, capture.IngestPayload{
		PrimaryType: model.TypeFile,
		PlainText:   realFile + "\n" + missingFile,
		FileURLs:    []string{realFile, missingFile},
		PreviewMeta: map[string]any{"count": 2},
	}); err != nil {
		t.Fatalf("Ingest files error = %v", err)
	}

	fileList, _ := svc.ListItems(ctx, model.ListQuery{Filter: model.FilterFile, Limit: 10})
	detail, err := svc.GetItemDetail(ctx, fileList.Items[0].ID)
	if err != nil || len(detail.Files) != 2 || !detail.Files[0].Exists || detail.Files[1].Exists {
		t.Fatalf("unexpected file detail existence status: %+v (err=%v)", detail, err)
	}

	mockPlat.SetAccessibilityTrusted(false)
	if err := svc.PasteItem(ctx, detail.ID, model.PasteOriginal); err != nil {
		t.Fatalf("PasteItem(files) error = %v", err)
	}
	if len(mockPlat.LastWrite.FileURLs) != 2 || !mockPlat.LastWrite.MarkSelfWrite || mockPlat.SimulatedCmdV {
		t.Fatalf("expected fileURLs written with MarkSelfWrite=true and SimulatedCmdV=false, got %+v", mockPlat.LastWrite)
	}

	// 3. 验证编辑超过 16KB 的大文本自动走 blob_hash 存储且能以纯文本模式粘贴还原
	if err := svc.Ingest(ctx, capture.IngestPayload{
		PrimaryType: model.TypeText,
		PlainText:   "small-initial",
		PreviewMeta: map[string]any{},
	}); err != nil {
		t.Fatalf("Ingest text error = %v", err)
	}
	txtList, _ := svc.ListItems(ctx, model.ListQuery{Filter: model.FilterText, Limit: 10})
	bigText := strings.Repeat("大文本编辑测试ABCD", 2000) // > 16KB
	updatedDetail, err := svc.UpdateItemText(ctx, txtList.Items[0].ID, bigText)
	if err != nil || updatedDetail.PlainText != bigText {
		t.Fatalf("UpdateItemText(>16KB) failed: err=%v", err)
	}
	_, storedFmts, err := st.GetItemByID(ctx, updatedDetail.ID)
	if err != nil || len(storedFmts) != 1 || storedFmts[0].BlobHash == "" || len(storedFmts[0].InlineData) != 0 {
		t.Fatalf("expected >16KB edited text stored via blob_hash, got %+v (err=%v)", storedFmts, err)
	}
	if err := svc.PasteItem(ctx, updatedDetail.ID, model.PasteOriginal); err != nil {
		t.Fatalf("PasteItem(>16KB original) error = %v", err)
	}
	if len(mockPlat.LastWrite.Formats) != 1 || string(mockPlat.LastWrite.Formats[0].Bytes) != bigText {
		t.Fatalf("expected >16KB blob restored on original paste")
	}
	if err := svc.PasteItem(ctx, updatedDetail.ID, model.PastePlainText); err != nil {
		t.Fatalf("PasteItem(>16KB plaintext) error = %v", err)
	}
	if string(mockPlat.LastWrite.Formats[0].Bytes) != bigText {
		t.Fatalf("expected >16KB plaintext paste match")
	}

	// 4. 压测生成与一键清理（不误删真实记录）
	report, err := svc.RunBenchmark(ctx, 200)
	if err != nil || report.GeneratedCount != 200 {
		t.Fatalf("RunBenchmark() failed: %+v (err=%v)", report, err)
	}
	cleared, err := svc.ClearBenchmarkData(ctx)
	if err != nil || cleared != 200 {
		t.Fatalf("ClearBenchmarkData() expected 200, got %d (err=%v)", cleared, err)
	}
	remaining, _ := svc.ListItems(ctx, model.ListQuery{Filter: model.FilterAll, Limit: 10, IncludeTotal: true})
	if remaining.TotalCount != 3 {
		t.Fatalf("expected 3 user items intact after clearing benchmark, got %d", remaining.TotalCount)
	}
	if !emitter.hasEvent("clip:changed") {
		t.Fatal("expected clip:changed event emitted")
	}
}

func TestHistoryService_Collections_Pin_Maintenance_AndRichPaste(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	tmp := t.TempDir()
	cfgMgr, err := config.NewFileManager(filepath.Join(tmp, "config.json"))
	if err != nil {
		t.Fatalf("NewFileManager() error = %v", err)
	}
	blobMgr, err := blob.NewFSManager(filepath.Join(tmp, "blobs"), filepath.Join(tmp, "thumbs"), filepath.Join(tmp, "icons"))
	if err != nil {
		t.Fatalf("NewFSManager() error = %v", err)
	}
	st, err := store.OpenSQLiteStore(filepath.Join(tmp, "clipgear.db"))
	if err != nil {
		t.Fatalf("OpenSQLiteStore() error = %v", err)
	}
	defer st.Close()

	mockPlat := platform.NewMockPlatform()
	emitter := &recordingEmitter{}
	svc := history.NewService(cfgMgr, st, blobMgr, mockPlat, mockPlat, mockPlat, emitter)

	// 1. 富文本入库及原格式 / 纯文本粘贴（有辅助功能权限时自动模拟 Cmd+V）
	mockPlat.SetAccessibilityTrusted(true)
	if err := svc.Ingest(ctx, capture.IngestPayload{
		PrimaryType: model.TypeRichText,
		PlainText:   "Hello Rich",
		PreviewMeta: map[string]any{"textColor": "#112233"},
		ExtraFormats: []platform.FormatData{
			{UTI: "public.html", Bytes: []byte(`<span style="color:#112233">Hello Rich</span>`)},
		},
		SourceApp: platform.AppInfo{BundleID: "com.apple.Safari", Name: "Safari"},
	}); err != nil {
		t.Fatalf("Ingest richtext error = %v", err)
	}

	allList, err := svc.ListItems(ctx, model.ListQuery{Filter: model.FilterAll, Limit: 10})
	if err != nil || len(allList.Items) != 1 {
		t.Fatalf("ListItems() unexpected: %+v (err=%v)", allList, err)
	}
	richID := allList.Items[0].ID

	if err := svc.PasteItem(ctx, richID, model.PasteOriginal); err != nil {
		t.Fatalf("PasteItem(richtext original) error = %v", err)
	}
	if len(mockPlat.LastWrite.Formats) != 2 || !mockPlat.SimulatedCmdV {
		t.Fatalf("expected 2 formats and SimulatedCmdV=true, got formats=%d sim=%v", len(mockPlat.LastWrite.Formats), mockPlat.SimulatedCmdV)
	}

	if err := svc.PasteItem(ctx, richID, model.PastePlainText); err != nil {
		t.Fatalf("PasteItem(richtext plaintext) error = %v", err)
	}
	if len(mockPlat.LastWrite.Formats) != 1 || mockPlat.LastWrite.Formats[0].UTI != "public.utf8-plain-text" {
		t.Fatalf("expected single utf8-plain-text format, got %+v", mockPlat.LastWrite.Formats)
	}

	// 2. 目录类型探测验证
	subDir := filepath.Join(tmp, "docs_folder")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatalf("MkdirAll error = %v", err)
	}
	if err := svc.Ingest(ctx, capture.IngestPayload{
		PrimaryType: model.TypeFile,
		FileURLs:    []string{subDir},
	}); err != nil {
		t.Fatalf("Ingest directory error = %v", err)
	}
	dirList, _ := svc.ListItems(ctx, model.ListQuery{Filter: model.FilterFile, Limit: 10})
	if len(dirList.Items) != 1 || !strings.Contains(dirList.Items[0].PreviewMeta, `"isDir":true`) {
		t.Fatalf("expected directory previewMeta isDir:true, got %+v", dirList.Items)
	}
	dirDetail, err := svc.GetItemDetail(ctx, dirList.Items[0].ID)
	if err != nil || len(dirDetail.Files) != 1 || !dirDetail.Files[0].Exists || !dirDetail.Files[0].IsDir {
		t.Fatalf("expected directory detail Exists=true IsDir=true, got %+v (err=%v)", dirDetail, err)
	}

	// 3. 收藏分组增删改、置顶保护与清空未保护历史
	if _, err := svc.CreateCollection(ctx, "   "); err == nil {
		t.Fatal("expected empty collection name to fail")
	}
	col, err := svc.CreateCollection(ctx, " 常用代码 ")
	if err != nil || col.Name != "常用代码" {
		t.Fatalf("CreateCollection() got %+v, err=%v", col, err)
	}
	if err := svc.RenameCollection(ctx, col.ID, "核心片段"); err != nil {
		t.Fatalf("RenameCollection() error = %v", err)
	}
	if err := svc.SetItemCollections(ctx, richID, []string{col.ID}); err != nil {
		t.Fatalf("SetItemCollections() error = %v", err)
	}
	cols, err := svc.ListCollections(ctx)
	if err != nil || len(cols) != 1 || cols[0].Name != "核心片段" || cols[0].ItemCount != 1 {
		t.Fatalf("ListCollections() unexpected: %+v (err=%v)", cols, err)
	}

	// 新增一条受置顶保护的记录和一条普通未保护记录
	_ = svc.Ingest(ctx, capture.IngestPayload{PrimaryType: model.TypeText, PlainText: "pinned-note"})
	_ = svc.Ingest(ctx, capture.IngestPayload{PrimaryType: model.TypeText, PlainText: "ephemeral-note"})
	textItems, _ := svc.ListItems(ctx, model.ListQuery{Filter: model.FilterText, Limit: 10})
	for _, it := range textItems.Items {
		if it.Snippet == "pinned-note" {
			if err := svc.SetPinned(ctx, it.ID, true); err != nil {
				t.Fatalf("SetPinned() error = %v", err)
			}
		}
	}

	// 清空未保护历史：应清理 subDir(file) + ephemeral-note(text) 共 2 条，保留收藏项(richID)与置顶项(pinned-note)
	clearedCount, err := svc.ClearUnprotectedHistory(ctx)
	if err != nil || clearedCount != 2 {
		t.Fatalf("ClearUnprotectedHistory() expected 2, got %d (err=%v)", clearedCount, err)
	}

	// 删除分组并单条软删除
	if err := svc.DeleteCollection(ctx, col.ID); err != nil {
		t.Fatalf("DeleteCollection() error = %v", err)
	}
	if err := svc.DeleteItem(ctx, richID); err != nil {
		t.Fatalf("DeleteItem() error = %v", err)
	}

	// 4. 存储统计、最近来源应用与手动维护（清理孤儿 Blob）
	orphanHash, _, err := blobMgr.PutBytes([]byte("orphan-blob-payload"))
	if err != nil || orphanHash == "" {
		t.Fatalf("PutBytes() error = %v", err)
	}
	stats, err := svc.GetStorageStats(ctx)
	if err != nil || stats.TotalItems != 1 || stats.PinnedItems != 1 || stats.BlobsBytes == 0 {
		t.Fatalf("GetStorageStats() unexpected: %+v (err=%v)", stats, err)
	}
	if err := svc.RunMaintenanceNow(ctx); err != nil {
		t.Fatalf("RunMaintenanceNow() error = %v", err)
	}
	if _, err := blobMgr.GetBytes(orphanHash); err == nil {
		t.Fatal("expected orphan blob to be removed by RunMaintenanceNow")
	}

	apps, err := svc.ListRecentSourceApps(ctx)
	if err != nil {
		t.Fatalf("ListRecentSourceApps() error = %v", err)
	}
	_ = apps
}

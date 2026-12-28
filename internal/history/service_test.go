package history_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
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

type recordedEvent struct {
	name    string
	payload map[string]any
}

type recordingEmitter struct {
	mu       sync.Mutex
	events   []string
	detailed []recordedEvent
}

func (e *recordingEmitter) Emit(name string, payload any) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.events = append(e.events, name)
	m, _ := payload.(map[string]any)
	e.detailed = append(e.detailed, recordedEvent{name: name, payload: m})
}

func (e *recordingEmitter) reset() {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.events = nil
	e.detailed = nil
}

func (e *recordingEmitter) snapshot() []recordedEvent {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make([]recordedEvent, len(e.detailed))
	copy(out, e.detailed)
	return out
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
	tmp := t.TempDir()
	cfgMgr, _ := config.NewFileManager(filepath.Join(tmp, "config.json"))
	blobMgr, _ := blob.NewFSManager(filepath.Join(tmp, "blobs"), filepath.Join(tmp, "thumbs"), filepath.Join(tmp, "icons"))
	st, err := store.OpenSQLiteStore(filepath.Join(tmp, "clipgear.db"))
	if err != nil {
		t.Fatalf("OpenSQLiteStore() error = %v", err)
	}
	defer st.Close()

	ctx, cancel := context.WithCancel(context.Background())
	mockPlat := platform.NewMockPlatform()
	emitter := &recordingEmitter{}
	svc := history.NewService(cfgMgr, st, blobMgr, mockPlat, mockPlat, mockPlat, emitter)
	defer func() {
		cancel()
		svc.Wait()
	}()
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

	ctx, cancel := context.WithCancel(context.Background())
	mockPlat := platform.NewMockPlatform()
	emitter := &recordingEmitter{}
	svc := history.NewService(cfgMgr, st, blobMgr, mockPlat, mockPlat, mockPlat, emitter)
	defer func() {
		cancel()
		svc.Wait()
	}()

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

type slowIconDetector struct {
	*platform.MockPlatform
	iconPNG []byte
}

func (d *slowIconDetector) ExtractAppIconPNG(_ string) ([]byte, error) {
	time.Sleep(10 * time.Millisecond)
	return d.iconPNG, nil
}

func TestHistoryService_ConcurrentBlobIngestEdit_AndMaintenanceGC(t *testing.T) {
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

	var iconBuf bytes.Buffer
	iconImg := image.NewNRGBA(image.Rect(0, 0, 16, 16))
	_ = png.Encode(&iconBuf, iconImg)

	ctx, cancel := context.WithCancel(context.Background())
	mockPlat := platform.NewMockPlatform()
	appDet := &slowIconDetector{MockPlatform: mockPlat, iconPNG: iconBuf.Bytes()}
	emitter := &recordingEmitter{}
	svc := history.NewService(cfgMgr, st, blobMgr, mockPlat, appDet, mockPlat, emitter)
	defer func() {
		cancel()
		svc.Wait()
	}()
	svc.StartBackgroundWorkers(ctx)

	// 预置 8 条待并发编辑为 >16KB 大文本的初始记录
	const editTargets = 8
	editIDs := make([]string, 0, editTargets)
	for i := range editTargets {
		seedText := fmt.Sprintf("seed-item-%d", i)
		if err := svc.Ingest(ctx, capture.IngestPayload{
			PrimaryType: model.TypeText,
			PlainText:   seedText,
		}); err != nil {
			t.Fatalf("seed Ingest(%d) error = %v", i, err)
		}
	}
	seedList, err := svc.ListItems(ctx, model.ListQuery{Filter: model.FilterText, Limit: 20})
	if err != nil || len(seedList.Items) != editTargets {
		t.Fatalf("expected %d seed items, got %+v (err=%v)", editTargets, seedList, err)
	}
	for _, it := range seedList.Items {
		editIDs = append(editIDs, it.ID)
	}

	stopGC := make(chan struct{})
	var gcWg sync.WaitGroup
	for g := range 2 {
		gcWg.Add(1)
		go func(workerIdx int) {
			defer gcWg.Done()
			iter := 0
			for {
				select {
				case <-stopGC:
					return
				default:
					if (workerIdx+iter)%2 == 0 {
						_ = svc.RunMaintenanceNow(ctx)
					} else {
						_, _ = svc.ClearBenchmarkData(ctx)
					}
					iter++
				}
			}
		}(g)
	}

	var writersWg sync.WaitGroup
	errCh := make(chan error, 64)

	// 并发写入不同像素的图片（触发 SaveNormalizedImage + 异步缩略图）
	for w := range 2 {
		writersWg.Add(1)
		go func(worker int) {
			defer writersWg.Done()
			for i := range 10 {
				img := image.NewNRGBA(image.Rect(0, 0, 32, 32))
				img.SetNRGBA(worker, i, color.NRGBA{R: uint8(worker*50 + 10), G: uint8(i*20 + 5), B: 128, A: 255})
				var raw bytes.Buffer
				_ = png.Encode(&raw, img)
				if err := svc.Ingest(ctx, capture.IngestPayload{
					PrimaryType:   model.TypeImage,
					RawImageBytes: raw.Bytes(),
					SourceApp:     platform.AppInfo{BundleID: fmt.Sprintf("com.example.app%d", i%4), Name: "App"},
				}); err != nil {
					errCh <- fmt.Errorf("concurrent image Ingest: %w", err)
					return
				}
			}
		}(w)
	}

	// 并发写入 >16KB 大文本（触发 makeFormatRecord PutBytes）
	for w := range 2 {
		writersWg.Add(1)
		go func(worker int) {
			defer writersWg.Done()
			for i := range 10 {
				big := fmt.Sprintf("worker-%d-item-%d-", worker, i) + strings.Repeat("并发大文本压测PAYLOAD_", 1200)
				if err := svc.Ingest(ctx, capture.IngestPayload{
					PrimaryType: model.TypeText,
					PlainText:   big,
					SourceApp:   platform.AppInfo{BundleID: fmt.Sprintf("com.example.editor%d", i%4), Name: "Editor"},
				}); err != nil {
					errCh <- fmt.Errorf("concurrent big text Ingest: %w", err)
					return
				}
			}
		}(w)
	}

	// 并发将预置文本编辑为 >16KB 大文本（触发 UpdateItemText makeFormatRecord PutBytes）
	for idx, targetID := range editIDs {
		writersWg.Add(1)
		go func(i int, id string) {
			defer writersWg.Done()
			editedBig := fmt.Sprintf("edited-%d-", i) + strings.Repeat("编辑后超16KB内容验证_", 1200)
			if _, err := svc.UpdateItemText(ctx, id, editedBig); err != nil {
				errCh <- fmt.Errorf("concurrent UpdateItemText(%d): %w", i, err)
			}
		}(idx, targetID)
	}

	writersWg.Wait()
	close(stopGC)
	gcWg.Wait()
	close(errCh)

	for wErr := range errCh {
		t.Fatalf("concurrent writer error: %v", wErr)
	}

	// 再执行一次维护，确保所有已提交记录的关联 Blob 均完好存在、无悬空引用
	if err := svc.RunMaintenanceNow(ctx); err != nil {
		t.Fatalf("final RunMaintenanceNow() error = %v", err)
	}

	allItems, err := svc.ListItems(ctx, model.ListQuery{Filter: model.FilterAll, Limit: 100, IncludeTotal: true})
	if err != nil {
		t.Fatalf("ListItems(all) error = %v", err)
	}
	const expectedTotal = 2*10 + 2*10 + editTargets // 48 条均使用外部 Blob 存储
	if int(allItems.TotalCount) != expectedTotal || len(allItems.Items) != expectedTotal {
		t.Fatalf("expected %d active items, got total=%d len=%d", expectedTotal, allItems.TotalCount, len(allItems.Items))
	}

	for _, it := range allItems.Items {
		_, fmts, err := st.GetItemByID(ctx, it.ID)
		if err != nil || len(fmts) == 0 {
			t.Fatalf("GetItemByID(%s) formats empty or err = %v", it.ID, err)
		}
		for _, f := range fmts {
			if f.BlobHash == "" {
				t.Fatalf("expected item %s (%s) to use blob storage, got inline", it.ID, it.PrimaryType)
			}
			raw, err := blobMgr.GetBytes(f.BlobHash)
			if err != nil || len(raw) == 0 {
				t.Fatalf("dangling blob_hash %s for item %s (%s): err=%v", f.BlobHash, it.ID, it.PrimaryType, err)
			}
		}
	}
}

func TestHistoryService_RunMaintenanceNow_EmitsClipChangedOnRetentionPurge(t *testing.T) {
	tmp := t.TempDir()
	cfgMgr, err := config.NewFileManager(filepath.Join(tmp, "config.json"))
	if err != nil {
		t.Fatalf("NewFileManager() error = %v", err)
	}
	if _, err := cfgMgr.Update(func(c *config.AppConfig) error {
		c.MaxItems = 1
		return nil
	}); err != nil {
		t.Fatalf("cfgMgr.Update() error = %v", err)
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

	ctx := context.Background()
	mockPlat := platform.NewMockPlatform()
	emitter := &recordingEmitter{}
	svc := history.NewService(cfgMgr, st, blobMgr, mockPlat, mockPlat, mockPlat, emitter)
	defer svc.Wait()

	for _, txt := range []string{"old-1", "old-2", "newest-3"} {
		if err := svc.Ingest(ctx, capture.IngestPayload{
			PrimaryType: model.TypeText,
			PlainText:   txt,
		}); err != nil {
			t.Fatalf("Ingest(%s) error = %v", txt, err)
		}
		time.Sleep(2 * time.Millisecond)
	}

	before, err := svc.ListItems(ctx, model.ListQuery{Filter: model.FilterAll, Limit: 10, IncludeTotal: true})
	if err != nil || before.TotalCount != 3 {
		t.Fatalf("expected 3 items before maintenance, got %+v (err=%v)", before, err)
	}

	emitter.reset()
	if err := svc.RunMaintenanceNow(ctx); err != nil {
		t.Fatalf("RunMaintenanceNow() error = %v", err)
	}

	after, err := svc.ListItems(ctx, model.ListQuery{Filter: model.FilterAll, Limit: 10, IncludeTotal: true})
	if err != nil || after.TotalCount != 1 || len(after.Items) != 1 || after.Items[0].Snippet != "newest-3" {
		t.Fatalf("expected only newest-3 retained after maintenance, got %+v (err=%v)", after, err)
	}

	evs := emitter.snapshot()
	if len(evs) != 1 || evs[0].name != "clip:changed" || evs[0].payload["reason"] != "deleted" {
		t.Fatalf("expected clip:changed(reason=deleted) emitted by RunMaintenanceNow, got %+v", evs)
	}

	// 若数据库事务因上下文取消而失败，不应误发 clip:changed
	emitter.reset()
	canceledCtx, cancel := context.WithCancel(ctx)
	cancel()
	if err := svc.RunMaintenanceNow(canceledCtx); err == nil {
		t.Fatal("expected error when running maintenance with canceled context")
	}
	if got := emitter.snapshot(); len(got) != 0 {
		t.Fatalf("expected no clip:changed emitted on failed maintenance, got %+v", got)
	}
}

func TestHistoryService_ThumbHash_AndEnsureItemBlobsRemoteFallback(t *testing.T) {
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

	ctx, cancel := context.WithCancel(context.Background())
	mockPlat := platform.NewMockPlatform()
	mockPlat.SetAccessibilityTrusted(true)
	emitter := &recordingEmitter{}
	svc := history.NewService(cfgMgr, st, blobMgr, mockPlat, mockPlat, mockPlat, emitter)
	defer func() {
		cancel()
		svc.Wait()
	}()
	svc.StartBackgroundWorkers(ctx)

	// 1. 本地采集图片生成缩略图后，preview_meta 中包含非空 64 位 "thumbHash" 且与磁盘缩略图 SHA-256 一致
	img := image.NewNRGBA(image.Rect(0, 0, 320, 260))
	img.SetNRGBA(12, 12, color.NRGBA{R: 200, G: 80, B: 40, A: 255})
	var tiffBuf bytes.Buffer
	if err := tiff.Encode(&tiffBuf, img, nil); err != nil {
		t.Fatalf("tiff.Encode() error = %v", err)
	}

	if err := svc.Ingest(ctx, capture.IngestPayload{
		PrimaryType:   model.TypeImage,
		PlainText:     "Image fallback caption",
		RawImageBytes: tiffBuf.Bytes(),
		PreviewMeta:   map[string]any{},
		SourceApp:     platform.AppInfo{BundleID: "com.apple.Preview", Name: "Preview"},
	}); err != nil {
		t.Fatalf("Ingest(image) error = %v", err)
	}

	var imgItem model.ClipItemSummary
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		list, listErr := svc.ListItems(ctx, model.ListQuery{Filter: model.FilterImage, Limit: 10})
		if listErr == nil && len(list.Items) == 1 && strings.Contains(list.Items[0].PreviewMeta, `"thumbReady":true`) {
			imgItem = list.Items[0]
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if imgItem.ID == "" {
		t.Fatal("timed out waiting for async thumbnail generation")
	}

	var meta map[string]any
	if err := json.Unmarshal([]byte(imgItem.PreviewMeta), &meta); err != nil {
		t.Fatalf("unmarshal preview_meta error = %v", err)
	}
	imgBlobHash, _ := meta["blobHash"].(string)
	thumbHash, _ := meta["thumbHash"].(string)
	if !blob.IsValidSHA256Hex(thumbHash) {
		t.Fatalf("expected 64-char lowercase hex thumbHash in preview_meta, got %q (meta=%s)", thumbHash, imgItem.PreviewMeta)
	}
	thumbDiskBytes, err := os.ReadFile(blobMgr.ThumbPath(imgBlobHash))
	if err != nil {
		t.Fatalf("read disk thumb error = %v", err)
	}
	expectedThumbSum := sha256.Sum256(thumbDiskBytes)
	if thumbHash != hex.EncodeToString(expectedThumbSum[:]) {
		t.Fatalf("thumbHash %s does not match disk thumb sha256 %x", thumbHash, expectedThumbSum)
	}

	// 再次采集同一张图片（命中磁盘已有缩略图分支），验证 preview_meta 依然保留相同的 64 位 thumbHash
	if err := svc.Ingest(ctx, capture.IngestPayload{
		PrimaryType:   model.TypeImage,
		PlainText:     "Image fallback caption",
		RawImageBytes: tiffBuf.Bytes(),
		PreviewMeta:   map[string]any{},
		SourceApp:     platform.AppInfo{BundleID: "com.apple.Preview", Name: "Preview"},
	}); err != nil {
		t.Fatalf("re-Ingest(image) error = %v", err)
	}
	reDetail, err := svc.GetItemDetail(ctx, imgItem.ID)
	if err != nil {
		t.Fatalf("GetItemDetail() error = %v", err)
	}
	var reMeta map[string]any
	if err := json.Unmarshal([]byte(reDetail.PreviewMeta), &reMeta); err != nil {
		t.Fatalf("unmarshal re-ingested preview_meta error = %v", err)
	}
	if gotReHash, _ := reMeta["thumbHash"].(string); gotReHash != thumbHash {
		t.Fatalf("expected re-ingested image to keep thumbHash %q, got %q", thumbHash, gotReHash)
	}

	// 2. 删除本地原图 Blob 模拟尚未预取的云端大对象，测试 EnsureItemBlobs 与 PasteItem 穿透与失败保护
	origPNGBytes, err := blobMgr.GetBytes(imgBlobHash)
	if err != nil {
		t.Fatalf("GetBytes(imgBlobHash) error = %v", err)
	}
	if err := os.Remove(blobMgr.BlobPath(imgBlobHash)); err != nil {
		t.Fatalf("os.Remove(origBlob) error = %v", err)
	}

	var remoteCalls atomic.Int32
	var allowRemote atomic.Bool
	blobMgr.SetRemoteProvider(blob.RemoteBlobProviderFunc(func(_ context.Context, plainSHA256 string) ([]byte, error) {
		remoteCalls.Add(1)
		if !allowRemote.Load() {
			return nil, errors.New("offline")
		}
		if plainSHA256 == imgBlobHash {
			return origPNGBytes, nil
		}
		return nil, errors.New("unknown hash")
	}))

	// 2a. PastePlainText 模式无需拉取原图直接成功，远端调用次数为 0
	if err := svc.EnsureItemBlobs(ctx, imgItem.ID, model.PastePlainText); err != nil {
		t.Fatalf("EnsureItemBlobs(PastePlainText) expected nil error, got %v", err)
	}
	if got := remoteCalls.Load(); got != 0 {
		t.Fatalf("expected 0 remote fetches for PastePlainText, got %d", got)
	}

	// 2b. PasteOriginal 且远端离线失败时：EnsureItemBlobs 与 PasteItem 均返回错误，且绝不触发 WriteFormats 或 RestoreFocusAndPaste
	mockPlat.LastWrite = platform.WrittenClipboard{}
	pasteCallsBefore := mockPlat.PasteCalls

	if err := svc.EnsureItemBlobs(ctx, imgItem.ID, model.PasteOriginal); err == nil {
		t.Fatal("expected EnsureItemBlobs(PasteOriginal) to fail when remote fetch fails")
	}
	if err := svc.PasteItem(ctx, imgItem.ID, model.PasteOriginal); err == nil {
		t.Fatal("expected PasteItem(PasteOriginal) to fail when remote fetch fails")
	}
	if len(mockPlat.LastWrite.Formats) != 0 || len(mockPlat.LastWrite.FileURLs) != 0 {
		t.Fatalf("expected WriteFormats not invoked on failed remote fetch, got %+v", mockPlat.LastWrite)
	}
	if mockPlat.PasteCalls != pasteCallsBefore {
		t.Fatalf("expected RestoreFocusAndPaste not invoked on failed remote fetch, got %d vs %d", mockPlat.PasteCalls, pasteCallsBefore)
	}

	// 2c. PasteOriginal 且远端可拉取时：自动拉回落盘并成功完成原图粘贴
	remoteCalls.Store(0)
	allowRemote.Store(true)
	if err := svc.EnsureItemBlobs(ctx, imgItem.ID, model.PasteOriginal); err != nil {
		t.Fatalf("EnsureItemBlobs(PasteOriginal) online error = %v", err)
	}
	if got := remoteCalls.Load(); got != 1 {
		t.Fatalf("expected 1 remote fetch during EnsureItemBlobs, got %d", got)
	}
	if err := svc.PasteItem(ctx, imgItem.ID, model.PasteOriginal); err != nil {
		t.Fatalf("PasteItem(PasteOriginal) after EnsureItemBlobs error = %v", err)
	}
	if got := remoteCalls.Load(); got != 1 {
		t.Fatalf("expected PasteItem to reuse locally cached blob without extra fetch, got %d", got)
	}
	if len(mockPlat.LastWrite.Formats) != 1 || !bytes.Equal(mockPlat.LastWrite.Formats[0].Bytes, origPNGBytes) {
		t.Fatalf("expected original PNG written to clipboard")
	}
	if mockPlat.PasteCalls != pasteCallsBefore+1 {
		t.Fatalf("expected RestoreFocusAndPaste called once on successful paste, got %d", mockPlat.PasteCalls)
	}

	// 2d. 对 >16KB 外部 Blob 直接调用 PasteItem(PasteOriginal) 时也能通过 GetBytesContext 透明拉回
	if err := os.Remove(blobMgr.BlobPath(imgBlobHash)); err != nil {
		t.Fatalf("os.Remove(origBlob second time) error = %v", err)
	}
	if err := svc.PasteItem(ctx, imgItem.ID, model.PasteOriginal); err != nil {
		t.Fatalf("direct PasteItem(PasteOriginal) remote fetch error = %v", err)
	}
	if got := remoteCalls.Load(); got != 2 {
		t.Fatalf("expected direct PasteItem to fetch missing blob once (total 2), got %d", got)
	}
}

func TestHistoryService_FileSyncIngest_StagePaste_AndSaveAs(t *testing.T) {
	tmp := t.TempDir()
	cfgMgr, _ := config.NewFileManager(filepath.Join(tmp, "config.json"))
	blobMgr, _ := blob.NewFSManager(filepath.Join(tmp, "blobs"), filepath.Join(tmp, "thumbs"), filepath.Join(tmp, "icons"))
	st, err := store.OpenSQLiteStore(filepath.Join(tmp, "clipgear.db"))
	if err != nil {
		t.Fatalf("OpenSQLiteStore() error = %v", err)
	}
	defer st.Close()

	ctx := context.Background()
	mockPlat := platform.NewMockPlatform()
	emitter := &recordingEmitter{}
	svc := history.NewService(cfgMgr, st, blobMgr, mockPlat, mockPlat, mockPlat, emitter)
	defer svc.Wait()

	srcDir := filepath.Join(tmp, "src")
	if err := os.MkdirAll(srcDir, 0o755); err != nil {
		t.Fatalf("MkdirAll(srcDir) error = %v", err)
	}

	// 1. 普通文件（含 <=16KB 内联、0B 空文件、>16KB 外部 Blob）在开启文件同步且未超限时写入 syncedFiles
	smallFile := filepath.Join(srcDir, "note.txt")
	emptyFile := filepath.Join(srcDir, "empty.txt")
	largePayload := bytes.Repeat([]byte("clipgear-file-sync-"), 1200) // ~22.8 KB > 16 KB
	largeFile := filepath.Join(srcDir, "archive.bin")
	_ = os.WriteFile(smallFile, []byte("hello file sync"), 0o644)
	_ = os.WriteFile(emptyFile, nil, 0o644)
	_ = os.WriteFile(largeFile, largePayload, 0o644)

	if err := svc.Ingest(ctx, capture.IngestPayload{
		PrimaryType: model.TypeFile,
		FileURLs:    []string{smallFile, emptyFile, largeFile},
		PreviewMeta: map[string]any{},
		SourceApp:   platform.AppInfo{BundleID: "com.apple.finder", Name: "Finder"},
	}); err != nil {
		t.Fatalf("Ingest synced files error = %v", err)
	}

	list, err := svc.ListItems(ctx, model.ListQuery{Filter: model.FilterFile, Limit: 10})
	if err != nil || len(list.Items) != 1 {
		t.Fatalf("expected 1 synced file item, got len=%d err=%v", len(list.Items), err)
	}
	syncedItemID := list.Items[0].ID
	if !model.HasSyncedFilesMeta(list.Items[0].PreviewMeta) {
		t.Fatalf("expected PreviewMeta to carry syncedFiles, got %s", list.Items[0].PreviewMeta)
	}

	// 删除原始源文件后，由于已同步内容在本地内联/Blob 中，GetItemDetail 标记 Synced=true, Exists=false
	_ = os.Remove(smallFile)
	_ = os.Remove(emptyFile)
	_ = os.Remove(largeFile)

	detailBeforeStage, err := svc.GetItemDetail(ctx, syncedItemID)
	if err != nil || len(detailBeforeStage.Files) != 3 {
		t.Fatalf("GetItemDetail() error = %v, files=%+v", err, detailBeforeStage.Files)
	}
	for _, f := range detailBeforeStage.Files {
		if f.Exists || !f.Synced {
			t.Fatalf("expected Exists=false Synced=true after removing source files, got %+v", f)
		}
	}

	// PasteItem(PasteOriginal) 自动释放暂存文件并写入系统剪贴板 FileURLs
	if err := svc.PasteItem(ctx, syncedItemID, model.PasteOriginal); err != nil {
		t.Fatalf("PasteItem(synced files after source deleted) error = %v", err)
	}
	if len(mockPlat.LastWrite.FileURLs) != 3 {
		t.Fatalf("expected 3 staged FileURLs written on PasteItem, got %+v", mockPlat.LastWrite.FileURLs)
	}
	for _, stagedPath := range mockPlat.LastWrite.FileURLs {
		if _, err := os.Stat(stagedPath); err != nil {
			t.Fatalf("expected staged file %q to exist: %v", stagedPath, err)
		}
	}

	// 多文件另存为到目录（且已有同名文件时自动消歧，不静默覆盖）
	planMulti, err := svc.PrepareSaveAs(ctx, syncedItemID)
	if err != nil || planMulti.Mode != model.SaveAsDirectory {
		t.Fatalf("expected SaveAsDirectory plan for 3 files, got %+v, err=%v", planMulti, err)
	}
	exportDir := filepath.Join(tmp, "export-multi")
	_ = os.MkdirAll(exportDir, 0o755)
	_ = os.WriteFile(filepath.Join(exportDir, "note.txt"), []byte("existing-do-not-overwrite"), 0o644)

	if _, err := svc.SaveItemToPath(ctx, syncedItemID, exportDir); err != nil {
		t.Fatalf("SaveItemToPath(multi) error = %v", err)
	}
	if gotExisting, _ := os.ReadFile(filepath.Join(exportDir, "note.txt")); string(gotExisting) != "existing-do-not-overwrite" {
		t.Fatalf("expected existing note.txt preserved, got %q", string(gotExisting))
	}
	if gotDisambig, _ := os.ReadFile(filepath.Join(exportDir, "note (2).txt")); string(gotDisambig) != "hello file sync" {
		t.Fatalf("expected disambiguated note (2).txt content, got %q", string(gotDisambig))
	}
	if gotLarge, _ := os.ReadFile(filepath.Join(exportDir, "archive.bin")); !bytes.Equal(gotLarge, largePayload) {
		t.Fatalf("expected exported archive.bin bytes to match")
	}

	// 2. 文件夹与关闭开关的文件仅保留本地路径引用（不写入 syncedFiles）
	subFolder := filepath.Join(srcDir, "my-folder")
	_ = os.MkdirAll(filepath.Join(subFolder, "nested"), 0o755)
	_ = os.WriteFile(filepath.Join(subFolder, "nested", "inner.txt"), []byte("folder-data"), 0o644)
	if err := svc.Ingest(ctx, capture.IngestPayload{
		PrimaryType: model.TypeFile,
		FileURLs:    []string{subFolder},
		PreviewMeta: map[string]any{},
		SourceApp:   platform.AppInfo{BundleID: "com.apple.finder", Name: "Finder"},
	}); err != nil {
		t.Fatalf("Ingest folder error = %v", err)
	}

	_, _ = cfgMgr.Update(func(c *config.AppConfig) error {
		c.SyncFilesEnabled = false
		return nil
	})
	singleLocal := filepath.Join(srcDir, "local-only.txt")
	_ = os.WriteFile(singleLocal, []byte("local-only-bytes"), 0o644)
	if err := svc.Ingest(ctx, capture.IngestPayload{
		PrimaryType: model.TypeFile,
		FileURLs:    []string{singleLocal},
		PreviewMeta: map[string]any{},
		SourceApp:   platform.AppInfo{BundleID: "com.apple.finder", Name: "Finder"},
	}); err != nil {
		t.Fatalf("Ingest local-only file error = %v", err)
	}

	allFiles, _ := svc.ListItems(ctx, model.ListQuery{Filter: model.FilterFile, Limit: 10})
	if len(allFiles.Items) != 3 {
		t.Fatalf("expected 3 file items, got %d", len(allFiles.Items))
	}
	localFileID := allFiles.Items[0].ID
	folderItemID := allFiles.Items[1].ID
	if model.HasSyncedFilesMeta(allFiles.Items[0].PreviewMeta) || model.HasSyncedFilesMeta(allFiles.Items[1].PreviewMeta) {
		t.Fatalf("expected disabled-sync file and folder NOT to have syncedFiles meta")
	}

	// 单文件另存为（SaveAsSingleFile）+ 文件夹禁止导出至自身子目录防护
	planSingle, err := svc.PrepareSaveAs(ctx, localFileID)
	if err != nil || planSingle.Mode != model.SaveAsSingleFile || planSingle.DefaultFileName != "local-only.txt" {
		t.Fatalf("unexpected single file SaveAsPlan: %+v, err=%v", planSingle, err)
	}
	singleTarget := filepath.Join(tmp, "exported-single.txt")
	if _, err := svc.SaveItemToPath(ctx, localFileID, singleTarget); err != nil {
		t.Fatalf("SaveItemToPath(single) error = %v", err)
	}
	if b, _ := os.ReadFile(singleTarget); string(b) != "local-only-bytes" {
		t.Fatalf("unexpected exported single file content: %q", string(b))
	}
	if _, err := svc.SaveItemToPath(ctx, folderItemID, filepath.Join(subFolder, "nested")); err == nil {
		t.Fatal("expected error when exporting directory into its own subdirectory")
	}

	// 3. 图片另存为 PNG + 删除条目后维护任务自动回收暂存目录
	img := image.NewNRGBA(image.Rect(0, 0, 16, 16))
	img.SetNRGBA(1, 1, color.NRGBA{G: 200, A: 255})
	var pngBuf bytes.Buffer
	_ = png.Encode(&pngBuf, img)
	if err := svc.Ingest(ctx, capture.IngestPayload{
		PrimaryType:   model.TypeImage,
		RawImageBytes: pngBuf.Bytes(),
		PreviewMeta:   map[string]any{},
		SourceApp:     platform.AppInfo{BundleID: "com.apple.Preview", Name: "Preview"},
	}); err != nil {
		t.Fatalf("Ingest image error = %v", err)
	}
	imgList, _ := svc.ListItems(ctx, model.ListQuery{Filter: model.FilterImage, Limit: 5})
	imgPlan, err := svc.PrepareSaveAs(ctx, imgList.Items[0].ID)
	if err != nil || imgPlan.Mode != model.SaveAsSingleFile || !strings.HasSuffix(imgPlan.DefaultFileName, ".png") {
		t.Fatalf("unexpected image SaveAsPlan: %+v, err=%v", imgPlan, err)
	}
	imgOut := filepath.Join(tmp, "saved-clip.png")
	if _, err := svc.SaveItemToPath(ctx, imgList.Items[0].ID, imgOut); err != nil {
		t.Fatalf("SaveItemToPath(image) error = %v", err)
	}
	if stOut, err := os.Stat(imgOut); err != nil || stOut.Size() == 0 {
		t.Fatalf("expected exported PNG non-empty, err=%v", err)
	}

	if err := svc.DeleteItem(ctx, syncedItemID); err != nil {
		t.Fatalf("DeleteItem(syncedItemID) error = %v", err)
	}
	if err := svc.RunMaintenanceNow(ctx); err != nil {
		t.Fatalf("RunMaintenanceNow() error = %v", err)
	}
	if _, err := os.Stat(filepath.Dir(blobMgr.StagedFilePath(syncedItemID, "note.txt"))); !os.IsNotExist(err) {
		t.Fatalf("expected staged directory for deleted item pruned, stat err=%v", err)
	}
}

func TestHistoryService_PromotesTempClipboardImages_DedupsReencodedPixels_AndSuppressesRelayEcho(t *testing.T) {
	tmp := t.TempDir()
	cfgMgr, err := config.NewFileManager(filepath.Join(tmp, "config.json"))
	if err != nil {
		t.Fatalf("NewFileManager() error = %v", err)
	}
	_, _ = cfgMgr.Update(func(c *config.AppConfig) error {
		c.SyncFilesEnabled = true
		c.MaxFileSyncSizeMB = 10
		return nil
	})
	st, err := store.OpenSQLiteStore(filepath.Join(tmp, "clipgear.db"))
	if err != nil {
		t.Fatalf("OpenSQLiteStore() error = %v", err)
	}
	defer st.Close()

	blobMgr, err := blob.NewFSManager(
		filepath.Join(tmp, "blobs"),
		filepath.Join(tmp, "thumbs"),
		filepath.Join(tmp, "icons"),
	)
	if err != nil {
		t.Fatalf("NewFSManager() error = %v", err)
	}
	mockPlat := platform.NewMockPlatform()
	svc := history.NewService(cfgMgr, st, blobMgr, mockPlat, mockPlat, mockPlat, nil)
	ctx, cancel := context.WithCancel(context.Background())
	svc.StartBackgroundWorkers(ctx)
	defer func() {
		cancel()
		svc.Wait()
	}()

	// 构造原始截图（BestSpeed PNG）与跨端重编码后的同像素副本（BestCompression PNG）
	img := image.NewNRGBA(image.Rect(0, 0, 32, 20))
	img.SetNRGBA(5, 6, color.NRGBA{R: 30, G: 160, B: 240, A: 255})
	var pngOrig, pngReencoded bytes.Buffer
	_ = (&png.Encoder{CompressionLevel: png.BestSpeed}).Encode(&pngOrig, img)
	_ = (&png.Encoder{CompressionLevel: png.BestCompression}).Encode(&pngReencoded, img)

	antigravityApp := platform.AppInfo{BundleID: "com.google.antigravity", Name: "Antigravity"}

	// 1. 先采集原始截图（TypeImage）
	if err := svc.Ingest(ctx, capture.IngestPayload{
		PrimaryType:   model.TypeImage,
		RawImageBytes: pngOrig.Bytes(),
		PreviewMeta:   map[string]any{},
		SourceApp:     antigravityApp,
	}); err != nil {
		t.Fatalf("Ingest original screenshot error = %v", err)
	}

	// 2. 模拟远控软件/跨端剪贴板连续 3 次把同一张图落盘成无扩展名及带扩展名的 `<微秒时间戳>_<UUID>` 临时文件写回剪贴板
	tempNames := []string{
		"1796435909831000_AE84CB11-2233-4455-6677-8899AABBCCDD",
		"1796436857668000_E69F7411-2233-4455-6677-8899AABBCCDD.png",
		"1796436864977000_533F8811-2233-4455-6677-8899AABBCCDD.png",
	}
	for _, name := range tempNames {
		fp := filepath.Join(tmp, name)
		if err := os.WriteFile(fp, pngReencoded.Bytes(), 0o644); err != nil {
			t.Fatalf("WriteFile(%s) error = %v", name, err)
		}
		if err := svc.Ingest(ctx, capture.IngestPayload{
			PrimaryType: model.TypeFile,
			FileURLs:    []string{fp},
			PreviewMeta: map[string]any{"firstName": name},
			SourceApp:   antigravityApp,
		}); err != nil {
			t.Fatalf("Ingest temp image file %s error = %v", name, err)
		}
	}

	// 验证：文件列表必须为 0 条（绝不产生 [云端] 乱码临时文件），图片列表仅保留唯一 1 条且回环被静默拦截（CopyCount == 1）
	filesRes, _ := svc.ListItems(ctx, model.ListQuery{Filter: model.FilterFile, Limit: 10})
	if len(filesRes.Items) != 0 {
		t.Fatalf("expected 0 TypeFile records for transient clipboard images, got %+v", filesRes.Items)
	}
	imgsRes, _ := svc.ListItems(ctx, model.ListQuery{Filter: model.FilterImage, Limit: 10})
	if len(imgsRes.Items) != 1 || imgsRes.Items[0].CopyCount != 1 {
		t.Fatalf("expected 1 deduplicated TypeImage with CopyCount=1, got %+v", imgsRes.Items)
	}

	// 3. 验证首次直接收到无扩展名的 `<微秒时间戳>_<UUID>` 临时图片文件时，也能独立识别升级为 TypeImage
	img2 := image.NewNRGBA(image.Rect(0, 0, 20, 20))
	img2.SetNRGBA(2, 2, color.NRGBA{R: 250, G: 90, B: 20, A: 255})
	var png2 bytes.Buffer
	_ = png.Encode(&png2, img2)
	directTempImg := filepath.Join(tmp, "1796437000123000_99AABBCC11223344")
	_ = os.WriteFile(directTempImg, png2.Bytes(), 0o644)
	if err := svc.Ingest(ctx, capture.IngestPayload{
		PrimaryType: model.TypeFile,
		FileURLs:    []string{directTempImg},
		PreviewMeta: map[string]any{},
		SourceApp:   antigravityApp,
	}); err != nil {
		t.Fatalf("Ingest direct extensionless temp image error = %v", err)
	}
	imgsRes2, _ := svc.ListItems(ctx, model.ListQuery{Filter: model.FilterImage, Limit: 10})
	if len(imgsRes2.Items) != 2 {
		t.Fatalf("expected 2 TypeImage items after direct temp image promotion, got %d", len(imgsRes2.Items))
	}

	// 4. 验证在 Finder 中显式复制真实 .png 文件时，严格保留为 TypeFile 并正常支持文件云同步元数据
	finderPNG := filepath.Join(tmp, "brand-logo.png")
	_ = os.WriteFile(finderPNG, png2.Bytes(), 0o644)
	if err := svc.Ingest(ctx, capture.IngestPayload{
		PrimaryType: model.TypeFile,
		FileURLs:    []string{finderPNG},
		PreviewMeta: map[string]any{},
		SourceApp:   platform.AppInfo{BundleID: "com.apple.finder", Name: "Finder"},
	}); err != nil {
		t.Fatalf("Ingest Finder PNG file error = %v", err)
	}
	filesRes2, _ := svc.ListItems(ctx, model.ListQuery{Filter: model.FilterFile, Limit: 10})
	if len(filesRes2.Items) != 1 || !strings.Contains(filesRes2.Items[0].PreviewMeta, `"firstName":"brand-logo.png"`) {
		t.Fatalf("expected Finder PNG copy preserved as TypeFile, got %+v", filesRes2.Items)
	}

	// 5. 验证 QQ NT 仅提供 nt_data/Pic 缓存路径（无原生位图格式）时，可读图片文件自动升级为 TypeImage；
	//    而非图片文件（或由 Finder 复制）严格保持 TypeFile
	img3 := image.NewNRGBA(image.Rect(0, 0, 18, 18))
	img3.SetNRGBA(4, 4, color.NRGBA{R: 15, G: 210, B: 110, A: 255})
	var png3 bytes.Buffer
	_ = png.Encode(&png3, img3)

	qqPicDir := filepath.Join(tmp, "nt_qq_test", "nt_data", "Pic", "2026-12", "Ori")
	if err := os.MkdirAll(qqPicDir, 0o755); err != nil {
		t.Fatalf("MkdirAll(qqPicDir) error = %v", err)
	}
	qqPicFile := filepath.Join(qqPicDir, "fa580bcabb4a169c3758f4982abf192d.png")
	if err := os.WriteFile(qqPicFile, png3.Bytes(), 0o644); err != nil {
		t.Fatalf("WriteFile(qqPicFile) error = %v", err)
	}
	qqApp := platform.AppInfo{BundleID: "com.tencent.qq", Name: "QQ"}
	if err := svc.Ingest(ctx, capture.IngestPayload{
		PrimaryType: model.TypeFile,
		FileURLs:    []string{qqPicFile},
		PreviewMeta: map[string]any{},
		SourceApp:   qqApp,
	}); err != nil {
		t.Fatalf("Ingest QQ nt_data/Pic file error = %v", err)
	}
	imgsRes3, _ := svc.ListItems(ctx, model.ListQuery{Filter: model.FilterImage, Limit: 10})
	if len(imgsRes3.Items) != 3 {
		t.Fatalf("expected 3 TypeImage items after QQ nt_data/Pic promotion, got %d", len(imgsRes3.Items))
	}

	qqRecvDir := filepath.Join(tmp, "nt_qq_test", "nt_data", "File", "2026-12")
	if err := os.MkdirAll(qqRecvDir, 0o755); err != nil {
		t.Fatalf("MkdirAll(qqRecvDir) error = %v", err)
	}
	qqRecvDoc := filepath.Join(qqRecvDir, "received-note.txt")
	if err := os.WriteFile(qqRecvDoc, []byte("plain document content"), 0o644); err != nil {
		t.Fatalf("WriteFile(qqRecvDoc) error = %v", err)
	}
	if err := svc.Ingest(ctx, capture.IngestPayload{
		PrimaryType: model.TypeFile,
		FileURLs:    []string{qqRecvDoc},
		PreviewMeta: map[string]any{},
		SourceApp:   qqApp,
	}); err != nil {
		t.Fatalf("Ingest QQ nt_data/File doc error = %v", err)
	}
	filesRes3, _ := svc.ListItems(ctx, model.ListQuery{Filter: model.FilterFile, Limit: 10})
	if len(filesRes3.Items) != 2 || !strings.Contains(filesRes3.Items[0].PreviewMeta, `"firstName":"received-note.txt"`) {
		t.Fatalf("expected QQ non-image file preserved as TypeFile, got %+v", filesRes3.Items)
	}

	// 6. 验证 AutoRelay 登记 relay 指纹后，第三方远控软件剥离 self-write 回写相同内容被直接拦截
	st.RecordClipboardEcho([]string{"relay:" + model.HashText("relayed-from-other-device")}, 5*time.Second)
	if err := svc.Ingest(ctx, capture.IngestPayload{
		PrimaryType: model.TypeText,
		PlainText:   "relayed-from-other-device",
		SourceApp:   antigravityApp,
	}); err != nil {
		t.Fatalf("Ingest relayed echo text error = %v", err)
	}
	textRes, _ := svc.ListItems(ctx, model.ListQuery{Filter: model.FilterText, Limit: 10})
	if len(textRes.Items) != 0 {
		t.Fatalf("expected relayed echo text suppressed, got %+v", textRes.Items)
	}
}

func TestHistoryService_LocateItem_PasteItems_AndDeleteItems(t *testing.T) {
	tmp := t.TempDir()
	cfgMgr, err := config.NewFileManager(filepath.Join(tmp, "config.json"))
	if err != nil {
		t.Fatalf("NewFileManager() error = %v", err)
	}
	_, _ = cfgMgr.Update(func(c *config.AppConfig) error {
		c.MoveToTopOnPaste = true
		return nil
	})
	st, err := store.OpenSQLiteStore(filepath.Join(tmp, "clipgear.db"))
	if err != nil {
		t.Fatalf("OpenSQLiteStore() error = %v", err)
	}
	defer st.Close()

	blobMgr, err := blob.NewFSManager(
		filepath.Join(tmp, "blobs"),
		filepath.Join(tmp, "thumbs"),
		filepath.Join(tmp, "icons"),
	)
	if err != nil {
		t.Fatalf("NewFSManager() error = %v", err)
	}
	mockPlat := platform.NewMockPlatform()
	svc := history.NewService(cfgMgr, st, blobMgr, mockPlat, mockPlat, mockPlat, nil)
	svc.SetMultiPasteStepDelayForTest(0)

	ctx, cancel := context.WithCancel(context.Background())
	svc.StartBackgroundWorkers(ctx)
	defer func() {
		cancel()
		svc.Wait()
	}()

	srcApp := platform.AppInfo{BundleID: "com.apple.Notes", Name: "Notes"}

	// 1. 写入两条文本与一条富文本记录
	_ = svc.Ingest(ctx, capture.IngestPayload{
		PrimaryType: model.TypeText,
		PlainText:   "first line",
		SourceApp:   srcApp,
	})
	time.Sleep(2 * time.Millisecond)
	_ = svc.Ingest(ctx, capture.IngestPayload{
		PrimaryType: model.TypeRichText,
		PlainText:   "bold second",
		ExtraFormats: []platform.FormatData{
			{UTI: "public.html", Bytes: []byte("<html><body><!--StartFragment--><b>bold second</b><!--EndFragment--></body></html>")},
		},
		SourceApp: srcApp,
	})
	time.Sleep(2 * time.Millisecond)
	_ = svc.Ingest(ctx, capture.IngestPayload{
		PrimaryType: model.TypeLink,
		PlainText:   "https://clipgear.dev/docs",
		SourceApp:   srcApp,
	})

	list1, err := svc.ListItems(ctx, model.ListQuery{Filter: model.FilterAll, Limit: 10})
	if err != nil || len(list1.Items) != 3 {
		t.Fatalf("ListItems() len=%d, err=%v", len(list1.Items), err)
	}
	// list1.Items[2] = "first line", list1.Items[1] = "bold second", list1.Items[0] = "https://clipgear.dev/docs"
	idFirst := list1.Items[2].ID
	idSecond := list1.Items[1].ID
	idLink := list1.Items[0].ID

	// 2. 按用户选择顺序 [idFirst, idSecond, idLink] 原格式合并粘贴：单次写入同时输出换行拼接文本与合并 HTML，且置顶保持所选顺序
	if err := svc.PasteItems(ctx, []string{idFirst, idSecond, idLink}, model.PasteOriginal); err != nil {
		t.Fatalf("PasteItems(original text+rich+link) error = %v", err)
	}
	var gotPlain, gotHTML string
	for _, f := range mockPlat.LastWrite.Formats {
		if f.UTI == "public.utf8-plain-text" {
			gotPlain = string(f.Bytes)
		}
		if f.UTI == "public.html" {
			gotHTML = string(f.Bytes)
		}
	}
	if gotPlain != "first line\nbold second\nhttps://clipgear.dev/docs" {
		t.Fatalf("unexpected merged plain text: %q", gotPlain)
	}
	if !strings.Contains(gotHTML, "<div>first line</div>") || !strings.Contains(gotHTML, "<div><b>bold second</b></div>") {
		t.Fatalf("unexpected merged HTML: %q", gotHTML)
	}

	// 验证合并后的临时文本开启了回环抑制，不会污染剪贴板历史
	_ = svc.Ingest(ctx, capture.IngestPayload{
		PrimaryType: model.TypeText,
		PlainText:   gotPlain,
		SourceApp:   srcApp,
	})
	afterPasteList, _ := svc.ListItems(ctx, model.ListQuery{Filter: model.FilterAll, Limit: 10})
	if len(afterPasteList.Items) != 3 || afterPasteList.Items[0].ID != idFirst || afterPasteList.Items[1].ID != idSecond {
		t.Fatalf("expected 3 items with [idFirst, idSecond, idLink] moved to top in order, got %+v", afterPasteList.Items)
	}

	// 3. 多文件原格式合并粘贴：合并所有文件路径为单次系统剪贴板 FileURLs 投递
	fileA := filepath.Join(tmp, "a.txt")
	fileB := filepath.Join(tmp, "b.txt")
	_ = os.WriteFile(fileA, []byte("aaa"), 0o644)
	_ = os.WriteFile(fileB, []byte("bbb"), 0o644)
	finderApp := platform.AppInfo{BundleID: "com.apple.finder", Name: "Finder"}
	_ = svc.Ingest(ctx, capture.IngestPayload{PrimaryType: model.TypeFile, FileURLs: []string{fileA}, SourceApp: finderApp})
	time.Sleep(2 * time.Millisecond)
	_ = svc.Ingest(ctx, capture.IngestPayload{PrimaryType: model.TypeFile, FileURLs: []string{fileB}, SourceApp: finderApp})

	fileItems, _ := svc.ListItems(ctx, model.ListQuery{Filter: model.FilterFile, Limit: 10})
	if len(fileItems.Items) != 2 {
		t.Fatalf("expected 2 file items, got %d", len(fileItems.Items))
	}
	idFileA := fileItems.Items[1].ID
	idFileB := fileItems.Items[0].ID

	if err := svc.PasteItems(ctx, []string{idFileA, idFileB}, model.PasteOriginal); err != nil {
		t.Fatalf("PasteItems(files original) error = %v", err)
	}
	if len(mockPlat.LastWrite.FileURLs) != 2 || mockPlat.LastWrite.FileURLs[0] != fileA || mockPlat.LastWrite.FileURLs[1] != fileB {
		t.Fatalf("unexpected merged FileURLs: %+v", mockPlat.LastWrite.FileURLs)
	}

	// 纯文本模式粘贴多文件 + 文本：按行拼接路径与文本
	if err := svc.PasteItems(ctx, []string{idFirst, idFileA}, model.PastePlainText); err != nil {
		t.Fatalf("PasteItems(plaintext text+file) error = %v", err)
	}
	if len(mockPlat.LastWrite.Formats) != 1 || string(mockPlat.LastWrite.Formats[0].Bytes) != "first line\n"+fileA {
		t.Fatalf("unexpected plaintext text+file output: %+v", mockPlat.LastWrite.Formats)
	}

	// 4. 含图片或混合批次原格式粘贴：已授权辅助功能时按批次顺序逐段投递；未授权时拒绝多批次投递
	img := image.NewNRGBA(image.Rect(0, 0, 12, 12))
	img.SetNRGBA(1, 1, color.NRGBA{R: 120, G: 80, B: 200, A: 255})
	var pngBuf bytes.Buffer
	_ = png.Encode(&pngBuf, img)
	_ = svc.Ingest(ctx, capture.IngestPayload{
		PrimaryType:   model.TypeImage,
		RawImageBytes: pngBuf.Bytes(),
		SourceApp:     platform.AppInfo{BundleID: "com.apple.Preview", Name: "Preview"},
	})
	imgList, _ := svc.ListItems(ctx, model.ListQuery{Filter: model.FilterImage, Limit: 5})
	idImg := imgList.Items[0].ID

	prevSnapCount := len(mockPlat.PastedSnapshots)
	if err := svc.PasteItems(ctx, []string{idFirst, idSecond, idImg}, model.PasteOriginal); err != nil {
		t.Fatalf("PasteItems(text+text+image) error = %v", err)
	}
	if len(mockPlat.PastedSnapshots)-prevSnapCount != 2 {
		t.Fatalf("expected 2 sequential paste batches (merged text batch + image batch), got %d", len(mockPlat.PastedSnapshots)-prevSnapCount)
	}

	mockPlat.SetAccessibilityTrusted(false)
	if err := svc.PasteItems(ctx, []string{idFirst, idImg}, model.PasteOriginal); err == nil {
		t.Fatal("expected error for multi-batch image+text paste without accessibility permission")
	}
	mockPlat.SetAccessibilityTrusted(true)

	// 5. LocateItem 与 DeleteItems 验证
	loc, err := svc.LocateItem(ctx, idSecond, 20)
	if err != nil || loc.Items[loc.TargetIndex].ID != idSecond {
		t.Fatalf("svc.LocateItem() unexpected: %+v, err=%v", loc, err)
	}
	if err := svc.DeleteItems(ctx, []string{idFileA, idFileB}); err != nil {
		t.Fatalf("DeleteItems() error = %v", err)
	}
	remFiles, _ := svc.ListItems(ctx, model.ListQuery{Filter: model.FilterFile, Limit: 10})
	if len(remFiles.Items) != 0 {
		t.Fatalf("expected 0 file items after DeleteItems, got %d", len(remFiles.Items))
	}
}

func TestHistoryService_WeChatSandboxedContainerFileCaptureAndPaste(t *testing.T) {
	tmp := t.TempDir()
	cfgMgr, err := config.NewFileManager(filepath.Join(tmp, "config.json"))
	if err != nil {
		t.Fatalf("NewFileManager() error = %v", err)
	}
	blobMgr, err := blob.NewFSManager(
		filepath.Join(tmp, "blobs"),
		filepath.Join(tmp, "thumbs"),
		filepath.Join(tmp, "icons"),
	)
	if err != nil {
		t.Fatalf("NewFSManager() error = %v", err)
	}
	st, err := store.OpenSQLiteStore(filepath.Join(tmp, "clipgear.db"))
	if err != nil {
		t.Fatalf("OpenSQLiteStore() error = %v", err)
	}
	defer st.Close()

	ctx, cancel := context.WithCancel(context.Background())
	mockPlat := platform.NewMockPlatform()
	mockPlat.SetAccessibilityTrusted(true)
	emitter := &recordingEmitter{}
	svc := history.NewService(cfgMgr, st, blobMgr, mockPlat, mockPlat, mockPlat, emitter)
	defer func() {
		cancel()
		svc.Wait()
	}()

	wxApp := platform.AppInfo{BundleID: "com.tencent.xinWeChat", Name: "微信"}
	captureStagingDir := filepath.Join(tmp, "capture_staging")
	if err := os.MkdirAll(captureStagingDir, 0o755); err != nil {
		t.Fatalf("MkdirAll(captureStagingDir) error = %v", err)
	}

	// 1. 场景一（开启文件云同步）：微信沙盒容器原路径因 TCC 限制不可直接访问，依靠采集阶段安全作用域生成的临时暂存文件完成入库与粘贴
	unreadableWXPath := filepath.Join(tmp, "no_tcc_access", "Library", "Containers", "com.tencent.xinWeChat", "Data", "Documents", "xwechat_files", "wxid_1", "msg", "file", "2026-12", "产品需求文档.pdf")
	pdfBytes := []byte("%PDF-1.7-wechat-sandboxed-document-payload")
	stageTmp1 := filepath.Join(captureStagingDir, "stage_wx_1.tmp")
	if err := os.WriteFile(stageTmp1, pdfBytes, 0o644); err != nil {
		t.Fatalf("WriteFile(stageTmp1) error = %v", err)
	}

	if err := svc.Ingest(ctx, capture.IngestPayload{
		PrimaryType: model.TypeFile,
		FileURLs:    []string{unreadableWXPath},
		StagedFiles: map[string]string{filepath.Clean(unreadableWXPath): stageTmp1},
		SourceApp:   wxApp,
	}); err != nil {
		t.Fatalf("Ingest(unreadable WeChat container file with staged copy) error = %v", err)
	}
	if _, statErr := os.Stat(stageTmp1); !os.IsNotExist(statErr) {
		t.Fatalf("expected temporary capture staging file %q cleaned up after Ingest, statErr=%v", stageTmp1, statErr)
	}

	list1, err := svc.ListItems(ctx, model.ListQuery{Filter: model.FilterFile, Limit: 10})
	if err != nil || len(list1.Items) != 1 {
		t.Fatalf("expected 1 ingested WeChat file item, got %+v err=%v", list1, err)
	}
	wxSyncedID := list1.Items[0].ID
	if !model.HasSyncedFilesMeta(list1.Items[0].PreviewMeta) {
		t.Fatalf("expected WeChat file <= MaxFileSyncSizeMB stored as syncedFiles, meta=%s", list1.Items[0].PreviewMeta)
	}

	detail1, err := svc.GetItemDetail(ctx, wxSyncedID)
	if err != nil || len(detail1.Files) != 1 || !detail1.Files[0].Synced || !detail1.Files[0].Cached || detail1.Files[0].ByteSize != int64(len(pdfBytes)) {
		t.Fatalf("unexpected GetItemDetail for synced WeChat file: %+v err=%v", detail1, err)
	}

	if err := svc.EnsureItemBlobs(ctx, wxSyncedID, model.PasteOriginal); err != nil {
		t.Fatalf("EnsureItemBlobs(wxSyncedID) error = %v", err)
	}
	if err := svc.PasteItem(ctx, wxSyncedID, model.PasteOriginal); err != nil {
		t.Fatalf("PasteItem(wxSyncedID, PasteOriginal) error = %v", err)
	}
	if len(mockPlat.LastWrite.FileURLs) != 1 {
		t.Fatalf("expected 1 file URL written on PasteItem, got %+v", mockPlat.LastWrite.FileURLs)
	}
	pastedPath1 := mockPlat.LastWrite.FileURLs[0]
	if model.IsExternalAppContainerPath(pastedPath1) {
		t.Fatalf("expected pasted file URL materialized outside WeChat container, got %q", pastedPath1)
	}
	if filepath.Base(pastedPath1) != "产品需求文档.pdf" {
		t.Fatalf("expected original file name preserved on staged paste, got %q", filepath.Base(pastedPath1))
	}
	if gotBytes, rErr := os.ReadFile(pastedPath1); rErr != nil || !bytes.Equal(gotBytes, pdfBytes) {
		t.Fatalf("staged file content mismatch: err=%v got=%q", rErr, gotBytes)
	}

	// 纯文本粘贴应输出可访问的 staged_files 路径而非不可读的微信容器路径
	if err := svc.PasteItem(ctx, wxSyncedID, model.PastePlainText); err != nil {
		t.Fatalf("PasteItem(wxSyncedID, PastePlainText) error = %v", err)
	}
	if len(mockPlat.LastWrite.Formats) != 1 || string(mockPlat.LastWrite.Formats[0].Bytes) != pastedPath1 {
		t.Fatalf("expected PastePlainText to output staged path %q, got %+v", pastedPath1, mockPlat.LastWrite.Formats)
	}

	// 2. 场景二（即使 ClipGear 自身被授予了完全磁盘访问权限、原微信容器路径对本进程可读）：
	//    粘贴与直开定位时也绝不能将原容器路径直接暴露给无沙盒令牌的外部目标应用
	readableWXDir := filepath.Join(tmp, "fda_granted", "Library", "Containers", "com.tencent.xinWeChat", "Data", "Documents", "xwechat_files", "wxid_1", "msg", "file", "2026-12")
	if err := os.MkdirAll(readableWXDir, 0o755); err != nil {
		t.Fatalf("MkdirAll(readableWXDir) error = %v", err)
	}
	readableWXFile := filepath.Join(readableWXDir, "报价明细.xlsx")
	xlsxBytes := []byte("PK-xlsx-mock-spreadsheet-from-wechat")
	if err := os.WriteFile(readableWXFile, xlsxBytes, 0o644); err != nil {
		t.Fatalf("WriteFile(readableWXFile) error = %v", err)
	}
	if err := svc.Ingest(ctx, capture.IngestPayload{
		PrimaryType: model.TypeFile,
		FileURLs:    []string{readableWXFile},
		SourceApp:   wxApp,
	}); err != nil {
		t.Fatalf("Ingest(readableWXFile) error = %v", err)
	}
	list2, _ := svc.ListItems(ctx, model.ListQuery{Filter: model.FilterFile, Limit: 10})
	wxFDAID := list2.Items[0].ID
	if err := svc.PasteItem(ctx, wxFDAID, model.PasteOriginal); err != nil {
		t.Fatalf("PasteItem(wxFDAID) error = %v", err)
	}
	if len(mockPlat.LastWrite.FileURLs) != 1 || model.IsExternalAppContainerPath(mockPlat.LastWrite.FileURLs[0]) {
		t.Fatalf("expected PasteItem even under FDA to materialize outside WeChat container, got %+v", mockPlat.LastWrite.FileURLs)
	}
	resolvedOpen, err := svc.ResolveItemFilePaths(ctx, wxFDAID, 0)
	if err != nil || len(resolvedOpen) != 1 || model.IsExternalAppContainerPath(resolvedOpen[0]) {
		t.Fatalf("expected ResolveItemFilePaths outside WeChat container, got %+v err=%v", resolvedOpen, err)
	}

	// 3. 场景三（关闭文件云同步或大文件超限）：不写入 syncedFiles（零云端配额占用），但本机仍通过 localStagedFiles 接管到 staged_files 并可粘贴、另存为及随条目删除回收
	_, _ = cfgMgr.Update(func(c *config.AppConfig) error {
		c.SyncFilesEnabled = false
		return nil
	})
	unreadableLargeWXPath := filepath.Join(tmp, "no_tcc_access", "Library", "Containers", "com.tencent.xinWeChat", "Data", "Documents", "xwechat_files", "wxid_1", "msg", "file", "2026-12", "离线安装包.zip")
	zipBytes := bytes.Repeat([]byte("PK-local-only-wechat-zip-"), 1024)
	stageTmp3 := filepath.Join(captureStagingDir, "stage_wx_3.tmp")
	if err := os.WriteFile(stageTmp3, zipBytes, 0o644); err != nil {
		t.Fatalf("WriteFile(stageTmp3) error = %v", err)
	}
	if err := svc.Ingest(ctx, capture.IngestPayload{
		PrimaryType: model.TypeFile,
		FileURLs:    []string{unreadableLargeWXPath},
		StagedFiles: map[string]string{filepath.Clean(unreadableLargeWXPath): stageTmp3},
		SourceApp:   wxApp,
	}); err != nil {
		t.Fatalf("Ingest(local-only WeChat container file) error = %v", err)
	}
	if _, statErr := os.Stat(stageTmp3); !os.IsNotExist(statErr) {
		t.Fatalf("expected stageTmp3 consumed/removed after local-only Ingest, statErr=%v", stageTmp3)
	}

	list3, _ := svc.ListItems(ctx, model.ListQuery{Filter: model.FilterFile, Limit: 10})
	wxLocalOnlyID := list3.Items[0].ID
	if model.HasSyncedFilesMeta(list3.Items[0].PreviewMeta) {
		t.Fatalf("expected SyncFilesEnabled=false item NOT marked as fileSync, meta=%s", list3.Items[0].PreviewMeta)
	}
	detail3, err := svc.GetItemDetail(ctx, wxLocalOnlyID)
	if err != nil || len(detail3.Files) != 1 || !detail3.Files[0].Exists || !detail3.Files[0].Cached {
		t.Fatalf("expected localStagedFiles detail Exists=true Cached=true, got %+v err=%v", detail3, err)
	}
	if err := svc.PasteItem(ctx, wxLocalOnlyID, model.PasteOriginal); err != nil {
		t.Fatalf("PasteItem(wxLocalOnlyID) error = %v", err)
	}
	pastedLocalPath := mockPlat.LastWrite.FileURLs[0]
	if model.IsExternalAppContainerPath(pastedLocalPath) || filepath.Base(pastedLocalPath) != "离线安装包.zip" {
		t.Fatalf("unexpected pasted path for local-only WeChat file: %q", pastedLocalPath)
	}
	if gotZip, rErr := os.ReadFile(pastedLocalPath); rErr != nil || !bytes.Equal(gotZip, zipBytes) {
		t.Fatalf("pasted local-only WeChat file bytes mismatch: err=%v", rErr)
	}

	plan3, err := svc.PrepareSaveAs(ctx, wxLocalOnlyID)
	if err != nil || plan3.Mode != model.SaveAsSingleFile || plan3.DefaultFileName != "离线安装包.zip" {
		t.Fatalf("unexpected SaveAsPlan for local-only WeChat file: %+v err=%v", plan3, err)
	}
	exportedZip := filepath.Join(tmp, "exported-offline.zip")
	if _, err := svc.SaveItemToPath(ctx, wxLocalOnlyID, exportedZip); err != nil {
		t.Fatalf("SaveItemToPath(wxLocalOnlyID) error = %v", err)
	}
	if gotExport, rErr := os.ReadFile(exportedZip); rErr != nil || !bytes.Equal(gotExport, zipBytes) {
		t.Fatalf("exported local-only WeChat file bytes mismatch: err=%v", rErr)
	}

	if err := svc.DeleteItem(ctx, wxLocalOnlyID); err != nil {
		t.Fatalf("DeleteItem(wxLocalOnlyID) error = %v", err)
	}
	if err := svc.RunMaintenanceNow(ctx); err != nil {
		t.Fatalf("RunMaintenanceNow() error = %v", err)
	}
	if _, statErr := os.Stat(pastedLocalPath); !os.IsNotExist(statErr) {
		t.Fatalf("expected deleted local-only staged WeChat file pruned on maintenance, statErr=%v", statErr)
	}

	// 4. 场景四（旧版本遗留的无缓存且不可读沙盒容器记录）：粘贴时明确报错提示，绝不静默写入失效容器路径
	legacyUnreadableWX := filepath.Join(tmp, "no_tcc_access", "Library", "Containers", "com.tencent.xinWeChat", "Data", "Documents", "xwechat_files", "wxid_1", "msg", "file", "2026-11", "旧记录.docx")
	if err := svc.Ingest(ctx, capture.IngestPayload{
		PrimaryType: model.TypeFile,
		FileURLs:    []string{legacyUnreadableWX},
		SourceApp:   wxApp,
	}); err != nil {
		t.Fatalf("Ingest(legacyUnreadableWX) error = %v", err)
	}
	list4, _ := svc.ListItems(ctx, model.ListQuery{Filter: model.FilterFile, Limit: 10})
	legacyID := list4.Items[0].ID
	if err := svc.PasteItem(ctx, legacyID, model.PasteOriginal); err == nil {
		t.Fatal("expected PasteItem on uncached unreadable container path to return actionable error")
	}
}

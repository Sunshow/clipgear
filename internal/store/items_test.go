package store_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"clipgear/internal/store"
	"clipgear/pkg/model"
)

func newTestStore(t *testing.T) *store.SQLiteStore {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "clipgear.db")
	st, err := store.OpenSQLiteStore(dbPath)
	if err != nil {
		t.Fatalf("OpenSQLiteStore() error = %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func TestUpsertDedup_EditCollision_AndCollectionUnbind(t *testing.T) {
	ctx := context.Background()
	st := newTestStore(t)

	// 1. 首次写入条目 A 并置顶 + 加入收藏分组
	idA, _ := model.NewID()
	gotID, isDup, err := st.UpsertClipItem(ctx, store.UpsertRecord{
		ID:            idA,
		ContentHash:   model.HashText("alpha"),
		PrimaryType:   model.TypeText,
		PlainText:     "alpha",
		CharCount:     5,
		ByteSize:      5,
		PreviewMeta:   "{}",
		SourceAppID:   "com.apple.Terminal",
		SourceAppName: "Terminal",
		DeviceID:      "dev-1",
		NowMs:         1000,
		Formats: []store.FormatRecord{
			{UTIType: "public.utf8-plain-text", ByteSize: 5, InlineData: []byte("alpha")},
		},
	})
	if err != nil || isDup || gotID != idA {
		t.Fatalf("first upsert failed: id=%q isDup=%v err=%v", gotID, isDup, err)
	}
	if err := st.SetPinned(ctx, idA, true, 1010); err != nil {
		t.Fatalf("SetPinned() error = %v", err)
	}

	colID, _ := model.NewID()
	if _, err := st.CreateCollection(ctx, colID, "常用命令", "folder", 1020); err != nil {
		t.Fatalf("CreateCollection() error = %v", err)
	}
	if err := st.SetItemCollections(ctx, idA, []string{colID}, 1030); err != nil {
		t.Fatalf("SetItemCollections() error = %v", err)
	}

	// 2. 再次复制相同文本 "alpha"（带 HTML 格式）：验证原 ID、置顶与收藏关系保留，copy_count 递增为 2
	newCandidateID, _ := model.NewID()
	gotID2, isDup2, err := st.UpsertClipItem(ctx, store.UpsertRecord{
		ID:            newCandidateID,
		ContentHash:   model.HashText("alpha"),
		PrimaryType:   model.TypeRichText,
		PlainText:     "alpha",
		CharCount:     5,
		ByteSize:      22,
		PreviewMeta:   `{"bgColor":"#1E1E20"}`,
		SourceAppID:   "com.google.Chrome",
		SourceAppName: "Chrome",
		DeviceID:      "dev-1",
		NowMs:         2000,
		Formats: []store.FormatRecord{
			{UTIType: "public.utf8-plain-text", ByteSize: 5, InlineData: []byte("alpha")},
			{UTIType: "public.html", ByteSize: 17, InlineData: []byte("<b>alpha</b>")},
		},
	})
	if err != nil || !isDup2 || gotID2 != idA {
		t.Fatalf("dedup upsert failed: gotID=%q isDup=%v err=%v", gotID2, isDup2, err)
	}

	detailA, formatsA, err := st.GetItemByID(ctx, idA)
	if err != nil {
		t.Fatalf("GetItemByID(A) error = %v", err)
	}
	if !detailA.IsPinned || detailA.CopyCount != 2 || len(formatsA) != 2 || len(detailA.CollectionIDs) != 1 {
		t.Fatalf("unexpected deduped item state: %+v, formats=%d", detailA, len(formatsA))
	}

	// 3. 新增条目 B ("beta")，随后将 B 的文本编辑为 "alpha"，验证撞哈希自动合并置顶与收藏分组且不报唯一约束错误
	idB, _ := model.NewID()
	if _, _, err := st.UpsertClipItem(ctx, store.UpsertRecord{
		ID:          idB,
		ContentHash: model.HashText("beta"),
		PrimaryType: model.TypeText,
		PlainText:   "beta",
		CharCount:   4,
		ByteSize:    4,
		PreviewMeta: "{}",
		NowMs:       3000,
		Formats:     []store.FormatRecord{{UTIType: "public.utf8-plain-text", ByteSize: 4, InlineData: []byte("beta")}},
	}); err != nil {
		t.Fatalf("insert B error = %v", err)
	}

	survivingID, err := st.UpdateItemText(
		ctx, idB, "alpha", model.HashText("alpha"), model.TypeText, "{}",
		store.FormatRecord{UTIType: "public.utf8-plain-text", ByteSize: 5, InlineData: []byte("alpha")},
		4000,
	)
	if err != nil || survivingID != idB {
		t.Fatalf("UpdateItemText collision merge failed: surviving=%q err=%v", survivingID, err)
	}

	// 被合并的旧条目 A 应处于软删除态
	if _, _, err := st.GetItemByID(ctx, idA); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("expected collided item A to be soft-deleted, got err=%v", err)
	}

	detailB, _, err := st.GetItemByID(ctx, idB)
	if err != nil {
		t.Fatalf("GetItemByID(B) error = %v", err)
	}
	if !detailB.IsPinned || len(detailB.CollectionIDs) != 1 {
		t.Fatalf("expected B to inherit pin and collection from collided A, got %+v", detailB)
	}

	// 4. 删除收藏分组后，验证条目上的 CollectionIDs 被物理清除
	if err := st.DeleteCollection(ctx, colID, 5000); err != nil {
		t.Fatalf("DeleteCollection() error = %v", err)
	}
	detailAfterColDel, _, err := st.GetItemByID(ctx, idB)
	if err != nil || len(detailAfterColDel.CollectionIDs) != 0 {
		t.Fatalf("expected collection association cleared after DeleteCollection, got %+v (err=%v)", detailAfterColDel, err)
	}
}

func TestItemLifecycle_SpaceInPath_Collections_AndVacuum(t *testing.T) {
	ctx := context.Background()
	// 验证带空格路径（如 macOS Application Support）下 DSN 解析、文件创建与双连接池读写正常
	dbPath := filepath.Join(t.TempDir(), "Application Support", "ClipGear", "clipgear.db")
	st, err := store.OpenSQLiteStore(dbPath)
	if err != nil {
		t.Fatalf("OpenSQLiteStore(space path) error = %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	if _, err := os.Stat(dbPath); err != nil {
		t.Fatalf("expected literal db file at %q, stat err = %v", dbPath, err)
	}

	id1, _ := model.NewID()
	blobHash := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	if _, _, err := st.UpsertClipItem(ctx, store.UpsertRecord{
		ID:          id1,
		ContentHash: model.HashImage([]byte("img-bytes")),
		PrimaryType: model.TypeImage,
		PlainText:   "",
		CharCount:   0,
		ByteSize:    1024,
		PreviewMeta: `{"blobHash":"` + blobHash + `","thumbReady":false}`,
		NowMs:       1000,
		Formats: []store.FormatRecord{
			{UTIType: "public.png", ByteSize: 1024, BlobHash: blobHash},
		},
	}); err != nil {
		t.Fatalf("UpsertClipItem(image) error = %v", err)
	}

	if err := st.UpdateThumbReady(ctx, id1, `{"blobHash":"`+blobHash+`","thumbReady":true}`); err != nil {
		t.Fatalf("UpdateThumbReady() error = %v", err)
	}
	if err := st.TouchCopiedAt(ctx, id1, 1500); err != nil {
		t.Fatalf("TouchCopiedAt() error = %v", err)
	}

	detail, formats, err := st.GetItemByID(ctx, id1)
	if err != nil {
		t.Fatalf("GetItemByID() error = %v", err)
	}
	if detail.LastCopiedAt != 1500 || len(formats) != 1 || formats[0].BlobHash != blobHash || formats[0].InlineData != nil {
		t.Fatalf("unexpected image detail/formats: detail=%+v formats=%+v", detail, formats)
	}

	col1, err := st.CreateCollection(ctx, "col-1", "分组一", "", 2000)
	if err != nil || col1.Icon != "folder" || col1.SortOrder != 1 {
		t.Fatalf("CreateCollection(col-1) got %+v, err=%v", col1, err)
	}
	col2, err := st.CreateCollection(ctx, "col-2", "分组二", "star", 2010)
	if err != nil || col2.SortOrder != 2 {
		t.Fatalf("CreateCollection(col-2) got %+v, err=%v", col2, err)
	}
	if err := st.RenameCollection(ctx, "col-1", "常用分组", 2020); err != nil {
		t.Fatalf("RenameCollection() error = %v", err)
	}
	if err := st.SetItemCollections(ctx, id1, []string{"col-2", "col-1", "non-existent"}, 2030); err != nil {
		t.Fatalf("SetItemCollections() error = %v", err)
	}

	cols, err := st.ListCollections(ctx)
	if err != nil || len(cols) != 2 {
		t.Fatalf("ListCollections() got %+v, err=%v", cols, err)
	}
	if cols[0].Name != "常用分组" || cols[0].ItemCount != 1 || cols[1].ItemCount != 1 {
		t.Fatalf("unexpected collections state: %+v", cols)
	}

	// 软删除条目后：GetItemByID 不可见、收藏分组计数降为 0、编辑已软删条目返回 ErrNoRows
	if err := st.SoftDeleteItem(ctx, id1, 3000); err != nil {
		t.Fatalf("SoftDeleteItem() error = %v", err)
	}
	if _, _, err := st.GetItemByID(ctx, id1); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("expected ErrNoRows after soft delete, got %v", err)
	}
	if _, err := st.UpdateItemText(ctx, id1, "new", model.HashText("new"), model.TypeText, "{}", store.FormatRecord{
		UTIType: "public.utf8-plain-text", ByteSize: 3, InlineData: []byte("new"),
	}, 3100); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("expected ErrNoRows updating soft-deleted item, got %v", err)
	}

	colsAfterDel, err := st.ListCollections(ctx)
	if err != nil || colsAfterDel[0].ItemCount != 0 {
		t.Fatalf("expected item_count=0 after item soft delete, got %+v (err=%v)", colsAfterDel, err)
	}

	// 软删除后再次写入相同哈希内容应创建新活跃条目而非冲突
	idRe, _ := model.NewID()
	gotReID, isDupRe, err := st.UpsertClipItem(ctx, store.UpsertRecord{
		ID:          idRe,
		ContentHash: model.HashImage([]byte("img-bytes")),
		PrimaryType: model.TypeImage,
		ByteSize:    1024,
		PreviewMeta: `{"blobHash":"` + blobHash + `","thumbReady":true}`,
		NowMs:       3200,
		Formats: []store.FormatRecord{
			{UTIType: "public.png", ByteSize: 1024, BlobHash: blobHash},
		},
	})
	if err != nil || isDupRe || gotReID != idRe {
		t.Fatalf("re-insert after soft delete failed: gotID=%q isDup=%v err=%v", gotReID, isDupRe, err)
	}

	if err := st.Vacuum(ctx); err != nil {
		t.Fatalf("Vacuum() error = %v", err)
	}
}

func TestDualPoolConcurrentReadWrite(t *testing.T) {
	ctx := context.Background()
	st := newTestStore(t)

	seedID, _ := model.NewID()
	if _, _, err := st.UpsertClipItem(ctx, store.UpsertRecord{
		ID:          seedID,
		ContentHash: model.HashText("seed"),
		PrimaryType: model.TypeText,
		PlainText:   "seed",
		CharCount:   4,
		ByteSize:    4,
		PreviewMeta: "{}",
		NowMs:       100,
		Formats:     []store.FormatRecord{{UTIType: "public.utf8-plain-text", ByteSize: 4, InlineData: []byte("seed")}},
	}); err != nil {
		t.Fatalf("seed UpsertClipItem error = %v", err)
	}

	var wg sync.WaitGroup
	errCh := make(chan error, 64)

	// 并发写入协程
	for w := 0; w < 4; w++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for i := 0; i < 15; i++ {
				id, _ := model.NewID()
				txt := fmt.Sprintf("worker-%d-item-%d", worker, i)
				if _, _, err := st.UpsertClipItem(ctx, store.UpsertRecord{
					ID:          id,
					ContentHash: model.HashText(txt),
					PrimaryType: model.TypeText,
					PlainText:   txt,
					CharCount:   len(txt),
					ByteSize:    int64(len(txt)),
					PreviewMeta: "{}",
					NowMs:       int64(1000 + worker*100 + i),
					Formats:     []store.FormatRecord{{UTIType: "public.utf8-plain-text", ByteSize: int64(len(txt)), InlineData: []byte(txt)}},
				}); err != nil {
					errCh <- fmt.Errorf("concurrent upsert: %w", err)
					return
				}
			}
		}(w)
	}

	// 并发只读协程
	for r := 0; r < 6; r++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 20; i++ {
				if _, _, err := st.GetItemByID(ctx, seedID); err != nil {
					errCh <- fmt.Errorf("concurrent GetItemByID: %w", err)
					return
				}
				if _, err := st.ListCollections(ctx); err != nil {
					errCh <- fmt.Errorf("concurrent ListCollections: %w", err)
					return
				}
			}
		}()
	}

	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatalf("concurrent dual-pool test failed: %v", err)
	}
}

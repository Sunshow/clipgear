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
	"clipgear/pkg/syncproto"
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

func TestFavoriteAndNote_LegacyMigration_Search_CleanupExemption_AndSync(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "legacy_clipgear.db")

	// 1. 构造旧版无 is_favorite / note 字段且 clip_fts 仅两列的 SQLite 库，验证平滑升级与 FTS 重建
	rawDB, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("sql.Open(legacy) error = %v", err)
	}
	legacyDDL := `
	CREATE TABLE clip_items (
		seq             INTEGER PRIMARY KEY AUTOINCREMENT,
		id              TEXT NOT NULL UNIQUE,
		content_hash    TEXT NOT NULL,
		primary_type    TEXT NOT NULL,
		plain_text      TEXT NOT NULL DEFAULT '',
		char_count      INTEGER NOT NULL DEFAULT 0,
		byte_size       INTEGER NOT NULL DEFAULT 0,
		preview_meta    TEXT NOT NULL DEFAULT '{}',
		source_app_id   TEXT NOT NULL DEFAULT '',
		source_app_name TEXT NOT NULL DEFAULT '',
		is_pinned       INTEGER NOT NULL DEFAULT 0,
		copy_count      INTEGER NOT NULL DEFAULT 1,
		last_copied_at  INTEGER NOT NULL,
		created_at      INTEGER NOT NULL,
		updated_at      INTEGER NOT NULL,
		deleted_at      INTEGER DEFAULT NULL,
		device_id       TEXT NOT NULL DEFAULT ''
	);
	CREATE VIRTUAL TABLE clip_fts USING fts5(
		plain_text,
		source_app_name,
		content='clip_items',
		content_rowid='seq',
		tokenize='trigram case_sensitive 0'
	);
	INSERT INTO clip_items(id, content_hash, primary_type, plain_text, char_count, byte_size, source_app_name, last_copied_at, created_at, updated_at)
	VALUES ('legacy-1', 'hash-legacy-1', 'text', '10.24.8.19', 10, 10, 'Terminal', 1000, 1000, 1000);
	INSERT INTO clip_fts(rowid, plain_text, source_app_name) VALUES (1, '10.24.8.19', 'Terminal');
	`
	if _, err := rawDB.Exec(legacyDDL); err != nil {
		_ = rawDB.Close()
		t.Fatalf("exec legacyDDL error = %v", err)
	}
	_ = rawDB.Close()

	st, err := store.OpenSQLiteStore(dbPath)
	if err != nil {
		t.Fatalf("OpenSQLiteStore(migrated legacy) error = %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	// 旧记录仍可通过 FTS5 搜到
	resLegacy, err := st.ListItems(ctx, model.ListQuery{Filter: model.FilterAll, Keyword: "10.24.8", Limit: 20, IncludeTotal: true}, 0)
	if err != nil || len(resLegacy.Items) != 1 || resLegacy.Items[0].ID != "legacy-1" {
		t.Fatalf("expected migrated legacy item searchable via trigram FTS, got %+v (err=%v)", resLegacy, err)
	}

	// 2. 为 legacy-1 标记收藏并添加备注，再插入一条普通无保护记录，验证收藏筛选、备注检索（长词 FTS + 短词 INSTR）与清理豁免
	if err := st.SetFavorite(ctx, "legacy-1", true, 1200); err != nil {
		t.Fatalf("SetFavorite() error = %v", err)
	}
	if err := st.UpdateItemNote(ctx, "legacy-1", "生产订单库只读节点", 1300); err != nil {
		t.Fatalf("UpdateItemNote() error = %v", err)
	}

	if _, _, err := st.UpsertClipItem(ctx, store.UpsertRecord{
		ID:            "temp-evict",
		ContentHash:   model.HashText("temp-evict"),
		PrimaryType:   model.TypeText,
		PlainText:     "ephemeral clipboard text",
		CharCount:     24,
		ByteSize:      24,
		PreviewMeta:   "{}",
		SourceAppID:   "com.apple.Notes",
		SourceAppName: "Notes",
		NowMs:         1400,
		Formats:       []store.FormatRecord{{UTIType: "public.utf8-plain-text", ByteSize: 24, InlineData: []byte("ephemeral clipboard text")}},
	}); err != nil {
		t.Fatalf("UpsertClipItem(temp-evict) error = %v", err)
	}

	// FilterFavorite 仅返回收藏项且携带 Note
	resFav, err := st.ListItems(ctx, model.ListQuery{Filter: model.FilterFavorite, Limit: 20, IncludeTotal: true}, 0)
	if err != nil || resFav.TotalCount != 1 || len(resFav.Items) != 1 || !resFav.Items[0].IsFavorite || resFav.Items[0].Note != "生产订单库只读节点" {
		t.Fatalf("unexpected FilterFavorite result: %+v (err=%v)", resFav, err)
	}

	// >=3 字符 trigram FTS 按备注搜索命中
	resNoteFTS, err := st.ListItems(ctx, model.ListQuery{Filter: model.FilterAll, Keyword: "生产订单库", Limit: 20, IncludeTotal: true}, 0)
	if err != nil || len(resNoteFTS.Items) != 1 || resNoteFTS.Items[0].ID != "legacy-1" {
		t.Fatalf("expected trigram FTS match on note, got %+v (err=%v)", resNoteFTS, err)
	}

	// 1~2 字符短词按备注搜索命中
	resNoteShort, err := st.ListItems(ctx, model.ListQuery{Filter: model.FilterAll, Keyword: "只读", Limit: 20, IncludeTotal: true}, 0)
	if err != nil || len(resNoteShort.Items) != 1 || resNoteShort.Items[0].ID != "legacy-1" {
		t.Fatalf("expected short keyword match on note, got %+v (err=%v)", resNoteShort, err)
	}

	// GetStorageStats 统计 FavoriteItems=1
	stats, err := st.GetStorageStats(ctx)
	if err != nil || stats.TotalItems != 2 || stats.FavoriteItems != 1 {
		t.Fatalf("expected TotalItems=2 FavoriteItems=1, got %+v (err=%v)", stats, err)
	}

	// 自动保留期清理 + 清空未收藏历史均不会清理收藏项
	threeDaysMs := int64(3 * 24 * 3600 * 1000)
	if _, err := st.RunRetentionAndPurge(ctx, 1, 0, 7*24*3600*1000, 1400+threeDaysMs); err != nil {
		t.Fatalf("RunRetentionAndPurge() error = %v", err)
	}
	detailFav, _, err := st.GetItemByID(ctx, "legacy-1")
	if err != nil || !detailFav.IsFavorite || detailFav.Note != "生产订单库只读节点" {
		t.Fatalf("expected favorited item preserved after retention purge, got %+v (err=%v)", detailFav, err)
	}
	if _, _, err := st.GetItemByID(ctx, "temp-evict"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("expected unprotected item evicted, got err=%v", err)
	}

	if cleared, err := st.ClearUnprotectedHistory(ctx, 2000+threeDaysMs); err != nil || cleared != 0 {
		t.Fatalf("expected ClearUnprotectedHistory to delete 0 favorited items, got cleared=%d err=%v", cleared, err)
	}

	// 3. 绑定同步账号后，验证 Outbox 导出与远端 ApplyRemoteBatch 同步 IsFavorite 与 Note
	if err := st.BindSyncAccount(ctx, "https://sync.example.com", "u-1", "alice", "dev-a", 1, 5000); err != nil {
		t.Fatalf("BindSyncAccount() error = %v", err)
	}
	cands, err := st.ListOutboxCandidates(ctx, 20, 5100)
	if err != nil {
		t.Fatalf("ListOutboxCandidates() error = %v", err)
	}
	var foundOutbox bool
	for _, c := range cands {
		if c.EntityType == syncproto.EntityTypeClipItem && c.EntityID == "legacy-1" && c.ClipPayload != nil {
			foundOutbox = true
			if !c.ClipPayload.IsFavorite || c.ClipPayload.Note != "生产订单库只读节点" {
				t.Fatalf("expected outbox ClipPayload to carry IsFavorite=true and Note, got %+v", c.ClipPayload)
			}
		}
	}
	if !foundOutbox {
		t.Fatalf("expected legacy-1 in sync outbox, got %+v", cands)
	}

	stB := newTestStore(t)
	if err := stB.BindSyncAccount(ctx, "https://sync.example.com", "u-1", "alice", "dev-b", 1, 5000); err != nil {
		t.Fatalf("stB.BindSyncAccount() error = %v", err)
	}
	applyRes, err := stB.ApplyRemoteBatch(ctx, store.RemoteBatchInput{
		LocalDeviceID: "dev-b",
		VaultEpoch:    1,
		NowMs:         5200,
		Entities: []store.RemoteDecodedEntity{{
			ServerSeq:       1,
			EntityType:      syncproto.EntityTypeClipItem,
			EntityID:        "legacy-1",
			ClientUpdatedAt: 5100,
			OriginDeviceID:  "dev-a",
			Clip: &syncproto.ClipItemPayload{
				ID:            "legacy-1",
				ContentHash:   "hash-legacy-1",
				PrimaryType:   model.TypeText,
				PlainText:     "10.24.8.19",
				CharCount:     10,
				ByteSize:      10,
				PreviewMeta:   "{}",
				SourceAppName: "Terminal",
				IsFavorite:    true,
				Note:          "生产订单库只读节点",
				CopyCount:     1,
				LastCopiedAt:  1000,
				CreatedAt:     1000,
				Formats: []syncproto.FormatPayload{{
					UTIType:    "public.utf8-plain-text",
					ByteSize:   10,
					InlineData: []byte("10.24.8.19"),
				}},
			},
		}},
	})
	if err != nil || !applyRes.Changed {
		t.Fatalf("stB.ApplyRemoteBatch() got %+v, err=%v", applyRes, err)
	}
	detailOnB, _, err := stB.GetItemByID(ctx, "legacy-1")
	if err != nil || !detailOnB.IsFavorite || detailOnB.Note != "生产订单库只读节点" {
		t.Fatalf("expected remote favorite & note synced on device B, got %+v (err=%v)", detailOnB, err)
	}
}

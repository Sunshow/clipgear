package store_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/url"
	"path/filepath"
	"testing"

	"clipgear/internal/store"
	"clipgear/pkg/model"
	"clipgear/pkg/syncproto"
)

func newSyncTestStore(t *testing.T) (*store.SQLiteStore, *sql.DB) {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "clipgear.db")
	st, err := store.OpenSQLiteStore(dbPath)
	if err != nil {
		t.Fatalf("OpenSQLiteStore() error = %v", err)
	}

	q := url.Values{}
	q.Add("_pragma", "busy_timeout(5000)")
	q.Add("_pragma", "query_only(1)")
	u := url.URL{
		Scheme:   "file",
		OmitHost: true,
		Path:     filepath.ToSlash(dbPath),
		RawQuery: q.Encode(),
	}
	rawDB, err := sql.Open("sqlite", u.String())
	if err != nil {
		_ = st.Close()
		t.Fatalf("open raw inspect sqlite error = %v", err)
	}
	rawDB.SetMaxOpenConns(1)

	t.Cleanup(func() {
		_ = rawDB.Close()
		_ = st.Close()
	})
	return st, rawDB
}

type rawOutboxRow struct {
	seq        int64
	entityType string
	entityID   string
	queuedAt   int64
}

func dumpOutbox(t *testing.T, rawDB *sql.DB) map[string]rawOutboxRow {
	t.Helper()
	rows, err := rawDB.Query(`SELECT seq, entity_type, entity_id, queued_at FROM sync_outbox ORDER BY seq ASC`)
	if err != nil {
		t.Fatalf("query sync_outbox error = %v", err)
	}
	defer rows.Close()

	out := make(map[string]rawOutboxRow)
	for rows.Next() {
		var r rawOutboxRow
		if err := rows.Scan(&r.seq, &r.entityType, &r.entityID, &r.queuedAt); err != nil {
			t.Fatalf("scan sync_outbox error = %v", err)
		}
		out[r.entityType+"|"+r.entityID] = r
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("rows sync_outbox error = %v", err)
	}
	return out
}

type rawLinkRow struct {
	collectionID   string
	itemID         string
	addedAt        int64
	deletedAt      sql.NullInt64
	updatedAt      int64
	originDeviceID string
}

func dumpSyncCollectionLinks(t *testing.T, rawDB *sql.DB) map[string]rawLinkRow {
	t.Helper()
	rows, err := rawDB.Query(`SELECT collection_id, item_id, added_at, deleted_at, updated_at, origin_device_id FROM sync_collection_links`)
	if err != nil {
		t.Fatalf("query sync_collection_links error = %v", err)
	}
	defer rows.Close()

	out := make(map[string]rawLinkRow)
	for rows.Next() {
		var r rawLinkRow
		if err := rows.Scan(&r.collectionID, &r.itemID, &r.addedAt, &r.deletedAt, &r.updatedAt, &r.originDeviceID); err != nil {
			t.Fatalf("scan sync_collection_links error = %v", err)
		}
		out[syncproto.MakeCollectionItemEntityID(r.collectionID, r.itemID)] = r
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("rows sync_collection_links error = %v", err)
	}
	return out
}

func getClipItemTimestamps(t *testing.T, rawDB *sql.DB, id string) (exists bool, updatedAt int64, deletedAt sql.NullInt64) {
	t.Helper()
	err := rawDB.QueryRow(`SELECT updated_at, deleted_at FROM clip_items WHERE id = ?`, id).Scan(&updatedAt, &deletedAt)
	if err == sql.ErrNoRows {
		return false, 0, sql.NullInt64{}
	}
	if err != nil {
		t.Fatalf("query clip_items(%s) timestamps error = %v", id, err)
	}
	return true, updatedAt, deletedAt
}

func getCollectionTimestamps(t *testing.T, rawDB *sql.DB, id string) (updatedAt int64, deletedAt sql.NullInt64) {
	t.Helper()
	if err := rawDB.QueryRow(`SELECT updated_at, deleted_at FROM collections WHERE id = ?`, id).Scan(&updatedAt, &deletedAt); err != nil {
		t.Fatalf("query collections(%s) timestamps error = %v", id, err)
	}
	return updatedAt, deletedAt
}

func TestOutbox_GatedWhenUnbound_AndEnabledWhenBound(t *testing.T) {
	ctx := context.Background()
	st, rawDB := newSyncTestStore(t)

	binding0, err := st.GetSyncBinding(ctx)
	if err != nil {
		t.Fatalf("GetSyncBinding(unbound) error = %v", err)
	}
	if binding0.BoundUserID != "" {
		t.Fatalf("expected empty BoundUserID initially, got %+v", binding0)
	}

	// 1. 未绑定账号时执行本地各类写操作，验证 sync_outbox 严格为 0 行
	textID, _ := model.NewID()
	if _, _, err := st.UpsertClipItem(ctx, store.UpsertRecord{
		ID:            textID,
		ContentHash:   model.HashText("hello-sync"),
		PrimaryType:   model.TypeText,
		PlainText:     "hello-sync",
		CharCount:     10,
		ByteSize:      10,
		PreviewMeta:   "{}",
		SourceAppID:   "com.apple.Terminal",
		SourceAppName: "Terminal",
		DeviceID:      "dev-a",
		NowMs:         1000,
		Formats:       []store.FormatRecord{{UTIType: "public.utf8-plain-text", ByteSize: 10, InlineData: []byte("hello-sync")}},
	}); err != nil {
		t.Fatalf("UpsertClipItem(text) error = %v", err)
	}

	imgHash := "1111111111111111111111111111111111111111111111111111111111111111"
	imgID, _ := model.NewID()
	if _, _, err := st.UpsertClipItem(ctx, store.UpsertRecord{
		ID:            imgID,
		ContentHash:   model.HashImage([]byte("img-1")),
		PrimaryType:   model.TypeImage,
		ByteSize:      256,
		PreviewMeta:   `{"blobHash":"` + imgHash + `","thumbReady":true}`,
		SourceAppID:   "com.apple.Preview",
		SourceAppName: "Preview",
		DeviceID:      "dev-a",
		NowMs:         1100,
		Formats:       []store.FormatRecord{{UTIType: "public.png", ByteSize: 256, BlobHash: imgHash}},
	}); err != nil {
		t.Fatalf("UpsertClipItem(image) error = %v", err)
	}

	delBeforeBindID, _ := model.NewID()
	if _, _, err := st.UpsertClipItem(ctx, store.UpsertRecord{
		ID:          delBeforeBindID,
		ContentHash: model.HashText("deleted-before-bind"),
		PrimaryType: model.TypeText,
		PlainText:   "deleted-before-bind",
		CharCount:   19,
		ByteSize:    19,
		PreviewMeta: "{}",
		DeviceID:    "dev-a",
		NowMs:       1150,
		Formats:     []store.FormatRecord{{UTIType: "public.utf8-plain-text", ByteSize: 19, InlineData: []byte("deleted-before-bind")}},
	}); err != nil {
		t.Fatalf("UpsertClipItem(delBeforeBind) error = %v", err)
	}

	fileID, _ := model.NewID()
	if _, _, err := st.UpsertClipItem(ctx, store.UpsertRecord{
		ID:            fileID,
		ContentHash:   model.HashFiles([]string{"/tmp/local.txt"}),
		PrimaryType:   model.TypeFile,
		PlainText:     "/tmp/local.txt",
		CharCount:     14,
		ByteSize:      18,
		PreviewMeta:   `{"count":1}`,
		SourceAppID:   "com.apple.Finder",
		SourceAppName: "Finder",
		DeviceID:      "dev-a",
		NowMs:         1200,
		Formats:       []store.FormatRecord{{UTIType: "public.file-url", ByteSize: 18, InlineData: []byte(`["/tmp/local.txt"]`)}},
	}); err != nil {
		t.Fatalf("UpsertClipItem(file) error = %v", err)
	}

	benchID, _ := model.NewID()
	if _, _, err := st.UpsertClipItem(ctx, store.UpsertRecord{
		ID:            benchID,
		ContentHash:   model.HashText("bench-seed"),
		PrimaryType:   model.TypeText,
		PlainText:     "bench-seed",
		CharCount:     10,
		ByteSize:      10,
		PreviewMeta:   "{}",
		SourceAppID:   model.BenchmarkAppBundleID,
		SourceAppName: "Benchmark",
		DeviceID:      "dev-a",
		NowMs:         1250,
		Formats:       []store.FormatRecord{{UTIType: "public.utf8-plain-text", ByteSize: 10, InlineData: []byte("bench-seed")}},
	}); err != nil {
		t.Fatalf("UpsertClipItem(bench) error = %v", err)
	}

	if err := st.SetPinned(ctx, textID, true, 1300); err != nil {
		t.Fatalf("SetPinned() error = %v", err)
	}

	colID := "col-work"
	if _, err := st.CreateCollection(ctx, colID, "工作流", "folder", 1400); err != nil {
		t.Fatalf("CreateCollection() error = %v", err)
	}
	if err := st.SetItemCollections(ctx, textID, []string{colID}, 1410); err != nil {
		t.Fatalf("SetItemCollections(text) error = %v", err)
	}
	if err := st.SetItemCollections(ctx, fileID, []string{colID}, 1420); err != nil {
		t.Fatalf("SetItemCollections(file) error = %v", err)
	}
	if err := st.SetItemCollections(ctx, benchID, []string{colID}, 1430); err != nil {
		t.Fatalf("SetItemCollections(bench) error = %v", err)
	}
	if err := st.SoftDeleteItem(ctx, delBeforeBindID, 1450); err != nil {
		t.Fatalf("SoftDeleteItem() error = %v", err)
	}

	cntUnbound, err := st.CountOutbox(ctx)
	if err != nil {
		t.Fatalf("CountOutbox(unbound) error = %v", err)
	}
	if cntUnbound != 0 {
		t.Fatalf("expected CountOutbox == 0 when unbound, got %d", cntUnbound)
	}

	// 2. 绑定同步账号后：既有存活文本/图片与收藏夹及可同步关联自动扫描入队，file 与 benchmark 绝不入队
	if err := st.BindSyncAccount(ctx, "https://s1.example.com", "u1", "alice", "dev-a", 1, 2000); err != nil {
		t.Fatalf("BindSyncAccount() error = %v", err)
	}

	binding, err := st.GetSyncBinding(ctx)
	if err != nil {
		t.Fatalf("GetSyncBinding(bound) error = %v", err)
	}
	if binding.BoundServerURL != "https://s1.example.com" ||
		binding.BoundUserID != "u1" ||
		binding.BoundUsername != "alice" ||
		binding.BoundDeviceID != "dev-a" ||
		binding.LastBoundServerURL != "https://s1.example.com" ||
		binding.LastBoundUserID != "u1" ||
		binding.LastBoundUsername != "alice" ||
		binding.VaultEpoch != 1 ||
		binding.LastPulledSeq != 0 ||
		binding.InitialSyncDone {
		t.Fatalf("unexpected SyncBinding after BindSyncAccount: %+v", binding)
	}

	outbox := dumpOutbox(t, rawDB)
	expectedKeys := []string{
		syncproto.EntityTypeClipItem + "|" + textID,
		syncproto.EntityTypeClipItem + "|" + imgID,
		syncproto.EntityTypeCollection + "|" + colID,
		syncproto.EntityTypeCollectionItem + "|" + syncproto.MakeCollectionItemEntityID(colID, textID),
	}
	if len(outbox) != len(expectedKeys) {
		t.Fatalf("expected %d outbox items after BindSyncAccount, got %d: %+v", len(expectedKeys), len(outbox), outbox)
	}
	for _, k := range expectedKeys {
		if _, ok := outbox[k]; !ok {
			t.Fatalf("missing expected outbox key %q in %+v", k, outbox)
		}
	}

	links := dumpSyncCollectionLinks(t, rawDB)
	if len(links) != 1 {
		t.Fatalf("expected only 1 syncable link in sync_collection_links, got %+v", links)
	}
	textLink, ok := links[syncproto.MakeCollectionItemEntityID(colID, textID)]
	if !ok || textLink.deletedAt.Valid || textLink.originDeviceID != "dev-a" || textLink.addedAt != 1410 || textLink.updatedAt != 1410 {
		t.Fatalf("unexpected text link state (expected addedAt=1410, updatedAt=1410): %+v", textLink)
	}

	// 3. 绑定态下继续写入/操作 TypeFile 与 benchmark 条目（含 SetItemCollections），验证绝不入队
	fileID2, _ := model.NewID()
	if _, _, err := st.UpsertClipItem(ctx, store.UpsertRecord{
		ID:          fileID2,
		ContentHash: model.HashFiles([]string{"/tmp/local2.txt"}),
		PrimaryType: model.TypeFile,
		PlainText:   "/tmp/local2.txt",
		CharCount:   15,
		ByteSize:    19,
		PreviewMeta: `{"count":1}`,
		DeviceID:    "dev-a",
		NowMs:       2100,
		Formats:     []store.FormatRecord{{UTIType: "public.file-url", ByteSize: 19, InlineData: []byte(`["/tmp/local2.txt"]`)}},
	}); err != nil {
		t.Fatalf("UpsertClipItem(file2) error = %v", err)
	}
	benchID2, _ := model.NewID()
	if _, _, err := st.UpsertClipItem(ctx, store.UpsertRecord{
		ID:          benchID2,
		ContentHash: model.HashText("bench-bound"),
		PrimaryType: model.TypeText,
		PlainText:   "bench-bound",
		CharCount:   11,
		ByteSize:    11,
		PreviewMeta: "{}",
		SourceAppID: model.BenchmarkAppBundleID,
		DeviceID:    "dev-a",
		NowMs:       2110,
		Formats:     []store.FormatRecord{{UTIType: "public.utf8-plain-text", ByteSize: 11, InlineData: []byte("bench-bound")}},
	}); err != nil {
		t.Fatalf("UpsertClipItem(bench2) error = %v", err)
	}
	if err := st.SetPinned(ctx, fileID2, true, 2120); err != nil {
		t.Fatalf("SetPinned(file2) error = %v", err)
	}
	if err := st.SetItemCollections(ctx, fileID2, []string{colID}, 2130); err != nil {
		t.Fatalf("SetItemCollections(file2) error = %v", err)
	}
	if err := st.SetItemCollections(ctx, benchID2, []string{colID}, 2140); err != nil {
		t.Fatalf("SetItemCollections(bench2) error = %v", err)
	}
	if err := st.SoftDeleteItem(ctx, fileID2, 2150); err != nil {
		t.Fatalf("SoftDeleteItem(file2) error = %v", err)
	}

	cntAfterUnsyncable, err := st.CountOutbox(ctx)
	if err != nil {
		t.Fatalf("CountOutbox(after unsyncable ops) error = %v", err)
	}
	if cntAfterUnsyncable != 4 {
		t.Fatalf("expected CountOutbox to stay 4 after file/benchmark ops, got %d (outbox=%+v)", cntAfterUnsyncable, dumpOutbox(t, rawDB))
	}
}

func TestMonotonicUpdatedAt_ClockRollbackAndEditCollisionOutbox(t *testing.T) {
	ctx := context.Background()
	st, rawDB := newSyncTestStore(t)

	if err := st.BindSyncAccount(ctx, "https://s1.example.com", "u1", "alice", "dev-a", 1, 1000); err != nil {
		t.Fatalf("BindSyncAccount() error = %v", err)
	}

	// 1. 条目在 t = 5000 入库，回拨时钟 nowMs = 4000 依次修改，验证 updated_at 严格单调递增 (5001, 5002, 5003, 5004)
	itemID, _ := model.NewID()
	if _, _, err := st.UpsertClipItem(ctx, store.UpsertRecord{
		ID:          itemID,
		ContentHash: model.HashText("mono-v1"),
		PrimaryType: model.TypeText,
		PlainText:   "mono-v1",
		CharCount:   7,
		ByteSize:    7,
		PreviewMeta: "{}",
		DeviceID:    "dev-a",
		NowMs:       5000,
		Formats:     []store.FormatRecord{{UTIType: "public.utf8-plain-text", ByteSize: 7, InlineData: []byte("mono-v1")}},
	}); err != nil {
		t.Fatalf("UpsertClipItem() error = %v", err)
	}
	if _, upd, _ := getClipItemTimestamps(t, rawDB, itemID); upd != 5000 {
		t.Fatalf("expected initial updated_at=5000, got %d", upd)
	}

	if err := st.SetPinned(ctx, itemID, true, 4000); err != nil {
		t.Fatalf("SetPinned(rollback) error = %v", err)
	}
	if _, upd, _ := getClipItemTimestamps(t, rawDB, itemID); upd != 5001 {
		t.Fatalf("expected updated_at=5001 after SetPinned rollback, got %d", upd)
	}

	if err := st.TouchCopiedAt(ctx, itemID, 4000); err != nil {
		t.Fatalf("TouchCopiedAt(rollback) error = %v", err)
	}
	if _, upd, _ := getClipItemTimestamps(t, rawDB, itemID); upd != 5002 {
		t.Fatalf("expected updated_at=5002 after TouchCopiedAt rollback, got %d", upd)
	}

	if _, err := st.UpdateItemText(ctx, itemID, "mono-v2", model.HashText("mono-v2"), model.TypeText, "{}", store.FormatRecord{
		UTIType: "public.utf8-plain-text", ByteSize: 7, InlineData: []byte("mono-v2"),
	}, 4000); err != nil {
		t.Fatalf("UpdateItemText(rollback) error = %v", err)
	}
	if _, upd, _ := getClipItemTimestamps(t, rawDB, itemID); upd != 5003 {
		t.Fatalf("expected updated_at=5003 after UpdateItemText rollback, got %d", upd)
	}

	if err := st.SoftDeleteItem(ctx, itemID, 4000); err != nil {
		t.Fatalf("SoftDeleteItem(rollback) error = %v", err)
	}
	if _, upd, del := getClipItemTimestamps(t, rawDB, itemID); upd != 5004 || !del.Valid {
		t.Fatalf("expected updated_at=5004 and deleted_at valid after SoftDeleteItem rollback, got upd=%d del=%+v", upd, del)
	}

	// 验证收藏夹回拨单调性
	colRollbackID := "col-rb"
	if _, err := st.CreateCollection(ctx, colRollbackID, "Init", "folder", 5000); err != nil {
		t.Fatalf("CreateCollection() error = %v", err)
	}
	if err := st.RenameCollection(ctx, colRollbackID, "Renamed", 4000); err != nil {
		t.Fatalf("RenameCollection(rollback) error = %v", err)
	}
	if upd, _ := getCollectionTimestamps(t, rawDB, colRollbackID); upd != 5001 {
		t.Fatalf("expected collection updated_at=5001 after RenameCollection rollback, got %d", upd)
	}
	if err := st.DeleteCollection(ctx, colRollbackID, 4000); err != nil {
		t.Fatalf("DeleteCollection(rollback) error = %v", err)
	}
	if upd, del := getCollectionTimestamps(t, rawDB, colRollbackID); upd != 5002 || !del.Valid {
		t.Fatalf("expected collection updated_at=5002 and deleted_at valid after DeleteCollection rollback, got upd=%d del=%+v", upd, del)
	}

	// 2. UpdateItemText 撞上另一条关联了收藏夹 col1 的存活记录 conflictID：
	// 验证墓碑、主存活 id、解除 col1:conflictID 与新增 col1:id 全部同步写入 sync_collection_links 与 sync_outbox
	col1 := "col-1"
	if _, err := st.CreateCollection(ctx, col1, "收藏一", "folder", 6000); err != nil {
		t.Fatalf("CreateCollection(col1) error = %v", err)
	}

	conflictID, _ := model.NewID()
	if _, _, err := st.UpsertClipItem(ctx, store.UpsertRecord{
		ID:          conflictID,
		ContentHash: model.HashText("target-collision"),
		PrimaryType: model.TypeText,
		PlainText:   "target-collision",
		CharCount:   16,
		ByteSize:    16,
		PreviewMeta: "{}",
		DeviceID:    "dev-a",
		NowMs:       6100,
		Formats:     []store.FormatRecord{{UTIType: "public.utf8-plain-text", ByteSize: 16, InlineData: []byte("target-collision")}},
	}); err != nil {
		t.Fatalf("UpsertClipItem(conflictID) error = %v", err)
	}
	if err := st.SetItemCollections(ctx, conflictID, []string{col1}, 6200); err != nil {
		t.Fatalf("SetItemCollections(conflictID) error = %v", err)
	}

	mainID, _ := model.NewID()
	if _, _, err := st.UpsertClipItem(ctx, store.UpsertRecord{
		ID:          mainID,
		ContentHash: model.HashText("before-edit"),
		PrimaryType: model.TypeText,
		PlainText:   "before-edit",
		CharCount:   11,
		ByteSize:    11,
		PreviewMeta: "{}",
		DeviceID:    "dev-a",
		NowMs:       6300,
		Formats:     []store.FormatRecord{{UTIType: "public.utf8-plain-text", ByteSize: 11, InlineData: []byte("before-edit")}},
	}); err != nil {
		t.Fatalf("UpsertClipItem(mainID) error = %v", err)
	}

	// 先清空此前已入队的 Outbox，以便精确断言本次撞哈希合并新入队的四项实体
	for _, r := range dumpOutbox(t, rawDB) {
		if err := st.AckOutboxItem(ctx, r.seq, r.entityType, r.entityID); err != nil {
			t.Fatalf("AckOutboxItem() error = %v", err)
		}
	}
	if cnt, _ := st.CountOutbox(ctx); cnt != 0 {
		t.Fatalf("expected empty outbox before collision edit, got %d", cnt)
	}

	survivingID, err := st.UpdateItemText(
		ctx, mainID, "target-collision", model.HashText("target-collision"), model.TypeText, "{}",
		store.FormatRecord{UTIType: "public.utf8-plain-text", ByteSize: 16, InlineData: []byte("target-collision")},
		6000, // 传入低于 6300 的回拨时钟同时验证碰撞路径下的单调性
	)
	if err != nil || survivingID != mainID {
		t.Fatalf("UpdateItemText(collision) surviving=%q err=%v", survivingID, err)
	}

	_, conflictUpd, conflictDel := getClipItemTimestamps(t, rawDB, conflictID)
	if !conflictDel.Valid || conflictUpd <= 6100 {
		t.Fatalf("expected conflictID soft-deleted with monotonic updated_at > 6100, got upd=%d del=%+v", conflictUpd, conflictDel)
	}
	_, mainUpd, mainDel := getClipItemTimestamps(t, rawDB, mainID)
	if mainDel.Valid || mainUpd <= 6300 {
		t.Fatalf("expected mainID active with monotonic updated_at > 6300, got upd=%d del=%+v", mainUpd, mainDel)
	}

	links := dumpSyncCollectionLinks(t, rawDB)
	oldLinkKey := syncproto.MakeCollectionItemEntityID(col1, conflictID)
	newLinkKey := syncproto.MakeCollectionItemEntityID(col1, mainID)
	oldLink, okOld := links[oldLinkKey]
	newLink, okNew := links[newLinkKey]
	if !okOld || !oldLink.deletedAt.Valid || oldLink.updatedAt <= 6200 || oldLink.originDeviceID != "dev-a" {
		t.Fatalf("expected old link %s marked deleted in sync_collection_links, got ok=%v link=%+v", oldLinkKey, okOld, oldLink)
	}
	if !okNew || newLink.deletedAt.Valid || newLink.originDeviceID != "dev-a" {
		t.Fatalf("expected new link %s active in sync_collection_links, got ok=%v link=%+v", newLinkKey, okNew, newLink)
	}

	outboxAfter := dumpOutbox(t, rawDB)
	mustHave := []string{
		syncproto.EntityTypeClipItem + "|" + conflictID,
		syncproto.EntityTypeClipItem + "|" + mainID,
		syncproto.EntityTypeCollectionItem + "|" + oldLinkKey,
		syncproto.EntityTypeCollectionItem + "|" + newLinkKey,
	}
	if len(outboxAfter) != len(mustHave) {
		t.Fatalf("expected exactly 4 outbox entries from collision merge, got %d: %+v", len(outboxAfter), outboxAfter)
	}
	for _, k := range mustHave {
		if _, ok := outboxAfter[k]; !ok {
			t.Fatalf("missing outbox key %q in %+v", k, outboxAfter)
		}
	}
}

func TestRetentionPurge_DoesNotQueueOutbox_AndPreservesUnsyncedTombstones(t *testing.T) {
	ctx := context.Background()
	st, rawDB := newSyncTestStore(t)

	if err := st.BindSyncAccount(ctx, "https://s1.example.com", "u1", "alice", "dev-a", 1, 500); err != nil {
		t.Fatalf("BindSyncAccount() error = %v", err)
	}

	oldID, _ := model.NewID()
	userDelID, _ := model.NewID()
	keepID, _ := model.NewID()

	for _, tc := range []struct {
		id   string
		text string
		ts   int64
	}{
		{oldID, "evict-by-retention", 1000},
		{userDelID, "deleted-by-user", 1500},
		{keepID, "newest-keep", 2000},
	} {
		if _, _, err := st.UpsertClipItem(ctx, store.UpsertRecord{
			ID:          tc.id,
			ContentHash: model.HashText(tc.text),
			PrimaryType: model.TypeText,
			PlainText:   tc.text,
			CharCount:   len(tc.text),
			ByteSize:    int64(len(tc.text)),
			PreviewMeta: "{}",
			DeviceID:    "dev-a",
			NowMs:       tc.ts,
			Formats:     []store.FormatRecord{{UTIType: "public.utf8-plain-text", ByteSize: int64(len(tc.text)), InlineData: []byte(tc.text)}},
		}); err != nil {
			t.Fatalf("UpsertClipItem(%s) error = %v", tc.text, err)
		}
	}

	// 清空初始入队记录，随后由用户主动删除 userDelID
	for _, r := range dumpOutbox(t, rawDB) {
		if err := st.AckOutboxItem(ctx, r.seq, r.entityType, r.entityID); err != nil {
			t.Fatalf("AckOutboxItem() error = %v", err)
		}
	}

	if err := st.SoftDeleteItem(ctx, userDelID, 3000); err != nil {
		t.Fatalf("SoftDeleteItem(userDelID) error = %v", err)
	}

	outboxBeforePurge := dumpOutbox(t, rawDB)
	userDelOutbox, ok := outboxBeforePurge[syncproto.EntityTypeClipItem+"|"+userDelID]
	if !ok || len(outboxBeforePurge) != 1 {
		t.Fatalf("expected only userDelID in sync_outbox, got %+v", outboxBeforePurge)
	}

	// 8 天后执行自动清理：maxItems=1 淘汰 oldID，且 3000 早于 7 天墓碑清理线
	const sevenDaysMs = int64(7 * 24 * 3600 * 1000)
	purgeNowMs := int64(3000) + int64(8*24*3600*1000)
	if _, err := st.RunRetentionAndPurge(ctx, 0, 1, sevenDaysMs, purgeNowMs); err != nil {
		t.Fatalf("RunRetentionAndPurge(first) error = %v", err)
	}

	// 1) 验证因 maxItems=1 被淘汰的 oldID 未写入 sync_outbox
	outboxAfterFirstPurge := dumpOutbox(t, rawDB)
	if _, leaked := outboxAfterFirstPurge[syncproto.EntityTypeClipItem+"|"+oldID]; leaked {
		t.Fatalf("expected retention-evicted item NOT to enter sync_outbox, got %+v", outboxAfterFirstPurge)
	}
	if len(outboxAfterFirstPurge) != 1 {
		t.Fatalf("expected outbox count to remain 1, got %+v", outboxAfterFirstPurge)
	}

	// 2) 验证仍在 sync_outbox 中的 userDelID 墓碑行未被物理删除
	existsBeforeAck, _, delBeforeAck := getClipItemTimestamps(t, rawDB, userDelID)
	if !existsBeforeAck || !delBeforeAck.Valid {
		t.Fatalf("expected unsynced tombstone userDelID to be preserved in clip_items, exists=%v del=%+v", existsBeforeAck, delBeforeAck)
	}

	// 3) 调用 AckOutboxItem 出队后，再次 RunRetentionAndPurge 物理清理该墓碑行
	if err := st.AckOutboxItem(ctx, userDelOutbox.seq, syncproto.EntityTypeClipItem, userDelID); err != nil {
		t.Fatalf("AckOutboxItem(userDelID) error = %v", err)
	}
	if cnt, _ := st.CountOutbox(ctx); cnt != 0 {
		t.Fatalf("expected CountOutbox == 0 after AckOutboxItem, got %d", cnt)
	}

	if _, err := st.RunRetentionAndPurge(ctx, 0, 1, sevenDaysMs, purgeNowMs+1000); err != nil {
		t.Fatalf("RunRetentionAndPurge(second) error = %v", err)
	}
	existsAfterAck, _, _ := getClipItemTimestamps(t, rawDB, userDelID)
	if existsAfterAck {
		t.Fatalf("expected userDelID tombstone physically purged after AckOutboxItem")
	}
}

func TestMarkRemoteThumbReady_DoesNotQueueOutboxOrBumpUpdatedAt(t *testing.T) {
	ctx := context.Background()
	st, rawDB := newSyncTestStore(t)

	if err := st.BindSyncAccount(ctx, "https://s1.example.com", "u1", "alice", "dev-a", 1, 1000); err != nil {
		t.Fatalf("BindSyncAccount() error = %v", err)
	}

	blobHash := "2222222222222222222222222222222222222222222222222222222222222222"
	imgID, _ := model.NewID()
	if _, _, err := st.UpsertClipItem(ctx, store.UpsertRecord{
		ID:          imgID,
		ContentHash: model.HashImage([]byte("remote-img")),
		PrimaryType: model.TypeImage,
		ByteSize:    512,
		PreviewMeta: `{"blobHash":"` + blobHash + `","thumbReady":false,"width":320,"height":240}`,
		DeviceID:    "dev-b",
		NowMs:       5000,
		Formats:     []store.FormatRecord{{UTIType: "public.png", ByteSize: 512, BlobHash: blobHash}},
	}); err != nil {
		t.Fatalf("UpsertClipItem(img) error = %v", err)
	}

	for _, r := range dumpOutbox(t, rawDB) {
		if err := st.AckOutboxItem(ctx, r.seq, r.entityType, r.entityID); err != nil {
			t.Fatalf("AckOutboxItem() error = %v", err)
		}
	}

	if err := st.MarkRemoteThumbReady(ctx, imgID); err != nil {
		t.Fatalf("MarkRemoteThumbReady() error = %v", err)
	}

	detail, _, err := st.GetItemByID(ctx, imgID)
	if err != nil {
		t.Fatalf("GetItemByID(imgID) error = %v", err)
	}
	var meta map[string]any
	if err := json.Unmarshal([]byte(detail.PreviewMeta), &meta); err != nil {
		t.Fatalf("unmarshal preview_meta error = %v", err)
	}
	if ready, _ := meta["thumbReady"].(bool); !ready {
		t.Fatalf("expected preview_meta.thumbReady == true, got %+v", meta)
	}
	if meta["blobHash"] != blobHash {
		t.Fatalf("expected preview_meta.blobHash preserved, got %+v", meta)
	}

	_, upd, _ := getClipItemTimestamps(t, rawDB, imgID)
	if upd != 5000 {
		t.Fatalf("expected updated_at unchanged at 5000 after MarkRemoteThumbReady, got %d", upd)
	}
	cnt, err := st.CountOutbox(ctx)
	if err != nil {
		t.Fatalf("CountOutbox() error = %v", err)
	}
	if cnt != 0 {
		t.Fatalf("expected CountOutbox == 0 after MarkRemoteThumbReady, got %d", cnt)
	}

	// 对比验证：本地缩略图生成完成调用 UpdateThumbReady 时，必须单调递增 updated_at 并入队 sync_outbox
	if err := st.UpdateThumbReady(ctx, imgID, `{"blobHash":"`+blobHash+`","thumbReady":true,"thumbHash":"abcd"}`); err != nil {
		t.Fatalf("UpdateThumbReady() error = %v", err)
	}
	_, updAfterLocalThumb, _ := getClipItemTimestamps(t, rawDB, imgID)
	if updAfterLocalThumb <= 5000 {
		t.Fatalf("expected UpdateThumbReady to bump updated_at > 5000, got %d", updAfterLocalThumb)
	}
	if cntAfterLocal, _ := st.CountOutbox(ctx); cntAfterLocal != 1 {
		t.Fatalf("expected UpdateThumbReady to enqueue sync_outbox (count=1), got %d", cntAfterLocal)
	}
}

func TestOutbox_CollectionLinkDiff_ClearHistory_SeqGuard_AndLegacyMigration(t *testing.T) {
	ctx := context.Background()

	// 0. 模拟子项目 1 旧版数据库（collections 无 origin_device_id 列）平滑升级
	legacyDir := t.TempDir()
	legacyPath := filepath.Join(legacyDir, "legacy.db")
	legacyDB, err := sql.Open("sqlite", legacyPath)
	if err != nil {
		t.Fatalf("open legacy sqlite error = %v", err)
	}
	if _, err := legacyDB.Exec(`
		CREATE TABLE collections (
			id         TEXT PRIMARY KEY,
			name       TEXT NOT NULL,
			icon       TEXT NOT NULL DEFAULT 'folder',
			sort_order INTEGER NOT NULL DEFAULT 0,
			created_at INTEGER NOT NULL,
			updated_at INTEGER NOT NULL,
			deleted_at INTEGER DEFAULT NULL
		);
		INSERT INTO collections(id, name, icon, sort_order, created_at, updated_at)
		VALUES ('legacy-col', '旧收藏', 'folder', 1, 100, 100);
	`); err != nil {
		_ = legacyDB.Close()
		t.Fatalf("seed legacy collections error = %v", err)
	}
	_ = legacyDB.Close()

	migratedStore, err := store.OpenSQLiteStore(legacyPath)
	if err != nil {
		t.Fatalf("OpenSQLiteStore(legacy upgrade) error = %v", err)
	}
	if err := migratedStore.BindSyncAccount(ctx, "https://s1.example.com", "u1", "alice", "dev-legacy", 1, 200); err != nil {
		_ = migratedStore.Close()
		t.Fatalf("BindSyncAccount(after legacy upgrade) error = %v", err)
	}
	_ = migratedStore.Close()

	// 1. 验证 SetItemCollections 增删差集、DeleteCollection 关联墓碑、Upsert 重复命中更新 device_id、ClearUnprotectedHistory 入队与 Ack seq 并发保护
	st, rawDB := newSyncTestStore(t)
	if err := st.BindSyncAccount(ctx, "https://s1.example.com", "u1", "alice", "dev-a", 1, 1000); err != nil {
		t.Fatalf("BindSyncAccount() error = %v", err)
	}

	colA := "col-a"
	colB := "col-b"
	if _, err := st.CreateCollection(ctx, colA, "A", "folder", 1100); err != nil {
		t.Fatalf("CreateCollection(A) error = %v", err)
	}
	if _, err := st.CreateCollection(ctx, colB, "B", "folder", 1200); err != nil {
		t.Fatalf("CreateCollection(B) error = %v", err)
	}

	item1, _ := model.NewID()
	if _, _, err := st.UpsertClipItem(ctx, store.UpsertRecord{
		ID:          item1,
		ContentHash: model.HashText("item-1"),
		PrimaryType: model.TypeText,
		PlainText:   "item-1",
		CharCount:   6,
		ByteSize:    6,
		PreviewMeta: "{}",
		DeviceID:    "dev-b", // 模拟最初来自 dev-b
		NowMs:       2000,
		Formats:     []store.FormatRecord{{UTIType: "public.utf8-plain-text", ByteSize: 6, InlineData: []byte("item-1")}},
	}); err != nil {
		t.Fatalf("UpsertClipItem(item1) error = %v", err)
	}

	// 在本机 dev-a 重新复制相同内容（且传入回拨时间 1900）：验证更新 device_id = dev-a 且 updated_at 单调递增为 2001
	dupID, isDup, err := st.UpsertClipItem(ctx, store.UpsertRecord{
		ID:          "unused-id",
		ContentHash: model.HashText("item-1"),
		PrimaryType: model.TypeText,
		PlainText:   "item-1",
		CharCount:   6,
		ByteSize:    6,
		PreviewMeta: "{}",
		DeviceID:    "dev-a",
		NowMs:       1900,
		Formats:     []store.FormatRecord{{UTIType: "public.utf8-plain-text", ByteSize: 6, InlineData: []byte("item-1")}},
	})
	if err != nil || !isDup || dupID != item1 {
		t.Fatalf("expected duplicate hit on item1, got id=%q isDup=%v err=%v", dupID, isDup, err)
	}
	var gotDevID string
	var gotUpd int64
	if err := rawDB.QueryRow(`SELECT device_id, updated_at FROM clip_items WHERE id = ?`, item1).Scan(&gotDevID, &gotUpd); err != nil {
		t.Fatalf("query item1 device_id/updated_at error = %v", err)
	}
	if gotDevID != "dev-a" || gotUpd != 2001 {
		t.Fatalf("expected device_id='dev-a' and updated_at=2001, got device_id=%q updated_at=%d", gotDevID, gotUpd)
	}

	// 验证重新入队会推进 seq，旧 seq 的 AckOutboxItem 不会误删新入队记录
	ob1 := dumpOutbox(t, rawDB)[syncproto.EntityTypeClipItem+"|"+item1]
	if err := st.SetPinned(ctx, item1, true, 2100); err != nil {
		t.Fatalf("SetPinned() error = %v", err)
	}
	ob2 := dumpOutbox(t, rawDB)[syncproto.EntityTypeClipItem+"|"+item1]
	if ob2.seq <= ob1.seq {
		t.Fatalf("expected re-enqueue to advance seq: ob1=%d ob2=%d", ob1.seq, ob2.seq)
	}
	if err := st.AckOutboxItem(ctx, ob1.seq, syncproto.EntityTypeClipItem, item1); err != nil {
		t.Fatalf("AckOutboxItem(stale seq) error = %v", err)
	}
	if _, stillQueued := dumpOutbox(t, rawDB)[syncproto.EntityTypeClipItem+"|"+item1]; !stillQueued {
		t.Fatalf("expected stale AckOutboxItem NOT to delete newer outbox entry")
	}

	// 测试 SetItemCollections 差集与幂等性
	if err := st.SetPinned(ctx, item1, false, 2200); err != nil {
		t.Fatalf("SetPinned(false) error = %v", err)
	}
	if err := st.SetItemCollections(ctx, item1, []string{colA, colB, "non-existent"}, 3000); err != nil {
		t.Fatalf("SetItemCollections(A,B) error = %v", err)
	}
	for _, r := range dumpOutbox(t, rawDB) {
		_ = st.AckOutboxItem(ctx, r.seq, r.entityType, r.entityID)
	}

	// 传入相同集合 [colA, colB] 不应产生多余 Outbox 入队
	if err := st.SetItemCollections(ctx, item1, []string{colA, colB}, 3100); err != nil {
		t.Fatalf("SetItemCollections(no-op) error = %v", err)
	}
	if cnt, _ := st.CountOutbox(ctx); cnt != 0 {
		t.Fatalf("expected 0 outbox items on unchanged SetItemCollections, got %d", cnt)
	}

	// 移除 colB（仅保留 colA），验证仅 colB:item1 产生墓碑入队
	if err := st.SetItemCollections(ctx, item1, []string{colA}, 2900); err != nil {
		t.Fatalf("SetItemCollections(remove B) error = %v", err)
	}
	obAfterRem := dumpOutbox(t, rawDB)
	keyB := syncproto.MakeCollectionItemEntityID(colB, item1)
	if len(obAfterRem) != 1 || obAfterRem[syncproto.EntityTypeCollectionItem+"|"+keyB].entityID != keyB {
		t.Fatalf("expected only removed link %s in outbox, got %+v", keyB, obAfterRem)
	}
	linkB := dumpSyncCollectionLinks(t, rawDB)[keyB]
	if !linkB.deletedAt.Valid || linkB.updatedAt != 3001 {
		t.Fatalf("expected removed linkB deleted_at valid and monotonic updated_at=3001, got %+v", linkB)
	}

	for _, r := range dumpOutbox(t, rawDB) {
		_ = st.AckOutboxItem(ctx, r.seq, r.entityType, r.entityID)
	}

	// 删除 colA：验证 colA 与关联 colA:item1 均生成墓碑并入队
	if err := st.DeleteCollection(ctx, colA, 4000); err != nil {
		t.Fatalf("DeleteCollection(colA) error = %v", err)
	}
	obAfterColDel := dumpOutbox(t, rawDB)
	keyA := syncproto.MakeCollectionItemEntityID(colA, item1)
	if len(obAfterColDel) != 2 {
		t.Fatalf("expected colA and colA:item1 in outbox after DeleteCollection, got %+v", obAfterColDel)
	}
	if _, ok := obAfterColDel[syncproto.EntityTypeCollection+"|"+colA]; !ok {
		t.Fatalf("missing collection tombstone for colA in %+v", obAfterColDel)
	}
	if _, ok := obAfterColDel[syncproto.EntityTypeCollectionItem+"|"+keyA]; !ok {
		t.Fatalf("missing collection_item tombstone for %s in %+v", keyA, obAfterColDel)
	}
	linkA := dumpSyncCollectionLinks(t, rawDB)[keyA]
	if !linkA.deletedAt.Valid || linkA.updatedAt != 4000 {
		t.Fatalf("expected linkA deleted_at=4000 in sync_collection_links, got %+v", linkA)
	}

	for _, r := range dumpOutbox(t, rawDB) {
		_ = st.AckOutboxItem(ctx, r.seq, r.entityType, r.entityID)
	}

	// 测试 ClearUnprotectedHistory：此刻 item1 已无收藏且未置顶，另有 fileItem 与 benchItem，仅 item1 入队
	fileOnlyID, _ := model.NewID()
	_, _, _ = st.UpsertClipItem(ctx, store.UpsertRecord{
		ID:          fileOnlyID,
		ContentHash: model.HashFiles([]string{"/tmp/clear.txt"}),
		PrimaryType: model.TypeFile,
		PlainText:   "/tmp/clear.txt",
		CharCount:   14,
		ByteSize:    18,
		PreviewMeta: "{}",
		NowMs:       4100,
		Formats:     []store.FormatRecord{{UTIType: "public.file-url", ByteSize: 18, InlineData: []byte(`["/tmp/clear.txt"]`)}},
	})
	deletedCount, err := st.ClearUnprotectedHistory(ctx, 1500) // 回拨时钟下清理
	if err != nil || deletedCount != 2 {
		t.Fatalf("expected 2 unprotected items cleared (item1 + fileOnlyID), got %d (err=%v)", deletedCount, err)
	}
	obAfterClear := dumpOutbox(t, rawDB)
	if len(obAfterClear) != 1 {
		t.Fatalf("expected only syncable item1 in outbox after ClearUnprotectedHistory, got %+v", obAfterClear)
	}
	if _, ok := obAfterClear[syncproto.EntityTypeClipItem+"|"+item1]; !ok {
		t.Fatalf("expected item1 in outbox after ClearUnprotectedHistory, got %+v", obAfterClear)
	}
	if _, updClear, delClear := getClipItemTimestamps(t, rawDB, item1); !delClear.Valid || updClear <= 2200 {
		t.Fatalf("expected item1 monotonic updated_at > 2200 on ClearUnprotectedHistory rollback, got upd=%d del=%+v", updClear, delClear)
	}
}

func TestBindSyncAccount_PreservesLinkTimestamps_OfflineTombstones_InPlaceRelogin_AndClearsBlobsOnSwitch(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "clipgear.db")
	st, err := store.OpenSQLiteStore(dbPath)
	if err != nil {
		t.Fatalf("OpenSQLiteStore() error = %v", err)
	}

	q := url.Values{}
	q.Add("_pragma", "journal_mode(WAL)")
	q.Add("_pragma", "busy_timeout(5000)")
	u := url.URL{
		Scheme:   "file",
		OmitHost: true,
		Path:     filepath.ToSlash(dbPath),
		RawQuery: q.Encode(),
	}
	adminDB, err := sql.Open("sqlite", u.String())
	if err != nil {
		_ = st.Close()
		t.Fatalf("open adminDB error = %v", err)
	}
	adminDB.SetMaxOpenConns(1)
	t.Cleanup(func() {
		_ = adminDB.Close()
		_ = st.Close()
	})

	// 场景 A：SyncRegister(epoch=0) -> 删除条目 -> SyncInitVault(epoch=1) 保留待推墓碑且不抬高关联 updated_at
	keepID, _ := model.NewID()
	if _, _, err := st.UpsertClipItem(ctx, store.UpsertRecord{
		ID:          keepID,
		ContentHash: model.HashText("keep-item"),
		PrimaryType: model.TypeText,
		PlainText:   "keep-item",
		CharCount:   9,
		ByteSize:    9,
		PreviewMeta: "{}",
		DeviceID:    "dev-a",
		NowMs:       1000,
		Formats:     []store.FormatRecord{{UTIType: "public.utf8-plain-text", ByteSize: 9, InlineData: []byte("keep-item")}},
	}); err != nil {
		t.Fatalf("UpsertClipItem(keepID) error = %v", err)
	}

	toDeleteID, _ := model.NewID()
	if _, _, err := st.UpsertClipItem(ctx, store.UpsertRecord{
		ID:          toDeleteID,
		ContentHash: model.HashText("delete-between-bind-and-init"),
		PrimaryType: model.TypeText,
		PlainText:   "delete-between-bind-and-init",
		CharCount:   28,
		ByteSize:    28,
		PreviewMeta: "{}",
		DeviceID:    "dev-a",
		NowMs:       1100,
		Formats:     []store.FormatRecord{{UTIType: "public.utf8-plain-text", ByteSize: 28, InlineData: []byte("delete-between-bind-and-init")}},
	}); err != nil {
		t.Fatalf("UpsertClipItem(toDeleteID) error = %v", err)
	}

	colID := "col-preserve"
	if _, err := st.CreateCollection(ctx, colID, "保持时间戳", "folder", 1200); err != nil {
		t.Fatalf("CreateCollection() error = %v", err)
	}
	if err := st.SetItemCollections(ctx, keepID, []string{colID}, 1300); err != nil {
		t.Fatalf("SetItemCollections() error = %v", err)
	}

	if err := st.BindSyncAccount(ctx, "https://s1.example.com", "u1", "alice", "dev-a", 0, 2000); err != nil {
		t.Fatalf("BindSyncAccount(epoch=0) error = %v", err)
	}
	linkKey := syncproto.MakeCollectionItemEntityID(colID, keepID)
	linkAfterEpoch0 := dumpSyncCollectionLinks(t, adminDB)[linkKey]
	if linkAfterEpoch0.updatedAt != 1300 {
		t.Fatalf("expected link updatedAt=1300 after epoch=0 bind, got %d", linkAfterEpoch0.updatedAt)
	}

	// 在初始化保险库前删除 toDeleteID
	if err := st.SoftDeleteItem(ctx, toDeleteID, 2100); err != nil {
		t.Fatalf("SoftDeleteItem(toDeleteID) error = %v", err)
	}

	// 初始化保险库升级至 epoch=1：验证 toDeleteID 的墓碑仍在 sync_outbox 中，且关联 updated_at 仍为 1300
	if err := st.BindSyncAccount(ctx, "https://s1.example.com", "u1", "alice", "dev-a", 1, 2500); err != nil {
		t.Fatalf("BindSyncAccount(epoch=1) error = %v", err)
	}
	obAfterEpoch1 := dumpOutbox(t, adminDB)
	if _, ok := obAfterEpoch1[syncproto.EntityTypeClipItem+"|"+toDeleteID]; !ok {
		t.Fatalf("expected offline tombstone %s preserved across same-account BindSyncAccount(epoch=1), got %+v", toDeleteID, obAfterEpoch1)
	}
	if len(obAfterEpoch1) != 4 {
		t.Fatalf("expected 4 outbox items (keepID, toDeleteID tombstone, colID, linkKey), got %d: %+v", len(obAfterEpoch1), obAfterEpoch1)
	}
	linkAfterEpoch1 := dumpSyncCollectionLinks(t, adminDB)[linkKey]
	if linkAfterEpoch1.updatedAt != 1300 {
		t.Fatalf("expected link updatedAt unchanged at 1300 after epoch=1 bind, got %d", linkAfterEpoch1.updatedAt)
	}

	// 场景 B：同一账号已完成首次同步 (initial_sync_done=1, epoch=1) 时 auth_expired 原地重登，保留游标、Outbox 与 synced_blobs
	for _, r := range obAfterEpoch1 {
		if err := st.AckOutboxItem(ctx, r.seq, r.entityType, r.entityID); err != nil {
			t.Fatalf("AckOutboxItem() error = %v", err)
		}
	}
	if _, err := adminDB.Exec(`
		INSERT INTO sync_meta(key, value) VALUES
			('last_pulled_seq', '88'),
			('last_sync_at', '3000'),
			('initial_sync_done', '1')
		ON CONFLICT(key) DO UPDATE SET value = excluded.value;
		INSERT INTO synced_blobs(blob_id, vault_epoch, synced_at) VALUES ('blob-u1', 1, 3000);
	`); err != nil {
		t.Fatalf("seed completed sync state error = %v", err)
	}
	if err := st.SetPinned(ctx, keepID, true, 3100); err != nil {
		t.Fatalf("SetPinned(keepID) error = %v", err)
	}
	if cnt, _ := st.CountOutbox(ctx); cnt != 1 {
		t.Fatalf("expected 1 pending outbox item before relogin, got %d", cnt)
	}

	if err := st.BindSyncAccount(ctx, "https://s1.example.com", "u1", "alice-renamed", "dev-a", 1, 4000); err != nil {
		t.Fatalf("BindSyncAccount(in-place relogin) error = %v", err)
	}
	bRelogin, err := st.GetSyncBinding(ctx)
	if err != nil {
		t.Fatalf("GetSyncBinding(relogin) error = %v", err)
	}
	if !bRelogin.InitialSyncDone || bRelogin.LastPulledSeq != 88 || bRelogin.LastSyncAt != 3000 || bRelogin.BoundUsername != "alice-renamed" {
		t.Fatalf("expected in-place relogin to preserve cursor/initial_sync_done, got %+v", bRelogin)
	}
	if cnt, _ := st.CountOutbox(ctx); cnt != 1 {
		t.Fatalf("expected in-place relogin NOT to wipe or re-enqueue all entities (expected count=1), got %d", cnt)
	}
	var blobCount int
	if err := adminDB.QueryRow(`SELECT COUNT(*) FROM synced_blobs WHERE blob_id = 'blob-u1'`).Scan(&blobCount); err != nil || blobCount != 1 {
		t.Fatalf("expected synced_blobs preserved on same-account relogin, count=%d err=%v", blobCount, err)
	}

	// 场景 C：绑定态删除收藏关联 -> 退登期间本地重新添加该关联 -> 重新绑定同一账号时关联 updated_at 必须单调递增越过旧删除墓碑
	if err := st.SetItemCollections(ctx, keepID, nil, 4100); err != nil {
		t.Fatalf("SetItemCollections(remove) error = %v", err)
	}
	if _, err := adminDB.Exec(`
		UPDATE sync_meta SET value = '' WHERE key = 'bound_user_id';
		DELETE FROM sync_outbox;
	`); err != nil {
		t.Fatalf("simulate logout error = %v", err)
	}
	if err := st.SetItemCollections(ctx, keepID, []string{colID}, 3500); err != nil {
		t.Fatalf("SetItemCollections(re-add while logged out) error = %v", err)
	}
	if err := st.BindSyncAccount(ctx, "https://s1.example.com", "u1", "alice", "dev-a", 1, 5000); err != nil {
		t.Fatalf("BindSyncAccount(after logout) error = %v", err)
	}
	linkReadded := dumpSyncCollectionLinks(t, adminDB)[linkKey]
	if linkReadded.deletedAt.Valid || linkReadded.updatedAt != 4101 {
		t.Fatalf("expected re-added link after logout to clear deletedAt and set updatedAt=4101, got %+v", linkReadded)
	}

	// 场景 C2：绑定态存在活跃关联 -> 退登期间本地移除该关联 -> 重绑同一账号时必须清理 sync_collection_links 中残留的 deleted_at IS NULL 影子行
	secondID, _ := model.NewID()
	if _, _, err := st.UpsertClipItem(ctx, store.UpsertRecord{
		ID:          secondID,
		ContentHash: model.HashText("second-item"),
		PrimaryType: model.TypeText,
		PlainText:   "second-item",
		CharCount:   11,
		ByteSize:    11,
		PreviewMeta: "{}",
		DeviceID:    "dev-a",
		NowMs:       5050,
		Formats:     []store.FormatRecord{{UTIType: "public.utf8-plain-text", ByteSize: 11, InlineData: []byte("second-item")}},
	}); err != nil {
		t.Fatalf("UpsertClipItem(secondID) error = %v", err)
	}
	if err := st.SetItemCollections(ctx, secondID, []string{colID}, 5060); err != nil {
		t.Fatalf("SetItemCollections(secondID add) error = %v", err)
	}
	secondLinkKey := syncproto.MakeCollectionItemEntityID(colID, secondID)
	if _, ok := dumpSyncCollectionLinks(t, adminDB)[secondLinkKey]; !ok {
		t.Fatalf("expected secondLinkKey in sync_collection_links while bound")
	}
	if _, err := adminDB.Exec(`
		UPDATE sync_meta SET value = '' WHERE key = 'bound_user_id';
		DELETE FROM sync_outbox;
	`); err != nil {
		t.Fatalf("simulate second logout error = %v", err)
	}
	// 退登态移除 secondID 的收藏夹关联
	if err := st.SetItemCollections(ctx, secondID, nil, 5070); err != nil {
		t.Fatalf("SetItemCollections(secondID remove while logged out) error = %v", err)
	}
	if err := st.BindSyncAccount(ctx, "https://s1.example.com", "u1", "alice", "dev-a", 1, 5080); err != nil {
		t.Fatalf("BindSyncAccount(after unlinked logout) error = %v", err)
	}
	if staleLink, leaked := dumpSyncCollectionLinks(t, adminDB)[secondLinkKey]; leaked {
		t.Fatalf("expected stale active shadow link %s purged on re-bind, got %+v", secondLinkKey, staleLink)
	}

	// 场景 C3：同一账号有效 vault_epoch 升级 (epoch=1 -> epoch=2，如远端保险库重置) 必须清空旧 epoch 墓碑、synced_blobs 与旧关联墓碑
	if err := st.SoftDeleteItem(ctx, secondID, 5090); err != nil {
		t.Fatalf("SoftDeleteItem(secondID) error = %v", err)
	}
	if err := st.SetItemCollections(ctx, keepID, nil, 5095); err != nil {
		t.Fatalf("SetItemCollections(keepID remove before epoch2) error = %v", err)
	}
	if _, err := adminDB.Exec(`INSERT OR REPLACE INTO synced_blobs(blob_id, vault_epoch, synced_at) VALUES ('blob-e1', 1, 5096)`); err != nil {
		t.Fatalf("seed blob-e1 error = %v", err)
	}
	if err := st.BindSyncAccount(ctx, "https://s1.example.com", "u1", "alice", "dev-a", 2, 5200); err != nil {
		t.Fatalf("BindSyncAccount(epoch=2) error = %v", err)
	}
	obEpoch2 := dumpOutbox(t, adminDB)
	if _, leaked := obEpoch2[syncproto.EntityTypeClipItem+"|"+secondID]; leaked {
		t.Fatalf("expected old epoch=1 item tombstone wiped when upgrading to epoch=2, got %+v", obEpoch2)
	}
	if _, leaked := obEpoch2[syncproto.EntityTypeCollectionItem+"|"+linkKey]; leaked {
		t.Fatalf("expected old epoch=1 link tombstone wiped when upgrading to epoch=2, got %+v", obEpoch2)
	}
	if len(dumpSyncCollectionLinks(t, adminDB)) != 0 {
		t.Fatalf("expected sync_collection_links cleared on epoch=1->2 reset when no active links remain, got %+v", dumpSyncCollectionLinks(t, adminDB))
	}
	if err := adminDB.QueryRow(`SELECT COUNT(*) FROM synced_blobs`).Scan(&blobCount); err != nil || blobCount != 0 {
		t.Fatalf("expected synced_blobs cleared on epoch=1->2 upgrade, got count=%d err=%v", blobCount, err)
	}

	// 场景 D：切换到不同账号 u2（即使新旧账号同为 vault_epoch=2）必须清空旧账号的 synced_blobs 与旧墓碑队列
	if _, err := adminDB.Exec(`INSERT INTO synced_blobs(blob_id, vault_epoch, synced_at) VALUES ('blob-u1-e2', 2, 5300)`); err != nil {
		t.Fatalf("seed blob-u1-e2 error = %v", err)
	}
	if err := st.SoftDeleteItem(ctx, keepID, 5400); err != nil {
		t.Fatalf("SoftDeleteItem(keepID) error = %v", err)
	}
	if err := st.BindSyncAccount(ctx, "https://s1.example.com", "u2", "bob", "dev-a", 2, 6000); err != nil {
		t.Fatalf("BindSyncAccount(switch to u2) error = %v", err)
	}
	if err := adminDB.QueryRow(`SELECT COUNT(*) FROM synced_blobs`).Scan(&blobCount); err != nil || blobCount != 0 {
		t.Fatalf("expected synced_blobs wiped when switching account even with same epoch=2, got count=%d err=%v", blobCount, err)
	}
	obU2 := dumpOutbox(t, adminDB)
	if _, leaked := obU2[syncproto.EntityTypeClipItem+"|"+keepID]; leaked {
		t.Fatalf("expected old account deleted tombstone NOT retained when switching to u2, got %+v", obU2)
	}
}

func TestGetSyncBoundDeviceTx_PropagatesErrorAndRollsBack(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "clipgear.db")
	st, err := store.OpenSQLiteStore(dbPath)
	if err != nil {
		t.Fatalf("OpenSQLiteStore() error = %v", err)
	}

	q := url.Values{}
	q.Add("_pragma", "journal_mode(WAL)")
	q.Add("_pragma", "busy_timeout(5000)")
	u := url.URL{
		Scheme:   "file",
		OmitHost: true,
		Path:     filepath.ToSlash(dbPath),
		RawQuery: q.Encode(),
	}
	adminDB, err := sql.Open("sqlite", u.String())
	if err != nil {
		_ = st.Close()
		t.Fatalf("open adminDB error = %v", err)
	}
	adminDB.SetMaxOpenConns(1)
	t.Cleanup(func() {
		_ = adminDB.Close()
		_ = st.Close()
	})

	seedID, _ := model.NewID()
	if _, _, err := st.UpsertClipItem(ctx, store.UpsertRecord{
		ID:          seedID,
		ContentHash: model.HashText("seed-err-check"),
		PrimaryType: model.TypeText,
		PlainText:   "seed-err-check",
		CharCount:   14,
		ByteSize:    14,
		PreviewMeta: "{}",
		NowMs:       1000,
		Formats:     []store.FormatRecord{{UTIType: "public.utf8-plain-text", ByteSize: 14, InlineData: []byte("seed-err-check")}},
	}); err != nil {
		t.Fatalf("seed UpsertClipItem error = %v", err)
	}

	// 删除 sync_meta 模拟事务内读取绑定元数据失败，验证各写方法均向上返回错误并回滚事务而非静默当成未绑定提交
	if _, err := adminDB.Exec(`DROP TABLE sync_meta`); err != nil {
		t.Fatalf("drop sync_meta error = %v", err)
	}

	if err := st.SetPinned(ctx, seedID, true, 2000); err == nil {
		t.Fatalf("expected SetPinned to return error when sync_meta query fails")
	}
	detail, _, err := st.GetItemByID(ctx, seedID)
	if err != nil {
		t.Fatalf("GetItemByID(seedID) error = %v", err)
	}
	if detail.IsPinned {
		t.Fatalf("expected SetPinned transaction rolled back on sync_meta error, got IsPinned=true")
	}

	if _, err := st.CreateCollection(ctx, "col-err", "ErrCol", "folder", 2100); err == nil {
		t.Fatalf("expected CreateCollection to return error when sync_meta query fails")
	}
	if _, err := st.ClearUnprotectedHistory(ctx, 2200); err == nil {
		t.Fatalf("expected ClearUnprotectedHistory to return error when sync_meta query fails")
	}
}

func TestApplyRemoteBatch_SymmetricHashCollision_NoMutualAnnihilation(t *testing.T) {
	ctx := context.Background()
	storeA, rawA := newSyncTestStore(t)
	storeB, rawB := newSyncTestStore(t)

	if err := storeA.BindSyncAccount(ctx, "https://s1.example.com", "u1", "alice", "dev-a", 1, 1000); err != nil {
		t.Fatalf("storeA.BindSyncAccount() error = %v", err)
	}
	if err := storeB.BindSyncAccount(ctx, "https://s1.example.com", "u1", "alice", "dev-b", 1, 1000); err != nil {
		t.Fatalf("storeB.BindSyncAccount() error = %v", err)
	}

	const (
		idA        = "01900000-0000-7000-8000-000000000001"
		idB        = "01900000-0000-7000-8000-000000000002"
		sharedText = "shared-secret"
		col1       = "col-shared-1"
	)
	sharedHash := model.HashText(sharedText)

	// storeA 离线插入 idA（未置顶、无收藏夹）
	if _, _, err := storeA.UpsertClipItem(ctx, store.UpsertRecord{
		ID:            idA,
		ContentHash:   sharedHash,
		PrimaryType:   model.TypeText,
		PlainText:     sharedText,
		CharCount:     len(sharedText),
		ByteSize:      int64(len(sharedText)),
		PreviewMeta:   "{}",
		SourceAppID:   "com.apple.Terminal",
		SourceAppName: "Terminal",
		DeviceID:      "dev-a",
		NowMs:         2000,
		Formats:       []store.FormatRecord{{UTIType: "public.utf8-plain-text", ByteSize: int64(len(sharedText)), InlineData: []byte(sharedText)}},
	}); err != nil {
		t.Fatalf("storeA.UpsertClipItem(idA) error = %v", err)
	}

	// storeB 离线插入相同内容 idB（idA < idB），并将 idB 置顶且加入收藏夹 col1
	if _, err := storeB.CreateCollection(ctx, col1, "核心机密", "star", 2050); err != nil {
		t.Fatalf("storeB.CreateCollection(col1) error = %v", err)
	}
	if _, _, err := storeB.UpsertClipItem(ctx, store.UpsertRecord{
		ID:            idB,
		ContentHash:   sharedHash,
		PrimaryType:   model.TypeText,
		PlainText:     sharedText,
		CharCount:     len(sharedText),
		ByteSize:      int64(len(sharedText)),
		PreviewMeta:   "{}",
		SourceAppID:   "com.apple.Notes",
		SourceAppName: "Notes",
		DeviceID:      "dev-b",
		NowMs:         2100,
		Formats:       []store.FormatRecord{{UTIType: "public.utf8-plain-text", ByteSize: int64(len(sharedText)), InlineData: []byte(sharedText)}},
	}); err != nil {
		t.Fatalf("storeB.UpsertClipItem(idB) error = %v", err)
	}
	if err := storeB.SetPinned(ctx, idB, true, 2200); err != nil {
		t.Fatalf("storeB.SetPinned(idB) error = %v", err)
	}
	if err := storeB.SetItemCollections(ctx, idB, []string{col1}, 2300); err != nil {
		t.Fatalf("storeB.SetItemCollections(idB) error = %v", err)
	}

	// 提取两侧待推送候选（模拟两侧均已先把各自离线变更推上云端后互相拉取）
	candsA, err := storeA.ListOutboxCandidates(ctx, 100, 2500)
	if err != nil {
		t.Fatalf("storeA.ListOutboxCandidates() error = %v", err)
	}
	for _, c := range candsA {
		if err := storeA.AckOutboxItem(ctx, c.Seq, c.EntityType, c.EntityID); err != nil {
			t.Fatalf("storeA.AckOutboxItem() error = %v", err)
		}
	}

	candsB, err := storeB.ListOutboxCandidates(ctx, 100, 2500)
	if err != nil {
		t.Fatalf("storeB.ListOutboxCandidates() error = %v", err)
	}
	for _, c := range candsB {
		if err := storeB.AckOutboxItem(ctx, c.Seq, c.EntityType, c.EntityID); err != nil {
			t.Fatalf("storeB.AckOutboxItem() error = %v", err)
		}
	}

	var remoteFromB []store.RemoteDecodedEntity
	for i, c := range candsB {
		remoteFromB = append(remoteFromB, store.RemoteDecodedEntity{
			ServerSeq:       int64(10 + i),
			EntityType:      c.EntityType,
			EntityID:        c.EntityID,
			ClientUpdatedAt: c.UpdatedAt,
			DeletedAt:       c.DeletedAt,
			OriginDeviceID:  "dev-b",
			Clip:            c.ClipPayload,
			Col:             c.ColPayload,
			Link:            c.LinkPayload,
		})
	}

	var remoteFromA []store.RemoteDecodedEntity
	for i, c := range candsA {
		remoteFromA = append(remoteFromA, store.RemoteDecodedEntity{
			ServerSeq:       int64(20 + i),
			EntityType:      c.EntityType,
			EntityID:        c.EntityID,
			ClientUpdatedAt: c.UpdatedAt,
			DeletedAt:       c.DeletedAt,
			OriginDeviceID:  "dev-a",
			Clip:            c.ClipPayload,
			Col:             c.ColPayload,
			Link:            c.LinkPayload,
		})
	}

	// storeA 合入远端 B 的变更（含 col1, idB, col1:idB）
	resA, err := storeA.ApplyRemoteBatch(ctx, store.RemoteBatchInput{
		LocalDeviceID: "dev-a",
		VaultEpoch:    1,
		NowMs:         3000,
		Entities:      remoteFromB,
	})
	if err != nil {
		t.Fatalf("storeA.ApplyRemoteBatch() error = %v", err)
	}
	if !resA.Changed {
		t.Fatalf("expected storeA.ApplyRemoteBatch().Changed == true")
	}

	// storeB 合入远端 A 的变更（含 idA）
	resB, err := storeB.ApplyRemoteBatch(ctx, store.RemoteBatchInput{
		LocalDeviceID: "dev-b",
		VaultEpoch:    1,
		NowMs:         3000,
		Entities:      remoteFromA,
	})
	if err != nil {
		t.Fatalf("storeB.ApplyRemoteBatch() error = %v", err)
	}
	if !resB.Changed {
		t.Fatalf("expected storeB.ApplyRemoteBatch().Changed == true")
	}

	// 验证双端均唯一存活 idA，且 IsPinned == true、col1 关联完整迁移保留在 idA 上
	for name, st := range map[string]*store.SQLiteStore{"storeA": storeA, "storeB": storeB} {
		listRes, err := st.ListItems(ctx, model.ListQuery{Filter: model.FilterAll, Limit: 50, IncludeTotal: true}, 0)
		if err != nil {
			t.Fatalf("%s.ListItems() error = %v", name, err)
		}
		if len(listRes.Items) != 1 || listRes.Items[0].ID != idA {
			t.Fatalf("%s expected sole surviving item %s, got %+v", name, idA, listRes.Items)
		}
		detailA, _, err := st.GetItemByID(ctx, idA)
		if err != nil {
			t.Fatalf("%s.GetItemByID(idA) error = %v", name, err)
		}
		if !detailA.IsPinned {
			t.Fatalf("%s expected idA.IsPinned == true after symmetric merge", name)
		}
		if len(detailA.CollectionIDs) != 1 || detailA.CollectionIDs[0] != col1 {
			t.Fatalf("%s expected idA.CollectionIDs == [%s], got %+v", name, col1, detailA.CollectionIDs)
		}
		if _, _, err := st.GetItemByID(ctx, idB); err == nil {
			t.Fatalf("%s expected loser idB to be soft-deleted, but GetItemByID succeeded", name)
		}
	}

	// 验证 storeA（原本无 idB 行）在 clip_items 中补插了 idB 的软删除墓碑行，且 ListOutboxCandidates 可读出完整墓碑候选
	existsTombA, updTombA, delTombA := getClipItemTimestamps(t, rawA, idB)
	if !existsTombA || !delTombA.Valid || updTombA < 3000 {
		t.Fatalf("expected storeA clip_items to contain soft-deleted tombstone row for idB, exists=%v upd=%d del=%+v", existsTombA, updTombA, delTombA)
	}
	existsTombB, _, delTombB := getClipItemTimestamps(t, rawB, idB)
	if !existsTombB || !delTombB.Valid {
		t.Fatalf("expected storeB clip_items to have soft-deleted idB, exists=%v del=%+v", existsTombB, delTombB)
	}

	outA, err := storeA.ListOutboxCandidates(ctx, 100, 3100)
	if err != nil {
		t.Fatalf("storeA.ListOutboxCandidates(after merge) error = %v", err)
	}
	var foundIDBTombstone bool
	for _, c := range outA {
		if c.EntityType == syncproto.EntityTypeClipItem && c.EntityID == idB {
			if c.DeletedAt == nil || *c.DeletedAt <= 0 || c.ClipPayload != nil {
				t.Fatalf("expected idB outbox candidate to be a pure tombstone (DeletedAt != nil, ClipPayload == nil), got %+v", c)
			}
			foundIDBTombstone = true
		}
	}
	if !foundIDBTombstone {
		t.Fatalf("expected storeA.ListOutboxCandidates to include idB tombstone, got %+v", outA)
	}

	// 验证步骤 A 对称合并远端更新的 LastCopiedAt (2100 > 2000) 时，不会将 storeA 的 device_id 误设为 dev-a 污染 MaxLocalDeviceCopiedAt
	maxA, err := storeA.MaxLocalDeviceCopiedAt(ctx, "dev-a")
	if err != nil || maxA != 0 {
		t.Fatalf("expected storeA.MaxLocalDeviceCopiedAt('dev-a') == 0 (not polluted to 2100), got %d (err=%v)", maxA, err)
	}
	if resA.LatestRelay == nil || resA.LatestRelay.RemoteCopiedAt != 2100 || resA.LatestRelay.RemoteCopiedAt <= maxA {
		t.Fatalf("expected valid relay candidate on storeA with RemoteCopiedAt(2100) > maxA(%d), got %+v", maxA, resA.LatestRelay)
	}
	maxB, err := storeB.MaxLocalDeviceCopiedAt(ctx, "dev-b")
	if err != nil || maxB != 2100 {
		t.Fatalf("expected storeB.MaxLocalDeviceCopiedAt('dev-b') == 2100, got %d (err=%v)", maxB, err)
	}
}

func TestApplyRemoteBatch_DeferredCollectionLinks_OutOfOrderPages(t *testing.T) {
	ctx := context.Background()
	st, _ := newSyncTestStore(t)

	if err := st.BindSyncAccount(ctx, "https://s1.example.com", "u1", "alice", "dev-local", 1, 1000); err != nil {
		t.Fatalf("BindSyncAccount() error = %v", err)
	}

	const (
		colX    = "col-deferred-x"
		colDup  = "col-deferred-dup"
		colDup3 = "col-deferred-dup-3"
		itemY   = "01900000-0000-7000-8000-000000000099"
		imgItem = "01900000-0000-7000-8000-000000000100"
	)

	// 第 1 页：先传入 collection_item(colX, itemY) 以及最晚创建的同名收藏夹 colDup3(CreatedAt=1800)，验证不报外键错误
	if _, err := st.ApplyRemoteBatch(ctx, store.RemoteBatchInput{
		LocalDeviceID: "dev-local",
		VaultEpoch:    1,
		NowMs:         2000,
		Entities: []store.RemoteDecodedEntity{
			{
				ServerSeq:       1,
				EntityType:      syncproto.EntityTypeCollectionItem,
				EntityID:        syncproto.MakeCollectionItemEntityID(colX, itemY),
				ClientUpdatedAt: 1500,
				OriginDeviceID:  "dev-remote",
				Link: &syncproto.CollectionItemPayload{
					CollectionID: colX,
					ItemID:       itemY,
					AddedAt:      1500,
				},
			},
			{
				ServerSeq:       2,
				EntityType:      syncproto.EntityTypeCollection,
				EntityID:        colDup3,
				ClientUpdatedAt: 1800,
				OriginDeviceID:  "dev-remote-3",
				Col: &syncproto.CollectionPayload{
					ID:        colDup3,
					Name:      "常用命令",
					Icon:      "code",
					SortOrder: 3,
					CreatedAt: 1800,
				},
			},
		},
	}); err != nil {
		t.Fatalf("Page 1 ApplyRemoteBatch(collection_item before parents) error = %v", err)
	}

	colsPage1, err := st.ListCollections(ctx)
	if err != nil {
		t.Fatalf("ListCollections(after page 1) error = %v", err)
	}
	if len(colsPage1) != 1 || colsPage1[0].ItemCount != 0 {
		t.Fatalf("expected 1 empty collection after page 1, got %+v", colsPage1)
	}

	// 第 2 页：传入 collection(colDup, CreatedAt=1600, Name="常用命令") 与 collection(colX, CreatedAt=1400, Name="常用命令")
	if _, err := st.ApplyRemoteBatch(ctx, store.RemoteBatchInput{
		LocalDeviceID: "dev-local",
		VaultEpoch:    1,
		NowMs:         2100,
		Entities: []store.RemoteDecodedEntity{
			{
				ServerSeq:       3,
				EntityType:      syncproto.EntityTypeCollection,
				EntityID:        colDup,
				ClientUpdatedAt: 1600,
				OriginDeviceID:  "dev-remote-2",
				Col: &syncproto.CollectionPayload{
					ID:        colDup,
					Name:      "常用命令",
					Icon:      "terminal",
					SortOrder: 2,
					CreatedAt: 1600,
				},
			},
			{
				ServerSeq:       4,
				EntityType:      syncproto.EntityTypeCollection,
				EntityID:        colX,
				ClientUpdatedAt: 1400,
				OriginDeviceID:  "dev-remote",
				Col: &syncproto.CollectionPayload{
					ID:        colX,
					Name:      "常用命令",
					Icon:      "folder",
					SortOrder: 1,
					CreatedAt: 1400,
				},
			},
		},
	}); err != nil {
		t.Fatalf("Page 2 ApplyRemoteBatch(collections) error = %v", err)
	}

	// 第 3 页：传入 clip_item(itemY) 与远端图片 clip_item(imgItem)，验证延迟关联自动物化、同名收藏夹对称重命名与缩略图/预取返回
	const (
		remoteImgSHA   = "4444444444444444444444444444444444444444444444444444444444444444"
		remoteThumbSHA = "5555555555555555555555555555555555555555555555555555555555555555"
	)
	resPage3, err := st.ApplyRemoteBatch(ctx, store.RemoteBatchInput{
		LocalDeviceID: "dev-local",
		VaultEpoch:    1,
		NowMs:         2200,
		Entities: []store.RemoteDecodedEntity{
			{
				ServerSeq:       5,
				EntityType:      syncproto.EntityTypeClipItem,
				EntityID:        itemY,
				ClientUpdatedAt: 1450,
				OriginDeviceID:  "dev-remote",
				Clip: &syncproto.ClipItemPayload{
					ID:           itemY,
					ContentHash:  model.HashText("kubectl get pods"),
					PrimaryType:  model.TypeText,
					PlainText:    "kubectl get pods",
					CharCount:    16,
					ByteSize:     16,
					PreviewMeta:  "{}",
					LastCopiedAt: 1450,
					CreatedAt:    1450,
					CopyCount:    1,
					Formats: []syncproto.FormatPayload{
						{UTIType: "public.utf8-plain-text", ByteSize: 16, InlineData: []byte("kubectl get pods")},
					},
				},
			},
			{
				ServerSeq:       6,
				EntityType:      syncproto.EntityTypeClipItem,
				EntityID:        imgItem,
				ClientUpdatedAt: 1460,
				OriginDeviceID:  "dev-remote",
				Clip: &syncproto.ClipItemPayload{
					ID:            imgItem,
					ContentHash:   model.HashImage([]byte("remote-diagram")),
					PrimaryType:   model.TypeImage,
					ByteSize:      40960,
					PreviewMeta:   `{"blobHash":"` + remoteImgSHA + `","thumbReady":true,"width":800,"height":600}`,
					LastCopiedAt:  1460,
					CreatedAt:     1460,
					CopyCount:     1,
					ThumbPlainSHA: remoteThumbSHA,
					ThumbBlobID:   "blind-thumb-id-1",
					Formats: []syncproto.FormatPayload{
						{UTIType: "public.png", ByteSize: 40960, PlainBlobSHA: remoteImgSHA, RemoteBlobID: "blind-blob-id-1"},
					},
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("Page 3 ApplyRemoteBatch(clip_item) error = %v", err)
	}
	if !resPage3.Changed {
		t.Fatalf("expected Page 3 ApplyRemoteBatch().Changed == true")
	}
	if resPage3.LatestRelay == nil || resPage3.LatestRelay.ItemID != imgItem || resPage3.LatestRelay.OriginDeviceID != "dev-remote" {
		t.Fatalf("expected LatestRelay for newest remote imgItem, got %+v", resPage3.LatestRelay)
	}
	if len(resPage3.Thumbs) != 1 || resPage3.Thumbs[0].ItemID != imgItem || resPage3.Thumbs[0].ImageBlobHash != remoteImgSHA {
		t.Fatalf("expected 1 PendingThumbDownload for remote image missing on disk, got %+v", resPage3.Thumbs)
	}
	if len(resPage3.Prefetches) != 1 || resPage3.Prefetches[0].PlainBlobSHA != remoteImgSHA || resPage3.Prefetches[0].RemoteBlobID != "blind-blob-id-1" {
		t.Fatalf("expected 1 PendingBlobPrefetch for remote image missing on disk, got %+v", resPage3.Prefetches)
	}
	unsyncedRemoteBlobs, err := st.FilterUnsyncedBlobs(ctx, 1, []string{"blind-thumb-id-1", "blind-blob-id-1"})
	if err != nil || len(unsyncedRemoteBlobs) != 0 {
		t.Fatalf("expected remote ThumbBlobID and RemoteBlobID recorded in synced_blobs, got unsynced=%+v err=%v", unsyncedRemoteBlobs, err)
	}

	cols, err := st.ListCollections(ctx)
	if err != nil {
		t.Fatalf("ListCollections(after page 3) error = %v", err)
	}
	if len(cols) != 3 {
		t.Fatalf("expected 3 collections, got %+v", cols)
	}
	byID := make(map[string]model.Collection, len(cols))
	for _, c := range cols {
		byID[c.ID] = c
	}
	if byID[colX].ItemCount != 1 {
		t.Fatalf("expected colX.ItemCount == 1 after deferred materialization, got %+v", byID[colX])
	}
	if byID[colX].Name != "常用命令" || byID[colDup].Name != "常用命令 (2)" || byID[colDup3].Name != "常用命令 (3)" {
		t.Fatalf("expected symmetric collection names '常用命令', '常用命令 (2)', '常用命令 (3)', got colX=%q colDup=%q colDup3=%q",
			byID[colX].Name, byID[colDup].Name, byID[colDup3].Name)
	}

	detailY, _, err := st.GetItemByID(ctx, itemY)
	if err != nil {
		t.Fatalf("GetItemByID(itemY) error = %v", err)
	}
	if len(detailY.CollectionIDs) != 1 || detailY.CollectionIDs[0] != colX {
		t.Fatalf("expected itemY.CollectionIDs == [%s], got %+v", colX, detailY.CollectionIDs)
	}

	// 验证 ApplyRemoteBatch 默认不产生回环 Outbox 入队
	if cnt, err := st.CountOutbox(ctx); err != nil || cnt != 0 {
		t.Fatalf("expected CountOutbox == 0 after clean remote batch, got cnt=%d err=%v", cnt, err)
	}
}

func TestReconcileFullSnapshot_ResetRequired(t *testing.T) {
	ctx := context.Background()
	st, rawDB := newSyncTestStore(t)

	if err := st.BindSyncAccount(ctx, "https://s1.example.com", "u1", "alice", "dev-a", 1, 500); err != nil {
		t.Fatalf("BindSyncAccount() error = %v", err)
	}

	colKeep := "col-keep"
	if _, err := st.CreateCollection(ctx, colKeep, "保留收藏夹", "folder", 1000); err != nil {
		t.Fatalf("CreateCollection(colKeep) error = %v", err)
	}

	aliveRemotelyID, _ := model.NewID()
	if _, _, err := st.UpsertClipItem(ctx, store.UpsertRecord{
		ID:          aliveRemotelyID,
		ContentHash: model.HashText("still-on-server"),
		PrimaryType: model.TypeText,
		PlainText:   "still-on-server",
		CharCount:   15,
		ByteSize:    15,
		PreviewMeta: "{}",
		DeviceID:    "dev-a",
		NowMs:       1100,
		Formats:     []store.FormatRecord{{UTIType: "public.utf8-plain-text", ByteSize: 15, InlineData: []byte("still-on-server")}},
	}); err != nil {
		t.Fatalf("UpsertClipItem(aliveRemotelyID) error = %v", err)
	}

	// 旧孤儿关联 (added_at = 1150 < lastSyncAt = 2000)：远端已在离线 60 天期间解除该关联且墓碑过期
	if err := st.SetItemCollections(ctx, aliveRemotelyID, []string{colKeep}, 1150); err != nil {
		t.Fatalf("SetItemCollections(orphan link) error = %v", err)
	}

	// 旧已同步记录 (created_at = 1200 < lastSyncAt = 2000 且不在 Outbox)：远端已删除且墓碑过期
	oldDeletedRemotely, _ := model.NewID()
	if _, _, err := st.UpsertClipItem(ctx, store.UpsertRecord{
		ID:          oldDeletedRemotely,
		ContentHash: model.HashText("deleted-60d-ago"),
		PrimaryType: model.TypeText,
		PlainText:   "deleted-60d-ago",
		CharCount:   15,
		ByteSize:    15,
		PreviewMeta: "{}",
		DeviceID:    "dev-a",
		NowMs:       1200,
		Formats:     []store.FormatRecord{{UTIType: "public.utf8-plain-text", ByteSize: 15, InlineData: []byte("deleted-60d-ago")}},
	}); err != nil {
		t.Fatalf("UpsertClipItem(oldDeletedRemotely) error = %v", err)
	}

	// 本地专属 TypeFile 记录 (created_at = 1300 < lastSyncAt = 2000)
	localFile, _ := model.NewID()
	if _, _, err := st.UpsertClipItem(ctx, store.UpsertRecord{
		ID:          localFile,
		ContentHash: model.HashFiles([]string{"/tmp/keep-local.pdf"}),
		PrimaryType: model.TypeFile,
		PlainText:   "/tmp/keep-local.pdf",
		CharCount:   19,
		ByteSize:    23,
		PreviewMeta: `{"count":1}`,
		DeviceID:    "dev-a",
		NowMs:       1300,
		Formats:     []store.FormatRecord{{UTIType: "public.file-url", ByteSize: 23, InlineData: []byte(`["/tmp/keep-local.pdf"]`)}},
	}); err != nil {
		t.Fatalf("UpsertClipItem(localFile) error = %v", err)
	}
	if err := st.SetItemCollections(ctx, localFile, []string{colKeep}, 1350); err != nil {
		t.Fatalf("SetItemCollections(localFile) error = %v", err)
	}

	// 确认上述旧数据均已在 t=2000 完成同步（清空 Outbox 并推进游标）
	for _, r := range dumpOutbox(t, rawDB) {
		if err := st.AckOutboxItem(ctx, r.seq, r.entityType, r.entityID); err != nil {
			t.Fatalf("AckOutboxItem() error = %v", err)
		}
	}
	const prevLastSyncAt = int64(2000)
	if err := st.SetSyncCursor(ctx, 50, prevLastSyncAt, true); err != nil {
		t.Fatalf("SetSyncCursor() error = %v", err)
	}

	// 本地离线期间新建待推记录 offlineNew（仍在 Outbox 中）
	offlineNew, _ := model.NewID()
	if _, _, err := st.UpsertClipItem(ctx, store.UpsertRecord{
		ID:          offlineNew,
		ContentHash: model.HashText("created-while-offline"),
		PrimaryType: model.TypeText,
		PlainText:   "created-while-offline",
		CharCount:   21,
		ByteSize:    21,
		PreviewMeta: "{}",
		DeviceID:    "dev-a",
		NowMs:       2500,
		Formats:     []store.FormatRecord{{UTIType: "public.utf8-plain-text", ByteSize: 21, InlineData: []byte("created-while-offline")}},
	}); err != nil {
		t.Fatalf("UpsertClipItem(offlineNew) error = %v", err)
	}

	// 执行全量快照对账：远端仅存活 aliveRemotelyID 与 colKeep，无活跃关联
	changed, err := st.FinalizeSnapshotReconciliation(
		ctx,
		prevLastSyncAt,
		map[string]struct{}{aliveRemotelyID: {}},
		map[string]struct{}{colKeep: {}},
		map[string]struct{}{},
		3000,
	)
	if err != nil {
		t.Fatalf("FinalizeSnapshotReconciliation() error = %v", err)
	}
	if !changed {
		t.Fatalf("expected FinalizeSnapshotReconciliation() changed == true")
	}

	// 1) oldDeletedRemotely 被本地软删清理
	if _, _, err := st.GetItemByID(ctx, oldDeletedRemotely); err == nil {
		t.Fatalf("expected oldDeletedRemotely to be cleaned up locally")
	}
	// 2) 旧孤儿关联 (colKeep, aliveRemotelyID) 在 sync_collection_links 与物化表 collection_items 中均已清理
	aliveDetail, _, err := st.GetItemByID(ctx, aliveRemotelyID)
	if err != nil {
		t.Fatalf("GetItemByID(aliveRemotelyID) error = %v", err)
	}
	if len(aliveDetail.CollectionIDs) != 0 {
		t.Fatalf("expected orphan collection link removed from aliveRemotelyID, got %+v", aliveDetail.CollectionIDs)
	}
	orphanKey := syncproto.MakeCollectionItemEntityID(colKeep, aliveRemotelyID)
	if linkRow, ok := dumpSyncCollectionLinks(t, rawDB)[orphanKey]; !ok || !linkRow.deletedAt.Valid {
		t.Fatalf("expected orphan link %s marked deleted in sync_collection_links, got ok=%v row=%+v", orphanKey, ok, linkRow)
	}

	// 3) offlineNew 与 localFile（含 localFile 的本地收藏关联）完好保留
	if _, _, err := st.GetItemByID(ctx, offlineNew); err != nil {
		t.Fatalf("expected offlineNew preserved, got error = %v", err)
	}
	fileDetail, _, err := st.GetItemByID(ctx, localFile)
	if err != nil {
		t.Fatalf("expected localFile preserved, got error = %v", err)
	}
	if len(fileDetail.CollectionIDs) != 1 || fileDetail.CollectionIDs[0] != colKeep {
		t.Fatalf("expected localFile local collection membership preserved, got %+v", fileDetail.CollectionIDs)
	}

	// 4) 对账清理绝不入队 Outbox：Outbox 中仅剩 offlineNew 1 条记录
	outbox := dumpOutbox(t, rawDB)
	if len(outbox) != 1 {
		t.Fatalf("expected only offlineNew in sync_outbox, got %+v", outbox)
	}
	if _, ok := outbox[syncproto.EntityTypeClipItem+"|"+offlineNew]; !ok {
		t.Fatalf("expected offlineNew in sync_outbox, got %+v", outbox)
	}
}

func TestLogoutRetainsLastBoundAccount_EpochMigration_AndAccountSwitchReset(t *testing.T) {
	ctx := context.Background()
	st, rawDB := newSyncTestStore(t)

	if err := st.BindSyncAccount(ctx, "https://s1.example.com", "u1", "alice", "dev-a", 1, 1000); err != nil {
		t.Fatalf("BindSyncAccount() error = %v", err)
	}

	colID := "col-epoch"
	if _, err := st.CreateCollection(ctx, colID, "常用片段", "folder", 1100); err != nil {
		t.Fatalf("CreateCollection() error = %v", err)
	}
	itemID, _ := model.NewID()
	if _, _, err := st.UpsertClipItem(ctx, store.UpsertRecord{
		ID:          itemID,
		ContentHash: model.HashText("epoch-text"),
		PrimaryType: model.TypeText,
		PlainText:   "epoch-text",
		CharCount:   10,
		ByteSize:    10,
		PreviewMeta: "{}",
		DeviceID:    "dev-a",
		NowMs:       1200,
		Formats:     []store.FormatRecord{{UTIType: "public.utf8-plain-text", ByteSize: 10, InlineData: []byte("epoch-text")}},
	}); err != nil {
		t.Fatalf("UpsertClipItem(itemID) error = %v", err)
	}
	if err := st.SetItemCollections(ctx, itemID, []string{colID}, 1250); err != nil {
		t.Fatalf("SetItemCollections() error = %v", err)
	}

	// 验证新采集图片 thumbReady=false 在 < 3000ms 窗口内被 ListOutboxCandidates 暂缓跳过，超时后放行
	pendingImgHash := "3333333333333333333333333333333333333333333333333333333333333333"
	pendingImgID, _ := model.NewID()
	if _, _, err := st.UpsertClipItem(ctx, store.UpsertRecord{
		ID:          pendingImgID,
		ContentHash: model.HashImage([]byte("pending-thumb-img")),
		PrimaryType: model.TypeImage,
		ByteSize:    1024,
		PreviewMeta: `{"blobHash":"` + pendingImgHash + `","thumbReady":false}`,
		DeviceID:    "dev-a",
		NowMs:       2000,
		Formats:     []store.FormatRecord{{UTIType: "public.png", ByteSize: 1024, BlobHash: pendingImgHash}},
	}); err != nil {
		t.Fatalf("UpsertClipItem(pendingImgID) error = %v", err)
	}

	candsEarly, err := st.ListOutboxCandidates(ctx, 100, 3500) // 3500 - 2000 = 1500 < 3000
	if err != nil {
		t.Fatalf("ListOutboxCandidates(early) error = %v", err)
	}
	for _, c := range candsEarly {
		if c.EntityID == pendingImgID {
			t.Fatalf("expected pending-thumb image skipped when nowMs-createdAt < 3000")
		}
	}
	candsAfterTimeout, err := st.ListOutboxCandidates(ctx, 100, 5100) // 5100 - 2000 = 3100 >= 3000
	if err != nil {
		t.Fatalf("ListOutboxCandidates(timeout) error = %v", err)
	}
	var sawPendingImg bool
	for _, c := range candsAfterTimeout {
		if c.EntityID == pendingImgID {
			sawPendingImg = true
		}
	}
	if !sawPendingImg {
		t.Fatalf("expected pending-thumb image released once nowMs-createdAt >= 3000")
	}

	// 验证 MaxLocalDeviceCopiedAt 与 synced_blobs 增删过滤
	maxCopied, err := st.MaxLocalDeviceCopiedAt(ctx, "dev-a")
	if err != nil || maxCopied != 2000 {
		t.Fatalf("expected MaxLocalDeviceCopiedAt('dev-a') == 2000, got %d (err=%v)", maxCopied, err)
	}
	if err := st.MarkBlobsSynced(ctx, 1, []string{"b1", "b2"}, 2100); err != nil {
		t.Fatalf("MarkBlobsSynced() error = %v", err)
	}
	unsynced, err := st.FilterUnsyncedBlobs(ctx, 1, []string{"b1", "b2", "b3"})
	if err != nil || len(unsynced) != 1 || unsynced[0] != "b3" {
		t.Fatalf("expected FilterUnsyncedBlobs == [b3], got %+v (err=%v)", unsynced, err)
	}
	if err := st.UnmarkBlobsSynced(ctx, []string{"b2"}); err != nil {
		t.Fatalf("UnmarkBlobsSynced() error = %v", err)
	}
	unsynced2, err := st.FilterUnsyncedBlobs(ctx, 1, []string{"b1", "b2"})
	if err != nil || len(unsynced2) != 1 || unsynced2[0] != "b2" {
		t.Fatalf("expected FilterUnsyncedBlobs after Unmark == [b2], got %+v (err=%v)", unsynced2, err)
	}

	// 1. 退出登录 ClearSyncBinding：清空 BoundUserID 与 sync_outbox，保留 LastBound* 供账号切换拦截
	if err := st.ClearSyncBinding(ctx); err != nil {
		t.Fatalf("ClearSyncBinding() error = %v", err)
	}
	afterLogout, err := st.GetSyncBinding(ctx)
	if err != nil {
		t.Fatalf("GetSyncBinding(after logout) error = %v", err)
	}
	if afterLogout.BoundUserID != "" || afterLogout.BoundServerURL != "" || afterLogout.BoundUsername != "" {
		t.Fatalf("expected active Bound* fields cleared after ClearSyncBinding, got %+v", afterLogout)
	}
	if afterLogout.LastBoundServerURL != "https://s1.example.com" ||
		afterLogout.LastBoundUserID != "u1" ||
		afterLogout.LastBoundUsername != "alice" {
		t.Fatalf("expected LastBound* fields retained after ClearSyncBinding, got %+v", afterLogout)
	}
	if cnt, _ := st.CountOutbox(ctx); cnt != 0 {
		t.Fatalf("expected CountOutbox == 0 after ClearSyncBinding, got %d", cnt)
	}

	// 退登后继续写入不应进入 sync_outbox
	loggedOutID, _ := model.NewID()
	if _, _, err := st.UpsertClipItem(ctx, store.UpsertRecord{
		ID:          loggedOutID,
		ContentHash: model.HashText("while-logged-out"),
		PrimaryType: model.TypeText,
		PlainText:   "while-logged-out",
		CharCount:   16,
		ByteSize:    16,
		PreviewMeta: "{}",
		DeviceID:    "dev-a",
		NowMs:       3000,
		Formats:     []store.FormatRecord{{UTIType: "public.utf8-plain-text", ByteSize: 16, InlineData: []byte("while-logged-out")}},
	}); err != nil {
		t.Fatalf("UpsertClipItem(while logged out) error = %v", err)
	}
	if cnt, _ := st.CountOutbox(ctx); cnt != 0 {
		t.Fatalf("expected CountOutbox == 0 for writes after ClearSyncBinding, got %d", cnt)
	}

	// 2. 重新绑定并测试 ResetForNewVaultEpoch：清空 synced_blobs、归零 last_pulled_seq 并重新入队全部存活可同步实体
	if err := st.BindSyncAccount(ctx, "https://s1.example.com", "u1", "alice", "dev-a", 1, 3500); err != nil {
		t.Fatalf("BindSyncAccount(rebind) error = %v", err)
	}
	if err := st.MarkBlobsSynced(ctx, 1, []string{"b-epoch1"}, 3600); err != nil {
		t.Fatalf("MarkBlobsSynced(epoch1) error = %v", err)
	}
	if err := st.SetSyncCursor(ctx, 88, 3700, true); err != nil {
		t.Fatalf("SetSyncCursor() error = %v", err)
	}
	for _, r := range dumpOutbox(t, rawDB) {
		_ = st.AckOutboxItem(ctx, r.seq, r.entityType, r.entityID)
	}
	// 软删 pendingImgID 产生旧 epoch 墓碑，验证 ResetForNewVaultEpoch 会清除旧墓碑并仅重新入队存活可同步实体
	if err := st.SoftDeleteItem(ctx, pendingImgID, 3800); err != nil {
		t.Fatalf("SoftDeleteItem(pendingImgID) error = %v", err)
	}

	if err := st.ResetForNewVaultEpoch(ctx, 2, 4000); err != nil {
		t.Fatalf("ResetForNewVaultEpoch() error = %v", err)
	}
	afterEpochReset, err := st.GetSyncBinding(ctx)
	if err != nil {
		t.Fatalf("GetSyncBinding(after ResetForNewVaultEpoch) error = %v", err)
	}
	if afterEpochReset.VaultEpoch != 2 || afterEpochReset.LastPulledSeq != 0 || afterEpochReset.InitialSyncDone {
		t.Fatalf("unexpected SyncBinding after ResetForNewVaultEpoch: %+v", afterEpochReset)
	}
	unsyncedAfterEpoch, err := st.FilterUnsyncedBlobs(ctx, 1, []string{"b-epoch1"})
	if err != nil || len(unsyncedAfterEpoch) != 1 {
		t.Fatalf("expected synced_blobs cleared on ResetForNewVaultEpoch, got %+v (err=%v)", unsyncedAfterEpoch, err)
	}
	obEpoch2 := dumpOutbox(t, rawDB)
	expectedEpoch2 := []string{
		syncproto.EntityTypeClipItem + "|" + itemID,
		syncproto.EntityTypeClipItem + "|" + loggedOutID,
		syncproto.EntityTypeCollection + "|" + colID,
		syncproto.EntityTypeCollectionItem + "|" + syncproto.MakeCollectionItemEntityID(colID, itemID),
	}
	if len(obEpoch2) != len(expectedEpoch2) {
		t.Fatalf("expected %d alive syncable entities in outbox after ResetForNewVaultEpoch, got %d: %+v", len(expectedEpoch2), len(obEpoch2), obEpoch2)
	}
	for _, k := range expectedEpoch2 {
		if _, ok := obEpoch2[k]; !ok {
			t.Fatalf("missing expected key %q in outbox after ResetForNewVaultEpoch: %+v", k, obEpoch2)
		}
	}

	// 3. 验证 ResetLocalDataForAccountSwitch 彻底清空本地旧账号数据与同步表
	if err := st.ResetLocalDataForAccountSwitch(ctx); err != nil {
		t.Fatalf("ResetLocalDataForAccountSwitch() error = %v", err)
	}
	listAfterReset, err := st.ListItems(ctx, model.ListQuery{Filter: model.FilterAll, Limit: 50}, 0)
	if err != nil || len(listAfterReset.Items) != 0 {
		t.Fatalf("expected 0 clip_items after ResetLocalDataForAccountSwitch, got %+v (err=%v)", listAfterReset, err)
	}
	colsAfterReset, err := st.ListCollections(ctx)
	if err != nil || len(colsAfterReset) != 0 {
		t.Fatalf("expected 0 collections after ResetLocalDataForAccountSwitch, got %+v (err=%v)", colsAfterReset, err)
	}
	if cnt, _ := st.CountOutbox(ctx); cnt != 0 {
		t.Fatalf("expected 0 outbox items after ResetLocalDataForAccountSwitch, got %d", cnt)
	}
	if len(dumpSyncCollectionLinks(t, rawDB)) != 0 {
		t.Fatalf("expected 0 sync_collection_links after ResetLocalDataForAccountSwitch")
	}
	bindingAfterReset, err := st.GetSyncBinding(ctx)
	if err != nil {
		t.Fatalf("GetSyncBinding(after account switch reset) error = %v", err)
	}
	if bindingAfterReset.BoundUserID != "" || bindingAfterReset.LastBoundUserID != "" {
		t.Fatalf("expected sync_meta cleared after ResetLocalDataForAccountSwitch, got %+v", bindingAfterReset)
	}
	for _, tbl := range []string{"clip_items", "collections", "collection_items", "synced_blobs"} {
		var c int
		if err := rawDB.QueryRow("SELECT COUNT(*) FROM " + tbl).Scan(&c); err != nil || c != 0 {
			t.Fatalf("expected table %s empty after ResetLocalDataForAccountSwitch, got count=%d err=%v", tbl, c, err)
		}
	}
}

func TestApplyRemoteBatch_OutboxConflictTieBreak_RetentionRevival_AndDeviceCopiedAt(t *testing.T) {
	ctx := context.Background()
	st, rawDB := newSyncTestStore(t)

	if err := st.BindSyncAccount(ctx, "https://s1.example.com", "u1", "alice", "dev-a", 1, 1000); err != nil {
		t.Fatalf("BindSyncAccount() error = %v", err)
	}

	// 1. 验证源自 "dev-z" 的记录在本机 "dev-a" 修改入队 (t=5000) 后，合入 "dev-m" ("dev-a" < "dev-m" < "dev-z") 同毫秒冲突存活项与墓碑：
	// 必须使用 localDeviceID ("dev-a") 而非旧 device_id ("dev-z") 决胜，成功覆盖并清除 sync_outbox 防死循环
	const (
		idConflictAlive = "01900000-0000-7000-8000-000000000201"
		idConflictTomb  = "01900000-0000-7000-8000-000000000202"
		colConflict     = "col-conflict-z"
	)
	if _, err := st.ApplyRemoteBatch(ctx, store.RemoteBatchInput{
		LocalDeviceID: "dev-a",
		VaultEpoch:    1,
		NowMs:         2000,
		Entities: []store.RemoteDecodedEntity{
			{
				ServerSeq:       1,
				EntityType:      syncproto.EntityTypeClipItem,
				EntityID:        idConflictAlive,
				ClientUpdatedAt: 2000,
				OriginDeviceID:  "dev-z",
				Clip: &syncproto.ClipItemPayload{
					ID:           idConflictAlive,
					ContentHash:  model.HashText("origin-z-alive"),
					PrimaryType:  model.TypeText,
					PlainText:    "origin-z-alive",
					CharCount:    14,
					ByteSize:     14,
					PreviewMeta:  "{}",
					LastCopiedAt: 2000,
					CreatedAt:    2000,
					CopyCount:    1,
					Formats:      []syncproto.FormatPayload{{UTIType: "public.utf8-plain-text", ByteSize: 14, InlineData: []byte("origin-z-alive")}},
				},
			},
			{
				ServerSeq:       2,
				EntityType:      syncproto.EntityTypeClipItem,
				EntityID:        idConflictTomb,
				ClientUpdatedAt: 2000,
				OriginDeviceID:  "dev-z",
				Clip: &syncproto.ClipItemPayload{
					ID:           idConflictTomb,
					ContentHash:  model.HashText("origin-z-tomb"),
					PrimaryType:  model.TypeText,
					PlainText:    "origin-z-tomb",
					CharCount:    13,
					ByteSize:     13,
					PreviewMeta:  "{}",
					LastCopiedAt: 2000,
					CreatedAt:    2000,
					CopyCount:    1,
					Formats:      []syncproto.FormatPayload{{UTIType: "public.utf8-plain-text", ByteSize: 13, InlineData: []byte("origin-z-tomb")}},
				},
			},
			{
				ServerSeq:       3,
				EntityType:      syncproto.EntityTypeCollection,
				EntityID:        colConflict,
				ClientUpdatedAt: 2000,
				OriginDeviceID:  "dev-z",
				Col: &syncproto.CollectionPayload{
					ID:        colConflict,
					Name:      "Z初始名",
					Icon:      "folder",
					SortOrder: 1,
					CreatedAt: 2000,
				},
			},
		},
	}); err != nil {
		t.Fatalf("seed from dev-z ApplyRemoteBatch() error = %v", err)
	}

	// 本机 "dev-a" 在 t=5000 调用 SetPinned / RenameCollection 修改（此时底层原设备仍为 "dev-z"，sync_outbox 待推）
	if err := st.SetPinned(ctx, idConflictAlive, true, 5000); err != nil {
		t.Fatalf("SetPinned(idConflictAlive) error = %v", err)
	}
	if err := st.SetPinned(ctx, idConflictTomb, true, 5000); err != nil {
		t.Fatalf("SetPinned(idConflictTomb) error = %v", err)
	}
	if err := st.RenameCollection(ctx, colConflict, "A本地改名", 5000); err != nil {
		t.Fatalf("RenameCollection(colConflict) error = %v", err)
	}
	if cnt, _ := st.CountOutbox(ctx); cnt != 3 {
		t.Fatalf("expected 3 outbox entries before conflict resolution, got %d", cnt)
	}

	delAt5000 := int64(5000)
	if _, err := st.ApplyRemoteBatch(ctx, store.RemoteBatchInput{
		LocalDeviceID: "dev-a",
		VaultEpoch:    1,
		NowMs:         5100,
		Entities: []store.RemoteDecodedEntity{
			{
				ServerSeq:       10,
				EntityType:      syncproto.EntityTypeClipItem,
				EntityID:        idConflictAlive,
				ClientUpdatedAt: 5000,
				OriginDeviceID:  "dev-m",
				Clip: &syncproto.ClipItemPayload{
					ID:           idConflictAlive,
					ContentHash:  model.HashText("edited-by-dev-m"),
					PrimaryType:  model.TypeText,
					PlainText:    "edited-by-dev-m",
					CharCount:    15,
					ByteSize:     15,
					PreviewMeta:  "{}",
					IsPinned:     false,
					LastCopiedAt: 2000,
					CreatedAt:    2000,
					CopyCount:    1,
					Formats:      []syncproto.FormatPayload{{UTIType: "public.utf8-plain-text", ByteSize: 15, InlineData: []byte("edited-by-dev-m")}},
				},
			},
			{
				ServerSeq:       11,
				EntityType:      syncproto.EntityTypeClipItem,
				EntityID:        idConflictTomb,
				ClientUpdatedAt: 5000,
				DeletedAt:       &delAt5000,
				OriginDeviceID:  "dev-m",
			},
			{
				ServerSeq:       12,
				EntityType:      syncproto.EntityTypeCollection,
				EntityID:        colConflict,
				ClientUpdatedAt: 5000,
				OriginDeviceID:  "dev-m",
				Col: &syncproto.CollectionPayload{
					ID:        colConflict,
					Name:      "M胜出改名",
					Icon:      "folder",
					SortOrder: 1,
					CreatedAt: 2000,
				},
			},
		},
	}); err != nil {
		t.Fatalf("ApplyRemoteBatch(dev-m conflicts at t=5000) error = %v", err)
	}

	if cnt, _ := st.CountOutbox(ctx); cnt != 0 {
		t.Fatalf("expected sync_outbox cleared after dev-m beat dev-a at t=5000, got count=%d (%+v)", cnt, dumpOutbox(t, rawDB))
	}
	gotAlive, _, err := st.GetItemByID(ctx, idConflictAlive)
	if err != nil || gotAlive.PlainText != "edited-by-dev-m" || gotAlive.IsPinned {
		t.Fatalf("expected idConflictAlive overwritten by dev-m, got detail=%+v err=%v", gotAlive, err)
	}
	if _, _, err := st.GetItemByID(ctx, idConflictTomb); err == nil {
		t.Fatalf("expected idConflictTomb soft-deleted by dev-m tombstone")
	}
	colsAfterConflict, err := st.ListCollections(ctx)
	if err != nil || len(colsAfterConflict) != 1 || colsAfterConflict[0].Name != "M胜出改名" {
		t.Fatalf("expected colConflict overwritten by dev-m, got %+v err=%v", colsAfterConflict, err)
	}

	// 验证退登期间本地软删收藏夹（updated_at=5500，无 Outbox）后重绑拉取远端存活状态 (ClientUpdatedAt=5000 < 5500) 可恢复收敛
	if err := st.ClearSyncBinding(ctx); err != nil {
		t.Fatalf("ClearSyncBinding(before local col delete) error = %v", err)
	}
	if err := st.DeleteCollection(ctx, colConflict, 5500); err != nil {
		t.Fatalf("DeleteCollection(while logged out) error = %v", err)
	}
	if err := st.BindSyncAccount(ctx, "https://s1.example.com", "u1", "alice", "dev-a", 1, 5600); err != nil {
		t.Fatalf("BindSyncAccount(after local col delete) error = %v", err)
	}
	for _, r := range dumpOutbox(t, rawDB) {
		_ = st.AckOutboxItem(ctx, r.seq, r.entityType, r.entityID)
	}
	if _, err := st.ApplyRemoteBatch(ctx, store.RemoteBatchInput{
		LocalDeviceID: "dev-a",
		VaultEpoch:    1,
		NowMs:         5700,
		Entities: []store.RemoteDecodedEntity{
			{
				ServerSeq:       13,
				EntityType:      syncproto.EntityTypeCollection,
				EntityID:        colConflict,
				ClientUpdatedAt: 5000,
				OriginDeviceID:  "dev-m",
				Col: &syncproto.CollectionPayload{
					ID:        colConflict,
					Name:      "M胜出改名",
					Icon:      "folder",
					SortOrder: 1,
					CreatedAt: 2000,
				},
			},
			{
				ServerSeq:       14,
				EntityType:      syncproto.EntityTypeCollectionItem,
				EntityID:        syncproto.MakeCollectionItemEntityID(colConflict, idConflictAlive),
				ClientUpdatedAt: 5000,
				OriginDeviceID:  "dev-m",
				Link: &syncproto.CollectionItemPayload{
					CollectionID: colConflict,
					ItemID:       idConflictAlive,
					AddedAt:      5000,
				},
			},
		},
	}); err != nil {
		t.Fatalf("ApplyRemoteBatch(restore logged-out deleted collection) error = %v", err)
	}
	colsRestored, err := st.ListCollections(ctx)
	if err != nil || len(colsRestored) != 1 || colsRestored[0].ID != colConflict || colsRestored[0].ItemCount != 1 {
		t.Fatalf("expected colConflict restored with ItemCount=1, got %+v err=%v", colsRestored, err)
	}

	// 2. 验证本地 RunRetentionAndPurge 自动淘汰软删后（updated_at=9000 且无 Outbox）：
	// (a) 步骤 B 可直接被 ClientUpdatedAt < 9000 的远端记录恢复；
	// (b) 步骤 A + 步骤 B（winnerID == remoteClip.ID 且 remoteEnhanced == false）绝不发生双杀！
	const (
		idEvictedStepB  = "01900000-0000-7000-8000-000000000301"
		idEvictedWinner = "01900000-0000-7000-8000-000000000302"
		idLocalLoser    = "01900000-0000-7000-8000-000000000303"
		idKeepNewest    = "01900000-0000-7000-8000-000000000399"
	)
	for _, tc := range []struct {
		id   string
		text string
		ts   int64
	}{
		{idEvictedStepB, "evicted-step-b", 3000},
		{idEvictedWinner, "evicted-step-ab-same", 3100},
		{idKeepNewest, "keep-newest-anchor", 6000},
	} {
		if _, _, err := st.UpsertClipItem(ctx, store.UpsertRecord{
			ID:          tc.id,
			ContentHash: model.HashText(tc.text),
			PrimaryType: model.TypeText,
			PlainText:   tc.text,
			CharCount:   len(tc.text),
			ByteSize:    int64(len(tc.text)),
			PreviewMeta: "{}",
			DeviceID:    "dev-a",
			NowMs:       tc.ts,
			Formats:     []store.FormatRecord{{UTIType: "public.utf8-plain-text", ByteSize: int64(len(tc.text)), InlineData: []byte(tc.text)}},
		}); err != nil {
			t.Fatalf("UpsertClipItem(%s) error = %v", tc.id, err)
		}
	}
	for _, r := range dumpOutbox(t, rawDB) {
		_ = st.AckOutboxItem(ctx, r.seq, r.entityType, r.entityID)
	}

	// 在 nowMs = 9000 执行本地保留条数淘汰 (maxItems=1)，使 idEvictedStepB 与 idEvictedWinner 变为 deleted_at=9000, updated_at=9000（无 Outbox）
	if _, err := st.RunRetentionAndPurge(ctx, 0, 1, 7*24*3600*1000, 9000); err != nil {
		t.Fatalf("RunRetentionAndPurge() error = %v", err)
	}
	if _, _, err := st.GetItemByID(ctx, idEvictedStepB); err == nil {
		t.Fatalf("expected idEvictedStepB evicted locally")
	}
	if _, _, err := st.GetItemByID(ctx, idEvictedWinner); err == nil {
		t.Fatalf("expected idEvictedWinner evicted locally")
	}

	// 本地重新复制 "evicted-step-ab-same" 生成新的存活行 idLocalLoser (> idEvictedWinner，未置顶)
	if _, _, err := st.UpsertClipItem(ctx, store.UpsertRecord{
		ID:          idLocalLoser,
		ContentHash: model.HashText("evicted-step-ab-same"),
		PrimaryType: model.TypeText,
		PlainText:   "evicted-step-ab-same",
		CharCount:   20,
		ByteSize:    20,
		PreviewMeta: "{}",
		DeviceID:    "dev-a",
		NowMs:       9100,
		Formats:     []store.FormatRecord{{UTIType: "public.utf8-plain-text", ByteSize: 20, InlineData: []byte("evicted-step-ab-same")}},
	}); err != nil {
		t.Fatalf("UpsertClipItem(idLocalLoser) error = %v", err)
	}
	for _, r := range dumpOutbox(t, rawDB) {
		_ = st.AckOutboxItem(ctx, r.seq, r.entityType, r.entityID)
	}

	// 远端发来 ClientUpdatedAt < 9000 的 idEvictedStepB (4000) 与 idEvictedWinner (9200 copied, ClientUpdatedAt=4100 < 9000, 未置顶)
	if _, err := st.ApplyRemoteBatch(ctx, store.RemoteBatchInput{
		LocalDeviceID: "dev-a",
		VaultEpoch:    1,
		NowMs:         9500,
		Entities: []store.RemoteDecodedEntity{
			{
				ServerSeq:       20,
				EntityType:      syncproto.EntityTypeClipItem,
				EntityID:        idEvictedStepB,
				ClientUpdatedAt: 4000,
				OriginDeviceID:  "dev-b",
				Clip: &syncproto.ClipItemPayload{
					ID:           idEvictedStepB,
					ContentHash:  model.HashText("evicted-step-b"),
					PrimaryType:  model.TypeText,
					PlainText:    "evicted-step-b",
					CharCount:    14,
					ByteSize:     14,
					PreviewMeta:  "{}",
					IsPinned:     true,
					LastCopiedAt: 3000,
					CreatedAt:    3000,
					CopyCount:    1,
					Formats:      []syncproto.FormatPayload{{UTIType: "public.utf8-plain-text", ByteSize: 14, InlineData: []byte("evicted-step-b")}},
				},
			},
			{
				ServerSeq:       21,
				EntityType:      syncproto.EntityTypeClipItem,
				EntityID:        idEvictedWinner,
				ClientUpdatedAt: 4100,
				OriginDeviceID:  "dev-b",
				Clip: &syncproto.ClipItemPayload{
					ID:           idEvictedWinner,
					ContentHash:  model.HashText("evicted-step-ab-same"),
					PrimaryType:  model.TypeText,
					PlainText:    "evicted-step-ab-same",
					CharCount:    20,
					ByteSize:     20,
					PreviewMeta:  "{}",
					IsPinned:     false,
					LastCopiedAt: 9200,
					CreatedAt:    3100,
					CopyCount:    2,
					Formats:      []syncproto.FormatPayload{{UTIType: "public.utf8-plain-text", ByteSize: 20, InlineData: []byte("evicted-step-ab-same")}},
				},
			},
		},
	}); err != nil {
		t.Fatalf("ApplyRemoteBatch(revive retention-evicted items) error = %v", err)
	}

	if d, _, err := st.GetItemByID(ctx, idEvictedStepB); err != nil || !d.IsPinned {
		t.Fatalf("expected idEvictedStepB revived via Step B when no outbox exists, got d=%+v err=%v", d, err)
	}
	if d, _, err := st.GetItemByID(ctx, idEvictedWinner); err != nil {
		t.Fatalf("expected idEvictedWinner revived via Step A+B without double-kill, got d=%+v err=%v", d, err)
	}
	if _, _, err := st.GetItemByID(ctx, idLocalLoser); err == nil {
		t.Fatalf("expected idLocalLoser soft-deleted as loser in Step A")
	}

	// 3. 验证 winnerID == remoteClip.ID 且因本地旧记录置顶触发 remoteEnhanced == true、但远端拥有更新 LastCopiedAt (12000) 时：
	// 本机 MaxLocalDeviceCopiedAt("dev-a") 不被远端 12000 污染
	const (
		idRemoteWinEnhanced = "01900000-0000-7000-8000-000000000401"
		idLocalLosePinned   = "01900000-0000-7000-8000-000000000402"
	)
	if _, _, err := st.UpsertClipItem(ctx, store.UpsertRecord{
		ID:          idLocalLosePinned,
		ContentHash: model.HashText("remote-enhanced-relay-check"),
		PrimaryType: model.TypeText,
		PlainText:   "remote-enhanced-relay-check",
		CharCount:   27,
		ByteSize:    27,
		PreviewMeta: "{}",
		DeviceID:    "dev-a",
		NowMs:       7000,
		Formats:     []store.FormatRecord{{UTIType: "public.utf8-plain-text", ByteSize: 27, InlineData: []byte("remote-enhanced-relay-check")}},
	}); err != nil {
		t.Fatalf("UpsertClipItem(idLocalLosePinned) error = %v", err)
	}
	if err := st.SetPinned(ctx, idLocalLosePinned, true, 7100); err != nil {
		t.Fatalf("SetPinned(idLocalLosePinned) error = %v", err)
	}

	resEnhanced, err := st.ApplyRemoteBatch(ctx, store.RemoteBatchInput{
		LocalDeviceID: "dev-a",
		VaultEpoch:    1,
		NowMs:         12100,
		Entities: []store.RemoteDecodedEntity{
			{
				ServerSeq:       30,
				EntityType:      syncproto.EntityTypeClipItem,
				EntityID:        idRemoteWinEnhanced,
				ClientUpdatedAt: 12000,
				OriginDeviceID:  "dev-b",
				Clip: &syncproto.ClipItemPayload{
					ID:           idRemoteWinEnhanced,
					ContentHash:  model.HashText("remote-enhanced-relay-check"),
					PrimaryType:  model.TypeText,
					PlainText:    "remote-enhanced-relay-check",
					CharCount:    27,
					ByteSize:     27,
					PreviewMeta:  "{}",
					IsPinned:     false,
					LastCopiedAt: 12000,
					CreatedAt:    12000,
					CopyCount:    1,
					Formats:      []syncproto.FormatPayload{{UTIType: "public.utf8-plain-text", ByteSize: 27, InlineData: []byte("remote-enhanced-relay-check")}},
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("ApplyRemoteBatch(idRemoteWinEnhanced) error = %v", err)
	}
	maxDevA, err := st.MaxLocalDeviceCopiedAt(ctx, "dev-a")
	if err != nil || maxDevA >= 12000 {
		t.Fatalf("expected MaxLocalDeviceCopiedAt('dev-a') < 12000 (got %d, err=%v), should stay at local 6000", maxDevA, err)
	}
	if resEnhanced.LatestRelay == nil || resEnhanced.LatestRelay.RemoteCopiedAt != 12000 {
		t.Fatalf("expected LatestRelay RemoteCopiedAt=12000, got %+v", resEnhanced.LatestRelay)
	}

	// 4. 验证 ClearSyncBinding 始终以当前非空 Bound* 刷新 LastBound*
	if _, err := rawDB.Exec(`SELECT 1`); err != nil {
		t.Fatalf("rawDB check error = %v", err)
	}
	if err := st.BindSyncAccount(ctx, "https://s2.example.com", "u1", "alice-v2", "dev-a", 1, 13000); err != nil {
		t.Fatalf("BindSyncAccount(alice-v2) error = %v", err)
	}
	if err := st.ClearSyncBinding(ctx); err != nil {
		t.Fatalf("ClearSyncBinding() error = %v", err)
	}
	bFinal, err := st.GetSyncBinding(ctx)
	if err != nil {
		t.Fatalf("GetSyncBinding() error = %v", err)
	}
	if bFinal.LastBoundServerURL != "https://s2.example.com" || bFinal.LastBoundUsername != "alice-v2" {
		t.Fatalf("expected ClearSyncBinding to refresh LastBound* to latest Bound*, got %+v", bFinal)
	}
}

func TestApplyRemoteBatch_UpfrontLWW_SnapshotCollisionWinnerEnqueue_AndLinkTombstoneGuard(t *testing.T) {
	ctx := context.Background()
	st, rawDB := newSyncTestStore(t)

	if err := st.BindSyncAccount(ctx, "https://s1.example.com", "u1", "alice", "dev-a", 1, 1000); err != nil {
		t.Fatalf("BindSyncAccount() error = %v", err)
	}

	// 1. 验证前置同 ID LWW 门控（在步骤 A 跨 ID 碰撞之前执行）：
	// 场景 1a：本地 idB 已编辑为更新文本 (t=9000, 在 Outbox 中)，远端发来陈旧 idB (t=5000) 且其旧哈希撞上本地存活 idA ("shared-base")：
	// 绝不可进入步骤 A 软删本地新编辑的 idB！
	// 场景 1b：对称地，本地 idC (idC < idD) 已编辑为更新文本 (t=9000, 在 Outbox 中)，远端发来陈旧 idC (t=5000) 撞上本地存活 idD ("shared-two")：
	// 绝不可进入步骤 A 软删 idD 或覆盖 idC！
	// 场景 1c：已同步存活无 Outbox 的 idSynced (updated_at=8000) 收到陈旧远端 idSynced (t=5000)，不得发生内容回退！
	const (
		idA      = "01900000-0000-7000-8000-000000000501"
		idB      = "01900000-0000-7000-8000-000000000502"
		idC      = "01900000-0000-7000-8000-000000000503"
		idD      = "01900000-0000-7000-8000-000000000504"
		idSynced = "01900000-0000-7000-8000-000000000505"
	)
	for _, tc := range []struct {
		id   string
		text string
		ts   int64
	}{
		{idA, "shared-base", 2000},
		{idB, "init-b", 2100},
		{idC, "init-c", 2200},
		{idD, "shared-two", 2300},
		{idSynced, "synced-v2-latest", 8000},
	} {
		if _, _, err := st.UpsertClipItem(ctx, store.UpsertRecord{
			ID:          tc.id,
			ContentHash: model.HashText(tc.text),
			PrimaryType: model.TypeText,
			PlainText:   tc.text,
			CharCount:   len(tc.text),
			ByteSize:    int64(len(tc.text)),
			PreviewMeta: "{}",
			DeviceID:    "dev-a",
			NowMs:       tc.ts,
			Formats:     []store.FormatRecord{{UTIType: "public.utf8-plain-text", ByteSize: int64(len(tc.text)), InlineData: []byte(tc.text)}},
		}); err != nil {
			t.Fatalf("UpsertClipItem(%s) error = %v", tc.id, err)
		}
	}
	for _, r := range dumpOutbox(t, rawDB) {
		_ = st.AckOutboxItem(ctx, r.seq, r.entityType, r.entityID)
	}

	if _, err := st.UpdateItemText(ctx, idB, "newest-edit-on-b", model.HashText("newest-edit-on-b"), model.TypeText, "{}", store.FormatRecord{
		UTIType: "public.utf8-plain-text", ByteSize: 16, InlineData: []byte("newest-edit-on-b"),
	}, 9000); err != nil {
		t.Fatalf("UpdateItemText(idB) error = %v", err)
	}
	if _, err := st.UpdateItemText(ctx, idC, "newest-edit-on-c", model.HashText("newest-edit-on-c"), model.TypeText, "{}", store.FormatRecord{
		UTIType: "public.utf8-plain-text", ByteSize: 16, InlineData: []byte("newest-edit-on-c"),
	}, 9000); err != nil {
		t.Fatalf("UpdateItemText(idC) error = %v", err)
	}

	if _, err := st.ApplyRemoteBatch(ctx, store.RemoteBatchInput{
		LocalDeviceID: "dev-a",
		VaultEpoch:    1,
		NowMs:         9500,
		Entities: []store.RemoteDecodedEntity{
			{
				ServerSeq:       1,
				EntityType:      syncproto.EntityTypeClipItem,
				EntityID:        idB,
				ClientUpdatedAt: 5000,
				OriginDeviceID:  "dev-b",
				Clip: &syncproto.ClipItemPayload{
					ID:           idB,
					ContentHash:  model.HashText("shared-base"),
					PrimaryType:  model.TypeText,
					PlainText:    "shared-base",
					CharCount:    11,
					ByteSize:     11,
					PreviewMeta:  "{}",
					LastCopiedAt: 5000,
					CreatedAt:    2100,
					CopyCount:    1,
					Formats:      []syncproto.FormatPayload{{UTIType: "public.utf8-plain-text", ByteSize: 11, InlineData: []byte("shared-base")}},
				},
			},
			{
				ServerSeq:       2,
				EntityType:      syncproto.EntityTypeClipItem,
				EntityID:        idC,
				ClientUpdatedAt: 5000,
				OriginDeviceID:  "dev-b",
				Clip: &syncproto.ClipItemPayload{
					ID:           idC,
					ContentHash:  model.HashText("shared-two"),
					PrimaryType:  model.TypeText,
					PlainText:    "shared-two",
					CharCount:    10,
					ByteSize:     10,
					PreviewMeta:  "{}",
					LastCopiedAt: 5000,
					CreatedAt:    2200,
					CopyCount:    1,
					Formats:      []syncproto.FormatPayload{{UTIType: "public.utf8-plain-text", ByteSize: 10, InlineData: []byte("shared-two")}},
				},
			},
			{
				ServerSeq:       3,
				EntityType:      syncproto.EntityTypeClipItem,
				EntityID:        idSynced,
				ClientUpdatedAt: 5000,
				OriginDeviceID:  "dev-b",
				Clip: &syncproto.ClipItemPayload{
					ID:           idSynced,
					ContentHash:  model.HashText("stale-v1"),
					PrimaryType:  model.TypeText,
					PlainText:    "stale-v1",
					CharCount:    8,
					ByteSize:     8,
					PreviewMeta:  "{}",
					LastCopiedAt: 5000,
					CreatedAt:    5000,
					CopyCount:    1,
					Formats:      []syncproto.FormatPayload{{UTIType: "public.utf8-plain-text", ByteSize: 8, InlineData: []byte("stale-v1")}},
				},
			},
		},
	}); err != nil {
		t.Fatalf("ApplyRemoteBatch(stale collisions & regression check) error = %v", err)
	}

	if dB, _, err := st.GetItemByID(ctx, idB); err != nil || dB.PlainText != "newest-edit-on-b" {
		t.Fatalf("expected idB local edit preserved against stale colliding remote payload, got dB=%+v err=%v", dB, err)
	}
	if dC, _, err := st.GetItemByID(ctx, idC); err != nil || dC.PlainText != "newest-edit-on-c" {
		t.Fatalf("expected idC local edit preserved against stale colliding remote payload, got dC=%+v err=%v", dC, err)
	}
	if dD, _, err := st.GetItemByID(ctx, idD); err != nil || dD.PlainText != "shared-two" {
		t.Fatalf("expected idD untouched when stale idC was rejected up front, got dD=%+v err=%v", dD, err)
	}
	if dSync, _, err := st.GetItemByID(ctx, idSynced); err != nil || dSync.PlainText != "synced-v2-latest" {
		t.Fatalf("expected alive synced idSynced not regressed by older remote payload, got dSync=%+v err=%v", dSync, err)
	}

	// 2. 验证 resetRequired 全量快照对账下：步骤 A (otherID < remoteID) 且 attrChanged == false 时，
	// 胜出方 otherID 仍无条件入队 sync_outbox，从而在 FinalizeSnapshotReconciliation 中存活且可上推覆盖云端
	stSnap, _ := newSyncTestStore(t)
	if err := stSnap.BindSyncAccount(ctx, "https://s1.example.com", "u1", "alice", "dev-a", 1, 500); err != nil {
		t.Fatalf("stSnap.BindSyncAccount() error = %v", err)
	}
	const (
		snapOtherWinner = "01900000-0000-7000-8000-000000000601"
		snapRemoteLoser = "01900000-0000-7000-8000-000000000602"
	)
	if _, _, err := stSnap.UpsertClipItem(ctx, store.UpsertRecord{
		ID:          snapOtherWinner,
		ContentHash: model.HashText("recreated-60d-same"),
		PrimaryType: model.TypeText,
		PlainText:   "recreated-60d-same",
		CharCount:   18,
		ByteSize:    18,
		PreviewMeta: "{}",
		DeviceID:    "dev-a",
		NowMs:       1500, // created_at = 1500 < prevLastSyncAt = 3000
		Formats:     []store.FormatRecord{{UTIType: "public.utf8-plain-text", ByteSize: 18, InlineData: []byte("recreated-60d-same")}},
	}); err != nil {
		t.Fatalf("stSnap.UpsertClipItem() error = %v", err)
	}
	snapInitCands, _ := stSnap.ListOutboxCandidates(ctx, 100, 1600)
	for _, c := range snapInitCands {
		_ = stSnap.AckOutboxItem(ctx, c.Seq, c.EntityType, c.EntityID)
	}
	_ = stSnap.SetSyncCursor(ctx, 10, 3000, true)

	// 远端快照中仅有新设备重建的同内容记录 snapRemoteLoser（未置顶、copyCount=1、LastCopiedAt=1400 <= 1500，故 attrChanged == false）
	if _, err := stSnap.ApplyRemoteBatch(ctx, store.RemoteBatchInput{
		LocalDeviceID: "dev-a",
		VaultEpoch:    1,
		NowMs:         4000,
		Entities: []store.RemoteDecodedEntity{
			{
				ServerSeq:       50,
				EntityType:      syncproto.EntityTypeClipItem,
				EntityID:        snapRemoteLoser,
				ClientUpdatedAt: 1400,
				OriginDeviceID:  "dev-b",
				Clip: &syncproto.ClipItemPayload{
					ID:           snapRemoteLoser,
					ContentHash:  model.HashText("recreated-60d-same"),
					PrimaryType:  model.TypeText,
					PlainText:    "recreated-60d-same",
					CharCount:    18,
					ByteSize:     18,
					PreviewMeta:  "{}",
					IsPinned:     false,
					LastCopiedAt: 1400,
					CreatedAt:    1400,
					CopyCount:    1,
					Formats:      []syncproto.FormatPayload{{UTIType: "public.utf8-plain-text", ByteSize: 18, InlineData: []byte("recreated-60d-same")}},
				},
			},
		},
	}); err != nil {
		t.Fatalf("stSnap.ApplyRemoteBatch() error = %v", err)
	}
	if _, err := stSnap.FinalizeSnapshotReconciliation(
		ctx,
		3000,
		map[string]struct{}{snapRemoteLoser: {}},
		map[string]struct{}{},
		map[string]struct{}{},
		4100,
	); err != nil {
		t.Fatalf("stSnap.FinalizeSnapshotReconciliation() error = %v", err)
	}
	if _, _, err := stSnap.GetItemByID(ctx, snapOtherWinner); err != nil {
		t.Fatalf("expected snapOtherWinner to survive FinalizeSnapshotReconciliation via outboxSet, got err=%v", err)
	}
	snapOut, err := stSnap.ListOutboxCandidates(ctx, 100, 4200)
	if err != nil {
		t.Fatalf("stSnap.ListOutboxCandidates() error = %v", err)
	}
	var sawWinnerAlive, sawLoserTomb bool
	for _, c := range snapOut {
		if c.EntityID == snapOtherWinner && c.DeletedAt == nil && c.ClipPayload != nil {
			sawWinnerAlive = true
		}
		if c.EntityID == snapRemoteLoser && c.DeletedAt != nil {
			sawLoserTomb = true
		}
	}
	if !sawWinnerAlive || !sawLoserTomb {
		t.Fatalf("expected both snapOtherWinner (alive) and snapRemoteLoser (tombstone) queued in outbox, got %+v", snapOut)
	}

	// 3. 验证 sync_collection_links 墓碑保护与合并重定向 LWW：
	// (a) 已同步关联墓碑 (deleted_at=6000, 无 Outbox) 不会被陈旧存活 CollectionItem (t=2000) 复活；
	// (b) 存活胜出方 idWin 已在 t=8000 解绑收藏夹 colLWW 时，陈旧败出方关联 (colLWW, idLose, t=3000) 不会复活 (colLWW, idWin)！
	stLink, rawLinkDB := newSyncTestStore(t)
	if err := stLink.BindSyncAccount(ctx, "https://s1.example.com", "u1", "alice", "dev-a", 1, 500); err != nil {
		t.Fatalf("stLink.BindSyncAccount() error = %v", err)
	}
	const (
		colLWW = "col-link-lww"
		idWin  = "01900000-0000-7000-8000-000000000701"
		idLose = "01900000-0000-7000-8000-000000000702"
	)
	if _, err := stLink.CreateCollection(ctx, colLWW, "LWW收藏夹", "folder", 1000); err != nil {
		t.Fatalf("stLink.CreateCollection() error = %v", err)
	}
	if _, _, err := stLink.UpsertClipItem(ctx, store.UpsertRecord{
		ID:          idWin,
		ContentHash: model.HashText("merge-link-guard"),
		PrimaryType: model.TypeText,
		PlainText:   "merge-link-guard",
		CharCount:   16,
		ByteSize:    16,
		PreviewMeta: "{}",
		DeviceID:    "dev-a",
		NowMs:       1100,
		Formats:     []store.FormatRecord{{UTIType: "public.utf8-plain-text", ByteSize: 16, InlineData: []byte("merge-link-guard")}},
	}); err != nil {
		t.Fatalf("stLink.UpsertClipItem(idWin) error = %v", err)
	}
	if err := stLink.SetItemCollections(ctx, idWin, []string{colLWW}, 2000); err != nil {
		t.Fatalf("stLink.SetItemCollections(add) error = %v", err)
	}
	// 在 t=8000 解绑 (colLWW, idWin) 并模拟已推送确认（无 Outbox）
	if err := stLink.SetItemCollections(ctx, idWin, nil, 8000); err != nil {
		t.Fatalf("stLink.SetItemCollections(remove) error = %v", err)
	}
	for _, r := range dumpOutbox(t, rawLinkDB) {
		_ = stLink.AckOutboxItem(ctx, r.seq, r.entityType, r.entityID)
	}

	// (a) 陈旧直接关联 (colLWW, idWin, ClientUpdatedAt=2000 < 8000) 不得复活已同步墓碑
	if _, err := stLink.ApplyRemoteBatch(ctx, store.RemoteBatchInput{
		LocalDeviceID: "dev-a",
		VaultEpoch:    1,
		NowMs:         8500,
		Entities: []store.RemoteDecodedEntity{
			{
				ServerSeq:       1,
				EntityType:      syncproto.EntityTypeCollectionItem,
				EntityID:        syncproto.MakeCollectionItemEntityID(colLWW, idWin),
				ClientUpdatedAt: 2000,
				OriginDeviceID:  "dev-b",
				Link: &syncproto.CollectionItemPayload{
					CollectionID: colLWW,
					ItemID:       idWin,
					AddedAt:      2000,
				},
			},
		},
	}); err != nil {
		t.Fatalf("stLink.ApplyRemoteBatch(stale direct link) error = %v", err)
	}
	dWin1, _, err := stLink.GetItemByID(ctx, idWin)
	if err != nil || len(dWin1.CollectionIDs) != 0 {
		t.Fatalf("expected stale direct CollectionItem NOT to resurrect tombstone (t=8000), got %+v err=%v", dWin1, err)
	}

	// (b) 合并产生败出方墓碑 idLose -> idWin 后，收到陈旧败出方关联 (colLWW, idLose, ClientUpdatedAt=3000 < 8000)：
	// 仅对 (colLWW, idLose) 落墓碑，绝不复活 (colLWW, idWin)！
	if _, err := stLink.ApplyRemoteBatch(ctx, store.RemoteBatchInput{
		LocalDeviceID: "dev-a",
		VaultEpoch:    1,
		NowMs:         9000,
		Entities: []store.RemoteDecodedEntity{
			{
				ServerSeq:       2,
				EntityType:      syncproto.EntityTypeClipItem,
				EntityID:        idLose,
				ClientUpdatedAt: 2500,
				OriginDeviceID:  "dev-b",
				Clip: &syncproto.ClipItemPayload{
					ID:           idLose,
					ContentHash:  model.HashText("merge-link-guard"),
					PrimaryType:  model.TypeText,
					PlainText:    "merge-link-guard",
					CharCount:    16,
					ByteSize:     16,
					PreviewMeta:  "{}",
					LastCopiedAt: 2500,
					CreatedAt:    2500,
					CopyCount:    1,
					Formats:      []syncproto.FormatPayload{{UTIType: "public.utf8-plain-text", ByteSize: 16, InlineData: []byte("merge-link-guard")}},
				},
			},
			{
				ServerSeq:       3,
				EntityType:      syncproto.EntityTypeCollectionItem,
				EntityID:        syncproto.MakeCollectionItemEntityID(colLWW, idLose),
				ClientUpdatedAt: 3000,
				OriginDeviceID:  "dev-b",
				Link: &syncproto.CollectionItemPayload{
					CollectionID: colLWW,
					ItemID:       idLose,
					AddedAt:      3000,
				},
			},
		},
	}); err != nil {
		t.Fatalf("stLink.ApplyRemoteBatch(loser + stale loser link) error = %v", err)
	}
	dWin2, _, err := stLink.GetItemByID(ctx, idWin)
	if err != nil || len(dWin2.CollectionIDs) != 0 {
		t.Fatalf("expected stale loser link (t=3000) NOT to resurrect unlinked winner (t=8000), got %+v err=%v", dWin2, err)
	}

	// 清空 Outbox 后再次重放陈旧败出方关联 (colLWW, idLose, t=3000)：因 (colLWW, idLose) 已有更新墓碑，前置 LWW 直接拦截，零 Outbox 产生
	for _, r := range dumpOutbox(t, rawLinkDB) {
		_ = stLink.AckOutboxItem(ctx, r.seq, r.entityType, r.entityID)
	}
	if _, err := stLink.ApplyRemoteBatch(ctx, store.RemoteBatchInput{
		LocalDeviceID: "dev-a",
		VaultEpoch:    1,
		NowMs:         9500,
		Entities: []store.RemoteDecodedEntity{
			{
				ServerSeq:       4,
				EntityType:      syncproto.EntityTypeCollectionItem,
				EntityID:        syncproto.MakeCollectionItemEntityID(colLWW, idLose),
				ClientUpdatedAt: 3000,
				OriginDeviceID:  "dev-b",
				Link: &syncproto.CollectionItemPayload{
					CollectionID: colLWW,
					ItemID:       idLose,
					AddedAt:      3000,
				},
			},
		},
	}); err != nil {
		t.Fatalf("stLink.ApplyRemoteBatch(replay stale loser link) error = %v", err)
	}
	if cnt, _ := stLink.CountOutbox(ctx); cnt != 0 {
		t.Fatalf("expected stale loser link replay gated up front with 0 outbox items, got %d", cnt)
	}
}

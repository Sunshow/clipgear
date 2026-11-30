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

package store_test

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"clipgear/internal/store"
	"clipgear/pkg/model"
)

var _ store.Store = (*store.SQLiteStore)(nil)

func seedSearchItem(t *testing.T, st *store.SQLiteStore, id, text, appID, appName string, pType model.PrimaryType, ts int64) {
	t.Helper()
	_, _, err := st.UpsertClipItem(context.Background(), store.UpsertRecord{
		ID:            id,
		ContentHash:   model.HashText(fmt.Sprintf("%s-%d", text, ts)),
		PrimaryType:   pType,
		PlainText:     text,
		CharCount:     len([]rune(text)),
		ByteSize:      int64(len(text)),
		PreviewMeta:   "{}",
		SourceAppID:   appID,
		SourceAppName: appName,
		NowMs:         ts,
		Formats: []store.FormatRecord{
			{UTIType: "public.utf8-plain-text", ByteSize: int64(len(text)), InlineData: []byte(text)},
		},
	})
	if err != nil {
		t.Fatalf("seedSearchItem(%s) error = %v", id, err)
	}
}

func TestSearch_Trigram_ShortQuery_AndVacuumSafety(t *testing.T) {
	ctx := context.Background()
	st := newTestStore(t)

	idHole, _ := model.NewID()
	seedSearchItem(t, st, idHole, "temporary row to create seq gap", "app.tmp", "Tmp", model.TypeText, 1000)

	idCN, _ := model.NewID()
	seedSearchItem(t, st, idCN, "【Seller-Node2】Listing 定时同步超时 scheduleId: 549130", "com.google.antigravity", "Antigravity", model.TypeText, 2000)

	idCode, _ := model.NewID()
	seedSearchItem(t, st, idCode, "SafeJacksonAutoMappingRequestParameterResolver", "com.jetbrains.goland", "GoLand", model.TypeText, 3000)

	// 制造物理行删除后执行 VACUUM，验证显式 seq 令 FTS5 外部内容索引保持完好
	if err := st.SoftDeleteItem(ctx, idHole, 3500); err != nil {
		t.Fatalf("SoftDeleteItem() error = %v", err)
	}
	if _, err := st.RunRetentionAndPurge(ctx, 0, 0, 100, 4000); err != nil {
		t.Fatalf("RunRetentionAndPurge() error = %v", err)
	}
	if err := st.Vacuum(ctx); err != nil {
		t.Fatalf("Vacuum() error = %v", err)
	}

	// >= 3 字符中文词组命中 FTS5 trigram
	resCN, err := st.ListItems(ctx, model.ListQuery{Filter: model.FilterAll, Keyword: "同步超时", Limit: 50, IncludeTotal: true}, 0)
	if err != nil || len(resCN.Items) != 1 || resCN.Items[0].ID != idCN || resCN.TotalCount != 1 {
		t.Fatalf("CJK trigram search failed after VACUUM: %+v (err=%v)", resCN, err)
	}

	// >= 3 字符驼峰中间子串命中（大小写不敏感）
	resCode, err := st.ListItems(ctx, model.ListQuery{Filter: model.FilterAll, Keyword: "automapping", Limit: 50, IncludeTotal: true}, 0)
	if err != nil || len(resCode.Items) != 1 || resCode.Items[0].ID != idCode {
		t.Fatalf("camelCase trigram search failed: %+v (err=%v)", resCode, err)
	}

	// 1~2 字符短词：插入 5 条含 "定时" 的记录，以 Limit=3 测试 Limit+1 截断且返回 TotalCount=-1
	for i := 0; i < 5; i++ {
		idShort, _ := model.NewID()
		seedSearchItem(t, st, idShort, fmt.Sprintf("定时任务-%d", i), "app.cron", "Cron", model.TypeText, int64(5000+i))
	}
	resShort, err := st.ListItems(ctx, model.ListQuery{Filter: model.FilterAll, Keyword: "定时", Limit: 3, IncludeTotal: true}, 0)
	if err != nil {
		t.Fatalf("short search error = %v", err)
	}
	if len(resShort.Items) != 3 || !resShort.HasMore || resShort.TotalCount != -1 || resShort.NextCursor == "" {
		t.Fatalf("expected short search Limit=3 HasMore=true TotalCount=-1, got %+v", resShort)
	}
	// 短词命中总数未超过 Limit 时返回精确 TotalCount（共 1 条早期中文 + 5 条定时任务 = 6 条）
	resShortAll, err := st.ListItems(ctx, model.ListQuery{Filter: model.FilterAll, Keyword: "定时", Limit: 20, IncludeTotal: true}, 0)
	if err != nil || resShortAll.HasMore || resShortAll.TotalCount != 6 {
		t.Fatalf("expected short search Limit=20 HasMore=false TotalCount=6, got %+v (err=%v)", resShortAll, err)
	}
}

func TestRetentionExemption_RecentAppsFilter_AndBenchmarkPurge(t *testing.T) {
	ctx := context.Background()
	st := newTestStore(t)

	idPinned, _ := model.NewID()
	seedSearchItem(t, st, idPinned, "keep-pinned", "com.user.app", "UserApp", model.TypeText, 1000)
	_ = st.SetPinned(ctx, idPinned, true, 1000)

	idInCol, _ := model.NewID()
	seedSearchItem(t, st, idInCol, "keep-collection", model.AppBundleID, "ClipGear", model.TypeText, 1100)
	colID, _ := model.NewID()
	_, _ = st.CreateCollection(ctx, colID, "Protected", "folder", 1100)
	_ = st.SetItemCollections(ctx, idInCol, []string{colID}, 1100)

	idOld, _ := model.NewID()
	seedSearchItem(t, st, idOld, "evict-me", "com.user.app", "UserApp", model.TypeText, 1200)

	// 批量写入压测记录
	benchID, _ := model.NewID()
	err := st.BulkInsertBenchmarkItems(ctx, []store.UpsertRecord{{
		ID:            benchID,
		ContentHash:   model.HashText("bench-1"),
		PrimaryType:   model.TypeText,
		PlainText:     "bench-1",
		CharCount:     7,
		ByteSize:      7,
		PreviewMeta:   "{}",
		SourceAppID:   model.BenchmarkAppBundleID,
		SourceAppName: "Benchmark",
		NowMs:         9000,
		Formats:       []store.FormatRecord{{UTIType: "public.utf8-plain-text", ByteSize: 7, InlineData: []byte("bench-1")}},
	}})
	if err != nil {
		t.Fatalf("BulkInsertBenchmarkItems() error = %v", err)
	}

	// 验证最近来源应用自动排除自身 BundleID 与 BenchmarkAppBundleID
	apps, err := st.ListRecentSourceApps(ctx, 10)
	if err != nil || len(apps) != 1 || apps[0].BundleID != "com.user.app" {
		t.Fatalf("expected only com.user.app in recent source apps, got %+v (err=%v)", apps, err)
	}

	// 验证压测清理仅删除压测记录
	delBench, err := st.DeleteBenchmarkItems(ctx)
	if err != nil || delBench != 1 {
		t.Fatalf("expected 1 benchmark item deleted, got %d (err=%v)", delBench, err)
	}

	// 1) 执行按天数清理（retentionDays=1, maxItems=0）：验证置顶与收藏项豁免，普通旧记录被淘汰
	threeDaysMs := int64(3 * 24 * 3600 * 1000)
	if _, err := st.RunRetentionAndPurge(ctx, 1, 0, 7*24*3600*1000, 1200+threeDaysMs); err != nil {
		t.Fatalf("RunRetentionAndPurge(days) error = %v", err)
	}
	resAll, err := st.ListItems(ctx, model.ListQuery{Filter: model.FilterAll, Limit: 50, IncludeTotal: true}, 0)
	if err != nil || resAll.TotalCount != 2 {
		t.Fatalf("expected 2 protected items surviving, got %+v (err=%v)", resAll, err)
	}

	// 2) 执行按最大条数清理（maxItems=1）：新增 2 条未保护普通记录，验证仅保留最新 1 条未保护记录 + 2 条受保护记录 = 3 条
	idNew1, _ := model.NewID()
	seedSearchItem(t, st, idNew1, "unprotected-older", "com.user.app", "UserApp", model.TypeText, 20000)
	idNew2, _ := model.NewID()
	seedSearchItem(t, st, idNew2, "unprotected-newest", "com.user.app", "UserApp", model.TypeText, 21000)
	if _, err := st.RunRetentionAndPurge(ctx, 0, 1, 7*24*3600*1000, 22000); err != nil {
		t.Fatalf("RunRetentionAndPurge(maxItems) error = %v", err)
	}
	resAfterMax, err := st.ListItems(ctx, model.ListQuery{Filter: model.FilterAll, Limit: 50, IncludeTotal: true}, 0)
	if err != nil || resAfterMax.TotalCount != 3 {
		t.Fatalf("expected 3 items (2 protected + 1 newest unprotected), got %+v (err=%v)", resAfterMax, err)
	}
}

func TestSearch_Filters_CursorPagination_QuoteEscape_AndStats(t *testing.T) {
	ctx := context.Background()
	st := newTestStore(t)

	// 1. 多类型、同时间戳游标分页、超长摘要截断与引号转义检索
	longText := strings.Repeat("中", 305) + ` config="prod-cluster"`
	idText, _ := model.NewID()
	seedSearchItem(t, st, idText, longText, "com.apple.Terminal", "Terminal", model.TypeText, 1000)

	idRich, _ := model.NewID()
	seedSearchItem(t, st, idRich, "rich-content", "com.apple.Notes", "Notes", model.TypeRichText, 2000)
	_ = st.SetPinned(ctx, idRich, true, 2000)

	idLink, _ := model.NewID()
	seedSearchItem(t, st, idLink, "https://example.com", "com.apple.Safari", "SafariBrowser", model.TypeLink, 3000)

	idColor, _ := model.NewID()
	seedSearchItem(t, st, idColor, "#0A84FF", "com.figma.Desktop", "Figma", model.TypeColor, 3000)

	blobHash := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	idImg, _ := model.NewID()
	if _, _, err := st.UpsertClipItem(ctx, store.UpsertRecord{
		ID:            idImg,
		ContentHash:   model.HashImage([]byte("png-data")),
		PrimaryType:   model.TypeImage,
		ByteSize:      512,
		PreviewMeta:   `{"blobHash":"` + blobHash + `"}`,
		SourceAppID:   "com.apple.Preview",
		SourceAppName: "Preview",
		NowMs:         4000,
		Formats:       []store.FormatRecord{{UTIType: "public.png", ByteSize: 512, BlobHash: blobHash}},
	}); err != nil {
		t.Fatalf("seed image error = %v", err)
	}

	colID, _ := model.NewID()
	_, _ = st.CreateCollection(ctx, colID, "Links", "folder", 4100)
	_ = st.SetItemCollections(ctx, idLink, []string{colID}, 4100)

	// FilterText 同时包含 text 与 richtext
	resText, err := st.ListItems(ctx, model.ListQuery{Filter: model.FilterText, Limit: 10, IncludeTotal: true}, 0)
	if err != nil || resText.TotalCount != 2 || len(resText.Items) != 2 {
		t.Fatalf("expected 2 text/richtext items, got %+v (err=%v)", resText, err)
	}
	// 验证 305 字符文本摘要截断为 300 字符且 Truncated=true
	var textSummary *model.ClipItemSummary
	for i := range resText.Items {
		if resText.Items[i].ID == idText {
			textSummary = &resText.Items[i]
		}
	}
	if textSummary == nil || !textSummary.Truncated || utf8.RuneCountInString(textSummary.Snippet) != model.MaxSnippetRunes {
		t.Fatalf("expected truncated snippet of %d runes, got %+v", model.MaxSnippetRunes, textSummary)
	}

	// 带双引号词组 + 多词 AND 命中 FTS5 trigram
	resQuote, err := st.ListItems(ctx, model.ListQuery{Filter: model.FilterAll, Keyword: `"prod-cluster" Terminal`, Limit: 10, IncludeTotal: true}, 0)
	if err != nil || len(resQuote.Items) != 1 || resQuote.Items[0].ID != idText {
		t.Fatalf("expected quote-escaped FTS5 match idText, got %+v (err=%v)", resQuote, err)
	}

	// FilterToday、FilterPinned、FilterImage、CollectionID 过滤校验
	resToday, err := st.ListItems(ctx, model.ListQuery{Filter: model.FilterToday, Limit: 10, IncludeTotal: true}, 3000)
	if err != nil || resToday.TotalCount != 3 {
		t.Fatalf("expected 3 items today (>=3000), got %+v (err=%v)", resToday, err)
	}
	resPinned, err := st.ListItems(ctx, model.ListQuery{Filter: model.FilterPinned, Limit: 10, IncludeTotal: true}, 0)
	if err != nil || resPinned.TotalCount != 1 || resPinned.Items[0].ID != idRich {
		t.Fatalf("expected 1 pinned item, got %+v (err=%v)", resPinned, err)
	}
	resCol, err := st.ListItems(ctx, model.ListQuery{Filter: model.FilterAll, CollectionID: colID, Limit: 10, IncludeTotal: true}, 0)
	if err != nil || resCol.TotalCount != 1 || len(resCol.Items[0].CollectionIDs) != 1 || resCol.Items[0].CollectionIDs[0] != colID {
		t.Fatalf("expected 1 collection item with CollectionIDs populated, got %+v (err=%v)", resCol, err)
	}

	// 游标翻页校验（含相同时间戳 3000 的稳定二级排序与翻页 TotalCount=-1）
	var pagedIDs []string
	cursor := ""
	for page := 0; page < 5; page++ {
		resPage, err := st.ListItems(ctx, model.ListQuery{Filter: model.FilterAll, Cursor: cursor, Limit: 2, IncludeTotal: true}, 0)
		if err != nil {
			t.Fatalf("page %d error = %v", page, err)
		}
		if page > 0 && resPage.TotalCount != -1 {
			t.Fatalf("expected TotalCount=-1 when Cursor is non-empty, got %d", resPage.TotalCount)
		}
		for _, it := range resPage.Items {
			pagedIDs = append(pagedIDs, it.ID)
		}
		if !resPage.HasMore {
			break
		}
		cursor = resPage.NextCursor
	}
	if len(pagedIDs) != 5 {
		t.Fatalf("expected 5 distinct items across cursor pages, got %v", pagedIDs)
	}

	// 存储统计、ClearUnprotectedHistory 与 Blob 引用集合校验
	stats, err := st.GetStorageStats(ctx)
	if err != nil || stats.TotalItems != 5 || stats.PinnedItems != 1 || stats.DBBytes <= 0 {
		t.Fatalf("unexpected storage stats: %+v (err=%v)", stats, err)
	}

	cleared, err := st.ClearUnprotectedHistory(ctx, 5000)
	if err != nil || cleared != 3 {
		t.Fatalf("expected 3 unprotected items soft-deleted (idRich pinned, idLink in collection), got %d (err=%v)", cleared, err)
	}

	// 物理清除墓碑后，被删图片条目的 blob_hash 不再出现在存活引用集中
	refs, err := st.RunRetentionAndPurge(ctx, 0, 0, 100, 6000)
	if err != nil {
		t.Fatalf("RunRetentionAndPurge() error = %v", err)
	}
	if _, exists := refs[blobHash]; exists {
		t.Fatalf("expected purged image blobHash removed from refs, got %+v", refs)
	}

	// 删除收藏分组后，原分组内条目豁免解除，可被按天数保留策略正常淘汰
	if err := st.DeleteCollection(ctx, colID, 6500); err != nil {
		t.Fatalf("DeleteCollection() error = %v", err)
	}
	twoDaysMs := int64(2 * 24 * 3600 * 1000)
	if _, err := st.RunRetentionAndPurge(ctx, 1, 0, 100, 6500+twoDaysMs); err != nil {
		t.Fatalf("RunRetentionAndPurge(after col delete) error = %v", err)
	}
	resAfterColDel, err := st.ListItems(ctx, model.ListQuery{Filter: model.FilterAll, Limit: 10, IncludeTotal: true}, 0)
	if err != nil || resAfterColDel.TotalCount != 1 || resAfterColDel.Items[0].ID != idRich {
		t.Fatalf("expected only pinned idRich surviving after collection deletion, got %+v (err=%v)", resAfterColDel, err)
	}
}

func TestConcurrentListItems_HasMore_NoDeadlock(t *testing.T) {
	st := newTestStore(t)
	baseCtx := context.Background()

	colID, _ := model.NewID()
	if _, err := st.CreateCollection(baseCtx, colID, "Shared", "folder", 100); err != nil {
		t.Fatalf("CreateCollection() error = %v", err)
	}

	for i := 0; i < 10; i++ {
		id, _ := model.NewID()
		seedSearchItem(t, st, id, fmt.Sprintf("并发检索压力项-%d sharedKeyword", i), "com.test.app", "TestApp", model.TypeText, int64(1000+i))
		if err := st.SetItemCollections(baseCtx, id, []string{colID}, int64(1000+i)); err != nil {
			t.Fatalf("SetItemCollections() error = %v", err)
		}
	}

	// readDB 最大连接数为 4，使用 8 个并发协程同时在 hasMore=true (Limit=2 < 10) 时调用 ListItems，
	// 验证外层 rows 在 populateCollectionIDs 查询前已释放连接，绝不引发连接池耗尽死锁
	ctx, cancel := context.WithTimeout(baseCtx, 2*time.Second)
	defer cancel()

	const workers = 8
	startCh := make(chan struct{})
	errCh := make(chan error, workers)
	var wg sync.WaitGroup

	queries := []model.ListQuery{
		{Filter: model.FilterAll, Limit: 2, IncludeTotal: true},
		{Filter: model.FilterAll, Keyword: "sharedKeyword", Limit: 2, IncludeTotal: true},
		{Filter: model.FilterAll, Keyword: "并发", Limit: 2, IncludeTotal: true},
	}

	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			<-startCh
			for iter := 0; iter < 15; iter++ {
				q := queries[(worker+iter)%len(queries)]
				res, err := st.ListItems(ctx, q, 0)
				if err != nil {
					errCh <- fmt.Errorf("worker %d iter %d: %w", worker, iter, err)
					return
				}
				if len(res.Items) != 2 || !res.HasMore || len(res.Items[0].CollectionIDs) != 1 {
					errCh <- fmt.Errorf("worker %d unexpected result: %+v", worker, res)
					return
				}
			}
		}(w)
	}

	close(startCh)
	wg.Wait()
	close(errCh)

	for err := range errCh {
		t.Fatalf("concurrent ListItems with HasMore=true failed: %v", err)
	}
}

func TestLocateItem_AndBidirectionalBeforeCursor(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()

	const total = 25
	expectedOrder := make([]string, 0, total)
	insertedIDs := make([]string, total)
	for i := 0; i < total; i++ {
		id := fmt.Sprintf("loc-item-%02d", i)
		insertedIDs[i] = id
		// 故意让部分相邻记录共享相同时间戳，验证 (last_copied_at, id) 二级游标在双向翻页下无重无漏
		ts := int64(1000 + (i/2)*10)
		seedSearchItem(t, st, id, fmt.Sprintf("timeline entry %02d", i), "com.test.app", "TestApp", model.TypeText, ts)
	}

	fullList, err := st.ListItems(ctx, model.ListQuery{Filter: model.FilterAll, Limit: 50, IncludeTotal: true}, 0)
	if err != nil || len(fullList.Items) != total {
		t.Fatalf("ListItems(all) unexpected: len=%d, err=%v", len(fullList.Items), err)
	}
	for _, it := range fullList.Items {
		expectedOrder = append(expectedOrder, it.ID)
	}

	// 定位排在第 14 位（0-based index=14）的目标记录，窗口大小设为 10（half=5：上方 5 条 + 目标 + 下方 5 条 = 11 条）
	targetID := expectedOrder[14]
	locRes, err := st.LocateItem(ctx, targetID, 10)
	if err != nil {
		t.Fatalf("LocateItem() error = %v", err)
	}
	if locRes.TotalCount != total {
		t.Fatalf("expected TotalCount=%d, got %d", total, locRes.TotalCount)
	}
	if !locRes.HasPrev || locRes.PrevCursor == "" || !locRes.HasMore || locRes.NextCursor == "" {
		t.Fatalf("expected both HasPrev and HasMore true for mid-timeline locate, got %+v", locRes)
	}
	if locRes.TargetIndex != 5 || locRes.Items[locRes.TargetIndex].ID != targetID {
		t.Fatalf("expected TargetIndex=5 pointing to %s, got idx=%d items=%+v", targetID, locRes.TargetIndex, locRes.Items)
	}

	reconstructed := make([]string, 0, total)
	for _, it := range locRes.Items {
		reconstructed = append(reconstructed, it.ID)
	}

	// 向上使用 BeforeCursor 翻页直至到达时间轴最顶部
	prevCur := locRes.PrevCursor
	hasPrev := locRes.HasPrev
	for hasPrev {
		upRes, err := st.ListItems(ctx, model.ListQuery{
			Filter:       model.FilterAll,
			BeforeCursor: prevCur,
			Limit:        4,
		}, 0)
		if err != nil {
			t.Fatalf("ListItems(BeforeCursor=%s) error = %v", prevCur, err)
		}
		chunk := make([]string, len(upRes.Items))
		for i, it := range upRes.Items {
			chunk[i] = it.ID
		}
		reconstructed = append(chunk, reconstructed...)
		hasPrev = upRes.HasPrev
		prevCur = upRes.PrevCursor
	}

	// 向下使用 Cursor 翻页直至到达时间轴最底部
	nextCur := locRes.NextCursor
	hasMore := locRes.HasMore
	for hasMore {
		downRes, err := st.ListItems(ctx, model.ListQuery{
			Filter: model.FilterAll,
			Cursor: nextCur,
			Limit:  4,
		}, 0)
		if err != nil {
			t.Fatalf("ListItems(Cursor=%s) error = %v", nextCur, err)
		}
		for _, it := range downRes.Items {
			reconstructed = append(reconstructed, it.ID)
		}
		hasMore = downRes.HasMore
		nextCur = downRes.NextCursor
	}

	if len(reconstructed) != len(expectedOrder) {
		t.Fatalf("reconstructed length=%d, expected=%d (%v vs %v)", len(reconstructed), len(expectedOrder), reconstructed, expectedOrder)
	}
	for i := range expectedOrder {
		if reconstructed[i] != expectedOrder[i] {
			t.Fatalf("mismatch at index %d: got %s, want %s", i, reconstructed[i], expectedOrder[i])
		}
	}

	// 定位首条记录时 HasPrev=false, TargetIndex=0
	topLoc, err := st.LocateItem(ctx, expectedOrder[0], 10)
	if err != nil || topLoc.HasPrev || topLoc.TargetIndex != 0 {
		t.Fatalf("unexpected top LocateItem result: %+v, err=%v", topLoc, err)
	}

	// 不存在的条目返回错误
	if _, err := st.LocateItem(ctx, "missing-item", 10); err == nil {
		t.Fatal("expected error when locating non-existent item")
	}
}

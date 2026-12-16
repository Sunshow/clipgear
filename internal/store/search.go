package store

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"clipgear/pkg/model"
)

func parseCursor(cursor string) (hasCursor bool, ts int64, id string) {
	if cursor == "" {
		return false, 0, ""
	}
	parts := strings.SplitN(cursor, ":", 2)
	if len(parts) != 2 || parts[1] == "" {
		return false, 0, ""
	}
	parsedTs, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil {
		return false, 0, ""
	}
	return true, parsedTs, parts[1]
}

func formatCursor(ts int64, id string) string {
	return fmt.Sprintf("%d:%s", ts, id)
}

func buildFilterClauses(q model.ListQuery, todayStartMs int64, includeCursor bool) (clauses []string, args []any) {
	clauses = append(clauses, "i.deleted_at IS NULL")

	switch q.Filter {
	case model.FilterPinned:
		clauses = append(clauses, "i.is_pinned = 1")
	case model.FilterFavorite:
		clauses = append(clauses, "i.is_favorite = 1")
	case model.FilterToday:
		clauses = append(clauses, "i.last_copied_at >= ?")
		args = append(args, todayStartMs)
	case model.FilterText:
		clauses = append(clauses, "i.primary_type IN ('text', 'richtext')")
	case model.FilterImage, model.FilterLink, model.FilterFile, model.FilterColor:
		clauses = append(clauses, "i.primary_type = ?")
		args = append(args, string(q.Filter))
	}

	if q.CollectionID != "" {
		clauses = append(clauses, `EXISTS (
			SELECT 1 FROM collection_items ci
			JOIN collections c ON c.id = ci.collection_id
			WHERE ci.collection_id = ? AND ci.item_id = i.id AND c.deleted_at IS NULL
		)`)
		args = append(args, q.CollectionID)
	}

	if includeCursor {
		if ok, curTs, curID := parseCursor(q.Cursor); ok {
			clauses = append(clauses, "(i.last_copied_at < ? OR (i.last_copied_at = ? AND i.id < ?))")
			args = append(args, curTs, curTs, curID)
		}
	}
	return clauses, args
}

func buildFTSMatchExpr(keyword string) string {
	words := strings.Fields(keyword)
	quoted := make([]string, 0, len(words))
	for _, w := range words {
		escaped := strings.ReplaceAll(w, `"`, `""`)
		quoted = append(quoted, `"`+escaped+`"`)
	}
	return strings.Join(quoted, " ")
}

func canUseTrigramFTS(keyword string) bool {
	words := strings.Fields(keyword)
	if len(words) == 0 {
		return false
	}
	for _, w := range words {
		if utf8.RuneCountInString(w) < 3 {
			return false
		}
	}
	return true
}

func (s *SQLiteStore) ListItems(ctx context.Context, q model.ListQuery, todayStartMs int64) (*model.ListResult, error) {
	limit := q.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > 100 {
		limit = 100
	}
	kw := strings.TrimSpace(q.Keyword)

	// 路由 0：无关键词且按 beforeCursor 向上翻页（用于定位到时间轴中部后向上滚动加载更新记录）
	if kw == "" && q.BeforeCursor != "" {
		if ok, beforeTs, beforeID := parseCursor(q.BeforeCursor); ok {
			baseClauses, baseArgs := buildFilterClauses(q, todayStartMs, false)
			pageClauses := append([]string{}, baseClauses...)
			pageArgs := append([]any{}, baseArgs...)
			pageClauses = append(pageClauses, "(i.last_copied_at > ? OR (i.last_copied_at = ? AND i.id > ?))")
			pageArgs = append(pageArgs, beforeTs, beforeTs, beforeID, limit+1)

			querySQL := fmt.Sprintf(`
				SELECT i.id, i.primary_type, SUBSTR(i.plain_text, 1, 301), i.char_count, i.byte_size,
				       i.preview_meta, i.source_app_id, i.source_app_name, i.is_pinned, i.is_favorite, i.note, i.copy_count, i.last_copied_at
				FROM clip_items i
				WHERE %s
				ORDER BY i.last_copied_at ASC, i.id ASC
				LIMIT ?`,
				strings.Join(pageClauses, " AND "),
			)
			itemsAsc, hasPrev, _, err := s.scanSummaryPage(ctx, querySQL, pageArgs, limit)
			if err != nil {
				return nil, err
			}
			slices.Reverse(itemsAsc)
			prevCursor := ""
			if hasPrev && len(itemsAsc) > 0 {
				first := itemsAsc[0]
				prevCursor = formatCursor(first.LastCopiedAt, first.ID)
			}
			return &model.ListResult{
				Items:      itemsAsc,
				PrevCursor: prevCursor,
				HasPrev:    hasPrev,
				TotalCount: -1,
			}, nil
		}
	}

	// 路由 1：短关键词（任一词 < 3 字符）采用索引流式扫描 Limit+1 条即停
	if kw != "" && !canUseTrigramFTS(kw) {
		return s.listShortKeyword(ctx, q, kw, limit, todayStartMs)
	}

	// 路由 2：无关键词或 >= 3 字符走索引 / FTS5 trigram
	fromClause := "clip_items i"
	baseClauses, baseArgs := buildFilterClauses(q, todayStartMs, false)
	if kw != "" {
		fromClause = "clip_fts f JOIN clip_items i ON i.seq = f.rowid"
		baseClauses = append([]string{"clip_fts MATCH ?"}, baseClauses...)
		baseArgs = append([]any{buildFTSMatchExpr(kw)}, baseArgs...)
	}

	var totalCount int64 = -1
	if q.IncludeTotal && q.Cursor == "" {
		countSQL := fmt.Sprintf("SELECT COUNT(*) FROM %s WHERE %s", fromClause, strings.Join(baseClauses, " AND "))
		if err := s.readDB.QueryRowContext(ctx, countSQL, baseArgs...).Scan(&totalCount); err != nil {
			return nil, err
		}
	}

	pageClauses := append([]string{}, baseClauses...)
	pageArgs := append([]any{}, baseArgs...)
	if ok, curTs, curID := parseCursor(q.Cursor); ok {
		pageClauses = append(pageClauses, "(i.last_copied_at < ? OR (i.last_copied_at = ? AND i.id < ?))")
		pageArgs = append(pageArgs, curTs, curTs, curID)
	}
	pageArgs = append(pageArgs, limit+1)

	querySQL := fmt.Sprintf(`
		SELECT i.id, i.primary_type, SUBSTR(i.plain_text, 1, 301), i.char_count, i.byte_size,
		       i.preview_meta, i.source_app_id, i.source_app_name, i.is_pinned, i.is_favorite, i.note, i.copy_count, i.last_copied_at
		FROM %s
		WHERE %s
		ORDER BY i.last_copied_at DESC, i.id DESC
		LIMIT ?`,
		fromClause, strings.Join(pageClauses, " AND "),
	)

	items, hasMore, nextCursor, err := s.scanSummaryPage(ctx, querySQL, pageArgs, limit)
	if err != nil {
		return nil, err
	}
	return &model.ListResult{
		Items:      items,
		NextCursor: nextCursor,
		HasMore:    hasMore,
		TotalCount: totalCount,
	}, nil
}

func (s *SQLiteStore) listShortKeyword(ctx context.Context, q model.ListQuery, kw string, limit int, todayStartMs int64) (*model.ListResult, error) {
	clauses, args := buildFilterClauses(q, todayStartMs, true)
	for _, token := range strings.Fields(kw) {
		clauses = append(clauses, "(INSTR(LOWER(i.plain_text), LOWER(?)) > 0 OR INSTR(LOWER(i.source_app_name), LOWER(?)) > 0 OR INSTR(LOWER(i.note), LOWER(?)) > 0)")
		args = append(args, token, token, token)
	}
	args = append(args, limit+1)

	querySQL := fmt.Sprintf(`
		SELECT i.id, i.primary_type, SUBSTR(i.plain_text, 1, 301), i.char_count, i.byte_size,
		       i.preview_meta, i.source_app_id, i.source_app_name, i.is_pinned, i.is_favorite, i.note, i.copy_count, i.last_copied_at
		FROM clip_items i
		WHERE %s
		ORDER BY i.last_copied_at DESC, i.id DESC
		LIMIT ?`,
		strings.Join(clauses, " AND "),
	)

	items, hasMore, nextCursor, err := s.scanSummaryPage(ctx, querySQL, args, limit)
	if err != nil {
		return nil, err
	}

	var totalCount int64 = -1
	if q.IncludeTotal && q.Cursor == "" && !hasMore {
		totalCount = int64(len(items))
	}
	return &model.ListResult{
		Items:      items,
		NextCursor: nextCursor,
		HasMore:    hasMore,
		TotalCount: totalCount,
	}, nil
}

func (s *SQLiteStore) scanSummaryPage(ctx context.Context, querySQL string, args []any, limit int) ([]model.ClipItemSummary, bool, string, error) {
	rows, err := s.readDB.QueryContext(ctx, querySQL, args...)
	if err != nil {
		return nil, false, "", err
	}
	defer rows.Close()

	items := make([]model.ClipItemSummary, 0, limit)
	hasMore := false
	for rows.Next() {
		if len(items) == limit {
			hasMore = true
			break
		}
		var it model.ClipItemSummary
		var pType, rawSub string
		var pinnedInt, favInt int
		if err := rows.Scan(
			&it.ID, &pType, &rawSub, &it.CharCount, &it.ByteSize,
			&it.PreviewMeta, &it.SourceAppID, &it.SourceAppName, &pinnedInt, &favInt, &it.Note, &it.CopyCount, &it.LastCopiedAt,
		); err != nil {
			return nil, false, "", err
		}
		it.PrimaryType = model.PrimaryType(pType)
		it.IsPinned = pinnedInt == 1
		it.IsFavorite = favInt == 1
		it.Snippet, it.Truncated = model.MakeSnippet(rawSub, model.MaxSnippetRunes)
		items = append(items, it)
	}
	if err := rows.Err(); err != nil {
		return nil, false, "", err
	}
	if err := rows.Close(); err != nil {
		return nil, false, "", err
	}

	if err := s.populateCollectionIDs(ctx, items); err != nil {
		return nil, false, "", err
	}

	nextCursor := ""
	if hasMore && len(items) > 0 {
		last := items[len(items)-1]
		nextCursor = formatCursor(last.LastCopiedAt, last.ID)
	}
	return items, hasMore, nextCursor, nil
}

func (s *SQLiteStore) populateCollectionIDs(ctx context.Context, items []model.ClipItemSummary) error {
	if len(items) == 0 {
		return nil
	}
	placeholders := make([]string, len(items))
	args := make([]any, len(items))
	idxByID := make(map[string]int, len(items))
	for i := range items {
		items[i].CollectionIDs = []string{}
		placeholders[i] = "?"
		args[i] = items[i].ID
		idxByID[items[i].ID] = i
	}

	rows, err := s.readDB.QueryContext(ctx, fmt.Sprintf(`
		SELECT ci.item_id, ci.collection_id
		FROM collection_items ci
		JOIN collections c ON c.id = ci.collection_id
		WHERE ci.item_id IN (%s) AND c.deleted_at IS NULL
		ORDER BY c.sort_order ASC, c.created_at ASC`,
		strings.Join(placeholders, ","),
	), args...)
	if err != nil {
		return err
	}
	defer rows.Close()

	for rows.Next() {
		var itemID, colID string
		if err := rows.Scan(&itemID, &colID); err != nil {
			return err
		}
		if idx, ok := idxByID[itemID]; ok {
			items[idx].CollectionIDs = append(items[idx].CollectionIDs, colID)
		}
	}
	return rows.Err()
}

func (s *SQLiteStore) LocateItem(ctx context.Context, id string, windowSize int) (*model.LocateResult, error) {
	if windowSize <= 0 {
		windowSize = 100
	}
	if windowSize < 10 {
		windowSize = 10
	}
	if windowSize > 200 {
		windowSize = 200
	}
	half := windowSize / 2

	var targetTs int64
	if err := s.readDB.QueryRowContext(ctx,
		`SELECT last_copied_at FROM clip_items WHERE id = ? AND deleted_at IS NULL`,
		id,
	).Scan(&targetTs); err != nil {
		return nil, err
	}

	newerSQL := `
		SELECT i.id, i.primary_type, SUBSTR(i.plain_text, 1, 301), i.char_count, i.byte_size,
		       i.preview_meta, i.source_app_id, i.source_app_name, i.is_pinned, i.is_favorite, i.note, i.copy_count, i.last_copied_at
		FROM clip_items i
		WHERE i.deleted_at IS NULL
		  AND (i.last_copied_at > ? OR (i.last_copied_at = ? AND i.id > ?))
		ORDER BY i.last_copied_at ASC, i.id ASC
		LIMIT ?`
	newerAsc, hasPrev, _, err := s.scanSummaryPage(ctx, newerSQL, []any{targetTs, targetTs, id, half + 1}, half)
	if err != nil {
		return nil, err
	}
	slices.Reverse(newerAsc)
	prevCursor := ""
	if hasPrev && len(newerAsc) > 0 {
		first := newerAsc[0]
		prevCursor = formatCursor(first.LastCopiedAt, first.ID)
	}

	olderLimit := half + 1
	olderSQL := `
		SELECT i.id, i.primary_type, SUBSTR(i.plain_text, 1, 301), i.char_count, i.byte_size,
		       i.preview_meta, i.source_app_id, i.source_app_name, i.is_pinned, i.is_favorite, i.note, i.copy_count, i.last_copied_at
		FROM clip_items i
		WHERE i.deleted_at IS NULL
		  AND (i.last_copied_at < ? OR (i.last_copied_at = ? AND i.id <= ?))
		ORDER BY i.last_copied_at DESC, i.id DESC
		LIMIT ?`
	olderDesc, hasMore, nextCursor, err := s.scanSummaryPage(ctx, olderSQL, []any{targetTs, targetTs, id, olderLimit + 1}, olderLimit)
	if err != nil {
		return nil, err
	}

	var totalCount int64
	if err := s.readDB.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM clip_items WHERE deleted_at IS NULL`,
	).Scan(&totalCount); err != nil {
		return nil, err
	}

	items := make([]model.ClipItemSummary, 0, len(newerAsc)+len(olderDesc))
	items = append(items, newerAsc...)
	items = append(items, olderDesc...)

	targetIdx := 0
	for i, it := range items {
		if it.ID == id {
			targetIdx = i
			break
		}
	}

	return &model.LocateResult{
		Items:       items,
		TargetIndex: targetIdx,
		PrevCursor:  prevCursor,
		HasPrev:     hasPrev,
		NextCursor:  nextCursor,
		HasMore:     hasMore,
		TotalCount:  totalCount,
	}, nil
}

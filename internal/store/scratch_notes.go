package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"clipgear/pkg/model"
	"clipgear/pkg/syncproto"
)

const (
	defaultScratchNoteTitle = "随手记"
	maxScratchTitleRunes    = 80
)

func sanitizeScratchTitle(raw string, fallbackIndex int) string {
	trimmed := strings.TrimSpace(raw)
	trimmed = strings.ReplaceAll(trimmed, "\r", " ")
	trimmed = strings.ReplaceAll(trimmed, "\n", " ")
	if trimmed == "" {
		if fallbackIndex <= 1 {
			return defaultScratchNoteTitle
		}
		return fmt.Sprintf("便签 %d", fallbackIndex)
	}
	if utf8.RuneCountInString(trimmed) > maxScratchTitleRunes {
		runes := []rune(trimmed)
		trimmed = string(runes[:maxScratchTitleRunes])
	}
	return trimmed
}

func validateScratchContent(content string) error {
	if !utf8.ValidString(content) {
		return errors.New("随手记内容包含无效的 UTF-8 字符")
	}
	if len(content) > model.MaxScratchNoteBytes {
		return fmt.Errorf("单页随手记体积不能超过 %d KB", model.MaxScratchNoteBytes/1024)
	}
	return nil
}

func (s *SQLiteStore) ensureDefaultScratchNoteSeeded(ctx context.Context) error {
	var activeCount int
	if err := s.readDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM scratch_notes WHERE deleted_at IS NULL`).Scan(&activeCount); err != nil {
		return err
	}
	if activeCount > 0 {
		return nil
	}

	tx, err := s.writeDB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM scratch_notes WHERE deleted_at IS NULL`).Scan(&activeCount); err != nil {
		return err
	}
	if activeCount > 0 {
		return nil
	}

	// 检查默认种子是否作为远端已同步的墓碑存在：若已被远端明确删除（updated_at > 1），则新建一个新 ID 便签？
	// 注意：仅做本地空白惰性种子（updated_at = 1，不入队 Outbox），保证新设备首次登录不会用空白便签覆盖远端已有内容。
	var existingDeleted sql.NullInt64
	var existingUpdated int64
	qErr := tx.QueryRowContext(ctx,
		`SELECT deleted_at, updated_at FROM scratch_notes WHERE id = ?`,
		model.DefaultScratchNoteID,
	).Scan(&existingDeleted, &existingUpdated)
	if errors.Is(qErr, sql.ErrNoRows) {
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO scratch_notes(id, title, content, sort_order, created_at, updated_at, deleted_at, origin_device_id)
			VALUES (?, ?, '', 1, 1, 1, NULL, '')`,
			model.DefaultScratchNoteID, defaultScratchNoteTitle,
		); err != nil {
			return err
		}
		return tx.Commit()
	}
	if qErr != nil {
		return qErr
	}
	if existingDeleted.Valid && existingUpdated <= 1 {
		if _, err := tx.ExecContext(ctx, `
			UPDATE scratch_notes
			SET title = ?, content = '', sort_order = 1, created_at = 1, updated_at = 1, deleted_at = NULL
			WHERE id = ?`,
			defaultScratchNoteTitle, model.DefaultScratchNoteID,
		); err != nil {
			return err
		}
		return tx.Commit()
	}
	// 默认 ID 已被用户/远端正式删除，且无其他存活便签：自动补建一张全新本地便签（不强占旧墓碑 ID）
	newID, idErr := model.NewID()
	if idErr != nil {
		return idErr
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO scratch_notes(id, title, content, sort_order, created_at, updated_at, deleted_at, origin_device_id)
		VALUES (?, ?, '', 1, 1, 1, NULL, '')`,
		newID, defaultScratchNoteTitle,
	); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *SQLiteStore) ListScratchNotes(ctx context.Context) ([]model.ScratchNote, error) {
	if err := s.ensureDefaultScratchNoteSeeded(ctx); err != nil {
		return nil, err
	}
	rows, err := s.readDB.QueryContext(ctx, `
		SELECT id, title, content, sort_order, created_at, updated_at
		FROM scratch_notes
		WHERE deleted_at IS NULL
		ORDER BY sort_order ASC, created_at ASC, id ASC`,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []model.ScratchNote{}
	for rows.Next() {
		var n model.ScratchNote
		if err := rows.Scan(&n.ID, &n.Title, &n.Content, &n.SortOrder, &n.CreatedAt, &n.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

func (s *SQLiteStore) CreateScratchNote(ctx context.Context, id, title, content string, nowMs int64) (*model.ScratchNote, error) {
	if strings.TrimSpace(id) == "" {
		return nil, errors.New("empty scratch note id")
	}
	if err := validateScratchContent(content); err != nil {
		return nil, err
	}
	if err := s.ensureDefaultScratchNoteSeeded(ctx); err != nil {
		return nil, err
	}

	tx, err := s.writeDB.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	var maxOrder, activeCount int
	if err := tx.QueryRowContext(ctx,
		`SELECT COALESCE(MAX(sort_order), 0), COUNT(*) FROM scratch_notes WHERE deleted_at IS NULL`,
	).Scan(&maxOrder, &activeCount); err != nil {
		return nil, err
	}
	order := maxOrder + 1
	cleanTitle := sanitizeScratchTitle(title, activeCount+1)

	bound, boundDeviceID, err := getSyncBoundDeviceTx(ctx, tx)
	if err != nil {
		return nil, err
	}

	if _, err := tx.ExecContext(ctx, `
		INSERT INTO scratch_notes(id, title, content, sort_order, created_at, updated_at, deleted_at, origin_device_id)
		VALUES (?, ?, ?, ?, ?, ?, NULL, ?)`,
		id, cleanTitle, content, order, nowMs, nowMs, boundDeviceID,
	); err != nil {
		return nil, err
	}
	if bound {
		if err := enqueueOutboxTx(ctx, tx, syncproto.EntityTypeScratchNote, id, nowMs); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return &model.ScratchNote{
		ID:        id,
		Title:     cleanTitle,
		Content:   content,
		SortOrder: order,
		CreatedAt: nowMs,
		UpdatedAt: nowMs,
	}, nil
}

func (s *SQLiteStore) UpdateScratchNote(ctx context.Context, id, title, content string, nowMs int64) (*model.ScratchNote, error) {
	trimmedID := strings.TrimSpace(id)
	if trimmedID == "" {
		return nil, errors.New("empty scratch note id")
	}
	if err := validateScratchContent(content); err != nil {
		return nil, err
	}

	tx, err := s.writeDB.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	var (
		prevTitle   string
		prevContent string
		sortOrder   int
		createdAt   int64
		prevUpdated int64
	)
	err = tx.QueryRowContext(ctx, `
		SELECT title, content, sort_order, created_at, updated_at
		FROM scratch_notes
		WHERE id = ? AND deleted_at IS NULL`,
		trimmedID,
	).Scan(&prevTitle, &prevContent, &sortOrder, &createdAt, &prevUpdated)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, sql.ErrNoRows
	}
	if err != nil {
		return nil, err
	}

	cleanTitle := sanitizeScratchTitle(title, 1)
	if strings.TrimSpace(title) == "" && prevTitle != "" {
		cleanTitle = prevTitle
	}

	// 若标题和内容完全未变（且不是首次激活种子），直接无副作用返回，避免无谓同步推送
	if cleanTitle == prevTitle && content == prevContent && prevUpdated > 1 {
		return &model.ScratchNote{
			ID:        trimmedID,
			Title:     prevTitle,
			Content:   prevContent,
			SortOrder: sortOrder,
			CreatedAt: createdAt,
			UpdatedAt: prevUpdated,
		}, nil
	}

	if createdAt <= 1 {
		createdAt = nowMs
	}
	nextTs := monotonicNextTs(nowMs, prevUpdated)
	bound, boundDeviceID, err := getSyncBoundDeviceTx(ctx, tx)
	if err != nil {
		return nil, err
	}

	if bound && boundDeviceID != "" {
		if _, err := tx.ExecContext(ctx, `
			UPDATE scratch_notes
			SET title = ?, content = ?, created_at = ?, updated_at = ?, origin_device_id = ?
			WHERE id = ? AND deleted_at IS NULL`,
			cleanTitle, content, createdAt, nextTs, boundDeviceID, trimmedID,
		); err != nil {
			return nil, err
		}
	} else {
		if _, err := tx.ExecContext(ctx, `
			UPDATE scratch_notes
			SET title = ?, content = ?, created_at = ?, updated_at = ?
			WHERE id = ? AND deleted_at IS NULL`,
			cleanTitle, content, createdAt, nextTs, trimmedID,
		); err != nil {
			return nil, err
		}
	}

	if bound {
		if err := enqueueOutboxTx(ctx, tx, syncproto.EntityTypeScratchNote, trimmedID, nextTs); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return &model.ScratchNote{
		ID:        trimmedID,
		Title:     cleanTitle,
		Content:   content,
		SortOrder: sortOrder,
		CreatedAt: createdAt,
		UpdatedAt: nextTs,
	}, nil
}

func (s *SQLiteStore) ReorderScratchNotes(ctx context.Context, orderedIDs []string, nowMs int64) error {
	tx, err := s.writeDB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	type noteMeta struct {
		id        string
		sortOrder int
		updatedAt int64
	}
	rows, err := tx.QueryContext(ctx, `
		SELECT id, sort_order, updated_at
		FROM scratch_notes
		WHERE deleted_at IS NULL
		ORDER BY sort_order ASC, created_at ASC, id ASC`,
	)
	if err != nil {
		return err
	}
	byID := make(map[string]noteMeta)
	var existingOrder []string
	for rows.Next() {
		var m noteMeta
		if scanErr := rows.Scan(&m.id, &m.sortOrder, &m.updatedAt); scanErr != nil {
			_ = rows.Close()
			return scanErr
		}
		byID[m.id] = m
		existingOrder = append(existingOrder, m.id)
	}
	if rowsErr := rows.Err(); rowsErr != nil {
		_ = rows.Close()
		return rowsErr
	}
	_ = rows.Close()

	seen := make(map[string]struct{}, len(byID))
	finalOrder := make([]string, 0, len(byID))
	for _, id := range orderedIDs {
		if _, ok := byID[id]; !ok {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		finalOrder = append(finalOrder, id)
	}
	for _, id := range existingOrder {
		if _, dup := seen[id]; !dup {
			finalOrder = append(finalOrder, id)
		}
	}

	bound, boundDeviceID, err := getSyncBoundDeviceTx(ctx, tx)
	if err != nil {
		return err
	}

	for idx, id := range finalOrder {
		targetOrder := idx + 1
		meta := byID[id]
		if meta.sortOrder == targetOrder {
			continue
		}
		nextTs := monotonicNextTs(nowMs, meta.updatedAt)
		if bound && boundDeviceID != "" {
			if _, err := tx.ExecContext(ctx,
				`UPDATE scratch_notes SET sort_order = ?, updated_at = ?, origin_device_id = ? WHERE id = ? AND deleted_at IS NULL`,
				targetOrder, nextTs, boundDeviceID, id,
			); err != nil {
				return err
			}
		} else {
			if _, err := tx.ExecContext(ctx,
				`UPDATE scratch_notes SET sort_order = ?, updated_at = ? WHERE id = ? AND deleted_at IS NULL`,
				targetOrder, nextTs, id,
			); err != nil {
				return err
			}
		}
		if bound {
			if err := enqueueOutboxTx(ctx, tx, syncproto.EntityTypeScratchNote, id, nextTs); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}

func (s *SQLiteStore) DeleteScratchNote(ctx context.Context, id string, nowMs int64) error {
	trimmedID := strings.TrimSpace(id)
	if trimmedID == "" {
		return nil
	}

	tx, err := s.writeDB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	var prevUpdated int64
	var prevContent string
	err = tx.QueryRowContext(ctx,
		`SELECT updated_at, content FROM scratch_notes WHERE id = ? AND deleted_at IS NULL`,
		trimmedID,
	).Scan(&prevUpdated, &prevContent)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}

	// 若当前只剩唯一一张完全空白的便签，直接清空标题恢复默认即可，避免无意义删除重建循环
	var activeCount int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM scratch_notes WHERE deleted_at IS NULL`).Scan(&activeCount); err != nil {
		return err
	}
	if activeCount <= 1 && prevContent == "" && prevUpdated <= 1 {
		return nil
	}

	nextTs := monotonicNextTs(nowMs, prevUpdated)
	bound, boundDeviceID, err := getSyncBoundDeviceTx(ctx, tx)
	if err != nil {
		return err
	}

	if bound && boundDeviceID != "" {
		if _, err := tx.ExecContext(ctx,
			`UPDATE scratch_notes SET deleted_at = ?, updated_at = ?, origin_device_id = ? WHERE id = ? AND deleted_at IS NULL`,
			nextTs, nextTs, boundDeviceID, trimmedID,
		); err != nil {
			return err
		}
	} else {
		if _, err := tx.ExecContext(ctx,
			`UPDATE scratch_notes SET deleted_at = ?, updated_at = ? WHERE id = ? AND deleted_at IS NULL`,
			nextTs, nextTs, trimmedID,
		); err != nil {
			return err
		}
	}

	if bound && !(trimmedID == model.DefaultScratchNoteID && prevUpdated <= 1 && prevContent == "") {
		if err := enqueueOutboxTx(ctx, tx, syncproto.EntityTypeScratchNote, trimmedID, nextTs); err != nil {
			return err
		}
	}

	return tx.Commit()
}

func (s *SQLiteStore) loadScratchNoteOutboxCandidate(
	ctx context.Context,
	seq int64,
	noteID string,
) (cand OutboxCandidate, stale bool, err error) {
	var (
		id        string
		title     string
		content   string
		sortOrder int
		createdAt int64
		updatedAt int64
		deletedAt sql.NullInt64
	)
	err = s.readDB.QueryRowContext(ctx, `
		SELECT id, title, content, sort_order, created_at, updated_at, deleted_at
		FROM scratch_notes
		WHERE id = ?`,
		noteID,
	).Scan(&id, &title, &content, &sortOrder, &createdAt, &updatedAt, &deletedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return OutboxCandidate{}, true, nil
	}
	if err != nil {
		return OutboxCandidate{}, false, err
	}

	if deletedAt.Valid {
		delTs := deletedAt.Int64
		return OutboxCandidate{
			Seq:        seq,
			EntityType: syncproto.EntityTypeScratchNote,
			EntityID:   id,
			UpdatedAt:  updatedAt,
			DeletedAt:  &delTs,
		}, false, nil
	}

	return OutboxCandidate{
		Seq:        seq,
		EntityType: syncproto.EntityTypeScratchNote,
		EntityID:   id,
		UpdatedAt:  updatedAt,
		ScratchNotePayload: &syncproto.ScratchNotePayload{
			ID:        id,
			Title:     title,
			Content:   content,
			SortOrder: sortOrder,
			CreatedAt: createdAt,
		},
	}, false, nil
}

func enqueueActiveScratchNotesTx(ctx context.Context, tx *sql.Tx, nowMs int64) error {
	rows, err := tx.QueryContext(ctx, `
		SELECT id, content, updated_at
		FROM scratch_notes
		WHERE deleted_at IS NULL
		ORDER BY sort_order ASC, created_at ASC`,
	)
	if err != nil {
		return err
	}
	var ids []string
	for rows.Next() {
		var id, content string
		var updatedAt int64
		if scanErr := rows.Scan(&id, &content, &updatedAt); scanErr != nil {
			_ = rows.Close()
			return scanErr
		}
		// 跳过从未编辑过的本地惰性空白种子
		if updatedAt <= 1 && content == "" {
			continue
		}
		ids = append(ids, id)
	}
	if rowsErr := rows.Err(); rowsErr != nil {
		_ = rows.Close()
		return rowsErr
	}
	_ = rows.Close()

	for _, id := range ids {
		if err := enqueueOutboxTx(ctx, tx, syncproto.EntityTypeScratchNote, id, nowMs); err != nil {
			return err
		}
	}
	return nil
}

func applyRemoteScratchNoteTx(
	ctx context.Context,
	tx *sql.Tx,
	ent RemoteDecodedEntity,
	localDeviceID string,
) (changed bool, touched bool, err error) {
	if ent.DeletedAt != nil {
		var localUpdated int64
		var localDeleted sql.NullInt64
		var localDev string
		qErr := tx.QueryRowContext(ctx,
			`SELECT updated_at, deleted_at, origin_device_id FROM scratch_notes WHERE id = ?`,
			ent.EntityID,
		).Scan(&localUpdated, &localDeleted, &localDev)
		if errors.Is(qErr, sql.ErrNoRows) {
			return false, false, nil
		}
		if qErr != nil {
			return false, false, qErr
		}
		hasOutbox, err := hasOutboxEntryTx(ctx, tx, syncproto.EntityTypeScratchNote, ent.EntityID)
		if err != nil {
			return false, false, err
		}
		localTieDev := localDev
		if hasOutbox {
			localTieDev = localDeviceID
		}
		if !remoteWinsLWW(ent.ClientUpdatedAt, ent.OriginDeviceID, localUpdated, localTieDev, localDeviceID) {
			return false, false, nil
		}
		delTs := *ent.DeletedAt
		if delTs <= 0 {
			delTs = ent.ClientUpdatedAt
		}
		if _, err := tx.ExecContext(ctx,
			`UPDATE scratch_notes SET deleted_at = ?, updated_at = ?, origin_device_id = ? WHERE id = ?`,
			delTs, ent.ClientUpdatedAt, ent.OriginDeviceID, ent.EntityID,
		); err != nil {
			return false, false, err
		}
		if _, err := tx.ExecContext(ctx,
			`DELETE FROM sync_outbox WHERE entity_type = ? AND entity_id = ?`,
			syncproto.EntityTypeScratchNote, ent.EntityID,
		); err != nil {
			return false, false, err
		}
		if !localDeleted.Valid {
			return true, true, nil
		}
		return false, false, nil
	}

	if ent.ScratchNote == nil {
		return false, false, nil
	}
	noteID := ent.ScratchNote.ID
	if noteID == "" {
		noteID = ent.EntityID
	}
	createdAt := ent.ScratchNote.CreatedAt
	if createdAt <= 0 {
		createdAt = ent.ClientUpdatedAt
	}
	cleanTitle := sanitizeScratchTitle(ent.ScratchNote.Title, 1)

	var localUpdated int64
	var localDeleted sql.NullInt64
	var localDev string
	qErr := tx.QueryRowContext(ctx,
		`SELECT updated_at, deleted_at, origin_device_id FROM scratch_notes WHERE id = ?`,
		noteID,
	).Scan(&localUpdated, &localDeleted, &localDev)
	if errors.Is(qErr, sql.ErrNoRows) {
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO scratch_notes(id, title, content, sort_order, created_at, updated_at, deleted_at, origin_device_id)
			VALUES (?, ?, ?, ?, ?, ?, NULL, ?)`,
			noteID, cleanTitle, ent.ScratchNote.Content, ent.ScratchNote.SortOrder, createdAt, ent.ClientUpdatedAt, ent.OriginDeviceID,
		); err != nil {
			return false, false, err
		}
	} else if qErr != nil {
		return false, false, qErr
	} else {
		hasOutbox, err := hasOutboxEntryTx(ctx, tx, syncproto.EntityTypeScratchNote, noteID)
		if err != nil {
			return false, false, err
		}
		if hasOutbox {
			localDev = localDeviceID
		}
		untouchedSeed := localUpdated <= 1
		if !untouchedSeed && !remoteWinsLWW(ent.ClientUpdatedAt, ent.OriginDeviceID, localUpdated, localDev, localDeviceID) {
			return false, false, nil
		}
		if _, err := tx.ExecContext(ctx, `
			UPDATE scratch_notes
			SET title = ?, content = ?, sort_order = ?, created_at = ?, updated_at = ?, deleted_at = NULL, origin_device_id = ?
			WHERE id = ?`,
			cleanTitle, ent.ScratchNote.Content, ent.ScratchNote.SortOrder, createdAt, ent.ClientUpdatedAt, ent.OriginDeviceID, noteID,
		); err != nil {
			return false, false, err
		}
	}

	if _, err := tx.ExecContext(ctx,
		`DELETE FROM sync_outbox WHERE entity_type = ? AND entity_id = ?`,
		syncproto.EntityTypeScratchNote, noteID,
	); err != nil {
		return false, false, err
	}
	return true, true, nil
}

func hideUntouchedSeedScratchNotesTx(ctx context.Context, tx *sql.Tx) {
	var realCount int
	if err := tx.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM scratch_notes WHERE deleted_at IS NULL AND updated_at > 1`,
	).Scan(&realCount); err != nil || realCount == 0 {
		return
	}
	_, _ = tx.ExecContext(ctx, `
		UPDATE scratch_notes
		SET deleted_at = 1
		WHERE deleted_at IS NULL
		  AND updated_at <= 1
		  AND content = ''
		  AND NOT EXISTS (
		      SELECT 1 FROM sync_outbox o
		      WHERE o.entity_type = ? AND o.entity_id = scratch_notes.id
		  )`,
		syncproto.EntityTypeScratchNote,
	)
}

func (s *SQLiteStore) FinalizeScratchNoteSnapshotReconciliation(
	ctx context.Context,
	prevLastSyncAt int64,
	aliveNoteIDs map[string]struct{},
	nowMs int64,
) (bool, error) {
	if prevLastSyncAt <= 0 {
		return false, nil
	}
	tx, err := s.writeDB.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()

	outboxRows, err := tx.QueryContext(ctx,
		`SELECT entity_id FROM sync_outbox WHERE entity_type = ?`,
		syncproto.EntityTypeScratchNote,
	)
	if err != nil {
		return false, err
	}
	outboxSet := make(map[string]struct{})
	for outboxRows.Next() {
		var eid string
		if scanErr := outboxRows.Scan(&eid); scanErr != nil {
			_ = outboxRows.Close()
			return false, scanErr
		}
		outboxSet[eid] = struct{}{}
	}
	if rowsErr := outboxRows.Err(); rowsErr != nil {
		_ = outboxRows.Close()
		return false, rowsErr
	}
	_ = outboxRows.Close()

	type localNote struct {
		id        string
		updatedAt int64
		createdAt int64
	}
	rows, err := tx.QueryContext(ctx, `
		SELECT id, updated_at, created_at
		FROM scratch_notes
		WHERE deleted_at IS NULL AND updated_at > 1`,
	)
	if err != nil {
		return false, err
	}
	var notes []localNote
	for rows.Next() {
		var n localNote
		if scanErr := rows.Scan(&n.id, &n.updatedAt, &n.createdAt); scanErr != nil {
			_ = rows.Close()
			return false, scanErr
		}
		notes = append(notes, n)
	}
	if rowsErr := rows.Err(); rowsErr != nil {
		_ = rows.Close()
		return false, rowsErr
	}
	_ = rows.Close()

	changed := false
	for _, n := range notes {
		if _, ok := aliveNoteIDs[n.id]; ok {
			continue
		}
		if _, queued := outboxSet[n.id]; queued {
			continue
		}
		if n.createdAt >= prevLastSyncAt {
			continue
		}
		nextTs := monotonicNextTs(nowMs, n.updatedAt)
		if _, err := tx.ExecContext(ctx,
			`UPDATE scratch_notes SET deleted_at = ?, updated_at = ? WHERE id = ?`,
			nextTs, nextTs, n.id,
		); err != nil {
			return false, err
		}
		changed = true
	}

	if err := tx.Commit(); err != nil {
		return false, err
	}
	return changed, nil
}

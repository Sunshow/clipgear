package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"clipgear/pkg/model"
	"clipgear/pkg/syncproto"
)

var (
	ErrPhraseSlotChanged  = errors.New("该槽位已更改。请保留草稿，重新选择槽位后再保存。")
	ErrInvalidPhraseSlot  = errors.New("phrase slot number must be between 1 and 10")
	ErrPhraseGroupMissing = errors.New("phrase group not found")
)

func (s *SQLiteStore) GetPhraseSlotContent(ctx context.Context, groupID string, slotNum int) (string, error) {
	var content string
	err := s.readDB.QueryRowContext(ctx, `
		SELECT ps.content FROM phrase_slots ps JOIN phrase_groups pg ON pg.id = ps.group_id
		WHERE ps.group_id = ? AND ps.slot_num = ? AND ps.deleted_at IS NULL AND pg.deleted_at IS NULL`,
		groupID, slotNum,
	).Scan(&content)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return content, err
}

// Keep in sync with model.NormalizePhraseEcho. The expression index also covers slots from older clients.
const phraseEchoSQL = `rtrim(replace(replace(ltrim(content, char(65279)), char(13,10), char(10)), char(13), char(10)), char(10))`

func (s *SQLiteStore) HasActivePhraseContent(ctx context.Context, content string) (bool, error) {
	norm := model.NormalizePhraseEcho(content)
	if strings.TrimSpace(norm) == "" {
		return false, nil
	}
	var dummy int
	err := s.readDB.QueryRowContext(ctx, `
		SELECT 1
		FROM phrase_slots ps
		JOIN phrase_groups pg ON pg.id = ps.group_id
		WHERE ps.deleted_at IS NULL
		  AND pg.deleted_at IS NULL
		  AND `+phraseEchoSQL+` = ?
		LIMIT 1`,
		norm,
	).Scan(&dummy)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

func buildEmptyPhraseSlots(groupID string) []model.PhraseSlot {
	slots := make([]model.PhraseSlot, model.PhraseSlotCount)
	for i := 0; i < model.PhraseSlotCount; i++ {
		slots[i] = model.PhraseSlot{
			GroupID: groupID,
			SlotNum: i + 1,
		}
	}
	return slots
}

func (s *SQLiteStore) ensureDefaultPhraseGroupIfEmpty(ctx context.Context) error {
	var total int
	if err := s.readDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM phrase_groups`).Scan(&total); err != nil {
		return err
	}
	if total > 0 {
		return nil
	}

	tx, err := s.writeDB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM phrase_groups`).Scan(&total); err != nil {
		return err
	}
	if total > 0 {
		return nil
	}

	if _, err := tx.ExecContext(ctx, `
		INSERT INTO phrase_groups(id, name, sort_order, created_at, updated_at, deleted_at, origin_device_id)
		VALUES (?, ?, 1, 1, 1, NULL, '')`,
		model.DefaultPhraseGroupID, "默认分组",
	); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *SQLiteStore) ListPhraseGroups(ctx context.Context) ([]model.PhraseGroup, error) {
	if err := s.ensureDefaultPhraseGroupIfEmpty(ctx); err != nil {
		return nil, err
	}

	gRows, err := s.readDB.QueryContext(ctx, `
		SELECT id, name, sort_order, created_at, updated_at
		FROM phrase_groups
		WHERE deleted_at IS NULL
		ORDER BY sort_order ASC, created_at ASC, id ASC`,
	)
	if err != nil {
		return nil, err
	}
	var groups []model.PhraseGroup
	idxByID := make(map[string]int)
	for gRows.Next() {
		var g model.PhraseGroup
		if scanErr := gRows.Scan(&g.ID, &g.Name, &g.SortOrder, &g.CreatedAt, &g.UpdatedAt); scanErr != nil {
			_ = gRows.Close()
			return nil, scanErr
		}
		g.Slots = buildEmptyPhraseSlots(g.ID)
		idxByID[g.ID] = len(groups)
		groups = append(groups, g)
	}
	if rowsErr := gRows.Err(); rowsErr != nil {
		_ = gRows.Close()
		return nil, rowsErr
	}
	_ = gRows.Close()

	if len(groups) == 0 {
		return []model.PhraseGroup{}, nil
	}

	sRows, err := s.readDB.QueryContext(ctx, `
		SELECT group_id, slot_num, title, content, updated_at
		FROM phrase_slots
		WHERE deleted_at IS NULL
		ORDER BY group_id ASC, slot_num ASC`,
	)
	if err != nil {
		return nil, err
	}
	defer sRows.Close()

	for sRows.Next() {
		var sl model.PhraseSlot
		if scanErr := sRows.Scan(&sl.GroupID, &sl.SlotNum, &sl.Title, &sl.Content, &sl.UpdatedAt); scanErr != nil {
			return nil, scanErr
		}
		if gIdx, ok := idxByID[sl.GroupID]; ok && sl.SlotNum >= 1 && sl.SlotNum <= model.PhraseSlotCount {
			groups[gIdx].Slots[sl.SlotNum-1] = sl
		}
	}
	if err := sRows.Err(); err != nil {
		return nil, err
	}
	return groups, nil
}

func (s *SQLiteStore) CreatePhraseGroup(ctx context.Context, id, name string, nowMs int64) (*model.PhraseGroup, error) {
	trimmedName := strings.TrimSpace(name)
	if trimmedName == "" {
		return nil, errors.New("phrase group name cannot be empty")
	}
	if strings.TrimSpace(id) == "" {
		var idErr error
		id, idErr = model.NewID()
		if idErr != nil {
			return nil, idErr
		}
	}
	if nowMs <= 0 {
		nowMs = time.Now().UnixMilli()
	}

	tx, err := s.writeDB.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	var maxOrder int
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(sort_order), 0) FROM phrase_groups WHERE deleted_at IS NULL`).Scan(&maxOrder); err != nil {
		return nil, err
	}
	order := maxOrder + 1

	bound, boundDeviceID, err := getSyncBoundDeviceTx(ctx, tx)
	if err != nil {
		return nil, err
	}

	if _, err := tx.ExecContext(ctx, `
		INSERT INTO phrase_groups(id, name, sort_order, created_at, updated_at, deleted_at, origin_device_id)
		VALUES (?, ?, ?, ?, ?, NULL, ?)`,
		id, trimmedName, order, nowMs, nowMs, boundDeviceID,
	); err != nil {
		return nil, err
	}
	if bound {
		if err := enqueueOutboxTx(ctx, tx, syncproto.EntityTypePhraseGroup, id, nowMs); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return &model.PhraseGroup{
		ID:        id,
		Name:      trimmedName,
		SortOrder: order,
		Slots:     buildEmptyPhraseSlots(id),
		CreatedAt: nowMs,
		UpdatedAt: nowMs,
	}, nil
}

func (s *SQLiteStore) RenamePhraseGroup(ctx context.Context, id, name string, nowMs int64) error {
	trimmedName := strings.TrimSpace(name)
	if trimmedName == "" {
		return errors.New("phrase group name cannot be empty")
	}
	if nowMs <= 0 {
		nowMs = time.Now().UnixMilli()
	}

	tx, err := s.writeDB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	var prevUpdated int64
	err = tx.QueryRowContext(ctx,
		`SELECT updated_at FROM phrase_groups WHERE id = ? AND deleted_at IS NULL`,
		id,
	).Scan(&prevUpdated)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrPhraseGroupMissing
	}
	if err != nil {
		return err
	}

	nextTs := monotonicNextTs(nowMs, prevUpdated)
	bound, boundDeviceID, err := getSyncBoundDeviceTx(ctx, tx)
	if err != nil {
		return err
	}

	if bound && boundDeviceID != "" {
		if _, err := tx.ExecContext(ctx,
			`UPDATE phrase_groups SET name = ?, updated_at = ?, origin_device_id = ? WHERE id = ? AND deleted_at IS NULL`,
			trimmedName, nextTs, boundDeviceID, id,
		); err != nil {
			return err
		}
	} else {
		if _, err := tx.ExecContext(ctx,
			`UPDATE phrase_groups SET name = ?, updated_at = ? WHERE id = ? AND deleted_at IS NULL`,
			trimmedName, nextTs, id,
		); err != nil {
			return err
		}
	}

	if bound {
		if err := enqueueOutboxTx(ctx, tx, syncproto.EntityTypePhraseGroup, id, nextTs); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *SQLiteStore) ReorderPhraseGroups(ctx context.Context, orderedIDs []string, nowMs int64) error {
	if len(orderedIDs) == 0 {
		return nil
	}
	if nowMs <= 0 {
		nowMs = time.Now().UnixMilli()
	}

	tx, err := s.writeDB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	bound, boundDeviceID, err := getSyncBoundDeviceTx(ctx, tx)
	if err != nil {
		return err
	}

	type curGroup struct {
		id        string
		sortOrder int
		updatedAt int64
	}
	rows, err := tx.QueryContext(ctx, `
		SELECT id, sort_order, updated_at
		FROM phrase_groups
		WHERE deleted_at IS NULL
		ORDER BY sort_order ASC, created_at ASC, id ASC`,
	)
	if err != nil {
		return err
	}
	var all []curGroup
	byID := make(map[string]curGroup)
	for rows.Next() {
		var g curGroup
		if scanErr := rows.Scan(&g.id, &g.sortOrder, &g.updatedAt); scanErr != nil {
			_ = rows.Close()
			return scanErr
		}
		all = append(all, g)
		byID[g.id] = g
	}
	if rowsErr := rows.Err(); rowsErr != nil {
		_ = rows.Close()
		return rowsErr
	}
	_ = rows.Close()

	seen := make(map[string]struct{}, len(all))
	finalOrder := make([]string, 0, len(all))
	for _, id := range orderedIDs {
		if _, exists := byID[id]; !exists {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		finalOrder = append(finalOrder, id)
	}
	for _, g := range all {
		if _, dup := seen[g.id]; !dup {
			finalOrder = append(finalOrder, g.id)
		}
	}

	for i, id := range finalOrder {
		newOrder := i + 1
		g := byID[id]
		if g.sortOrder == newOrder {
			continue
		}
		nextTs := monotonicNextTs(nowMs, g.updatedAt)
		if bound && boundDeviceID != "" {
			if _, err := tx.ExecContext(ctx,
				`UPDATE phrase_groups SET sort_order = ?, updated_at = ?, origin_device_id = ? WHERE id = ?`,
				newOrder, nextTs, boundDeviceID, id,
			); err != nil {
				return err
			}
		} else {
			if _, err := tx.ExecContext(ctx,
				`UPDATE phrase_groups SET sort_order = ?, updated_at = ? WHERE id = ?`,
				newOrder, nextTs, id,
			); err != nil {
				return err
			}
		}
		if bound {
			if err := enqueueOutboxTx(ctx, tx, syncproto.EntityTypePhraseGroup, id, nextTs); err != nil {
				return err
			}
		}
	}

	return tx.Commit()
}

func (s *SQLiteStore) DeletePhraseGroup(ctx context.Context, id string, nowMs int64) error {
	if nowMs <= 0 {
		nowMs = time.Now().UnixMilli()
	}

	tx, err := s.writeDB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	var prevUpdated int64
	err = tx.QueryRowContext(ctx,
		`SELECT updated_at FROM phrase_groups WHERE id = ? AND deleted_at IS NULL`,
		id,
	).Scan(&prevUpdated)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}

	nextTs := monotonicNextTs(nowMs, prevUpdated)
	bound, boundDeviceID, err := getSyncBoundDeviceTx(ctx, tx)
	if err != nil {
		return err
	}

	// 级联软删该分组下所有存活槽位并入队墓碑
	type slotMeta struct {
		slotNum   int
		updatedAt int64
	}
	sRows, err := tx.QueryContext(ctx,
		`SELECT slot_num, updated_at FROM phrase_slots WHERE group_id = ? AND deleted_at IS NULL`,
		id,
	)
	if err != nil {
		return err
	}
	var activeSlots []slotMeta
	for sRows.Next() {
		var sm slotMeta
		if scanErr := sRows.Scan(&sm.slotNum, &sm.updatedAt); scanErr != nil {
			_ = sRows.Close()
			return scanErr
		}
		activeSlots = append(activeSlots, sm)
	}
	if rowsErr := sRows.Err(); rowsErr != nil {
		_ = sRows.Close()
		return rowsErr
	}
	_ = sRows.Close()

	for _, sm := range activeSlots {
		slotTs := monotonicNextTs(nextTs, sm.updatedAt)
		if bound && boundDeviceID != "" {
			if _, err := tx.ExecContext(ctx, `
				UPDATE phrase_slots
				SET title = '', content = '', deleted_at = ?, updated_at = ?, origin_device_id = ?
				WHERE group_id = ? AND slot_num = ?`,
				slotTs, slotTs, boundDeviceID, id, sm.slotNum,
			); err != nil {
				return err
			}
		} else {
			if _, err := tx.ExecContext(ctx, `
				UPDATE phrase_slots
				SET title = '', content = '', deleted_at = ?, updated_at = ?
				WHERE group_id = ? AND slot_num = ?`,
				slotTs, slotTs, id, sm.slotNum,
			); err != nil {
				return err
			}
		}
		if bound {
			if err := enqueueOutboxTx(ctx, tx, syncproto.EntityTypePhraseSlot, syncproto.MakePhraseSlotEntityID(id, sm.slotNum), slotTs); err != nil {
				return err
			}
		}
	}

	if bound && boundDeviceID != "" {
		if _, err := tx.ExecContext(ctx,
			`UPDATE phrase_groups SET deleted_at = ?, updated_at = ?, origin_device_id = ? WHERE id = ? AND deleted_at IS NULL`,
			nextTs, nextTs, boundDeviceID, id,
		); err != nil {
			return err
		}
	} else {
		if _, err := tx.ExecContext(ctx,
			`UPDATE phrase_groups SET deleted_at = ?, updated_at = ? WHERE id = ? AND deleted_at IS NULL`,
			nextTs, nextTs, id,
		); err != nil {
			return err
		}
	}

	if bound {
		if err := enqueueOutboxTx(ctx, tx, syncproto.EntityTypePhraseGroup, id, nextTs); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func touchSeedGroupIfUntouchedTx(ctx context.Context, tx *sql.Tx, groupID string, groupUpdated int64, nowMs int64, bound bool, boundDeviceID string) error {
	if groupUpdated > 1 {
		return nil
	}
	nextGroupTs := monotonicNextTs(nowMs, groupUpdated)
	if bound && boundDeviceID != "" {
		if _, err := tx.ExecContext(ctx,
			`UPDATE phrase_groups SET updated_at = ?, origin_device_id = ? WHERE id = ? AND deleted_at IS NULL`,
			nextGroupTs, boundDeviceID, groupID,
		); err != nil {
			return err
		}
	} else {
		if _, err := tx.ExecContext(ctx,
			`UPDATE phrase_groups SET updated_at = ? WHERE id = ? AND deleted_at IS NULL`,
			nextGroupTs, groupID,
		); err != nil {
			return err
		}
	}
	if bound {
		return enqueueOutboxTx(ctx, tx, syncproto.EntityTypePhraseGroup, groupID, nextGroupTs)
	}
	return nil
}

func upsertOrClearPhraseSlotTx(
	ctx context.Context,
	tx *sql.Tx,
	groupID string,
	slotNum int,
	title, content string,
	nowMs int64,
	bound bool,
	boundDeviceID string,
) (*model.PhraseSlot, error) {
	trimmedTitle := strings.TrimSpace(title)
	if strings.TrimSpace(content) == "" {
		var prevUpdated int64
		var prevDeleted sql.NullInt64
		err := tx.QueryRowContext(ctx,
			`SELECT updated_at, deleted_at FROM phrase_slots WHERE group_id = ? AND slot_num = ?`,
			groupID, slotNum,
		).Scan(&prevUpdated, &prevDeleted)
		if errors.Is(err, sql.ErrNoRows) || prevDeleted.Valid {
			return &model.PhraseSlot{GroupID: groupID, SlotNum: slotNum}, nil
		}
		if err != nil {
			return nil, err
		}
		nextTs := monotonicNextTs(nowMs, prevUpdated)
		if bound && boundDeviceID != "" {
			if _, err := tx.ExecContext(ctx, `
				UPDATE phrase_slots
				SET title = '', content = '', deleted_at = ?, updated_at = ?, origin_device_id = ?
				WHERE group_id = ? AND slot_num = ?`,
				nextTs, nextTs, boundDeviceID, groupID, slotNum,
			); err != nil {
				return nil, err
			}
		} else {
			if _, err := tx.ExecContext(ctx, `
				UPDATE phrase_slots
				SET title = '', content = '', deleted_at = ?, updated_at = ?
				WHERE group_id = ? AND slot_num = ?`,
				nextTs, nextTs, groupID, slotNum,
			); err != nil {
				return nil, err
			}
		}
		if bound {
			if err := enqueueOutboxTx(ctx, tx, syncproto.EntityTypePhraseSlot, syncproto.MakePhraseSlotEntityID(groupID, slotNum), nextTs); err != nil {
				return nil, err
			}
		}
		return &model.PhraseSlot{GroupID: groupID, SlotNum: slotNum, UpdatedAt: nextTs}, nil
	}

	var entryID, replacesEntryID string
	var createdAt, prevUpdated int64
	var deleted sql.NullInt64
	err := tx.QueryRowContext(ctx,
		`SELECT entry_id, created_at, updated_at, replaces_entry_id, deleted_at FROM phrase_slots WHERE group_id = ? AND slot_num = ?`,
		groupID, slotNum,
	).Scan(&entryID, &createdAt, &prevUpdated, &replacesEntryID, &deleted)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	nextTs := monotonicNextTs(nowMs, prevUpdated)
	if errors.Is(err, sql.ErrNoRows) || deleted.Valid {
		if deleted.Valid {
			replacesEntryID = phraseEntryKey(entryID, createdAt)
		}
		entryID, err = model.NewID()
		if err != nil {
			return nil, err
		}
		createdAt = nextTs
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO phrase_slots(group_id, slot_num, entry_id, replaces_entry_id, title, content, created_at, updated_at, origin_device_id)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(group_id, slot_num) DO UPDATE SET
			entry_id = excluded.entry_id, replaces_entry_id = excluded.replaces_entry_id, title = excluded.title, content = excluded.content,
			created_at = excluded.created_at, updated_at = excluded.updated_at, deleted_at = NULL,
			origin_device_id = COALESCE(NULLIF(excluded.origin_device_id, ''), phrase_slots.origin_device_id)`,
		groupID, slotNum, entryID, replacesEntryID, trimmedTitle, content, createdAt, nextTs, boundDeviceID,
	); err != nil {
		return nil, err
	}

	if bound {
		if err := enqueueOutboxTx(ctx, tx, syncproto.EntityTypePhraseSlot, syncproto.MakePhraseSlotEntityID(groupID, slotNum), nextTs); err != nil {
			return nil, err
		}
	}
	return &model.PhraseSlot{
		GroupID:   groupID,
		SlotNum:   slotNum,
		Title:     trimmedTitle,
		Content:   content,
		UpdatedAt: nextTs,
	}, nil
}

func (s *SQLiteStore) UpsertPhraseSlot(ctx context.Context, groupID string, slotNum int, title, content string, nowMs int64, observed ...model.PhraseSlot) (*model.PhraseSlot, error) {
	if slotNum < 1 || slotNum > model.PhraseSlotCount {
		return nil, ErrInvalidPhraseSlot
	}
	if nowMs <= 0 {
		nowMs = time.Now().UnixMilli()
	}

	tx, err := s.writeDB.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	var groupUpdated int64
	if err := tx.QueryRowContext(ctx,
		`SELECT updated_at FROM phrase_groups WHERE id = ? AND deleted_at IS NULL`,
		groupID,
	).Scan(&groupUpdated); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrPhraseGroupMissing
		}
		return nil, err
	}

	if len(observed) > 0 {
		current := model.PhraseSlot{GroupID: groupID, SlotNum: slotNum}
		err := tx.QueryRowContext(ctx, `
			SELECT title, content, updated_at FROM phrase_slots
			WHERE group_id = ? AND slot_num = ? AND deleted_at IS NULL`, groupID, slotNum).
			Scan(&current.Title, &current.Content, &current.UpdatedAt)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
		if current != observed[0] {
			return nil, ErrPhraseSlotChanged
		}
	}

	bound, boundDeviceID, err := getSyncBoundDeviceTx(ctx, tx)
	if err != nil {
		return nil, err
	}

	if strings.TrimSpace(content) != "" {
		if err := touchSeedGroupIfUntouchedTx(ctx, tx, groupID, groupUpdated, nowMs, bound, boundDeviceID); err != nil {
			return nil, err
		}
	}

	out, err := upsertOrClearPhraseSlotTx(ctx, tx, groupID, slotNum, title, content, nowMs, bound, boundDeviceID)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *SQLiteStore) ClearPhraseSlot(ctx context.Context, groupID string, slotNum int, nowMs int64) error {
	_, err := s.UpsertPhraseSlot(ctx, groupID, slotNum, "", "", nowMs)
	if errors.Is(err, ErrPhraseGroupMissing) {
		return nil
	}
	return err
}

func (s *SQLiteStore) SwapPhraseSlots(ctx context.Context, groupID string, slotA, slotB int, nowMs int64) error {
	if slotA < 1 || slotA > model.PhraseSlotCount || slotB < 1 || slotB > model.PhraseSlotCount {
		return ErrInvalidPhraseSlot
	}
	if slotA == slotB {
		return nil
	}
	if nowMs <= 0 {
		nowMs = time.Now().UnixMilli()
	}

	tx, err := s.writeDB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	var groupUpdated int64
	if err := tx.QueryRowContext(ctx,
		`SELECT updated_at FROM phrase_groups WHERE id = ? AND deleted_at IS NULL`,
		groupID,
	).Scan(&groupUpdated); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrPhraseGroupMissing
		}
		return err
	}

	readActiveSlot := func(n int) (title, content string, err error) {
		var deleted sql.NullInt64
		qErr := tx.QueryRowContext(ctx,
			`SELECT title, content, deleted_at FROM phrase_slots WHERE group_id = ? AND slot_num = ?`,
			groupID, n,
		).Scan(&title, &content, &deleted)
		if errors.Is(qErr, sql.ErrNoRows) || deleted.Valid {
			return "", "", nil
		}
		if qErr != nil {
			return "", "", qErr
		}
		return title, content, nil
	}

	titleA, contentA, err := readActiveSlot(slotA)
	if err != nil {
		return err
	}
	titleB, contentB, err := readActiveSlot(slotB)
	if err != nil {
		return err
	}
	if titleA == titleB && contentA == contentB {
		return nil
	}

	bound, boundDeviceID, err := getSyncBoundDeviceTx(ctx, tx)
	if err != nil {
		return err
	}
	if err := touchSeedGroupIfUntouchedTx(ctx, tx, groupID, groupUpdated, nowMs, bound, boundDeviceID); err != nil {
		return err
	}

	if _, err := upsertOrClearPhraseSlotTx(ctx, tx, groupID, slotA, titleB, contentB, nowMs, bound, boundDeviceID); err != nil {
		return fmt.Errorf("swap target slot %d: %w", slotA, err)
	}
	if _, err := upsertOrClearPhraseSlotTx(ctx, tx, groupID, slotB, titleA, contentA, nowMs, bound, boundDeviceID); err != nil {
		return fmt.Errorf("swap target slot %d: %w", slotB, err)
	}
	return tx.Commit()
}

func (s *SQLiteStore) FinalizePhraseSnapshotReconciliation(
	ctx context.Context,
	prevLastSyncAt int64,
	aliveGroupIDs map[string]struct{},
	aliveSlotIDs map[string]struct{},
	nowMs int64,
) (bool, error) {
	tx, err := s.writeDB.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()

	if nowMs <= 0 {
		nowMs = time.Now().UnixMilli()
	}

	obRows, err := tx.QueryContext(ctx, `SELECT entity_type, entity_id FROM sync_outbox`)
	if err != nil {
		return false, err
	}
	outboxSet := make(map[string]struct{})
	for obRows.Next() {
		var et, eid string
		if scanErr := obRows.Scan(&et, &eid); scanErr != nil {
			_ = obRows.Close()
			return false, scanErr
		}
		outboxSet[et+"|"+eid] = struct{}{}
	}
	if rowsErr := obRows.Err(); rowsErr != nil {
		_ = obRows.Close()
		return false, rowsErr
	}
	_ = obRows.Close()

	changed := false

	type localGrp struct {
		id        string
		updatedAt int64
		createdAt int64
	}
	gRows, err := tx.QueryContext(ctx, `SELECT id, updated_at, created_at FROM phrase_groups WHERE deleted_at IS NULL`)
	if err != nil {
		return false, err
	}
	var grps []localGrp
	for gRows.Next() {
		var g localGrp
		if scanErr := gRows.Scan(&g.id, &g.updatedAt, &g.createdAt); scanErr != nil {
			_ = gRows.Close()
			return false, scanErr
		}
		grps = append(grps, g)
	}
	if rowsErr := gRows.Err(); rowsErr != nil {
		_ = gRows.Close()
		return false, rowsErr
	}
	_ = gRows.Close()

	for _, g := range grps {
		if _, ok := aliveGroupIDs[g.id]; ok {
			continue
		}
		if _, queued := outboxSet[syncproto.EntityTypePhraseGroup+"|"+g.id]; queued {
			continue
		}
		// 若为未修改过的空种子组但云端已有其他存活分组，则对账隐藏该空种子组；若云端没有任何快捷短语分组则保留它
		if g.id == model.DefaultPhraseGroupID && g.updatedAt <= 1 && len(aliveGroupIDs) == 0 {
			continue
		}
		if g.createdAt >= prevLastSyncAt && !(g.id == model.DefaultPhraseGroupID && g.updatedAt <= 1 && len(aliveGroupIDs) > 0) {
			continue
		}
		nextTs := monotonicNextTs(nowMs, g.updatedAt)
		if _, err := tx.ExecContext(ctx, `UPDATE phrase_groups SET deleted_at = ?, updated_at = ? WHERE id = ?`, nextTs, nextTs, g.id); err != nil {
			return false, err
		}
		changed = true
	}

	type localSlot struct {
		groupID   string
		slotNum   int
		updatedAt int64
		createdAt int64
	}
	sRows, err := tx.QueryContext(ctx, `SELECT group_id, slot_num, updated_at, created_at FROM phrase_slots WHERE deleted_at IS NULL`)
	if err != nil {
		return false, err
	}
	var slots []localSlot
	for sRows.Next() {
		var sl localSlot
		if scanErr := sRows.Scan(&sl.groupID, &sl.slotNum, &sl.updatedAt, &sl.createdAt); scanErr != nil {
			_ = sRows.Close()
			return false, scanErr
		}
		slots = append(slots, sl)
	}
	if rowsErr := sRows.Err(); rowsErr != nil {
		_ = sRows.Close()
		return false, rowsErr
	}
	_ = sRows.Close()

	for _, sl := range slots {
		eid := syncproto.MakePhraseSlotEntityID(sl.groupID, sl.slotNum)
		if _, ok := aliveSlotIDs[eid]; ok {
			continue
		}
		if _, queued := outboxSet[syncproto.EntityTypePhraseSlot+"|"+eid]; queued {
			continue
		}
		if sl.createdAt >= prevLastSyncAt {
			continue
		}
		nextTs := monotonicNextTs(nowMs, sl.updatedAt)
		if _, err := tx.ExecContext(ctx,
			`UPDATE phrase_slots SET title = '', content = '', deleted_at = ?, updated_at = ? WHERE group_id = ? AND slot_num = ?`,
			nextTs, nextTs, sl.groupID, sl.slotNum,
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

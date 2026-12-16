package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"
	"unicode/utf8"

	"clipgear/pkg/model"
	"clipgear/pkg/syncproto"
)

func insertFormatsTx(ctx context.Context, tx *sql.Tx, itemID string, formats []FormatRecord) error {
	for _, f := range formats {
		var blobHash sql.NullString
		if f.BlobHash != "" {
			blobHash = sql.NullString{String: f.BlobHash, Valid: true}
		}
		var inlineData any
		if f.InlineData != nil {
			inlineData = f.InlineData
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO clip_formats(item_id, uti_type, byte_size, inline_data, blob_hash) VALUES (?, ?, ?, ?, ?)`,
			itemID, f.UTIType, f.ByteSize, inlineData, blobHash,
		); err != nil {
			return fmt.Errorf("insert format %s: %w", f.UTIType, err)
		}
	}
	return nil
}

func (s *SQLiteStore) UpsertClipItem(ctx context.Context, rec UpsertRecord) (string, bool, error) {
	tx, err := s.writeDB.BeginTx(ctx, nil)
	if err != nil {
		return "", false, err
	}
	defer func() { _ = tx.Rollback() }()

	bound, boundDeviceID, err := getSyncBoundDeviceTx(ctx, tx)
	if err != nil {
		return "", false, err
	}
	devID := rec.DeviceID
	if devID == "" && bound {
		devID = boundDeviceID
	}

	var existingID string
	var prevUpdated int64
	err = tx.QueryRowContext(ctx,
		`SELECT id, updated_at FROM clip_items WHERE content_hash = ? AND deleted_at IS NULL`,
		rec.ContentHash,
	).Scan(&existingID, &prevUpdated)

	if err == nil {
		nextTs := monotonicNextTs(rec.NowMs, prevUpdated)
		if _, err := tx.ExecContext(ctx, `
			UPDATE clip_items
			SET primary_type = ?, plain_text = ?, char_count = ?, byte_size = ?, preview_meta = ?,
			    source_app_id = ?, source_app_name = ?, copy_count = copy_count + 1,
			    last_copied_at = ?, updated_at = ?,
			    device_id = CASE WHEN ? != '' THEN ? ELSE device_id END
			WHERE id = ?`,
			string(rec.PrimaryType), rec.PlainText, rec.CharCount, rec.ByteSize, rec.PreviewMeta,
			rec.SourceAppID, rec.SourceAppName, rec.NowMs, nextTs,
			devID, devID, existingID,
		); err != nil {
			return "", false, err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM clip_formats WHERE item_id = ?`, existingID); err != nil {
			return "", false, err
		}
		if err := insertFormatsTx(ctx, tx, existingID, rec.Formats); err != nil {
			return "", false, err
		}
		if bound && isSyncableItem(string(rec.PrimaryType), rec.SourceAppID, rec.PreviewMeta) {
			if err := enqueueOutboxTx(ctx, tx, syncproto.EntityTypeClipItem, existingID, nextTs); err != nil {
				return "", false, err
			}
		}
		if err := tx.Commit(); err != nil {
			return "", false, err
		}
		return existingID, true, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return "", false, err
	}

	if _, err := tx.ExecContext(ctx, `
		INSERT INTO clip_items(
			id, content_hash, primary_type, plain_text, char_count, byte_size, preview_meta,
			source_app_id, source_app_name, is_pinned, copy_count, last_copied_at, created_at, updated_at, device_id
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 0, 1, ?, ?, ?, ?)`,
		rec.ID, rec.ContentHash, string(rec.PrimaryType), rec.PlainText, rec.CharCount, rec.ByteSize, rec.PreviewMeta,
		rec.SourceAppID, rec.SourceAppName, rec.NowMs, rec.NowMs, rec.NowMs, devID,
	); err != nil {
		return "", false, err
	}
	if err := insertFormatsTx(ctx, tx, rec.ID, rec.Formats); err != nil {
		return "", false, err
	}
	if bound && isSyncableItem(string(rec.PrimaryType), rec.SourceAppID, rec.PreviewMeta) {
		if err := enqueueOutboxTx(ctx, tx, syncproto.EntityTypeClipItem, rec.ID, rec.NowMs); err != nil {
			return "", false, err
		}
	}
	if err := tx.Commit(); err != nil {
		return "", false, err
	}
	return rec.ID, false, nil
}

func (s *SQLiteStore) UpdateThumbReady(ctx context.Context, itemID string, previewMetaJSON string) error {
	tx, err := s.writeDB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	var prevUpdated int64
	var pType, appID string
	err = tx.QueryRowContext(ctx,
		`SELECT updated_at, primary_type, source_app_id FROM clip_items WHERE id = ? AND deleted_at IS NULL`,
		itemID,
	).Scan(&prevUpdated, &pType, &appID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}

	nextTs := monotonicNextTs(time.Now().UnixMilli(), prevUpdated)
	if _, err := tx.ExecContext(ctx,
		`UPDATE clip_items SET preview_meta = ?, updated_at = ? WHERE id = ? AND deleted_at IS NULL`,
		previewMetaJSON, nextTs, itemID,
	); err != nil {
		return err
	}

	bound, _, err := getSyncBoundDeviceTx(ctx, tx)
	if err != nil {
		return err
	}
	if bound && isSyncableItem(pType, appID, previewMetaJSON) {
		if err := enqueueOutboxTx(ctx, tx, syncproto.EntityTypeClipItem, itemID, nextTs); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *SQLiteStore) MarkRemoteThumbReady(ctx context.Context, itemID string) error {
	tx, err := s.writeDB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	var rawMeta string
	err = tx.QueryRowContext(ctx,
		`SELECT preview_meta FROM clip_items WHERE id = ? AND deleted_at IS NULL`,
		itemID,
	).Scan(&rawMeta)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}

	metaMap := make(map[string]any)
	if rawMeta != "" {
		if unmarshalErr := json.Unmarshal([]byte(rawMeta), &metaMap); unmarshalErr != nil || metaMap == nil {
			metaMap = make(map[string]any)
		}
	}
	metaMap["thumbReady"] = true
	metaBytes, err := json.Marshal(metaMap)
	if err != nil {
		return err
	}

	if _, err := tx.ExecContext(ctx,
		`UPDATE clip_items SET preview_meta = ? WHERE id = ? AND deleted_at IS NULL`,
		string(metaBytes), itemID,
	); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *SQLiteStore) GetItemByID(ctx context.Context, id string) (*model.ClipItemDetail, []FormatRecord, error) {
	var d model.ClipItemDetail
	var pType string
	var pinnedInt, favInt int
	err := s.readDB.QueryRowContext(ctx, `
		SELECT id, content_hash, primary_type, plain_text, char_count, byte_size, preview_meta,
		       source_app_id, source_app_name, is_pinned, is_favorite, note, copy_count, last_copied_at, created_at
		FROM clip_items
		WHERE id = ? AND deleted_at IS NULL`, id,
	).Scan(
		&d.ID, &d.ContentHash, &pType, &d.PlainText, &d.CharCount, &d.ByteSize, &d.PreviewMeta,
		&d.SourceAppID, &d.SourceAppName, &pinnedInt, &favInt, &d.Note, &d.CopyCount, &d.LastCopiedAt, &d.CreatedAt,
	)
	if err != nil {
		return nil, nil, err
	}
	d.PrimaryType = model.PrimaryType(pType)
	d.IsPinned = pinnedInt == 1
	d.IsFavorite = favInt == 1
	d.Snippet, d.Truncated = model.MakeSnippet(d.PlainText, model.MaxSnippetRunes)

	colIDs, err := s.queryItemCollectionIDs(ctx, id)
	if err != nil {
		return nil, nil, err
	}
	d.CollectionIDs = colIDs

	rows, err := s.readDB.QueryContext(ctx,
		`SELECT uti_type, byte_size, inline_data, COALESCE(blob_hash, '') FROM clip_formats WHERE item_id = ? ORDER BY id ASC`,
		id,
	)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()

	var formats []FormatRecord
	for rows.Next() {
		var f FormatRecord
		if err := rows.Scan(&f.UTIType, &f.ByteSize, &f.InlineData, &f.BlobHash); err != nil {
			return nil, nil, err
		}
		formats = append(formats, f)
	}
	return &d, formats, rows.Err()
}

func (s *SQLiteStore) UpdateItemText(
	ctx context.Context,
	id string,
	newText string,
	newHash string,
	newType model.PrimaryType,
	newMeta string,
	newFormat FormatRecord,
	nowMs int64,
) (string, error) {
	tx, err := s.writeDB.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback() }()

	// 先校验目标条目存在且处于未软删除活跃态，并读取旧 updated_at 与 source_app_id
	var targetPrevUpdated int64
	var targetAppID string
	if err := tx.QueryRowContext(ctx,
		`SELECT updated_at, source_app_id FROM clip_items WHERE id = ? AND deleted_at IS NULL`,
		id,
	).Scan(&targetPrevUpdated, &targetAppID); err != nil {
		return "", err
	}

	nextTs := monotonicNextTs(nowMs, targetPrevUpdated)

	var conflictID string
	var conflictPinned, conflictFav int
	var conflictNote string
	var conflictPrevUpdated int64
	var conflictType, conflictAppID, conflictMeta string
	err = tx.QueryRowContext(ctx,
		`SELECT id, is_pinned, is_favorite, note, updated_at, primary_type, source_app_id, preview_meta
		 FROM clip_items
		 WHERE content_hash = ? AND id != ? AND deleted_at IS NULL`,
		newHash, id,
	).Scan(&conflictID, &conflictPinned, &conflictFav, &conflictNote, &conflictPrevUpdated, &conflictType, &conflictAppID, &conflictMeta)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}

	bound, boundDeviceID, err := getSyncBoundDeviceTx(ctx, tx)
	if err != nil {
		return "", err
	}
	idSyncable := isSyncableItem(string(newType), targetAppID, newMeta)

	if conflictID != "" {
		if cTs := monotonicNextTs(nowMs, conflictPrevUpdated); cTs > nextTs {
			nextTs = cTs
		}

		type migratedCol struct {
			colID   string
			addedAt int64
		}
		var conflictCols []migratedCol
		if bound {
			cRows, qErr := tx.QueryContext(ctx, `
				SELECT ci.collection_id, ci.added_at
				FROM collection_items ci
				JOIN collections c ON c.id = ci.collection_id
				WHERE ci.item_id = ? AND c.deleted_at IS NULL`,
				conflictID,
			)
			if qErr != nil {
				return "", qErr
			}
			for cRows.Next() {
				var mc migratedCol
				if scanErr := cRows.Scan(&mc.colID, &mc.addedAt); scanErr != nil {
					_ = cRows.Close()
					return "", scanErr
				}
				conflictCols = append(conflictCols, mc)
			}
			if rowsErr := cRows.Err(); rowsErr != nil {
				_ = cRows.Close()
				return "", rowsErr
			}
			_ = cRows.Close()
		}

		if _, err := tx.ExecContext(ctx, `
			INSERT OR IGNORE INTO collection_items(collection_id, item_id, added_at)
			SELECT collection_id, ?, added_at FROM collection_items WHERE item_id = ?`,
			id, conflictID,
		); err != nil {
			return "", err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM collection_items WHERE item_id = ?`, conflictID); err != nil {
			return "", err
		}
		if _, err := tx.ExecContext(ctx,
			`UPDATE clip_items SET deleted_at = ?, updated_at = ? WHERE id = ?`,
			nextTs, nextTs, conflictID,
		); err != nil {
			return "", err
		}

		if bound {
			conflictSyncable := isSyncableItem(conflictType, conflictAppID, conflictMeta)
			if conflictSyncable {
				if err := enqueueOutboxTx(ctx, tx, syncproto.EntityTypeClipItem, conflictID, nextTs); err != nil {
					return "", err
				}
				for _, mc := range conflictCols {
					delTs := nextTs
					linkTs, linkErr := upsertSyncCollectionLinkTx(ctx, tx, mc.colID, conflictID, mc.addedAt, &delTs, nextTs, boundDeviceID)
					if linkErr != nil {
						return "", linkErr
					}
					if err := enqueueOutboxTx(ctx, tx, syncproto.EntityTypeCollectionItem, syncproto.MakeCollectionItemEntityID(mc.colID, conflictID), linkTs); err != nil {
						return "", err
					}
				}
			}
			if idSyncable {
				for _, mc := range conflictCols {
					var targetAddedAt int64
					if scanErr := tx.QueryRowContext(ctx,
						`SELECT added_at FROM collection_items WHERE collection_id = ? AND item_id = ?`,
						mc.colID, id,
					).Scan(&targetAddedAt); scanErr != nil {
						targetAddedAt = mc.addedAt
					}
					linkTs, linkErr := upsertSyncCollectionLinkTx(ctx, tx, mc.colID, id, targetAddedAt, nil, nextTs, boundDeviceID)
					if linkErr != nil {
						return "", linkErr
					}
					if err := enqueueOutboxTx(ctx, tx, syncproto.EntityTypeCollectionItem, syncproto.MakeCollectionItemEntityID(mc.colID, id), linkTs); err != nil {
						return "", err
					}
				}
			}
		}
	}

	if _, err := tx.ExecContext(ctx, `
		UPDATE clip_items
		SET plain_text = ?, char_count = ?, byte_size = ?, content_hash = ?,
		    primary_type = ?, preview_meta = ?,
		    is_pinned = CASE WHEN is_pinned = 1 OR ? = 1 THEN 1 ELSE 0 END,
		    is_favorite = CASE WHEN is_favorite = 1 OR ? = 1 THEN 1 ELSE 0 END,
		    note = CASE WHEN note != '' THEN note ELSE ? END,
		    updated_at = ?
		WHERE id = ? AND deleted_at IS NULL`,
		newText, utf8.RuneCountInString(newText), newFormat.ByteSize, newHash,
		string(newType), newMeta, conflictPinned, conflictFav, conflictNote, nextTs, id,
	); err != nil {
		return "", err
	}

	if _, err := tx.ExecContext(ctx, `DELETE FROM clip_formats WHERE item_id = ?`, id); err != nil {
		return "", err
	}
	if err := insertFormatsTx(ctx, tx, id, []FormatRecord{newFormat}); err != nil {
		return "", err
	}
	if bound && idSyncable {
		if err := enqueueOutboxTx(ctx, tx, syncproto.EntityTypeClipItem, id, nextTs); err != nil {
			return "", err
		}
	}
	if err := tx.Commit(); err != nil {
		return "", err
	}
	return id, nil
}

func (s *SQLiteStore) SetPinned(ctx context.Context, id string, pinned bool, nowMs int64) error {
	val := 0
	if pinned {
		val = 1
	}

	tx, err := s.writeDB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	var prevUpdated int64
	var pType, appID, rawMeta string
	err = tx.QueryRowContext(ctx,
		`SELECT updated_at, primary_type, source_app_id, preview_meta FROM clip_items WHERE id = ? AND deleted_at IS NULL`,
		id,
	).Scan(&prevUpdated, &pType, &appID, &rawMeta)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}

	nextTs := monotonicNextTs(nowMs, prevUpdated)
	if _, err := tx.ExecContext(ctx,
		`UPDATE clip_items SET is_pinned = ?, updated_at = ? WHERE id = ? AND deleted_at IS NULL`,
		val, nextTs, id,
	); err != nil {
		return err
	}
	bound, _, err := getSyncBoundDeviceTx(ctx, tx)
	if err != nil {
		return err
	}
	if bound && isSyncableItem(pType, appID, rawMeta) {
		if err := enqueueOutboxTx(ctx, tx, syncproto.EntityTypeClipItem, id, nextTs); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *SQLiteStore) SetFavorite(ctx context.Context, id string, favorite bool, nowMs int64) error {
	val := 0
	if favorite {
		val = 1
	}

	tx, err := s.writeDB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	var prevUpdated int64
	var pType, appID, rawMeta string
	err = tx.QueryRowContext(ctx,
		`SELECT updated_at, primary_type, source_app_id, preview_meta FROM clip_items WHERE id = ? AND deleted_at IS NULL`,
		id,
	).Scan(&prevUpdated, &pType, &appID, &rawMeta)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}

	nextTs := monotonicNextTs(nowMs, prevUpdated)
	if _, err := tx.ExecContext(ctx,
		`UPDATE clip_items SET is_favorite = ?, updated_at = ? WHERE id = ? AND deleted_at IS NULL`,
		val, nextTs, id,
	); err != nil {
		return err
	}
	bound, _, err := getSyncBoundDeviceTx(ctx, tx)
	if err != nil {
		return err
	}
	if bound && isSyncableItem(pType, appID, rawMeta) {
		if err := enqueueOutboxTx(ctx, tx, syncproto.EntityTypeClipItem, id, nextTs); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *SQLiteStore) UpdateItemNote(ctx context.Context, id string, note string, nowMs int64) error {
	tx, err := s.writeDB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	var prevUpdated int64
	var pType, appID, rawMeta string
	err = tx.QueryRowContext(ctx,
		`SELECT updated_at, primary_type, source_app_id, preview_meta FROM clip_items WHERE id = ? AND deleted_at IS NULL`,
		id,
	).Scan(&prevUpdated, &pType, &appID, &rawMeta)
	if err != nil {
		return err
	}

	nextTs := monotonicNextTs(nowMs, prevUpdated)
	if _, err := tx.ExecContext(ctx,
		`UPDATE clip_items SET note = ?, updated_at = ? WHERE id = ? AND deleted_at IS NULL`,
		note, nextTs, id,
	); err != nil {
		return err
	}
	bound, _, err := getSyncBoundDeviceTx(ctx, tx)
	if err != nil {
		return err
	}
	if bound && isSyncableItem(pType, appID, rawMeta) {
		if err := enqueueOutboxTx(ctx, tx, syncproto.EntityTypeClipItem, id, nextTs); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *SQLiteStore) TouchCopiedAt(ctx context.Context, id string, nowMs int64) error {
	tx, err := s.writeDB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	var prevUpdated int64
	var pType, appID, rawMeta string
	err = tx.QueryRowContext(ctx,
		`SELECT updated_at, primary_type, source_app_id, preview_meta FROM clip_items WHERE id = ? AND deleted_at IS NULL`,
		id,
	).Scan(&prevUpdated, &pType, &appID, &rawMeta)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}

	nextTs := monotonicNextTs(nowMs, prevUpdated)
	if _, err := tx.ExecContext(ctx,
		`UPDATE clip_items SET last_copied_at = ?, updated_at = ? WHERE id = ? AND deleted_at IS NULL`,
		nowMs, nextTs, id,
	); err != nil {
		return err
	}
	bound, _, err := getSyncBoundDeviceTx(ctx, tx)
	if err != nil {
		return err
	}
	if bound && isSyncableItem(pType, appID, rawMeta) {
		if err := enqueueOutboxTx(ctx, tx, syncproto.EntityTypeClipItem, id, nextTs); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *SQLiteStore) SoftDeleteItem(ctx context.Context, id string, nowMs int64) error {
	tx, err := s.writeDB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	var prevUpdated int64
	var pType, appID, rawMeta string
	err = tx.QueryRowContext(ctx,
		`SELECT updated_at, primary_type, source_app_id, preview_meta FROM clip_items WHERE id = ? AND deleted_at IS NULL`,
		id,
	).Scan(&prevUpdated, &pType, &appID, &rawMeta)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}

	nextTs := monotonicNextTs(nowMs, prevUpdated)
	if _, err := tx.ExecContext(ctx,
		`UPDATE clip_items SET deleted_at = ?, updated_at = ? WHERE id = ? AND deleted_at IS NULL`,
		nextTs, nextTs, id,
	); err != nil {
		return err
	}
	bound, _, err := getSyncBoundDeviceTx(ctx, tx)
	if err != nil {
		return err
	}
	if bound && isSyncableItem(pType, appID, rawMeta) {
		if err := enqueueOutboxTx(ctx, tx, syncproto.EntityTypeClipItem, id, nextTs); err != nil {
			return err
		}
	}
	return tx.Commit()
}

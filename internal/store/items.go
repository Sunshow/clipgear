package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"unicode/utf8"

	"clipgear/pkg/model"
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

	var existingID string
	err = tx.QueryRowContext(ctx,
		`SELECT id FROM clip_items WHERE content_hash = ? AND deleted_at IS NULL`,
		rec.ContentHash,
	).Scan(&existingID)

	if err == nil {
		if _, err := tx.ExecContext(ctx, `
			UPDATE clip_items
			SET primary_type = ?, plain_text = ?, char_count = ?, byte_size = ?, preview_meta = ?,
			    source_app_id = ?, source_app_name = ?, copy_count = copy_count + 1,
			    last_copied_at = ?, updated_at = ?
			WHERE id = ?`,
			string(rec.PrimaryType), rec.PlainText, rec.CharCount, rec.ByteSize, rec.PreviewMeta,
			rec.SourceAppID, rec.SourceAppName, rec.NowMs, rec.NowMs, existingID,
		); err != nil {
			return "", false, err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM clip_formats WHERE item_id = ?`, existingID); err != nil {
			return "", false, err
		}
		if err := insertFormatsTx(ctx, tx, existingID, rec.Formats); err != nil {
			return "", false, err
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
		rec.SourceAppID, rec.SourceAppName, rec.NowMs, rec.NowMs, rec.NowMs, rec.DeviceID,
	); err != nil {
		return "", false, err
	}
	if err := insertFormatsTx(ctx, tx, rec.ID, rec.Formats); err != nil {
		return "", false, err
	}
	if err := tx.Commit(); err != nil {
		return "", false, err
	}
	return rec.ID, false, nil
}

func (s *SQLiteStore) UpdateThumbReady(ctx context.Context, itemID string, previewMetaJSON string) error {
	_, err := s.writeDB.ExecContext(ctx,
		`UPDATE clip_items SET preview_meta = ? WHERE id = ? AND deleted_at IS NULL`,
		previewMetaJSON, itemID,
	)
	return err
}

func (s *SQLiteStore) GetItemByID(ctx context.Context, id string) (*model.ClipItemDetail, []FormatRecord, error) {
	var d model.ClipItemDetail
	var pType string
	var pinnedInt int
	err := s.readDB.QueryRowContext(ctx, `
		SELECT id, primary_type, plain_text, char_count, byte_size, preview_meta,
		       source_app_id, source_app_name, is_pinned, copy_count, last_copied_at, created_at
		FROM clip_items
		WHERE id = ? AND deleted_at IS NULL`, id,
	).Scan(
		&d.ID, &pType, &d.PlainText, &d.CharCount, &d.ByteSize, &d.PreviewMeta,
		&d.SourceAppID, &d.SourceAppName, &pinnedInt, &d.CopyCount, &d.LastCopiedAt, &d.CreatedAt,
	)
	if err != nil {
		return nil, nil, err
	}
	d.PrimaryType = model.PrimaryType(pType)
	d.IsPinned = pinnedInt == 1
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

	// 先校验目标条目存在且处于未软删除活跃态，防止误删撞哈希记录
	var activeCheck int
	if err := tx.QueryRowContext(ctx,
		`SELECT 1 FROM clip_items WHERE id = ? AND deleted_at IS NULL`,
		id,
	).Scan(&activeCheck); err != nil {
		return "", err
	}

	var conflictID string
	var conflictPinned int
	err = tx.QueryRowContext(ctx,
		`SELECT id, is_pinned FROM clip_items WHERE content_hash = ? AND id != ? AND deleted_at IS NULL`,
		newHash, id,
	).Scan(&conflictID, &conflictPinned)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}

	if conflictID != "" {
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
			nowMs, nowMs, conflictID,
		); err != nil {
			return "", err
		}
	}

	if _, err := tx.ExecContext(ctx, `
		UPDATE clip_items
		SET plain_text = ?, char_count = ?, byte_size = ?, content_hash = ?,
		    primary_type = ?, preview_meta = ?,
		    is_pinned = CASE WHEN is_pinned = 1 OR ? = 1 THEN 1 ELSE 0 END,
		    updated_at = ?
		WHERE id = ? AND deleted_at IS NULL`,
		newText, utf8.RuneCountInString(newText), newFormat.ByteSize, newHash,
		string(newType), newMeta, conflictPinned, nowMs, id,
	); err != nil {
		return "", err
	}

	if _, err := tx.ExecContext(ctx, `DELETE FROM clip_formats WHERE item_id = ?`, id); err != nil {
		return "", err
	}
	if err := insertFormatsTx(ctx, tx, id, []FormatRecord{newFormat}); err != nil {
		return "", err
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
	_, err := s.writeDB.ExecContext(ctx,
		`UPDATE clip_items SET is_pinned = ?, updated_at = ? WHERE id = ? AND deleted_at IS NULL`,
		val, nowMs, id,
	)
	return err
}

func (s *SQLiteStore) TouchCopiedAt(ctx context.Context, id string, nowMs int64) error {
	_, err := s.writeDB.ExecContext(ctx,
		`UPDATE clip_items SET last_copied_at = ?, updated_at = ? WHERE id = ? AND deleted_at IS NULL`,
		nowMs, nowMs, id,
	)
	return err
}

func (s *SQLiteStore) SoftDeleteItem(ctx context.Context, id string, nowMs int64) error {
	_, err := s.writeDB.ExecContext(ctx,
		`UPDATE clip_items SET deleted_at = ?, updated_at = ? WHERE id = ? AND deleted_at IS NULL`,
		nowMs, nowMs, id,
	)
	return err
}

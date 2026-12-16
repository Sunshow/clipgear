package store

import (
	"context"
	"database/sql"
	"os"

	"clipgear/pkg/model"
	"clipgear/pkg/syncproto"
)

var _ Store = (*SQLiteStore)(nil)

const unprotectedFilterSQL = `
is_pinned = 0
AND is_favorite = 0
AND NOT EXISTS (
    SELECT 1 FROM collection_items ci
    JOIN collections c ON c.id = ci.collection_id
    WHERE ci.item_id = clip_items.id AND c.deleted_at IS NULL
)`

func (s *SQLiteStore) ClearUnprotectedHistory(ctx context.Context, nowMs int64) (int64, error) {
	tx, err := s.writeDB.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()

	type clearCandidate struct {
		id          string
		prevUpdated int64
		primaryType string
		sourceAppID string
		previewMeta string
	}
	rows, err := tx.QueryContext(ctx,
		`SELECT id, updated_at, primary_type, source_app_id, preview_meta
		 FROM clip_items
		 WHERE deleted_at IS NULL AND `+unprotectedFilterSQL,
	)
	if err != nil {
		return 0, err
	}
	var candidates []clearCandidate
	for rows.Next() {
		var c clearCandidate
		if scanErr := rows.Scan(&c.id, &c.prevUpdated, &c.primaryType, &c.sourceAppID, &c.previewMeta); scanErr != nil {
			_ = rows.Close()
			return 0, scanErr
		}
		candidates = append(candidates, c)
	}
	if rowsErr := rows.Err(); rowsErr != nil {
		_ = rows.Close()
		return 0, rowsErr
	}
	_ = rows.Close()

	if len(candidates) == 0 {
		if err := tx.Commit(); err != nil {
			return 0, err
		}
		return 0, nil
	}

	bound, _, err := getSyncBoundDeviceTx(ctx, tx)
	if err != nil {
		return 0, err
	}
	stmtUpdate, err := tx.PrepareContext(ctx,
		`UPDATE clip_items SET deleted_at = ?, updated_at = ? WHERE id = ?`,
	)
	if err != nil {
		return 0, err
	}
	defer func() { _ = stmtUpdate.Close() }()

	for _, c := range candidates {
		nextTs := monotonicNextTs(nowMs, c.prevUpdated)
		if _, err := stmtUpdate.ExecContext(ctx, nextTs, nextTs, c.id); err != nil {
			return 0, err
		}
		if bound && isSyncableItem(c.primaryType, c.sourceAppID, c.previewMeta) {
			if err := enqueueOutboxTx(ctx, tx, syncproto.EntityTypeClipItem, c.id, nextTs); err != nil {
				return 0, err
			}
		}
	}
	_ = stmtUpdate.Close()

	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return int64(len(candidates)), nil
}

func (s *SQLiteStore) ListActiveFileItemIDs(ctx context.Context) (map[string]struct{}, error) {
	rows, err := s.readDB.QueryContext(ctx,
		`SELECT id FROM clip_items WHERE deleted_at IS NULL AND primary_type = ?`,
		string(model.TypeFile),
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make(map[string]struct{})
	for rows.Next() {
		var id string
		if scanErr := rows.Scan(&id); scanErr != nil {
			return nil, scanErr
		}
		out[id] = struct{}{}
	}
	return out, rows.Err()
}

func (s *SQLiteStore) RunRetentionAndPurge(
	ctx context.Context,
	retentionDays int,
	maxItems int,
	tombstoneTTLms int64,
	nowMs int64,
) (map[string]struct{}, error) {
	tx, err := s.writeDB.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	// 本地自动过期淘汰仅释放当前设备空间，绝不入队 sync_outbox
	if retentionDays > 0 {
		cutoffMs := nowMs - int64(retentionDays)*24*3600*1000
		if _, err := tx.ExecContext(ctx,
			`UPDATE clip_items SET deleted_at = ?, updated_at = MAX(?, updated_at + 1)
			 WHERE deleted_at IS NULL AND last_copied_at < ? AND `+unprotectedFilterSQL,
			nowMs, nowMs, cutoffMs,
		); err != nil {
			return nil, err
		}
	}

	if maxItems > 0 {
		if _, err := tx.ExecContext(ctx, `
			UPDATE clip_items SET deleted_at = ?, updated_at = MAX(?, updated_at + 1)
			WHERE id IN (
				SELECT id FROM clip_items
				WHERE deleted_at IS NULL AND `+unprotectedFilterSQL+`
				ORDER BY last_copied_at DESC, id DESC
				LIMIT -1 OFFSET ?
			)`,
			nowMs, nowMs, maxItems,
		); err != nil {
			return nil, err
		}
	}

	// 物理清理墓碑时保留仍在 sync_outbox 待推送的墓碑行
	if tombstoneTTLms > 0 {
		purgeCutoff := nowMs - tombstoneTTLms
		if _, err := tx.ExecContext(ctx, `
			DELETE FROM clip_items
			WHERE deleted_at IS NOT NULL
			  AND deleted_at < ?
			  AND NOT EXISTS (
			      SELECT 1 FROM sync_outbox o
			      WHERE o.entity_type = ? AND o.entity_id = clip_items.id
			  )`,
			purgeCutoff, syncproto.EntityTypeClipItem,
		); err != nil {
			return nil, err
		}
		if _, err := tx.ExecContext(ctx, `
			DELETE FROM phrase_slots
			WHERE deleted_at IS NOT NULL
			  AND deleted_at < ?
			  AND NOT EXISTS (
			      SELECT 1 FROM sync_outbox o
			      WHERE o.entity_type = ? AND o.entity_id = (phrase_slots.group_id || ':' || CAST(phrase_slots.slot_num AS TEXT))
			  )`,
			purgeCutoff, syncproto.EntityTypePhraseSlot,
		); err != nil {
			return nil, err
		}
		if _, err := tx.ExecContext(ctx, `
			DELETE FROM phrase_groups
			WHERE deleted_at IS NOT NULL
			  AND deleted_at < ?
			  AND id != ?
			  AND NOT EXISTS (
			      SELECT 1 FROM sync_outbox o
			      WHERE o.entity_type = ? AND o.entity_id = phrase_groups.id
			  )`,
			purgeCutoff, model.DefaultPhraseGroupID, syncproto.EntityTypePhraseGroup,
		); err != nil {
			return nil, err
		}
		if _, err := tx.ExecContext(ctx, `
			DELETE FROM scratch_notes
			WHERE deleted_at IS NOT NULL
			  AND deleted_at < ?
			  AND id != ?
			  AND NOT EXISTS (
			      SELECT 1 FROM sync_outbox o
			      WHERE o.entity_type = ? AND o.entity_id = scratch_notes.id
			  )`,
			purgeCutoff, model.DefaultScratchNoteID, syncproto.EntityTypeScratchNote,
		); err != nil {
			return nil, err
		}
	}

	if err := tx.Commit(); err != nil {
		return nil, err
	}

	rows, err := s.readDB.QueryContext(ctx, `SELECT DISTINCT blob_hash FROM clip_formats WHERE blob_hash IS NOT NULL AND blob_hash != ''`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	refs := make(map[string]struct{})
	for rows.Next() {
		var h string
		if err := rows.Scan(&h); err != nil {
			return nil, err
		}
		refs[h] = struct{}{}
	}
	return refs, rows.Err()
}

func (s *SQLiteStore) ListRecentSourceApps(ctx context.Context, limit int) ([]model.SourceAppSummary, error) {
	if limit <= 0 {
		limit = 30
	}
	rows, err := s.readDB.QueryContext(ctx, `
		SELECT source_app_id, MAX(source_app_name)
		FROM clip_items
		WHERE deleted_at IS NULL
		  AND source_app_id != ''
		  AND source_app_id != ?
		  AND source_app_id != ?
		GROUP BY source_app_id
		ORDER BY MAX(last_copied_at) DESC
		LIMIT ?`,
		model.AppBundleID, model.BenchmarkAppBundleID, limit,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []model.SourceAppSummary{}
	for rows.Next() {
		var app model.SourceAppSummary
		if err := rows.Scan(&app.BundleID, &app.Name); err != nil {
			return nil, err
		}
		out = append(out, app)
	}
	return out, rows.Err()
}

func (s *SQLiteStore) GetStorageStats(ctx context.Context) (*model.StorageStats, error) {
	var stats model.StorageStats
	err := s.readDB.QueryRowContext(ctx, `
		SELECT
			COUNT(*),
			COALESCE(SUM(CASE WHEN is_pinned = 1 THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN is_favorite = 1 THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN source_app_id = ? THEN 1 ELSE 0 END), 0)
		FROM clip_items
		WHERE deleted_at IS NULL`,
		model.BenchmarkAppBundleID,
	).Scan(&stats.TotalItems, &stats.PinnedItems, &stats.FavoriteItems, &stats.BenchmarkItems)
	if err != nil {
		return nil, err
	}
	for _, suffix := range []string{"", "-wal", "-shm"} {
		if info, statErr := os.Stat(s.dbPath + suffix); statErr == nil {
			stats.DBBytes += info.Size()
		}
	}
	return &stats, nil
}

func (s *SQLiteStore) BulkInsertBenchmarkItems(ctx context.Context, items []UpsertRecord) error {
	const batchSize = 1000
	for start := 0; start < len(items); start += batchSize {
		end := min(start+batchSize, len(items))
		tx, err := s.writeDB.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		stmtItem, err := tx.PrepareContext(ctx, `
			INSERT OR IGNORE INTO clip_items(
				id, content_hash, primary_type, plain_text, char_count, byte_size, preview_meta,
				source_app_id, source_app_name, is_pinned, copy_count, last_copied_at, created_at, updated_at, device_id
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 0, 1, ?, ?, ?, ?)`)
		if err != nil {
			_ = tx.Rollback()
			return err
		}
		stmtFmt, err := tx.PrepareContext(ctx, `
			INSERT INTO clip_formats(item_id, uti_type, byte_size, inline_data, blob_hash)
			VALUES (?, ?, ?, ?, ?)`)
		if err != nil {
			_ = stmtItem.Close()
			_ = tx.Rollback()
			return err
		}

		for _, rec := range items[start:end] {
			res, err := stmtItem.ExecContext(ctx,
				rec.ID, rec.ContentHash, string(rec.PrimaryType), rec.PlainText, rec.CharCount, rec.ByteSize,
				rec.PreviewMeta, rec.SourceAppID, rec.SourceAppName, rec.NowMs, rec.NowMs, rec.NowMs, rec.DeviceID,
			)
			if err != nil {
				_ = stmtFmt.Close()
				_ = stmtItem.Close()
				_ = tx.Rollback()
				return err
			}
			if affected, _ := res.RowsAffected(); affected > 0 {
				for _, f := range rec.Formats {
					var bh sql.NullString
					if f.BlobHash != "" {
						bh = sql.NullString{String: f.BlobHash, Valid: true}
					}
					var inlineData any
					if f.InlineData != nil {
						inlineData = f.InlineData
					}
					if _, err := stmtFmt.ExecContext(ctx, rec.ID, f.UTIType, f.ByteSize, inlineData, bh); err != nil {
						_ = stmtFmt.Close()
						_ = stmtItem.Close()
						_ = tx.Rollback()
						return err
					}
				}
			}
		}
		_ = stmtFmt.Close()
		_ = stmtItem.Close()
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	return nil
}

func (s *SQLiteStore) DeleteBenchmarkItems(ctx context.Context) (int64, error) {
	res, err := s.writeDB.ExecContext(ctx,
		`DELETE FROM clip_items WHERE source_app_id = ?`,
		model.BenchmarkAppBundleID,
	)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

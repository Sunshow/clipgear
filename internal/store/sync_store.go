package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"clipgear/pkg/model"
	"clipgear/pkg/syncproto"
)

const pendingImageThumbGraceMs = 3000

func (s *SQLiteStore) ClearSyncBinding(ctx context.Context) error {
	tx, err := s.writeDB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	prev, err := getSyncBindingTx(ctx, tx)
	if err != nil {
		return err
	}

	if prev.BoundUserID != "" {
		for _, kv := range [][2]string{
			{syncMetaLastBoundServerURL, prev.BoundServerURL},
			{syncMetaLastBoundUserID, prev.BoundUserID},
			{syncMetaLastBoundUsername, prev.BoundUsername},
		} {
			if err := putSyncMetaTx(ctx, tx, kv[0], kv[1]); err != nil {
				return err
			}
		}
	}

	for _, kv := range [][2]string{
		{syncMetaBoundServerURL, ""},
		{syncMetaBoundUserID, ""},
		{syncMetaBoundUsername, ""},
		{syncMetaBoundDeviceID, ""},
		{syncMetaLastPulledSeq, "0"},
		{syncMetaInitialSyncDone, "0"},
	} {
		if err := putSyncMetaTx(ctx, tx, kv[0], kv[1]); err != nil {
			return err
		}
	}

	if _, err := tx.ExecContext(ctx, `DELETE FROM sync_outbox`); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *SQLiteStore) ResetLocalDataForAccountSwitch(ctx context.Context) error {
	tx, err := s.writeDB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	for _, stmt := range []string{
		`DELETE FROM collection_items`,
		`DELETE FROM clip_formats`,
		`DELETE FROM clip_items`,
		`INSERT INTO clip_fts(clip_fts) VALUES('rebuild')`,
		`DELETE FROM collections`,
		`DELETE FROM phrase_slots`,
		`DELETE FROM phrase_groups`,
		`DELETE FROM sync_outbox`,
		`DELETE FROM synced_blobs`,
		`DELETE FROM sync_collection_links`,
		`DELETE FROM sync_meta`,
	} {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *SQLiteStore) ResetForNewVaultEpoch(ctx context.Context, newEpoch int, nowMs int64) error {
	tx, err := s.writeDB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	prev, err := getSyncBindingTx(ctx, tx)
	if err != nil {
		return err
	}

	if _, err := tx.ExecContext(ctx, `DELETE FROM synced_blobs`); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM sync_outbox`); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM sync_collection_links`); err != nil {
		return err
	}

	for _, kv := range [][2]string{
		{syncMetaVaultEpoch, strconv.Itoa(newEpoch)},
		{syncMetaLastPulledSeq, "0"},
		{syncMetaLastSyncAt, "0"},
		{syncMetaInitialSyncDone, "0"},
	} {
		if err := putSyncMetaTx(ctx, tx, kv[0], kv[1]); err != nil {
			return err
		}
	}

	if prev.BoundDeviceID != "" {
		if _, err := tx.ExecContext(ctx,
			`UPDATE clip_items SET device_id = ? WHERE deleted_at IS NULL AND device_id = ''`,
			prev.BoundDeviceID,
		); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx,
			`UPDATE collections SET origin_device_id = ? WHERE deleted_at IS NULL AND origin_device_id = ''`,
			prev.BoundDeviceID,
		); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx,
			`UPDATE phrase_groups SET origin_device_id = ? WHERE deleted_at IS NULL AND origin_device_id = ''`,
			prev.BoundDeviceID,
		); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx,
			`UPDATE phrase_slots SET origin_device_id = ? WHERE deleted_at IS NULL AND origin_device_id = ''`,
			prev.BoundDeviceID,
		); err != nil {
			return err
		}
	}

	if err := enqueueAllSyncableLocalEntitiesTx(ctx, tx, prev.BoundDeviceID, nowMs); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *SQLiteStore) SetSyncCursor(ctx context.Context, pulledSeq int64, syncAtMs int64, initialDone bool) error {
	tx, err := s.writeDB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	doneVal := "0"
	if initialDone {
		doneVal = "1"
	}
	if err := putSyncMetaTx(ctx, tx, syncMetaLastPulledSeq, strconv.FormatInt(pulledSeq, 10)); err != nil {
		return err
	}
	if syncAtMs >= 0 {
		if err := putSyncMetaTx(ctx, tx, syncMetaLastSyncAt, strconv.FormatInt(syncAtMs, 10)); err != nil {
			return err
		}
	}
	if err := putSyncMetaTx(ctx, tx, syncMetaInitialSyncDone, doneVal); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *SQLiteStore) MaxLocalDeviceCopiedAt(ctx context.Context, localDeviceID string) (int64, error) {
	if localDeviceID == "" {
		return 0, nil
	}
	var copiedAt int64
	err := s.readDB.QueryRowContext(ctx, `
		SELECT last_copied_at
		FROM clip_items
		WHERE deleted_at IS NULL
		  AND device_id = ?
		  AND source_app_id != ?
		ORDER BY last_copied_at DESC, id DESC
		LIMIT 1`,
		localDeviceID, model.BenchmarkAppBundleID,
	).Scan(&copiedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	return copiedAt, nil
}

func isValidHex64(h string) bool {
	if len(h) != 64 {
		return false
	}
	for i := 0; i < len(h); i++ {
		c := h[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

func localThumbPathForDB(dbPath, imageBlobHash string) string {
	if dbPath == "" || dbPath == ":memory:" || !isValidHex64(imageBlobHash) {
		return ""
	}
	return filepath.Join(filepath.Dir(dbPath), "thumbs", imageBlobHash[:2], imageBlobHash+"_thumb.png")
}

func localBlobPathForDB(dbPath, plainBlobSHA string) string {
	if dbPath == "" || dbPath == ":memory:" || !isValidHex64(plainBlobSHA) {
		return ""
	}
	return filepath.Join(filepath.Dir(dbPath), "blobs", plainBlobSHA[:2], plainBlobSHA)
}

func localThumbExistsOnDisk(dbPath, imageBlobHash string) bool {
	p := localThumbPathForDB(dbPath, imageBlobHash)
	if p == "" {
		return false
	}
	st, err := os.Stat(p)
	return err == nil && !st.IsDir() && st.Size() > 0
}

func localBlobExistsOnDisk(dbPath, plainBlobSHA string) bool {
	p := localBlobPathForDB(dbPath, plainBlobSHA)
	if p == "" {
		return false
	}
	st, err := os.Stat(p)
	return err == nil && !st.IsDir()
}

func hashLocalThumbIfPresent(dbPath, imageBlobHash string) string {
	p := localThumbPathForDB(dbPath, imageBlobHash)
	if p == "" {
		return ""
	}
	data, err := os.ReadFile(p)
	if err != nil || len(data) == 0 {
		return ""
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func (s *SQLiteStore) ListOutboxCandidates(ctx context.Context, limit int, nowMs int64) ([]OutboxCandidate, error) {
	if limit <= 0 {
		limit = syncproto.MaxPushBatchSize
	}

	type rawEntry struct {
		seq        int64
		entityType string
		entityID   string
	}
	rows, err := s.readDB.QueryContext(ctx, `SELECT seq, entity_type, entity_id FROM sync_outbox ORDER BY seq ASC`)
	if err != nil {
		return nil, err
	}
	var entries []rawEntry
	for rows.Next() {
		var e rawEntry
		if scanErr := rows.Scan(&e.seq, &e.entityType, &e.entityID); scanErr != nil {
			_ = rows.Close()
			return nil, scanErr
		}
		entries = append(entries, e)
	}
	if rowsErr := rows.Err(); rowsErr != nil {
		_ = rows.Close()
		return nil, rowsErr
	}
	_ = rows.Close()

	candidates := make([]OutboxCandidate, 0, min(limit, len(entries)))
	var staleSeqs []int64

	for _, e := range entries {
		if len(candidates) >= limit {
			break
		}
		switch e.entityType {
		case syncproto.EntityTypeClipItem:
			cand, skipForThumb, stale, loadErr := s.loadClipOutboxCandidate(ctx, e.seq, e.entityID, nowMs)
			if loadErr != nil {
				return nil, loadErr
			}
			if stale {
				staleSeqs = append(staleSeqs, e.seq)
				continue
			}
			if skipForThumb {
				continue
			}
			candidates = append(candidates, cand)

		case syncproto.EntityTypeCollection:
			cand, stale, loadErr := s.loadCollectionOutboxCandidate(ctx, e.seq, e.entityID)
			if loadErr != nil {
				return nil, loadErr
			}
			if stale {
				staleSeqs = append(staleSeqs, e.seq)
				continue
			}
			candidates = append(candidates, cand)

		case syncproto.EntityTypeCollectionItem:
			cand, stale, loadErr := s.loadCollectionLinkOutboxCandidate(ctx, e.seq, e.entityID)
			if loadErr != nil {
				return nil, loadErr
			}
			if stale {
				staleSeqs = append(staleSeqs, e.seq)
				continue
			}
			candidates = append(candidates, cand)

		case syncproto.EntityTypePhraseGroup:
			cand, stale, loadErr := s.loadPhraseGroupOutboxCandidate(ctx, e.seq, e.entityID)
			if loadErr != nil {
				return nil, loadErr
			}
			if stale {
				staleSeqs = append(staleSeqs, e.seq)
				continue
			}
			candidates = append(candidates, cand)

		case syncproto.EntityTypePhraseSlot:
			cand, stale, loadErr := s.loadPhraseSlotOutboxCandidate(ctx, e.seq, e.entityID)
			if loadErr != nil {
				return nil, loadErr
			}
			if stale {
				staleSeqs = append(staleSeqs, e.seq)
				continue
			}
			candidates = append(candidates, cand)

		case syncproto.EntityTypeUserSettings:
			cand, stale, loadErr := s.loadUserSettingsOutboxCandidate(ctx, e.seq, e.entityID)
			if loadErr != nil {
				return nil, loadErr
			}
			if stale {
				staleSeqs = append(staleSeqs, e.seq)
				continue
			}
			candidates = append(candidates, cand)

		default:
			staleSeqs = append(staleSeqs, e.seq)
		}
	}

	for _, seq := range staleSeqs {
		_, _ = s.writeDB.ExecContext(ctx, `DELETE FROM sync_outbox WHERE seq = ?`, seq)
	}

	return candidates, nil
}

func (s *SQLiteStore) loadClipOutboxCandidate(
	ctx context.Context,
	seq int64,
	itemID string,
	nowMs int64,
) (cand OutboxCandidate, skipForThumb bool, stale bool, err error) {
	var (
		id            string
		contentHash   string
		primaryType   string
		plainText     string
		charCount     int
		byteSize      int64
		previewMeta   string
		sourceAppID   string
		sourceAppName string
		pinnedInt     int
		copyCount     int
		lastCopiedAt  int64
		createdAt     int64
		updatedAt     int64
		deletedAt     sql.NullInt64
	)
	err = s.readDB.QueryRowContext(ctx, `
		SELECT id, content_hash, primary_type, plain_text, char_count, byte_size, preview_meta,
		       source_app_id, source_app_name, is_pinned, copy_count, last_copied_at, created_at,
		       updated_at, deleted_at
		FROM clip_items
		WHERE id = ?`,
		itemID,
	).Scan(
		&id, &contentHash, &primaryType, &plainText, &charCount, &byteSize, &previewMeta,
		&sourceAppID, &sourceAppName, &pinnedInt, &copyCount, &lastCopiedAt, &createdAt,
		&updatedAt, &deletedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return OutboxCandidate{}, false, true, nil
	}
	if err != nil {
		return OutboxCandidate{}, false, false, err
	}
	if !isSyncableItem(primaryType, sourceAppID, previewMeta) {
		return OutboxCandidate{}, false, true, nil
	}

	if deletedAt.Valid {
		delTs := deletedAt.Int64
		return OutboxCandidate{
			Seq:        seq,
			EntityType: syncproto.EntityTypeClipItem,
			EntityID:   id,
			UpdatedAt:  updatedAt,
			DeletedAt:  &delTs,
		}, false, false, nil
	}

	var thumbPlainSHA string
	if model.PrimaryType(primaryType) == model.TypeImage {
		var metaMap map[string]any
		if previewMeta != "" {
			_ = json.Unmarshal([]byte(previewMeta), &metaMap)
		}
		thumbReady, _ := metaMap["thumbReady"].(bool)
		if !thumbReady && nowMs-createdAt < pendingImageThumbGraceMs {
			return OutboxCandidate{}, true, false, nil
		}
		thumbPlainSHA, _ = metaMap["thumbHash"].(string)
		if thumbPlainSHA == "" && thumbReady {
			blobHash, _ := metaMap["blobHash"].(string)
			thumbPlainSHA = hashLocalThumbIfPresent(s.dbPath, blobHash)
		}
	}

	outPreviewMeta := previewMeta
	outPlainText := plainText
	outCharCount := charCount
	if model.PrimaryType(primaryType) == model.TypeFile {
		if syncedFiles, _, ok := model.ParseSyncedFilesMeta(previewMeta); ok {
			names := make([]string, len(syncedFiles))
			for i, sf := range syncedFiles {
				names[i] = sf.Name
			}
			outPlainText = strings.Join(names, "\n")
			outCharCount = utf8.RuneCountInString(outPlainText)
		}
		var metaMap map[string]any
		if previewMeta != "" && json.Unmarshal([]byte(previewMeta), &metaMap) == nil && metaMap != nil {
			delete(metaMap, "firstPath")
			if mb, mErr := json.Marshal(metaMap); mErr == nil {
				outPreviewMeta = string(mb)
			}
		}
	}

	fRows, err := s.readDB.QueryContext(ctx, `
		SELECT uti_type, byte_size, inline_data, COALESCE(blob_hash, '')
		FROM clip_formats
		WHERE item_id = ?
		ORDER BY id ASC`,
		id,
	)
	if err != nil {
		return OutboxCandidate{}, false, false, err
	}
	defer fRows.Close()

	var formats []syncproto.FormatPayload
	for fRows.Next() {
		var uti string
		var bSize int64
		var inline []byte
		var blobSHA string
		if scanErr := fRows.Scan(&uti, &bSize, &inline, &blobSHA); scanErr != nil {
			return OutboxCandidate{}, false, false, scanErr
		}
		if model.PrimaryType(primaryType) == model.TypeFile && uti == model.FileURLFormatUTI {
			continue
		}
		formats = append(formats, syncproto.FormatPayload{
			UTIType:      uti,
			ByteSize:     bSize,
			InlineData:   inline,
			PlainBlobSHA: blobSHA,
		})
	}
	if rowsErr := fRows.Err(); rowsErr != nil {
		return OutboxCandidate{}, false, false, rowsErr
	}

	return OutboxCandidate{
		Seq:        seq,
		EntityType: syncproto.EntityTypeClipItem,
		EntityID:   id,
		UpdatedAt:  updatedAt,
		ClipPayload: &syncproto.ClipItemPayload{
			ID:            id,
			ContentHash:   contentHash,
			PrimaryType:   model.PrimaryType(primaryType),
			PlainText:     outPlainText,
			CharCount:     outCharCount,
			ByteSize:      byteSize,
			PreviewMeta:   outPreviewMeta,
			SourceAppID:   sourceAppID,
			SourceAppName: sourceAppName,
			IsPinned:      pinnedInt == 1,
			CopyCount:     copyCount,
			LastCopiedAt:  lastCopiedAt,
			CreatedAt:     createdAt,
			Formats:       formats,
			ThumbPlainSHA: thumbPlainSHA,
		},
	}, false, false, nil
}

func (s *SQLiteStore) loadCollectionOutboxCandidate(
	ctx context.Context,
	seq int64,
	colID string,
) (cand OutboxCandidate, stale bool, err error) {
	var (
		id        string
		name      string
		icon      string
		sortOrder int
		createdAt int64
		updatedAt int64
		deletedAt sql.NullInt64
	)
	err = s.readDB.QueryRowContext(ctx, `
		SELECT id, name, icon, sort_order, created_at, updated_at, deleted_at
		FROM collections
		WHERE id = ?`,
		colID,
	).Scan(&id, &name, &icon, &sortOrder, &createdAt, &updatedAt, &deletedAt)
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
			EntityType: syncproto.EntityTypeCollection,
			EntityID:   id,
			UpdatedAt:  updatedAt,
			DeletedAt:  &delTs,
		}, false, nil
	}

	return OutboxCandidate{
		Seq:        seq,
		EntityType: syncproto.EntityTypeCollection,
		EntityID:   id,
		UpdatedAt:  updatedAt,
		ColPayload: &syncproto.CollectionPayload{
			ID:        id,
			Name:      name,
			Icon:      icon,
			SortOrder: sortOrder,
			CreatedAt: createdAt,
		},
	}, false, nil
}

func (s *SQLiteStore) loadCollectionLinkOutboxCandidate(
	ctx context.Context,
	seq int64,
	entityID string,
) (cand OutboxCandidate, stale bool, err error) {
	colID, itemID, ok := syncproto.SplitCollectionItemEntityID(entityID)
	if !ok {
		return OutboxCandidate{}, true, nil
	}
	var (
		addedAt   int64
		deletedAt sql.NullInt64
		updatedAt int64
	)
	err = s.readDB.QueryRowContext(ctx, `
		SELECT added_at, deleted_at, updated_at
		FROM sync_collection_links
		WHERE collection_id = ? AND item_id = ?`,
		colID, itemID,
	).Scan(&addedAt, &deletedAt, &updatedAt)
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
			EntityType: syncproto.EntityTypeCollectionItem,
			EntityID:   entityID,
			UpdatedAt:  updatedAt,
			DeletedAt:  &delTs,
		}, false, nil
	}

	return OutboxCandidate{
		Seq:        seq,
		EntityType: syncproto.EntityTypeCollectionItem,
		EntityID:   entityID,
		UpdatedAt:  updatedAt,
		LinkPayload: &syncproto.CollectionItemPayload{
			CollectionID: colID,
			ItemID:       itemID,
			AddedAt:      addedAt,
		},
	}, false, nil
}

func (s *SQLiteStore) loadPhraseGroupOutboxCandidate(
	ctx context.Context,
	seq int64,
	groupID string,
) (cand OutboxCandidate, stale bool, err error) {
	var (
		id        string
		name      string
		sortOrder int
		createdAt int64
		updatedAt int64
		deletedAt sql.NullInt64
	)
	err = s.readDB.QueryRowContext(ctx, `
		SELECT id, name, sort_order, created_at, updated_at, deleted_at
		FROM phrase_groups
		WHERE id = ?`,
		groupID,
	).Scan(&id, &name, &sortOrder, &createdAt, &updatedAt, &deletedAt)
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
			EntityType: syncproto.EntityTypePhraseGroup,
			EntityID:   id,
			UpdatedAt:  updatedAt,
			DeletedAt:  &delTs,
		}, false, nil
	}
	return OutboxCandidate{
		Seq:        seq,
		EntityType: syncproto.EntityTypePhraseGroup,
		EntityID:   id,
		UpdatedAt:  updatedAt,
		PhraseGroupPayload: &syncproto.PhraseGroupPayload{
			ID:        id,
			Name:      name,
			SortOrder: sortOrder,
			CreatedAt: createdAt,
		},
	}, false, nil
}

func (s *SQLiteStore) loadPhraseSlotOutboxCandidate(
	ctx context.Context,
	seq int64,
	entityID string,
) (cand OutboxCandidate, stale bool, err error) {
	groupID, slotNum, ok := syncproto.SplitPhraseSlotEntityID(entityID)
	if !ok {
		return OutboxCandidate{}, true, nil
	}
	var (
		title     string
		content   string
		createdAt int64
		updatedAt int64
		deletedAt sql.NullInt64
	)
	err = s.readDB.QueryRowContext(ctx, `
		SELECT title, content, created_at, updated_at, deleted_at
		FROM phrase_slots
		WHERE group_id = ? AND slot_num = ?`,
		groupID, slotNum,
	).Scan(&title, &content, &createdAt, &updatedAt, &deletedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return OutboxCandidate{}, true, nil
	}
	if err != nil {
		return OutboxCandidate{}, false, err
	}
	if deletedAt.Valid || strings.TrimSpace(content) == "" {
		delTs := updatedAt
		if deletedAt.Valid && deletedAt.Int64 > 0 {
			delTs = deletedAt.Int64
		}
		return OutboxCandidate{
			Seq:        seq,
			EntityType: syncproto.EntityTypePhraseSlot,
			EntityID:   entityID,
			UpdatedAt:  updatedAt,
			DeletedAt:  &delTs,
		}, false, nil
	}
	return OutboxCandidate{
		Seq:        seq,
		EntityType: syncproto.EntityTypePhraseSlot,
		EntityID:   entityID,
		UpdatedAt:  updatedAt,
		PhraseSlotPayload: &syncproto.PhraseSlotPayload{
			GroupID:   groupID,
			SlotNum:   slotNum,
			Title:     title,
			Content:   content,
			CreatedAt: createdAt,
		},
	}, false, nil
}

func uniqueNonEmptyStrings(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(in))
	out := make([]string, 0, len(in))
	for _, s := range in {
		if s == "" {
			continue
		}
		if _, dup := seen[s]; dup {
			continue
		}
		seen[s] = struct{}{}
		out = append(out, s)
	}
	return out
}

func (s *SQLiteStore) FilterUnsyncedBlobs(ctx context.Context, vaultEpoch int, blobIDs []string) ([]string, error) {
	uniq := uniqueNonEmptyStrings(blobIDs)
	if len(uniq) == 0 {
		return nil, nil
	}
	if vaultEpoch <= 0 {
		return uniq, nil
	}

	syncedSet := make(map[string]struct{}, len(uniq))
	const chunkSize = 500
	for start := 0; start < len(uniq); start += chunkSize {
		end := min(start+chunkSize, len(uniq))
		batch := uniq[start:end]
		placeholders := make([]string, len(batch))
		args := make([]any, 0, len(batch)+1)
		args = append(args, vaultEpoch)
		for i, id := range batch {
			placeholders[i] = "?"
			args = append(args, id)
		}
		q := fmt.Sprintf(
			`SELECT blob_id FROM synced_blobs WHERE vault_epoch = ? AND blob_id IN (%s)`,
			strings.Join(placeholders, ","),
		)
		rows, err := s.readDB.QueryContext(ctx, q, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var bid string
			if scanErr := rows.Scan(&bid); scanErr != nil {
				_ = rows.Close()
				return nil, scanErr
			}
			syncedSet[bid] = struct{}{}
		}
		if rowsErr := rows.Err(); rowsErr != nil {
			_ = rows.Close()
			return nil, rowsErr
		}
		_ = rows.Close()
	}

	unsynced := make([]string, 0, len(uniq))
	for _, id := range uniq {
		if _, ok := syncedSet[id]; !ok {
			unsynced = append(unsynced, id)
		}
	}
	return unsynced, nil
}

func markBlobsSyncedTx(ctx context.Context, tx *sql.Tx, vaultEpoch int, blobIDs []string, nowMs int64) error {
	if vaultEpoch <= 0 {
		return nil
	}
	uniq := uniqueNonEmptyStrings(blobIDs)
	if len(uniq) == 0 {
		return nil
	}
	stmt, err := tx.PrepareContext(ctx, `
		INSERT INTO synced_blobs(blob_id, vault_epoch, synced_at)
		VALUES (?, ?, ?)
		ON CONFLICT(blob_id) DO UPDATE SET
			vault_epoch = excluded.vault_epoch,
			synced_at = excluded.synced_at`)
	if err != nil {
		return err
	}
	defer func() { _ = stmt.Close() }()

	for _, bid := range uniq {
		if _, err := stmt.ExecContext(ctx, bid, vaultEpoch, nowMs); err != nil {
			return err
		}
	}
	return nil
}

func (s *SQLiteStore) MarkBlobsSynced(ctx context.Context, vaultEpoch int, blobIDs []string, nowMs int64) error {
	if vaultEpoch <= 0 || len(blobIDs) == 0 {
		return nil
	}
	tx, err := s.writeDB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if err := markBlobsSyncedTx(ctx, tx, vaultEpoch, blobIDs, nowMs); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *SQLiteStore) UnmarkBlobsSynced(ctx context.Context, blobIDs []string) error {
	uniq := uniqueNonEmptyStrings(blobIDs)
	if len(uniq) == 0 {
		return nil
	}
	tx, err := s.writeDB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	const chunkSize = 500
	for start := 0; start < len(uniq); start += chunkSize {
		end := min(start+chunkSize, len(uniq))
		batch := uniq[start:end]
		placeholders := make([]string, len(batch))
		args := make([]any, len(batch))
		for i, bid := range batch {
			placeholders[i] = "?"
			args[i] = bid
		}
		q := fmt.Sprintf(`DELETE FROM synced_blobs WHERE blob_id IN (%s)`, strings.Join(placeholders, ","))
		if _, err := tx.ExecContext(ctx, q, args...); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func remoteWinsLWW(remoteTs int64, remoteDevice string, localTs int64, localOriginDevice string, fallbackLocalDevice string) bool {
	if remoteTs != localTs {
		return remoteTs > localTs
	}
	orig := localOriginDevice
	if orig == "" {
		orig = fallbackLocalDevice
	}
	return remoteDevice >= orig
}

func hasOutboxEntryTx(ctx context.Context, tx *sql.Tx, entityType, entityID string) (bool, error) {
	var dummy int
	err := tx.QueryRowContext(ctx,
		`SELECT 1 FROM sync_outbox WHERE entity_type = ? AND entity_id = ? LIMIT 1`,
		entityType, entityID,
	).Scan(&dummy)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

func metaWithMergedInto(rawMeta string, winnerID string) string {
	metaMap := make(map[string]any)
	if rawMeta != "" {
		if err := json.Unmarshal([]byte(rawMeta), &metaMap); err != nil || metaMap == nil {
			metaMap = make(map[string]any)
		}
	}
	metaMap["mergedInto"] = winnerID
	b, err := json.Marshal(metaMap)
	if err != nil {
		return fmt.Sprintf(`{"mergedInto":%q}`, winnerID)
	}
	return string(b)
}

func resolveMergedWinnerTx(ctx context.Context, tx *sql.Tx, itemID string) (string, error) {
	curr := itemID
	for hop := 0; hop < 8; hop++ {
		var deletedAt sql.NullInt64
		var rawMeta string
		err := tx.QueryRowContext(ctx,
			`SELECT deleted_at, preview_meta FROM clip_items WHERE id = ?`,
			curr,
		).Scan(&deletedAt, &rawMeta)
		if errors.Is(err, sql.ErrNoRows) {
			return "", nil
		}
		if err != nil {
			return "", err
		}
		if !deletedAt.Valid {
			if curr != itemID {
				return curr, nil
			}
			return "", nil
		}
		var metaMap map[string]any
		if rawMeta == "" || json.Unmarshal([]byte(rawMeta), &metaMap) != nil {
			return "", nil
		}
		nextID, _ := metaMap["mergedInto"].(string)
		if nextID == "" || nextID == curr {
			return "", nil
		}
		curr = nextID
	}
	return "", nil
}

type activeItemLinkInfo struct {
	addedAt   int64
	updatedAt int64
	originDev string
}

func collectActiveItemLinksTx(ctx context.Context, tx *sql.Tx, itemID string, fallbackDev string) (map[string]activeItemLinkInfo, error) {
	links := make(map[string]activeItemLinkInfo)

	lRows, err := tx.QueryContext(ctx, `
		SELECT collection_id, added_at, updated_at, origin_device_id
		FROM sync_collection_links
		WHERE item_id = ? AND deleted_at IS NULL`,
		itemID,
	)
	if err != nil {
		return nil, err
	}
	for lRows.Next() {
		var cid string
		var info activeItemLinkInfo
		if scanErr := lRows.Scan(&cid, &info.addedAt, &info.updatedAt, &info.originDev); scanErr != nil {
			_ = lRows.Close()
			return nil, scanErr
		}
		links[cid] = info
	}
	if rowsErr := lRows.Err(); rowsErr != nil {
		_ = lRows.Close()
		return nil, rowsErr
	}
	_ = lRows.Close()

	ciRows, err := tx.QueryContext(ctx, `
		SELECT ci.collection_id, ci.added_at
		FROM collection_items ci
		JOIN collections c ON c.id = ci.collection_id AND c.deleted_at IS NULL
		WHERE ci.item_id = ?`,
		itemID,
	)
	if err != nil {
		return nil, err
	}
	for ciRows.Next() {
		var cid string
		var added int64
		if scanErr := ciRows.Scan(&cid, &added); scanErr != nil {
			_ = ciRows.Close()
			return nil, scanErr
		}
		if _, exists := links[cid]; !exists {
			links[cid] = activeItemLinkInfo{
				addedAt:   added,
				updatedAt: added,
				originDev: fallbackDev,
			}
		}
	}
	if rowsErr := ciRows.Err(); rowsErr != nil {
		_ = ciRows.Close()
		return nil, rowsErr
	}
	_ = ciRows.Close()

	return links, nil
}

func winnerLinkHasNewerDeleteTx(
	ctx context.Context,
	tx *sql.Tx,
	colID string,
	winnerID string,
	candidateTs int64,
	candidateOriginDev string,
	localDeviceID string,
) (bool, error) {
	var winDeleted sql.NullInt64
	var winUpdated int64
	var winDev string
	err := tx.QueryRowContext(ctx, `
		SELECT deleted_at, updated_at, origin_device_id
		FROM sync_collection_links
		WHERE collection_id = ? AND item_id = ?`,
		colID, winnerID,
	).Scan(&winDeleted, &winUpdated, &winDev)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !winDeleted.Valid {
		return false, nil
	}
	winEntityID := syncproto.MakeCollectionItemEntityID(colID, winnerID)
	hasWinOutbox, err := hasOutboxEntryTx(ctx, tx, syncproto.EntityTypeCollectionItem, winEntityID)
	if err != nil {
		return false, err
	}
	tieDev := winDev
	if hasWinOutbox {
		tieDev = localDeviceID
	}
	return !remoteWinsLWW(candidateTs, candidateOriginDev, winUpdated, tieDev, localDeviceID), nil
}

func migrateLoserLinksToWinnerTx(
	ctx context.Context,
	tx *sql.Tx,
	loserID string,
	winnerID string,
	tombstoneTs int64,
	bound bool,
	localDeviceID string,
) error {
	loserLinks, err := collectActiveItemLinksTx(ctx, tx, loserID, localDeviceID)
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM collection_items WHERE item_id = ?`, loserID); err != nil {
		return err
	}
	for colID, info := range loserLinks {
		delTs := tombstoneTs
		oldTs, err := upsertSyncCollectionLinkTx(ctx, tx, colID, loserID, info.addedAt, &delTs, tombstoneTs, localDeviceID)
		if err != nil {
			return err
		}
		if bound {
			if err := enqueueOutboxTx(ctx, tx, syncproto.EntityTypeCollectionItem, syncproto.MakeCollectionItemEntityID(colID, loserID), oldTs); err != nil {
				return err
			}
		}
		newerWinDel, err := winnerLinkHasNewerDeleteTx(ctx, tx, colID, winnerID, info.updatedAt, info.originDev, localDeviceID)
		if err != nil {
			return err
		}
		if newerWinDel {
			continue
		}
		newTs, err := upsertSyncCollectionLinkTx(ctx, tx, colID, winnerID, info.addedAt, nil, tombstoneTs, localDeviceID)
		if err != nil {
			return err
		}
		if bound {
			if err := enqueueOutboxTx(ctx, tx, syncproto.EntityTypeCollectionItem, syncproto.MakeCollectionItemEntityID(colID, winnerID), newTs); err != nil {
				return err
			}
		}
	}
	return nil
}

func collectPayloadRemoteBlobIDs(clip *syncproto.ClipItemPayload) []string {
	if clip == nil {
		return nil
	}
	var ids []string
	if clip.ThumbBlobID != "" {
		ids = append(ids, clip.ThumbBlobID)
	}
	for _, f := range clip.Formats {
		if f.RemoteBlobID != "" {
			ids = append(ids, f.RemoteBlobID)
		}
	}
	return ids
}

func extractImageBlobHash(clip *syncproto.ClipItemPayload, metaMap map[string]any) string {
	if metaMap != nil {
		if bh, ok := metaMap["blobHash"].(string); ok && bh != "" {
			return bh
		}
	}
	if clip != nil {
		for _, f := range clip.Formats {
			if f.PlainBlobSHA != "" {
				return f.PlainBlobSHA
			}
		}
	}
	return ""
}

func (s *SQLiteStore) ApplyRemoteBatch(ctx context.Context, input RemoteBatchInput) (*ApplyRemoteResult, error) {
	res := &ApplyRemoteResult{}
	if len(input.Entities) == 0 {
		return res, nil
	}

	tx, err := s.writeDB.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	binding, err := getSyncBindingTx(ctx, tx)
	if err != nil {
		return nil, err
	}
	bound := binding.BoundUserID != ""
	localDeviceID := input.LocalDeviceID
	if localDeviceID == "" {
		localDeviceID = binding.BoundDeviceID
	}
	vaultEpoch := input.VaultEpoch
	if vaultEpoch <= 0 {
		vaultEpoch = binding.VaultEpoch
	}
	nowMs := input.NowMs
	if nowMs <= 0 {
		nowMs = time.Now().UnixMilli()
	}

	var knownRemoteBlobIDs []string
	var pendingTransientEchoKeys []string
	recordRemoteTransientEcho := func(originDeviceID string, clip *syncproto.ClipItemPayload) {
		if clip == nil || originDeviceID == "" || originDeviceID == localDeviceID {
			return
		}
		if clip.ContentHash != "" {
			pendingTransientEchoKeys = append(pendingTransientEchoKeys, "transient:"+clip.ContentHash)
		}
		if syncedFiles, _, ok := model.ParseSyncedFilesMeta(clip.PreviewMeta); ok {
			for _, sf := range syncedFiles {
				if sf.SHA256 != "" {
					pendingTransientEchoKeys = append(pendingTransientEchoKeys, "transient:file-sha256:"+strings.ToLower(sf.SHA256))
				}
			}
		}
	}
	seenThumbItems := make(map[string]struct{})
	seenPrefetches := make(map[string]struct{})
	seenSyncedFileItems := make(map[string]struct{})
	touchedCollections := false
	touchedPhraseGroups := false

	addThumbDownload := func(t PendingThumbDownload) {
		if t.ItemID == "" || t.ImageBlobHash == "" || t.ThumbPlainSHA == "" || t.ThumbBlobID == "" {
			return
		}
		if _, dup := seenThumbItems[t.ItemID]; dup {
			return
		}
		seenThumbItems[t.ItemID] = struct{}{}
		res.Thumbs = append(res.Thumbs, t)
	}

	addBlobPrefetches := func(survivingID string, clip *syncproto.ClipItemPayload) {
		if clip == nil {
			return
		}
		totalItemBytes := clip.ByteSize
		if clip.PrimaryType == model.TypeFile {
			if _, totalMeta, ok := model.ParseSyncedFilesMeta(clip.PreviewMeta); ok && totalMeta > totalItemBytes {
				totalItemBytes = totalMeta
			}
			if survivingID != "" {
				if _, dup := seenSyncedFileItems[survivingID]; !dup {
					seenSyncedFileItems[survivingID] = struct{}{}
					res.SyncedFileItemIDs = append(res.SyncedFileItemIDs, survivingID)
				}
			}
		}
		for _, f := range clip.Formats {
			if f.PlainBlobSHA == "" || f.RemoteBlobID == "" {
				continue
			}
			if _, dup := seenPrefetches[f.PlainBlobSHA]; dup {
				continue
			}
			if localBlobExistsOnDisk(s.dbPath, f.PlainBlobSHA) {
				continue
			}
			seenPrefetches[f.PlainBlobSHA] = struct{}{}
			res.Prefetches = append(res.Prefetches, PendingBlobPrefetch{
				ItemID:         survivingID,
				PrimaryType:    clip.PrimaryType,
				TotalItemBytes: totalItemBytes,
				PlainBlobSHA:   f.PlainBlobSHA,
				RemoteBlobID:   f.RemoteBlobID,
				ByteSize:       f.ByteSize,
			})
		}
	}

	recordRelayCandidate := func(survivingItemID, originDeviceID string, prevLocalCopiedAt, remoteCopiedAt int64) {
		if originDeviceID == "" || originDeviceID == localDeviceID {
			return
		}
		if prevLocalCopiedAt >= remoteCopiedAt {
			return
		}
		if res.LatestRelay == nil ||
			remoteCopiedAt > res.LatestRelay.RemoteCopiedAt ||
			(remoteCopiedAt == res.LatestRelay.RemoteCopiedAt && survivingItemID > res.LatestRelay.ItemID) {
			res.LatestRelay = &RelayCandidate{
				ItemID:            survivingItemID,
				OriginDeviceID:    originDeviceID,
				PrevLocalCopiedAt: prevLocalCopiedAt,
				RemoteCopiedAt:    remoteCopiedAt,
			}
		}
	}

	for _, ent := range input.Entities {
		switch ent.EntityType {
		case syncproto.EntityTypeClipItem:
			if ent.DeletedAt != nil {
				var localUpdated int64
				var localDeleted sql.NullInt64
				var localDev string
				qErr := tx.QueryRowContext(ctx,
					`SELECT updated_at, deleted_at, device_id FROM clip_items WHERE id = ?`,
					ent.EntityID,
				).Scan(&localUpdated, &localDeleted, &localDev)
				if errors.Is(qErr, sql.ErrNoRows) {
					continue
				}
				if qErr != nil {
					return nil, qErr
				}
				hasOutbox, err := hasOutboxEntryTx(ctx, tx, syncproto.EntityTypeClipItem, ent.EntityID)
				if err != nil {
					return nil, err
				}
				localTieDev := localDev
				if hasOutbox {
					localTieDev = localDeviceID
				}
				if !remoteWinsLWW(ent.ClientUpdatedAt, ent.OriginDeviceID, localUpdated, localTieDev, localDeviceID) {
					continue
				}
				delTs := *ent.DeletedAt
				if delTs <= 0 {
					delTs = ent.ClientUpdatedAt
				}
				if _, err := tx.ExecContext(ctx,
					`UPDATE clip_items SET deleted_at = ?, updated_at = ?, device_id = ? WHERE id = ?`,
					delTs, ent.ClientUpdatedAt, ent.OriginDeviceID, ent.EntityID,
				); err != nil {
					return nil, err
				}
				if _, err := tx.ExecContext(ctx, `DELETE FROM collection_items WHERE item_id = ?`, ent.EntityID); err != nil {
					return nil, err
				}
				if _, err := tx.ExecContext(ctx,
					`DELETE FROM sync_outbox WHERE entity_type = ? AND entity_id = ?`,
					syncproto.EntityTypeClipItem, ent.EntityID,
				); err != nil {
					return nil, err
				}
				if !localDeleted.Valid {
					res.Changed = true
				}
				if res.LatestRelay != nil && res.LatestRelay.ItemID == ent.EntityID {
					res.LatestRelay = nil
				}
				continue
			}

			if ent.Clip == nil || !isSyncableItem(string(ent.Clip.PrimaryType), ent.Clip.SourceAppID, ent.Clip.PreviewMeta) {
				continue
			}

			knownRemoteBlobIDs = append(knownRemoteBlobIDs, collectPayloadRemoteBlobIDs(ent.Clip)...)

			remoteClip := *ent.Clip
			if remoteClip.ID == "" {
				remoteClip.ID = ent.EntityID
			}

			// 前置检查本地是否已存在同 ID 记录并在进入跨 ID 碰撞消解前先行执行 LWW 门控，
			// 防止陈旧远端载荷误触发步骤 A 软删本地新编辑记录或回退已同步的新版本。
			var (
				existingUpdated    int64
				existingDeleted    sql.NullInt64
				existingLastCopied int64
				existingMeta       string
				existingDev        string
			)
			existErr := tx.QueryRowContext(ctx, `
				SELECT updated_at, deleted_at, last_copied_at, preview_meta, device_id
				FROM clip_items
				WHERE id = ?`,
				remoteClip.ID,
			).Scan(&existingUpdated, &existingDeleted, &existingLastCopied, &existingMeta, &existingDev)
			if existErr != nil && !errors.Is(existErr, sql.ErrNoRows) {
				return nil, existErr
			}
			rowExists := existErr == nil
			if rowExists {
				hasOutbox, err := hasOutboxEntryTx(ctx, tx, syncproto.EntityTypeClipItem, remoteClip.ID)
				if err != nil {
					return nil, err
				}
				if hasOutbox {
					if !remoteWinsLWW(ent.ClientUpdatedAt, ent.OriginDeviceID, existingUpdated, localDeviceID, localDeviceID) {
						continue
					}
				} else if !existingDeleted.Valid && !remoteWinsLWW(ent.ClientUpdatedAt, ent.OriginDeviceID, existingUpdated, existingDev, localDeviceID) {
					continue
				}
			}

			effectiveUpdatedAt := ent.ClientUpdatedAt
			storeDeviceID := ent.OriginDeviceID
			remoteEnhanced := false
			var prevCopiedForRelayOverride *int64

			// 步骤 A：跨 ID 同 content_hash 对称消解（防唯一索引冲突与双端互删）
			var (
				otherID         string
				otherPinnedInt  int
				otherCopyCount  int
				otherLastCopied int64
				otherUpdatedAt  int64
				otherMeta       string
				otherDev        string
			)
			otherErr := tx.QueryRowContext(ctx, `
				SELECT id, is_pinned, copy_count, last_copied_at, updated_at, preview_meta, device_id
				FROM clip_items
				WHERE content_hash = ? AND id != ? AND deleted_at IS NULL`,
				remoteClip.ContentHash, remoteClip.ID,
			).Scan(&otherID, &otherPinnedInt, &otherCopyCount, &otherLastCopied, &otherUpdatedAt, &otherMeta, &otherDev)
			if otherErr != nil && !errors.Is(otherErr, sql.ErrNoRows) {
				return nil, otherErr
			}

			if otherErr == nil && otherID != "" {
				winnerID := min(otherID, remoteClip.ID)
				loserID := max(otherID, remoteClip.ID)
				tombstoneTs := max(nowMs, otherUpdatedAt+1, ent.ClientUpdatedAt+1)
				if rowExists && existingUpdated+1 > tombstoneTs {
					tombstoneTs = existingUpdated + 1
				}

				otherPinned := otherPinnedInt == 1
				mergedPinned := otherPinned || remoteClip.IsPinned
				mergedCount := max(otherCopyCount, remoteClip.CopyCount, 1)
				mergedCopiedAt := max(otherLastCopied, remoteClip.LastCopiedAt)
				copiedDev := otherDev
				if ent.Clip.LastCopiedAt > otherLastCopied || (ent.Clip.LastCopiedAt == otherLastCopied && copiedDev == "") {
					copiedDev = ent.OriginDeviceID
				}

				if loserID == remoteClip.ID {
					// 本地旧 ID (otherID) 胜出，远端 remoteClip.ID 败出：为败出方写入或更新软删除墓碑行并入队
					if !rowExists {
						tombMeta := metaWithMergedInto(remoteClip.PreviewMeta, winnerID)
						createdAt := remoteClip.CreatedAt
						if createdAt <= 0 {
							createdAt = ent.ClientUpdatedAt
						}
						tombDev := localDeviceID
						if tombDev == "" {
							tombDev = ent.OriginDeviceID
						}
						pinnedVal := 0
						if remoteClip.IsPinned {
							pinnedVal = 1
						}
						if _, err := tx.ExecContext(ctx, `
							INSERT INTO clip_items(
								id, content_hash, primary_type, plain_text, char_count, byte_size, preview_meta,
								source_app_id, source_app_name, is_pinned, copy_count, last_copied_at,
								created_at, updated_at, deleted_at, device_id
							) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
							loserID, remoteClip.ContentHash, string(remoteClip.PrimaryType), remoteClip.PlainText,
							remoteClip.CharCount, remoteClip.ByteSize, tombMeta,
							remoteClip.SourceAppID, remoteClip.SourceAppName, pinnedVal,
							max(remoteClip.CopyCount, 1), remoteClip.LastCopiedAt,
							createdAt, tombstoneTs, tombstoneTs, tombDev,
						); err != nil {
							return nil, err
						}
					} else {
						tombMeta := metaWithMergedInto(existingMeta, winnerID)
						if _, err := tx.ExecContext(ctx,
							`UPDATE clip_items SET deleted_at = ?, updated_at = ?, preview_meta = ? WHERE id = ?`,
							tombstoneTs, tombstoneTs, tombMeta, loserID,
						); err != nil {
							return nil, err
						}
					}

					if err := migrateLoserLinksToWinnerTx(ctx, tx, loserID, winnerID, tombstoneTs, bound, localDeviceID); err != nil {
						return nil, err
					}
					if bound {
						if err := enqueueOutboxTx(ctx, tx, syncproto.EntityTypeClipItem, loserID, tombstoneTs); err != nil {
							return nil, err
						}
					}

					// 无论合并属性是否变化，均更新并入队 winnerID，确保败出方墓碑上云删除远端副本时云端始终保有存活 winnerID（且在快照对账中受 outboxSet 保护）
					winPinnedVal := 0
					if mergedPinned {
						winPinnedVal = 1
					}
					if _, err := tx.ExecContext(ctx, `
						UPDATE clip_items
						SET is_pinned = ?, copy_count = ?, last_copied_at = ?, updated_at = ?, device_id = ?
						WHERE id = ? AND deleted_at IS NULL`,
						winPinnedVal, mergedCount, mergedCopiedAt, tombstoneTs, copiedDev, winnerID,
					); err != nil {
						return nil, err
					}
					if bound {
						if err := enqueueOutboxTx(ctx, tx, syncproto.EntityTypeClipItem, winnerID, tombstoneTs); err != nil {
							return nil, err
						}
					}

					if remoteClip.PrimaryType == model.TypeImage {
						var otherMetaMap map[string]any
						if otherMeta != "" {
							_ = json.Unmarshal([]byte(otherMeta), &otherMetaMap)
						}
						otherThumbReady, _ := otherMetaMap["thumbReady"].(bool)
						imgHash := extractImageBlobHash(&remoteClip, otherMetaMap)
						if !otherThumbReady && !localThumbExistsOnDisk(s.dbPath, imgHash) {
							addThumbDownload(PendingThumbDownload{
								ItemID:        winnerID,
								ImageBlobHash: imgHash,
								ThumbPlainSHA: remoteClip.ThumbPlainSHA,
								ThumbBlobID:   remoteClip.ThumbBlobID,
							})
						}
					}
					addBlobPrefetches(winnerID, &remoteClip)
					recordRelayCandidate(winnerID, ent.OriginDeviceID, otherLastCopied, ent.Clip.LastCopiedAt)
					recordRemoteTransientEcho(ent.OriginDeviceID, &remoteClip)
					res.Changed = true
					continue
				}

				// winnerID == remoteClip.ID，本地 otherID 败出：先软删 otherID 释放唯一索引，再继续走步骤 B 落库 winnerID
				if err := migrateLoserLinksToWinnerTx(ctx, tx, loserID, winnerID, tombstoneTs, bound, localDeviceID); err != nil {
					return nil, err
				}
				tombMeta := metaWithMergedInto(otherMeta, winnerID)
				if _, err := tx.ExecContext(ctx,
					`UPDATE clip_items SET deleted_at = ?, updated_at = ?, preview_meta = ? WHERE id = ?`,
					tombstoneTs, tombstoneTs, tombMeta, loserID,
				); err != nil {
					return nil, err
				}
				if bound {
					if err := enqueueOutboxTx(ctx, tx, syncproto.EntityTypeClipItem, loserID, tombstoneTs); err != nil {
						return nil, err
					}
				}
				if res.LatestRelay != nil && res.LatestRelay.ItemID == loserID {
					res.LatestRelay.ItemID = winnerID
				}

				storeDeviceID = copiedDev
				remoteEnhanced = mergedPinned != remoteClip.IsPinned ||
					mergedCount != remoteClip.CopyCount ||
					mergedCopiedAt != remoteClip.LastCopiedAt
				remoteClip.IsPinned = mergedPinned
				remoteClip.CopyCount = mergedCount
				remoteClip.LastCopiedAt = mergedCopiedAt
				if remoteEnhanced {
					effectiveUpdatedAt = tombstoneTs
				}
				prevCopied := otherLastCopied
				prevCopiedForRelayOverride = &prevCopied
			}

			// 步骤 B：同 ID 写入或更新（前置已通过 LWW 门控）
			prevLocalCopiedAt := int64(0)
			if prevCopiedForRelayOverride != nil {
				prevLocalCopiedAt = *prevCopiedForRelayOverride
			} else if rowExists && !existingDeleted.Valid {
				prevLocalCopiedAt = existingLastCopied
			}

			finalMeta := remoteClip.PreviewMeta
			if finalMeta == "" {
				finalMeta = "{}"
			}
			if remoteClip.PrimaryType == model.TypeImage {
				metaMap := make(map[string]any)
				if err := json.Unmarshal([]byte(finalMeta), &metaMap); err != nil || metaMap == nil {
					metaMap = make(map[string]any)
				}
				imgBlobHash := extractImageBlobHash(&remoteClip, metaMap)
				if remoteClip.ThumbPlainSHA != "" {
					metaMap["thumbHash"] = remoteClip.ThumbPlainSHA
				}

				alreadyReady := localThumbExistsOnDisk(s.dbPath, imgBlobHash)
				if !alreadyReady && rowExists && !existingDeleted.Valid && existingMeta != "" {
					var prevMetaMap map[string]any
					if json.Unmarshal([]byte(existingMeta), &prevMetaMap) == nil {
						prevReady, _ := prevMetaMap["thumbReady"].(bool)
						prevBlobHash, _ := prevMetaMap["blobHash"].(string)
						if prevReady && prevBlobHash != "" && prevBlobHash == imgBlobHash {
							alreadyReady = true
						}
					}
				}
				metaMap["thumbReady"] = alreadyReady
				if mb, mErr := json.Marshal(metaMap); mErr == nil {
					finalMeta = string(mb)
				}
				if !alreadyReady {
					addThumbDownload(PendingThumbDownload{
						ItemID:        remoteClip.ID,
						ImageBlobHash: imgBlobHash,
						ThumbPlainSHA: remoteClip.ThumbPlainSHA,
						ThumbBlobID:   remoteClip.ThumbBlobID,
					})
				}
			}

			charCount := remoteClip.CharCount
			if charCount == 0 && remoteClip.PlainText != "" {
				charCount = utf8.RuneCountInString(remoteClip.PlainText)
			}
			createdAt := remoteClip.CreatedAt
			if createdAt <= 0 {
				createdAt = effectiveUpdatedAt
			}
			copyCount := max(remoteClip.CopyCount, 1)
			pinnedVal := 0
			if remoteClip.IsPinned {
				pinnedVal = 1
			}

			if !rowExists {
				if _, err := tx.ExecContext(ctx, `
					INSERT INTO clip_items(
						id, content_hash, primary_type, plain_text, char_count, byte_size, preview_meta,
						source_app_id, source_app_name, is_pinned, copy_count, last_copied_at,
						created_at, updated_at, deleted_at, device_id
					) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, NULL, ?)`,
					remoteClip.ID, remoteClip.ContentHash, string(remoteClip.PrimaryType), remoteClip.PlainText,
					charCount, remoteClip.ByteSize, finalMeta,
					remoteClip.SourceAppID, remoteClip.SourceAppName, pinnedVal,
					copyCount, remoteClip.LastCopiedAt,
					createdAt, effectiveUpdatedAt, storeDeviceID,
				); err != nil {
					return nil, err
				}
			} else {
				if _, err := tx.ExecContext(ctx, `
					UPDATE clip_items
					SET content_hash = ?, primary_type = ?, plain_text = ?, char_count = ?, byte_size = ?,
					    preview_meta = ?, source_app_id = ?, source_app_name = ?, is_pinned = ?,
					    copy_count = ?, last_copied_at = ?, created_at = ?, updated_at = ?,
					    deleted_at = NULL, device_id = ?
					WHERE id = ?`,
					remoteClip.ContentHash, string(remoteClip.PrimaryType), remoteClip.PlainText,
					charCount, remoteClip.ByteSize, finalMeta,
					remoteClip.SourceAppID, remoteClip.SourceAppName, pinnedVal,
					copyCount, remoteClip.LastCopiedAt, createdAt, effectiveUpdatedAt,
					storeDeviceID, remoteClip.ID,
				); err != nil {
					return nil, err
				}
			}

			var preservedLocalFileURL *FormatRecord
			if rowExists && remoteClip.PrimaryType == model.TypeFile {
				var uf FormatRecord
				if qErr := tx.QueryRowContext(ctx,
					`SELECT uti_type, byte_size, inline_data, COALESCE(blob_hash, '')
					 FROM clip_formats WHERE item_id = ? AND uti_type = ? LIMIT 1`,
					remoteClip.ID, model.FileURLFormatUTI,
				).Scan(&uf.UTIType, &uf.ByteSize, &uf.InlineData, &uf.BlobHash); qErr == nil {
					preservedLocalFileURL = &uf
				}
			}

			if _, err := tx.ExecContext(ctx, `DELETE FROM clip_formats WHERE item_id = ?`, remoteClip.ID); err != nil {
				return nil, err
			}
			fmtRecords := make([]FormatRecord, 0, len(remoteClip.Formats)+1)
			if preservedLocalFileURL != nil {
				fmtRecords = append(fmtRecords, *preservedLocalFileURL)
			}
			for _, f := range remoteClip.Formats {
				if remoteClip.PrimaryType == model.TypeFile && f.UTIType == model.FileURLFormatUTI {
					continue
				}
				fmtRecords = append(fmtRecords, FormatRecord{
					UTIType:    f.UTIType,
					ByteSize:   f.ByteSize,
					InlineData: f.InlineData,
					BlobHash:   f.PlainBlobSHA,
				})
			}
			if err := insertFormatsTx(ctx, tx, remoteClip.ID, fmtRecords); err != nil {
				return nil, err
			}

			if remoteEnhanced && bound {
				if err := enqueueOutboxTx(ctx, tx, syncproto.EntityTypeClipItem, remoteClip.ID, effectiveUpdatedAt); err != nil {
					return nil, err
				}
			} else {
				if _, err := tx.ExecContext(ctx,
					`DELETE FROM sync_outbox WHERE entity_type = ? AND entity_id = ?`,
					syncproto.EntityTypeClipItem, remoteClip.ID,
				); err != nil {
					return nil, err
				}
			}

			addBlobPrefetches(remoteClip.ID, &remoteClip)
			recordRelayCandidate(remoteClip.ID, ent.OriginDeviceID, prevLocalCopiedAt, ent.Clip.LastCopiedAt)
			recordRemoteTransientEcho(ent.OriginDeviceID, &remoteClip)
			res.Changed = true

		case syncproto.EntityTypeCollection:
			if ent.DeletedAt != nil {
				var localUpdated int64
				var localDeleted sql.NullInt64
				var localDev string
				qErr := tx.QueryRowContext(ctx,
					`SELECT updated_at, deleted_at, origin_device_id FROM collections WHERE id = ?`,
					ent.EntityID,
				).Scan(&localUpdated, &localDeleted, &localDev)
				if errors.Is(qErr, sql.ErrNoRows) {
					continue
				}
				if qErr != nil {
					return nil, qErr
				}
				hasOutbox, err := hasOutboxEntryTx(ctx, tx, syncproto.EntityTypeCollection, ent.EntityID)
				if err != nil {
					return nil, err
				}
				localTieDev := localDev
				if hasOutbox {
					localTieDev = localDeviceID
				}
				if !remoteWinsLWW(ent.ClientUpdatedAt, ent.OriginDeviceID, localUpdated, localTieDev, localDeviceID) {
					continue
				}
				delTs := *ent.DeletedAt
				if delTs <= 0 {
					delTs = ent.ClientUpdatedAt
				}
				if _, err := tx.ExecContext(ctx,
					`UPDATE collections SET deleted_at = ?, updated_at = ?, origin_device_id = ? WHERE id = ?`,
					delTs, ent.ClientUpdatedAt, ent.OriginDeviceID, ent.EntityID,
				); err != nil {
					return nil, err
				}
				if _, err := tx.ExecContext(ctx, `DELETE FROM collection_items WHERE collection_id = ?`, ent.EntityID); err != nil {
					return nil, err
				}
				if _, err := tx.ExecContext(ctx,
					`DELETE FROM sync_outbox WHERE entity_type = ? AND entity_id = ?`,
					syncproto.EntityTypeCollection, ent.EntityID,
				); err != nil {
					return nil, err
				}
				if !localDeleted.Valid {
					res.Changed = true
					touchedCollections = true
				}
				continue
			}

			if ent.Col == nil {
				continue
			}
			colID := ent.Col.ID
			if colID == "" {
				colID = ent.EntityID
			}
			icon := ent.Col.Icon
			if icon == "" {
				icon = "folder"
			}
			createdAt := ent.Col.CreatedAt
			if createdAt <= 0 {
				createdAt = ent.ClientUpdatedAt
			}

			var localUpdated int64
			var localDeleted sql.NullInt64
			var localDev string
			qErr := tx.QueryRowContext(ctx,
				`SELECT updated_at, deleted_at, origin_device_id FROM collections WHERE id = ?`,
				colID,
			).Scan(&localUpdated, &localDeleted, &localDev)
			if errors.Is(qErr, sql.ErrNoRows) {
				if _, err := tx.ExecContext(ctx, `
					INSERT INTO collections(id, name, icon, sort_order, created_at, updated_at, deleted_at, origin_device_id)
					VALUES (?, ?, ?, ?, ?, ?, NULL, ?)`,
					colID, ent.Col.Name, icon, ent.Col.SortOrder, createdAt, ent.ClientUpdatedAt, ent.OriginDeviceID,
				); err != nil {
					return nil, err
				}
			} else if qErr != nil {
				return nil, qErr
			} else {
				hasOutbox, err := hasOutboxEntryTx(ctx, tx, syncproto.EntityTypeCollection, colID)
				if err != nil {
					return nil, err
				}
				if hasOutbox {
					if !remoteWinsLWW(ent.ClientUpdatedAt, ent.OriginDeviceID, localUpdated, localDeviceID, localDeviceID) {
						continue
					}
				} else if !localDeleted.Valid && !remoteWinsLWW(ent.ClientUpdatedAt, ent.OriginDeviceID, localUpdated, localDev, localDeviceID) {
					continue
				}
				if _, err := tx.ExecContext(ctx, `
					UPDATE collections
					SET name = ?, icon = ?, sort_order = ?, created_at = ?, updated_at = ?, deleted_at = NULL, origin_device_id = ?
					WHERE id = ?`,
					ent.Col.Name, icon, ent.Col.SortOrder, createdAt, ent.ClientUpdatedAt, ent.OriginDeviceID, colID,
				); err != nil {
					return nil, err
				}
			}
			if _, err := tx.ExecContext(ctx,
				`DELETE FROM sync_outbox WHERE entity_type = ? AND entity_id = ?`,
				syncproto.EntityTypeCollection, colID,
			); err != nil {
				return nil, err
			}
			touchedCollections = true
			res.Changed = true

		case syncproto.EntityTypeCollectionItem:
			var colID, itemID string
			if ent.Link != nil && ent.Link.CollectionID != "" && ent.Link.ItemID != "" {
				colID = ent.Link.CollectionID
				itemID = ent.Link.ItemID
			} else {
				var ok bool
				colID, itemID, ok = syncproto.SplitCollectionItemEntityID(ent.EntityID)
				if !ok {
					continue
				}
			}
			linkEntityID := syncproto.MakeCollectionItemEntityID(colID, itemID)

			if ent.DeletedAt != nil {
				delTs := *ent.DeletedAt
				if delTs <= 0 {
					delTs = ent.ClientUpdatedAt
				}
				var prevDeleted sql.NullInt64
				var prevUpdated int64
				var prevDev string
				qErr := tx.QueryRowContext(ctx, `
					SELECT deleted_at, updated_at, origin_device_id
					FROM sync_collection_links
					WHERE collection_id = ? AND item_id = ?`,
					colID, itemID,
				).Scan(&prevDeleted, &prevUpdated, &prevDev)
				if errors.Is(qErr, sql.ErrNoRows) {
					if _, err := tx.ExecContext(ctx, `
						INSERT INTO sync_collection_links(collection_id, item_id, added_at, deleted_at, updated_at, origin_device_id)
						VALUES (?, ?, ?, ?, ?, ?)`,
						colID, itemID, ent.ClientUpdatedAt, delTs, ent.ClientUpdatedAt, ent.OriginDeviceID,
					); err != nil {
						return nil, err
					}
				} else if qErr != nil {
					return nil, qErr
				} else {
					hasOutbox, err := hasOutboxEntryTx(ctx, tx, syncproto.EntityTypeCollectionItem, linkEntityID)
					if err != nil {
						return nil, err
					}
					localTieDev := prevDev
					if hasOutbox {
						localTieDev = localDeviceID
					}
					if !remoteWinsLWW(ent.ClientUpdatedAt, ent.OriginDeviceID, prevUpdated, localTieDev, localDeviceID) {
						continue
					}
					if _, err := tx.ExecContext(ctx, `
						UPDATE sync_collection_links
						SET deleted_at = ?, updated_at = ?, origin_device_id = ?
						WHERE collection_id = ? AND item_id = ?`,
						delTs, ent.ClientUpdatedAt, ent.OriginDeviceID, colID, itemID,
					); err != nil {
						return nil, err
					}
					if !prevDeleted.Valid {
						res.Changed = true
					}
				}
				if _, err := tx.ExecContext(ctx,
					`DELETE FROM sync_outbox WHERE entity_type = ? AND entity_id = ?`,
					syncproto.EntityTypeCollectionItem, linkEntityID,
				); err != nil {
					return nil, err
				}
				continue
			}

			addedAt := ent.ClientUpdatedAt
			if ent.Link != nil && ent.Link.AddedAt > 0 {
				addedAt = ent.Link.AddedAt
			}

			// 先对 (colID, itemID) 执行 sync_collection_links LWW 校验（无论当前是存活还是墓碑，陈旧关联绝不可覆盖较新墓碑或重触发重定向）
			var prevDeleted sql.NullInt64
			var prevUpdated int64
			var prevDev string
			qErr := tx.QueryRowContext(ctx, `
				SELECT deleted_at, updated_at, origin_device_id
				FROM sync_collection_links
				WHERE collection_id = ? AND item_id = ?`,
				colID, itemID,
			).Scan(&prevDeleted, &prevUpdated, &prevDev)
			if qErr != nil && !errors.Is(qErr, sql.ErrNoRows) {
				return nil, qErr
			}
			linkRowExists := qErr == nil
			if linkRowExists {
				hasOutbox, err := hasOutboxEntryTx(ctx, tx, syncproto.EntityTypeCollectionItem, linkEntityID)
				if err != nil {
					return nil, err
				}
				localTieDev := prevDev
				if hasOutbox {
					localTieDev = localDeviceID
				}
				if !remoteWinsLWW(ent.ClientUpdatedAt, ent.OriginDeviceID, prevUpdated, localTieDev, localDeviceID) {
					continue
				}
			}

			// 若目标 itemID 已被对称哈希冲突消解合并至存活的 winnerID，为败出关联落墓碑，并在 winnerID 无更新解绑墓碑时重定向激活
			mergedWinner, err := resolveMergedWinnerTx(ctx, tx, itemID)
			if err != nil {
				return nil, err
			}
			if mergedWinner != "" {
				redirectTs := max(nowMs, ent.ClientUpdatedAt+1)
				delTs := redirectTs
				oldLinkTs, err := upsertSyncCollectionLinkTx(ctx, tx, colID, itemID, addedAt, &delTs, redirectTs, localDeviceID)
				if err != nil {
					return nil, err
				}
				if bound {
					if err := enqueueOutboxTx(ctx, tx, syncproto.EntityTypeCollectionItem, linkEntityID, oldLinkTs); err != nil {
						return nil, err
					}
				}
				newerWinDel, err := winnerLinkHasNewerDeleteTx(ctx, tx, colID, mergedWinner, ent.ClientUpdatedAt, ent.OriginDeviceID, localDeviceID)
				if err != nil {
					return nil, err
				}
				if !newerWinDel {
					newLinkTs, err := upsertSyncCollectionLinkTx(ctx, tx, colID, mergedWinner, addedAt, nil, redirectTs, localDeviceID)
					if err != nil {
						return nil, err
					}
					if bound {
						if err := enqueueOutboxTx(ctx, tx, syncproto.EntityTypeCollectionItem, syncproto.MakeCollectionItemEntityID(colID, mergedWinner), newLinkTs); err != nil {
							return nil, err
						}
					}
				}
				res.Changed = true
				continue
			}

			if !linkRowExists {
				if _, err := tx.ExecContext(ctx, `
					INSERT INTO sync_collection_links(collection_id, item_id, added_at, deleted_at, updated_at, origin_device_id)
					VALUES (?, ?, ?, NULL, ?, ?)`,
					colID, itemID, addedAt, ent.ClientUpdatedAt, ent.OriginDeviceID,
				); err != nil {
					return nil, err
				}
			} else {
				if _, err := tx.ExecContext(ctx, `
					UPDATE sync_collection_links
					SET added_at = ?, deleted_at = NULL, updated_at = ?, origin_device_id = ?
					WHERE collection_id = ? AND item_id = ?`,
					addedAt, ent.ClientUpdatedAt, ent.OriginDeviceID, colID, itemID,
				); err != nil {
					return nil, err
				}
			}
			if _, err := tx.ExecContext(ctx,
				`DELETE FROM sync_outbox WHERE entity_type = ? AND entity_id = ?`,
				syncproto.EntityTypeCollectionItem, linkEntityID,
			); err != nil {
				return nil, err
			}
			res.Changed = true

		case syncproto.EntityTypePhraseGroup:
			if ent.DeletedAt != nil {
				var localUpdated int64
				var localDeleted sql.NullInt64
				var localDev string
				qErr := tx.QueryRowContext(ctx,
					`SELECT updated_at, deleted_at, origin_device_id FROM phrase_groups WHERE id = ?`,
					ent.EntityID,
				).Scan(&localUpdated, &localDeleted, &localDev)
				if errors.Is(qErr, sql.ErrNoRows) {
					continue
				}
				if qErr != nil {
					return nil, qErr
				}
				hasOutbox, err := hasOutboxEntryTx(ctx, tx, syncproto.EntityTypePhraseGroup, ent.EntityID)
				if err != nil {
					return nil, err
				}
				localTieDev := localDev
				if hasOutbox {
					localTieDev = localDeviceID
				}
				if !remoteWinsLWW(ent.ClientUpdatedAt, ent.OriginDeviceID, localUpdated, localTieDev, localDeviceID) {
					continue
				}
				delTs := *ent.DeletedAt
				if delTs <= 0 {
					delTs = ent.ClientUpdatedAt
				}
				if _, err := tx.ExecContext(ctx,
					`UPDATE phrase_groups SET deleted_at = ?, updated_at = ?, origin_device_id = ? WHERE id = ?`,
					delTs, ent.ClientUpdatedAt, ent.OriginDeviceID, ent.EntityID,
				); err != nil {
					return nil, err
				}
				if _, err := tx.ExecContext(ctx,
					`DELETE FROM sync_outbox WHERE entity_type = ? AND entity_id = ?`,
					syncproto.EntityTypePhraseGroup, ent.EntityID,
				); err != nil {
					return nil, err
				}
				if !localDeleted.Valid {
					res.PhrasesChanged = true
					touchedPhraseGroups = true
				}
				continue
			}

			if ent.PhraseGroup == nil {
				continue
			}
			grpID := ent.PhraseGroup.ID
			if grpID == "" {
				grpID = ent.EntityID
			}
			createdAt := ent.PhraseGroup.CreatedAt
			if createdAt <= 0 {
				createdAt = ent.ClientUpdatedAt
			}

			var localUpdated int64
			var localDeleted sql.NullInt64
			var localDev string
			qErr := tx.QueryRowContext(ctx,
				`SELECT updated_at, deleted_at, origin_device_id FROM phrase_groups WHERE id = ?`,
				grpID,
			).Scan(&localUpdated, &localDeleted, &localDev)
			if errors.Is(qErr, sql.ErrNoRows) {
				if _, err := tx.ExecContext(ctx, `
					INSERT INTO phrase_groups(id, name, sort_order, created_at, updated_at, deleted_at, origin_device_id)
					VALUES (?, ?, ?, ?, ?, NULL, ?)`,
					grpID, ent.PhraseGroup.Name, ent.PhraseGroup.SortOrder, createdAt, ent.ClientUpdatedAt, ent.OriginDeviceID,
				); err != nil {
					return nil, err
				}
			} else if qErr != nil {
				return nil, qErr
			} else {
				hasOutbox, err := hasOutboxEntryTx(ctx, tx, syncproto.EntityTypePhraseGroup, grpID)
				if err != nil {
					return nil, err
				}
				if hasOutbox {
					if !remoteWinsLWW(ent.ClientUpdatedAt, ent.OriginDeviceID, localUpdated, localDeviceID, localDeviceID) {
						continue
					}
				} else if !localDeleted.Valid && !remoteWinsLWW(ent.ClientUpdatedAt, ent.OriginDeviceID, localUpdated, localDev, localDeviceID) {
					continue
				}
				if _, err := tx.ExecContext(ctx, `
					UPDATE phrase_groups
					SET name = ?, sort_order = ?, created_at = ?, updated_at = ?, deleted_at = NULL, origin_device_id = ?
					WHERE id = ?`,
					ent.PhraseGroup.Name, ent.PhraseGroup.SortOrder, createdAt, ent.ClientUpdatedAt, ent.OriginDeviceID, grpID,
				); err != nil {
					return nil, err
				}
			}
			if _, err := tx.ExecContext(ctx,
				`DELETE FROM sync_outbox WHERE entity_type = ? AND entity_id = ?`,
				syncproto.EntityTypePhraseGroup, grpID,
			); err != nil {
				return nil, err
			}
			touchedPhraseGroups = true
			res.PhrasesChanged = true

		case syncproto.EntityTypePhraseSlot:
			var grpID string
			var slotNum int
			if ent.PhraseSlot != nil && ent.PhraseSlot.GroupID != "" && ent.PhraseSlot.SlotNum >= 1 && ent.PhraseSlot.SlotNum <= model.PhraseSlotCount {
				grpID = ent.PhraseSlot.GroupID
				slotNum = ent.PhraseSlot.SlotNum
			} else {
				var ok bool
				grpID, slotNum, ok = syncproto.SplitPhraseSlotEntityID(ent.EntityID)
				if !ok {
					continue
				}
			}
			slotEntityID := syncproto.MakePhraseSlotEntityID(grpID, slotNum)

			if ent.DeletedAt != nil || ent.PhraseSlot == nil || strings.TrimSpace(ent.PhraseSlot.Content) == "" {
				delTs := ent.ClientUpdatedAt
				if ent.DeletedAt != nil && *ent.DeletedAt > 0 {
					delTs = *ent.DeletedAt
				}
				var prevDeleted sql.NullInt64
				var prevUpdated int64
				var prevDev string
				qErr := tx.QueryRowContext(ctx, `
					SELECT deleted_at, updated_at, origin_device_id
					FROM phrase_slots
					WHERE group_id = ? AND slot_num = ?`,
					grpID, slotNum,
				).Scan(&prevDeleted, &prevUpdated, &prevDev)
				if errors.Is(qErr, sql.ErrNoRows) {
					if _, err := tx.ExecContext(ctx, `
						INSERT INTO phrase_slots(group_id, slot_num, title, content, created_at, updated_at, deleted_at, origin_device_id)
						VALUES (?, ?, '', '', ?, ?, ?, ?)`,
						grpID, slotNum, ent.ClientUpdatedAt, ent.ClientUpdatedAt, delTs, ent.OriginDeviceID,
					); err != nil {
						return nil, err
					}
				} else if qErr != nil {
					return nil, qErr
				} else {
					hasOutbox, err := hasOutboxEntryTx(ctx, tx, syncproto.EntityTypePhraseSlot, slotEntityID)
					if err != nil {
						return nil, err
					}
					localTieDev := prevDev
					if hasOutbox {
						localTieDev = localDeviceID
					}
					if !remoteWinsLWW(ent.ClientUpdatedAt, ent.OriginDeviceID, prevUpdated, localTieDev, localDeviceID) {
						continue
					}
					if _, err := tx.ExecContext(ctx, `
						UPDATE phrase_slots
						SET title = '', content = '', deleted_at = ?, updated_at = ?, origin_device_id = ?
						WHERE group_id = ? AND slot_num = ?`,
						delTs, ent.ClientUpdatedAt, ent.OriginDeviceID, grpID, slotNum,
					); err != nil {
						return nil, err
					}
					if !prevDeleted.Valid {
						res.PhrasesChanged = true
					}
				}
				if _, err := tx.ExecContext(ctx,
					`DELETE FROM sync_outbox WHERE entity_type = ? AND entity_id = ?`,
					syncproto.EntityTypePhraseSlot, slotEntityID,
				); err != nil {
					return nil, err
				}
				continue
			}

			createdAt := ent.PhraseSlot.CreatedAt
			if createdAt <= 0 {
				createdAt = ent.ClientUpdatedAt
			}
			var prevDeleted sql.NullInt64
			var prevUpdated int64
			var prevDev string
			qErr := tx.QueryRowContext(ctx, `
				SELECT deleted_at, updated_at, origin_device_id
				FROM phrase_slots
				WHERE group_id = ? AND slot_num = ?`,
				grpID, slotNum,
			).Scan(&prevDeleted, &prevUpdated, &prevDev)
			if errors.Is(qErr, sql.ErrNoRows) {
				if _, err := tx.ExecContext(ctx, `
					INSERT INTO phrase_slots(group_id, slot_num, title, content, created_at, updated_at, deleted_at, origin_device_id)
					VALUES (?, ?, ?, ?, ?, ?, NULL, ?)`,
					grpID, slotNum, strings.TrimSpace(ent.PhraseSlot.Title), ent.PhraseSlot.Content, createdAt, ent.ClientUpdatedAt, ent.OriginDeviceID,
				); err != nil {
					return nil, err
				}
			} else if qErr != nil {
				return nil, qErr
			} else {
				hasOutbox, err := hasOutboxEntryTx(ctx, tx, syncproto.EntityTypePhraseSlot, slotEntityID)
				if err != nil {
					return nil, err
				}
				localTieDev := prevDev
				if hasOutbox {
					localTieDev = localDeviceID
				}
				if !remoteWinsLWW(ent.ClientUpdatedAt, ent.OriginDeviceID, prevUpdated, localTieDev, localDeviceID) {
					continue
				}
				if _, err := tx.ExecContext(ctx, `
					UPDATE phrase_slots
					SET title = ?, content = ?, created_at = ?, updated_at = ?, deleted_at = NULL, origin_device_id = ?
					WHERE group_id = ? AND slot_num = ?`,
					strings.TrimSpace(ent.PhraseSlot.Title), ent.PhraseSlot.Content, createdAt, ent.ClientUpdatedAt, ent.OriginDeviceID, grpID, slotNum,
				); err != nil {
					return nil, err
				}
			}
			if _, err := tx.ExecContext(ctx,
				`DELETE FROM sync_outbox WHERE entity_type = ? AND entity_id = ?`,
				syncproto.EntityTypePhraseSlot, slotEntityID,
			); err != nil {
				return nil, err
			}
			res.PhrasesChanged = true

		case syncproto.EntityTypeUserSettings:
			if ent.DeletedAt != nil || ent.Settings == nil || ent.EntityID != syncproto.UserSettingsEntityID {
				continue
			}
			_, localUpdated, localDev, exists, sErr := loadUserSettingsStateTx(ctx, tx)
			if sErr != nil {
				return nil, sErr
			}
			if exists && localUpdated > 0 {
				hasOutbox, oErr := hasOutboxEntryTx(ctx, tx, syncproto.EntityTypeUserSettings, syncproto.UserSettingsEntityID)
				if oErr != nil {
					return nil, oErr
				}
				localTieDev := localDev
				if hasOutbox {
					localTieDev = localDeviceID
				}
				if !remoteWinsLWW(ent.ClientUpdatedAt, ent.OriginDeviceID, localUpdated, localTieDev, localDeviceID) {
					continue
				}
			}
			mergedSettings := *ent.Settings
			if mergedSettings.ByOS == nil {
				mergedSettings.ByOS = make(map[string]syncproto.OSSpecificSettings)
			}
			if err := saveUserSettingsStateTx(ctx, tx, mergedSettings, ent.ClientUpdatedAt, ent.OriginDeviceID); err != nil {
				return nil, err
			}
			if _, err := tx.ExecContext(ctx,
				`DELETE FROM sync_outbox WHERE entity_type = ? AND entity_id = ?`,
				syncproto.EntityTypeUserSettings, syncproto.UserSettingsEntityID,
			); err != nil {
				return nil, err
			}
			copied := mergedSettings
			res.AppliedSettings = &copied
		}
	}

	if touchedPhraseGroups {
		var nonDefaultCount int
		if err := tx.QueryRowContext(ctx,
			`SELECT COUNT(*) FROM phrase_groups WHERE deleted_at IS NULL AND id != ?`,
			model.DefaultPhraseGroupID,
		).Scan(&nonDefaultCount); err == nil && nonDefaultCount > 0 {
			hasDefaultOutbox, _ := hasOutboxEntryTx(ctx, tx, syncproto.EntityTypePhraseGroup, model.DefaultPhraseGroupID)
			if !hasDefaultOutbox {
				_, _ = tx.ExecContext(ctx, `
					UPDATE phrase_groups
					SET deleted_at = 1
					WHERE id = ?
					  AND deleted_at IS NULL
					  AND updated_at <= 1
					  AND NOT EXISTS (
					      SELECT 1 FROM phrase_slots s
					      WHERE s.group_id = phrase_groups.id AND s.deleted_at IS NULL
					  )`,
					model.DefaultPhraseGroupID,
				)
			}
		}
	}

	if touchedCollections {
		if err := disambiguateCollectionNamesTx(ctx, tx); err != nil {
			return nil, err
		}
	}

	materializedChanged, err := materializeSyncCollectionLinksTx(ctx, tx)
	if err != nil {
		return nil, err
	}
	if materializedChanged {
		res.Changed = true
	}

	if err := markBlobsSyncedTx(ctx, tx, vaultEpoch, knownRemoteBlobIDs, nowMs); err != nil {
		return nil, err
	}

	if err := tx.Commit(); err != nil {
		return nil, err
	}
	if len(pendingTransientEchoKeys) > 0 {
		s.RecordClipboardEcho(pendingTransientEchoKeys, 20*time.Second)
	}
	return res, nil
}

func stripDisambigSuffix(name string) (base string, ok bool) {
	if !strings.HasSuffix(name, ")") {
		return "", false
	}
	idx := strings.LastIndex(name, " (")
	if idx <= 0 {
		return "", false
	}
	numStr := name[idx+2 : len(name)-1]
	n, err := strconv.Atoi(numStr)
	if err != nil || n < 2 {
		return "", false
	}
	return name[:idx], true
}

func disambiguateCollectionNamesTx(ctx context.Context, tx *sql.Tx) error {
	type colRow struct {
		id   string
		name string
	}
	rows, err := tx.QueryContext(ctx, `
		SELECT id, name
		FROM collections
		WHERE deleted_at IS NULL
		ORDER BY created_at ASC, id ASC`,
	)
	if err != nil {
		return err
	}
	var cols []colRow
	for rows.Next() {
		var c colRow
		if scanErr := rows.Scan(&c.id, &c.name); scanErr != nil {
			_ = rows.Close()
			return scanErr
		}
		cols = append(cols, c)
	}
	if rowsErr := rows.Err(); rowsErr != nil {
		_ = rows.Close()
		return rowsErr
	}
	_ = rows.Close()

	usedNames := make(map[string]struct{}, len(cols))
	for _, c := range cols {
		candidate := c.name
		if _, taken := usedNames[candidate]; taken {
			base := c.name
			if stripped, ok := stripDisambigSuffix(c.name); ok {
				if _, baseUsed := usedNames[stripped]; baseUsed {
					base = stripped
				}
			}
			for n := 2; ; n++ {
				tryName := fmt.Sprintf("%s (%d)", base, n)
				if _, exists := usedNames[tryName]; !exists {
					candidate = tryName
					break
				}
			}
		}
		usedNames[candidate] = struct{}{}
		if candidate != c.name {
			if _, err := tx.ExecContext(ctx, `UPDATE collections SET name = ? WHERE id = ?`, candidate, c.id); err != nil {
				return err
			}
		}
	}
	return nil
}

func materializeSyncCollectionLinksTx(ctx context.Context, tx *sql.Tx) (bool, error) {
	changed := false

	insRes, err := tx.ExecContext(ctx, `
		INSERT OR IGNORE INTO collection_items(collection_id, item_id, added_at)
		SELECT l.collection_id, l.item_id, l.added_at
		FROM sync_collection_links l
		JOIN collections c ON c.id = l.collection_id AND c.deleted_at IS NULL
		JOIN clip_items i ON i.id = l.item_id AND i.deleted_at IS NULL
		WHERE l.deleted_at IS NULL`,
	)
	if err != nil {
		return false, err
	}
	if n, _ := insRes.RowsAffected(); n > 0 {
		changed = true
	}

	delRes, err := tx.ExecContext(ctx, `
		DELETE FROM collection_items
		WHERE EXISTS (
			SELECT 1 FROM sync_collection_links l
			WHERE l.collection_id = collection_items.collection_id
			  AND l.item_id = collection_items.item_id
			  AND l.deleted_at IS NOT NULL
		)`,
	)
	if err != nil {
		return false, err
	}
	if n, _ := delRes.RowsAffected(); n > 0 {
		changed = true
	}

	return changed, nil
}

func (s *SQLiteStore) FinalizeSnapshotReconciliation(
	ctx context.Context,
	prevLastSyncAt int64,
	aliveClipIDs map[string]struct{},
	aliveColIDs map[string]struct{},
	aliveLinkIDs map[string]struct{},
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

	// 1. 加载当前仍在 sync_outbox 中的本地离线待推实体集合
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

	// 2. 对账 clip_items：清理不在远端存活集、不在 Outbox、可同步且 created_at < prevLastSyncAt 的旧记录（不入队 Outbox）
	type localClip struct {
		id          string
		updatedAt   int64
		createdAt   int64
		primaryType string
		sourceAppID string
		previewMeta string
	}
	cRows, err := tx.QueryContext(ctx, `
		SELECT id, updated_at, created_at, primary_type, source_app_id, preview_meta
		FROM clip_items
		WHERE deleted_at IS NULL`,
	)
	if err != nil {
		return false, err
	}
	var localClips []localClip
	for cRows.Next() {
		var lc localClip
		if scanErr := cRows.Scan(&lc.id, &lc.updatedAt, &lc.createdAt, &lc.primaryType, &lc.sourceAppID, &lc.previewMeta); scanErr != nil {
			_ = cRows.Close()
			return false, scanErr
		}
		localClips = append(localClips, lc)
	}
	if rowsErr := cRows.Err(); rowsErr != nil {
		_ = cRows.Close()
		return false, rowsErr
	}
	_ = cRows.Close()

	unsyncableItemIDs := make(map[string]struct{})
	for _, lc := range localClips {
		if !isSyncableItem(lc.primaryType, lc.sourceAppID, lc.previewMeta) {
			unsyncableItemIDs[lc.id] = struct{}{}
			continue
		}
		if _, ok := aliveClipIDs[lc.id]; ok {
			continue
		}
		if _, queued := outboxSet[syncproto.EntityTypeClipItem+"|"+lc.id]; queued {
			continue
		}
		if lc.createdAt >= prevLastSyncAt {
			continue
		}
		nextTs := monotonicNextTs(nowMs, lc.updatedAt)
		if _, err := tx.ExecContext(ctx,
			`UPDATE clip_items SET deleted_at = ?, updated_at = ? WHERE id = ?`,
			nextTs, nextTs, lc.id,
		); err != nil {
			return false, err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM collection_items WHERE item_id = ?`, lc.id); err != nil {
			return false, err
		}
		changed = true
	}

	// 3. 对账 collections：清理不在远端存活集、不在 Outbox 且 created_at < prevLastSyncAt 的旧收藏夹（不入队 Outbox）
	type localCol struct {
		id        string
		updatedAt int64
		createdAt int64
	}
	colRows, err := tx.QueryContext(ctx, `
		SELECT id, updated_at, created_at
		FROM collections
		WHERE deleted_at IS NULL`,
	)
	if err != nil {
		return false, err
	}
	var localCols []localCol
	for colRows.Next() {
		var c localCol
		if scanErr := colRows.Scan(&c.id, &c.updatedAt, &c.createdAt); scanErr != nil {
			_ = colRows.Close()
			return false, scanErr
		}
		localCols = append(localCols, c)
	}
	if rowsErr := colRows.Err(); rowsErr != nil {
		_ = colRows.Close()
		return false, rowsErr
	}
	_ = colRows.Close()

	for _, c := range localCols {
		if _, ok := aliveColIDs[c.id]; ok {
			continue
		}
		if _, queued := outboxSet[syncproto.EntityTypeCollection+"|"+c.id]; queued {
			continue
		}
		if c.createdAt >= prevLastSyncAt {
			continue
		}
		nextTs := monotonicNextTs(nowMs, c.updatedAt)
		if _, err := tx.ExecContext(ctx,
			`UPDATE collections SET deleted_at = ?, updated_at = ? WHERE id = ?`,
			nextTs, nextTs, c.id,
		); err != nil {
			return false, err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM collection_items WHERE collection_id = ?`, c.id); err != nil {
			return false, err
		}
		changed = true
	}

	// 4. 对账 sync_collection_links（检查 added_at < prevLastSyncAt）并同步清理 collection_items 物化表
	type localLink struct {
		colID     string
		itemID    string
		addedAt   int64
		updatedAt int64
	}
	lRows, err := tx.QueryContext(ctx, `
		SELECT collection_id, item_id, added_at, updated_at
		FROM sync_collection_links
		WHERE deleted_at IS NULL`,
	)
	if err != nil {
		return false, err
	}
	var links []localLink
	for lRows.Next() {
		var l localLink
		if scanErr := lRows.Scan(&l.colID, &l.itemID, &l.addedAt, &l.updatedAt); scanErr != nil {
			_ = lRows.Close()
			return false, scanErr
		}
		links = append(links, l)
	}
	if rowsErr := lRows.Err(); rowsErr != nil {
		_ = lRows.Close()
		return false, rowsErr
	}
	_ = lRows.Close()

	for _, l := range links {
		if _, unsyncable := unsyncableItemIDs[l.itemID]; unsyncable {
			continue
		}
		entityID := syncproto.MakeCollectionItemEntityID(l.colID, l.itemID)
		if _, ok := aliveLinkIDs[entityID]; ok {
			continue
		}
		if _, queued := outboxSet[syncproto.EntityTypeCollectionItem+"|"+entityID]; queued {
			continue
		}
		if l.addedAt >= prevLastSyncAt {
			continue
		}
		nextTs := monotonicNextTs(nowMs, l.updatedAt)
		if _, err := tx.ExecContext(ctx, `
			UPDATE sync_collection_links
			SET deleted_at = ?, updated_at = ?
			WHERE collection_id = ? AND item_id = ?`,
			nextTs, nextTs, l.colID, l.itemID,
		); err != nil {
			return false, err
		}
		changed = true
	}

	// 兜底检查直接存在于 collection_items 但未在 sync_collection_links 中的旧可同步孤儿关联
	type matLink struct {
		colID   string
		itemID  string
		addedAt int64
	}
	mRows, err := tx.QueryContext(ctx, `
		SELECT ci.collection_id, ci.item_id, ci.added_at
		FROM collection_items ci
		JOIN clip_items i ON i.id = ci.item_id
		WHERE i.source_app_id != ?`,
		model.BenchmarkAppBundleID,
	)
	if err != nil {
		return false, err
	}
	var matLinks []matLink
	for mRows.Next() {
		var ml matLink
		if scanErr := mRows.Scan(&ml.colID, &ml.itemID, &ml.addedAt); scanErr != nil {
			_ = mRows.Close()
			return false, scanErr
		}
		matLinks = append(matLinks, ml)
	}
	if rowsErr := mRows.Err(); rowsErr != nil {
		_ = mRows.Close()
		return false, rowsErr
	}
	_ = mRows.Close()

	for _, ml := range matLinks {
		if _, unsyncable := unsyncableItemIDs[ml.itemID]; unsyncable {
			continue
		}
		entityID := syncproto.MakeCollectionItemEntityID(ml.colID, ml.itemID)
		if _, ok := aliveLinkIDs[entityID]; ok {
			continue
		}
		if _, queued := outboxSet[syncproto.EntityTypeCollectionItem+"|"+entityID]; queued {
			continue
		}
		if ml.addedAt >= prevLastSyncAt {
			continue
		}
		if _, err := tx.ExecContext(ctx,
			`DELETE FROM collection_items WHERE collection_id = ? AND item_id = ?`,
			ml.colID, ml.itemID,
		); err != nil {
			return false, err
		}
		changed = true
	}

	matChanged, err := materializeSyncCollectionLinksTx(ctx, tx)
	if err != nil {
		return false, err
	}
	if matChanged {
		changed = true
	}

	if err := tx.Commit(); err != nil {
		return false, err
	}
	return changed, nil
}

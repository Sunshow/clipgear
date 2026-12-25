package store

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"strings"

	"clipgear/pkg/model"
	"clipgear/pkg/syncproto"
)

const (
	syncMetaBoundServerURL     = "bound_server_url"
	syncMetaBoundUserID        = "bound_user_id"
	syncMetaBoundUsername      = "bound_username"
	syncMetaBoundDeviceID      = "bound_device_id"
	syncMetaLastBoundServerURL = "last_bound_server_url"
	syncMetaLastBoundUserID    = "last_bound_user_id"
	syncMetaLastBoundUsername  = "last_bound_username"
	syncMetaVaultEpoch         = "vault_epoch"
	syncMetaKeyGen             = "key_gen"
	syncMetaPendingFSRatchet   = "pending_fs_ratchet"
	syncMetaLastPulledSeq      = "last_pulled_seq"
	syncMetaLastSyncAt         = "last_sync_at"
	syncMetaInitialSyncDone    = "initial_sync_done"
	syncMetaPhraseReplayAfter  = "phrase_replay_after"
)

func monotonicNextTs(nowMs, prevUpdated int64) int64 {
	if prevUpdated+1 > nowMs {
		return prevUpdated + 1
	}
	return nowMs
}

func putSyncMetaTx(ctx context.Context, tx *sql.Tx, key, value string) error {
	_, err := tx.ExecContext(ctx,
		`INSERT INTO sync_meta(key, value) VALUES (?, ?)
		 ON CONFLICT(key) DO UPDATE SET value = excluded.value`,
		key, value,
	)
	return err
}

func getSyncBoundDeviceTx(ctx context.Context, tx *sql.Tx) (bound bool, deviceID string, err error) {
	rows, err := tx.QueryContext(ctx,
		`SELECT key, value FROM sync_meta WHERE key IN (?, ?)`,
		syncMetaBoundUserID, syncMetaBoundDeviceID,
	)
	if err != nil {
		return false, "", err
	}
	defer rows.Close()

	var userID string
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return false, "", err
		}
		switch k {
		case syncMetaBoundUserID:
			userID = v
		case syncMetaBoundDeviceID:
			deviceID = v
		}
	}
	if err := rows.Err(); err != nil {
		return false, "", err
	}
	if userID == "" {
		return false, "", nil
	}
	return true, deviceID, nil
}

func isSyncableItem(primaryType string, sourceAppID string, previewMeta string) bool {
	if primaryType == "" {
		return false
	}
	if sourceAppID == model.BenchmarkAppBundleID {
		return false
	}
	if model.PrimaryType(primaryType) == model.TypeFile {
		return model.HasSyncedFilesMeta(previewMeta)
	}
	return true
}

func isSyncableItemByIDTx(ctx context.Context, tx *sql.Tx, itemID string) (exists bool, syncable bool, err error) {
	var pType, appID, rawMeta string
	err = tx.QueryRowContext(ctx,
		`SELECT primary_type, source_app_id, preview_meta FROM clip_items WHERE id = ? AND deleted_at IS NULL`,
		itemID,
	).Scan(&pType, &appID, &rawMeta)
	if errors.Is(err, sql.ErrNoRows) {
		return false, false, nil
	}
	if err != nil {
		return false, false, err
	}
	return true, isSyncableItem(pType, appID, rawMeta), nil
}

func enqueueOutboxTx(ctx context.Context, tx *sql.Tx, entityType, entityID string, queuedAt int64) error {
	_, err := tx.ExecContext(ctx,
		`INSERT OR REPLACE INTO sync_outbox(entity_type, entity_id, queued_at) VALUES (?, ?, ?)`,
		entityType, entityID, queuedAt,
	)
	return err
}

func upsertSyncCollectionLinkTx(
	ctx context.Context,
	tx *sql.Tx,
	colID, itemID string,
	addedAt int64,
	deletedAt *int64,
	candidateTs int64,
	originDeviceID string,
) (int64, error) {
	nextTs := candidateTs
	var prevAdded, prevUpdated int64
	err := tx.QueryRowContext(ctx,
		`SELECT added_at, updated_at FROM sync_collection_links WHERE collection_id = ? AND item_id = ?`,
		colID, itemID,
	).Scan(&prevAdded, &prevUpdated)
	if err == nil {
		nextTs = monotonicNextTs(candidateTs, prevUpdated)
		if addedAt <= 0 {
			addedAt = prevAdded
		}
	} else if !errors.Is(err, sql.ErrNoRows) {
		return 0, err
	}
	if addedAt <= 0 {
		addedAt = nextTs
	}

	var delVal any
	if deletedAt != nil {
		delTs := *deletedAt
		if nextTs > delTs {
			delTs = nextTs
		}
		delVal = delTs
	}

	if _, err := tx.ExecContext(ctx, `
		INSERT INTO sync_collection_links(collection_id, item_id, added_at, deleted_at, updated_at, origin_device_id)
		VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(collection_id, item_id) DO UPDATE SET
			added_at = excluded.added_at,
			deleted_at = excluded.deleted_at,
			updated_at = excluded.updated_at,
			origin_device_id = excluded.origin_device_id`,
		colID, itemID, addedAt, delVal, nextTs, originDeviceID,
	); err != nil {
		return 0, err
	}
	return nextTs, nil
}

func mirrorExistingCollectionLinkTx(
	ctx context.Context,
	tx *sql.Tx,
	colID, itemID string,
	addedAt int64,
	deviceID string,
	nowMs int64,
) error {
	baseAdded := addedAt
	if baseAdded <= 0 {
		baseAdded = nowMs
	}

	var prevDeletedAt sql.NullInt64
	var prevUpdated int64
	var prevOrigin string
	err := tx.QueryRowContext(ctx,
		`SELECT deleted_at, updated_at, origin_device_id
		 FROM sync_collection_links
		 WHERE collection_id = ? AND item_id = ?`,
		colID, itemID,
	).Scan(&prevDeletedAt, &prevUpdated, &prevOrigin)
	if errors.Is(err, sql.ErrNoRows) {
		_, insErr := tx.ExecContext(ctx, `
			INSERT INTO sync_collection_links(collection_id, item_id, added_at, deleted_at, updated_at, origin_device_id)
			VALUES (?, ?, ?, NULL, ?, ?)`,
			colID, itemID, baseAdded, baseAdded, deviceID,
		)
		return insErr
	}
	if err != nil {
		return err
	}

	newOrigin := prevOrigin
	if deviceID != "" {
		newOrigin = deviceID
	}

	if prevDeletedAt.Valid {
		nextUpdated := monotonicNextTs(baseAdded, prevUpdated)
		_, updErr := tx.ExecContext(ctx, `
			UPDATE sync_collection_links
			SET added_at = ?, deleted_at = NULL, updated_at = ?, origin_device_id = ?
			WHERE collection_id = ? AND item_id = ?`,
			baseAdded, nextUpdated, newOrigin, colID, itemID,
		)
		return updErr
	}

	newUpdated := prevUpdated
	if baseAdded > newUpdated {
		newUpdated = baseAdded
	}
	_, updErr := tx.ExecContext(ctx, `
		UPDATE sync_collection_links
		SET added_at = ?, deleted_at = NULL, updated_at = ?, origin_device_id = ?
		WHERE collection_id = ? AND item_id = ?`,
		baseAdded, newUpdated, newOrigin, colID, itemID,
	)
	return updErr
}

func scanSyncBindingRows(rows *sql.Rows) (*SyncBinding, error) {
	defer rows.Close()

	b := &SyncBinding{}
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return nil, err
		}
		switch k {
		case syncMetaBoundServerURL:
			b.BoundServerURL = v
		case syncMetaBoundUserID:
			b.BoundUserID = v
		case syncMetaBoundUsername:
			b.BoundUsername = v
		case syncMetaBoundDeviceID:
			b.BoundDeviceID = v
		case syncMetaLastBoundServerURL:
			b.LastBoundServerURL = v
		case syncMetaLastBoundUserID:
			b.LastBoundUserID = v
		case syncMetaLastBoundUsername:
			b.LastBoundUsername = v
		case syncMetaVaultEpoch:
			if n, convErr := strconv.Atoi(v); convErr == nil {
				b.VaultEpoch = n
			}
		case syncMetaKeyGen:
			if n, convErr := strconv.Atoi(v); convErr == nil {
				b.KeyGen = n
			}
		case syncMetaPendingFSRatchet:
			b.PendingFSRatchet = v == "1" || strings.EqualFold(v, "true")
		case syncMetaPhraseReplayAfter:
			if n, err := strconv.ParseInt(v, 10, 64); err == nil {
				b.PhraseReplayAfter = &n
			}
		case syncMetaLastPulledSeq:
			if n, convErr := strconv.ParseInt(v, 10, 64); convErr == nil {
				b.LastPulledSeq = n
			}
		case syncMetaLastSyncAt:
			if n, convErr := strconv.ParseInt(v, 10, 64); convErr == nil {
				b.LastSyncAt = n
			}
		case syncMetaInitialSyncDone:
			b.InitialSyncDone = v == "1" || strings.EqualFold(v, "true")
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return b, nil
}

func getSyncBindingTx(ctx context.Context, tx *sql.Tx) (*SyncBinding, error) {
	rows, err := tx.QueryContext(ctx, `SELECT key, value FROM sync_meta`)
	if err != nil {
		return nil, err
	}
	return scanSyncBindingRows(rows)
}

func (s *SQLiteStore) GetSyncBinding(ctx context.Context) (*SyncBinding, error) {
	rows, err := s.readDB.QueryContext(ctx, `SELECT key, value FROM sync_meta`)
	if err != nil {
		return nil, err
	}
	return scanSyncBindingRows(rows)
}

func (s *SQLiteStore) UpdateSyncServerURL(ctx context.Context, serverURL string) error {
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
		if err := putSyncMetaTx(ctx, tx, syncMetaBoundServerURL, serverURL); err != nil {
			return err
		}
		if err := putSyncMetaTx(ctx, tx, syncMetaLastBoundServerURL, serverURL); err != nil {
			return err
		}
	} else if prev.LastBoundUserID != "" {
		if err := putSyncMetaTx(ctx, tx, syncMetaLastBoundServerURL, serverURL); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *SQLiteStore) BindSyncAccount(
	ctx context.Context,
	serverURL, userID, username, deviceID string,
	epoch int,
	nowMs int64,
) error {
	tx, err := s.writeDB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	prev, err := getSyncBindingTx(ctx, tx)
	if err != nil {
		return err
	}

	switchedAccount := false
	if prev.BoundUserID != "" && prev.BoundUserID != userID {
		switchedAccount = true
	}
	if prev.LastBoundUserID != "" && prev.LastBoundUserID != userID {
		switchedAccount = true
	}

	sameActiveCompletedVault := !switchedAccount &&
		prev.BoundUserID == userID &&
		prev.BoundServerURL == serverURL &&
		epoch > 0 &&
		prev.VaultEpoch == epoch &&
		prev.InitialSyncDone

	baseMeta := [][2]string{
		{syncMetaBoundServerURL, serverURL},
		{syncMetaBoundUserID, userID},
		{syncMetaBoundUsername, username},
		{syncMetaBoundDeviceID, deviceID},
		{syncMetaLastBoundServerURL, serverURL},
		{syncMetaLastBoundUserID, userID},
		{syncMetaLastBoundUsername, username},
		{syncMetaVaultEpoch, strconv.Itoa(epoch)},
	}
	for _, kv := range baseMeta {
		if err := putSyncMetaTx(ctx, tx, kv[0], kv[1]); err != nil {
			return err
		}
	}

	if deviceID != "" {
		if _, err := tx.ExecContext(ctx,
			`UPDATE clip_items SET device_id = ? WHERE deleted_at IS NULL AND device_id = ''`,
			deviceID,
		); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx,
			`UPDATE collections SET origin_device_id = ? WHERE deleted_at IS NULL AND origin_device_id = ''`,
			deviceID,
		); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx,
			`UPDATE phrase_groups SET origin_device_id = ? WHERE deleted_at IS NULL AND origin_device_id = ''`,
			deviceID,
		); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx,
			`UPDATE phrase_slots SET origin_device_id = ? WHERE deleted_at IS NULL AND origin_device_id = ''`,
			deviceID,
		); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx,
			`UPDATE scratch_notes SET origin_device_id = ? WHERE deleted_at IS NULL AND origin_device_id = ''`,
			deviceID,
		); err != nil {
			return err
		}
	}

	if sameActiveCompletedVault {
		// 同一活跃已同步账号在相同有效 epoch 下重登恢复：保留游标、initial_sync_done、synced_blobs 与现有 sync_outbox
		return tx.Commit()
	}

	resetCursorMeta := [][2]string{
		{syncMetaPhraseReplayAfter, ""},
		{syncMetaLastPulledSeq, "0"},
		{syncMetaLastSyncAt, "0"},
		{syncMetaInitialSyncDone, "0"},
	}
	for _, kv := range resetCursorMeta {
		if err := putSyncMetaTx(ctx, tx, kv[0], kv[1]); err != nil {
			return err
		}
	}

	epochChanged := prev.VaultEpoch > 0 && epoch != prev.VaultEpoch

	if switchedAccount || epochChanged {
		if _, err := tx.ExecContext(ctx, `DELETE FROM sync_outbox`); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM synced_blobs`); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM sync_blob_keys`); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM sync_collection_links`); err != nil {
			return err
		}
		if err := putSyncMetaTx(ctx, tx, syncMetaKeyGen, "0"); err != nil {
			return err
		}
		if err := putSyncMetaTx(ctx, tx, syncMetaPendingFSRatchet, "0"); err != nil {
			return err
		}
	} else {
		if epoch <= 0 {
			if _, err := tx.ExecContext(ctx, `DELETE FROM synced_blobs`); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `DELETE FROM sync_blob_keys`); err != nil {
				return err
			}
		} else {
			if _, err := tx.ExecContext(ctx, `DELETE FROM synced_blobs WHERE vault_epoch != ?`, epoch); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `DELETE FROM sync_blob_keys WHERE vault_epoch != ?`, epoch); err != nil {
				return err
			}
		}
		type staleLinkCheck struct {
			colID  string
			itemID string
		}
		slRows, slErr := tx.QueryContext(ctx, `
			SELECT scl.collection_id, scl.item_id,
			       COALESCE(i.primary_type, ''), COALESCE(i.source_app_id, ''), COALESCE(i.preview_meta, ''),
			       CASE WHEN ci.item_id IS NOT NULL AND c.id IS NOT NULL AND i.id IS NOT NULL THEN 1 ELSE 0 END
			FROM sync_collection_links scl
			LEFT JOIN collection_items ci ON ci.collection_id = scl.collection_id AND ci.item_id = scl.item_id
			LEFT JOIN collections c ON c.id = scl.collection_id AND c.deleted_at IS NULL
			LEFT JOIN clip_items i ON i.id = scl.item_id AND i.deleted_at IS NULL
			WHERE scl.deleted_at IS NULL`,
		)
		if slErr != nil {
			return slErr
		}
		var staleLinks []staleLinkCheck
		for slRows.Next() {
			var colID, itemID, pType, appID, rawMeta string
			var validJoin int
			if scanErr := slRows.Scan(&colID, &itemID, &pType, &appID, &rawMeta, &validJoin); scanErr != nil {
				_ = slRows.Close()
				return scanErr
			}
			if validJoin == 0 || !isSyncableItem(pType, appID, rawMeta) {
				staleLinks = append(staleLinks, staleLinkCheck{colID: colID, itemID: itemID})
			}
		}
		if rowsErr := slRows.Err(); rowsErr != nil {
			_ = slRows.Close()
			return rowsErr
		}
		_ = slRows.Close()
		for _, sl := range staleLinks {
			if _, err := tx.ExecContext(ctx,
				`DELETE FROM sync_collection_links WHERE collection_id = ? AND item_id = ?`,
				sl.colID, sl.itemID,
			); err != nil {
				return err
			}
		}
	}

	if err := enqueueAllSyncableLocalEntitiesTx(ctx, tx, deviceID, nowMs); err != nil {
		return err
	}

	return tx.Commit()
}

func enqueueAllSyncableLocalEntitiesTx(ctx context.Context, tx *sql.Tx, deviceID string, nowMs int64) error {
	// 1. 扫描所有存活且可同步的 clip_items
	itemRows, err := tx.QueryContext(ctx, `
		SELECT id, primary_type, source_app_id, preview_meta FROM clip_items
		WHERE deleted_at IS NULL
		  AND source_app_id != ?
		ORDER BY seq ASC`,
		model.BenchmarkAppBundleID,
	)
	if err != nil {
		return err
	}
	var itemIDs []string
	for itemRows.Next() {
		var id, pType, appID, rawMeta string
		if err := itemRows.Scan(&id, &pType, &appID, &rawMeta); err != nil {
			_ = itemRows.Close()
			return err
		}
		if !isSyncableItem(pType, appID, rawMeta) {
			continue
		}
		itemIDs = append(itemIDs, id)
	}
	if err := itemRows.Err(); err != nil {
		_ = itemRows.Close()
		return err
	}
	_ = itemRows.Close()

	for _, id := range itemIDs {
		if err := enqueueOutboxTx(ctx, tx, syncproto.EntityTypeClipItem, id, nowMs); err != nil {
			return err
		}
	}

	// 2. 扫描所有存活的 collections
	colRows, err := tx.QueryContext(ctx, `
		SELECT id FROM collections
		WHERE deleted_at IS NULL
		ORDER BY sort_order ASC, created_at ASC`,
	)
	if err != nil {
		return err
	}
	var colIDs []string
	for colRows.Next() {
		var id string
		if err := colRows.Scan(&id); err != nil {
			_ = colRows.Close()
			return err
		}
		colIDs = append(colIDs, id)
	}
	if err := colRows.Err(); err != nil {
		_ = colRows.Close()
		return err
	}
	_ = colRows.Close()

	for _, cid := range colIDs {
		if err := enqueueOutboxTx(ctx, tx, syncproto.EntityTypeCollection, cid, nowMs); err != nil {
			return err
		}
	}

	// 3. 扫描所有双端均存活且条目可同步的 collection_items，保留历史 added_at/updated_at 镜像写入 sync_collection_links 并入队
	type activeLink struct {
		colID   string
		itemID  string
		addedAt int64
	}
	linkRows, err := tx.QueryContext(ctx, `
		SELECT ci.collection_id, ci.item_id, ci.added_at, i.primary_type, i.source_app_id, i.preview_meta
		FROM collection_items ci
		JOIN collections c ON c.id = ci.collection_id AND c.deleted_at IS NULL
		JOIN clip_items i ON i.id = ci.item_id AND i.deleted_at IS NULL
		WHERE i.source_app_id != ?`,
		model.BenchmarkAppBundleID,
	)
	if err != nil {
		return err
	}
	var links []activeLink
	for linkRows.Next() {
		var l activeLink
		var pType, appID, rawMeta string
		if err := linkRows.Scan(&l.colID, &l.itemID, &l.addedAt, &pType, &appID, &rawMeta); err != nil {
			_ = linkRows.Close()
			return err
		}
		if !isSyncableItem(pType, appID, rawMeta) {
			continue
		}
		links = append(links, l)
	}
	if err := linkRows.Err(); err != nil {
		_ = linkRows.Close()
		return err
	}
	_ = linkRows.Close()

	for _, l := range links {
		if err := mirrorExistingCollectionLinkTx(ctx, tx, l.colID, l.itemID, l.addedAt, deviceID, nowMs); err != nil {
			return err
		}
		if err := enqueueOutboxTx(ctx, tx, syncproto.EntityTypeCollectionItem, syncproto.MakeCollectionItemEntityID(l.colID, l.itemID), nowMs); err != nil {
			return err
		}
	}

	// 4. 扫描所有存活且已使用/自定义的快捷短语分组与槽位
	if err := enqueueActivePhrasesTx(ctx, tx, nil); err != nil {
		return err
	}

	// 5. 若本地已有用户修改过的偏好设置快照（updated_at > 0），同步入队
	if _, settingsUpdatedAt, _, exists, sErr := loadUserSettingsStateTx(ctx, tx); sErr != nil {
		return sErr
	} else if exists && settingsUpdatedAt > 0 {
		if err := enqueueOutboxTx(ctx, tx, syncproto.EntityTypeUserSettings, syncproto.UserSettingsEntityID, nowMs); err != nil {
			return err
		}
	}

	// 6. 扫描所有存活且已编辑过的随手记便签
	if err := enqueueActiveScratchNotesTx(ctx, tx, nowMs); err != nil {
		return err
	}

	return nil
}

func (s *SQLiteStore) CountOutbox(ctx context.Context) (int64, error) {
	var count int64
	err := s.readDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM sync_outbox`).Scan(&count)
	return count, err
}

func (s *SQLiteStore) AckOutboxItem(ctx context.Context, seq int64, entityType, entityID string) error {
	_, err := s.writeDB.ExecContext(ctx,
		`DELETE FROM sync_outbox WHERE seq = ? AND entity_type = ? AND entity_id = ?`,
		seq, entityType, entityID,
	)
	return err
}

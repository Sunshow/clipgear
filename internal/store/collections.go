package store

import (
	"context"
	"database/sql"
	"errors"

	"clipgear/pkg/model"
	"clipgear/pkg/syncproto"
)

func (s *SQLiteStore) queryItemCollectionIDs(ctx context.Context, itemID string) ([]string, error) {
	rows, err := s.readDB.QueryContext(ctx, `
		SELECT ci.collection_id
		FROM collection_items ci
		JOIN collections c ON c.id = ci.collection_id
		WHERE ci.item_id = ? AND c.deleted_at IS NULL
		ORDER BY c.sort_order ASC, c.created_at ASC`,
		itemID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []string{}
	for rows.Next() {
		var cid string
		if err := rows.Scan(&cid); err != nil {
			return nil, err
		}
		out = append(out, cid)
	}
	return out, rows.Err()
}

func (s *SQLiteStore) ListCollections(ctx context.Context) ([]model.Collection, error) {
	rows, err := s.readDB.QueryContext(ctx, `
		SELECT c.id, c.name, c.icon, c.sort_order,
		       COUNT(i.id) AS item_count
		FROM collections c
		LEFT JOIN collection_items ci ON ci.collection_id = c.id
		LEFT JOIN clip_items i ON i.id = ci.item_id AND i.deleted_at IS NULL
		WHERE c.deleted_at IS NULL
		GROUP BY c.id
		ORDER BY c.sort_order ASC, c.created_at ASC`,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []model.Collection{}
	for rows.Next() {
		var col model.Collection
		if err := rows.Scan(&col.ID, &col.Name, &col.Icon, &col.SortOrder, &col.ItemCount); err != nil {
			return nil, err
		}
		out = append(out, col)
	}
	return out, rows.Err()
}

func (s *SQLiteStore) CreateCollection(ctx context.Context, id, name, icon string, nowMs int64) (*model.Collection, error) {
	if icon == "" {
		icon = "folder"
	}
	tx, err := s.writeDB.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	var maxOrder int
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(sort_order), 0) FROM collections WHERE deleted_at IS NULL`).Scan(&maxOrder); err != nil {
		return nil, err
	}
	order := maxOrder + 1

	bound, boundDeviceID, err := getSyncBoundDeviceTx(ctx, tx)
	if err != nil {
		return nil, err
	}

	if _, err := tx.ExecContext(ctx, `
		INSERT INTO collections(id, name, icon, sort_order, created_at, updated_at, origin_device_id)
		VALUES (?, ?, ?, ?, ?, ?, ?)`,
		id, name, icon, order, nowMs, nowMs, boundDeviceID,
	); err != nil {
		return nil, err
	}
	if bound {
		if err := enqueueOutboxTx(ctx, tx, syncproto.EntityTypeCollection, id, nowMs); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return &model.Collection{ID: id, Name: name, Icon: icon, SortOrder: order, ItemCount: 0}, nil
}

func (s *SQLiteStore) RenameCollection(ctx context.Context, id, name string, nowMs int64) error {
	tx, err := s.writeDB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	var prevUpdated int64
	err = tx.QueryRowContext(ctx,
		`SELECT updated_at FROM collections WHERE id = ? AND deleted_at IS NULL`,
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

	if bound && boundDeviceID != "" {
		if _, err := tx.ExecContext(ctx,
			`UPDATE collections SET name = ?, updated_at = ?, origin_device_id = ? WHERE id = ? AND deleted_at IS NULL`,
			name, nextTs, boundDeviceID, id,
		); err != nil {
			return err
		}
	} else {
		if _, err := tx.ExecContext(ctx,
			`UPDATE collections SET name = ?, updated_at = ? WHERE id = ? AND deleted_at IS NULL`,
			name, nextTs, id,
		); err != nil {
			return err
		}
	}

	if bound {
		if err := enqueueOutboxTx(ctx, tx, syncproto.EntityTypeCollection, id, nextTs); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *SQLiteStore) DeleteCollection(ctx context.Context, id string, nowMs int64) error {
	tx, err := s.writeDB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	var prevUpdated int64
	err = tx.QueryRowContext(ctx,
		`SELECT updated_at FROM collections WHERE id = ? AND deleted_at IS NULL`,
		id,
	).Scan(&prevUpdated)
	if errors.Is(err, sql.ErrNoRows) {
		if _, delErr := tx.ExecContext(ctx, `DELETE FROM collection_items WHERE collection_id = ?`, id); delErr != nil {
			return delErr
		}
		return tx.Commit()
	}
	if err != nil {
		return err
	}

	nextTs := monotonicNextTs(nowMs, prevUpdated)
	bound, boundDeviceID, err := getSyncBoundDeviceTx(ctx, tx)
	if err != nil {
		return err
	}

	if bound {
		type colItemRow struct {
			itemID      string
			addedAt     int64
			primaryType string
			sourceAppID string
			previewMeta string
		}
		ciRows, qErr := tx.QueryContext(ctx, `
			SELECT ci.item_id, ci.added_at, i.primary_type, i.source_app_id, i.preview_meta
			FROM collection_items ci
			JOIN clip_items i ON i.id = ci.item_id
			WHERE ci.collection_id = ?`,
			id,
		)
		if qErr != nil {
			return qErr
		}
		var linkedItems []colItemRow
		for ciRows.Next() {
			var r colItemRow
			if scanErr := ciRows.Scan(&r.itemID, &r.addedAt, &r.primaryType, &r.sourceAppID, &r.previewMeta); scanErr != nil {
				_ = ciRows.Close()
				return scanErr
			}
			linkedItems = append(linkedItems, r)
		}
		if rowsErr := ciRows.Err(); rowsErr != nil {
			_ = ciRows.Close()
			return rowsErr
		}
		_ = ciRows.Close()

		handledItems := make(map[string]struct{}, len(linkedItems))
		for _, r := range linkedItems {
			handledItems[r.itemID] = struct{}{}
			if !isSyncableItem(r.primaryType, r.sourceAppID, r.previewMeta) {
				continue
			}
			delTs := nextTs
			linkTs, linkErr := upsertSyncCollectionLinkTx(ctx, tx, id, r.itemID, r.addedAt, &delTs, nextTs, boundDeviceID)
			if linkErr != nil {
				return linkErr
			}
			if err := enqueueOutboxTx(ctx, tx, syncproto.EntityTypeCollectionItem, syncproto.MakeCollectionItemEntityID(id, r.itemID), linkTs); err != nil {
				return err
			}
		}

		// 同时处理尚处于暂存未物化态的活跃 sync_collection_links
		type pendingLink struct {
			itemID  string
			addedAt int64
		}
		pRows, pErr := tx.QueryContext(ctx, `
			SELECT item_id, added_at FROM sync_collection_links
			WHERE collection_id = ? AND deleted_at IS NULL`,
			id,
		)
		if pErr != nil {
			return pErr
		}
		var pending []pendingLink
		for pRows.Next() {
			var pl pendingLink
			if scanErr := pRows.Scan(&pl.itemID, &pl.addedAt); scanErr != nil {
				_ = pRows.Close()
				return scanErr
			}
			if _, ok := handledItems[pl.itemID]; !ok {
				pending = append(pending, pl)
			}
		}
		if rowsErr := pRows.Err(); rowsErr != nil {
			_ = pRows.Close()
			return rowsErr
		}
		_ = pRows.Close()

		for _, pl := range pending {
			delTs := nextTs
			linkTs, linkErr := upsertSyncCollectionLinkTx(ctx, tx, id, pl.itemID, pl.addedAt, &delTs, nextTs, boundDeviceID)
			if linkErr != nil {
				return linkErr
			}
			if err := enqueueOutboxTx(ctx, tx, syncproto.EntityTypeCollectionItem, syncproto.MakeCollectionItemEntityID(id, pl.itemID), linkTs); err != nil {
				return err
			}
		}
	}

	if bound && boundDeviceID != "" {
		if _, err := tx.ExecContext(ctx,
			`UPDATE collections SET deleted_at = ?, updated_at = ?, origin_device_id = ? WHERE id = ? AND deleted_at IS NULL`,
			nextTs, nextTs, boundDeviceID, id,
		); err != nil {
			return err
		}
	} else {
		if _, err := tx.ExecContext(ctx,
			`UPDATE collections SET deleted_at = ?, updated_at = ? WHERE id = ? AND deleted_at IS NULL`,
			nextTs, nextTs, id,
		); err != nil {
			return err
		}
	}

	if _, err := tx.ExecContext(ctx, `DELETE FROM collection_items WHERE collection_id = ?`, id); err != nil {
		return err
	}

	if bound {
		if err := enqueueOutboxTx(ctx, tx, syncproto.EntityTypeCollection, id, nextTs); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *SQLiteStore) SetItemCollections(ctx context.Context, itemID string, collectionIDs []string, nowMs int64) error {
	tx, err := s.writeDB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	// 1. 读取当前条目已关联的收藏夹集合及 added_at
	prevRows, err := tx.QueryContext(ctx,
		`SELECT collection_id, added_at FROM collection_items WHERE item_id = ?`,
		itemID,
	)
	if err != nil {
		return err
	}
	prevAddedAt := make(map[string]int64)
	var prevOrder []string
	for prevRows.Next() {
		var cid string
		var addedAt int64
		if scanErr := prevRows.Scan(&cid, &addedAt); scanErr != nil {
			_ = prevRows.Close()
			return scanErr
		}
		prevAddedAt[cid] = addedAt
		prevOrder = append(prevOrder, cid)
	}
	if rowsErr := prevRows.Err(); rowsErr != nil {
		_ = prevRows.Close()
		return rowsErr
	}
	_ = prevRows.Close()

	// 2. 过滤出真实存在且未软删的目标收藏夹集合（去重）
	desiredSet := make(map[string]struct{}, len(collectionIDs))
	var desiredOrder []string
	seenInput := make(map[string]struct{}, len(collectionIDs))
	for _, cid := range collectionIDs {
		if cid == "" {
			continue
		}
		if _, dup := seenInput[cid]; dup {
			continue
		}
		seenInput[cid] = struct{}{}

		var active int
		qErr := tx.QueryRowContext(ctx,
			`SELECT 1 FROM collections WHERE id = ? AND deleted_at IS NULL`,
			cid,
		).Scan(&active)
		if errors.Is(qErr, sql.ErrNoRows) {
			continue
		}
		if qErr != nil {
			return qErr
		}
		desiredSet[cid] = struct{}{}
		desiredOrder = append(desiredOrder, cid)
	}

	var addedIDs []string
	for _, cid := range desiredOrder {
		if _, existed := prevAddedAt[cid]; !existed {
			addedIDs = append(addedIDs, cid)
		}
	}
	var removedIDs []string
	for _, cid := range prevOrder {
		if _, keep := desiredSet[cid]; !keep {
			removedIDs = append(removedIDs, cid)
		}
	}

	// 3. 按差集更新本地 collection_items 表
	for _, cid := range removedIDs {
		if _, err := tx.ExecContext(ctx,
			`DELETE FROM collection_items WHERE collection_id = ? AND item_id = ?`,
			cid, itemID,
		); err != nil {
			return err
		}
	}
	for _, cid := range addedIDs {
		if _, err := tx.ExecContext(ctx,
			`INSERT OR IGNORE INTO collection_items(collection_id, item_id, added_at) VALUES (?, ?, ?)`,
			cid, itemID, nowMs,
		); err != nil {
			return err
		}
	}

	// 4. 绑定态且目标条目可同步时，按增删差集同步维护 sync_collection_links 并入队 sync_outbox
	bound, boundDeviceID, err := getSyncBoundDeviceTx(ctx, tx)
	if err != nil {
		return err
	}
	if bound && (len(addedIDs) > 0 || len(removedIDs) > 0) {
		exists, syncable, chkErr := isSyncableItemByIDTx(ctx, tx, itemID)
		if chkErr != nil {
			return chkErr
		}
		if exists && syncable {
			for _, cid := range addedIDs {
				linkTs, linkErr := upsertSyncCollectionLinkTx(ctx, tx, cid, itemID, nowMs, nil, nowMs, boundDeviceID)
				if linkErr != nil {
					return linkErr
				}
				if err := enqueueOutboxTx(ctx, tx, syncproto.EntityTypeCollectionItem, syncproto.MakeCollectionItemEntityID(cid, itemID), linkTs); err != nil {
					return err
				}
			}
			for _, cid := range removedIDs {
				origAdded := prevAddedAt[cid]
				candTs := monotonicNextTs(nowMs, origAdded)
				delTs := candTs
				linkTs, linkErr := upsertSyncCollectionLinkTx(ctx, tx, cid, itemID, origAdded, &delTs, candTs, boundDeviceID)
				if linkErr != nil {
					return linkErr
				}
				if err := enqueueOutboxTx(ctx, tx, syncproto.EntityTypeCollectionItem, syncproto.MakeCollectionItemEntityID(cid, itemID), linkTs); err != nil {
					return err
				}
			}
		}
	}

	return tx.Commit()
}

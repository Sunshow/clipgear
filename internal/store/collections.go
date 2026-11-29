package store

import (
	"context"

	"clipgear/pkg/model"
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

	if _, err := tx.ExecContext(ctx, `
		INSERT INTO collections(id, name, icon, sort_order, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?)`,
		id, name, icon, order, nowMs, nowMs,
	); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return &model.Collection{ID: id, Name: name, Icon: icon, SortOrder: order, ItemCount: 0}, nil
}

func (s *SQLiteStore) RenameCollection(ctx context.Context, id, name string, nowMs int64) error {
	_, err := s.writeDB.ExecContext(ctx,
		`UPDATE collections SET name = ?, updated_at = ? WHERE id = ? AND deleted_at IS NULL`,
		name, nowMs, id,
	)
	return err
}

func (s *SQLiteStore) DeleteCollection(ctx context.Context, id string, nowMs int64) error {
	tx, err := s.writeDB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx,
		`UPDATE collections SET deleted_at = ?, updated_at = ? WHERE id = ? AND deleted_at IS NULL`,
		nowMs, nowMs, id,
	); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM collection_items WHERE collection_id = ?`, id); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *SQLiteStore) SetItemCollections(ctx context.Context, itemID string, collectionIDs []string, nowMs int64) error {
	tx, err := s.writeDB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, `DELETE FROM collection_items WHERE item_id = ?`, itemID); err != nil {
		return err
	}
	for _, cid := range collectionIDs {
		if _, err := tx.ExecContext(ctx,
			`INSERT OR IGNORE INTO collection_items(collection_id, item_id, added_at)
			 SELECT id, ?, ? FROM collections WHERE id = ? AND deleted_at IS NULL`,
			itemID, nowMs, cid,
		); err != nil {
			return err
		}
	}
	return tx.Commit()
}

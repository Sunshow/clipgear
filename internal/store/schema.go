package store

import (
	"context"
	"database/sql"
	"fmt"
)

const schemaDDL = `
CREATE TABLE IF NOT EXISTS clip_items (
    seq             INTEGER PRIMARY KEY AUTOINCREMENT,
    id              TEXT NOT NULL UNIQUE,
    content_hash    TEXT NOT NULL,
    primary_type    TEXT NOT NULL,
    plain_text      TEXT NOT NULL DEFAULT '',
    char_count      INTEGER NOT NULL DEFAULT 0,
    byte_size       INTEGER NOT NULL DEFAULT 0,
    preview_meta    TEXT NOT NULL DEFAULT '{}',
    source_app_id   TEXT NOT NULL DEFAULT '',
    source_app_name TEXT NOT NULL DEFAULT '',
    is_pinned       INTEGER NOT NULL DEFAULT 0,
    is_favorite     INTEGER NOT NULL DEFAULT 0,
    note            TEXT NOT NULL DEFAULT '',
    copy_count      INTEGER NOT NULL DEFAULT 1,
    last_copied_at  INTEGER NOT NULL,
    created_at      INTEGER NOT NULL,
    updated_at      INTEGER NOT NULL,
    deleted_at      INTEGER DEFAULT NULL,
    device_id       TEXT NOT NULL DEFAULT ''
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_clip_items_active_hash
    ON clip_items(content_hash) WHERE deleted_at IS NULL;

CREATE INDEX IF NOT EXISTS idx_clip_items_timeline
    ON clip_items(last_copied_at DESC, id DESC) WHERE deleted_at IS NULL;

CREATE INDEX IF NOT EXISTS idx_clip_items_type_timeline
    ON clip_items(primary_type, last_copied_at DESC, id DESC) WHERE deleted_at IS NULL;

CREATE INDEX IF NOT EXISTS idx_clip_items_pinned_timeline
    ON clip_items(last_copied_at DESC, id DESC) WHERE is_pinned = 1 AND deleted_at IS NULL;

CREATE INDEX IF NOT EXISTS idx_clip_items_source_app
    ON clip_items(source_app_id) WHERE deleted_at IS NULL;

CREATE TABLE IF NOT EXISTS clip_formats (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    item_id     TEXT NOT NULL REFERENCES clip_items(id) ON DELETE CASCADE,
    uti_type    TEXT NOT NULL,
    byte_size   INTEGER NOT NULL,
    inline_data BLOB DEFAULT NULL,
    blob_hash   TEXT DEFAULT NULL
);

CREATE INDEX IF NOT EXISTS idx_clip_formats_item ON clip_formats(item_id);
CREATE INDEX IF NOT EXISTS idx_clip_formats_blob ON clip_formats(blob_hash) WHERE blob_hash IS NOT NULL;

CREATE TABLE IF NOT EXISTS collections (
    id               TEXT PRIMARY KEY,
    name             TEXT NOT NULL,
    icon             TEXT NOT NULL DEFAULT 'folder',
    sort_order       INTEGER NOT NULL DEFAULT 0,
    created_at       INTEGER NOT NULL,
    updated_at       INTEGER NOT NULL,
    deleted_at       INTEGER DEFAULT NULL,
    origin_device_id TEXT NOT NULL DEFAULT ''
);

CREATE TABLE IF NOT EXISTS collection_items (
    collection_id TEXT NOT NULL REFERENCES collections(id) ON DELETE CASCADE,
    item_id       TEXT NOT NULL REFERENCES clip_items(id) ON DELETE CASCADE,
    added_at      INTEGER NOT NULL,
    PRIMARY KEY (collection_id, item_id)
);

CREATE INDEX IF NOT EXISTS idx_collection_items_item
    ON collection_items(item_id, collection_id);

CREATE TABLE IF NOT EXISTS sync_meta (
    key   TEXT PRIMARY KEY,
    value TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS sync_outbox (
    seq         INTEGER PRIMARY KEY AUTOINCREMENT,
    entity_type TEXT NOT NULL,
    entity_id   TEXT NOT NULL,
    queued_at   INTEGER NOT NULL,
    UNIQUE(entity_type, entity_id)
);

CREATE TABLE IF NOT EXISTS synced_blobs (
    blob_id     TEXT PRIMARY KEY,
    vault_epoch INTEGER NOT NULL,
    synced_at   INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS sync_blob_keys (
    vault_epoch INTEGER NOT NULL,
    kind        TEXT NOT NULL,
    plain_sha   TEXT NOT NULL,
    blob_id     TEXT NOT NULL,
    blob_dek    BLOB NOT NULL,
    PRIMARY KEY (vault_epoch, kind, plain_sha)
);

CREATE INDEX IF NOT EXISTS idx_sync_blob_keys_blob_id
    ON sync_blob_keys(vault_epoch, blob_id);

CREATE TABLE IF NOT EXISTS sync_collection_links (
    collection_id    TEXT NOT NULL,
    item_id          TEXT NOT NULL,
    added_at         INTEGER NOT NULL,
    deleted_at       INTEGER DEFAULT NULL,
    updated_at       INTEGER NOT NULL,
    origin_device_id TEXT NOT NULL,
    PRIMARY KEY (collection_id, item_id)
);

CREATE INDEX IF NOT EXISTS idx_sync_collection_links_item
    ON sync_collection_links(item_id, collection_id);

CREATE TABLE IF NOT EXISTS phrase_groups (
    id               TEXT PRIMARY KEY,
    name             TEXT NOT NULL,
    sort_order       INTEGER NOT NULL DEFAULT 0,
    created_at       INTEGER NOT NULL,
    updated_at       INTEGER NOT NULL,
    deleted_at       INTEGER DEFAULT NULL,
    origin_device_id TEXT NOT NULL DEFAULT ''
);

CREATE INDEX IF NOT EXISTS idx_phrase_groups_active
    ON phrase_groups(sort_order ASC, created_at ASC) WHERE deleted_at IS NULL;

CREATE TABLE IF NOT EXISTS phrase_slots (
    entry_id         TEXT NOT NULL DEFAULT '',
    replaces_entry_id TEXT NOT NULL DEFAULT '',
    group_id         TEXT NOT NULL,
    slot_num         INTEGER NOT NULL CHECK (slot_num BETWEEN 1 AND 10),
    title            TEXT NOT NULL DEFAULT '',
    content          TEXT NOT NULL DEFAULT '',
    created_at       INTEGER NOT NULL,
    updated_at       INTEGER NOT NULL,
    deleted_at       INTEGER DEFAULT NULL,
    origin_device_id TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (group_id, slot_num)
);

CREATE INDEX IF NOT EXISTS idx_phrase_slots_echo ON phrase_slots(` + phraseEchoSQL + `) WHERE deleted_at IS NULL;

CREATE TABLE IF NOT EXISTS scratch_notes (
    id               TEXT PRIMARY KEY,
    title            TEXT NOT NULL DEFAULT '',
    content          TEXT NOT NULL DEFAULT '',
    sort_order       INTEGER NOT NULL DEFAULT 0,
    created_at       INTEGER NOT NULL,
    updated_at       INTEGER NOT NULL,
    deleted_at       INTEGER DEFAULT NULL,
    origin_device_id TEXT NOT NULL DEFAULT ''
);

CREATE INDEX IF NOT EXISTS idx_scratch_notes_active
    ON scratch_notes(sort_order ASC, created_at ASC) WHERE deleted_at IS NULL;
`

const clipFTSSchemaDDL = `
CREATE VIRTUAL TABLE IF NOT EXISTS clip_fts USING fts5(
    plain_text,
    source_app_name,
    note,
    content='clip_items',
    content_rowid='seq',
    tokenize='trigram case_sensitive 0'
);

CREATE TRIGGER IF NOT EXISTS trg_clip_items_ai AFTER INSERT ON clip_items
WHEN NEW.deleted_at IS NULL BEGIN
    INSERT INTO clip_fts(rowid, plain_text, source_app_name, note)
    VALUES (NEW.seq, NEW.plain_text, NEW.source_app_name, NEW.note);
END;

CREATE TRIGGER IF NOT EXISTS trg_clip_items_ad AFTER DELETE ON clip_items
WHEN OLD.deleted_at IS NULL BEGIN
    INSERT INTO clip_fts(clip_fts, rowid, plain_text, source_app_name, note)
    VALUES ('delete', OLD.seq, OLD.plain_text, OLD.source_app_name, OLD.note);
END;

CREATE TRIGGER IF NOT EXISTS trg_clip_items_au
AFTER UPDATE OF plain_text, source_app_name, note, deleted_at ON clip_items BEGIN
    INSERT INTO clip_fts(clip_fts, rowid, plain_text, source_app_name, note)
    SELECT 'delete', OLD.seq, OLD.plain_text, OLD.source_app_name, OLD.note
    WHERE OLD.deleted_at IS NULL;

    INSERT INTO clip_fts(rowid, plain_text, source_app_name, note)
    SELECT NEW.seq, NEW.plain_text, NEW.source_app_name, NEW.note
    WHERE NEW.deleted_at IS NULL;
END;
`

func ensureSchemaMigrations(db *sql.DB) error {
	for _, col := range [][2]string{
		{"is_favorite", "INTEGER NOT NULL DEFAULT 0"},
		{"note", "TEXT NOT NULL DEFAULT ''"},
	} {
		exists, err := hasTableColumn(db, "clip_items", col[0])
		if err != nil {
			return err
		}
		if !exists {
			if _, err := db.Exec("ALTER TABLE clip_items ADD COLUMN " + col[0] + " " + col[1]); err != nil {
				return fmt.Errorf("alter clip_items add %s: %w", col[0], err)
			}
		}
	}
	if _, err := db.Exec(`
		CREATE INDEX IF NOT EXISTS idx_clip_items_favorite_timeline
		    ON clip_items(last_copied_at DESC, id DESC) WHERE is_favorite = 1 AND deleted_at IS NULL
	`); err != nil {
		return fmt.Errorf("create idx_clip_items_favorite_timeline: %w", err)
	}
	hasFTSNote, err := hasTableColumn(db, "clip_fts", "note")
	if err != nil {
		return err
	}
	if !hasFTSNote {
		var ftsExisted int
		_ = db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = 'clip_fts'`).Scan(&ftsExisted)
		for _, dropStmt := range []string{
			`DROP TRIGGER IF EXISTS trg_clip_items_ai`,
			`DROP TRIGGER IF EXISTS trg_clip_items_ad`,
			`DROP TRIGGER IF EXISTS trg_clip_items_au`,
			`DROP TABLE IF EXISTS clip_fts`,
		} {
			if _, err := db.Exec(dropStmt); err != nil {
				return fmt.Errorf("migrate clip_fts drop: %w", err)
			}
		}
		if _, err := db.Exec(clipFTSSchemaDDL); err != nil {
			return fmt.Errorf("create clip_fts: %w", err)
		}
		if ftsExisted > 0 {
			if _, err := db.Exec(`INSERT INTO clip_fts(clip_fts) VALUES('rebuild')`); err != nil {
				return fmt.Errorf("rebuild clip_fts: %w", err)
			}
		} else {
			var activeCount int
			if err := db.QueryRow(`SELECT COUNT(*) FROM clip_items WHERE deleted_at IS NULL`).Scan(&activeCount); err == nil && activeCount > 0 {
				if _, err := db.Exec(`INSERT INTO clip_fts(clip_fts) VALUES('rebuild')`); err != nil {
					return fmt.Errorf("rebuild initial clip_fts: %w", err)
				}
			}
		}
	}
	hasOriginDevice, err := hasTableColumn(db, "collections", "origin_device_id")
	if err != nil {
		return err
	}
	if !hasOriginDevice {
		if _, err := db.Exec(`ALTER TABLE collections ADD COLUMN origin_device_id TEXT NOT NULL DEFAULT ''`); err != nil {
			return fmt.Errorf("alter collections add origin_device_id: %w", err)
		}
	}
	for _, column := range [][2]string{{"entry_id", "TEXT NOT NULL DEFAULT ''"}, {"replaces_entry_id", "TEXT NOT NULL DEFAULT ''"}} {
		exists, err := hasTableColumn(db, "phrase_slots", column[0])
		if err != nil {
			return err
		}
		if !exists {
			if _, err := db.Exec("ALTER TABLE phrase_slots ADD COLUMN " + column[0] + " " + column[1]); err != nil {
				return err
			}
		}
	}
	return migratePhraseSync(context.Background(), db)
}

func hasTableColumn(db *sql.DB, table, column string) (bool, error) {
	rows, err := db.Query(fmt.Sprintf("PRAGMA table_info(%s)", table))
	if err != nil {
		return false, err
	}
	defer rows.Close()

	for rows.Next() {
		var (
			cid       int
			name      string
			colType   string
			notNull   int
			dfltValue sql.NullString
			pk        int
		)
		if err := rows.Scan(&cid, &name, &colType, &notNull, &dfltValue, &pk); err != nil {
			return false, err
		}
		if name == column {
			return true, nil
		}
	}
	return false, rows.Err()
}

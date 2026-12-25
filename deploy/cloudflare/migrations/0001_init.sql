-- ClipGear Zero-Knowledge Forward-Secure Sync Schema for Cloudflare D1 (SQLite)

CREATE TABLE IF NOT EXISTS server_meta (
    key   TEXT PRIMARY KEY,
    value TEXT NOT NULL
);

INSERT OR IGNORE INTO server_meta(key, value) VALUES ('min_retained_seq', '0');
INSERT OR IGNORE INTO server_meta(key, value) VALUES ('global_seq', '0');

CREATE TABLE IF NOT EXISTS users (
    id            TEXT PRIMARY KEY,
    username      TEXT NOT NULL UNIQUE,
    password_hash TEXT NOT NULL,
    quota_bytes   INTEGER NOT NULL,
    used_bytes    INTEGER NOT NULL DEFAULT 0,
    is_disabled   INTEGER NOT NULL DEFAULT 0,
    created_at    INTEGER NOT NULL,
    updated_at    INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS invite_codes (
    code       TEXT PRIMARY KEY,
    max_uses   INTEGER NOT NULL DEFAULT 1,
    used_count INTEGER NOT NULL DEFAULT 0,
    expires_at INTEGER DEFAULT NULL,
    created_at INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS user_devices (
    user_id            TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    device_id          TEXT NOT NULL,
    device_name        TEXT NOT NULL,
    platform           TEXT NOT NULL,
    refresh_token_hash TEXT NOT NULL,
    refresh_expires_at INTEGER NOT NULL,
    last_ip            TEXT NOT NULL DEFAULT '',
    last_seen_at       INTEGER NOT NULL,
    created_at         INTEGER NOT NULL,
    revoked_at         INTEGER DEFAULT NULL,
    PRIMARY KEY (user_id, device_id)
);

CREATE TABLE IF NOT EXISTS user_vaults (
    user_id           TEXT PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    vault_epoch       INTEGER NOT NULL DEFAULT 1,
    key_gen           INTEGER NOT NULL DEFAULT 0,
    vault_pub_key     BLOB DEFAULT NULL,
    vault_salt        BLOB NOT NULL,
    kdf_time          INTEGER NOT NULL,
    kdf_memory_kb     INTEGER NOT NULL,
    kdf_threads       INTEGER NOT NULL,
    wrapped_vault_key BLOB NOT NULL,
    wrapped_chain_key BLOB DEFAULT NULL,
    updated_at        INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS sync_blobs (
    user_id      TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    blob_id      TEXT NOT NULL,
    vault_epoch  INTEGER NOT NULL,
    kind         TEXT NOT NULL CHECK (kind IN ('thumb', 'blob')),
    cipher_bytes INTEGER NOT NULL,
    s3_key       TEXT NOT NULL,
    status       TEXT NOT NULL CHECK (status IN ('pending', 'ready')),
    created_at   INTEGER NOT NULL,
    updated_at   INTEGER NOT NULL,
    PRIMARY KEY (user_id, blob_id)
);

CREATE INDEX IF NOT EXISTS idx_sync_blobs_pending_updated
    ON sync_blobs(updated_at) WHERE status = 'pending';

-- dek_wrap (78B) 与 body_sha256 (32B) 独立存储：
-- 前向安全棘轮演进 (GET /ratchet-headers 与 POST /ratchet) 仅读写 78B 头部，零载荷体读写，极大节省 D1 Free Tier 读写额度！
CREATE TABLE IF NOT EXISTS sync_entities (
    user_id           TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    entity_type       TEXT NOT NULL CHECK (entity_type IN ('clip_item', 'collection', 'collection_item', 'phrase_group', 'phrase_slot', 'user_settings', 'scratch_note')),
    entity_id         TEXT NOT NULL,
    vault_epoch       INTEGER NOT NULL,
    dek_wrap          BLOB DEFAULT NULL,
    body_sha256       BLOB DEFAULT NULL,
    ciphertext        BLOB DEFAULT NULL,
    blob_ids_json     TEXT NOT NULL DEFAULT '[]',
    client_updated_at INTEGER NOT NULL,
    deleted_at        INTEGER DEFAULT NULL,
    origin_device_id  TEXT NOT NULL,
    server_seq        INTEGER NOT NULL,
    PRIMARY KEY (user_id, entity_type, entity_id)
);

CREATE INDEX IF NOT EXISTS idx_sync_entities_user_seq
    ON sync_entities(user_id, server_seq ASC);

-- 免绑卡纯 D1 对象存储回退表（未绑定 R2 BLOBS 时自动启用，按 512 KiB 分块存储加密对象）
CREATE TABLE IF NOT EXISTS d1_blob_objects (
    s3_key      TEXT PRIMARY KEY,
    total_bytes INTEGER NOT NULL,
    chunk_count INTEGER NOT NULL,
    created_at  INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS d1_blob_chunks (
    s3_key    TEXT NOT NULL REFERENCES d1_blob_objects(s3_key) ON DELETE CASCADE,
    chunk_idx INTEGER NOT NULL,
    data      BLOB NOT NULL,
    PRIMARY KEY (s3_key, chunk_idx)
);

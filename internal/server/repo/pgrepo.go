package repo

import (
	"bytes"
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"clipgear/internal/server/auth"
	"clipgear/pkg/crypto"
	"clipgear/pkg/syncproto"
)

const schemaDDL = `
CREATE SEQUENCE IF NOT EXISTS sync_global_seq START WITH 1 INCREMENT BY 1;

CREATE TABLE IF NOT EXISTS server_meta (
    key   TEXT PRIMARY KEY,
    value TEXT NOT NULL
);
INSERT INTO server_meta(key, value) VALUES ('min_retained_seq', '0') ON CONFLICT DO NOTHING;

CREATE TABLE IF NOT EXISTS users (
    id            UUID PRIMARY KEY,
    username      TEXT NOT NULL UNIQUE,
    password_hash TEXT NOT NULL,
    quota_bytes   BIGINT NOT NULL,
    used_bytes    BIGINT NOT NULL DEFAULT 0,
    is_disabled   BOOLEAN NOT NULL DEFAULT FALSE,
    created_at    BIGINT NOT NULL,
    updated_at    BIGINT NOT NULL
);

CREATE TABLE IF NOT EXISTS invite_codes (
    code       TEXT PRIMARY KEY,
    max_uses   INTEGER NOT NULL DEFAULT 1,
    used_count INTEGER NOT NULL DEFAULT 0,
    expires_at BIGINT DEFAULT NULL,
    created_at BIGINT NOT NULL
);

CREATE TABLE IF NOT EXISTS user_devices (
    user_id            UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    device_id          TEXT NOT NULL,
    device_name        TEXT NOT NULL,
    platform           TEXT NOT NULL,
    refresh_token_hash TEXT NOT NULL,
    refresh_expires_at BIGINT NOT NULL,
    last_ip            TEXT NOT NULL DEFAULT '',
    last_seen_at       BIGINT NOT NULL,
    created_at         BIGINT NOT NULL,
    revoked_at         BIGINT DEFAULT NULL,
    PRIMARY KEY (user_id, device_id)
);

CREATE TABLE IF NOT EXISTS user_vaults (
    user_id           UUID PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    vault_epoch       INTEGER NOT NULL DEFAULT 1,
    key_gen           INTEGER NOT NULL DEFAULT 0,
    vault_pub_key     BYTEA DEFAULT NULL,
    vault_salt        BYTEA NOT NULL,
    kdf_time          INTEGER NOT NULL,
    kdf_memory_kb     INTEGER NOT NULL,
    kdf_threads       INTEGER NOT NULL,
    wrapped_vault_key BYTEA NOT NULL,
    wrapped_chain_key BYTEA DEFAULT NULL,
    updated_at        BIGINT NOT NULL
);

ALTER TABLE user_vaults ADD COLUMN IF NOT EXISTS key_gen INTEGER NOT NULL DEFAULT 0;
ALTER TABLE user_vaults ADD COLUMN IF NOT EXISTS vault_pub_key BYTEA DEFAULT NULL;
ALTER TABLE user_vaults ADD COLUMN IF NOT EXISTS wrapped_chain_key BYTEA DEFAULT NULL;

CREATE TABLE IF NOT EXISTS sync_blobs (
    user_id      UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    blob_id      TEXT NOT NULL,
    vault_epoch  INTEGER NOT NULL,
    kind         TEXT NOT NULL CHECK (kind IN ('thumb', 'blob')),
    cipher_bytes BIGINT NOT NULL,
    s3_key       TEXT NOT NULL,
    status       TEXT NOT NULL CHECK (status IN ('pending', 'ready')),
    created_at   BIGINT NOT NULL,
    updated_at   BIGINT NOT NULL,
    PRIMARY KEY (user_id, blob_id)
);

CREATE INDEX IF NOT EXISTS idx_sync_blobs_pending_updated
    ON sync_blobs(updated_at) WHERE status = 'pending';

CREATE TABLE IF NOT EXISTS sync_entities (
    user_id           UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    entity_type       TEXT NOT NULL CHECK (entity_type IN ('clip_item', 'collection', 'collection_item', 'phrase_group', 'phrase_slot', 'user_settings', 'scratch_note')),
    entity_id         TEXT NOT NULL,
    vault_epoch       INTEGER NOT NULL,
    dek_wrap          BYTEA DEFAULT NULL,
    body_sha256       BYTEA DEFAULT NULL,
    ciphertext        BYTEA DEFAULT NULL,
    blob_ids          TEXT[] NOT NULL DEFAULT '{}',
    client_updated_at BIGINT NOT NULL,
    deleted_at        BIGINT DEFAULT NULL,
    origin_device_id  TEXT NOT NULL,
    server_seq        BIGINT NOT NULL,
    PRIMARY KEY (user_id, entity_type, entity_id)
);

ALTER TABLE sync_entities ADD COLUMN IF NOT EXISTS dek_wrap BYTEA DEFAULT NULL;
ALTER TABLE sync_entities ADD COLUMN IF NOT EXISTS body_sha256 BYTEA DEFAULT NULL;

DO $$
DECLARE
    con_name text;
BEGIN
    FOR con_name IN
        SELECT c.conname
        FROM pg_constraint c
        JOIN pg_class t ON c.conrelid = t.oid
        JOIN pg_namespace n ON t.relnamespace = n.oid
        WHERE n.nspname = current_schema()
          AND t.relname = 'sync_entities'
          AND c.contype = 'c'
          AND pg_get_constraintdef(c.oid) LIKE '%entity_type%'
          AND (
              pg_get_constraintdef(c.oid) NOT LIKE '%phrase_group%'
              OR pg_get_constraintdef(c.oid) NOT LIKE '%phrase_slot%'
              OR pg_get_constraintdef(c.oid) NOT LIKE '%user_settings%'
              OR pg_get_constraintdef(c.oid) NOT LIKE '%scratch_note%'
          )
    LOOP
        EXECUTE format('ALTER TABLE sync_entities DROP CONSTRAINT %I', con_name);
    END LOOP;

    IF NOT EXISTS (
        SELECT 1
        FROM pg_constraint c
        JOIN pg_class t ON c.conrelid = t.oid
        JOIN pg_namespace n ON t.relnamespace = n.oid
        WHERE n.nspname = current_schema()
          AND t.relname = 'sync_entities'
          AND c.contype = 'c'
          AND pg_get_constraintdef(c.oid) LIKE '%phrase_group%'
          AND pg_get_constraintdef(c.oid) LIKE '%phrase_slot%'
          AND pg_get_constraintdef(c.oid) LIKE '%user_settings%'
          AND pg_get_constraintdef(c.oid) LIKE '%scratch_note%'
    ) THEN
        ALTER TABLE sync_entities
            ADD CONSTRAINT sync_entities_entity_type_check
            CHECK (entity_type IN ('clip_item', 'collection', 'collection_item', 'phrase_group', 'phrase_slot', 'user_settings', 'scratch_note'));
    END IF;
END $$;

CREATE INDEX IF NOT EXISTS idx_sync_entities_user_seq
    ON sync_entities(user_id, server_seq ASC);

CREATE INDEX IF NOT EXISTS idx_sync_entities_tombstones
    ON sync_entities(deleted_at) WHERE deleted_at IS NOT NULL;
`

// PostgresRepo 基于 pgxpool 实现强一致事务服务端仓储：
// - 用户写入与配额变更统一使用 SELECT ... FROM users WHERE id = $1 FOR UPDATE 行级排他锁；
// - 增量拉取统一使用 pgx.RepeatableRead + pgx.ReadOnly 快照事务保证高并发零漏拉。
type PostgresRepo struct {
	pool     *pgxpool.Pool
	ownsPool bool
}

var _ Repository = (*PostgresRepo)(nil)

// NewPostgresRepo 建立 PostgreSQL 连接池并自动执行幂等 Schema 迁移。
func NewPostgresRepo(ctx context.Context, databaseURL string) (*PostgresRepo, error) {
	trimmed := strings.TrimSpace(databaseURL)
	if trimmed == "" {
		return nil, fmt.Errorf("%w: databaseURL is required", ErrInvalidInput)
	}
	pool, err := pgxpool.New(ctx, trimmed)
	if err != nil {
		return nil, fmt.Errorf("connect postgres pool: %w", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("ping postgres: %w", err)
	}
	r := &PostgresRepo{
		pool:     pool,
		ownsPool: true,
	}
	if err := r.Migrate(ctx); err != nil {
		pool.Close()
		return nil, err
	}
	return r, nil
}

// NewPostgresRepoWithPool 使用外部注入的 pgxpool.Pool 初始化仓储并执行 Schema 迁移（调用 Close 时也会关闭该 Pool）。
func NewPostgresRepoWithPool(ctx context.Context, pool *pgxpool.Pool) (*PostgresRepo, error) {
	if pool == nil {
		return nil, fmt.Errorf("%w: nil pgxpool.Pool", ErrInvalidInput)
	}
	r := &PostgresRepo{
		pool:     pool,
		ownsPool: true,
	}
	if err := r.Migrate(ctx); err != nil {
		return nil, err
	}
	return r, nil
}

// Migrate 执行幂等数据库 DDL 初始化。
func (r *PostgresRepo) Migrate(ctx context.Context) error {
	if _, err := r.pool.Exec(ctx, schemaDDL); err != nil {
		return fmt.Errorf("migrate postgres schema: %w", err)
	}
	return nil
}

func (r *PostgresRepo) Close() error {
	if r.ownsPool && r.pool != nil {
		r.pool.Close()
	}
	return nil
}

func isPgUniqueViolation(err error) (*pgconn.PgError, bool) {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		return pgErr, true
	}
	return nil, false
}

func (r *PostgresRepo) CreateInviteCode(ctx context.Context, inv InviteCode) error {
	code := strings.TrimSpace(inv.Code)
	if code == "" || inv.MaxUses <= 0 {
		return fmt.Errorf("%w: invite code and positive maxUses are required", ErrInvalidInput)
	}
	createdAt := resolveNowMs(inv.CreatedAt)
	usedCount := max(0, inv.UsedCount)

	_, err := r.pool.Exec(ctx, `
		INSERT INTO invite_codes (code, max_uses, used_count, expires_at, created_at)
		VALUES ($1, $2, $3, $4, $5)
	`, code, inv.MaxUses, usedCount, inv.ExpiresAt, createdAt)
	if err != nil {
		if _, dup := isPgUniqueViolation(err); dup {
			return ErrInviteCodeExists
		}
		return fmt.Errorf("insert invite code: %w", err)
	}
	return nil
}

func (r *PostgresRepo) GetInviteCode(ctx context.Context, code string) (*InviteCode, error) {
	trimmed := strings.TrimSpace(code)
	var inv InviteCode
	err := r.pool.QueryRow(ctx, `
		SELECT code, max_uses, used_count, expires_at, created_at
		FROM invite_codes
		WHERE code = $1
	`, trimmed).Scan(&inv.Code, &inv.MaxUses, &inv.UsedCount, &inv.ExpiresAt, &inv.CreatedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrInvalidInviteCode
		}
		return nil, fmt.Errorf("get invite code: %w", err)
	}
	return &inv, nil
}

func (r *PostgresRepo) ConsumeInviteCode(ctx context.Context, code string, nowMs int64) error {
	trimmed := strings.TrimSpace(code)
	if trimmed == "" {
		return ErrInvalidInviteCode
	}
	nowMs = resolveNowMs(nowMs)

	tag, err := r.pool.Exec(ctx, `
		UPDATE invite_codes
		SET used_count = used_count + 1
		WHERE code = $1::text
		  AND used_count < max_uses
		  AND (expires_at IS NULL OR expires_at > $2::bigint)
	`, trimmed, nowMs)
	if err != nil {
		return fmt.Errorf("consume invite code: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrInvalidInviteCode
	}
	return nil
}

func (r *PostgresRepo) ListInviteCodes(ctx context.Context) ([]InviteCode, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT code, max_uses, used_count, expires_at, created_at
		FROM invite_codes
		ORDER BY created_at DESC, code ASC
	`)
	if err != nil {
		return nil, fmt.Errorf("list invite codes: %w", err)
	}
	defer rows.Close()

	out := make([]InviteCode, 0)
	for rows.Next() {
		var inv InviteCode
		if err := rows.Scan(&inv.Code, &inv.MaxUses, &inv.UsedCount, &inv.ExpiresAt, &inv.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan invite code: %w", err)
		}
		out = append(out, inv)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate invite codes: %w", err)
	}
	return out, nil
}

func (r *PostgresRepo) CreateUser(ctx context.Context, p CreateUserParams) (*User, error) {
	uid, err := ensureOrParseUserID(p.ID)
	if err != nil {
		return nil, err
	}
	username := strings.TrimSpace(p.Username)
	if username == "" || p.PasswordHash == "" || p.QuotaBytes <= 0 {
		return nil, fmt.Errorf("%w: username, passwordHash, and positive quotaBytes are required", ErrInvalidInput)
	}
	nowMs := resolveNowMs(p.NowMs)

	var u User
	err = r.pool.QueryRow(ctx, `
		INSERT INTO users (id, username, password_hash, quota_bytes, used_bytes, is_disabled, created_at, updated_at)
		VALUES ($1::uuid, $2, $3, $4, 0, FALSE, $5, $5)
		RETURNING id::text, username, password_hash, quota_bytes, used_bytes, is_disabled, created_at, updated_at
	`, uid, username, p.PasswordHash, p.QuotaBytes, nowMs).Scan(
		&u.ID, &u.Username, &u.PasswordHash, &u.QuotaBytes, &u.UsedBytes, &u.IsDisabled, &u.CreatedAt, &u.UpdatedAt,
	)
	if err != nil {
		if pgErr, dup := isPgUniqueViolation(err); dup {
			if strings.Contains(pgErr.ConstraintName, "pkey") {
				return nil, fmt.Errorf("%w: duplicate user id %q", ErrInvalidInput, uid)
			}
			return nil, ErrUsernameTaken
		}
		return nil, fmt.Errorf("create user: %w", err)
	}
	return &u, nil
}

func (r *PostgresRepo) RegisterUser(ctx context.Context, p RegisterUserParams) (*User, *Device, error) {
	uid, err := ensureOrParseUserID(p.UserID)
	if err != nil {
		return nil, nil, err
	}
	username := strings.TrimSpace(p.Username)
	devID := strings.TrimSpace(p.Device.DeviceID)
	if username == "" || p.PasswordHash == "" || p.QuotaBytes <= 0 || devID == "" || p.Device.RefreshTokenHash == "" || p.Device.RefreshExpiresAt <= 0 {
		return nil, nil, fmt.Errorf("%w: incomplete register parameters", ErrInvalidInput)
	}
	nowMs := resolveNowMs(p.NowMs)
	devName := strings.TrimSpace(p.Device.DeviceName)
	if devName == "" {
		devName = "Unknown Device"
	}
	platform := strings.TrimSpace(p.Device.Platform)
	if platform == "" {
		platform = "unknown"
	}

	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("begin register tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if p.ConsumeInvite {
		code := strings.TrimSpace(p.InviteCode)
		if code == "" {
			return nil, nil, ErrInvalidInviteCode
		}
		tag, err := tx.Exec(ctx, `
			UPDATE invite_codes
			SET used_count = used_count + 1
			WHERE code = $1::text
			  AND used_count < max_uses
			  AND (expires_at IS NULL OR expires_at > $2::bigint)
		`, code, nowMs)
		if err != nil {
			return nil, nil, fmt.Errorf("consume invite in register tx: %w", err)
		}
		if tag.RowsAffected() == 0 {
			return nil, nil, ErrInvalidInviteCode
		}
	}

	var u User
	err = tx.QueryRow(ctx, `
		INSERT INTO users (id, username, password_hash, quota_bytes, used_bytes, is_disabled, created_at, updated_at)
		VALUES ($1::uuid, $2, $3, $4, 0, FALSE, $5, $5)
		RETURNING id::text, username, password_hash, quota_bytes, used_bytes, is_disabled, created_at, updated_at
	`, uid, username, p.PasswordHash, p.QuotaBytes, nowMs).Scan(
		&u.ID, &u.Username, &u.PasswordHash, &u.QuotaBytes, &u.UsedBytes, &u.IsDisabled, &u.CreatedAt, &u.UpdatedAt,
	)
	if err != nil {
		if pgErr, dup := isPgUniqueViolation(err); dup {
			if strings.Contains(pgErr.ConstraintName, "pkey") {
				return nil, nil, fmt.Errorf("%w: duplicate user id %q", ErrInvalidInput, uid)
			}
			return nil, nil, ErrUsernameTaken
		}
		return nil, nil, fmt.Errorf("insert user in register tx: %w", err)
	}

	var dev Device
	err = tx.QueryRow(ctx, `
		INSERT INTO user_devices (
			user_id, device_id, device_name, platform,
			refresh_token_hash, refresh_expires_at, last_ip,
			last_seen_at, created_at, revoked_at
		) VALUES (
			$1::uuid, $2, $3, $4,
			$5, $6, $7,
			$8, $8, NULL
		)
		RETURNING user_id::text, device_id, device_name, platform,
		          refresh_token_hash, refresh_expires_at, last_ip,
		          last_seen_at, created_at, revoked_at
	`, uid, devID, devName, platform, p.Device.RefreshTokenHash, p.Device.RefreshExpiresAt, p.Device.LastIP, nowMs).Scan(
		&dev.UserID, &dev.DeviceID, &dev.DeviceName, &dev.Platform,
		&dev.RefreshTokenHash, &dev.RefreshExpiresAt, &dev.LastIP,
		&dev.LastSeenAt, &dev.CreatedAt, &dev.RevokedAt,
	)
	if err != nil {
		return nil, nil, fmt.Errorf("insert initial device in register tx: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, nil, fmt.Errorf("commit register tx: %w", err)
	}
	return &u, &dev, nil
}

func (r *PostgresRepo) GetUserByID(ctx context.Context, userID string) (*User, error) {
	uid, ok := parseLookupUserID(userID)
	if !ok {
		return nil, ErrUserNotFound
	}
	var u User
	err := r.pool.QueryRow(ctx, `
		SELECT id::text, username, password_hash, quota_bytes, used_bytes, is_disabled, created_at, updated_at
		FROM users
		WHERE id = $1::uuid
	`, uid).Scan(
		&u.ID, &u.Username, &u.PasswordHash, &u.QuotaBytes, &u.UsedBytes, &u.IsDisabled, &u.CreatedAt, &u.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrUserNotFound
		}
		return nil, fmt.Errorf("get user by id: %w", err)
	}
	return &u, nil
}

func (r *PostgresRepo) GetUserByUsername(ctx context.Context, username string) (*User, error) {
	trimmed := strings.TrimSpace(username)
	var u User
	err := r.pool.QueryRow(ctx, `
		SELECT id::text, username, password_hash, quota_bytes, used_bytes, is_disabled, created_at, updated_at
		FROM users
		WHERE username = $1
	`, trimmed).Scan(
		&u.ID, &u.Username, &u.PasswordHash, &u.QuotaBytes, &u.UsedBytes, &u.IsDisabled, &u.CreatedAt, &u.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrUserNotFound
		}
		return nil, fmt.Errorf("get user by username: %w", err)
	}
	return &u, nil
}

func (r *PostgresRepo) ListUsers(ctx context.Context) ([]User, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT id::text, username, password_hash, quota_bytes, used_bytes, is_disabled, created_at, updated_at
		FROM users
		ORDER BY created_at ASC, username ASC
	`)
	if err != nil {
		return nil, fmt.Errorf("list users: %w", err)
	}
	defer rows.Close()

	out := make([]User, 0)
	for rows.Next() {
		var u User
		if err := rows.Scan(
			&u.ID, &u.Username, &u.PasswordHash, &u.QuotaBytes, &u.UsedBytes, &u.IsDisabled, &u.CreatedAt, &u.UpdatedAt,
		); err != nil {
			return nil, fmt.Errorf("scan user: %w", err)
		}
		out = append(out, u)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate users: %w", err)
	}
	return out, nil
}

func (r *PostgresRepo) SetUserQuota(ctx context.Context, userID string, quotaBytes int64, nowMs int64) (*User, error) {
	if quotaBytes <= 0 {
		return nil, fmt.Errorf("%w: quotaBytes must be positive", ErrInvalidInput)
	}
	uid, ok := parseLookupUserID(userID)
	if !ok {
		return nil, ErrUserNotFound
	}
	nowMs = resolveNowMs(nowMs)

	var u User
	err := r.pool.QueryRow(ctx, `
		UPDATE users
		SET quota_bytes = $2, updated_at = $3
		WHERE id = $1::uuid
		RETURNING id::text, username, password_hash, quota_bytes, used_bytes, is_disabled, created_at, updated_at
	`, uid, quotaBytes, nowMs).Scan(
		&u.ID, &u.Username, &u.PasswordHash, &u.QuotaBytes, &u.UsedBytes, &u.IsDisabled, &u.CreatedAt, &u.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrUserNotFound
		}
		return nil, fmt.Errorf("set user quota: %w", err)
	}
	return &u, nil
}

func (r *PostgresRepo) SetUserDisabled(ctx context.Context, userID string, disabled bool, nowMs int64) (*User, error) {
	uid, ok := parseLookupUserID(userID)
	if !ok {
		return nil, ErrUserNotFound
	}
	nowMs = resolveNowMs(nowMs)

	var u User
	err := r.pool.QueryRow(ctx, `
		UPDATE users
		SET is_disabled = $2, updated_at = $3
		WHERE id = $1::uuid
		RETURNING id::text, username, password_hash, quota_bytes, used_bytes, is_disabled, created_at, updated_at
	`, uid, disabled, nowMs).Scan(
		&u.ID, &u.Username, &u.PasswordHash, &u.QuotaBytes, &u.UsedBytes, &u.IsDisabled, &u.CreatedAt, &u.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrUserNotFound
		}
		return nil, fmt.Errorf("set user disabled: %w", err)
	}
	return &u, nil
}

func (r *PostgresRepo) UpsertDeviceSession(ctx context.Context, p UpsertDeviceParams) (*Device, error) {
	uid, ok := parseLookupUserID(p.UserID)
	if !ok {
		return nil, ErrUserNotFound
	}
	devID := strings.TrimSpace(p.DeviceID)
	if devID == "" || p.RefreshTokenHash == "" || p.RefreshExpiresAt <= 0 {
		return nil, fmt.Errorf("%w: deviceID, refreshTokenHash, and refreshExpiresAt are required", ErrInvalidInput)
	}
	nowMs := resolveNowMs(p.NowMs)
	rawName := strings.TrimSpace(p.DeviceName)
	insertName := rawName
	if insertName == "" {
		insertName = "Unknown Device"
	}
	rawPlatform := strings.TrimSpace(p.Platform)
	insertPlatform := rawPlatform
	if insertPlatform == "" {
		insertPlatform = "unknown"
	}

	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin upsert device tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var isDisabled bool
	if err := tx.QueryRow(ctx, `SELECT is_disabled FROM users WHERE id = $1::uuid FOR UPDATE`, uid).Scan(&isDisabled); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrUserNotFound
		}
		return nil, fmt.Errorf("lock user for device upsert: %w", err)
	}
	if isDisabled {
		return nil, ErrUserDisabled
	}

	var dev Device
	err = tx.QueryRow(ctx, `
		INSERT INTO user_devices (
			user_id, device_id, device_name, platform,
			refresh_token_hash, refresh_expires_at, last_ip,
			last_seen_at, created_at, revoked_at
		) VALUES (
			$1::uuid, $2, $3, $4,
			$5, $6, $7,
			$8, $8, NULL
		)
		ON CONFLICT (user_id, device_id) DO UPDATE SET
			device_name        = CASE WHEN $9::text <> '' THEN $9::text ELSE user_devices.device_name END,
			platform           = CASE WHEN $10::text <> '' THEN $10::text ELSE user_devices.platform END,
			refresh_token_hash = EXCLUDED.refresh_token_hash,
			refresh_expires_at = EXCLUDED.refresh_expires_at,
			last_ip            = EXCLUDED.last_ip,
			last_seen_at       = EXCLUDED.last_seen_at,
			revoked_at         = NULL
		RETURNING user_id::text, device_id, device_name, platform,
		          refresh_token_hash, refresh_expires_at, last_ip,
		          last_seen_at, created_at, revoked_at
	`, uid, devID, insertName, insertPlatform, p.RefreshTokenHash, p.RefreshExpiresAt, p.LastIP, nowMs, rawName, rawPlatform).Scan(
		&dev.UserID, &dev.DeviceID, &dev.DeviceName, &dev.Platform,
		&dev.RefreshTokenHash, &dev.RefreshExpiresAt, &dev.LastIP,
		&dev.LastSeenAt, &dev.CreatedAt, &dev.RevokedAt,
	)
	if err != nil {
		return nil, fmt.Errorf("upsert device session: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit upsert device tx: %w", err)
	}
	return &dev, nil
}

func (r *PostgresRepo) RotateRefreshToken(ctx context.Context, p RotateRefreshParams) (*Device, error) {
	uid, ok := parseLookupUserID(p.UserID)
	if !ok {
		return nil, ErrUserNotFound
	}
	devID := strings.TrimSpace(p.DeviceID)
	if devID == "" || p.OldTokenHash == "" || p.NewTokenHash == "" || p.NewExpiresAt <= 0 {
		return nil, fmt.Errorf("%w: invalid rotate refresh token parameters", ErrInvalidInput)
	}
	nowMs := resolveNowMs(p.NowMs)

	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin rotate refresh token tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var isDisabled bool
	if err := tx.QueryRow(ctx, `SELECT is_disabled FROM users WHERE id = $1::uuid`, uid).Scan(&isDisabled); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrUserNotFound
		}
		return nil, fmt.Errorf("check user for refresh token: %w", err)
	}
	if isDisabled {
		return nil, ErrUserDisabled
	}

	var dev Device
	err = tx.QueryRow(ctx, `
		SELECT user_id::text, device_id, device_name, platform,
		       refresh_token_hash, refresh_expires_at, last_ip,
		       last_seen_at, created_at, revoked_at
		FROM user_devices
		WHERE user_id = $1::uuid AND device_id = $2
		FOR UPDATE
	`, uid, devID).Scan(
		&dev.UserID, &dev.DeviceID, &dev.DeviceName, &dev.Platform,
		&dev.RefreshTokenHash, &dev.RefreshExpiresAt, &dev.LastIP,
		&dev.LastSeenAt, &dev.CreatedAt, &dev.RevokedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrInvalidRefreshToken
		}
		return nil, fmt.Errorf("lock device for refresh rotation: %w", err)
	}
	if dev.RevokedAt != nil {
		return nil, ErrDeviceRevoked
	}
	if dev.RefreshExpiresAt <= nowMs || dev.RefreshTokenHash == "" {
		return nil, ErrInvalidRefreshToken
	}
	if subtle.ConstantTimeCompare([]byte(dev.RefreshTokenHash), []byte(p.OldTokenHash)) != 1 {
		return nil, ErrInvalidRefreshToken
	}

	err = tx.QueryRow(ctx, `
		UPDATE user_devices
		SET refresh_token_hash = $3::text,
		    refresh_expires_at = $4::bigint,
		    last_seen_at       = $5::bigint,
		    last_ip            = CASE WHEN $6::text <> '' THEN $6::text ELSE last_ip END
		WHERE user_id = $1::uuid AND device_id = $2::text
		RETURNING last_ip, last_seen_at
	`, uid, devID, p.NewTokenHash, p.NewExpiresAt, nowMs, p.LastIP).Scan(&dev.LastIP, &dev.LastSeenAt)
	if err != nil {
		return nil, fmt.Errorf("update rotated refresh token: %w", err)
	}
	dev.RefreshTokenHash = p.NewTokenHash
	dev.RefreshExpiresAt = p.NewExpiresAt

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit rotate refresh token tx: %w", err)
	}
	return &dev, nil
}

func (r *PostgresRepo) ListActiveDevices(ctx context.Context, userID string) ([]Device, error) {
	uid, ok := parseLookupUserID(userID)
	if !ok {
		return nil, ErrUserNotFound
	}

	var userExists bool
	if err := r.pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM users WHERE id = $1::uuid)`, uid).Scan(&userExists); err != nil {
		return nil, fmt.Errorf("check user exists: %w", err)
	}
	if !userExists {
		return nil, ErrUserNotFound
	}

	rows, err := r.pool.Query(ctx, `
		SELECT user_id::text, device_id, device_name, platform,
		       refresh_token_hash, refresh_expires_at, last_ip,
		       last_seen_at, created_at, revoked_at
		FROM user_devices
		WHERE user_id = $1::uuid AND revoked_at IS NULL
		ORDER BY last_seen_at DESC, device_id ASC
	`, uid)
	if err != nil {
		return nil, fmt.Errorf("list active devices: %w", err)
	}
	defer rows.Close()

	out := make([]Device, 0)
	for rows.Next() {
		var d Device
		if err := rows.Scan(
			&d.UserID, &d.DeviceID, &d.DeviceName, &d.Platform,
			&d.RefreshTokenHash, &d.RefreshExpiresAt, &d.LastIP,
			&d.LastSeenAt, &d.CreatedAt, &d.RevokedAt,
		); err != nil {
			return nil, fmt.Errorf("scan active device: %w", err)
		}
		out = append(out, d)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate active devices: %w", err)
	}
	return out, nil
}

func (r *PostgresRepo) RenameDevice(ctx context.Context, userID, deviceID, newName string, nowMs int64) error {
	uid, ok := parseLookupUserID(userID)
	if !ok {
		return ErrUserNotFound
	}
	devID := strings.TrimSpace(deviceID)
	trimmedName := strings.TrimSpace(newName)
	if devID == "" || trimmedName == "" {
		return fmt.Errorf("%w: deviceID and newName must not be empty", ErrInvalidInput)
	}
	_ = resolveNowMs(nowMs)

	tag, err := r.pool.Exec(ctx, `
		UPDATE user_devices
		SET device_name = $3
		WHERE user_id = $1::uuid AND device_id = $2 AND revoked_at IS NULL
	`, uid, devID, trimmedName)
	if err != nil {
		return fmt.Errorf("rename device: %w", err)
	}
	if tag.RowsAffected() == 0 {
		var userExists bool
		if err := r.pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM users WHERE id = $1::uuid)`, uid).Scan(&userExists); err == nil && !userExists {
			return ErrUserNotFound
		}
		return ErrDeviceNotFound
	}
	return nil
}

func (r *PostgresRepo) RevokeDevice(ctx context.Context, userID, deviceID string, nowMs int64) error {
	uid, ok := parseLookupUserID(userID)
	if !ok {
		return ErrUserNotFound
	}
	devID := strings.TrimSpace(deviceID)
	if devID == "" {
		return ErrDeviceNotFound
	}
	nowMs = resolveNowMs(nowMs)

	tag, err := r.pool.Exec(ctx, `
		UPDATE user_devices
		SET revoked_at = COALESCE(revoked_at, $3::bigint),
		    refresh_token_hash = '',
		    refresh_expires_at = 0
		WHERE user_id = $1::uuid AND device_id = $2::text
	`, uid, devID, nowMs)
	if err != nil {
		return fmt.Errorf("revoke device: %w", err)
	}
	if tag.RowsAffected() == 0 {
		var userExists bool
		if err := r.pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM users WHERE id = $1::uuid)`, uid).Scan(&userExists); err == nil && !userExists {
			return ErrUserNotFound
		}
		return ErrDeviceNotFound
	}
	return nil
}

func (r *PostgresRepo) GetDeviceAuthStatus(ctx context.Context, userID, deviceID string) (auth.DeviceStatus, error) {
	uid, ok := parseLookupUserID(userID)
	if !ok {
		return auth.DeviceStatus{}, ErrUserNotFound
	}
	devID := strings.TrimSpace(deviceID)

	var st auth.DeviceStatus
	err := r.pool.QueryRow(ctx, `
		SELECT u.is_disabled, (d.device_id IS NULL OR d.revoked_at IS NOT NULL) AS device_revoked
		FROM users u
		LEFT JOIN user_devices d ON d.user_id = u.id AND d.device_id = $2
		WHERE u.id = $1::uuid
	`, uid, devID).Scan(&st.UserDisabled, &st.DeviceRevoked)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return auth.DeviceStatus{}, ErrUserNotFound
		}
		return auth.DeviceStatus{}, fmt.Errorf("query device auth status: %w", err)
	}
	return st, nil
}

func (r *PostgresRepo) GetVault(ctx context.Context, userID string) (syncproto.VaultMetadata, error) {
	uid, ok := parseLookupUserID(userID)
	if !ok {
		return syncproto.VaultMetadata{}, ErrUserNotFound
	}

	var meta syncproto.VaultMetadata
	var pubKey, salt, wrapped, wrappedChain []byte
	err := r.pool.QueryRow(ctx, `
		SELECT v.vault_epoch, v.key_gen, v.vault_pub_key, v.vault_salt, v.kdf_time, v.kdf_memory_kb, v.kdf_threads, v.wrapped_vault_key, v.wrapped_chain_key
		FROM user_vaults v
		WHERE v.user_id = $1::uuid
	`, uid).Scan(&meta.VaultEpoch, &meta.KeyGen, &pubKey, &salt, &meta.KDFTime, &meta.KDFMemoryKB, &meta.KDFThreads, &wrapped, &wrappedChain)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			var userExists bool
			if uErr := r.pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM users WHERE id = $1::uuid)`, uid).Scan(&userExists); uErr != nil {
				return syncproto.VaultMetadata{}, fmt.Errorf("check user exists for vault: %w", uErr)
			}
			if !userExists {
				return syncproto.VaultMetadata{}, ErrUserNotFound
			}
			return syncproto.VaultMetadata{Initialized: false, VaultEpoch: 0}, nil
		}
		return syncproto.VaultMetadata{}, fmt.Errorf("get vault: %w", err)
	}

	meta.Initialized = true
	meta.VaultPubKey = bytes.Clone(pubKey)
	meta.VaultSalt = bytes.Clone(salt)
	meta.WrappedVaultKey = bytes.Clone(wrapped)
	meta.WrappedChainKey = bytes.Clone(wrappedChain)
	return meta, nil
}

func (r *PostgresRepo) PutVault(ctx context.Context, userID string, req syncproto.PutVaultRequest, nowMs int64) (syncproto.VaultMetadata, error) {
	uid, ok := parseLookupUserID(userID)
	if !ok {
		return syncproto.VaultMetadata{}, ErrUserNotFound
	}
	if len(req.VaultSalt) == 0 || len(req.WrappedVaultKey) == 0 || req.KDFTime <= 0 || req.KDFMemoryKB <= 0 || req.KDFThreads <= 0 {
		return syncproto.VaultMetadata{}, fmt.Errorf("%w: invalid vault parameters", ErrInvalidInput)
	}
	nowMs = resolveNowMs(nowMs)

	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return syncproto.VaultMetadata{}, fmt.Errorf("begin put vault tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var lockedID string
	if err := tx.QueryRow(ctx, `SELECT id::text FROM users WHERE id = $1::uuid FOR UPDATE`, uid).Scan(&lockedID); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return syncproto.VaultMetadata{}, ErrUserNotFound
		}
		return syncproto.VaultMetadata{}, fmt.Errorf("lock user for put vault: %w", err)
	}

	var currentEpoch, existingKeyGen int
	var existingPubKey, existingWrappedCK []byte
	err = tx.QueryRow(ctx, `SELECT vault_epoch, key_gen, vault_pub_key, wrapped_chain_key FROM user_vaults WHERE user_id = $1::uuid`, uid).
		Scan(&currentEpoch, &existingKeyGen, &existingPubKey, &existingWrappedCK)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return syncproto.VaultMetadata{}, fmt.Errorf("query current vault epoch: %w", err)
	}

	effectiveKeyGen := req.KeyGen
	effectivePubKey := req.VaultPubKey
	effectiveWrappedCK := req.WrappedChainKey

	if errors.Is(err, pgx.ErrNoRows) {
		if req.ExpectedEpoch != 0 {
			return syncproto.VaultMetadata{}, ErrVaultEpochMismatch
		}
		if req.KeyGen > 1 {
			return syncproto.VaultMetadata{}, fmt.Errorf("%w: initial vault keyGen must be 0 or 1", ErrInvalidInput)
		}
		if err := validateVaultWriteShape(effectiveKeyGen, effectivePubKey, req.WrappedVaultKey, effectiveWrappedCK); err != nil {
			return syncproto.VaultMetadata{}, err
		}
		currentEpoch = 1
		if _, err := tx.Exec(ctx, `
			INSERT INTO user_vaults (
				user_id, vault_epoch, key_gen, vault_pub_key, vault_salt, kdf_time, kdf_memory_kb, kdf_threads,
				wrapped_vault_key, wrapped_chain_key, updated_at
			) VALUES ($1::uuid, 1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
		`, uid, effectiveKeyGen, effectivePubKey, req.VaultSalt, req.KDFTime, req.KDFMemoryKB, req.KDFThreads, req.WrappedVaultKey, effectiveWrappedCK, nowMs); err != nil {
			return syncproto.VaultMetadata{}, fmt.Errorf("insert user vault: %w", err)
		}
	} else {
		if req.ExpectedEpoch != currentEpoch {
			return syncproto.VaultMetadata{}, ErrVaultEpochMismatch
		}
		if existingKeyGen > 0 {
			if req.KeyGen != 0 && req.KeyGen != existingKeyGen {
				return syncproto.VaultMetadata{}, &StaleKeyGenError{CurrentKeyGen: existingKeyGen}
			}
			if len(req.VaultPubKey) > 0 && !bytes.Equal(req.VaultPubKey, existingPubKey) {
				return syncproto.VaultMetadata{}, fmt.Errorf("%w: vault public key cannot change without reset", ErrInvalidInput)
			}
			effectiveKeyGen = existingKeyGen
			effectivePubKey = existingPubKey
			if len(req.WrappedChainKey) == 0 {
				effectiveWrappedCK = existingWrappedCK
			}
		}
		if err := validateVaultWriteShape(effectiveKeyGen, effectivePubKey, req.WrappedVaultKey, effectiveWrappedCK); err != nil {
			return syncproto.VaultMetadata{}, err
		}
		if _, err := tx.Exec(ctx, `
			UPDATE user_vaults
			SET key_gen           = $2,
			    vault_pub_key     = $3,
			    vault_salt        = $4,
			    kdf_time          = $5,
			    kdf_memory_kb     = $6,
			    kdf_threads       = $7,
			    wrapped_vault_key = $8,
			    wrapped_chain_key = $9,
			    updated_at        = $10
			WHERE user_id = $1::uuid
		`, uid, effectiveKeyGen, effectivePubKey, req.VaultSalt, req.KDFTime, req.KDFMemoryKB, req.KDFThreads, req.WrappedVaultKey, effectiveWrappedCK, nowMs); err != nil {
			return syncproto.VaultMetadata{}, fmt.Errorf("update user vault: %w", err)
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return syncproto.VaultMetadata{}, fmt.Errorf("commit put vault tx: %w", err)
	}

	return syncproto.VaultMetadata{
		Initialized:     true,
		VaultEpoch:      currentEpoch,
		KeyGen:          effectiveKeyGen,
		VaultPubKey:     bytes.Clone(effectivePubKey),
		VaultSalt:       bytes.Clone(req.VaultSalt),
		KDFTime:         req.KDFTime,
		KDFMemoryKB:     req.KDFMemoryKB,
		KDFThreads:      req.KDFThreads,
		WrappedVaultKey: bytes.Clone(req.WrappedVaultKey),
		WrappedChainKey: bytes.Clone(effectiveWrappedCK),
	}, nil
}

func (r *PostgresRepo) ResetVault(ctx context.Context, userID string, req syncproto.ResetVaultRequest, nowMs int64) (*ResetVaultResult, error) {
	uid, ok := parseLookupUserID(userID)
	if !ok {
		return nil, ErrUserNotFound
	}
	if len(req.VaultSalt) == 0 || len(req.WrappedVaultKey) == 0 || req.KDFTime <= 0 || req.KDFMemoryKB <= 0 || req.KDFThreads <= 0 {
		return nil, fmt.Errorf("%w: invalid reset vault parameters", ErrInvalidInput)
	}
	if req.KeyGen > 1 {
		return nil, fmt.Errorf("%w: reset vault initial keyGen must be 0 or 1", ErrInvalidInput)
	}
	if err := validateVaultWriteShape(req.KeyGen, req.VaultPubKey, req.WrappedVaultKey, req.WrappedChainKey); err != nil {
		return nil, err
	}
	nowMs = resolveNowMs(nowMs)

	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin reset vault tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var lockedID string
	if err := tx.QueryRow(ctx, `SELECT id::text FROM users WHERE id = $1::uuid FOR UPDATE`, uid).Scan(&lockedID); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrUserNotFound
		}
		return nil, fmt.Errorf("lock user for reset vault: %w", err)
	}

	currentEpoch := 0
	err = tx.QueryRow(ctx, `SELECT vault_epoch FROM user_vaults WHERE user_id = $1::uuid`, uid).Scan(&currentEpoch)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return nil, fmt.Errorf("query current vault epoch: %w", err)
	}
	if req.ExpectedEpoch != currentEpoch {
		return nil, ErrVaultEpochMismatch
	}
	newEpoch := currentEpoch + 1

	rows, err := tx.Query(ctx, `DELETE FROM sync_blobs WHERE user_id = $1::uuid RETURNING s3_key`, uid)
	if err != nil {
		return nil, fmt.Errorf("delete old sync_blobs on reset: %w", err)
	}
	var deletedS3Keys []string
	for rows.Next() {
		var k string
		if err := rows.Scan(&k); err != nil {
			rows.Close()
			return nil, fmt.Errorf("scan deleted blob s3_key: %w", err)
		}
		if k != "" {
			deletedS3Keys = append(deletedS3Keys, k)
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, fmt.Errorf("iterate deleted blob s3_keys: %w", err)
	}
	rows.Close()

	if _, err := tx.Exec(ctx, `DELETE FROM sync_entities WHERE user_id = $1::uuid`, uid); err != nil {
		return nil, fmt.Errorf("delete old sync_entities on reset: %w", err)
	}
	if _, err := tx.Exec(ctx, `UPDATE users SET used_bytes = 0, updated_at = $2 WHERE id = $1::uuid`, uid, nowMs); err != nil {
		return nil, fmt.Errorf("reset user used_bytes: %w", err)
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO user_vaults (
			user_id, vault_epoch, key_gen, vault_pub_key, vault_salt, kdf_time, kdf_memory_kb, kdf_threads,
			wrapped_vault_key, wrapped_chain_key, updated_at
		) VALUES ($1::uuid, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)
		ON CONFLICT (user_id) DO UPDATE SET
			vault_epoch       = EXCLUDED.vault_epoch,
			key_gen           = EXCLUDED.key_gen,
			vault_pub_key     = EXCLUDED.vault_pub_key,
			vault_salt        = EXCLUDED.vault_salt,
			kdf_time          = EXCLUDED.kdf_time,
			kdf_memory_kb     = EXCLUDED.kdf_memory_kb,
			kdf_threads       = EXCLUDED.kdf_threads,
			wrapped_vault_key = EXCLUDED.wrapped_vault_key,
			wrapped_chain_key = EXCLUDED.wrapped_chain_key,
			updated_at        = EXCLUDED.updated_at
	`, uid, newEpoch, req.KeyGen, req.VaultPubKey, req.VaultSalt, req.KDFTime, req.KDFMemoryKB, req.KDFThreads, req.WrappedVaultKey, req.WrappedChainKey, nowMs); err != nil {
		return nil, fmt.Errorf("upsert reset vault: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit reset vault tx: %w", err)
	}

	return &ResetVaultResult{
		Vault: syncproto.VaultMetadata{
			Initialized:     true,
			VaultEpoch:      newEpoch,
			KeyGen:          req.KeyGen,
			VaultPubKey:     bytes.Clone(req.VaultPubKey),
			VaultSalt:       bytes.Clone(req.VaultSalt),
			KDFTime:         req.KDFTime,
			KDFMemoryKB:     req.KDFMemoryKB,
			KDFThreads:      req.KDFThreads,
			WrappedVaultKey: bytes.Clone(req.WrappedVaultKey),
			WrappedChainKey: bytes.Clone(req.WrappedChainKey),
		},
		DeletedS3Keys: deletedS3Keys,
	}, nil
}

func (r *PostgresRepo) GetRatchetHeaders(ctx context.Context, userID string, vaultEpoch int) (*syncproto.RatchetHeadersResponse, error) {
	uid, ok := parseLookupUserID(userID)
	if !ok {
		return nil, ErrUserNotFound
	}

	tx, err := r.pool.BeginTx(ctx, pgx.TxOptions{
		IsoLevel:   pgx.RepeatableRead,
		AccessMode: pgx.ReadOnly,
	})
	if err != nil {
		return nil, fmt.Errorf("begin get ratchet headers tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var dbEpoch, dbKeyGen int
	err = tx.QueryRow(ctx, `
		SELECT COALESCE(v.vault_epoch, 0), COALESCE(v.key_gen, 0)
		FROM users u
		LEFT JOIN user_vaults v ON v.user_id = u.id
		WHERE u.id = $1::uuid
	`, uid).Scan(&dbEpoch, &dbKeyGen)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrUserNotFound
		}
		return nil, fmt.Errorf("query vault for ratchet headers: %w", err)
	}
	if dbEpoch == 0 || dbEpoch != vaultEpoch {
		return nil, ErrVaultEpochMismatch
	}
	if dbKeyGen < 1 {
		return nil, fmt.Errorf("%w: vault is not forward-secure v2", ErrInvalidInput)
	}

	rows, err := tx.Query(ctx, `
		SELECT entity_type, entity_id, server_seq, dek_wrap, body_sha256
		FROM sync_entities
		WHERE user_id = $1::uuid AND deleted_at IS NULL
		ORDER BY entity_type ASC, entity_id ASC
	`, uid)
	if err != nil {
		return nil, fmt.Errorf("query ratchet entity headers: %w", err)
	}
	headers := make([]syncproto.RatchetEntityHeader, 0)
	for rows.Next() {
		var h syncproto.RatchetEntityHeader
		var dekWrap, bodySHA []byte
		if err := rows.Scan(&h.EntityType, &h.EntityID, &h.ServerSeq, &dekWrap, &bodySHA); err != nil {
			rows.Close()
			return nil, fmt.Errorf("scan ratchet entity header: %w", err)
		}
		if len(dekWrap) != crypto.EntityHeaderLenV2 || len(bodySHA) != 32 {
			rows.Close()
			return nil, fmt.Errorf("%w: missing v2 dek_wrap header on entity %s/%s", ErrInvalidInput, h.EntityType, h.EntityID)
		}
		h.DekWrap = bytes.Clone(dekWrap)
		h.BodySHA256 = bytes.Clone(bodySHA)
		headers = append(headers, h)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, fmt.Errorf("iterate ratchet entity headers: %w", err)
	}
	rows.Close()

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit get ratchet headers tx: %w", err)
	}
	return &syncproto.RatchetHeadersResponse{
		VaultEpoch: dbEpoch,
		KeyGen:     dbKeyGen,
		Items:      headers,
	}, nil
}

func (r *PostgresRepo) RatchetVault(ctx context.Context, userID string, req syncproto.RatchetVaultRequest, nowMs int64) (syncproto.VaultMetadata, error) {
	uid, ok := parseLookupUserID(userID)
	if !ok {
		return syncproto.VaultMetadata{}, ErrUserNotFound
	}
	if req.ExpectedKeyGen < 1 || req.NewKeyGen != req.ExpectedKeyGen+1 {
		return syncproto.VaultMetadata{}, fmt.Errorf("%w: newKeyGen must equal expectedKeyGen + 1", ErrInvalidInput)
	}
	if len(req.WrappedChainKey) != crypto.WrappedChainKeyLen || req.WrappedChainKey[0] != crypto.CipherVersionV2 {
		return syncproto.VaultMetadata{}, fmt.Errorf("%w: invalid wrappedChainKey", ErrInvalidInput)
	}
	nowMs = resolveNowMs(nowMs)

	seenUpd := make(map[entityKey]syncproto.RatchetEntityUpdate, len(req.Items))
	for _, upd := range req.Items {
		if !isValidEntityType(upd.EntityType) || strings.TrimSpace(upd.EntityID) == "" || upd.ExpectedSeq <= 0 {
			return syncproto.VaultMetadata{}, fmt.Errorf("%w: invalid ratchet entity update", ErrInvalidInput)
		}
		if len(upd.NewDekWrap) != crypto.EntityHeaderLenV2 {
			return syncproto.VaultMetadata{}, fmt.Errorf("%w: newDekWrap must be %d bytes", ErrInvalidInput, crypto.EntityHeaderLenV2)
		}
		_, hdrGen, err := crypto.InspectEntityHeaderV2(upd.NewDekWrap)
		if err != nil || hdrGen != req.NewKeyGen {
			return syncproto.VaultMetadata{}, fmt.Errorf("%w: newDekWrap keyGen mismatch", ErrInvalidInput)
		}
		ek := entityKey{entityType: upd.EntityType, entityID: upd.EntityID}
		if _, dup := seenUpd[ek]; dup {
			return syncproto.VaultMetadata{}, fmt.Errorf("%w: duplicate ratchet entity update", ErrInvalidInput)
		}
		seenUpd[ek] = upd
	}

	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return syncproto.VaultMetadata{}, fmt.Errorf("begin ratchet vault tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var lockedID string
	if err := tx.QueryRow(ctx, `SELECT id::text FROM users WHERE id = $1::uuid FOR UPDATE`, uid).Scan(&lockedID); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return syncproto.VaultMetadata{}, ErrUserNotFound
		}
		return syncproto.VaultMetadata{}, fmt.Errorf("lock user for ratchet vault: %w", err)
	}

	var meta syncproto.VaultMetadata
	var pubKey, salt, wrappedVK []byte
	err = tx.QueryRow(ctx, `
		SELECT vault_epoch, key_gen, vault_pub_key, vault_salt, kdf_time, kdf_memory_kb, kdf_threads, wrapped_vault_key
		FROM user_vaults
		WHERE user_id = $1::uuid
	`, uid).Scan(&meta.VaultEpoch, &meta.KeyGen, &pubKey, &salt, &meta.KDFTime, &meta.KDFMemoryKB, &meta.KDFThreads, &wrappedVK)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return syncproto.VaultMetadata{}, ErrVaultEpochMismatch
		}
		return syncproto.VaultMetadata{}, fmt.Errorf("load vault for ratchet: %w", err)
	}
	if meta.VaultEpoch != req.VaultEpoch {
		return syncproto.VaultMetadata{}, ErrVaultEpochMismatch
	}
	if meta.KeyGen < 1 {
		return syncproto.VaultMetadata{}, fmt.Errorf("%w: vault is not forward-secure v2", ErrInvalidInput)
	}
	if meta.KeyGen != req.ExpectedKeyGen {
		return syncproto.VaultMetadata{}, &StaleKeyGenError{CurrentKeyGen: meta.KeyGen}
	}

	rows, err := tx.Query(ctx, `
		SELECT entity_type, entity_id, server_seq, (dek_wrap IS NOT NULL)
		FROM sync_entities
		WHERE user_id = $1::uuid AND deleted_at IS NULL
	`, uid)
	if err != nil {
		return syncproto.VaultMetadata{}, fmt.Errorf("query alive entities for ratchet: %w", err)
	}
	aliveCount := 0
	for rows.Next() {
		var et, eid string
		var seq int64
		var hasDek bool
		if err := rows.Scan(&et, &eid, &seq, &hasDek); err != nil {
			rows.Close()
			return syncproto.VaultMetadata{}, fmt.Errorf("scan alive entity for ratchet: %w", err)
		}
		aliveCount++
		upd, found := seenUpd[entityKey{entityType: et, entityID: eid}]
		if !found || upd.ExpectedSeq != seq || !hasDek {
			rows.Close()
			return syncproto.VaultMetadata{}, ErrRatchetConflict
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return syncproto.VaultMetadata{}, fmt.Errorf("iterate alive entities for ratchet: %w", err)
	}
	rows.Close()

	if aliveCount != len(seenUpd) {
		return syncproto.VaultMetadata{}, ErrRatchetConflict
	}

	if len(req.Items) > 0 {
		var batch pgx.Batch
		for _, upd := range req.Items {
			batch.Queue(`
				UPDATE sync_entities
				SET dek_wrap = $1
				WHERE user_id = $2::uuid AND entity_type = $3 AND entity_id = $4 AND server_seq = $5 AND deleted_at IS NULL
			`, upd.NewDekWrap, uid, upd.EntityType, upd.EntityID, upd.ExpectedSeq)
		}
		br := tx.SendBatch(ctx, &batch)
		for i := 0; i < batch.Len(); i++ {
			tag, execErr := br.Exec()
			if execErr != nil {
				_ = br.Close()
				return syncproto.VaultMetadata{}, fmt.Errorf("exec ratchet header update: %w", execErr)
			}
			if tag.RowsAffected() != 1 {
				_ = br.Close()
				return syncproto.VaultMetadata{}, ErrRatchetConflict
			}
		}
		if err := br.Close(); err != nil {
			return syncproto.VaultMetadata{}, fmt.Errorf("close ratchet header batch: %w", err)
		}
	}

	if _, err := tx.Exec(ctx, `
		UPDATE user_vaults
		SET key_gen = $2, wrapped_chain_key = $3, updated_at = $4
		WHERE user_id = $1::uuid
	`, uid, req.NewKeyGen, req.WrappedChainKey, nowMs); err != nil {
		return syncproto.VaultMetadata{}, fmt.Errorf("update ratcheted user_vaults: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return syncproto.VaultMetadata{}, fmt.Errorf("commit ratchet vault tx: %w", err)
	}

	meta.Initialized = true
	meta.KeyGen = req.NewKeyGen
	meta.VaultPubKey = bytes.Clone(pubKey)
	meta.VaultSalt = bytes.Clone(salt)
	meta.WrappedVaultKey = bytes.Clone(wrappedVK)
	meta.WrappedChainKey = bytes.Clone(req.WrappedChainKey)
	return meta, nil
}

func (r *PostgresRepo) PrepareBlobUploads(
	ctx context.Context,
	userID string,
	vaultEpoch int,
	items []syncproto.PresignUploadItem,
	nowMs int64,
) (*PrepareBlobsResult, error) {
	uid, ok := parseLookupUserID(userID)
	if !ok {
		return nil, ErrUserNotFound
	}
	nowMs = resolveNowMs(nowMs)

	seenInReq := make(map[string]syncproto.PresignUploadItem, len(items))
	uniqueOrder := make([]string, 0, len(items))
	for _, it := range items {
		if !isValidBlobID(it.BlobID) || !isValidBlobKind(it.Kind) || it.CipherBytes <= 0 {
			return nil, fmt.Errorf("%w: invalid blob upload item %q", ErrInvalidInput, it.BlobID)
		}
		if prev, dup := seenInReq[it.BlobID]; dup {
			if prev.Kind != it.Kind || prev.CipherBytes != it.CipherBytes {
				return nil, fmt.Errorf("%w: conflicting duplicate blobId %q in batch", ErrInvalidInput, it.BlobID)
			}
			continue
		}
		seenInReq[it.BlobID] = it
		uniqueOrder = append(uniqueOrder, it.BlobID)
	}

	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin prepare blob uploads tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var quotaBytes, usedBytes int64
	if err := tx.QueryRow(ctx, `SELECT quota_bytes, used_bytes FROM users WHERE id = $1::uuid FOR UPDATE`, uid).Scan(&quotaBytes, &usedBytes); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrUserNotFound
		}
		return nil, fmt.Errorf("lock user for prepare blob uploads: %w", err)
	}

	var dbEpoch int
	if err := tx.QueryRow(ctx, `SELECT vault_epoch FROM user_vaults WHERE user_id = $1::uuid`, uid).Scan(&dbEpoch); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrVaultEpochMismatch
		}
		return nil, fmt.Errorf("query vault epoch for prepare blob uploads: %w", err)
	}
	if dbEpoch != vaultEpoch {
		return nil, ErrVaultEpochMismatch
	}

	if len(items) == 0 {
		if err := tx.Commit(ctx); err != nil {
			return nil, fmt.Errorf("commit empty prepare blob uploads tx: %w", err)
		}
		return &PrepareBlobsResult{
			Items:      []PreparedBlobItem{},
			UsedBytes:  usedBytes,
			QuotaBytes: quotaBytes,
		}, nil
	}

	activePendingCutoff := nowMs - PendingQuotaWindow.Milliseconds()

	rows, err := tx.Query(ctx, `
		SELECT blob_id, vault_epoch, kind, cipher_bytes, s3_key, status, created_at, updated_at
		FROM sync_blobs
		WHERE user_id = $1::uuid
		  AND (blob_id = ANY($2::text[]) OR (status = 'pending' AND updated_at > $3::bigint))
	`, uid, uniqueOrder, activePendingCutoff)
	if err != nil {
		return nil, fmt.Errorf("query existing blobs for prepare: %w", err)
	}
	existingByID := make(map[string]SyncBlob)
	var otherActivePendingBytes int64
	pendingOverflow := false
	for rows.Next() {
		var b SyncBlob
		b.UserID = uid
		if err := rows.Scan(&b.BlobID, &b.VaultEpoch, &b.Kind, &b.CipherBytes, &b.S3Key, &b.Status, &b.CreatedAt, &b.UpdatedAt); err != nil {
			rows.Close()
			return nil, fmt.Errorf("scan existing blob: %w", err)
		}
		if _, inReq := seenInReq[b.BlobID]; inReq {
			existingByID[b.BlobID] = b
		} else if b.Status == BlobStatusPending && b.UpdatedAt > activePendingCutoff {
			if nextPending, ok := addInt64Checked(otherActivePendingBytes, b.CipherBytes); ok {
				otherActivePendingBytes = nextPending
			} else {
				pendingOverflow = true
			}
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, fmt.Errorf("iterate existing blobs: %w", err)
	}
	rows.Close()
	if pendingOverflow {
		return nil, ErrQuotaExceeded
	}

	var batchUploadBytes int64
	var staleReadyReclaim int64
	for _, bid := range uniqueOrder {
		reqItem := seenInReq[bid]
		existing, found := existingByID[bid]
		if found && existing.Status == BlobStatusReady && existing.VaultEpoch == vaultEpoch {
			continue
		}
		if found && existing.Status == BlobStatusReady && existing.VaultEpoch != vaultEpoch {
			if nextReclaim, ok := addInt64Checked(staleReadyReclaim, existing.CipherBytes); ok {
				staleReadyReclaim = nextReclaim
			} else {
				staleReadyReclaim = math.MaxInt64
			}
		}
		if reqItem.CipherBytes > quotaBytes {
			return nil, ErrQuotaExceeded
		}
		nextBatch, ok := addInt64Checked(batchUploadBytes, reqItem.CipherBytes)
		if !ok {
			return nil, ErrQuotaExceeded
		}
		batchUploadBytes = nextBatch
	}

	effectiveUsed := max(0, usedBytes-staleReadyReclaim)
	if exceedsQuota(quotaBytes, effectiveUsed, otherActivePendingBytes, batchUploadBytes) {
		return nil, ErrQuotaExceeded
	}

	var batch pgx.Batch
	if staleReadyReclaim > 0 {
		usedBytes = effectiveUsed
		batch.Queue(`UPDATE users SET used_bytes = $2, updated_at = $3 WHERE id = $1::uuid`, uid, usedBytes, nowMs)
	}

	preparedByID := make(map[string]PreparedBlobItem, len(uniqueOrder))
	var replacedS3Keys []string

	for _, bid := range uniqueOrder {
		reqItem := seenInReq[bid]
		existing, found := existingByID[bid]

		if found && existing.Status == BlobStatusReady && existing.VaultEpoch == vaultEpoch {
			batch.Queue(`UPDATE sync_blobs SET updated_at = $3 WHERE user_id = $1::uuid AND blob_id = $2`, uid, bid, nowMs)
			preparedByID[bid] = PreparedBlobItem{
				BlobID:      bid,
				Kind:        existing.Kind,
				CipherBytes: existing.CipherBytes,
				Exists:      true,
				S3Key:       existing.S3Key,
			}
			continue
		}

		if found &&
			existing.Status == BlobStatusPending &&
			existing.UpdatedAt > activePendingCutoff &&
			existing.VaultEpoch == vaultEpoch &&
			existing.Kind == reqItem.Kind &&
			existing.CipherBytes == reqItem.CipherBytes {
			batch.Queue(`UPDATE sync_blobs SET updated_at = $3 WHERE user_id = $1::uuid AND blob_id = $2`, uid, bid, nowMs)
			preparedByID[bid] = PreparedBlobItem{
				BlobID:      bid,
				Kind:        reqItem.Kind,
				CipherBytes: reqItem.CipherBytes,
				Exists:      false,
				S3Key:       existing.S3Key,
			}
			continue
		}

		newKey := buildUploadS3Key(uid, vaultEpoch, reqItem.Kind, bid)
		if found && existing.S3Key != "" {
			replacedS3Keys = append(replacedS3Keys, existing.S3Key)
		}
		batch.Queue(`
			INSERT INTO sync_blobs (
				user_id, blob_id, vault_epoch, kind, cipher_bytes, s3_key, status, created_at, updated_at
			) VALUES ($1::uuid, $2, $3, $4, $5, $6, 'pending', $7, $7)
			ON CONFLICT (user_id, blob_id) DO UPDATE SET
				vault_epoch  = EXCLUDED.vault_epoch,
				kind         = EXCLUDED.kind,
				cipher_bytes = EXCLUDED.cipher_bytes,
				s3_key       = EXCLUDED.s3_key,
				status       = 'pending',
				updated_at   = EXCLUDED.updated_at
		`, uid, bid, vaultEpoch, reqItem.Kind, reqItem.CipherBytes, newKey, nowMs)

		preparedByID[bid] = PreparedBlobItem{
			BlobID:      bid,
			Kind:        reqItem.Kind,
			CipherBytes: reqItem.CipherBytes,
			Exists:      false,
			S3Key:       newKey,
		}
	}

	if batch.Len() > 0 {
		br := tx.SendBatch(ctx, &batch)
		for i := 0; i < batch.Len(); i++ {
			if _, err := br.Exec(); err != nil {
				_ = br.Close()
				return nil, fmt.Errorf("exec prepare blob batch: %w", err)
			}
		}
		if err := br.Close(); err != nil {
			return nil, fmt.Errorf("close prepare blob batch: %w", err)
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit prepare blob uploads tx: %w", err)
	}

	outItems := make([]PreparedBlobItem, len(items))
	for i, it := range items {
		outItems[i] = preparedByID[it.BlobID]
	}

	return &PrepareBlobsResult{
		Items:          outItems,
		ReplacedS3Keys: replacedS3Keys,
		UsedBytes:      usedBytes,
		QuotaBytes:     quotaBytes,
	}, nil
}

func (r *PostgresRepo) GetBlobsByIDs(ctx context.Context, userID string, vaultEpoch int, blobIDs []string) ([]SyncBlob, error) {
	uid, ok := parseLookupUserID(userID)
	if !ok {
		return nil, ErrUserNotFound
	}
	deduped := dedupeNonEmptyStrings(blobIDs)

	var dbEpoch int
	err := r.pool.QueryRow(ctx, `
		SELECT COALESCE(v.vault_epoch, 0)
		FROM users u
		LEFT JOIN user_vaults v ON v.user_id = u.id
		WHERE u.id = $1::uuid
	`, uid).Scan(&dbEpoch)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrUserNotFound
		}
		return nil, fmt.Errorf("check user vault for get blobs: %w", err)
	}
	if dbEpoch == 0 || dbEpoch != vaultEpoch {
		return nil, ErrVaultEpochMismatch
	}
	if len(deduped) == 0 {
		return []SyncBlob{}, nil
	}

	rows, err := r.pool.Query(ctx, `
		SELECT user_id::text, blob_id, vault_epoch, kind, cipher_bytes, s3_key, status, created_at, updated_at
		FROM sync_blobs
		WHERE user_id = $1::uuid AND vault_epoch = $2::int AND blob_id = ANY($3::text[])
	`, uid, vaultEpoch, deduped)
	if err != nil {
		return nil, fmt.Errorf("query blobs by ids: %w", err)
	}
	defer rows.Close()

	out := make([]SyncBlob, 0, len(deduped))
	for rows.Next() {
		var b SyncBlob
		if err := rows.Scan(&b.UserID, &b.BlobID, &b.VaultEpoch, &b.Kind, &b.CipherBytes, &b.S3Key, &b.Status, &b.CreatedAt, &b.UpdatedAt); err != nil {
			return nil, fmt.Errorf("scan sync_blob: %w", err)
		}
		out = append(out, b)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate sync_blobs: %w", err)
	}
	return out, nil
}

func (r *PostgresRepo) DeletePendingBlob(ctx context.Context, userID, blobID, s3Key string) error {
	uid, ok := parseLookupUserID(userID)
	if !ok {
		return ErrUserNotFound
	}
	if blobID == "" || s3Key == "" {
		return nil
	}
	_, err := r.pool.Exec(ctx, `
		DELETE FROM sync_blobs
		WHERE user_id = $1::uuid AND blob_id = $2 AND status = 'pending' AND s3_key = $3
	`, uid, blobID, s3Key)
	if err != nil {
		return fmt.Errorf("delete pending blob: %w", err)
	}
	return nil
}

func (r *PostgresRepo) ConfirmBlobUploads(
	ctx context.Context,
	userID string,
	vaultEpoch int,
	blobIDs []string,
	nowMs int64,
) (*ConfirmBlobsResult, error) {
	uid, ok := parseLookupUserID(userID)
	if !ok {
		return nil, ErrUserNotFound
	}
	nowMs = resolveNowMs(nowMs)
	deduped := dedupeNonEmptyStrings(blobIDs)

	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin confirm blobs tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var quotaBytes, usedBytes int64
	if err := tx.QueryRow(ctx, `SELECT quota_bytes, used_bytes FROM users WHERE id = $1::uuid FOR UPDATE`, uid).Scan(&quotaBytes, &usedBytes); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrUserNotFound
		}
		return nil, fmt.Errorf("lock user for confirm blobs: %w", err)
	}

	var dbEpoch int
	if err := tx.QueryRow(ctx, `SELECT vault_epoch FROM user_vaults WHERE user_id = $1::uuid`, uid).Scan(&dbEpoch); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrVaultEpochMismatch
		}
		return nil, fmt.Errorf("query vault epoch for confirm blobs: %w", err)
	}
	if dbEpoch != vaultEpoch {
		return nil, ErrVaultEpochMismatch
	}
	if len(deduped) == 0 {
		if err := tx.Commit(ctx); err != nil {
			return nil, fmt.Errorf("commit empty confirm blobs tx: %w", err)
		}
		return &ConfirmBlobsResult{UsedBytes: usedBytes, QuotaBytes: quotaBytes}, nil
	}

	rows, err := tx.Query(ctx, `
		SELECT blob_id, cipher_bytes, status
		FROM sync_blobs
		WHERE user_id = $1::uuid AND vault_epoch = $2::int AND blob_id = ANY($3::text[])
		FOR UPDATE
	`, uid, vaultEpoch, deduped)
	if err != nil {
		return nil, fmt.Errorf("query blobs for confirm: %w", err)
	}
	foundSet := make(map[string]struct{}, len(deduped))
	var addedBytes int64
	addedOverflow := false
	var pendingIDs []string
	for rows.Next() {
		var bid, status string
		var sz int64
		if err := rows.Scan(&bid, &sz, &status); err != nil {
			rows.Close()
			return nil, fmt.Errorf("scan blob for confirm: %w", err)
		}
		foundSet[bid] = struct{}{}
		if status == BlobStatusPending {
			if sz > quotaBytes {
				addedOverflow = true
			} else if nextAdded, ok := addInt64Checked(addedBytes, sz); ok {
				addedBytes = nextAdded
			} else {
				addedOverflow = true
			}
			pendingIDs = append(pendingIDs, bid)
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, fmt.Errorf("iterate blobs for confirm: %w", err)
	}
	rows.Close()

	if len(foundSet) < len(deduped) {
		missing := make(map[string]struct{})
		for _, bid := range deduped {
			if _, ok := foundSet[bid]; !ok {
				missing[bid] = struct{}{}
			}
		}
		return nil, &MissingBlobsError{MissingBlobIDs: sortedKeys(missing)}
	}

	if addedOverflow {
		return nil, ErrQuotaExceeded
	}
	var newUsedBytes int64
	if addedBytes > 0 {
		sumUsed, ok := addInt64Checked(usedBytes, addedBytes)
		if !ok || sumUsed > quotaBytes {
			return nil, ErrQuotaExceeded
		}
		newUsedBytes = sumUsed
	}

	if len(pendingIDs) > 0 {
		if _, err := tx.Exec(ctx, `
			UPDATE sync_blobs
			SET status = 'ready', updated_at = $3::bigint
			WHERE user_id = $1::uuid AND blob_id = ANY($2::text[]) AND status = 'pending'
		`, uid, pendingIDs, nowMs); err != nil {
			return nil, fmt.Errorf("transition pending blobs to ready: %w", err)
		}
		usedBytes = newUsedBytes
		if _, err := tx.Exec(ctx, `
			UPDATE users
			SET used_bytes = $2::bigint, updated_at = $3::bigint
			WHERE id = $1::uuid
		`, uid, usedBytes, nowMs); err != nil {
			return nil, fmt.Errorf("increment user used_bytes: %w", err)
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit confirm blobs tx: %w", err)
	}
	return &ConfirmBlobsResult{
		UsedBytes:  usedBytes,
		QuotaBytes: quotaBytes,
	}, nil
}

func (r *PostgresRepo) GetDownloadBlobs(ctx context.Context, userID string, vaultEpoch int, blobIDs []string) (map[string]string, error) {
	uid, ok := parseLookupUserID(userID)
	if !ok {
		return nil, ErrUserNotFound
	}
	deduped := dedupeNonEmptyStrings(blobIDs)

	var dbEpoch int
	err := r.pool.QueryRow(ctx, `
		SELECT COALESCE(v.vault_epoch, 0)
		FROM users u
		LEFT JOIN user_vaults v ON v.user_id = u.id
		WHERE u.id = $1::uuid
	`, uid).Scan(&dbEpoch)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrUserNotFound
		}
		return nil, fmt.Errorf("check user vault for download blobs: %w", err)
	}
	if dbEpoch == 0 || dbEpoch != vaultEpoch {
		return nil, ErrVaultEpochMismatch
	}

	out := make(map[string]string, len(deduped))
	if len(deduped) == 0 {
		return out, nil
	}

	rows, err := r.pool.Query(ctx, `
		SELECT blob_id, s3_key
		FROM sync_blobs
		WHERE user_id = $1::uuid AND vault_epoch = $2::int AND status = 'ready' AND blob_id = ANY($3::text[])
	`, uid, vaultEpoch, deduped)
	if err != nil {
		return nil, fmt.Errorf("query ready download blobs: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var bid, s3Key string
		if err := rows.Scan(&bid, &s3Key); err != nil {
			return nil, fmt.Errorf("scan download blob: %w", err)
		}
		out[bid] = s3Key
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate download blobs: %w", err)
	}
	return out, nil
}

func (r *PostgresRepo) PushEntities(
	ctx context.Context,
	userID, originDeviceID string,
	vaultEpoch int,
	items []syncproto.PushEntityItem,
) (*PushResult, error) {
	uid, ok := parseLookupUserID(userID)
	if !ok {
		return nil, ErrUserNotFound
	}
	devID := strings.TrimSpace(originDeviceID)
	if devID == "" {
		return nil, fmt.Errorf("%w: originDeviceID is required", ErrInvalidInput)
	}

	requiredBlobsMap := make(map[string]struct{})
	lookupTypes := make([]string, 0, len(items))
	lookupIDs := make([]string, 0, len(items))
	seenKeys := make(map[entityKey]struct{}, len(items))

	for _, it := range items {
		if !isValidEntityType(it.EntityType) || strings.TrimSpace(it.EntityID) == "" {
			return nil, fmt.Errorf("%w: invalid entity (%q, %q)", ErrInvalidInput, it.EntityType, it.EntityID)
		}
		ek := entityKey{entityType: it.EntityType, entityID: it.EntityID}
		if _, seen := seenKeys[ek]; !seen {
			seenKeys[ek] = struct{}{}
			lookupTypes = append(lookupTypes, it.EntityType)
			lookupIDs = append(lookupIDs, it.EntityID)
		}
		if it.DeletedAt == nil {
			for _, bid := range it.BlobIDs {
				if !isValidBlobID(bid) {
					return nil, fmt.Errorf("%w: invalid blobId %q in entity %q", ErrInvalidInput, bid, it.EntityID)
				}
				requiredBlobsMap[bid] = struct{}{}
			}
		}
	}

	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin push entities tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var quotaBytes, usedBytes int64
	if err := tx.QueryRow(ctx, `SELECT quota_bytes, used_bytes FROM users WHERE id = $1::uuid FOR UPDATE`, uid).Scan(&quotaBytes, &usedBytes); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrUserNotFound
		}
		return nil, fmt.Errorf("lock user for push entities: %w", err)
	}

	var dbEpoch, dbKeyGen int
	if err := tx.QueryRow(ctx, `SELECT vault_epoch, key_gen FROM user_vaults WHERE user_id = $1::uuid`, uid).Scan(&dbEpoch, &dbKeyGen); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrVaultEpochMismatch
		}
		return nil, fmt.Errorf("query vault epoch for push entities: %w", err)
	}
	if dbEpoch != vaultEpoch {
		return nil, ErrVaultEpochMismatch
	}
	if dbKeyGen >= 1 {
		for _, it := range items {
			if it.DeletedAt != nil {
				continue
			}
			_, _, _, itemGen, splitErr := crypto.SplitEntityEnvelopeV2(it.Ciphertext)
			if splitErr != nil || itemGen != dbKeyGen {
				return nil, &StaleKeyGenError{CurrentKeyGen: dbKeyGen}
			}
		}
	}

	if len(requiredBlobsMap) > 0 {
		reqBlobSlice := sortedKeys(requiredBlobsMap)
		rows, err := tx.Query(ctx, `
			SELECT blob_id
			FROM sync_blobs
			WHERE user_id = $1::uuid AND vault_epoch = $2::int AND status = 'ready' AND blob_id = ANY($3::text[])
		`, uid, vaultEpoch, reqBlobSlice)
		if err != nil {
			return nil, fmt.Errorf("verify ready blobs for push: %w", err)
		}
		readySet := make(map[string]struct{}, len(reqBlobSlice))
		for rows.Next() {
			var bid string
			if err := rows.Scan(&bid); err != nil {
				rows.Close()
				return nil, fmt.Errorf("scan ready blob id: %w", err)
			}
			readySet[bid] = struct{}{}
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, fmt.Errorf("iterate ready blob ids: %w", err)
		}
		rows.Close()

		if len(readySet) < len(reqBlobSlice) {
			missing := make(map[string]struct{})
			for _, bid := range reqBlobSlice {
				if _, ok := readySet[bid]; !ok {
					missing[bid] = struct{}{}
				}
			}
			return nil, &MissingBlobsError{MissingBlobIDs: sortedKeys(missing)}
		}
	}

	if len(items) == 0 {
		if err := tx.Commit(ctx); err != nil {
			return nil, fmt.Errorf("commit empty push tx: %w", err)
		}
		return &PushResult{
			MaxSeq:     0,
			UsedBytes:  usedBytes,
			QuotaBytes: quotaBytes,
		}, nil
	}

	existingMap := make(map[entityKey]*syncproto.SyncEntity, len(lookupTypes))
	existRows, err := tx.Query(ctx, `
		SELECT entity_type, entity_id, vault_epoch, dek_wrap, ciphertext, blob_ids,
		       client_updated_at, deleted_at, origin_device_id, server_seq
		FROM sync_entities
		WHERE user_id = $1::uuid
		  AND (entity_type, entity_id) IN (
		      SELECT * FROM UNNEST($2::text[], $3::text[])
		  )
	`, uid, lookupTypes, lookupIDs)
	if err != nil {
		return nil, fmt.Errorf("preload existing entities: %w", err)
	}
	for existRows.Next() {
		ent, err := scanSyncEntityRow(existRows)
		if err != nil {
			existRows.Close()
			return nil, err
		}
		existingMap[entityKey{entityType: ent.EntityType, entityID: ent.EntityID}] = &ent
	}
	if err := existRows.Err(); err != nil {
		existRows.Close()
		return nil, fmt.Errorf("iterate existing entities: %w", err)
	}
	existRows.Close()

	// 第一遍预判胜负条数，以便一次性申请严格连续的 server_seq。
	type simMeta struct {
		seq       int64
		updatedAt int64
		deviceID  string
	}
	simMap := make(map[entityKey]simMeta, len(existingMap))
	for ek, ent := range existingMap {
		simMap[ek] = simMeta{updatedAt: ent.ClientUpdatedAt, deviceID: ent.OriginDeviceID, seq: ent.ServerSeq}
	}
	winCount := 0
	accepted := make([]bool, len(items))
	for i, it := range items {
		ek := entityKey{entityType: it.EntityType, entityID: it.EntityID}
		if cur, found := simMap[ek]; found && !pushWins(it, devID, cur.updatedAt, cur.deviceID, cur.seq) {
			continue
		}
		accepted[i] = true
		winCount++
		// A later conditional write in this batch cannot have observed this write.
		simMap[ek] = simMeta{updatedAt: it.ClientUpdatedAt, deviceID: devID, seq: math.MaxInt64}
	}

	var seqs []int64
	if winCount > 0 {
		seqs = make([]int64, 0, winCount)
		seqRows, err := tx.Query(ctx, `SELECT nextval('sync_global_seq') FROM generate_series(1, $1::int)`, winCount)
		if err != nil {
			return nil, fmt.Errorf("allocate global seq batch: %w", err)
		}
		for seqRows.Next() {
			var s int64
			if err := seqRows.Scan(&s); err != nil {
				seqRows.Close()
				return nil, fmt.Errorf("scan allocated seq: %w", err)
			}
			seqs = append(seqs, s)
		}
		if err := seqRows.Err(); err != nil {
			seqRows.Close()
			return nil, fmt.Errorf("iterate allocated seqs: %w", err)
		}
		seqRows.Close()
	}

	var batch pgx.Batch
	var maxSeq int64
	var conflicts []syncproto.SyncEntity
	seqIdx := 0

	for i, it := range items {
		ek := entityKey{entityType: it.EntityType, entityID: it.EntityID}
		if !accepted[i] {
			conflicts = append(conflicts, cloneSyncEntity(*existingMap[ek]))
			continue
		}

		seq := seqs[seqIdx]
		seqIdx++
		maxSeq = seq

		var dekWrapParam, bodySHA256Param, cipherParam, fullCipher []byte
		dbBlobIDs := []string{}
		var entityBlobIDs []string
		var delCopy *int64

		if it.DeletedAt != nil {
			delCopy = cloneInt64Ptr(it.DeletedAt)
		} else {
			if len(it.Ciphertext) > 0 {
				fullCipher = bytes.Clone(it.Ciphertext)
				if fullCipher[0] == crypto.CipherVersionV2 {
					hdr, body, bodySHA, _, splitErr := crypto.SplitEntityEnvelopeV2(fullCipher)
					if splitErr != nil {
						return nil, fmt.Errorf("%w: %v", ErrInvalidInput, splitErr)
					}
					dekWrapParam = hdr
					bodySHA256Param = bodySHA
					cipherParam = body
				} else {
					cipherParam = fullCipher
				}
			}
			deduped := dedupeNonEmptyStrings(it.BlobIDs)
			dbBlobIDs = deduped
			if len(deduped) > 0 {
				entityBlobIDs = deduped
			}
		}

		batch.Queue(`
			INSERT INTO sync_entities (
				user_id, entity_type, entity_id, vault_epoch, dek_wrap, body_sha256, ciphertext, blob_ids,
				client_updated_at, deleted_at, origin_device_id, server_seq
			) VALUES ($1::uuid, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)
			ON CONFLICT (user_id, entity_type, entity_id) DO UPDATE SET
				vault_epoch       = EXCLUDED.vault_epoch,
				dek_wrap          = EXCLUDED.dek_wrap,
				body_sha256       = EXCLUDED.body_sha256,
				ciphertext        = EXCLUDED.ciphertext,
				blob_ids          = EXCLUDED.blob_ids,
				client_updated_at = EXCLUDED.client_updated_at,
				deleted_at        = EXCLUDED.deleted_at,
				origin_device_id  = EXCLUDED.origin_device_id,
				server_seq        = EXCLUDED.server_seq
		`, uid, it.EntityType, it.EntityID, vaultEpoch, dekWrapParam, bodySHA256Param, cipherParam, dbBlobIDs, it.ClientUpdatedAt, delCopy, devID, seq)

		existingMap[ek] = &syncproto.SyncEntity{
			EntityType:      it.EntityType,
			EntityID:        it.EntityID,
			VaultEpoch:      vaultEpoch,
			Ciphertext:      fullCipher,
			BlobIDs:         entityBlobIDs,
			ClientUpdatedAt: it.ClientUpdatedAt,
			DeletedAt:       delCopy,
			OriginDeviceID:  devID,
			ServerSeq:       seq,
		}
	}

	if batch.Len() > 0 {
		br := tx.SendBatch(ctx, &batch)
		for i := 0; i < batch.Len(); i++ {
			if _, err := br.Exec(); err != nil {
				_ = br.Close()
				return nil, fmt.Errorf("exec push upsert batch: %w", err)
			}
		}
		if err := br.Close(); err != nil {
			return nil, fmt.Errorf("close push upsert batch: %w", err)
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit push entities tx: %w", err)
	}

	return &PushResult{
		MaxSeq:     maxSeq,
		Conflicts:  conflicts,
		UsedBytes:  usedBytes,
		QuotaBytes: quotaBytes,
	}, nil
}

func (r *PostgresRepo) PullChanges(
	ctx context.Context,
	userID string,
	vaultEpoch int,
	afterSeq int64,
	limit int,
	opts syncproto.PullOptions,
) (*PullResult, error) {
	uid, ok := parseLookupUserID(userID)
	if !ok {
		return nil, ErrUserNotFound
	}
	if afterSeq < 0 {
		afterSeq = 0
	}
	limit = normalizePullLimit(limit)
	excludeDev := strings.TrimSpace(opts.ExcludeDeviceID)

	tx, err := r.pool.BeginTx(ctx, pgx.TxOptions{
		IsoLevel:   pgx.RepeatableRead,
		AccessMode: pgx.ReadOnly,
	})
	if err != nil {
		return nil, fmt.Errorf("begin repeatable-read pull tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var quotaBytes, usedBytes int64
	var dbEpoch, dbKeyGen int
	err = tx.QueryRow(ctx, `
		SELECT u.quota_bytes, u.used_bytes, COALESCE(v.vault_epoch, 0), COALESCE(v.key_gen, 0)
		FROM users u
		LEFT JOIN user_vaults v ON v.user_id = u.id
		WHERE u.id = $1::uuid
	`, uid).Scan(&quotaBytes, &usedBytes, &dbEpoch, &dbKeyGen)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrUserNotFound
		}
		return nil, fmt.Errorf("query user & vault in pull snapshot: %w", err)
	}
	if dbEpoch == 0 || dbEpoch != vaultEpoch {
		return nil, ErrVaultEpochMismatch
	}

	var minRetainedSeq, highSeq int64
	if err := tx.QueryRow(ctx, `
		SELECT
			COALESCE((SELECT value::bigint FROM server_meta WHERE key = 'min_retained_seq'), 0),
			COALESCE((SELECT MAX(server_seq) FROM sync_entities WHERE user_id = $1::uuid), 0)
	`, uid).Scan(&minRetainedSeq, &highSeq); err != nil {
		return nil, fmt.Errorf("query snapshot seq bounds: %w", err)
	}

	if opts.Snapshot == "" && afterSeq > 0 && afterSeq < minRetainedSeq {
		_ = tx.Commit(ctx)
		return &PullResult{
			Items:          []syncproto.SyncEntity{},
			ResetRequired:  true,
			MinRetainedSeq: minRetainedSeq,
			HighSeq:        highSeq,
			KeyGen:         dbKeyGen,
			UsedBytes:      usedBytes,
			QuotaBytes:     quotaBytes,
		}, nil
	}

	if afterSeq == 0 {
		excludeDev = ""
	}
	rows, err := tx.Query(ctx, `
		SELECT entity_type, entity_id, vault_epoch, dek_wrap, ciphertext, blob_ids,
		       client_updated_at, deleted_at, origin_device_id, server_seq
		FROM sync_entities
		WHERE user_id = $1::uuid AND server_seq > $2 AND server_seq <= $3
		  AND ($4::text = '' OR origin_device_id <> $4)
		  AND (NOT $5::boolean OR entity_type IN ('phrase_group', 'phrase_slot'))
		ORDER BY server_seq ASC LIMIT $6`,
		uid, afterSeq, highSeq, excludeDev, opts.Snapshot == syncproto.SnapshotPhrases, limit+1)
	if err != nil {
		return nil, fmt.Errorf("query sync_entities changes: %w", err)
	}

	items := make([]syncproto.SyncEntity, 0, limit+1)
	for rows.Next() {
		ent, err := scanSyncEntityRow(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		items = append(items, ent)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, fmt.Errorf("iterate sync_entities changes: %w", err)
	}
	rows.Close()

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit pull snapshot tx: %w", err)
	}

	hasMore := len(items) > limit
	if hasMore {
		items = items[:limit]
	}

	var nextSeq int64
	if hasMore {
		nextSeq = items[len(items)-1].ServerSeq
	} else {
		nextSeq = max(afterSeq, highSeq)
	}

	return &PullResult{
		Items:          items,
		NextSeq:        nextSeq,
		HasMore:        hasMore,
		ResetRequired:  false,
		MinRetainedSeq: minRetainedSeq,
		HighSeq:        highSeq,
		KeyGen:         dbKeyGen,
		UsedBytes:      usedBytes,
		QuotaBytes:     quotaBytes,
	}, nil
}

func scanSyncEntityRow(rows pgx.Rows) (syncproto.SyncEntity, error) {
	var ent syncproto.SyncEntity
	var dekWrap, cipher []byte
	var blobIDs []string
	if err := rows.Scan(
		&ent.EntityType,
		&ent.EntityID,
		&ent.VaultEpoch,
		&dekWrap,
		&cipher,
		&blobIDs,
		&ent.ClientUpdatedAt,
		&ent.DeletedAt,
		&ent.OriginDeviceID,
		&ent.ServerSeq,
	); err != nil {
		return syncproto.SyncEntity{}, fmt.Errorf("scan sync_entity: %w", err)
	}
	if len(dekWrap) > 0 {
		combined := make([]byte, 0, len(dekWrap)+len(cipher))
		combined = append(combined, dekWrap...)
		combined = append(combined, cipher...)
		ent.Ciphertext = combined
	} else if len(cipher) > 0 {
		ent.Ciphertext = bytes.Clone(cipher)
	}
	if len(blobIDs) > 0 {
		ent.BlobIDs = append([]string(nil), blobIDs...)
	}
	return ent, nil
}

func (r *PostgresRepo) RunGarbageCollection(ctx context.Context, p GCParams) (*GCResult, error) {
	nowMs, pendingCutoff, readyCutoff, tombstoneCutoff := normalizeGCParams(p)
	res := &GCResult{}

	// 先筛选存在待清理记录的候选用户集合，再逐个在 users FOR UPDATE 行级排他锁保护下串行清理，
	// 严格防止并发 PushEntities / ResetVault 下的过期快照误删存活关联或 40P01 锁顺序死锁。
	candRows, err := r.pool.Query(ctx, `
		SELECT DISTINCT uid FROM (
			SELECT user_id::text AS uid
			FROM sync_blobs
			WHERE (status = 'pending' AND updated_at < $1::bigint)
			   OR (status = 'ready' AND updated_at < $2::bigint)
			UNION
			SELECT user_id::text AS uid
			FROM sync_entities
			WHERE deleted_at IS NOT NULL AND deleted_at < $3::bigint
			UNION
			SELECT ci.user_id::text AS uid
			FROM sync_entities ci
			WHERE ci.entity_type = 'collection_item'
			  AND ci.deleted_at IS NULL
			  AND (
			      strpos(ci.entity_id, ':') <= 1
			      OR substring(ci.entity_id FROM strpos(ci.entity_id, ':') + 1) = ''
			      OR NOT EXISTS (
			          SELECT 1 FROM sync_entities col
			          WHERE col.user_id = ci.user_id
			            AND col.entity_type = 'collection'
			            AND col.entity_id = left(ci.entity_id, strpos(ci.entity_id, ':') - 1)
			            AND col.deleted_at IS NULL
			      )
			      OR NOT EXISTS (
			          SELECT 1 FROM sync_entities itm
			          WHERE itm.user_id = ci.user_id
			            AND itm.entity_type = 'clip_item'
			            AND itm.entity_id = substring(ci.entity_id FROM strpos(ci.entity_id, ':') + 1)
			            AND itm.deleted_at IS NULL
			      )
			  )
		) cand
		ORDER BY uid ASC
	`, pendingCutoff, readyCutoff, tombstoneCutoff)
	if err != nil {
		return nil, fmt.Errorf("query candidate users for gc: %w", err)
	}
	var candidateUsers []string
	for candRows.Next() {
		var uid string
		if err := candRows.Scan(&uid); err != nil {
			candRows.Close()
			return nil, fmt.Errorf("scan candidate user id: %w", err)
		}
		candidateUsers = append(candidateUsers, uid)
	}
	if err := candRows.Err(); err != nil {
		candRows.Close()
		return nil, fmt.Errorf("iterate candidate user ids: %w", err)
	}
	candRows.Close()

	for _, uid := range candidateUsers {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if err := r.gcSingleUser(ctx, uid, nowMs, pendingCutoff, readyCutoff, tombstoneCutoff, res); err != nil {
			return nil, err
		}
	}

	minSeq, err := r.GetMinRetainedSeq(ctx)
	if err != nil {
		return nil, err
	}
	res.MinRetainedSeq = minSeq
	return res, nil
}

func (r *PostgresRepo) gcSingleUser(
	ctx context.Context,
	uid string,
	nowMs, pendingCutoff, readyCutoff, tombstoneCutoff int64,
	res *GCResult,
) error {
	uTx, err := r.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin user %s gc tx: %w", uid, err)
	}
	defer func() { _ = uTx.Rollback(ctx) }()

	var curUsed int64
	if err := uTx.QueryRow(ctx, `SELECT used_bytes FROM users WHERE id = $1::uuid FOR UPDATE`, uid).Scan(&curUsed); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		return fmt.Errorf("lock user %s for gc: %w", uid, err)
	}

	var maxPurgedSeq int64
	tombCount := 0
	tombRows, err := uTx.Query(ctx, `
		DELETE FROM sync_entities
		WHERE user_id = $1::uuid
		  AND deleted_at IS NOT NULL
		  AND deleted_at < $2::bigint
		RETURNING server_seq
	`, uid, tombstoneCutoff)
	if err != nil {
		return fmt.Errorf("gc expired tombstones for user %s: %w", uid, err)
	}
	for tombRows.Next() {
		var seq int64
		if err := tombRows.Scan(&seq); err != nil {
			tombRows.Close()
			return fmt.Errorf("scan purged tombstone seq: %w", err)
		}
		tombCount++
		if seq > maxPurgedSeq {
			maxPurgedSeq = seq
		}
	}
	if err := tombRows.Err(); err != nil {
		tombRows.Close()
		return fmt.Errorf("iterate purged tombstone seqs: %w", err)
	}
	tombRows.Close()

	orphanLinkCount := 0
	orphanLinkRows, err := uTx.Query(ctx, `
		DELETE FROM sync_entities ci
		WHERE ci.user_id = $1::uuid
		  AND ci.entity_type = 'collection_item'
		  AND ci.deleted_at IS NULL
		  AND (
		      strpos(ci.entity_id, ':') <= 1
		      OR substring(ci.entity_id FROM strpos(ci.entity_id, ':') + 1) = ''
		      OR NOT EXISTS (
		          SELECT 1 FROM sync_entities col
		          WHERE col.user_id = ci.user_id
		            AND col.entity_type = 'collection'
		            AND col.entity_id = left(ci.entity_id, strpos(ci.entity_id, ':') - 1)
		            AND col.deleted_at IS NULL
		      )
		      OR NOT EXISTS (
		          SELECT 1 FROM sync_entities itm
		          WHERE itm.user_id = ci.user_id
		            AND itm.entity_type = 'clip_item'
		            AND itm.entity_id = substring(ci.entity_id FROM strpos(ci.entity_id, ':') + 1)
		            AND itm.deleted_at IS NULL
		      )
		  )
		RETURNING ci.server_seq
	`, uid)
	if err != nil {
		return fmt.Errorf("gc orphan collection_items for user %s: %w", uid, err)
	}
	for orphanLinkRows.Next() {
		var seq int64
		if err := orphanLinkRows.Scan(&seq); err != nil {
			orphanLinkRows.Close()
			return fmt.Errorf("scan orphan link seq: %w", err)
		}
		orphanLinkCount++
		if seq > maxPurgedSeq {
			maxPurgedSeq = seq
		}
	}
	if err := orphanLinkRows.Err(); err != nil {
		orphanLinkRows.Close()
		return fmt.Errorf("iterate orphan link seqs: %w", err)
	}
	orphanLinkRows.Close()

	if maxPurgedSeq > 0 {
		if _, err := uTx.Exec(ctx, `
			INSERT INTO server_meta (key, value)
			VALUES ('min_retained_seq', $1::text)
			ON CONFLICT (key) DO UPDATE
			SET value = GREATEST(server_meta.value::bigint, EXCLUDED.value::bigint)::text
		`, strconv.FormatInt(maxPurgedSeq, 10)); err != nil {
			return fmt.Errorf("advance min_retained_seq: %w", err)
		}
	}

	pendingCount := 0
	var userKeys []string
	pendRows, err := uTx.Query(ctx, `
		DELETE FROM sync_blobs
		WHERE user_id = $1::uuid
		  AND status = 'pending'
		  AND updated_at < $2::bigint
		RETURNING s3_key
	`, uid, pendingCutoff)
	if err != nil {
		return fmt.Errorf("gc expired pending blobs for user %s: %w", uid, err)
	}
	for pendRows.Next() {
		var s3Key string
		if err := pendRows.Scan(&s3Key); err != nil {
			pendRows.Close()
			return fmt.Errorf("scan expired pending s3_key: %w", err)
		}
		pendingCount++
		if s3Key != "" {
			userKeys = append(userKeys, s3Key)
		}
	}
	if err := pendRows.Err(); err != nil {
		pendRows.Close()
		return fmt.Errorf("iterate expired pending s3_keys: %w", err)
	}
	pendRows.Close()

	delRows, err := uTx.Query(ctx, `
		DELETE FROM sync_blobs b
		WHERE b.user_id = $1::uuid
		  AND b.status = 'ready'
		  AND b.updated_at < $2::bigint
		  AND NOT EXISTS (
		      SELECT 1 FROM sync_entities e
		      WHERE e.user_id = b.user_id
		        AND e.deleted_at IS NULL
		        AND b.blob_id = ANY(e.blob_ids)
		  )
		RETURNING b.cipher_bytes, b.s3_key
	`, uid, readyCutoff)
	if err != nil {
		return fmt.Errorf("delete orphan ready blobs for user %s: %w", uid, err)
	}

	var userReclaimed int64
	orphanBlobCount := 0
	for delRows.Next() {
		var sz int64
		var s3Key string
		if err := delRows.Scan(&sz, &s3Key); err != nil {
			delRows.Close()
			return fmt.Errorf("scan deleted orphan blob: %w", err)
		}
		orphanBlobCount++
		if nextReclaimed, ok := addInt64Checked(userReclaimed, sz); ok {
			userReclaimed = nextReclaimed
		} else {
			userReclaimed = math.MaxInt64
		}
		if s3Key != "" {
			userKeys = append(userKeys, s3Key)
		}
	}
	if err := delRows.Err(); err != nil {
		delRows.Close()
		return fmt.Errorf("iterate deleted orphan blobs: %w", err)
	}
	delRows.Close()

	if userReclaimed > 0 {
		if _, err := uTx.Exec(ctx, `
			UPDATE users
			SET used_bytes = GREATEST(0, used_bytes - $2::bigint), updated_at = $3::bigint
			WHERE id = $1::uuid
		`, uid, userReclaimed, nowMs); err != nil {
			return fmt.Errorf("refund user %s used_bytes: %w", uid, err)
		}
	}

	if err := uTx.Commit(ctx); err != nil {
		return fmt.Errorf("commit user %s gc tx: %w", uid, err)
	}

	res.PurgedTombstoneCount += tombCount
	res.OrphanLinkCount += orphanLinkCount
	res.ExpiredPendingCount += pendingCount
	res.OrphanBlobCount += orphanBlobCount
	if nextTotalReclaimed, ok := addInt64Checked(res.ReclaimedBytes, userReclaimed); ok {
		res.ReclaimedBytes = nextTotalReclaimed
	} else {
		res.ReclaimedBytes = math.MaxInt64
	}
	res.DeletedS3Keys = append(res.DeletedS3Keys, userKeys...)
	return nil
}

func (r *PostgresRepo) GetMinRetainedSeq(ctx context.Context) (int64, error) {
	var minSeq int64
	err := r.pool.QueryRow(ctx, `
		SELECT COALESCE((SELECT value::bigint FROM server_meta WHERE key = 'min_retained_seq'), 0)
	`).Scan(&minSeq)
	if err != nil {
		return 0, fmt.Errorf("get min_retained_seq: %w", err)
	}
	return minSeq, nil
}

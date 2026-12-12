package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strconv"
	"time"

	"clipgear/pkg/syncproto"
)

const (
	syncMetaUserSettingsJSON      = "user_settings_json"
	syncMetaUserSettingsUpdatedAt = "user_settings_updated_at"
	syncMetaUserSettingsOriginDev = "user_settings_origin_device_id"
)

func loadUserSettingsStateTx(ctx context.Context, tx *sql.Tx) (payload syncproto.UserSettingsPayload, updatedAt int64, originDev string, exists bool, err error) {
	rows, err := tx.QueryContext(ctx,
		`SELECT key, value FROM sync_meta WHERE key IN (?, ?, ?)`,
		syncMetaUserSettingsJSON, syncMetaUserSettingsUpdatedAt, syncMetaUserSettingsOriginDev,
	)
	if err != nil {
		return payload, 0, "", false, err
	}
	defer rows.Close()

	var rawJSON string
	for rows.Next() {
		var k, v string
		if scanErr := rows.Scan(&k, &v); scanErr != nil {
			return payload, 0, "", false, scanErr
		}
		switch k {
		case syncMetaUserSettingsJSON:
			rawJSON = v
		case syncMetaUserSettingsUpdatedAt:
			if n, convErr := strconv.ParseInt(v, 10, 64); convErr == nil {
				updatedAt = n
			}
		case syncMetaUserSettingsOriginDev:
			originDev = v
		}
	}
	if rowsErr := rows.Err(); rowsErr != nil {
		return payload, 0, "", false, rowsErr
	}
	if rawJSON != "" {
		if err := json.Unmarshal([]byte(rawJSON), &payload); err == nil {
			exists = true
		}
	}
	if payload.ByOS == nil {
		payload.ByOS = make(map[string]syncproto.OSSpecificSettings)
	}
	return payload, updatedAt, originDev, exists, nil
}

func saveUserSettingsStateTx(ctx context.Context, tx *sql.Tx, payload syncproto.UserSettingsPayload, updatedAt int64, originDev string) error {
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	for _, kv := range [][2]string{
		{syncMetaUserSettingsJSON, string(raw)},
		{syncMetaUserSettingsUpdatedAt, strconv.FormatInt(updatedAt, 10)},
		{syncMetaUserSettingsOriginDev, originDev},
	} {
		if err := putSyncMetaTx(ctx, tx, kv[0], kv[1]); err != nil {
			return err
		}
	}
	return nil
}

func normalizeStoredSyncOSKey(osKey string) string {
	switch osKey {
	case "windows":
		return "windows"
	case "linux":
		return "linux"
	default:
		return "darwin"
	}
}

func (s *SQLiteStore) RecordLocalSettingsChange(
	ctx context.Context,
	osKey string,
	common syncproto.CommonSyncedSettings,
	osPart syncproto.OSSpecificSettings,
	enqueueIfBound bool,
	nowMs int64,
) error {
	if nowMs <= 0 {
		nowMs = time.Now().UnixMilli()
	}
	osKey = normalizeStoredSyncOSKey(osKey)

	tx, err := s.writeDB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	payload, prevUpdated, prevDev, _, err := loadUserSettingsStateTx(ctx, tx)
	if err != nil {
		return err
	}
	payload.Common = common
	payload.ByOS[osKey] = osPart

	nextTs := monotonicNextTs(nowMs, prevUpdated)
	bound, boundDeviceID, err := getSyncBoundDeviceTx(ctx, tx)
	if err != nil {
		return err
	}
	devID := prevDev
	if bound && boundDeviceID != "" {
		devID = boundDeviceID
	}

	if err := saveUserSettingsStateTx(ctx, tx, payload, nextTs, devID); err != nil {
		return err
	}
	if bound && enqueueIfBound {
		if err := enqueueOutboxTx(ctx, tx, syncproto.EntityTypeUserSettings, syncproto.UserSettingsEntityID, nextTs); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *SQLiteStore) SeedInitialSettingsIfUnset(
	ctx context.Context,
	osKey string,
	common syncproto.CommonSyncedSettings,
	osPart syncproto.OSSpecificSettings,
	enqueueIfBound bool,
	nowMs int64,
) error {
	if nowMs <= 0 {
		nowMs = time.Now().UnixMilli()
	}
	osKey = normalizeStoredSyncOSKey(osKey)

	tx, err := s.writeDB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	payload, prevUpdated, _, exists, err := loadUserSettingsStateTx(ctx, tx)
	if err != nil {
		return err
	}
	bound, boundDeviceID, err := getSyncBoundDeviceTx(ctx, tx)
	if err != nil {
		return err
	}

	if exists && prevUpdated > 0 {
		if bound && enqueueIfBound {
			if err := enqueueOutboxTx(ctx, tx, syncproto.EntityTypeUserSettings, syncproto.UserSettingsEntityID, prevUpdated); err != nil {
				return err
			}
			return tx.Commit()
		}
		return nil
	}

	payload.Common = common
	payload.ByOS[osKey] = osPart
	if err := saveUserSettingsStateTx(ctx, tx, payload, nowMs, boundDeviceID); err != nil {
		return err
	}
	if bound && enqueueIfBound {
		if err := enqueueOutboxTx(ctx, tx, syncproto.EntityTypeUserSettings, syncproto.UserSettingsEntityID, nowMs); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *SQLiteStore) GetStoredUserSettings(ctx context.Context) (*syncproto.UserSettingsPayload, int64, error) {
	rows, err := s.readDB.QueryContext(ctx,
		`SELECT key, value FROM sync_meta WHERE key IN (?, ?)`,
		syncMetaUserSettingsJSON, syncMetaUserSettingsUpdatedAt,
	)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	var rawJSON string
	var updatedAt int64
	for rows.Next() {
		var k, v string
		if scanErr := rows.Scan(&k, &v); scanErr != nil {
			return nil, 0, scanErr
		}
		switch k {
		case syncMetaUserSettingsJSON:
			rawJSON = v
		case syncMetaUserSettingsUpdatedAt:
			if n, convErr := strconv.ParseInt(v, 10, 64); convErr == nil {
				updatedAt = n
			}
		}
	}
	if rowsErr := rows.Err(); rowsErr != nil {
		return nil, 0, rowsErr
	}
	if rawJSON == "" || updatedAt <= 0 {
		return nil, 0, nil
	}
	var p syncproto.UserSettingsPayload
	if err := json.Unmarshal([]byte(rawJSON), &p); err != nil {
		return nil, 0, err
	}
	return &p, updatedAt, nil
}

func (s *SQLiteStore) loadUserSettingsOutboxCandidate(ctx context.Context, seq int64, entityID string) (OutboxCandidate, bool, error) {
	if entityID != syncproto.UserSettingsEntityID {
		return OutboxCandidate{}, true, nil
	}
	p, updatedAt, err := s.GetStoredUserSettings(ctx)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return OutboxCandidate{}, true, nil
		}
		return OutboxCandidate{}, false, err
	}
	if p == nil || updatedAt <= 0 {
		return OutboxCandidate{}, true, nil
	}
	return OutboxCandidate{
		Seq:             seq,
		EntityType:      syncproto.EntityTypeUserSettings,
		EntityID:        syncproto.UserSettingsEntityID,
		UpdatedAt:       updatedAt,
		SettingsPayload: p,
	}, false, nil
}

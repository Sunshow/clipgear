package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"clipgear/pkg/model"
	"clipgear/pkg/syncproto"
)

// A missing key identifies a pre-upgrade database. An empty value means the
// phrase snapshot is complete. A number is its next starting cursor.
func migratePhraseSync(ctx context.Context, db *sql.DB) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO sync_meta(key, value) VALUES (?, '')`, syncMetaPhraseReplayAfter)
	if err != nil {
		return err
	}
	if n, _ := result.RowsAffected(); n == 0 {
		return tx.Commit()
	}
	b, err := getSyncBindingTx(ctx, tx)
	if err != nil {
		return err
	}
	if b.BoundUserID != "" {
		if err := enqueueActivePhrasesTx(ctx, tx, &b.BoundDeviceID); err != nil {
			return err
		}
		if b.LastPulledSeq > 0 {
			if err := putSyncMetaTx(ctx, tx, syncMetaPhraseReplayAfter, "0"); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}

// device is nil on a full bind. During an upgrade only local rows and the
// groups needed to display them need to be advertised again.
func enqueueActivePhrasesTx(ctx context.Context, tx *sql.Tx, device *string) error {
	_, err := tx.ExecContext(ctx, `
		INSERT OR IGNORE INTO sync_outbox(entity_type, entity_id, queued_at)
		SELECT ?, g.id, g.updated_at FROM phrase_groups g WHERE g.deleted_at IS NULL AND (
			((?2 IS NULL OR g.origin_device_id IN ('', ?2)) AND (g.id <> ?3 OR g.updated_at > 1))
			OR EXISTS (SELECT 1 FROM phrase_slots s WHERE s.group_id = g.id AND s.deleted_at IS NULL
				AND (?2 IS NULL OR s.origin_device_id IN ('', ?2))))
		ORDER BY g.sort_order, g.created_at, g.id`, syncproto.EntityTypePhraseGroup, device, model.DefaultPhraseGroupID)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `
		INSERT OR IGNORE INTO sync_outbox(entity_type, entity_id, queued_at)
		SELECT ?, s.group_id || ':' || s.slot_num, s.updated_at FROM phrase_slots s
		JOIN phrase_groups g ON g.id = s.group_id AND g.deleted_at IS NULL
		WHERE s.deleted_at IS NULL AND (?2 IS NULL OR s.origin_device_id IN ('', ?2))
		ORDER BY s.group_id, s.slot_num`, syncproto.EntityTypePhraseSlot, device)
	return err
}

func (s *SQLiteStore) SetPhraseReplayAfter(ctx context.Context, after *int64) error {
	value := ""
	if after != nil {
		value = strconv.FormatInt(*after, 10)
	}
	_, err := s.writeDB.ExecContext(ctx, `UPDATE sync_meta SET value = ? WHERE key = ?`, value, syncMetaPhraseReplayAfter)
	return err
}

type phraseVersion struct {
	syncproto.PhraseSlotPayload
	updated int64
	origin  string
}

func phraseEntryKey(entryID string, createdAt int64) string {
	if entryID != "" {
		return entryID
	}
	return "legacy:" + strconv.FormatInt(createdAt, 10)
}

func independentPhrases(a, b phraseVersion) bool {
	if a.Title == b.Title && a.Content == b.Content {
		return false
	}
	// Refilling a cleared slot supersedes only the entry actually cleared on that peer.
	if a.ReplacesEntryID == phraseEntryKey(b.EntryID, b.CreatedAt) || b.ReplacesEntryID == phraseEntryKey(a.EntryID, a.CreatedAt) {
		return false
	}
	if a.EntryID != "" && b.EntryID != "" {
		return a.EntryID != b.EntryID
	}
	// Old clients retained created_at on edits but did not transmit an entry ID.
	return a.CreatedAt != b.CreatedAt || (a.updated == a.CreatedAt && b.updated == b.CreatedAt && a.origin != b.origin)
}

// Give the losing version its own sync address. Re-delivery on either peer
// derives the same address. An existing edit or tombstone there takes priority.
func preservePhraseTx(ctx context.Context, tx *sql.Tx, v phraseVersion, device string, bound bool) (bool, error) {
	key := fmt.Sprintf("%q/%d/%q/%d", v.GroupID, v.SlotNum, v.origin, v.updated)
	groupID := fmt.Sprintf("recovered-%x", sha256.Sum256([]byte(key)))
	name := "同步保留 · " + v.Title
	if v.Title == "" {
		name = fmt.Sprintf("同步保留 · 槽位 %d", v.SlotNum)
	}
	group, err := tx.ExecContext(ctx, `
		INSERT OR IGNORE INTO phrase_groups(id, name, sort_order, created_at, updated_at, origin_device_id)
		SELECT ?, ?, COALESCE(MAX(sort_order), -1) + 1, ?, ?, ? FROM phrase_groups WHERE deleted_at IS NULL`,
		groupID, name, v.updated, v.updated, device)
	if err != nil {
		return false, err
	}
	slot, err := tx.ExecContext(ctx, `
		INSERT OR IGNORE INTO phrase_slots(group_id, slot_num, title, content, entry_id, created_at, updated_at, origin_device_id)
		SELECT ?, ?, ?, ?, ?, ?, ?, ? WHERE EXISTS (SELECT 1 FROM phrase_groups WHERE id = ? AND deleted_at IS NULL)`,
		groupID, v.SlotNum, v.Title, v.Content, groupID, v.updated, v.updated, device, groupID)
	if err != nil {
		return false, err
	}
	groupsAdded, _ := group.RowsAffected()
	slotsAdded, _ := slot.RowsAffected()
	if bound && groupsAdded > 0 {
		if err := enqueueOutboxTx(ctx, tx, syncproto.EntityTypePhraseGroup, groupID, v.updated); err != nil {
			return false, err
		}
	}
	if bound && slotsAdded > 0 {
		id := syncproto.MakePhraseSlotEntityID(groupID, v.SlotNum)
		if err := enqueueOutboxTx(ctx, tx, syncproto.EntityTypePhraseSlot, id, v.updated); err != nil {
			return false, err
		}
	}
	return groupsAdded+slotsAdded > 0, nil
}

func applyRemotePhraseSlotTx(ctx context.Context, tx *sql.Tx, ent RemoteDecodedEntity, device string, bound bool) (bool, error) {
	groupID, num, ok := syncproto.SplitPhraseSlotEntityID(ent.EntityID)
	if !ok {
		return false, nil
	}
	incoming := phraseVersion{updated: ent.ClientUpdatedAt, origin: ent.OriginDeviceID}
	if ent.PhraseSlot != nil {
		incoming.PhraseSlotPayload = *ent.PhraseSlot
	}
	incoming.GroupID, incoming.SlotNum = groupID, num
	incoming.Title = strings.TrimSpace(incoming.Title)
	if incoming.CreatedAt <= 0 {
		incoming.CreatedAt = incoming.updated
	}
	deleted := ent.DeletedAt != nil || strings.TrimSpace(incoming.Content) == ""
	var local phraseVersion
	var localDeleted sql.NullInt64
	err := tx.QueryRowContext(ctx, `
		SELECT entry_id, replaces_entry_id, created_at, updated_at, origin_device_id, title, content, deleted_at
		FROM phrase_slots WHERE group_id = ? AND slot_num = ?`, groupID, num).
		Scan(&local.EntryID, &local.ReplacesEntryID, &local.CreatedAt, &local.updated, &local.origin, &local.Title, &local.Content, &localDeleted)
	exists := err == nil
	if !exists && !errors.Is(err, sql.ErrNoRows) {
		return false, err
	}
	if exists {
		local.GroupID, local.SlotNum = groupID, num
		queued, err := hasOutboxEntryTx(ctx, tx, syncproto.EntityTypePhraseSlot, ent.EntityID)
		if err != nil {
			return false, err
		}
		if local.origin == "" {
			local.origin = device
		}
		localTieDevice := local.origin
		if queued {
			localTieDevice = device
		}
		remoteWins := remoteWinsLWW(incoming.updated, incoming.origin, local.updated, localTieDevice, device)
		var preserved bool
		if !deleted && !localDeleted.Valid && independentPhrases(local, incoming) {
			loser := incoming
			if remoteWins {
				loser = local
			}
			preserved, err = preservePhraseTx(ctx, tx, loser, device, bound)
			if err != nil {
				return false, err
			}
		} else if incoming.EntryID == "" && incoming.CreatedAt == local.CreatedAt {
			incoming.EntryID = local.EntryID
			incoming.ReplacesEntryID = local.ReplacesEntryID
		}
		if !remoteWins {
			return preserved, nil
		}
		if deleted {
			incoming.EntryID, incoming.CreatedAt = local.EntryID, local.CreatedAt
		}
	}
	var deletedAt *int64
	if deleted {
		ts := incoming.updated
		if ent.DeletedAt != nil && *ent.DeletedAt > 0 {
			ts = *ent.DeletedAt
		}
		deletedAt = &ts
		incoming.Title, incoming.Content = "", ""
	}
	_, err = tx.ExecContext(ctx, `
		INSERT INTO phrase_slots(group_id, slot_num, entry_id, replaces_entry_id, title, content, created_at, updated_at, origin_device_id, deleted_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(group_id, slot_num) DO UPDATE SET
			entry_id = excluded.entry_id, replaces_entry_id = excluded.replaces_entry_id, title = excluded.title, content = excluded.content,
			created_at = excluded.created_at, updated_at = excluded.updated_at, origin_device_id = excluded.origin_device_id, deleted_at = excluded.deleted_at`,
		groupID, num, incoming.EntryID, incoming.ReplacesEntryID, incoming.Title, incoming.Content, incoming.CreatedAt, incoming.updated, incoming.origin, deletedAt)
	if err != nil {
		return false, err
	}
	_, err = tx.ExecContext(ctx, `DELETE FROM sync_outbox WHERE entity_type = ? AND entity_id = ?`, ent.EntityType, ent.EntityID)
	return !deleted || (exists && !localDeleted.Valid), err
}

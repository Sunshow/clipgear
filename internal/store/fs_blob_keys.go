package store

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strconv"

	"clipgear/pkg/crypto"
	"clipgear/pkg/syncproto"
)

func (s *SQLiteStore) SetSyncKeyGen(ctx context.Context, keyGen int, clearPendingRatchet bool) error {
	tx, err := s.writeDB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if err := putSyncMetaTx(ctx, tx, syncMetaKeyGen, strconv.Itoa(max(0, keyGen))); err != nil {
		return err
	}
	if clearPendingRatchet {
		if err := putSyncMetaTx(ctx, tx, syncMetaPendingFSRatchet, "0"); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *SQLiteStore) MarkPendingFSRatchet(ctx context.Context) error {
	tx, err := s.writeDB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if err := putSyncMetaTx(ctx, tx, syncMetaPendingFSRatchet, "1"); err != nil {
		return err
	}
	return tx.Commit()
}

func upsertBlobCredentialTx(ctx context.Context, tx *sql.Tx, vaultEpoch int, kind, plainSHA, blobID string, blobDEK []byte) error {
	if vaultEpoch <= 0 || kind == "" || plainSHA == "" || blobID == "" || len(blobDEK) != crypto.BlobDEKLen {
		return nil
	}
	_, err := tx.ExecContext(ctx, `
		INSERT INTO sync_blob_keys(vault_epoch, kind, plain_sha, blob_id, blob_dek)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(vault_epoch, kind, plain_sha) DO UPDATE SET
			blob_id  = excluded.blob_id,
			blob_dek = excluded.blob_dek
	`, vaultEpoch, kind, plainSHA, blobID, blobDEK)
	return err
}

func savePayloadBlobKeysTx(ctx context.Context, tx *sql.Tx, vaultEpoch int, clip *syncproto.ClipItemPayload) error {
	if clip == nil || vaultEpoch <= 0 {
		return nil
	}
	if clip.ThumbPlainSHA != "" && clip.ThumbBlobID != "" && len(clip.ThumbBlobDEK) == crypto.BlobDEKLen {
		if err := upsertBlobCredentialTx(ctx, tx, vaultEpoch, syncproto.BlobKindThumb, clip.ThumbPlainSHA, clip.ThumbBlobID, clip.ThumbBlobDEK); err != nil {
			return err
		}
	}
	for _, f := range clip.Formats {
		if f.PlainBlobSHA != "" && f.RemoteBlobID != "" && len(f.BlobDEK) == crypto.BlobDEKLen {
			if err := upsertBlobCredentialTx(ctx, tx, vaultEpoch, syncproto.BlobKindBlob, f.PlainBlobSHA, f.RemoteBlobID, f.BlobDEK); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *SQLiteStore) GetOrCreateBlobCredential(ctx context.Context, vaultEpoch int, kind, plainSHA string) (BlobCredential, error) {
	if vaultEpoch <= 0 || kind == "" || plainSHA == "" {
		return BlobCredential{}, errors.New("invalid blob credential lookup args")
	}

	// 快速只读探测，避免已存在映射时无谓争抢写锁
	if existing, ok, err := s.GetBlobCredential(ctx, vaultEpoch, kind, plainSHA); err == nil && ok {
		return existing, nil
	}

	tx, err := s.writeDB.BeginTx(ctx, nil)
	if err != nil {
		return BlobCredential{}, err
	}
	defer func() { _ = tx.Rollback() }()

	var bid string
	var dek []byte
	qErr := tx.QueryRowContext(ctx, `
		SELECT blob_id, blob_dek
		FROM sync_blob_keys
		WHERE vault_epoch = ? AND kind = ? AND plain_sha = ?
	`, vaultEpoch, kind, plainSHA).Scan(&bid, &dek)
	if qErr == nil && bid != "" && len(dek) == crypto.BlobDEKLen {
		_ = tx.Rollback()
		return BlobCredential{
			BlobID:  bid,
			BlobDEK: bytes.Clone(dek),
		}, nil
	}
	if qErr != nil && !errors.Is(qErr, sql.ErrNoRows) {
		return BlobCredential{}, qErr
	}

	newID, newDEK, genErr := crypto.GenerateBlobCredentials()
	if genErr != nil {
		return BlobCredential{}, genErr
	}
	if err := upsertBlobCredentialTx(ctx, tx, vaultEpoch, kind, plainSHA, newID, newDEK); err != nil {
		crypto.ZeroBytes(newDEK)
		return BlobCredential{}, err
	}
	if err := tx.Commit(); err != nil {
		crypto.ZeroBytes(newDEK)
		return BlobCredential{}, err
	}
	return BlobCredential{
		BlobID:  newID,
		BlobDEK: newDEK,
	}, nil
}

func (s *SQLiteStore) GetBlobCredential(ctx context.Context, vaultEpoch int, kind, plainSHA string) (BlobCredential, bool, error) {
	if vaultEpoch <= 0 || kind == "" || plainSHA == "" {
		return BlobCredential{}, false, nil
	}
	var bid string
	var dek []byte
	err := s.readDB.QueryRowContext(ctx, `
		SELECT blob_id, blob_dek
		FROM sync_blob_keys
		WHERE vault_epoch = ? AND kind = ? AND plain_sha = ?
	`, vaultEpoch, kind, plainSHA).Scan(&bid, &dek)
	if errors.Is(err, sql.ErrNoRows) {
		return BlobCredential{}, false, nil
	}
	if err != nil {
		return BlobCredential{}, false, err
	}
	if bid == "" || len(dek) != crypto.BlobDEKLen {
		return BlobCredential{}, false, nil
	}
	return BlobCredential{
		BlobID:  bid,
		BlobDEK: bytes.Clone(dek),
	}, true, nil
}

// PurgeUnreferencedBlobKeys 在前向安全棘轮演进完成后，物理擦除本机不再被任何存活剪贴板记录引用的 BlobDEK。
func (s *SQLiteStore) PurgeUnreferencedBlobKeys(ctx context.Context, vaultEpoch int) error {
	tx, err := s.writeDB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if vaultEpoch > 0 {
		if _, err := tx.ExecContext(ctx, `DELETE FROM sync_blob_keys WHERE vault_epoch != ?`, vaultEpoch); err != nil {
			return err
		}
	}

	aliveBlobs := make(map[string]struct{})
	bRows, err := tx.QueryContext(ctx, `
		SELECT DISTINCT cf.blob_hash
		FROM clip_formats cf
		JOIN clip_items ci ON ci.id = cf.item_id
		WHERE ci.deleted_at IS NULL AND cf.blob_hash IS NOT NULL AND cf.blob_hash != ''
	`)
	if err != nil {
		return err
	}
	for bRows.Next() {
		var h string
		if err := bRows.Scan(&h); err != nil {
			_ = bRows.Close()
			return err
		}
		if h != "" {
			aliveBlobs[h] = struct{}{}
		}
	}
	if err := bRows.Err(); err != nil {
		_ = bRows.Close()
		return err
	}
	_ = bRows.Close()

	aliveThumbs := make(map[string]struct{})
	tRows, err := tx.QueryContext(ctx, `
		SELECT preview_meta
		FROM clip_items
		WHERE deleted_at IS NULL AND primary_type = 'image' AND preview_meta != ''
	`)
	if err != nil {
		return err
	}
	for tRows.Next() {
		var rawMeta string
		if err := tRows.Scan(&rawMeta); err != nil {
			_ = tRows.Close()
			return err
		}
		var metaMap map[string]any
		if json.Unmarshal([]byte(rawMeta), &metaMap) == nil {
			if th, _ := metaMap["thumbHash"].(string); th != "" {
				aliveThumbs[th] = struct{}{}
			}
			if bh, _ := metaMap["blobHash"].(string); bh != "" {
				aliveBlobs[bh] = struct{}{}
				if diskTH := hashLocalThumbIfPresent(s.dbPath, bh); diskTH != "" {
					aliveThumbs[diskTH] = struct{}{}
				}
			}
		}
	}
	if err := tRows.Err(); err != nil {
		_ = tRows.Close()
		return err
	}
	_ = tRows.Close()

	type keyRef struct {
		epoch    int
		kind     string
		plainSHA string
	}
	kRows, err := tx.QueryContext(ctx, `SELECT vault_epoch, kind, plain_sha FROM sync_blob_keys`)
	if err != nil {
		return err
	}
	var toDelete []keyRef
	for kRows.Next() {
		var kr keyRef
		if err := kRows.Scan(&kr.epoch, &kr.kind, &kr.plainSHA); err != nil {
			_ = kRows.Close()
			return err
		}
		keep := false
		switch kr.kind {
		case syncproto.BlobKindBlob:
			_, keep = aliveBlobs[kr.plainSHA]
		case syncproto.BlobKindThumb:
			_, keep = aliveThumbs[kr.plainSHA]
		}
		if !keep {
			toDelete = append(toDelete, kr)
		}
	}
	if err := kRows.Err(); err != nil {
		_ = kRows.Close()
		return err
	}
	_ = kRows.Close()

	for _, d := range toDelete {
		if _, err := tx.ExecContext(ctx,
			`DELETE FROM sync_blob_keys WHERE vault_epoch = ? AND kind = ? AND plain_sha = ?`,
			d.epoch, d.kind, d.plainSHA,
		); err != nil {
			return err
		}
	}
	return tx.Commit()
}

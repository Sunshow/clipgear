package api

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"clipgear/internal/server/repo"
	"clipgear/internal/server/s3store"
	"clipgear/pkg/syncproto"
)

func isValidHex64(s string) bool {
	if len(s) != 64 {
		return false
	}
	for i := 0; i < 64; i++ {
		ch := s[i]
		if !((ch >= '0' && ch <= '9') || (ch >= 'a' && ch <= 'f')) {
			return false
		}
	}
	return true
}

func isValidBlobKind(kind string) bool {
	return kind == syncproto.BlobKindThumb || kind == syncproto.BlobKindBlob
}

func isValidEntityType(entityType string) bool {
	return syncproto.IsValidEntityType(entityType)
}

func dedupeHexIDs(ids []string) []string {
	if len(ids) == 0 {
		return []string{}
	}
	seen := make(map[string]struct{}, len(ids))
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return out
}

func (s *Server) handlePresignUpload(w http.ResponseWriter, r *http.Request) {
	sess := sessionFromContext(r.Context())
	var req syncproto.PresignUploadRequest
	if !decodeJSONBody(w, r, defaultBodyLimitBytes, &req) {
		return
	}

	if len(req.Items) > syncproto.MaxPresignBatchSize {
		writeError(w, http.StatusBadRequest, syncproto.ErrCodeBadRequest, "presign-upload batch exceeds maximum size of 50")
		return
	}
	for _, it := range req.Items {
		if !isValidHex64(it.BlobID) {
			writeError(w, http.StatusBadRequest, syncproto.ErrCodeBadRequest, "blobId must be a 64-character lowercase hex string")
			return
		}
		if !isValidBlobKind(it.Kind) {
			writeError(w, http.StatusBadRequest, syncproto.ErrCodeBadRequest, "blob kind must be thumb or blob")
			return
		}
		if it.CipherBytes <= 0 || it.CipherBytes > s.maxSingleBlobBytes {
			writeError(w, http.StatusBadRequest, syncproto.ErrCodeBadRequest, "cipherBytes is out of allowed single-blob size bounds")
			return
		}
	}

	prep, err := s.repo.PrepareBlobUploads(r.Context(), sess.userID, req.VaultEpoch, req.Items, s.now().UnixMilli())
	if err != nil {
		switch {
		case errors.Is(err, repo.ErrVaultEpochMismatch):
			writeError(w, http.StatusConflict, syncproto.ErrCodeVaultEpochMismatch, "vault epoch mismatch")
		case errors.Is(err, repo.ErrQuotaExceeded):
			writeError(w, http.StatusRequestEntityTooLarge, syncproto.ErrCodeQuotaExceeded, "storage quota exceeded")
		case errors.Is(err, repo.ErrInvalidInput):
			writeError(w, http.StatusBadRequest, syncproto.ErrCodeBadRequest, err.Error())
		default:
			writeError(w, http.StatusInternalServerError, syncproto.ErrCodeInternal, "failed to prepare blob uploads")
		}
		return
	}

	if len(prep.ReplacedS3Keys) > 0 {
		s.enqueueS3Delete(prep.ReplacedS3Keys)
	}

	urlByKey := make(map[string]string, len(prep.Items))
	out := make([]syncproto.PresignUploadResultItem, 0, len(prep.Items))
	for _, p := range prep.Items {
		if p.Exists {
			out = append(out, syncproto.PresignUploadResultItem{
				BlobID: p.BlobID,
				Exists: true,
			})
			continue
		}
		uploadURL, cached := urlByKey[p.S3Key]
		if !cached {
			var signErr error
			uploadURL, signErr = s.s3.PresignPut(r.Context(), p.S3Key, presignPutExpiry)
			if signErr != nil {
				writeError(w, http.StatusInternalServerError, syncproto.ErrCodeInternal, "failed to sign upload url")
				return
			}
			urlByKey[p.S3Key] = uploadURL
		}
		out = append(out, syncproto.PresignUploadResultItem{
			BlobID:    p.BlobID,
			Exists:    false,
			UploadURL: uploadURL,
		})
	}

	writeJSON(w, http.StatusOK, syncproto.PresignUploadResponse{Items: out})
}

func (s *Server) handleConfirmBlobs(w http.ResponseWriter, r *http.Request) {
	sess := sessionFromContext(r.Context())
	var req syncproto.ConfirmBlobsRequest
	if !decodeJSONBody(w, r, defaultBodyLimitBytes, &req) {
		return
	}

	if len(req.BlobIDs) > syncproto.MaxPresignBatchSize {
		writeError(w, http.StatusBadRequest, syncproto.ErrCodeBadRequest, "confirm batch exceeds maximum size of 50")
		return
	}
	for _, bid := range req.BlobIDs {
		if !isValidHex64(bid) {
			writeError(w, http.StatusBadRequest, syncproto.ErrCodeBadRequest, "blobId must be a 64-character lowercase hex string")
			return
		}
	}

	deduped := dedupeHexIDs(req.BlobIDs)
	blobs, err := s.repo.GetBlobsByIDs(r.Context(), sess.userID, req.VaultEpoch, deduped)
	if err != nil {
		if errors.Is(err, repo.ErrVaultEpochMismatch) {
			writeError(w, http.StatusConflict, syncproto.ErrCodeVaultEpochMismatch, "vault epoch mismatch")
			return
		}
		writeError(w, http.StatusInternalServerError, syncproto.ErrCodeInternal, "failed to load pending blobs")
		return
	}

	byID := make(map[string]repo.SyncBlob, len(blobs))
	for _, b := range blobs {
		byID[b.BlobID] = b
	}

	var missing []string
	for _, bid := range deduped {
		if _, found := byID[bid]; !found {
			missing = append(missing, bid)
		}
	}
	if len(missing) > 0 {
		writeError(w, http.StatusBadRequest, syncproto.ErrCodeMissingBlob, "blob upload record not found", missing...)
		return
	}

	var missingS3 []string
	sizeMismatch := false
	for _, bid := range deduped {
		b := byID[bid]
		if b.Status == repo.BlobStatusReady {
			continue
		}
		actualSize, statErr := s.s3.StatObject(r.Context(), b.S3Key)
		if statErr != nil {
			if errors.Is(statErr, s3store.ErrObjectNotFound) {
				missingS3 = append(missingS3, bid)
				continue
			}
			writeError(w, http.StatusInternalServerError, syncproto.ErrCodeInternal, "failed to stat blob object")
			return
		}
		if actualSize != b.CipherBytes {
			_ = s.s3.RemoveObject(r.Context(), b.S3Key)
			_ = s.repo.DeletePendingBlob(r.Context(), sess.userID, b.BlobID, b.S3Key)
			sizeMismatch = true
		}
	}
	if sizeMismatch {
		writeError(w, http.StatusBadRequest, syncproto.ErrCodeBlobSizeMismatch, "uploaded object byte size does not match expected cipherBytes")
		return
	}
	if len(missingS3) > 0 {
		writeError(w, http.StatusBadRequest, syncproto.ErrCodeMissingBlob, "uploaded blob object not found", missingS3...)
		return
	}

	res, err := s.repo.ConfirmBlobUploads(r.Context(), sess.userID, req.VaultEpoch, deduped, s.now().UnixMilli())
	if err != nil {
		var missingErr *repo.MissingBlobsError
		switch {
		case errors.Is(err, repo.ErrVaultEpochMismatch):
			writeError(w, http.StatusConflict, syncproto.ErrCodeVaultEpochMismatch, "vault epoch mismatch")
		case errors.Is(err, repo.ErrQuotaExceeded):
			writeError(w, http.StatusRequestEntityTooLarge, syncproto.ErrCodeQuotaExceeded, "storage quota exceeded")
		case errors.As(err, &missingErr):
			writeError(w, http.StatusBadRequest, syncproto.ErrCodeMissingBlob, "missing blob upload record", missingErr.MissingBlobIDs...)
		default:
			writeError(w, http.StatusInternalServerError, syncproto.ErrCodeInternal, "failed to confirm blob uploads")
		}
		return
	}

	writeJSON(w, http.StatusOK, syncproto.ConfirmBlobsResponse{
		UsedBytes:  res.UsedBytes,
		QuotaBytes: res.QuotaBytes,
	})
}

func (s *Server) handlePresignDownload(w http.ResponseWriter, r *http.Request) {
	sess := sessionFromContext(r.Context())
	var req syncproto.PresignDownloadRequest
	if !decodeJSONBody(w, r, defaultBodyLimitBytes, &req) {
		return
	}

	if len(req.BlobIDs) > syncproto.MaxPresignBatchSize {
		writeError(w, http.StatusBadRequest, syncproto.ErrCodeBadRequest, "presign-download batch exceeds maximum size of 50")
		return
	}
	for _, bid := range req.BlobIDs {
		if !isValidHex64(bid) {
			writeError(w, http.StatusBadRequest, syncproto.ErrCodeBadRequest, "blobId must be a 64-character lowercase hex string")
			return
		}
	}

	s3Keys, err := s.repo.GetDownloadBlobs(r.Context(), sess.userID, req.VaultEpoch, dedupeHexIDs(req.BlobIDs))
	if err != nil {
		if errors.Is(err, repo.ErrVaultEpochMismatch) {
			writeError(w, http.StatusConflict, syncproto.ErrCodeVaultEpochMismatch, "vault epoch mismatch")
			return
		}
		writeError(w, http.StatusInternalServerError, syncproto.ErrCodeInternal, "failed to query download blobs")
		return
	}

	urls := make(map[string]string, len(s3Keys))
	for bid, s3Key := range s3Keys {
		dlURL, signErr := s.s3.PresignGet(r.Context(), s3Key, presignGetExpiry)
		if signErr != nil {
			writeError(w, http.StatusInternalServerError, syncproto.ErrCodeInternal, "failed to sign download url")
			return
		}
		urls[bid] = dlURL
	}

	writeJSON(w, http.StatusOK, syncproto.PresignDownloadResponse{URLs: urls})
}

func (s *Server) handleSyncPush(w http.ResponseWriter, r *http.Request) {
	sess := sessionFromContext(r.Context())
	var req syncproto.PushRequest
	if !decodeJSONBody(w, r, pushBodyLimitBytes, &req) {
		return
	}

	if len(req.Items) > syncproto.MaxPushBatchSize {
		writeError(w, http.StatusBadRequest, syncproto.ErrCodeBadRequest, "push batch exceeds maximum size of 100")
		return
	}
	for _, it := range req.Items {
		if !isValidEntityType(it.EntityType) || strings.TrimSpace(it.EntityID) == "" || it.ClientUpdatedAt <= 0 {
			writeError(w, http.StatusBadRequest, syncproto.ErrCodeBadRequest, "invalid push entity fields")
			return
		}
		if it.EntityType == syncproto.EntityTypeCollectionItem {
			if _, _, ok := syncproto.SplitCollectionItemEntityID(it.EntityID); !ok {
				writeError(w, http.StatusBadRequest, syncproto.ErrCodeBadRequest, "invalid collection_item composite entityId")
				return
			}
		}
		if it.EntityType == syncproto.EntityTypePhraseSlot {
			if _, _, ok := syncproto.SplitPhraseSlotEntityID(it.EntityID); !ok {
				writeError(w, http.StatusBadRequest, syncproto.ErrCodeBadRequest, "invalid phrase_slot composite entityId")
				return
			}
		}
		if it.EntityType == syncproto.EntityTypeUserSettings && it.EntityID != syncproto.UserSettingsEntityID {
			writeError(w, http.StatusBadRequest, syncproto.ErrCodeBadRequest, "invalid user_settings entityId")
			return
		}
		if it.DeletedAt != nil {
			if *it.DeletedAt <= 0 {
				writeError(w, http.StatusBadRequest, syncproto.ErrCodeBadRequest, "deletedAt must be positive")
				return
			}
		} else {
			if len(it.Ciphertext) == 0 {
				writeError(w, http.StatusBadRequest, syncproto.ErrCodeBadRequest, "non-deleted entity must include ciphertext")
				return
			}
			for _, bid := range it.BlobIDs {
				if !isValidHex64(bid) {
					writeError(w, http.StatusBadRequest, syncproto.ErrCodeBadRequest, "entity blobId must be a 64-character lowercase hex string")
					return
				}
			}
		}
	}

	res, err := s.repo.PushEntities(r.Context(), sess.userID, sess.deviceID, req.VaultEpoch, req.Items)
	if err != nil {
		var missingErr *repo.MissingBlobsError
		var staleErr *repo.StaleKeyGenError
		switch {
		case errors.Is(err, repo.ErrVaultEpochMismatch):
			writeError(w, http.StatusConflict, syncproto.ErrCodeVaultEpochMismatch, "vault epoch mismatch")
		case errors.As(err, &staleErr):
			writeStaleKeyGenError(w, "vault ratchet key generation is stale", staleErr.CurrentKeyGen)
		case errors.As(err, &missingErr):
			writeError(w, http.StatusBadRequest, syncproto.ErrCodeMissingBlob, "referenced blob is missing or unconfirmed", missingErr.MissingBlobIDs...)
		case errors.Is(err, repo.ErrInvalidInput):
			writeError(w, http.StatusBadRequest, syncproto.ErrCodeBadRequest, err.Error())
		default:
			writeError(w, http.StatusInternalServerError, syncproto.ErrCodeInternal, "failed to push entities")
		}
		return
	}

	if res.MaxSeq > 0 {
		s.hub.BroadcastPoke(sess.userID, res.MaxSeq, sess.deviceID)
	}
	writeJSON(w, http.StatusOK, res.ToProto())
}

func (s *Server) handleSyncChanges(w http.ResponseWriter, r *http.Request) {
	sess := sessionFromContext(r.Context())
	q := r.URL.Query()

	epochStr := strings.TrimSpace(q.Get("vault_epoch"))
	vaultEpoch, err := strconv.Atoi(epochStr)
	if epochStr == "" || err != nil {
		writeError(w, http.StatusBadRequest, syncproto.ErrCodeBadRequest, "valid vault_epoch query parameter is required")
		return
	}

	afterSeq := int64(0)
	if rawAfter := strings.TrimSpace(q.Get("after_seq")); rawAfter != "" {
		v, parseErr := strconv.ParseInt(rawAfter, 10, 64)
		if parseErr != nil || v < 0 {
			writeError(w, http.StatusBadRequest, syncproto.ErrCodeBadRequest, "after_seq must be a non-negative integer")
			return
		}
		afterSeq = v
	}

	limit := syncproto.DefaultPullLimit
	if rawLimit := strings.TrimSpace(q.Get("limit")); rawLimit != "" {
		v, parseErr := strconv.Atoi(rawLimit)
		if parseErr != nil || v <= 0 {
			writeError(w, http.StatusBadRequest, syncproto.ErrCodeBadRequest, "limit must be a positive integer")
			return
		}
		limit = v
	}

	opts := syncproto.PullOptions{ExcludeDeviceID: strings.TrimSpace(q.Get("exclude_device_id")), Snapshot: q.Get("snapshot")}
	if opts.Snapshot != "" && opts.Snapshot != syncproto.SnapshotAll && opts.Snapshot != syncproto.SnapshotPhrases {
		writeError(w, http.StatusBadRequest, syncproto.ErrCodeBadRequest, "invalid snapshot scope")
		return
	}

	res, err := s.repo.PullChanges(r.Context(), sess.userID, vaultEpoch, afterSeq, limit, opts)
	if err != nil {
		if errors.Is(err, repo.ErrVaultEpochMismatch) {
			writeError(w, http.StatusConflict, syncproto.ErrCodeVaultEpochMismatch, "vault epoch mismatch")
			return
		}
		writeError(w, http.StatusInternalServerError, syncproto.ErrCodeInternal, "failed to pull changes")
		return
	}

	protoResp := res.ToProto()
	if protoResp.Items == nil {
		protoResp.Items = []syncproto.SyncEntity{}
	}
	writeJSON(w, http.StatusOK, protoResp)
}

func (s *Server) handleSyncWS(w http.ResponseWriter, r *http.Request) {
	sess := sessionFromContext(r.Context())
	_ = s.hub.ServeWS(w, r, sess.userID, sess.deviceID)
}

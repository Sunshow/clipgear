package sync

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	stdsync "sync"
	"time"

	"golang.org/x/sync/singleflight"

	"clipgear/internal/blob"
	"clipgear/internal/config"
	"clipgear/internal/history"
	"clipgear/internal/store"
	"clipgear/pkg/crypto"
	"clipgear/pkg/model"
	"clipgear/pkg/syncproto"
)

const (
	blobDownloadEngineTimeout = 60 * time.Second
	blobUploadEngineTimeout   = 60 * time.Second
	presignGetCacheTTL        = 10 * time.Minute
	blobWorkerConcurrency     = 3
)

type blobUploadSpec struct {
	Kind      string
	PlainSHA  string
	BlobID    string
	BlobDEK   []byte
	LoadPlain func(ctx context.Context) ([]byte, error)
}

type cachedPresignURL struct {
	url       string
	expiresAt time.Time
}

type prefetchTask struct {
	sess           sessionSnapshot
	itemID         string
	primaryType    model.PrimaryType
	totalItemBytes int64
	plainSHA       string
	blobID         string
	byteSize       int64
}

type pendingThumbEntry struct {
	gen   uint64
	epoch int
	thumb store.PendingThumbDownload
}

// BlobTransferManager 负责抗取消传染 singleflight 上传/下载去重、批量预签名与后台低优预取队列。
type BlobTransferManager struct {
	cfgMgr config.Manager
	store  store.Store
	blobs  blob.Manager
	client *APIClient
	events history.EventEmitter

	getSession     func() sessionSnapshot
	onQuotaUpdated func(gen uint64, usedBytes, quotaBytes int64)

	lifeMu    stdsync.Mutex
	engineCtx context.Context
	stopped   bool
	bgWG      *stdsync.WaitGroup

	commitMu stdsync.RWMutex

	downloadFlight singleflight.Group
	uploadFlight   singleflight.Group

	flightMu        stdsync.Mutex
	inFlightDl      map[string]struct{}
	presignGetCache map[string]cachedPresignURL

	thumbMu       stdsync.Mutex
	pendingThumbs map[string]pendingThumbEntry

	prefetchMu     stdsync.Mutex
	prefetchQueue  []prefetchTask
	prefetchQueued map[string]struct{}
	prefetchWakeCh chan struct{}
}

func newBlobTransferManager(
	cfgMgr config.Manager,
	st store.Store,
	blobs blob.Manager,
	client *APIClient,
	events history.EventEmitter,
	bgWG *stdsync.WaitGroup,
	getSession func() sessionSnapshot,
	onQuotaUpdated func(gen uint64, usedBytes, quotaBytes int64),
) *BlobTransferManager {
	return &BlobTransferManager{
		cfgMgr:          cfgMgr,
		store:           st,
		blobs:           blobs,
		client:          client,
		events:          events,
		getSession:      getSession,
		onQuotaUpdated:  onQuotaUpdated,
		engineCtx:       context.Background(),
		bgWG:            bgWG,
		inFlightDl:      make(map[string]struct{}),
		presignGetCache: make(map[string]cachedPresignURL),
		pendingThumbs:   make(map[string]pendingThumbEntry),
		prefetchQueued:  make(map[string]struct{}),
		prefetchWakeCh:  make(chan struct{}, 1),
	}
}

func (m *BlobTransferManager) start(ctx context.Context) {
	m.lifeMu.Lock()
	if m.stopped || ctx.Err() != nil {
		m.lifeMu.Unlock()
		return
	}
	m.engineCtx = ctx
	m.bgWG.Add(1)
	m.lifeMu.Unlock()

	go func() {
		defer m.bgWG.Done()
		m.runPrefetchWorker(ctx)
	}()
}

func (m *BlobTransferManager) markStopping() {
	m.lifeMu.Lock()
	m.stopped = true
	m.lifeMu.Unlock()
	m.ClearSessionState()
}

func (m *BlobTransferManager) tryTrackBG() (context.Context, func(), bool) {
	m.lifeMu.Lock()
	defer m.lifeMu.Unlock()
	if m.stopped || m.engineCtx.Err() != nil {
		return nil, nil, false
	}
	ctx := m.engineCtx
	m.bgWG.Add(1)
	return ctx, m.bgWG.Done, true
}

func makeFlightKey(epoch int, kind, plainSHA string) string {
	return fmt.Sprintf("%d:%s:%s", epoch, kind, plainSHA)
}

func makePresignCacheKey(epoch int, blobID string) string {
	return fmt.Sprintf("%d:%s", epoch, blobID)
}

func (m *BlobTransferManager) isInFlightDownload(epoch int, kind, plainSHA string) bool {
	k := makeFlightKey(epoch, kind, plainSHA)
	m.flightMu.Lock()
	_, ok := m.inFlightDl[k]
	m.flightMu.Unlock()
	return ok
}

func (m *BlobTransferManager) putCachedPresignURLs(epoch int, urls map[string]string) {
	if len(urls) == 0 {
		return
	}
	now := time.Now()
	exp := now.Add(presignGetCacheTTL)
	m.flightMu.Lock()
	for k, v := range m.presignGetCache {
		if now.After(v.expiresAt) {
			delete(m.presignGetCache, k)
		}
	}
	for bid, u := range urls {
		if bid != "" && u != "" {
			m.presignGetCache[makePresignCacheKey(epoch, bid)] = cachedPresignURL{
				url:       u,
				expiresAt: exp,
			}
		}
	}
	m.flightMu.Unlock()
}

func (m *BlobTransferManager) getCachedPresignURL(epoch int, blobID string) string {
	key := makePresignCacheKey(epoch, blobID)
	now := time.Now()
	m.flightMu.Lock()
	entry, ok := m.presignGetCache[key]
	if ok && now.After(entry.expiresAt) {
		delete(m.presignGetCache, key)
		ok = false
	}
	m.flightMu.Unlock()
	if !ok {
		return ""
	}
	return entry.url
}

func (m *BlobTransferManager) invalidateCachedPresignURL(epoch int, blobID string) {
	m.flightMu.Lock()
	delete(m.presignGetCache, makePresignCacheKey(epoch, blobID))
	m.flightMu.Unlock()
}

// DownloadBlob 使用抗取消传染的 singleflight.DoChan 执行对象下载与解密校验：
// 实际 HTTP/S3 下载绑定于引擎根上下文（60s 独立超时），单个调用方取消其 callerCtx 绝不中断进行中的底层下载。
func (m *BlobTransferManager) DownloadBlob(
	callerCtx context.Context,
	sess sessionSnapshot,
	kind string,
	plainSHA string,
	hintedURL string,
) ([]byte, error) {
	if callerCtx == nil {
		callerCtx = context.Background()
	}
	if err := callerCtx.Err(); err != nil {
		return nil, err
	}
	if sess.keyRing == nil || sess.userID == "" || sess.vaultEpoch <= 0 {
		return nil, errors.New("sync vault is locked or unauthenticated")
	}
	if kind == syncproto.BlobKindBlob {
		if data, err := m.blobs.GetBytes(plainSHA); err == nil {
			sum := sha256.Sum256(data)
			if hex.EncodeToString(sum[:]) == plainSHA {
				return data, nil
			}
		}
	}

	var (
		blobID     string
		blobDEK    []byte
		useV2DEK   bool
	)
	if cred, ok, credErr := m.store.GetBlobCredential(callerCtx, sess.vaultEpoch, kind, plainSHA); credErr == nil && ok {
		blobID = cred.BlobID
		blobDEK = cred.BlobDEK
		useV2DEK = true
	} else if !sess.keyRing.IsForwardSecure() {
		blobID = sess.keyRing.DeriveBlobID(kind, plainSHA)
	} else {
		return nil, fmt.Errorf("%w: missing forward-secure blob key for %s/%s", crypto.ErrKeyGenExpired, kind, plainSHA)
	}
	defer crypto.ZeroBytes(blobDEK)

	if hintedURL != "" {
		m.putCachedPresignURLs(sess.vaultEpoch, map[string]string{blobID: hintedURL})
	}
	flightKey := makeFlightKey(sess.vaultEpoch, kind, plainSHA)
	dekForFlight := make([]byte, len(blobDEK))
	copy(dekForFlight, blobDEK)

	ch := m.downloadFlight.DoChan(flightKey, func() (any, error) {
		rootCtx, doneBG, ok := m.tryTrackBG()
		if !ok {
			return nil, context.Canceled
		}
		defer doneBG()
		defer crypto.ZeroBytes(dekForFlight)

		m.flightMu.Lock()
		m.inFlightDl[flightKey] = struct{}{}
		m.flightMu.Unlock()
		defer func() {
			m.flightMu.Lock()
			delete(m.inFlightDl, flightKey)
			m.flightMu.Unlock()
		}()

		if kind == syncproto.BlobKindBlob {
			if data, err := m.blobs.GetBytes(plainSHA); err == nil {
				sum := sha256.Sum256(data)
				if hex.EncodeToString(sum[:]) == plainSHA {
					return data, nil
				}
			}
		}

		dlCtx, cancel := context.WithTimeout(rootCtx, blobDownloadEngineTimeout)
		defer cancel()

		dlURL := m.getCachedPresignURL(sess.vaultEpoch, blobID)
		if dlURL == "" {
			presignResp, err := m.client.PresignDownload(dlCtx, sess.gen, syncproto.PresignDownloadRequest{
				VaultEpoch: sess.vaultEpoch,
				BlobIDs:    []string{blobID},
			})
			if err != nil {
				return nil, err
			}
			dlURL = presignResp.URLs[blobID]
			if dlURL == "" {
				return nil, &APIError{
					StatusCode:     404,
					Code:           syncproto.ErrCodeMissingBlob,
					Message:        "remote encrypted blob not found",
					MissingBlobIDs: []string{blobID},
				}
			}
			m.putCachedPresignURLs(sess.vaultEpoch, presignResp.URLs)
		}

		cipherBytes, err := m.client.GetPresigned(dlCtx, dlURL)
		if err != nil {
			m.invalidateCachedPresignURL(sess.vaultEpoch, blobID)
			return nil, err
		}

		var plainBytes []byte
		if useV2DEK {
			plainBytes, err = crypto.DecryptBlobWithDEK(dekForFlight, sess.userID, sess.vaultEpoch, kind, plainSHA, blobID, cipherBytes)
		} else {
			plainBytes, err = sess.keyRing.DecryptBlob(sess.userID, sess.vaultEpoch, kind, plainSHA, cipherBytes)
		}
		if err != nil {
			return nil, err
		}

		// 提交落盘与写入 synced_blobs 前加读锁二次核验当前会话代数与 epoch，
		// 杜绝旧账号/旧 epoch 的后台单飞下载在账号切换清盘或保险库重置后污染新会话磁盘与数据库。
		m.commitMu.RLock()
		curr := m.getSession()
		if curr.gen != sess.gen || curr.vaultEpoch != sess.vaultEpoch || curr.userID != sess.userID {
			m.commitMu.RUnlock()
			return nil, context.Canceled
		}
		if kind == syncproto.BlobKindBlob {
			// 在 DoChan 内部直接原子落盘，即使所有调用方的 callerCtx 均已中途取消，后续粘贴/预览依然零网络直接命中本地缓存。
			if _, _, putErr := m.blobs.PutBytes(plainBytes); putErr != nil {
				m.commitMu.RUnlock()
				return nil, putErr
			}
		}
		_ = m.store.MarkBlobsSynced(dlCtx, sess.vaultEpoch, []string{blobID}, time.Now().UnixMilli())
		m.commitMu.RUnlock()

		return plainBytes, nil
	})

	select {
	case res := <-ch:
		if res.Err != nil {
			return nil, res.Err
		}
		out, _ := res.Val.([]byte)
		return out, nil
	case <-callerCtx.Done():
		return nil, callerCtx.Err()
	}
}

func fileExistsNonEmpty(path string) bool {
	if path == "" {
		return false
	}
	st, err := os.Stat(path)
	return err == nil && !st.IsDir() && st.Size() > 0
}

func isPermanentThumbError(err error) bool {
	if errors.Is(err, crypto.ErrDecryptionFailed) ||
		errors.Is(err, crypto.ErrKeyGenExpired) ||
		errors.Is(err, crypto.ErrBlobHashMismatch) ||
		errors.Is(err, crypto.ErrCiphertextTooShort) ||
		errors.Is(err, crypto.ErrUnsupportedVersion) {
		return true
	}
	if apiErr, ok := asAPIError(err); ok {
		if apiErr.StatusCode == 404 || apiErr.Code == syncproto.ErrCodeMissingBlob {
			return true
		}
	}
	return false
}

func (m *BlobTransferManager) mergeAndSnapshotPendingThumbs(
	sess sessionSnapshot,
	incoming []store.PendingThumbDownload,
) []store.PendingThumbDownload {
	m.thumbMu.Lock()
	defer m.thumbMu.Unlock()

	for id, entry := range m.pendingThumbs {
		if entry.gen != sess.gen || entry.epoch != sess.vaultEpoch {
			delete(m.pendingThumbs, id)
		}
	}
	for _, t := range incoming {
		if t.ItemID == "" || t.ImageBlobHash == "" || t.ThumbPlainSHA == "" {
			continue
		}
		m.pendingThumbs[t.ItemID] = pendingThumbEntry{
			gen:   sess.gen,
			epoch: sess.vaultEpoch,
			thumb: t,
		}
	}
	if len(m.pendingThumbs) == 0 {
		return nil
	}
	out := make([]store.PendingThumbDownload, 0, len(m.pendingThumbs))
	for _, entry := range m.pendingThumbs {
		out = append(out, entry.thumb)
	}
	return out
}

func (m *BlobTransferManager) removePendingThumb(gen uint64, itemID string) {
	m.thumbMu.Lock()
	if entry, ok := m.pendingThumbs[itemID]; ok && entry.gen == gen {
		delete(m.pendingThumbs, itemID)
	}
	m.thumbMu.Unlock()
}

// DownloadThumbnails 合并会话级待重试缩略图队列，过滤本地已就绪或已在单飞中的项，批量预签名后以最多 3 并发下载落盘并通知前端。
func (m *BlobTransferManager) DownloadThumbnails(
	ctx context.Context,
	sess sessionSnapshot,
	thumbs []store.PendingThumbDownload,
) error {
	if sess.keyRing == nil {
		return nil
	}

	candidates := m.mergeAndSnapshotPendingThumbs(sess, thumbs)
	if len(candidates) == 0 {
		return nil
	}

	var toDownload []store.PendingThumbDownload
	var needPresignIDs []string
	seenPresign := make(map[string]struct{})

	for _, t := range candidates {
		if fileExistsNonEmpty(m.blobs.ThumbPath(t.ImageBlobHash)) {
			if err := m.store.MarkRemoteThumbReady(ctx, t.ItemID); err == nil {
				m.removePendingThumb(sess.gen, t.ItemID)
				if m.events != nil {
					m.events.Emit("clip:changed", map[string]any{
						"reason": "remote_thumb_ready",
						"itemId": t.ItemID,
					})
				}
			}
			continue
		}

		blobID := t.ThumbBlobID
		if blobID == "" {
			if cred, ok, _ := m.store.GetBlobCredential(ctx, sess.vaultEpoch, syncproto.BlobKindThumb, t.ThumbPlainSHA); ok {
				blobID = cred.BlobID
				crypto.ZeroBytes(cred.BlobDEK)
			} else if !sess.keyRing.IsForwardSecure() {
				blobID = sess.keyRing.DeriveBlobID(syncproto.BlobKindThumb, t.ThumbPlainSHA)
			}
			t.ThumbBlobID = blobID
		}
		if blobID == "" {
			m.removePendingThumb(sess.gen, t.ItemID)
			continue
		}
		toDownload = append(toDownload, t)

		if m.isInFlightDownload(sess.vaultEpoch, syncproto.BlobKindThumb, t.ThumbPlainSHA) {
			continue
		}
		if m.getCachedPresignURL(sess.vaultEpoch, blobID) != "" {
			continue
		}
		if _, dup := seenPresign[blobID]; !dup {
			seenPresign[blobID] = struct{}{}
			needPresignIDs = append(needPresignIDs, blobID)
		}
	}

	if len(toDownload) == 0 {
		return nil
	}

	for start := 0; start < len(needPresignIDs); start += syncproto.MaxPresignBatchSize {
		end := min(start+syncproto.MaxPresignBatchSize, len(needPresignIDs))
		resp, err := m.client.PresignDownload(ctx, sess.gen, syncproto.PresignDownloadRequest{
			VaultEpoch: sess.vaultEpoch,
			BlobIDs:    needPresignIDs[start:end],
		})
		if err != nil {
			return err
		}
		m.putCachedPresignURLs(sess.vaultEpoch, resp.URLs)
	}

	sem := make(chan struct{}, blobWorkerConcurrency)
	var wg stdsync.WaitGroup
	var errMu stdsync.Mutex
	var firstErr error

	for _, t := range toDownload {
		select {
		case <-ctx.Done():
			wg.Wait()
			return ctx.Err()
		case sem <- struct{}{}:
		}

		wg.Add(1)
		go func(td store.PendingThumbDownload) {
			defer wg.Done()
			defer func() { <-sem }()

			pngBytes, dlErr := m.DownloadBlob(ctx, sess, syncproto.BlobKindThumb, td.ThumbPlainSHA, "")
			if dlErr != nil {
				if isPermanentThumbError(dlErr) {
					m.removePendingThumb(sess.gen, td.ItemID)
					return
				}
				errMu.Lock()
				if firstErr == nil {
					firstErr = dlErr
				}
				errMu.Unlock()
				return
			}
			if putErr := m.blobs.PutThumbBytes(td.ImageBlobHash, pngBytes); putErr != nil {
				errMu.Lock()
				if firstErr == nil {
					firstErr = putErr
				}
				errMu.Unlock()
				return
			}
			if markErr := m.store.MarkRemoteThumbReady(ctx, td.ItemID); markErr != nil {
				errMu.Lock()
				if firstErr == nil {
					firstErr = markErr
				}
				errMu.Unlock()
				return
			}
			m.removePendingThumb(sess.gen, td.ItemID)
			if m.events != nil {
				m.events.Emit("clip:changed", map[string]any{
					"reason": "remote_thumb_ready",
					"itemId": td.ItemID,
				})
			}
		}(t)
	}
	wg.Wait()
	return firstErr
}

// EnsureBlobsUploaded 先查本地 synced_blobs 过滤已确认对象，再按 <=50 批预签名（命中 exists:true 跳过 S3 PUT）直传确认并落库记录。
func (m *BlobTransferManager) EnsureBlobsUploaded(
	ctx context.Context,
	sess sessionSnapshot,
	specs []blobUploadSpec,
) error {
	if len(specs) == 0 {
		return nil
	}
	if sess.keyRing == nil || sess.userID == "" || sess.vaultEpoch <= 0 {
		return errors.New("sync vault is locked or unauthenticated")
	}

	byBlobID := make(map[string]blobUploadSpec, len(specs))
	allIDs := make([]string, 0, len(specs))
	for _, sp := range specs {
		if sp.BlobID == "" || sp.PlainSHA == "" {
			continue
		}
		if _, dup := byBlobID[sp.BlobID]; dup {
			continue
		}
		byBlobID[sp.BlobID] = sp
		allIDs = append(allIDs, sp.BlobID)
	}
	if len(allIDs) == 0 {
		return nil
	}

	unsyncedIDs, err := m.store.FilterUnsyncedBlobs(ctx, sess.vaultEpoch, allIDs)
	if err != nil {
		return err
	}
	if len(unsyncedIDs) == 0 {
		return nil
	}

	type preparedCipher struct {
		spec   blobUploadSpec
		cipher []byte
	}
	prepared := make(map[string]preparedCipher, len(unsyncedIDs))
	presignItems := make([]syncproto.PresignUploadItem, 0, len(unsyncedIDs))

	for _, bid := range unsyncedIDs {
		sp := byBlobID[bid]
		plainBytes, loadErr := sp.LoadPlain(ctx)
		if loadErr != nil {
			return fmt.Errorf("load local %s %s for upload: %w", sp.Kind, sp.PlainSHA, loadErr)
		}
		var (
			cipherBytes []byte
			encErr      error
		)
		if sess.keyRing.IsForwardSecure() {
			cipherBytes, encErr = crypto.EncryptBlobWithDEK(sp.BlobDEK, sess.userID, sess.vaultEpoch, sp.Kind, sp.PlainSHA, bid, plainBytes)
		} else {
			cipherBytes, encErr = sess.keyRing.EncryptBlob(sess.userID, sess.vaultEpoch, sp.Kind, sp.PlainSHA, plainBytes)
		}
		if encErr != nil {
			return fmt.Errorf("encrypt %s %s: %w", sp.Kind, sp.PlainSHA, encErr)
		}
		prepared[bid] = preparedCipher{spec: sp, cipher: cipherBytes}
		presignItems = append(presignItems, syncproto.PresignUploadItem{
			BlobID:      bid,
			Kind:        sp.Kind,
			CipherBytes: int64(len(cipherBytes)),
		})
	}

	for start := 0; start < len(presignItems); start += syncproto.MaxPresignBatchSize {
		end := min(start+syncproto.MaxPresignBatchSize, len(presignItems))
		chunk := presignItems[start:end]

		preResp, err := m.client.PresignUpload(ctx, sess.gen, syncproto.PresignUploadRequest{
			VaultEpoch: sess.vaultEpoch,
			Items:      chunk,
		})
		if err != nil {
			return err
		}

		var instantReadyIDs []string
		var toUpload []syncproto.PresignUploadResultItem
		for _, item := range preResp.Items {
			if item.Exists {
				instantReadyIDs = append(instantReadyIDs, item.BlobID)
			} else {
				toUpload = append(toUpload, item)
			}
		}

		if len(toUpload) > 0 {
			sem := make(chan struct{}, blobWorkerConcurrency)
			var wg stdsync.WaitGroup
			var errMu stdsync.Mutex
			var firstErr error

			for _, upItem := range toUpload {
				select {
				case <-ctx.Done():
					wg.Wait()
					return ctx.Err()
				case sem <- struct{}{}:
				}

				pc := prepared[upItem.BlobID]
				wg.Add(1)
				go func(target syncproto.PresignUploadResultItem, cipherData []byte) {
					defer wg.Done()
					defer func() { <-sem }()

					putErr := m.uploadSingleWithFlight(ctx, sess.vaultEpoch, target.BlobID, target.UploadURL, cipherData)
					if putErr != nil {
						errMu.Lock()
						if firstErr == nil {
							firstErr = putErr
						}
						errMu.Unlock()
					}
				}(upItem, pc.cipher)
			}
			wg.Wait()
			if firstErr != nil {
				return firstErr
			}

			confirmIDs := make([]string, 0, len(toUpload))
			for _, u := range toUpload {
				confirmIDs = append(confirmIDs, u.BlobID)
			}
			confResp, err := m.client.ConfirmBlobs(ctx, sess.gen, syncproto.ConfirmBlobsRequest{
				VaultEpoch: sess.vaultEpoch,
				BlobIDs:    confirmIDs,
			})
			if err != nil {
				return err
			}
			if m.onQuotaUpdated != nil {
				m.onQuotaUpdated(sess.gen, confResp.UsedBytes, confResp.QuotaBytes)
			}
			instantReadyIDs = append(instantReadyIDs, confirmIDs...)
		}

		if len(instantReadyIDs) > 0 {
			if err := m.store.MarkBlobsSynced(ctx, sess.vaultEpoch, instantReadyIDs, time.Now().UnixMilli()); err != nil {
				return err
			}
		}
	}

	return nil
}

func (m *BlobTransferManager) uploadSingleWithFlight(
	callerCtx context.Context,
	epoch int,
	blobID string,
	uploadURL string,
	cipherBytes []byte,
) error {
	flightKey := fmt.Sprintf("up:%d:%s", epoch, blobID)
	ch := m.uploadFlight.DoChan(flightKey, func() (any, error) {
		rootCtx, doneBG, ok := m.tryTrackBG()
		if !ok {
			return nil, context.Canceled
		}
		defer doneBG()

		upCtx, cancel := context.WithTimeout(rootCtx, blobUploadEngineTimeout)
		defer cancel()
		return nil, m.client.PutPresigned(upCtx, uploadURL, cipherBytes)
	})

	select {
	case res := <-ch:
		return res.Err
	case <-callerCtx.Done():
		return callerCtx.Err()
	}
}

func isWithinPrefetchLimit(cfg config.AppConfig, primaryType model.PrimaryType, byteSize int64, totalItemBytes int64) bool {
	if primaryType == model.TypeFile {
		if cfg.AutoPrefetchFileMaxMB <= 0 {
			return false
		}
		effectiveTotal := totalItemBytes
		if effectiveTotal < byteSize {
			effectiveTotal = byteSize
		}
		return effectiveTotal <= int64(cfg.AutoPrefetchFileMaxMB)*1024*1024
	}
	if cfg.AutoPrefetchMaxMB <= 0 {
		return false
	}
	return byteSize <= int64(cfg.AutoPrefetchMaxMB)*1024*1024
}

// StageItemFiles 将同步文件条目的全部载荷物化至本地 <DataDir>/staged_files/<itemID>/<原文件名>，缺失外部对象时自动按需下载。
func (m *BlobTransferManager) StageItemFiles(
	ctx context.Context,
	itemID string,
	syncedFiles []model.SyncedFileMeta,
	formats []store.FormatRecord,
) ([]string, error) {
	if len(syncedFiles) == 0 {
		return nil, errors.New("no synced files to stage")
	}
	formatByUTI := make(map[string]store.FormatRecord, len(formats))
	for _, f := range formats {
		formatByUTI[f.UTIType] = f
	}
	rawNames := make([]string, len(syncedFiles))
	for i, sf := range syncedFiles {
		rawNames[i] = sf.Name
	}
	safeNames := model.UniqueSafeFileNames(rawNames)

	stagedPaths := make([]string, 0, len(syncedFiles))
	for i, sf := range syncedFiles {
		f, ok := formatByUTI[sf.UTI]
		if !ok {
			return nil, fmt.Errorf("missing format %s for synced file %s", sf.UTI, safeNames[i])
		}
		var (
			p   string
			err error
		)
		if f.BlobHash != "" {
			p, err = m.blobs.StageFileFromBlob(ctx, itemID, safeNames[i], f.BlobHash, sf.ModTimeMs)
		} else {
			p, err = m.blobs.StageFileBytes(itemID, safeNames[i], f.InlineData, sf.ModTimeMs)
		}
		if err != nil {
			return nil, err
		}
		stagedPaths = append(stagedPaths, p)
	}
	return stagedPaths, nil
}

// StageReadySyncedFiles 对满足自动预下载限额且全部文件字节已在本机就绪（如 <=16KB 内联或命中本地缓存）的同步文件立即物化落盘。
func (m *BlobTransferManager) StageReadySyncedFiles(ctx context.Context, itemIDs []string) {
	if len(itemIDs) == 0 {
		return
	}
	cfg := m.cfgMgr.Get()
	if !cfg.SyncEnabled || cfg.AutoPrefetchFileMaxMB <= 0 {
		return
	}
	maxAutoBytes := int64(cfg.AutoPrefetchFileMaxMB) * 1024 * 1024
	for _, itemID := range itemIDs {
		if itemID == "" || ctx.Err() != nil {
			continue
		}
		detail, formats, err := m.store.GetItemByID(ctx, itemID)
		if err != nil || detail == nil || detail.PrimaryType != model.TypeFile {
			continue
		}
		syncedFiles, totalBytes, ok := model.ParseSyncedFilesMeta(detail.PreviewMeta)
		if !ok || totalBytes > maxAutoBytes {
			continue
		}
		formatByUTI := make(map[string]store.FormatRecord, len(formats))
		for _, f := range formats {
			formatByUTI[f.UTIType] = f
		}
		allLocal := true
		for _, sf := range syncedFiles {
			f, exists := formatByUTI[sf.UTI]
			if !exists || (f.BlobHash != "" && !m.blobs.HasLocalBlob(f.BlobHash)) {
				allLocal = false
				break
			}
		}
		if allLocal {
			_, _ = m.StageItemFiles(ctx, itemID, syncedFiles, formats)
		}
	}
}

func (m *BlobTransferManager) stagePrefetchedFileItemIfComplete(ctx context.Context, itemID string) {
	if itemID == "" {
		return
	}
	detail, formats, err := m.store.GetItemByID(ctx, itemID)
	if err != nil || detail == nil || detail.PrimaryType != model.TypeFile {
		return
	}
	syncedFiles, _, ok := model.ParseSyncedFilesMeta(detail.PreviewMeta)
	if !ok {
		return
	}
	formatByUTI := make(map[string]store.FormatRecord, len(formats))
	for _, f := range formats {
		formatByUTI[f.UTIType] = f
	}
	for _, sf := range syncedFiles {
		f, exists := formatByUTI[sf.UTI]
		if !exists || (f.BlobHash != "" && !m.blobs.HasLocalBlob(f.BlobHash)) {
			return
		}
	}
	if _, err := m.StageItemFiles(ctx, itemID, syncedFiles, formats); err == nil && m.events != nil {
		m.events.Emit("clip:changed", map[string]any{
			"reason": "remote_blob_ready",
			"itemId": itemID,
		})
	}
}

// EnqueuePrefetches 将满足预下载上限阈值的外部对象加入低优后台预取队列。
func (m *BlobTransferManager) EnqueuePrefetches(sess sessionSnapshot, items []store.PendingBlobPrefetch) {
	if len(items) == 0 || sess.keyRing == nil {
		return
	}
	cfg := m.cfgMgr.Get()
	if !cfg.SyncEnabled || (cfg.AutoPrefetchMaxMB <= 0 && cfg.AutoPrefetchFileMaxMB <= 0) {
		return
	}

	added := false
	m.prefetchMu.Lock()
	for _, p := range items {
		if p.PlainBlobSHA == "" || p.ByteSize <= 0 {
			continue
		}
		if !isWithinPrefetchLimit(cfg, p.PrimaryType, p.ByteSize, p.TotalItemBytes) {
			continue
		}
		if fileExistsNonEmpty(m.blobs.BlobPath(p.PlainBlobSHA)) {
			continue
		}
		qKey := fmt.Sprintf("%d:%s", sess.vaultEpoch, p.PlainBlobSHA)
		if _, exists := m.prefetchQueued[qKey]; exists {
			continue
		}
		bid := p.RemoteBlobID
		if bid == "" {
			if cred, ok, _ := m.store.GetBlobCredential(context.Background(), sess.vaultEpoch, syncproto.BlobKindBlob, p.PlainBlobSHA); ok {
				bid = cred.BlobID
				crypto.ZeroBytes(cred.BlobDEK)
			} else if !sess.keyRing.IsForwardSecure() {
				bid = sess.keyRing.DeriveBlobID(syncproto.BlobKindBlob, p.PlainBlobSHA)
			}
		}
		if bid == "" {
			continue
		}
		m.prefetchQueued[qKey] = struct{}{}
		m.prefetchQueue = append(m.prefetchQueue, prefetchTask{
			sess:           sess,
			itemID:         p.ItemID,
			primaryType:    p.PrimaryType,
			totalItemBytes: p.TotalItemBytes,
			plainSHA:       p.PlainBlobSHA,
			blobID:         bid,
			byteSize:       p.ByteSize,
		})
		added = true
	}
	m.prefetchMu.Unlock()

	if added {
		select {
		case m.prefetchWakeCh <- struct{}{}:
		default:
		}
	}
}

func (m *BlobTransferManager) ClearPrefetchQueue() {
	m.prefetchMu.Lock()
	m.prefetchQueue = nil
	m.prefetchQueued = make(map[string]struct{})
	m.prefetchMu.Unlock()
}

// ClearSessionState 在退登、切换账号、重置保险库或鉴权失效时排他栅栏式清理预取队列、待重试缩略图与预签名缓存。
func (m *BlobTransferManager) ClearSessionState() {
	m.commitMu.Lock()
	defer m.commitMu.Unlock()

	m.ClearPrefetchQueue()

	m.thumbMu.Lock()
	m.pendingThumbs = make(map[string]pendingThumbEntry)
	m.thumbMu.Unlock()

	m.flightMu.Lock()
	m.presignGetCache = make(map[string]cachedPresignURL)
	m.flightMu.Unlock()
}

func (m *BlobTransferManager) popPrefetchBatch(maxCount int) []prefetchTask {
	m.prefetchMu.Lock()
	defer m.prefetchMu.Unlock()
	if len(m.prefetchQueue) == 0 {
		return nil
	}
	n := min(maxCount, len(m.prefetchQueue))
	batch := make([]prefetchTask, n)
	copy(batch, m.prefetchQueue[:n])
	m.prefetchQueue = m.prefetchQueue[n:]
	for _, t := range batch {
		delete(m.prefetchQueued, fmt.Sprintf("%d:%s", t.sess.vaultEpoch, t.plainSHA))
	}
	return batch
}

func (m *BlobTransferManager) runPrefetchWorker(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-m.prefetchWakeCh:
		}

		for {
			if ctx.Err() != nil {
				return
			}
			batch := m.popPrefetchBatch(syncproto.MaxPresignBatchSize)
			if len(batch) == 0 {
				break
			}

			cfg := m.cfgMgr.Get()
			currSess := m.getSession()
			if !cfg.SyncEnabled || (cfg.AutoPrefetchMaxMB <= 0 && cfg.AutoPrefetchFileMaxMB <= 0) || currSess.keyRing == nil {
				continue
			}

			var actionable []prefetchTask
			var presignIDs []string
			seenIDs := make(map[string]struct{})

			for _, t := range batch {
				if t.sess.gen != currSess.gen || t.sess.vaultEpoch != currSess.vaultEpoch {
					continue
				}
				if !isWithinPrefetchLimit(cfg, t.primaryType, t.byteSize, t.totalItemBytes) {
					continue
				}
				if fileExistsNonEmpty(m.blobs.BlobPath(t.plainSHA)) {
					if t.primaryType == model.TypeFile && t.itemID != "" {
						m.stagePrefetchedFileItemIfComplete(ctx, t.itemID)
					}
					continue
				}
				actionable = append(actionable, t)
				if m.isInFlightDownload(currSess.vaultEpoch, syncproto.BlobKindBlob, t.plainSHA) {
					continue
				}
				if m.getCachedPresignURL(currSess.vaultEpoch, t.blobID) != "" {
					continue
				}
				if _, dup := seenIDs[t.blobID]; !dup {
					seenIDs[t.blobID] = struct{}{}
					presignIDs = append(presignIDs, t.blobID)
				}
			}

			if len(actionable) == 0 {
				continue
			}

			if len(presignIDs) > 0 {
				pCtx, cancel := context.WithTimeout(ctx, defaultRESTTimeout)
				resp, err := m.client.PresignDownload(pCtx, currSess.gen, syncproto.PresignDownloadRequest{
					VaultEpoch: currSess.vaultEpoch,
					BlobIDs:    presignIDs,
				})
				cancel()
				if err != nil {
					continue
				}
				m.putCachedPresignURLs(currSess.vaultEpoch, resp.URLs)
			}

			sem := make(chan struct{}, blobWorkerConcurrency)
			var wg stdsync.WaitGroup
			for _, t := range actionable {
				if ctx.Err() != nil || m.getSession().gen != currSess.gen {
					break
				}
				select {
				case <-ctx.Done():
				case sem <- struct{}{}:
					wg.Add(1)
					go func(task prefetchTask) {
						defer wg.Done()
						defer func() { <-sem }()
						if _, dlErr := m.DownloadBlob(ctx, currSess, syncproto.BlobKindBlob, task.plainSHA, ""); dlErr == nil {
							if task.primaryType == model.TypeFile && task.itemID != "" {
								m.stagePrefetchedFileItemIfComplete(ctx, task.itemID)
							}
						}
					}(t)
				}
			}
			wg.Wait()
		}
	}
}

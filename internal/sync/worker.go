package sync

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"clipgear/internal/blob"
	"clipgear/internal/platform"
	"clipgear/internal/store"
	"clipgear/pkg/crypto"
	"clipgear/pkg/model"
	"clipgear/pkg/syncproto"
)

const (
	autoRelayMaxSkewMs     = 15_000
	autoRelayBlobTimeout   = 10 * time.Second
	pendingThumbRetryDelay = 220 * time.Millisecond
)

func absInt64(v int64) int64 {
	if v < 0 {
		return -v
	}
	return v
}

func (e *Engine) handleAuthExpired(gen uint64, reason string) {
	e.mu.Lock()
	if e.gen != gen || e.circuit == circuitAuthExpired {
		e.mu.Unlock()
		return
	}
	e.circuit = circuitAuthExpired
	e.lastError = reason
	if e.cfgMgr.Get().SyncEnabled {
		e.state = model.SyncStateAuthExpired
	} else {
		e.state = model.SyncStateDisabled
	}
	wsCancel := e.wsCancel
	e.wsCancel = nil
	e.wsGen = 0
	e.mu.Unlock()

	if wsCancel != nil {
		wsCancel()
	}
	e.blobTransfer.ClearSessionState()
	e.emitStatusAsync()
}

func (e *Engine) handleVaultEpochMismatch(gen uint64, newEpoch int, reason string) {
	cfg := e.cfgMgr.Get()
	e.mu.Lock()
	if e.gen != gen {
		e.mu.Unlock()
		return
	}
	oldKR := e.keyRing
	e.keyRing = nil
	if newEpoch > e.vaultMeta.VaultEpoch {
		e.vaultMeta.VaultEpoch = newEpoch
		e.vaultMeta.Initialized = true
	}
	e.lastError = reason
	if cfg.SyncEnabled {
		e.state = model.SyncStateVaultLocked
	} else {
		e.state = model.SyncStateDisabled
	}
	wsCancel := e.wsCancel
	e.wsCancel = nil
	e.wsGen = 0
	e.mu.Unlock()
	if oldKR != nil {
		oldKR.Destroy()
	}

	if wsCancel != nil {
		wsCancel()
	}
	e.blobTransfer.ClearSessionState()

	if e.creds != nil && cfg.SyncUserID != "" && cfg.SyncServerURL != "" {
		if sc, err := e.loadStoredCredential(cfg.SyncServerURL, cfg.SyncUserID); err == nil {
			sc.VaultKeyBase64 = ""
			sc.ChainKeyBase64 = ""
			sc.KeyGen = 0
			sc.VaultPubKeyBase64 = ""
			if newEpoch > 0 {
				sc.VaultEpoch = newEpoch
			}
			_ = e.saveStoredCredential(cfg.SyncServerURL, cfg.SyncUserID, sc)
		}
	}
	e.emitStatusAsync()
}

func (e *Engine) onWSConnected(gen uint64, isReconnect bool) {
	e.mu.Lock()
	if e.gen != gen {
		e.mu.Unlock()
		return
	}
	wasOffline := e.state == model.SyncStateOffline
	if wasOffline && e.circuit == circuitNone && e.cfgMgr.Get().SyncEnabled && e.keyRing != nil {
		e.state = model.SyncStateIdle
		e.lastError = ""
	}
	e.mu.Unlock()

	if isReconnect || wasOffline {
		select {
		case e.wsEventCh <- struct{}{}:
		default:
		}
	}
	if wasOffline {
		e.emitStatusAsync()
	}
}

func (e *Engine) onWSDisconnected(gen uint64, err error) {
	e.mu.Lock()
	if e.gen != gen {
		e.mu.Unlock()
		return
	}
	changed := false
	if e.circuit == circuitNone && e.cfgMgr.Get().SyncEnabled && e.keyRing != nil && e.state != model.SyncStateOffline {
		e.state = model.SyncStateOffline
		if err != nil {
			e.lastError = err.Error()
		}
		changed = true
	}
	e.mu.Unlock()

	if changed {
		e.emitStatusAsync()
	}
}

func (e *Engine) onWSPoke(gen uint64, latestSeq int64, fromDeviceID string) {
	sess := e.snapshotSession()
	if sess.gen != gen || !sess.enabled || sess.keyRing == nil || sess.circuit != circuitNone {
		return
	}
	// 自推 poke 或已知游标范围内的旧 poke 原地丢弃，零网络请求！
	if (fromDeviceID != "" && fromDeviceID == sess.deviceID) || latestSeq <= sess.lastPulledSeq {
		return
	}

	e.pokeMu.Lock()
	if latestSeq > e.maxSeenPokeSeq {
		e.maxSeenPokeSeq = latestSeq
	}
	e.pokeMu.Unlock()

	select {
	case e.pokeWakeCh <- struct{}{}:
	default:
	}
}

func (e *Engine) onWSVaultReset(gen uint64, newEpoch int) {
	e.handleVaultEpochMismatch(gen, newEpoch, "cloud vault was reset on another device")
}

func (e *Engine) onWSVaultRatchet(gen uint64, vaultEpoch, newKeyGen int) {
	sess := e.snapshotSession()
	if sess.gen != gen || !sess.enabled || sess.keyRing == nil || !sess.keyRing.IsForwardSecure() {
		return
	}
	if vaultEpoch > 0 && vaultEpoch != sess.vaultEpoch {
		return
	}
	if newKeyGen <= sess.keyRing.KeyGen() {
		return
	}
	e.pokeMu.Lock()
	if newKeyGen > e.maxSeenRatchetGen {
		e.maxSeenRatchetGen = newKeyGen
	}
	e.pokeMu.Unlock()

	select {
	case e.ratchetWakeCh <- struct{}{}:
	default:
	}
}

// advanceLocalRatchetTo 在已持有 cycleMu 的前提下将本机 KeyRing 单向推进至 targetKeyGen，
// 先清理本机不再被存活记录引用的 BlobDEK，再原地擦除旧代数内存密钥并覆盖更新系统钥匙串与状态快照。
func (e *Engine) advanceLocalRatchetTo(ctx context.Context, gen uint64, targetKeyGen int) error {
	sess := e.snapshotSession()
	if sess.gen != gen || sess.keyRing == nil || !sess.keyRing.IsForwardSecure() {
		return nil
	}
	if targetKeyGen <= sess.keyRing.KeyGen() {
		return nil
	}
	if err := e.store.PurgeUnreferencedBlobKeys(ctx, sess.vaultEpoch); err != nil {
		return err
	}
	if err := e.store.SetSyncKeyGen(ctx, targetKeyGen, true); err != nil {
		return err
	}
	if err := sess.keyRing.RatchetTo(targetKeyGen); err != nil {
		return err
	}
	if sess.serverURL != "" && sess.userID != "" {
		_ = e.saveKeyRingCredential(sess.serverURL, sess.userID, "", sess.keyRing, sess.vaultEpoch)
	}

	e.mu.Lock()
	if e.gen == gen {
		if targetKeyGen > e.vaultMeta.KeyGen {
			e.vaultMeta.KeyGen = targetKeyGen
		}
	}
	e.mu.Unlock()

	e.emitStatusAsync()
	return nil
}

// ratchetVaultOnce 在已持有 cycleMu 的前提下执行一次零载荷拷贝的前向安全棘轮演进：
// 拉取云端全部存活实体的 78B DEK 头部并重包至下一代，原子提交后彻底擦除本机旧代数密钥与孤儿 BlobDEK。
func (e *Engine) ratchetVaultOnce(ctx context.Context, sess sessionSnapshot) (retErr error) {
	if sess.userID == "" {
		return ErrNotAuthenticated
	}
	if sess.keyRing == nil || sess.vaultEpoch <= 0 {
		return errors.New("sync vault is locked")
	}
	if !sess.keyRing.IsForwardSecure() {
		return errors.New("current vault is legacy v1; reset vault to upgrade to forward-secure v2")
	}

	e.mu.Lock()
	if e.gen != sess.gen {
		e.mu.Unlock()
		return context.Canceled
	}
	if e.cfgMgr.Get().SyncEnabled {
		e.state = model.SyncStateSyncing
	}
	e.mu.Unlock()
	e.emitStatusAsync()

	defer func() {
		if retErr == nil {
			e.mu.Lock()
			if e.gen == sess.gen && e.circuit == circuitNone {
				if e.cfgMgr.Get().SyncEnabled {
					e.state = model.SyncStateIdle
					e.lastError = ""
				} else {
					e.state = model.SyncStateDisabled
				}
			}
			e.mu.Unlock()
			e.emitStatusAsync()
		}
	}()

	for attempt := 0; attempt < 3; attempt++ {
		if ctx.Err() != nil || e.currentGen() != sess.gen {
			return context.Canceled
		}
		hdrResp, err := e.client.GetRatchetHeaders(ctx, sess.gen, sess.vaultEpoch)
		if err != nil {
			return err
		}
		if hdrResp.KeyGen > sess.keyRing.KeyGen() {
			if advErr := e.advanceLocalRatchetTo(ctx, sess.gen, hdrResp.KeyGen); advErr != nil {
				return advErr
			}
			sess = e.snapshotSession()
		}

		targetGen := hdrResp.KeyGen + 1
		wrappedCK, err := sess.keyRing.PrepareRatchet(sess.userID, sess.vaultEpoch, targetGen)
		if err != nil {
			return err
		}

		updates := make([]syncproto.RatchetEntityUpdate, 0, len(hdrResp.Items))
		for _, h := range hdrResp.Items {
			newWrap, rwErr := sess.keyRing.RewrapEntityHeaderV2(
				sess.userID,
				sess.vaultEpoch,
				h.EntityType,
				h.EntityID,
				h.DekWrap,
				h.BodySHA256,
				targetGen,
			)
			if rwErr != nil {
				return rwErr
			}
			updates = append(updates, syncproto.RatchetEntityUpdate{
				EntityType:  h.EntityType,
				EntityID:    h.EntityID,
				ExpectedSeq: h.ServerSeq,
				NewDekWrap:  newWrap,
			})
		}

		updatedMeta, rErr := e.client.RatchetVault(ctx, sess.gen, syncproto.RatchetVaultRequest{
			VaultEpoch:      sess.vaultEpoch,
			ExpectedKeyGen:  hdrResp.KeyGen,
			NewKeyGen:       targetGen,
			WrappedChainKey: wrappedCK,
			Items:           updates,
		})
		if rErr == nil {
			return e.advanceLocalRatchetTo(ctx, sess.gen, updatedMeta.KeyGen)
		}
		if staleGen, isStale := extractStaleKeyGen(rErr); isStale && staleGen > sess.keyRing.KeyGen() {
			if advErr := e.advanceLocalRatchetTo(ctx, sess.gen, staleGen); advErr != nil {
				return advErr
			}
			sess = e.snapshotSession()
			continue
		}
		if isRatchetConflictError(rErr) {
			continue
		}
		return rErr
	}
	return errors.New("vault ratchet conflicted repeatedly with concurrent writes")
}

func (e *Engine) isAutoSyncReady(sess sessionSnapshot) bool {
	return sess.enabled &&
		sess.userID != "" &&
		sess.serverURL != "" &&
		sess.keyRing != nil &&
		sess.vaultEpoch > 0 &&
		sess.circuit == circuitNone
}

func (e *Engine) runManualSyncDirect(ctx context.Context, rotateKeys bool) error {
	e.mu.Lock()
	if e.circuit == circuitQuotaExceeded {
		e.circuit = circuitNone
	}
	e.mu.Unlock()

	e.cycleMu.Lock()
	defer e.cycleMu.Unlock()
	sess := e.snapshotSession()
	if sess.userID == "" {
		return ErrNotAuthenticated
	}
	if sess.keyRing == nil || sess.vaultEpoch <= 0 {
		return errors.New("sync vault is locked")
	}
	_, _, err := e.executeSyncCycle(ctx, sess, true, true)
	if err != nil {
		return err
	}
	if rotateKeys {
		return e.ratchetVaultOnce(ctx, e.snapshotSession())
	}
	return nil
}

func stopTimer(t *time.Timer) {
	if t == nil {
		return
	}
	if !t.Stop() {
		select {
		case <-t.C:
		default:
		}
	}
}

// runWorkerLoop 为客户端唯一同步协调主循环：保证同一时刻最多仅有 1 个同步周期（先 Pull 后 Push）在执行。
func (e *Engine) runWorkerLoop(ctx context.Context) {
	var (
		pendingPull     bool
		pendingPush     bool
		debounceTimer   *time.Timer
		debounceCh      <-chan time.Time
		debounceFirstAt time.Time
		retryTimer      *time.Timer
		retryCh         <-chan time.Time
		retryAttempt    int
		ratchetTimer    *time.Timer
		ratchetCh       <-chan time.Time
	)

	defer func() {
		stopTimer(debounceTimer)
		stopTimer(retryTimer)
		stopTimer(ratchetTimer)
	}()

	scheduleDebounce := func(delay time.Duration) {
		now := time.Now()
		if debounceFirstAt.IsZero() {
			debounceFirstAt = now
		}
		maxDeadline := debounceFirstAt.Add(e.debounceMax)
		target := now.Add(delay)
		if target.After(maxDeadline) {
			target = maxDeadline
		}
		wait := time.Until(target)
		if wait < 0 {
			wait = 0
		}
		stopTimer(debounceTimer)
		debounceTimer = time.NewTimer(wait)
		debounceCh = debounceTimer.C
	}

	clearDebounce := func() {
		stopTimer(debounceTimer)
		debounceCh = nil
		debounceFirstAt = time.Time{}
	}

	scheduleRetry := func(d time.Duration) {
		stopTimer(retryTimer)
		retryTimer = time.NewTimer(d)
		retryCh = retryTimer.C
	}

	clearRetry := func() {
		stopTimer(retryTimer)
		retryCh = nil
	}

	scheduleRatchet := func(d time.Duration) {
		if d <= 0 || ratchetCh != nil {
			return
		}
		ratchetTimer = time.NewTimer(d)
		ratchetCh = ratchetTimer.C
	}

	clearRatchet := func() {
		stopTimer(ratchetTimer)
		ratchetCh = nil
	}

	runReadyCycle := func(forcePull, forcePush bool) error {
		clearDebounce()

		e.cycleMu.Lock()
		sess := e.snapshotSession()
		if !e.isAutoSyncReady(sess) {
			e.cycleMu.Unlock()
			return nil
		}

		doPull := forcePull || pendingPull || !e.isInitialSyncDone(ctx)
		doPush := forcePush || pendingPush
		pendingPull = false
		pendingPush = false
		if doPull && doPush {
			select {
			case <-e.immediateWakeCh:
			default:
			}
			select {
			case <-e.wsEventCh:
			default:
			}
		}

		hasDeferredThumb, needsRatchet, cycleErr := e.executeSyncCycle(ctx, sess, doPull, doPush)
		e.cycleMu.Unlock()

		if cycleErr != nil {
			if doPull {
				pendingPull = true
			}
			if doPush {
				pendingPush = true
			}
			// 仅对网络故障/5xx 临时错误走带抖动指数退避；熔断类错误（413/403/409）绝不后台死循环重试。
			if !isQuotaExceededError(cycleErr) && !isAuthFatalError(cycleErr) && !isVaultEpochMismatchError(cycleErr) {
				backoff := computeJitteredBackoff(e.wsBaseBackoff, e.wsMaxBackoff, retryAttempt)
				retryAttempt++
				scheduleRetry(backoff)
			} else {
				clearRetry()
			}
			return cycleErr
		}

		retryAttempt = 0
		clearRetry()

		if hasDeferredThumb {
			pendingPush = true
			scheduleDebounce(pendingThumbRetryDelay)
		}
		if needsRatchet && e.autoRatchetDelay > 0 {
			scheduleRatchet(e.autoRatchetDelay)
		}

		// 检查周期执行期间是否有更新的远端 poke 到达
		updatedSess := e.snapshotSession()
		e.pokeMu.Lock()
		seenPoke := e.maxSeenPokeSeq
		e.pokeMu.Unlock()
		if seenPoke > updatedSess.lastPulledSeq {
			pendingPull = true
			e.wakeImmediate()
		}
		return nil
	}

	for {
		select {
		case <-ctx.Done():
			return

		case req := <-e.manualReqCh:
			waiters := []manualSyncRequest{req}
		drainManual:
			for {
				select {
				case extra := <-e.manualReqCh:
					waiters = append(waiters, extra)
				default:
					break drainManual
				}
			}

			clearDebounce()
			clearRetry()
			retryAttempt = 0
			wantRotate := false
			for _, w := range waiters {
				if w.rotateKeys {
					wantRotate = true
					break
				}
			}
			if wantRotate {
				clearRatchet()
			}

			// 手动「立即同步」允许尝试从配额超限或离线退避中恢复
			e.mu.Lock()
			if e.circuit == circuitQuotaExceeded {
				e.circuit = circuitNone
			}
			e.mu.Unlock()
			e.reconcileWS()

			e.cycleMu.Lock()
			sess := e.snapshotSession()
			var manualErr error
			switch {
			case sess.userID == "":
				manualErr = ErrNotAuthenticated
			case sess.circuit == circuitAuthExpired:
				manualErr = errors.New("sync authentication expired")
			case sess.keyRing == nil || sess.vaultEpoch <= 0:
				manualErr = errors.New("sync vault is locked")
			default:
				pendingPull = false
				pendingPush = false
				var deferredThumb, needsRatchet bool
				deferredThumb, needsRatchet, manualErr = e.executeSyncCycle(ctx, sess, true, true)
				if manualErr == nil && wantRotate {
					manualErr = e.ratchetVaultOnce(ctx, e.snapshotSession())
					if manualErr != nil {
						e.classifyAndApplyCycleError(sess.gen, manualErr)
					}
					needsRatchet = false
				}
				if deferredThumb && manualErr == nil {
					pendingPush = true
					scheduleDebounce(pendingThumbRetryDelay)
				}
				if needsRatchet && manualErr == nil && e.autoRatchetDelay > 0 {
					scheduleRatchet(e.autoRatchetDelay)
				}
			}
			e.cycleMu.Unlock()

			for _, w := range waiters {
				w.doneCh <- manualErr
			}

		case <-e.cfgChangeCh:
			cfg := e.cfgMgr.Get()
			if !cfg.SyncEnabled {
				clearDebounce()
				clearRetry()
				clearRatchet()
				e.stopWS()
				e.blobTransfer.ClearPrefetchQueue()
				e.mu.Lock()
				e.state = model.SyncStateDisabled
				e.mu.Unlock()
				e.emitStatusAsync()
				continue
			}
			if cfg.AutoPrefetchMaxMB <= 0 && cfg.AutoPrefetchFileMaxMB <= 0 {
				e.blobTransfer.ClearPrefetchQueue()
			}
			e.mu.Lock()
			wasDisabled := e.state == model.SyncStateDisabled
			switch {
			case e.circuit == circuitAuthExpired:
				e.state = model.SyncStateAuthExpired
			case e.circuit == circuitQuotaExceeded:
				e.state = model.SyncStateQuotaExceeded
			case e.keyRing == nil && strings.TrimSpace(cfg.SyncUserID) != "":
				e.state = model.SyncStateVaultLocked
			case strings.TrimSpace(cfg.SyncUserID) != "":
				if e.state == model.SyncStateDisabled {
					e.state = model.SyncStateIdle
				}
			default:
				e.state = model.SyncStateDisabled
			}
			e.mu.Unlock()
			e.reconcileWS()
			e.emitStatusAsync()
			if wasDisabled && e.isAutoSyncReady(e.snapshotSession()) {
				_ = runReadyCycle(true, true)
			}

		case <-e.immediateWakeCh:
			if e.isAutoSyncReady(e.snapshotSession()) {
				_ = runReadyCycle(true, true)
			}

		case <-e.wsEventCh:
			clearRetry()
			retryAttempt = 0
			if e.isAutoSyncReady(e.snapshotSession()) {
				_ = runReadyCycle(true, true)
			}

		case <-e.pokeWakeCh:
			sess := e.snapshotSession()
			if !e.isAutoSyncReady(sess) {
				continue
			}
			e.pokeMu.Lock()
			seen := e.maxSeenPokeSeq
			e.pokeMu.Unlock()
			if seen <= sess.lastPulledSeq {
				continue
			}
			pendingPull = true
			_ = runReadyCycle(true, pendingPush)

		case <-e.localChangeCh:
			pendingPush = true
			sess := e.snapshotSession()
			if !e.isAutoSyncReady(sess) {
				// 熔断或暂停期间仅刷新待推计数展示，绝不触发网络请求循环
				e.emitStatusAsync()
				continue
			}
			scheduleDebounce(e.debounceWindow)

		case <-debounceCh:
			debounceCh = nil
			debounceFirstAt = time.Time{}
			if e.isAutoSyncReady(e.snapshotSession()) {
				_ = runReadyCycle(pendingPull, true)
			}

		case <-retryCh:
			retryCh = nil
			if e.isAutoSyncReady(e.snapshotSession()) {
				_ = runReadyCycle(true, true)
			}

		case <-e.ratchetWakeCh:
			e.cycleMu.Lock()
			sess := e.snapshotSession()
			e.pokeMu.Lock()
			targetGen := e.maxSeenRatchetGen
			e.pokeMu.Unlock()
			if e.isAutoSyncReady(sess) && sess.keyRing.IsForwardSecure() && targetGen > sess.keyRing.KeyGen() {
				_ = e.advanceLocalRatchetTo(ctx, sess.gen, targetGen)
			}
			e.cycleMu.Unlock()

		case <-ratchetCh:
			ratchetCh = nil
			e.cycleMu.Lock()
			sess := e.snapshotSession()
			if e.isAutoSyncReady(sess) && sess.keyRing.IsForwardSecure() {
				if cnt, _ := e.store.CountOutbox(ctx); cnt > 0 {
					_, _, _ = e.executeSyncCycle(ctx, sess, true, true)
					sess = e.snapshotSession()
				}
				if e.isAutoSyncReady(sess) && sess.keyRing.IsForwardSecure() {
					if rErr := e.ratchetVaultOnce(ctx, sess); rErr != nil {
						e.classifyAndApplyCycleError(sess.gen, rErr)
					}
				}
			}
			e.cycleMu.Unlock()
		}
	}
}

func (e *Engine) isInitialSyncDone(ctx context.Context) bool {
	b, err := e.store.GetSyncBinding(ctx)
	return err == nil && b != nil && b.InitialSyncDone && b.PhraseReplayAfter == nil
}

// executeSyncCycle 在已持有 cycleMu 的前提下串行执行一次「先 Pull 后 Push」同步周期。
func (e *Engine) executeSyncCycle(
	ctx context.Context,
	sess sessionSnapshot,
	doPull bool,
	doPush bool,
) (deferredThumb bool, needsRatchet bool, err error) {
	e.mu.Lock()
	if e.gen != sess.gen {
		e.mu.Unlock()
		return false, false, context.Canceled
	}
	if e.cfgMgr.Get().SyncEnabled {
		e.state = model.SyncStateSyncing
	}
	e.mu.Unlock()
	e.emitStatusAsync()

	var cycleErr error
	if doPull {
		cycleErr = e.runPull(ctx, sess)
		// 若远端增量合入在跨 ID 同 content_hash 对称合并中向本地 sync_outbox 写入了败出方墓碑/合并更新，当轮立即串联执行 runPush 收敛。
		if cycleErr == nil && !doPush {
			if cnt, cntErr := e.store.CountOutbox(ctx); cntErr == nil && cnt > 0 {
				doPush = true
			}
		}
	}
	if cycleErr == nil && doPush {
		// 重新快照以拿到 runPull 更新后的最新 lastPulledSeq
		sess = e.snapshotSession()
		if sess.keyRing != nil && sess.circuit == circuitNone {
			deferredThumb, needsRatchet, cycleErr = e.runPush(ctx, sess)
		}
	}
	if cycleErr == nil && !doPull && !doPush {
		// 即使无需推拉也确认状态收敛
	}

	if cycleErr != nil {
		e.classifyAndApplyCycleError(sess.gen, cycleErr)
		return false, false, cycleErr
	}

	if !needsRatchet && sess.keyRing != nil && sess.keyRing.IsForwardSecure() {
		if b, bErr := e.store.GetSyncBinding(ctx); bErr == nil && b != nil && b.PendingFSRatchet {
			needsRatchet = true
		}
	}

	nowMs := time.Now().UnixMilli()
	e.mu.Lock()
	if e.gen == sess.gen {
		e.lastSyncAt = nowMs
		e.lastError = ""
		if e.circuit == circuitNone {
			if e.cfgMgr.Get().SyncEnabled {
				e.state = model.SyncStateIdle
			} else {
				e.state = model.SyncStateDisabled
			}
		}
	}
	e.mu.Unlock()
	e.emitStatusAsync()
	return deferredThumb, needsRatchet, nil
}

func (e *Engine) classifyAndApplyCycleError(gen uint64, err error) {
	if errors.Is(err, context.Canceled) && e.currentGen() != gen {
		return
	}
	if isAuthFatalError(err) {
		e.handleAuthExpired(gen, err.Error())
		return
	}
	if isVaultEpochMismatchError(err) {
		e.handleVaultEpochMismatch(gen, 0, err.Error())
		return
	}
	if isQuotaExceededError(err) {
		e.mu.Lock()
		if e.gen == gen {
			e.circuit = circuitQuotaExceeded
			e.lastError = err.Error()
			if e.cfgMgr.Get().SyncEnabled {
				e.state = model.SyncStateQuotaExceeded
			}
		}
		e.mu.Unlock()
		e.emitStatusAsync()
		return
	}

	e.mu.Lock()
	if e.gen == gen && e.circuit == circuitNone {
		e.lastError = err.Error()
		if e.cfgMgr.Get().SyncEnabled {
			e.state = model.SyncStateOffline
		}
	}
	e.mu.Unlock()
	e.emitStatusAsync()
}

func decodeSyncEntities(sess sessionSnapshot, items []syncproto.SyncEntity) ([]store.RemoteDecodedEntity, int, error) {
	out := make([]store.RemoteDecodedEntity, 0, len(items))
	maxObservedGen := 0
	for _, ent := range items {
		dec := store.RemoteDecodedEntity{
			ServerSeq:       ent.ServerSeq,
			EntityType:      ent.EntityType,
			EntityID:        ent.EntityID,
			ClientUpdatedAt: ent.ClientUpdatedAt,
			DeletedAt:       ent.DeletedAt,
			OriginDeviceID:  ent.OriginDeviceID,
		}
		if ent.DeletedAt == nil {
			if len(ent.Ciphertext) >= crypto.EntityHeaderLenV2 && ent.Ciphertext[0] == crypto.CipherVersionV2 {
				if _, hdrGen, hErr := crypto.InspectEntityHeaderV2(ent.Ciphertext[:crypto.EntityHeaderLenV2]); hErr == nil && hdrGen > maxObservedGen {
					maxObservedGen = hdrGen
				}
			}
			plainJSON, err := sess.keyRing.OpenEntity(sess.userID, sess.vaultEpoch, ent.EntityType, ent.EntityID, ent.Ciphertext)
			if err != nil {
				return nil, 0, fmt.Errorf("decrypt remote %s %s: %w", ent.EntityType, ent.EntityID, err)
			}
			switch ent.EntityType {
			case syncproto.EntityTypeClipItem:
				var p syncproto.ClipItemPayload
				if err := json.Unmarshal(plainJSON, &p); err != nil {
					return nil, 0, fmt.Errorf("unmarshal clip_item %s: %w", ent.EntityID, err)
				}
				dec.Clip = &p
			case syncproto.EntityTypeCollection:
				var p syncproto.CollectionPayload
				if err := json.Unmarshal(plainJSON, &p); err != nil {
					return nil, 0, fmt.Errorf("unmarshal collection %s: %w", ent.EntityID, err)
				}
				dec.Col = &p
			case syncproto.EntityTypeCollectionItem:
				var p syncproto.CollectionItemPayload
				if err := json.Unmarshal(plainJSON, &p); err != nil {
					return nil, 0, fmt.Errorf("unmarshal collection_item %s: %w", ent.EntityID, err)
				}
				dec.Link = &p
			case syncproto.EntityTypePhraseGroup:
				var p syncproto.PhraseGroupPayload
				if err := json.Unmarshal(plainJSON, &p); err != nil {
					return nil, 0, fmt.Errorf("unmarshal phrase_group %s: %w", ent.EntityID, err)
				}
				dec.PhraseGroup = &p
			case syncproto.EntityTypePhraseSlot:
				var p syncproto.PhraseSlotPayload
				if err := json.Unmarshal(plainJSON, &p); err != nil {
					return nil, 0, fmt.Errorf("unmarshal phrase_slot %s: %w", ent.EntityID, err)
				}
				dec.PhraseSlot = &p
			case syncproto.EntityTypeUserSettings:
				var p syncproto.UserSettingsPayload
				if err := json.Unmarshal(plainJSON, &p); err != nil {
					return nil, 0, fmt.Errorf("unmarshal user_settings %s: %w", ent.EntityID, err)
				}
				dec.Settings = &p
			case syncproto.EntityTypeScratchNote:
				var p syncproto.ScratchNotePayload
				if err := json.Unmarshal(plainJSON, &p); err != nil {
					return nil, 0, fmt.Errorf("unmarshal scratch_note %s: %w", ent.EntityID, err)
				}
				dec.ScratchNote = &p
			}
		}
		out = append(out, dec)
	}
	return out, maxObservedGen, nil
}

func pickNewerRelay(a, b *store.RelayCandidate) *store.RelayCandidate {
	if b == nil {
		return a
	}
	if a == nil {
		return b
	}
	if b.RemoteCopiedAt > a.RemoteCopiedAt || (b.RemoteCopiedAt == a.RemoteCopiedAt && b.ItemID > a.ItemID) {
		return b
	}
	return a
}

func (e *Engine) pullSnapshotPage(ctx context.Context, sess sessionSnapshot, after int64, scope string) (*syncproto.PullResponse, error) {
	if e.currentGen() != sess.gen {
		return nil, context.Canceled
	}
	page, err := e.client.PullChanges(ctx, sess.gen, sess.vaultEpoch, after, syncproto.MaxPullLimit, syncproto.PullOptions{Snapshot: scope})
	if err != nil {
		return nil, err
	}
	if page.ResetRequired {
		return nil, errors.New("同步服务无法继续读取历史快照，请更新同步服务后重试")
	}
	if page.HasMore && page.NextSeq <= after {
		return nil, errors.New("snapshot cursor did not advance")
	}
	e.updateQuotaMetrics(sess.gen, page.UsedBytes, page.QuotaBytes)
	return page, nil
}

func (e *Engine) replayPhrases(ctx context.Context, sess sessionSnapshot, after int64) error {
	for {
		page, err := e.pullSnapshotPage(ctx, sess, after, syncproto.SnapshotPhrases)
		if err != nil {
			return err
		}
		// Servers predating snapshot scopes can include unrelated history.
		phrases := slices.DeleteFunc(page.Items, func(ent syncproto.SyncEntity) bool {
			return ent.EntityType != syncproto.EntityTypePhraseGroup && ent.EntityType != syncproto.EntityTypePhraseSlot
		})
		decoded, obsGen, err := decodeSyncEntities(sess, phrases)
		if err != nil {
			return err
		}
		if obsGen > sess.keyRing.KeyGen() {
			_ = e.advanceLocalRatchetTo(ctx, sess.gen, obsGen)
		}
		batch, err := e.store.ApplyRemoteBatch(ctx, store.RemoteBatchInput{
			LocalDeviceID: sess.deviceID, VaultEpoch: sess.vaultEpoch, Entities: decoded,
		})
		if err != nil {
			return err
		}
		if batch.PhrasesChanged && e.events != nil {
			e.events.Emit("phrases:changed", map[string]any{"reason": "synced"})
		}
		if !page.HasMore {
			return e.store.SetPhraseReplayAfter(ctx, nil)
		}
		after = page.NextSeq
		if err := e.store.SetPhraseReplayAfter(ctx, &after); err != nil {
			return err
		}
	}
}

// runPull 执行增量快照拉取（after_seq > 0 携带 exclude_device_id 彻底消除自推回显）及 resetRequired 过期墓碑快照对账。
func (e *Engine) runPull(ctx context.Context, sess sessionSnapshot) error {
	binding, err := e.store.GetSyncBinding(ctx)
	if err != nil {
		return err
	}
	wasInitialSyncDone := binding.InitialSyncDone
	prevLastSyncAt := binding.LastSyncAt
	afterSeq := binding.LastPulledSeq
	if binding.PhraseReplayAfter != nil {
		if err := e.replayPhrases(ctx, sess, *binding.PhraseReplayAfter); err != nil {
			return err
		}
	}

	localLastCapturedAtMs, _ := e.store.MaxLocalDeviceCopiedAt(ctx, sess.deviceID)

	var (
		anyChanged        bool
		anyPhrasesChanged bool
		anyScratchChanged bool
		latestSettings    *syncproto.UserSettingsPayload
		allThumbs         []store.PendingThumbDownload
		allPrefetch       []store.PendingBlobPrefetch
		allSyncedFileItem []string
		bestRelay         *store.RelayCandidate
		isSnapshot        bool
		maxPulledKeyGen   int
	)

	for {
		if ctx.Err() != nil || e.currentGen() != sess.gen {
			return context.Canceled
		}

		excludeDev := ""
		if wasInitialSyncDone && afterSeq > 0 {
			excludeDev = sess.deviceID
		}

		resp, pullErr := e.client.PullChanges(ctx, sess.gen, sess.vaultEpoch, afterSeq, syncproto.DefaultPullLimit, syncproto.PullOptions{ExcludeDeviceID: excludeDev})
		if pullErr != nil {
			return pullErr
		}
		e.updateQuotaMetrics(sess.gen, resp.UsedBytes, resp.QuotaBytes)
		if resp.KeyGen > maxPulledKeyGen {
			maxPulledKeyGen = resp.KeyGen
		}

		if resp.ResetRequired {
			isSnapshot = true
			snapChanged, snapPhrasesChanged, snapScratchChanged, snapSettings, snapThumbs, snapPrefetch, snapFileItems, finalSeq, snapErr := e.runSnapshotReconciliation(ctx, sess, prevLastSyncAt)
			if snapErr != nil {
				return snapErr
			}
			if snapChanged {
				anyChanged = true
			}
			if snapPhrasesChanged {
				anyPhrasesChanged = true
			}
			if snapScratchChanged {
				anyScratchChanged = true
			}
			if snapSettings != nil {
				latestSettings = snapSettings
			}
			allThumbs = append(allThumbs, snapThumbs...)
			allPrefetch = append(allPrefetch, snapPrefetch...)
			allSyncedFileItem = append(allSyncedFileItem, snapFileItems...)
			afterSeq = finalSeq
			break
		}

		if len(resp.Items) > 0 {
			decoded, obsGen, decErr := decodeSyncEntities(sess, resp.Items)
			if decErr != nil {
				return decErr
			}
			if obsGen > maxPulledKeyGen {
				maxPulledKeyGen = obsGen
			}
			batchRes, applyErr := e.store.ApplyRemoteBatch(ctx, store.RemoteBatchInput{
				LocalDeviceID: sess.deviceID,
				VaultEpoch:    sess.vaultEpoch,
				NowMs:         time.Now().UnixMilli(),
				Entities:      decoded,
			})
			if applyErr != nil {
				return applyErr
			}
			if batchRes.Changed {
				anyChanged = true
			}
			if batchRes.PhrasesChanged {
				anyPhrasesChanged = true
			}
			if batchRes.ScratchNotesChanged {
				anyScratchChanged = true
			}
			if batchRes.AppliedSettings != nil {
				latestSettings = batchRes.AppliedSettings
			}
			allThumbs = append(allThumbs, batchRes.Thumbs...)
			allPrefetch = append(allPrefetch, batchRes.Prefetches...)
			allSyncedFileItem = append(allSyncedFileItem, batchRes.SyncedFileItemIDs...)
			bestRelay = pickNewerRelay(bestRelay, batchRes.LatestRelay)
		}

		afterSeq = resp.NextSeq
		doneNow := wasInitialSyncDone || !resp.HasMore
		nowMs := time.Now().UnixMilli()
		if err := e.store.SetSyncCursor(ctx, afterSeq, nowMs, doneNow); err != nil {
			return err
		}
		e.mu.Lock()
		if e.gen == sess.gen {
			e.lastPulledSeq = afterSeq
			e.lastSyncAt = nowMs
		}
		e.mu.Unlock()

		if !resp.HasMore {
			break
		}
	}

	if maxPulledKeyGen > sess.keyRing.KeyGen() {
		if err := e.advanceLocalRatchetTo(ctx, sess.gen, maxPulledKeyGen); err != nil {
			return err
		}
	} else if anyChanged && sess.keyRing.IsForwardSecure() && sess.keyRing.KeyGen() > 1 {
		_ = e.store.PurgeUnreferencedBlobKeys(ctx, sess.vaultEpoch)
	}

	if anyChanged && e.events != nil {
		e.events.Emit("clip:changed", map[string]any{
			"reason": "synced",
			"itemId": "",
		})
	}
	if anyPhrasesChanged && e.events != nil {
		e.events.Emit("phrases:changed", map[string]any{
			"reason": "synced",
		})
	}
	if anyScratchChanged && e.events != nil {
		e.events.Emit("scratchpad:changed", map[string]any{
			"reason": "synced",
		})
	}
	if latestSettings != nil {
		e.applyRemoteUserSettings(*latestSettings)
	}

	// 始终走 DownloadThumbnails：当无新增且无前序遗留项时 O(1) 内存返回；若有前序瞬断遗留缩略图则即便游标已推进也能自动补下自愈。
	if thumbErr := e.blobTransfer.DownloadThumbnails(ctx, sess, allThumbs); thumbErr != nil {
		return thumbErr
	}

	if len(allSyncedFileItem) > 0 {
		e.blobTransfer.StageReadySyncedFiles(ctx, allSyncedFileItem)
	}
	if len(allPrefetch) > 0 {
		e.blobTransfer.EnqueuePrefetches(sess, allPrefetch)
	}

	if !isSnapshot && bestRelay != nil {
		e.maybeRelayClipboard(ctx, sess, wasInitialSyncDone, localLastCapturedAtMs, bestRelay)
	}
	return nil
}

func (e *Engine) runSnapshotReconciliation(
	ctx context.Context,
	sess sessionSnapshot,
	prevLastSyncAt int64,
) (changed bool, phrasesChanged bool, scratchChanged bool, appliedSettings *syncproto.UserSettingsPayload, thumbs []store.PendingThumbDownload, prefetches []store.PendingBlobPrefetch, fileItemIDs []string, finalSeq int64, err error) {
	aliveClipIDs := make(map[string]struct{})
	aliveColIDs := make(map[string]struct{})
	aliveLinkIDs := make(map[string]struct{})
	alivePhraseGroupIDs := make(map[string]struct{})
	alivePhraseSlotIDs := make(map[string]struct{})
	aliveScratchNoteIDs := make(map[string]struct{})

	afterSeq := int64(0)
	for {
		if ctx.Err() != nil || e.currentGen() != sess.gen {
			return false, false, false, nil, nil, nil, nil, 0, context.Canceled
		}
		pageResp, pullErr := e.pullSnapshotPage(ctx, sess, afterSeq, syncproto.SnapshotAll)
		if pullErr != nil {
			return false, false, false, nil, nil, nil, nil, 0, pullErr
		}
		if pageResp.KeyGen > sess.keyRing.KeyGen() {
			_ = e.advanceLocalRatchetTo(ctx, sess.gen, pageResp.KeyGen)
		}

		for _, ent := range pageResp.Items {
			if ent.DeletedAt != nil {
				continue
			}
			switch ent.EntityType {
			case syncproto.EntityTypeClipItem:
				aliveClipIDs[ent.EntityID] = struct{}{}
			case syncproto.EntityTypeCollection:
				aliveColIDs[ent.EntityID] = struct{}{}
			case syncproto.EntityTypeCollectionItem:
				aliveLinkIDs[ent.EntityID] = struct{}{}
			case syncproto.EntityTypePhraseGroup:
				alivePhraseGroupIDs[ent.EntityID] = struct{}{}
			case syncproto.EntityTypePhraseSlot:
				alivePhraseSlotIDs[ent.EntityID] = struct{}{}
			case syncproto.EntityTypeScratchNote:
				aliveScratchNoteIDs[ent.EntityID] = struct{}{}
			}
		}

		if len(pageResp.Items) > 0 {
			decoded, obsGen, decErr := decodeSyncEntities(sess, pageResp.Items)
			if decErr != nil {
				return false, false, false, nil, nil, nil, nil, 0, decErr
			}
			if obsGen > sess.keyRing.KeyGen() {
				_ = e.advanceLocalRatchetTo(ctx, sess.gen, obsGen)
			}
			batchRes, applyErr := e.store.ApplyRemoteBatch(ctx, store.RemoteBatchInput{
				LocalDeviceID: sess.deviceID,
				VaultEpoch:    sess.vaultEpoch,
				NowMs:         time.Now().UnixMilli(),
				Entities:      decoded,
			})
			if applyErr != nil {
				return false, false, false, nil, nil, nil, nil, 0, applyErr
			}
			if batchRes.Changed {
				changed = true
			}
			if batchRes.PhrasesChanged {
				phrasesChanged = true
			}
			if batchRes.ScratchNotesChanged {
				scratchChanged = true
			}
			if batchRes.AppliedSettings != nil {
				appliedSettings = batchRes.AppliedSettings
			}
			thumbs = append(thumbs, batchRes.Thumbs...)
			prefetches = append(prefetches, batchRes.Prefetches...)
			fileItemIDs = append(fileItemIDs, batchRes.SyncedFileItemIDs...)
		}

		afterSeq = pageResp.NextSeq
		if !pageResp.HasMore {
			// The last surviving row may precede the retained tombstone cutoff.
			afterSeq = max(afterSeq, pageResp.MinRetainedSeq)
			break
		}
	}

	nowMs := time.Now().UnixMilli()
	recChanged, recErr := e.store.FinalizeSnapshotReconciliation(ctx, prevLastSyncAt, aliveClipIDs, aliveColIDs, aliveLinkIDs, nowMs)
	if recErr != nil {
		return false, false, false, nil, nil, nil, nil, 0, recErr
	}
	if recChanged {
		changed = true
	}
	recPhrasesChanged, recPErr := e.store.FinalizePhraseSnapshotReconciliation(ctx, prevLastSyncAt, alivePhraseGroupIDs, alivePhraseSlotIDs, nowMs)
	if recPErr != nil {
		return false, false, false, nil, nil, nil, nil, 0, recPErr
	}
	if recPhrasesChanged {
		phrasesChanged = true
	}
	recScratchChanged, recSErr := e.store.FinalizeScratchNoteSnapshotReconciliation(ctx, prevLastSyncAt, aliveScratchNoteIDs, nowMs)
	if recSErr != nil {
		return false, false, false, nil, nil, nil, nil, 0, recSErr
	}
	if recScratchChanged {
		scratchChanged = true
	}

	if err := e.store.SetSyncCursor(ctx, afterSeq, nowMs, true); err != nil {
		return false, false, false, nil, nil, nil, nil, 0, err
	}
	e.mu.Lock()
	if e.gen == sess.gen {
		e.lastPulledSeq = afterSeq
		e.lastSyncAt = nowMs
	}
	e.mu.Unlock()

	return changed, phrasesChanged, scratchChanged, appliedSettings, thumbs, prefetches, fileItemIDs, afterSeq, nil
}

// maybeRelayClipboard 严格校验设计规范 6.5 节五重触发条件，满足时以 markSelfWrite=true 写入本机系统剪贴板。
func (e *Engine) maybeRelayClipboard(
	ctx context.Context,
	sess sessionSnapshot,
	wasInitialSyncDone bool,
	localLastCapturedAtMs int64,
	relay *store.RelayCandidate,
) {
	if e.clipboard == nil || relay == nil {
		return
	}
	cfg := e.cfgMgr.Get()
	// 条件 1: 开启 AutoRelayClipboard 且未暂停本地采集
	if !cfg.AutoRelayClipboard || cfg.PauseCapture {
		return
	}
	// 条件 2: 已完成首次全量同步（且调用前已排除 resetRequired 快照对账）
	if !wasInitialSyncDone {
		return
	}
	// 条件 3: 来自其他设备
	if relay.OriginDeviceID == "" || relay.OriginDeviceID == cfg.DeviceID {
		return
	}
	// 条件 4: 确系新复制动作（prevLocalCopiedAt < remoteCopiedAt）、时间偏差 <= 15s 且新于本机最近采集时间
	nowMs := time.Now().UnixMilli()
	if relay.PrevLocalCopiedAt >= relay.RemoteCopiedAt {
		return
	}
	if absInt64(nowMs-relay.RemoteCopiedAt) > autoRelayMaxSkewMs {
		return
	}
	if relay.RemoteCopiedAt <= localLastCapturedAtMs {
		return
	}

	// 核实记录仍存活未删除并读取完整格式字节
	detail, formats, err := e.store.GetItemByID(ctx, relay.ItemID)
	if err != nil || detail == nil {
		return
	}

	relayCtx, cancel := context.WithTimeout(ctx, autoRelayBlobTimeout)
	defer cancel()

	if detail.PrimaryType == model.TypeFile {
		syncedFiles, totalBytes, hasSynced := model.ParseSyncedFilesMeta(detail.PreviewMeta)
		if !hasSynced || cfg.AutoPrefetchFileMaxMB <= 0 {
			return
		}
		maxAutoBytes := int64(cfg.AutoPrefetchFileMaxMB) * 1024 * 1024
		if totalBytes > maxAutoBytes {
			return
		}
		stagedPaths, stErr := e.blobTransfer.StageItemFiles(relayCtx, detail.ID, syncedFiles, formats)
		if stErr != nil || len(stagedPaths) == 0 {
			return
		}
		if latestLocal, lErr := e.store.MaxLocalDeviceCopiedAt(ctx, sess.deviceID); lErr == nil && relay.RemoteCopiedAt <= latestLocal {
			return
		}
		if echoSup, ok := e.store.(store.ClipboardEchoSuppressor); ok {
			keys := make([]string, 0, len(syncedFiles)*2+2)
			if detail.ContentHash != "" {
				keys = append(keys, "relay:"+detail.ContentHash, "transient:"+detail.ContentHash)
			}
			for _, sf := range syncedFiles {
				if sf.SHA256 != "" {
					low := strings.ToLower(sf.SHA256)
					keys = append(keys, "relay:file-sha256:"+low, "transient:file-sha256:"+low)
				}
			}
			echoSup.RecordClipboardEcho(keys, 12*time.Second)
		}
		_ = e.clipboard.WriteFormats(nil, stagedPaths, true)
		return
	}

	outFormats := make([]platform.FormatData, 0, len(formats))
	for _, f := range formats {
		var raw []byte
		if f.BlobHash != "" {
			var bErr error
			raw, bErr = e.blobs.GetBytesContext(relayCtx, f.BlobHash)
			if bErr != nil {
				return
			}
		} else {
			raw = f.InlineData
		}
		outFormats = append(outFormats, platform.FormatData{
			UTI:   f.UTIType,
			Bytes: raw,
		})
	}
	if len(outFormats) == 0 && detail.PlainText != "" {
		outFormats = append(outFormats, platform.FormatData{
			UTI:   "public.utf8-plain-text",
			Bytes: []byte(detail.PlainText),
		})
	}
	if len(outFormats) == 0 {
		return
	}

	// 条件 5: 强制携带 markSelfWrite = true 防止本机监听循环回采，并登记接力指纹抑制第三方远控软件回写乒乓
	if echoSup, ok := e.store.(store.ClipboardEchoSuppressor); ok {
		keys := make([]string, 0, 4)
		if detail.ContentHash != "" {
			keys = append(keys, "relay:"+detail.ContentHash, "transient:"+detail.ContentHash)
		}
		if detail.PreviewMeta != "" {
			var metaMap map[string]any
			if json.Unmarshal([]byte(detail.PreviewMeta), &metaMap) == nil {
				if bh, _ := metaMap["blobHash"].(string); bh != "" {
					keys = append(keys, "relay:blob:"+bh, "transient:blob:"+bh)
				}
			}
		}
		echoSup.RecordClipboardEcho(keys, 12*time.Second)
	}
	_ = e.clipboard.WriteFormats(outFormats, nil, true)
}

func extractClipImageBlobHash(clip *syncproto.ClipItemPayload) string {
	if clip == nil {
		return ""
	}
	if clip.PreviewMeta != "" {
		var metaMap map[string]any
		if json.Unmarshal([]byte(clip.PreviewMeta), &metaMap) == nil {
			if bh, ok := metaMap["blobHash"].(string); ok && bh != "" {
				return bh
			}
		}
	}
	for _, f := range clip.Formats {
		if f.PlainBlobSHA != "" {
			return f.PlainBlobSHA
		}
	}
	return ""
}

func isPermanentMissingFormatBlobError(err error) bool {
	if errors.Is(err, os.ErrNotExist) ||
		errors.Is(err, blob.ErrInvalidHash) ||
		errors.Is(err, blob.ErrBlobHashMismatch) ||
		errors.Is(err, crypto.ErrDecryptionFailed) ||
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

// runPush 读取本地 sync_outbox 候选，先去重上传关联加密 Blob，再批量推送实体（内联消解 conflicts 并对 ERR_MISSING_BLOB / ERR_VAULT_KEY_GEN_STALE 自动收敛）。
func (e *Engine) runPush(ctx context.Context, sess sessionSnapshot) (deferredThumb bool, needsRatchet bool, err error) {
	seenPhraseConflicts := make(map[string]int64)
	for {
		if ctx.Err() != nil || e.currentGen() != sess.gen {
			return false, false, context.Canceled
		}

		nowMs := time.Now().UnixMilli()
		candidates, listErr := e.store.ListOutboxCandidates(ctx, syncproto.MaxPushBatchSize, nowMs)
		if listErr != nil {
			return false, false, listErr
		}
		if len(candidates) == 0 {
			remCount, _ := e.store.CountOutbox(ctx)
			return remCount > 0, needsRatchet, nil
		}

		pushItems := make([]syncproto.PushEntityItem, 0, len(candidates))
		pushedCands := make([]store.OutboxCandidate, 0, len(candidates))
		var uploadSpecs []blobUploadSpec
		var allBatchBlobIDs []string
		batchHasTombstone := false
		isFS := sess.keyRing.IsForwardSecure()

		for _, cand := range candidates {
			if cand.DeletedAt != nil {
				batchHasTombstone = true
				pushItems = append(pushItems, syncproto.PushEntityItem{
					EntityType:      cand.EntityType,
					EntityID:        cand.EntityID,
					ClientUpdatedAt: cand.UpdatedAt,
					DeletedAt:       cand.DeletedAt,
				})
				pushedCands = append(pushedCands, cand)
				continue
			}

			var (
				plainJSON []byte
				blobIDs   []string
				candSpecs []blobUploadSpec
				mErr      error
			)

			switch cand.EntityType {
			case syncproto.EntityTypeClipItem:
				if cand.ClipPayload == nil {
					_ = e.store.AckOutboxItem(ctx, cand.Seq, cand.EntityType, cand.EntityID)
					continue
				}
				payload := *cand.ClipPayload

				if payload.ThumbPlainSHA != "" {
					imgHash := extractClipImageBlobHash(&payload)
					thumbPath := e.blobs.ThumbPath(imgHash)
					var thumbBlobID string
					var thumbBlobDEK []byte
					if isFS {
						tCred, tErr := e.store.GetOrCreateBlobCredential(ctx, sess.vaultEpoch, syncproto.BlobKindThumb, payload.ThumbPlainSHA)
						if tErr != nil {
							return false, false, tErr
						}
						thumbBlobID = tCred.BlobID
						thumbBlobDEK = tCred.BlobDEK
					} else {
						thumbBlobID = sess.keyRing.DeriveBlobID(syncproto.BlobKindThumb, payload.ThumbPlainSHA)
					}
					unsyncedCheck, _ := e.store.FilterUnsyncedBlobs(ctx, sess.vaultEpoch, []string{thumbBlobID})
					if len(unsyncedCheck) == 0 || fileExistsNonEmpty(thumbPath) {
						payload.ThumbBlobID = thumbBlobID
						payload.ThumbBlobDEK = thumbBlobDEK
						blobIDs = append(blobIDs, thumbBlobID)
						tPath := thumbPath
						candSpecs = append(candSpecs, blobUploadSpec{
							Kind:     syncproto.BlobKindThumb,
							PlainSHA: payload.ThumbPlainSHA,
							BlobID:   thumbBlobID,
							BlobDEK:  thumbBlobDEK,
							LoadPlain: func(_ context.Context) ([]byte, error) {
								return os.ReadFile(tPath)
							},
						})
					} else {
						payload.ThumbPlainSHA = ""
						payload.ThumbBlobID = ""
						payload.ThumbBlobDEK = nil
					}
				}

				validFormats := make([]syncproto.FormatPayload, 0, len(cand.ClipPayload.Formats))
				for _, f := range cand.ClipPayload.Formats {
					plainSHA := f.PlainBlobSHA
					if plainSHA == "" {
						validFormats = append(validFormats, f)
						continue
					}
					var remoteBlobID string
					var remoteBlobDEK []byte
					if isFS {
						bCred, bErr := e.store.GetOrCreateBlobCredential(ctx, sess.vaultEpoch, syncproto.BlobKindBlob, plainSHA)
						if bErr != nil {
							return false, false, bErr
						}
						remoteBlobID = bCred.BlobID
						remoteBlobDEK = bCred.BlobDEK
					} else {
						remoteBlobID = sess.keyRing.DeriveBlobID(syncproto.BlobKindBlob, plainSHA)
					}
					unsyncedBlob, fErr := e.store.FilterUnsyncedBlobs(ctx, sess.vaultEpoch, []string{remoteBlobID})
					if fErr != nil {
						return false, false, fErr
					}
					if len(unsyncedBlob) > 0 && !fileExistsNonEmpty(e.blobs.BlobPath(plainSHA)) {
						// 本地未缓存该外部大对象（如 AutoPrefetchMaxMB=0 懒加载记录遭遇 ResetVault 清空云端旧对象），尝试按需拉取确认；
						// 若远端亦永久不存在（404 / ERR_MISSING_BLOB），剥离该格式避免阻塞整批出箱与死循环重试。
						if ensErr := e.blobs.EnsureBlob(ctx, plainSHA); ensErr != nil {
							if isPermanentMissingFormatBlobError(ensErr) {
								continue
							}
							return false, false, ensErr
						}
					}

					f.RemoteBlobID = remoteBlobID
					f.BlobDEK = remoteBlobDEK
					validFormats = append(validFormats, f)
					blobIDs = append(blobIDs, remoteBlobID)
					shaCopy := plainSHA
					candSpecs = append(candSpecs, blobUploadSpec{
						Kind:     syncproto.BlobKindBlob,
						PlainSHA: shaCopy,
						BlobID:   remoteBlobID,
						BlobDEK:  remoteBlobDEK,
						LoadPlain: func(loadCtx context.Context) ([]byte, error) {
							if b, gErr := e.blobs.GetBytes(shaCopy); gErr == nil {
								return b, nil
							}
							return e.blobs.GetBytesContext(loadCtx, shaCopy)
						},
					})
				}

				hasValidPayload := false
				for _, vf := range validFormats {
					if vf.PlainBlobSHA != "" || len(vf.InlineData) > 0 || (payload.PrimaryType == model.TypeFile && vf.ByteSize == 0) {
						hasValidPayload = true
						break
					}
				}
				if payload.PrimaryType == model.TypeFile {
					if syncedFiles, _, ok := model.ParseSyncedFilesMeta(payload.PreviewMeta); !ok || len(validFormats) < len(syncedFiles) {
						hasValidPayload = false
					}
				}
				if ((payload.PrimaryType == model.TypeImage || payload.PrimaryType == model.TypeFile) && !hasValidPayload) || (len(validFormats) == 0 && payload.PlainText == "") {
					// 原图或全部格式已在本地与云端双端永久缺失，直接确认移除该陈旧出箱项（且不上传其孤儿缩略图），绝不毒化整批推送或空转刷接口。
					if err := e.store.AckOutboxItem(ctx, cand.Seq, cand.EntityType, cand.EntityID); err != nil {
						return false, false, err
					}
					continue
				}
				payload.Formats = validFormats
				plainJSON, mErr = json.Marshal(payload)

			case syncproto.EntityTypeCollection:
				if cand.ColPayload == nil {
					_ = e.store.AckOutboxItem(ctx, cand.Seq, cand.EntityType, cand.EntityID)
					continue
				}
				plainJSON, mErr = json.Marshal(cand.ColPayload)

			case syncproto.EntityTypeCollectionItem:
				if cand.LinkPayload == nil {
					_ = e.store.AckOutboxItem(ctx, cand.Seq, cand.EntityType, cand.EntityID)
					continue
				}
				plainJSON, mErr = json.Marshal(cand.LinkPayload)

			case syncproto.EntityTypePhraseGroup:
				if cand.PhraseGroupPayload == nil {
					_ = e.store.AckOutboxItem(ctx, cand.Seq, cand.EntityType, cand.EntityID)
					continue
				}
				plainJSON, mErr = json.Marshal(cand.PhraseGroupPayload)

			case syncproto.EntityTypePhraseSlot:
				if cand.PhraseSlotPayload == nil {
					_ = e.store.AckOutboxItem(ctx, cand.Seq, cand.EntityType, cand.EntityID)
					continue
				}
				plainJSON, mErr = json.Marshal(cand.PhraseSlotPayload)

			case syncproto.EntityTypeUserSettings:
				if cand.SettingsPayload == nil {
					_ = e.store.AckOutboxItem(ctx, cand.Seq, cand.EntityType, cand.EntityID)
					continue
				}
				plainJSON, mErr = json.Marshal(cand.SettingsPayload)

			case syncproto.EntityTypeScratchNote:
				if cand.ScratchNotePayload == nil {
					_ = e.store.AckOutboxItem(ctx, cand.Seq, cand.EntityType, cand.EntityID)
					continue
				}
				plainJSON, mErr = json.Marshal(cand.ScratchNotePayload)

			default:
				_ = e.store.AckOutboxItem(ctx, cand.Seq, cand.EntityType, cand.EntityID)
				continue
			}

			if mErr != nil {
				return false, false, mErr
			}

			ciphertext, sealErr := sess.keyRing.SealEntity(sess.userID, sess.vaultEpoch, cand.EntityType, cand.EntityID, plainJSON)
			if sealErr != nil {
				return false, false, sealErr
			}

			uploadSpecs = append(uploadSpecs, candSpecs...)
			allBatchBlobIDs = append(allBatchBlobIDs, blobIDs...)
			pushItems = append(pushItems, syncproto.PushEntityItem{
				EntityType:      cand.EntityType,
				EntityID:        cand.EntityID,
				Ciphertext:      ciphertext,
				BlobIDs:         blobIDs,
				ClientUpdatedAt: cand.UpdatedAt,
			})
			pushedCands = append(pushedCands, cand)
		}

		if len(pushItems) == 0 {
			if len(candidates) >= syncproto.MaxPushBatchSize {
				continue
			}
			break
		}

		for i := range pushItems {
			item := &pushItems[i]
			if item.EntityType == syncproto.EntityTypePhraseSlot {
				// A shared cursor cannot prove that this particular slot was applied.
				observed := seenPhraseConflicts[item.EntityID]
				item.PhraseObservedSeq = &observed
			}
		}
		if err := e.blobTransfer.EnsureBlobsUploaded(ctx, sess, uploadSpecs); err != nil {
			return false, false, err
		}

		pushResp, pushErr := e.client.PushEntities(ctx, sess.gen, syncproto.PushRequest{
			VaultEpoch: sess.vaultEpoch,
			Items:      pushItems,
		})
		if pushErr != nil {
			if staleGen, isStale := extractStaleKeyGen(pushErr); isStale && isFS && staleGen > sess.keyRing.KeyGen() {
				if advErr := e.advanceLocalRatchetTo(ctx, sess.gen, staleGen); advErr != nil {
					return false, false, advErr
				}
				sess = e.snapshotSession()
				continue
			}
			// 若服务端因孤儿回收清理了某未引用 sync_blobs 返回 400 ERR_MISSING_BLOB，清除本地 synced_blobs 缓存原地补传重试 1 次！
			if missingIDs, isMissing := extractMissingBlobIDs(pushErr); isMissing {
				toUnmark := missingIDs
				if len(toUnmark) == 0 {
					toUnmark = allBatchBlobIDs
				}
				if err := e.store.UnmarkBlobsSynced(ctx, toUnmark); err != nil {
					return false, false, err
				}
				if reupErr := e.blobTransfer.EnsureBlobsUploaded(ctx, sess, uploadSpecs); reupErr != nil {
					// 若重传阶段发现某懒加载对象在本地与远端均已永久不存在，进入下一轮循环自动剥离/确认该项，不阻断其余健康候选。
					if isPermanentMissingFormatBlobError(reupErr) {
						continue
					}
					return false, false, reupErr
				}
				pushResp, pushErr = e.client.PushEntities(ctx, sess.gen, syncproto.PushRequest{
					VaultEpoch: sess.vaultEpoch,
					Items:      pushItems,
				})
			}
		}
		if pushErr != nil {
			return false, false, pushErr
		}

		if batchHasTombstone && isFS {
			needsRatchet = true
			_ = e.store.MarkPendingFSRatchet(ctx)
		}

		e.updateQuotaMetrics(sess.gen, pushResp.UsedBytes, pushResp.QuotaBytes)

		conflictSet := make(map[string]struct{}, len(pushResp.Conflicts))
		if len(pushResp.Conflicts) > 0 {
			for _, cf := range pushResp.Conflicts {
				conflictSet[cf.EntityType+"|"+cf.EntityID] = struct{}{}
				if cf.EntityType == syncproto.EntityTypePhraseSlot {
					seenPhraseConflicts[cf.EntityID] = cf.ServerSeq
				}
			}
			decodedConflicts, obsGen, decErr := decodeSyncEntities(sess, pushResp.Conflicts)
			if decErr != nil {
				return false, false, decErr
			}
			if obsGen > sess.keyRing.KeyGen() {
				if advErr := e.advanceLocalRatchetTo(ctx, sess.gen, obsGen); advErr != nil {
					return false, false, advErr
				}
				sess = e.snapshotSession()
			}
			cfRes, applyErr := e.store.ApplyRemoteBatch(ctx, store.RemoteBatchInput{
				LocalDeviceID: sess.deviceID,
				VaultEpoch:    sess.vaultEpoch,
				NowMs:         time.Now().UnixMilli(),
				Entities:      decodedConflicts,
			})
			if applyErr != nil {
				return false, false, applyErr
			}
			if cfRes.Changed && e.events != nil {
				e.events.Emit("clip:changed", map[string]any{
					"reason": "synced",
					"itemId": "",
				})
			}
			if cfRes.PhrasesChanged && e.events != nil {
				e.events.Emit("phrases:changed", map[string]any{
					"reason": "synced",
				})
			}
			if cfRes.ScratchNotesChanged && e.events != nil {
				e.events.Emit("scratchpad:changed", map[string]any{
					"reason": "synced",
				})
			}
			if cfRes.AppliedSettings != nil {
				e.applyRemoteUserSettings(*cfRes.AppliedSettings)
			}
			if len(cfRes.Thumbs) > 0 {
				if err := e.blobTransfer.DownloadThumbnails(ctx, sess, cfRes.Thumbs); err != nil {
					return false, false, err
				}
			}
			if len(cfRes.SyncedFileItemIDs) > 0 {
				e.blobTransfer.StageReadySyncedFiles(ctx, cfRes.SyncedFileItemIDs)
			}
			if len(cfRes.Prefetches) > 0 {
				e.blobTransfer.EnqueuePrefetches(sess, cfRes.Prefetches)
			}
		}

		for _, cand := range pushedCands {
			if _, hasConflict := conflictSet[cand.EntityType+"|"+cand.EntityID]; hasConflict {
				continue
			}
			if err := e.store.AckOutboxItem(ctx, cand.Seq, cand.EntityType, cand.EntityID); err != nil {
				return false, false, err
			}
		}

		syncDoneAt := time.Now().UnixMilli()
		currBinding, _ := e.store.GetSyncBinding(ctx)
		pulledSeq := sess.lastPulledSeq
		if currBinding != nil && currBinding.LastPulledSeq > pulledSeq {
			pulledSeq = currBinding.LastPulledSeq
		}
		_ = e.store.SetSyncCursor(ctx, pulledSeq, syncDoneAt, true)
		e.mu.Lock()
		if e.gen == sess.gen {
			e.lastSyncAt = syncDoneAt
		}
		e.mu.Unlock()

		if len(candidates) < syncproto.MaxPushBatchSize && len(pushResp.Conflicts) == 0 {
			break
		}
	}

	remCount, _ := e.store.CountOutbox(ctx)
	return remCount > 0, needsRatchet, nil
}

package sync

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"runtime"
	"strings"
	stdsync "sync"
	"sync/atomic"
	"time"

	"clipgear/internal/blob"
	"clipgear/internal/config"
	"clipgear/internal/history"
	"clipgear/internal/platform"
	"clipgear/internal/store"
	"clipgear/pkg/crypto"
	"clipgear/pkg/model"
	"clipgear/pkg/syncproto"
)

const (
	defaultDebounceWindow   = 300 * time.Millisecond
	defaultDebounceMax      = 1500 * time.Millisecond
	defaultAutoRatchetDelay = 5 * time.Minute
)

var (
	ErrAccountSwitchConfirmRequired = errors.New("switching to a different sync account requires ClearLocalOnSwitch confirmation")
	ErrNotAuthenticated             = errors.New("sync account is not logged in")
	ErrVaultNotInitialized          = errors.New("cloud vault is not initialized yet")
)

// Controller 定义供桌面宿主（internal/app）与前端绑定调用的云同步门面契约。
type Controller interface {
	GetStatus(ctx context.Context) (*model.SyncStatus, error)
	CheckAccountSwitch(ctx context.Context, serverURL, username string) (*model.SyncAccountSwitchCheck, error)
	Register(ctx context.Context, input model.SyncAuthInput) (*model.SyncStatus, error)
	Login(ctx context.Context, input model.SyncAuthInput) (*model.SyncStatus, error)
	UpdateServerURL(ctx context.Context, newServerURL string) (*model.SyncStatus, error)
	Logout(ctx context.Context) (*model.SyncStatus, error)

	InitVault(ctx context.Context, syncPassphrase string) (*model.SyncStatus, error)
	UnlockVault(ctx context.Context, syncPassphrase string) (*model.SyncStatus, error)
	ChangePassphrase(ctx context.Context, oldPassphrase, newPassphrase string) error
	ResetVault(ctx context.Context, newPassphrase string) (*model.SyncStatus, error)

	TriggerSyncNow(ctx context.Context) (*model.SyncStatus, error)
	RotateSyncKeys(ctx context.Context) (*model.SyncStatus, error)
	ListDevices(ctx context.Context) ([]model.DeviceInfo, error)
	RenameDevice(ctx context.Context, deviceID, newName string) error
	RevokeDevice(ctx context.Context, deviceID string) error

	NotifyLocalChange()
	OnConfigChanged()
}

var (
	_ Controller              = (*Engine)(nil)
	_ blob.RemoteBlobProvider = (*Engine)(nil)
)

type circuitKind int

const (
	circuitNone circuitKind = iota
	circuitQuotaExceeded
	circuitAuthExpired
)

type storedCredential struct {
	RefreshToken      string `json:"refreshToken"`
	VaultKeyBase64    string `json:"vaultKeyBase64,omitempty"`
	ChainKeyBase64    string `json:"chainKeyBase64,omitempty"`
	KeyGen            int    `json:"keyGen,omitempty"`
	VaultPubKeyBase64 string `json:"vaultPubKeyBase64,omitempty"`
	VaultEpoch        int    `json:"vaultEpoch,omitempty"`
}

func (sc storedCredential) hasVaultSecret() bool {
	return (sc.ChainKeyBase64 != "" && sc.VaultPubKeyBase64 != "" && sc.KeyGen >= 1) || sc.VaultKeyBase64 != ""
}

func restoreKeyRingFromCredential(sc storedCredential) (*crypto.KeyRing, int, []byte) {
	if sc.ChainKeyBase64 != "" && sc.VaultPubKeyBase64 != "" && sc.KeyGen >= 1 {
		rawCK, errCK := base64.StdEncoding.DecodeString(sc.ChainKeyBase64)
		rawPub, errPub := base64.StdEncoding.DecodeString(sc.VaultPubKeyBase64)
		defer crypto.ZeroBytes(rawCK)
		if errCK == nil && errPub == nil {
			if kr, err := crypto.NewForwardSecureKeyRing(rawCK, sc.KeyGen, rawPub); err == nil {
				return kr, sc.KeyGen, rawPub
			}
		}
	}
	if sc.VaultKeyBase64 != "" {
		rawVK, err := base64.StdEncoding.DecodeString(sc.VaultKeyBase64)
		defer crypto.ZeroBytes(rawVK)
		if err == nil {
			if kr, err := crypto.NewKeyRing(rawVK); err == nil {
				return kr, 0, nil
			}
		}
	}
	return nil, 0, nil
}

func encodeKeyRingCredential(refreshTok string, kr *crypto.KeyRing, vaultEpoch int) storedCredential {
	sc := storedCredential{
		RefreshToken: refreshTok,
		VaultEpoch:   vaultEpoch,
	}
	if kr == nil {
		return sc
	}
	if kr.IsForwardSecure() {
		ck := kr.ChainKey()
		defer crypto.ZeroBytes(ck)
		pub := kr.VaultPubKey()
		sc.ChainKeyBase64 = base64.StdEncoding.EncodeToString(ck)
		sc.KeyGen = kr.KeyGen()
		sc.VaultPubKeyBase64 = base64.StdEncoding.EncodeToString(pub)
		return sc
	}
	vk := kr.VaultKey()
	defer crypto.ZeroBytes(vk)
	sc.VaultKeyBase64 = base64.StdEncoding.EncodeToString(vk)
	return sc
}

type sessionSnapshot struct {
	gen           uint64
	enabled       bool
	serverURL     string
	userID        string
	username      string
	deviceID      string
	vaultInit     bool
	vaultEpoch    int
	keyRing       *crypto.KeyRing
	circuit       circuitKind
	lastPulledSeq int64
}

type manualSyncRequest struct {
	rotateKeys bool
	doneCh     chan error
}

// EngineOption 配置桌面客户端同步引擎的可选参数。
type EngineOption func(*Engine)

// WithKDFParams 自定义初始化/改密/重置保险库时使用的 Argon2id KDF 参数（单测可注入 FastTestKDFParams）。
func WithKDFParams(p crypto.KDFParams) EngineOption {
	return func(e *Engine) {
		e.kdfParams = p
	}
}

// WithHTTPClient 注入自定义 HTTP 客户端（用于测试自定义传输或断网门控）。
func WithHTTPClient(hc *http.Client) EngineOption {
	return func(e *Engine) {
		if hc != nil {
			e.customHTTP = hc
		}
	}
}

// WithDebounce 自定义本地变更防抖窗口与最大聚合等待上限。
func WithDebounce(window, maxWait time.Duration) EngineOption {
	return func(e *Engine) {
		if window > 0 {
			e.debounceWindow = window
		}
		if maxWait >= window && maxWait > 0 {
			e.debounceMax = maxWait
		}
	}
}

// WithBackoff 自定义断线指数退避的起始间隔与最大上限。
func WithBackoff(base, maxDur time.Duration) EngineOption {
	return func(e *Engine) {
		if base > 0 {
			e.wsBaseBackoff = base
		}
		if maxDur >= base && maxDur > 0 {
			e.wsMaxBackoff = maxDur
		}
	}
}

// WithTargetOS 指定偏好设置同步使用的操作系统标识（默认 runtime.GOOS，供跨平台同步单测注入 darwin/windows）。
func WithTargetOS(goos string) EngineOption {
	return func(e *Engine) {
		if trimmed := strings.TrimSpace(goos); trimmed != "" {
			e.targetOS = trimmed
		}
	}
}

// WithAutoRatchetDelay 自定义删除墓碑推送后自动触发前向安全棘轮演进的合并延迟（默认 5m，传 <=0 表示禁用后台自动定时仅允许手动轮换）。
func WithAutoRatchetDelay(d time.Duration) EngineOption {
	return func(e *Engine) {
		e.autoRatchetDelay = d
	}
}

// Engine 为桌面端零知识端到端加密同步引擎核心实例。
type Engine struct {
	cfgMgr    config.Manager
	store     store.Store
	blobs     blob.Manager
	creds     platform.CredentialStore
	clipboard platform.ClipboardProvider
	events    history.EventEmitter

	kdfParams         crypto.KDFParams
	customHTTP        *http.Client
	debounceWindow    time.Duration
	debounceMax       time.Duration
	autoRatchetDelay  time.Duration
	wsBaseBackoff     time.Duration
	wsMaxBackoff      time.Duration
	targetOS          string
	applyingRemoteCfg atomic.Bool

	client       *APIClient
	blobTransfer *BlobTransferManager

	sessionOpMu stdsync.Mutex
	cycleMu     stdsync.Mutex
	credMu      stdsync.Mutex

	mu            stdsync.RWMutex
	stopping      bool
	gen           uint64
	state         model.SyncState
	lastError     string
	usedBytes     int64
	quotaBytes    int64
	vaultMeta     syncproto.VaultMetadata
	keyRing       *crypto.KeyRing
	circuit       circuitKind
	lastPulledSeq int64
	lastSyncAt    int64
	wsGen         uint64
	wsCancel      context.CancelFunc

	pokeMu            stdsync.Mutex
	maxSeenPokeSeq    int64
	maxSeenRatchetGen int

	localChangeCh   chan struct{}
	pokeWakeCh      chan struct{}
	ratchetWakeCh   chan struct{}
	wsEventCh       chan struct{}
	wsWakeBackoffCh chan struct{}
	cfgChangeCh     chan struct{}
	immediateWakeCh chan struct{}
	manualReqCh     chan manualSyncRequest

	startMu    stdsync.Mutex
	started    bool
	rootCtx    context.Context
	rootCancel context.CancelFunc
	unsubCfg   func()
	bgWG       stdsync.WaitGroup
	wsWG       stdsync.WaitGroup
}

// NewEngine 创建桌面同步引擎实例。
func NewEngine(
	cfgMgr config.Manager,
	st store.Store,
	blobs blob.Manager,
	creds platform.CredentialStore,
	clipboard platform.ClipboardProvider,
	events history.EventEmitter,
	opts ...EngineOption,
) *Engine {
	e := &Engine{
		cfgMgr:          cfgMgr,
		store:           st,
		blobs:           blobs,
		creds:           creds,
		clipboard:       clipboard,
		events:          events,
		kdfParams:       crypto.DefaultKDFParams,
		debounceWindow:   defaultDebounceWindow,
		debounceMax:      defaultDebounceMax,
		autoRatchetDelay: defaultAutoRatchetDelay,
		wsBaseBackoff:    defaultWSBaseBackoff,
		wsMaxBackoff:     defaultWSMaxBackoff,
		targetOS:         runtime.GOOS,
		gen:              1,
		state:            model.SyncStateDisabled,
		rootCtx:          context.Background(),
		localChangeCh:    make(chan struct{}, 1),
		pokeWakeCh:       make(chan struct{}, 1),
		ratchetWakeCh:    make(chan struct{}, 1),
		wsEventCh:       make(chan struct{}, 1),
		wsWakeBackoffCh: make(chan struct{}, 1),
		cfgChangeCh:     make(chan struct{}, 1),
		immediateWakeCh: make(chan struct{}, 1),
		manualReqCh:     make(chan manualSyncRequest, 16),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(e)
		}
	}

	e.client = newAPIClient(e.customHTTP, e.persistRefreshedToken, e.handleAuthExpired)
	e.blobTransfer = newBlobTransferManager(
		cfgMgr,
		st,
		blobs,
		e.client,
		events,
		&e.bgWG,
		e.snapshotSession,
		e.updateQuotaMetrics,
	)
	if cfgMgr != nil {
		e.unsubCfg = cfgMgr.Subscribe(func(oldCfg, newCfg config.AppConfig) {
			e.handleConfigChanged(oldCfg, newCfg)
		})
	}
	return e
}

func (e *Engine) effectiveOS() string {
	if e.targetOS != "" {
		return e.targetOS
	}
	return runtime.GOOS
}

func (e *Engine) handleConfigChanged(oldCfg, newCfg config.AppConfig) {
	e.OnConfigChanged()
	if e.applyingRemoteCfg.Load() || e.store == nil {
		return
	}

	effOS := e.effectiveOS()
	osKey := config.NormalizeSettingsOSKey(effOS)
	nowMs := time.Now().UnixMilli()

	if !config.EqualSyncedSettingsForOS(oldCfg, newCfg, effOS) {
		common, osPart := newCfg.ExtractSyncedSettings(effOS)
		if err := e.store.RecordLocalSettingsChange(context.Background(), osKey, common, osPart, newCfg.SyncSettingsEnabled, nowMs); err == nil && newCfg.SyncSettingsEnabled {
			e.NotifyLocalChange()
		}
		return
	}

	if !oldCfg.SyncSettingsEnabled && newCfg.SyncSettingsEnabled {
		stored, storedTs, err := e.store.GetStoredUserSettings(context.Background())
		if err == nil && stored != nil && storedTs > 0 {
			// 若本地已有缓存的偏好设置快照（例如禁用期间远端拉下或本地曾改过），对齐应用并确保待推项唤醒
			e.applyRemoteUserSettings(*stored)
			common, osPart := e.cfgMgr.Get().ExtractSyncedSettings(effOS)
			_ = e.store.SeedInitialSettingsIfUnset(context.Background(), osKey, common, osPart, true, nowMs)
			e.NotifyLocalChange()
			return
		}
		common, osPart := newCfg.ExtractSyncedSettings(effOS)
		if err := e.store.SeedInitialSettingsIfUnset(context.Background(), osKey, common, osPart, true, nowMs); err == nil {
			e.NotifyLocalChange()
		}
	}
}

func (e *Engine) applyRemoteUserSettings(p syncproto.UserSettingsPayload) {
	if e.cfgMgr == nil {
		return
	}
	cfg := e.cfgMgr.Get()
	if !cfg.SyncSettingsEnabled {
		return
	}
	e.applyingRemoteCfg.Store(true)
	defer e.applyingRemoteCfg.Store(false)
	effOS := e.effectiveOS()
	_, _ = e.cfgMgr.Update(func(c *config.AppConfig) error {
		c.ApplySyncedSettings(p, effOS)
		return nil
	})
}

// Start 恢复已持久化的同步会话并启动单飞协调主循环、WebSocket 守卫与后台低优预取器。
func (e *Engine) Start(ctx context.Context) {
	if ctx == nil {
		ctx = context.Background()
	}

	e.startMu.Lock()
	if e.started {
		e.startMu.Unlock()
		return
	}
	e.mu.RLock()
	alreadyStopping := e.stopping
	e.mu.RUnlock()
	if alreadyStopping {
		e.startMu.Unlock()
		return
	}
	e.started = true
	e.rootCtx, e.rootCancel = context.WithCancel(ctx)
	rootCtx := e.rootCtx

	e.client.setBaseContext(rootCtx)
	e.restorePersistedSession(rootCtx)

	if e.unsubCfg == nil && e.cfgMgr != nil {
		e.unsubCfg = e.cfgMgr.Subscribe(func(oldCfg, newCfg config.AppConfig) {
			e.handleConfigChanged(oldCfg, newCfg)
		})
	}

	e.blobTransfer.start(rootCtx)

	e.bgWG.Add(2)
	e.startMu.Unlock()

	go func() {
		defer e.bgWG.Done()
		<-rootCtx.Done()
		e.startMu.Lock()
		unsub := e.unsubCfg
		e.unsubCfg = nil
		e.startMu.Unlock()
		if unsub != nil {
			unsub()
		}
		e.stopWS()
		e.blobTransfer.markStopping()
	}()
	go func() {
		defer e.bgWG.Done()
		e.runWorkerLoop(rootCtx)
	}()

	e.reconcileWS()
	e.wakeImmediate()
	e.emitStatusAsync()
}

// Wait 阻塞等待全部后台协程（协调主循环、WebSocket 监听、预取队列及单飞下载任务）安全退出。
func (e *Engine) Wait() {
	e.mu.Lock()
	e.stopping = true
	wsCancel := e.wsCancel
	e.wsCancel = nil
	e.wsGen = 0
	oldKR := e.keyRing
	e.keyRing = nil
	e.mu.Unlock()
	if oldKR != nil {
		oldKR.Destroy()
	}

	e.startMu.Lock()
	cancel := e.rootCancel
	unsub := e.unsubCfg
	e.unsubCfg = nil
	e.startMu.Unlock()

	if unsub != nil {
		unsub()
	}
	if wsCancel != nil {
		wsCancel()
	}
	if cancel != nil {
		cancel()
	}
	e.blobTransfer.markStopping()

	e.bgWG.Wait()
	e.wsWG.Wait()
}

// FetchBlob 实现 blob.RemoteBlobProvider，供快速预览与粘贴链路透明按需穿透拉取加密原图或大格式对象。
func (e *Engine) FetchBlob(ctx context.Context, plainSHA256 string) ([]byte, error) {
	if !blob.IsValidSHA256Hex(plainSHA256) {
		return nil, blob.ErrInvalidHash
	}
	sess := e.snapshotSession()
	if sess.userID == "" {
		return nil, ErrNotAuthenticated
	}
	if sess.keyRing == nil || sess.vaultEpoch <= 0 {
		return nil, errors.New("sync vault is locked")
	}
	return e.blobTransfer.DownloadBlob(ctx, sess, syncproto.BlobKindBlob, plainSHA256, "")
}

func (e *Engine) NotifyLocalChange() {
	select {
	case e.localChangeCh <- struct{}{}:
	default:
	}
}

func (e *Engine) OnConfigChanged() {
	select {
	case e.cfgChangeCh <- struct{}{}:
	default:
	}
}

func (e *Engine) wakeImmediate() {
	select {
	case e.immediateWakeCh <- struct{}{}:
	default:
	}
}

func (e *Engine) restorePersistedSession(ctx context.Context) {
	cfg := e.cfgMgr.Get()
	binding, err := e.store.GetSyncBinding(ctx)
	if err != nil || binding == nil {
		binding = &store.SyncBinding{}
	}

	serverURL := platform.NormalizeServerURL(cfg.SyncServerURL)
	userID := strings.TrimSpace(cfg.SyncUserID)
	username := strings.TrimSpace(cfg.SyncUsername)
	if userID == "" && binding.BoundUserID != "" {
		serverURL = platform.NormalizeServerURL(binding.BoundServerURL)
		userID = binding.BoundUserID
		username = binding.BoundUsername
	}
	if userID == "" || serverURL == "" {
		e.mu.Lock()
		e.state = model.SyncStateDisabled
		e.mu.Unlock()
		return
	}

	cred, credErr := e.loadStoredCredential(serverURL, userID)
	e.mu.Lock()
	e.gen++
	gen := e.gen
	e.lastPulledSeq = binding.LastPulledSeq
	e.lastSyncAt = binding.LastSyncAt
	e.vaultMeta = syncproto.VaultMetadata{
		Initialized: binding.VaultEpoch > 0,
		VaultEpoch:  binding.VaultEpoch,
	}

	if credErr != nil || strings.TrimSpace(cred.RefreshToken) == "" {
		e.circuit = circuitAuthExpired
		if cfg.SyncEnabled {
			e.state = model.SyncStateAuthExpired
			e.lastError = "session credential missing or expired"
		} else {
			e.state = model.SyncStateDisabled
		}
		e.mu.Unlock()
		return
	}

	var kr *crypto.KeyRing
	if cred.VaultEpoch > 0 && cred.hasVaultSecret() {
		if parsedKR, parsedGen, parsedPub := restoreKeyRingFromCredential(cred); parsedKR != nil {
			kr = parsedKR
			e.vaultMeta.Initialized = true
			e.vaultMeta.VaultEpoch = cred.VaultEpoch
			e.vaultMeta.KeyGen = parsedGen
			e.vaultMeta.VaultPubKey = parsedPub
		}
	}
	e.keyRing = kr
	e.circuit = circuitNone

	switch {
	case !cfg.SyncEnabled:
		e.state = model.SyncStateDisabled
	case kr == nil:
		e.state = model.SyncStateVaultLocked
	default:
		e.state = model.SyncStateIdle
	}
	e.mu.Unlock()

	e.client.setSession(gen, serverURL, userID, cfg.DeviceID, "", cred.RefreshToken, 0)
	_ = username
}

func (e *Engine) loadStoredCredential(serverURL, userID string) (storedCredential, error) {
	if e.creds == nil {
		return storedCredential{}, platform.ErrSecretNotFound
	}
	e.credMu.Lock()
	defer e.credMu.Unlock()

	raw, err := e.creds.GetSecret(platform.FormatCredentialAccount(serverURL, userID))
	if err != nil {
		return storedCredential{}, err
	}
	var sc storedCredential
	if err := json.Unmarshal(raw, &sc); err != nil {
		return storedCredential{}, err
	}
	return sc, nil
}

func (e *Engine) saveKeyRingCredential(serverURL, userID, fallbackRefresh string, kr *crypto.KeyRing, vaultEpoch int) error {
	if e.creds == nil {
		return nil
	}
	e.credMu.Lock()
	defer e.credMu.Unlock()

	refreshTok := e.client.snapshotAuth().refreshToken
	if refreshTok == "" {
		refreshTok = fallbackRefresh
	}
	if refreshTok == "" {
		if raw, err := e.creds.GetSecret(platform.FormatCredentialAccount(serverURL, userID)); err == nil {
			var prev storedCredential
			if json.Unmarshal(raw, &prev) == nil {
				refreshTok = prev.RefreshToken
			}
		}
	}
	sc := encodeKeyRingCredential(refreshTok, kr, vaultEpoch)
	raw, err := json.Marshal(sc)
	if err != nil {
		return err
	}
	return e.creds.SetSecret(platform.FormatCredentialAccount(serverURL, userID), raw)
}

func (e *Engine) saveStoredCredential(serverURL, userID string, sc storedCredential) error {
	if e.creds == nil {
		return nil
	}
	e.credMu.Lock()
	defer e.credMu.Unlock()

	raw, err := json.Marshal(sc)
	if err != nil {
		return err
	}
	return e.creds.SetSecret(platform.FormatCredentialAccount(serverURL, userID), raw)
}

func (e *Engine) persistRefreshedToken(gen uint64, serverURL, userID, newRefreshToken string) error {
	if e.currentGen() != gen || e.creds == nil {
		return nil
	}
	e.credMu.Lock()
	defer e.credMu.Unlock()

	var sc storedCredential
	if raw, err := e.creds.GetSecret(platform.FormatCredentialAccount(serverURL, userID)); err == nil {
		_ = json.Unmarshal(raw, &sc)
	}
	sc.RefreshToken = newRefreshToken
	out, err := json.Marshal(sc)
	if err != nil {
		return err
	}
	return e.creds.SetSecret(platform.FormatCredentialAccount(serverURL, userID), out)
}

func (e *Engine) currentGen() uint64 {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.gen
}

func (e *Engine) snapshotSession() sessionSnapshot {
	cfg := e.cfgMgr.Get()
	e.mu.RLock()
	defer e.mu.RUnlock()
	return sessionSnapshot{
		gen:           e.gen,
		enabled:       cfg.SyncEnabled,
		serverURL:     platform.NormalizeServerURL(cfg.SyncServerURL),
		userID:        strings.TrimSpace(cfg.SyncUserID),
		username:      strings.TrimSpace(cfg.SyncUsername),
		deviceID:      cfg.DeviceID,
		vaultInit:     e.vaultMeta.Initialized,
		vaultEpoch:    e.vaultMeta.VaultEpoch,
		keyRing:       e.keyRing,
		circuit:       e.circuit,
		lastPulledSeq: e.lastPulledSeq,
	}
}

func (e *Engine) updateQuotaMetrics(gen uint64, usedBytes, quotaBytes int64) {
	e.mu.Lock()
	if e.gen == gen {
		e.usedBytes = usedBytes
		if quotaBytes > 0 {
			e.quotaBytes = quotaBytes
		}
	}
	e.mu.Unlock()
}

func (e *Engine) stopWS() {
	e.mu.Lock()
	cancel := e.wsCancel
	e.wsCancel = nil
	e.wsGen = 0
	e.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (e *Engine) reconcileWS() {
	e.startMu.Lock()
	started := e.started
	rootCtx := e.rootCtx
	e.startMu.Unlock()
	if !started || rootCtx.Err() != nil {
		return
	}

	cfg := e.cfgMgr.Get()
	serverURL := platform.NormalizeServerURL(cfg.SyncServerURL)
	userID := strings.TrimSpace(cfg.SyncUserID)

	e.mu.Lock()
	if e.stopping || rootCtx.Err() != nil {
		cancel := e.wsCancel
		e.wsCancel = nil
		e.wsGen = 0
		e.mu.Unlock()
		if cancel != nil {
			cancel()
		}
		return
	}
	shouldRun := cfg.SyncEnabled &&
		serverURL != "" &&
		userID != "" &&
		e.keyRing != nil &&
		e.vaultMeta.VaultEpoch > 0 &&
		e.circuit != circuitAuthExpired

	if !shouldRun {
		cancel := e.wsCancel
		e.wsCancel = nil
		e.wsGen = 0
		e.mu.Unlock()
		if cancel != nil {
			cancel()
		}
		return
	}

	if e.wsCancel != nil && e.wsGen == e.gen {
		e.mu.Unlock()
		select {
		case e.wsWakeBackoffCh <- struct{}{}:
		default:
		}
		return
	}

	prevCancel := e.wsCancel
	wsCtx, wsCancel := context.WithCancel(rootCtx)
	gen := e.gen
	e.wsGen = gen
	e.wsCancel = wsCancel
	e.wsWG.Add(1)
	e.mu.Unlock()

	if prevCancel != nil {
		prevCancel()
	}

	go func() {
		defer e.wsWG.Done()
		e.runWSLoop(wsCtx, gen, serverURL)
	}()
}

// GetStatus 组装当前实时同步状态快照。
func (e *Engine) GetStatus(ctx context.Context) (*model.SyncStatus, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	cfg := e.cfgMgr.Get()
	var outboxCount int64
	if strings.TrimSpace(cfg.SyncUserID) != "" {
		outboxCount, _ = e.store.CountOutbox(ctx)
	}
	binding, _ := e.store.GetSyncBinding(ctx)

	e.mu.RLock()
	st := e.state
	lastErr := e.lastError
	vaultInit := e.vaultMeta.Initialized
	vaultEpoch := e.vaultMeta.VaultEpoch
	vaultKeyGen := e.vaultMeta.KeyGen
	kr := e.keyRing
	usedBytes := e.usedBytes
	quotaBytes := e.quotaBytes
	lastSyncAt := e.lastSyncAt
	e.mu.RUnlock()

	fsActive := vaultKeyGen >= 1
	if kr != nil && kr.IsForwardSecure() {
		fsActive = true
		if g := kr.KeyGen(); g > vaultKeyGen {
			vaultKeyGen = g
		}
	}

	if binding != nil && binding.LastSyncAt > lastSyncAt {
		lastSyncAt = binding.LastSyncAt
	}
	if !cfg.SyncEnabled {
		st = model.SyncStateDisabled
	}

	return &model.SyncStatus{
		State:              st,
		Enabled:            cfg.SyncEnabled,
		ServerURL:          cfg.SyncServerURL,
		UserID:             cfg.SyncUserID,
		Username:           cfg.SyncUsername,
		VaultInitialized:   vaultInit,
		VaultEpoch:         vaultEpoch,
		ForwardSecrecy:     fsActive,
		KeyGen:             vaultKeyGen,
		UsedBytes:          usedBytes,
		QuotaBytes:         quotaBytes,
		LastSyncAt:         lastSyncAt,
		PendingOutboxCount: outboxCount,
		LastError:          lastErr,
	}, nil
}

func (e *Engine) emitStatusAsync() {
	if e.events == nil {
		return
	}
	st, err := e.GetStatus(context.Background())
	if err == nil && st != nil {
		e.events.Emit("sync:status", st)
	}
}

// CheckAccountSwitch 比对活跃绑定与退登历史记忆（LastBoundServerURL / LastBoundUsername），识别跨账号切换。
// 当用户名一致仅服务端连接地址改变（如同一 NAS 在公网域名与局域网 IP 之间切换）时不提前拦截，交由登录响应中的真实 UserID 权威校验。
func (e *Engine) CheckAccountSwitch(ctx context.Context, serverURL, username string) (*model.SyncAccountSwitchCheck, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if strings.TrimSpace(serverURL) != "" {
		if _, err := platform.ValidateAndNormalizeServerURL(serverURL); err != nil {
			return nil, err
		}
	}
	binding, err := e.store.GetSyncBinding(ctx)
	if err != nil {
		return nil, err
	}

	prevServer := binding.BoundServerURL
	prevUsername := binding.BoundUsername
	prevUserID := binding.BoundUserID
	if prevUserID == "" && prevUsername == "" {
		prevServer = binding.LastBoundServerURL
		prevUsername = binding.LastBoundUsername
		prevUserID = binding.LastBoundUserID
	}

	if prevUserID == "" && prevUsername == "" {
		return &model.SyncAccountSwitchCheck{NeedsConfirm: false}, nil
	}

	targetUser := strings.TrimSpace(username)
	diffUsername := prevUsername != "" && targetUser != "" && prevUsername != targetUser
	if diffUsername {
		return &model.SyncAccountSwitchCheck{
			NeedsConfirm:   true,
			BoundServerURL: prevServer,
			BoundUsername:  prevUsername,
		}, nil
	}
	return &model.SyncAccountSwitchCheck{NeedsConfirm: false}, nil
}

func (e *Engine) Register(ctx context.Context, input model.SyncAuthInput) (*model.SyncStatus, error) {
	return e.authenticateSession(ctx, input, true)
}

func (e *Engine) Login(ctx context.Context, input model.SyncAuthInput) (*model.SyncStatus, error) {
	return e.authenticateSession(ctx, input, false)
}

func (e *Engine) authenticateSession(ctx context.Context, input model.SyncAuthInput, isRegister bool) (*model.SyncStatus, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	username := strings.TrimSpace(input.Username)
	if strings.TrimSpace(input.ServerURL) == "" || username == "" || input.Password == "" {
		return nil, errors.New("serverUrl, username, and password are required")
	}
	normServer, urlErr := platform.ValidateAndNormalizeServerURL(input.ServerURL)
	if urlErr != nil {
		return nil, urlErr
	}

	e.sessionOpMu.Lock()
	defer e.sessionOpMu.Unlock()

	swCheck, err := e.CheckAccountSwitch(ctx, normServer, username)
	if err != nil {
		return nil, err
	}
	if swCheck.NeedsConfirm && !input.ClearLocalOnSwitch {
		return nil, fmt.Errorf("%w (previous account: %s)", ErrAccountSwitchConfirmRequired, swCheck.BoundUsername)
	}

	cfg := e.cfgMgr.Get()
	devName := strings.TrimSpace(input.DeviceName)
	if devName == "" {
		devName = cfg.DeviceName
	}

	var authResp *syncproto.AuthResponse
	if isRegister {
		authResp, err = e.client.Register(ctx, normServer, syncproto.RegisterRequest{
			Username:   username,
			Password:   input.Password,
			InviteCode: strings.TrimSpace(input.InviteCode),
			DeviceID:   cfg.DeviceID,
			DeviceName: devName,
		})
	} else {
		authResp, err = e.client.Login(ctx, normServer, syncproto.LoginRequest{
			Username:   username,
			Password:   input.Password,
			DeviceID:   cfg.DeviceID,
			DeviceName: devName,
		})
	}
	if err != nil {
		return nil, err
	}

	// 双重核验服务端返回的真实 UserID：
	// - 若 UserID 不同（包括两台独立服务端上的同名账号），严格拦截并要求确认清空本地旧历史；
	// - 若 UserID 相同（同一服务端在公网域名与局域网 IP 之间切换），保留本地历史并迁移已缓存的保险库密钥。
	bindingBefore, _ := e.store.GetSyncBinding(ctx)
	prevUID := bindingBefore.BoundUserID
	prevSrv := bindingBefore.BoundServerURL
	prevName := bindingBefore.BoundUsername
	if prevUID == "" {
		prevUID = bindingBefore.LastBoundUserID
		prevSrv = bindingBefore.LastBoundServerURL
		prevName = bindingBefore.LastBoundUsername
	}
	differentUser := prevUID != "" && prevUID != authResp.UserID
	if differentUser && !input.ClearLocalOnSwitch {
		_ = e.client.LogoutWithToken(ctx, normServer, authResp.AccessToken)
		if prevName != "" {
			return nil, fmt.Errorf("%w (previous account: %s)", ErrAccountSwitchConfirmRequired, prevName)
		}
		return nil, ErrAccountSwitchConfirmRequired
	}

	e.stopWS()

	e.cycleMu.Lock()
	// 先递增会话代数并排他冲刷后台单飞提交栅栏，确保旧账号进行中的下载绝不可能在清盘后写入新会话磁盘或数据库。
	e.mu.Lock()
	e.gen++
	newGen := e.gen
	prevVaultMeta := e.vaultMeta
	prevKR := e.keyRing
	e.keyRing = nil
	e.mu.Unlock()
	if prevKR != nil {
		prevKR.Destroy()
	}
	e.blobTransfer.ClearSessionState()

	oldCfg := e.cfgMgr.Get()
	oldCfgSrvNorm := platform.NormalizeServerURL(oldCfg.SyncServerURL)
	prevSrvNorm := platform.NormalizeServerURL(prevSrv)
	if differentUser && oldCfg.SyncUserID != "" && e.creds != nil {
		_ = e.creds.DeleteSecret(platform.FormatCredentialAccount(oldCfg.SyncServerURL, oldCfg.SyncUserID))
	}
	if input.ClearLocalOnSwitch {
		if err := e.store.ResetLocalDataForAccountSwitch(ctx); err != nil {
			e.cycleMu.Unlock()
			return nil, err
		}
		if _, err := e.blobs.DeleteUnreferenced(map[string]struct{}{}); err != nil {
			e.cycleMu.Unlock()
			return nil, err
		}
	}

	nowMs := time.Now().UnixMilli()
	if err := e.store.BindSyncAccount(ctx, normServer, authResp.UserID, authResp.Username, cfg.DeviceID, authResp.Vault.VaultEpoch, nowMs); err != nil {
		e.cycleMu.Unlock()
		return nil, err
	}
	updatedBinding, _ := e.store.GetSyncBinding(ctx)

	var restoredKR *crypto.KeyRing
	var savedCred storedCredential
	if !input.ClearLocalOnSwitch && authResp.Vault.Initialized && authResp.Vault.VaultEpoch > 0 {
		tryLoadCred := func(candidateServer string) (storedCredential, bool) {
			if candidateServer == "" {
				return storedCredential{}, false
			}
			c, cErr := e.loadStoredCredential(candidateServer, authResp.UserID)
			if cErr != nil || !c.hasVaultSecret() || c.VaultEpoch != authResp.Vault.VaultEpoch {
				return storedCredential{}, false
			}
			return c, true
		}

		existingCred, foundCred := tryLoadCred(normServer)
		if !foundCred && !differentUser {
			// 同账号更换连接地址（如 auth_expired 状态下从公网域名改为局域网 IP 重登）时，自动从旧地址凭据槽迁移密钥环
			vaultSaltCompatible := len(prevVaultMeta.VaultSalt) == 0 ||
				len(authResp.Vault.VaultSalt) == 0 ||
				prevVaultMeta.VaultEpoch != authResp.Vault.VaultEpoch ||
				bytes.Equal(prevVaultMeta.VaultSalt, authResp.Vault.VaultSalt)
			if vaultSaltCompatible {
				if prevSrvNorm != normServer {
					existingCred, foundCred = tryLoadCred(prevSrvNorm)
				}
				if !foundCred && oldCfg.SyncUserID == authResp.UserID && oldCfgSrvNorm != normServer {
					existingCred, foundCred = tryLoadCred(oldCfgSrvNorm)
				}
			}
		}
		if foundCred {
			if kr, _, parsedPub := restoreKeyRingFromCredential(existingCred); kr != nil {
				pubMatches := true
				if kr.IsForwardSecure() && len(authResp.Vault.VaultPubKey) > 0 && !bytes.Equal(parsedPub, authResp.Vault.VaultPubKey) {
					pubMatches = false
				}
				if pubMatches && kr.IsForwardSecure() && authResp.Vault.KeyGen > kr.KeyGen() {
					if rErr := kr.RatchetTo(authResp.Vault.KeyGen); rErr != nil {
						pubMatches = false
					}
				}
				if pubMatches {
					restoredKR = kr
					savedCred = encodeKeyRingCredential(authResp.RefreshToken, kr, authResp.Vault.VaultEpoch)
				} else {
					kr.Destroy()
				}
			}
		}
	}
	savedCred.RefreshToken = authResp.RefreshToken
	savedCred.VaultEpoch = authResp.Vault.VaultEpoch
	if err := e.saveStoredCredential(normServer, authResp.UserID, savedCred); err != nil {
		e.cycleMu.Unlock()
		return nil, err
	}
	if !differentUser && e.creds != nil {
		if prevSrvNorm != "" && prevSrvNorm != normServer {
			_ = e.creds.DeleteSecret(platform.FormatCredentialAccount(prevSrvNorm, authResp.UserID))
		}
		if oldCfg.SyncUserID == authResp.UserID && oldCfgSrvNorm != "" && oldCfgSrvNorm != normServer && oldCfgSrvNorm != prevSrvNorm {
			_ = e.creds.DeleteSecret(platform.FormatCredentialAccount(oldCfgSrvNorm, authResp.UserID))
		}
	}

	if _, err := e.cfgMgr.Update(func(c *config.AppConfig) error {
		c.SyncEnabled = true
		c.SyncServerURL = normServer
		c.SyncUserID = authResp.UserID
		c.SyncUsername = authResp.Username
		if strings.TrimSpace(input.DeviceName) != "" {
			c.DeviceName = strings.TrimSpace(input.DeviceName)
		}
		return nil
	}); err != nil {
		e.cycleMu.Unlock()
		return nil, err
	}

	e.mu.Lock()
	e.vaultMeta = authResp.Vault
	e.keyRing = restoredKR
	e.usedBytes = authResp.UsedBytes
	e.quotaBytes = authResp.QuotaBytes
	e.circuit = circuitNone
	e.lastError = ""
	if updatedBinding != nil {
		e.lastPulledSeq = updatedBinding.LastPulledSeq
		e.lastSyncAt = updatedBinding.LastSyncAt
	} else {
		e.lastPulledSeq = 0
		e.lastSyncAt = 0
	}
	if restoredKR != nil {
		e.state = model.SyncStateIdle
	} else {
		e.state = model.SyncStateVaultLocked
	}
	e.mu.Unlock()

	e.pokeMu.Lock()
	e.maxSeenPokeSeq = 0
	e.maxSeenRatchetGen = 0
	e.pokeMu.Unlock()

	e.client.setSession(newGen, normServer, authResp.UserID, cfg.DeviceID, authResp.AccessToken, authResp.RefreshToken, authResp.ExpiresAt)
	e.cycleMu.Unlock()

	e.reconcileWS()
	if restoredKR != nil {
		e.wakeImmediate()
	}
	e.emitStatusAsync()
	return e.GetStatus(ctx)
}

// UpdateServerURL 在已绑定会话下无损切换服务端连接地址（例如在同一 NAS 的公网域名与局域网 IP 之间切换）。
// 切换前先用当前设备的 RefreshToken 向新地址实弹验证是否为同一服务端实例，验证通过后原子迁移钥匙串凭据并保留本地历史、同步游标与保险库密钥。
func (e *Engine) UpdateServerURL(ctx context.Context, newServerURL string) (*model.SyncStatus, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	normServer, err := platform.ValidateAndNormalizeServerURL(newServerURL)
	if err != nil {
		return nil, err
	}

	e.sessionOpMu.Lock()
	defer e.sessionOpMu.Unlock()

	cfg := e.cfgMgr.Get()
	userID := strings.TrimSpace(cfg.SyncUserID)
	oldServer := platform.NormalizeServerURL(cfg.SyncServerURL)
	if userID == "" {
		return nil, ErrNotAuthenticated
	}

	e.mu.RLock()
	curCircuit := e.circuit
	e.mu.RUnlock()
	if curCircuit == circuitAuthExpired {
		return nil, errors.New("当前登录会话已失效，请在重新登录表单中修改服务端地址并输入密码恢复连接")
	}

	if normServer == oldServer {
		if cfg.SyncServerURL != normServer {
			_, _ = e.cfgMgr.Update(func(c *config.AppConfig) error {
				c.SyncServerURL = normServer
				return nil
			})
			_ = e.store.UpdateSyncServerURL(ctx, normServer)
		}
		e.reconcileWS()
		e.wakeImmediate()
		return e.GetStatus(ctx)
	}

	oldCred, _ := e.loadStoredCredential(oldServer, userID)
	authSnap := e.client.snapshotAuth()
	refreshTok := strings.TrimSpace(authSnap.refreshToken)
	if refreshTok == "" {
		refreshTok = strings.TrimSpace(oldCred.RefreshToken)
	}
	if refreshTok == "" {
		return nil, errors.New("未找到有效会话凭据，请重新登录后再试")
	}

	refCtx, cancel := context.WithTimeout(ctx, defaultRefreshTimeout)
	refResp, refErr := e.client.RefreshOnce(refCtx, normServer, userID, cfg.DeviceID, refreshTok)
	cancel()
	if refErr != nil {
		if isAuthFatalError(refErr) {
			return nil, errors.New("目标地址拒绝了当前设备会话，请确认该地址指向同一同步服务端（若为全新服务端请先退出登录）")
		}
		return nil, refErr
	}

	e.stopWS()

	e.cycleMu.Lock()
	newCred := oldCred
	newCred.RefreshToken = refResp.RefreshToken
	if err := e.saveStoredCredential(normServer, userID, newCred); err != nil {
		e.cycleMu.Unlock()
		return nil, err
	}
	if err := e.store.UpdateSyncServerURL(ctx, normServer); err != nil {
		e.cycleMu.Unlock()
		return nil, err
	}
	if _, err := e.cfgMgr.Update(func(c *config.AppConfig) error {
		c.SyncServerURL = normServer
		return nil
	}); err != nil {
		e.cycleMu.Unlock()
		return nil, err
	}
	if oldServer != "" && oldServer != normServer && e.creds != nil {
		_ = e.creds.DeleteSecret(platform.FormatCredentialAccount(oldServer, userID))
	}

	e.mu.Lock()
	e.gen++
	newGen := e.gen
	hasKR := e.keyRing != nil
	e.lastError = ""
	if e.circuit == circuitNone {
		switch {
		case !e.cfgMgr.Get().SyncEnabled:
			e.state = model.SyncStateDisabled
		case !hasKR:
			e.state = model.SyncStateVaultLocked
		default:
			e.state = model.SyncStateIdle
		}
	}
	e.mu.Unlock()

	e.blobTransfer.ClearSessionState()
	e.client.setSession(newGen, normServer, userID, cfg.DeviceID, refResp.AccessToken, refResp.RefreshToken, refResp.ExpiresAt)
	e.cycleMu.Unlock()

	e.reconcileWS()
	if hasKR {
		e.wakeImmediate()
	}
	e.emitStatusAsync()
	return e.GetStatus(ctx)
}

func (e *Engine) Logout(ctx context.Context) (*model.SyncStatus, error) {
	if ctx == nil {
		ctx = context.Background()
	}

	e.sessionOpMu.Lock()
	defer e.sessionOpMu.Unlock()

	e.stopWS()

	e.mu.RLock()
	prevGen := e.gen
	prevCircuit := e.circuit
	e.mu.RUnlock()

	authSnap := e.client.snapshotAuth()
	cfg := e.cfgMgr.Get()
	serverURL := platform.NormalizeServerURL(cfg.SyncServerURL)
	userID := strings.TrimSpace(cfg.SyncUserID)

	// 在清空客户端凭据前尽最大努力执行带自动 RefreshToken 续期的服务端注销，确保冷启动或 AccessToken 过期后退登也能吊销云端设备记录。
	if prevCircuit != circuitAuthExpired && authSnap.serverURL != "" && (authSnap.accessToken != "" || authSnap.refreshToken != "") {
		logoutCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		_ = e.client.Logout(logoutCtx, prevGen)
		cancel()
	}

	e.cycleMu.Lock()
	e.mu.Lock()
	e.gen++
	newGen := e.gen
	e.state = model.SyncStateDisabled
	e.lastError = ""
	e.usedBytes = 0
	e.quotaBytes = 0
	e.vaultMeta = syncproto.VaultMetadata{}
	prevKR := e.keyRing
	e.keyRing = nil
	e.circuit = circuitNone
	e.lastPulledSeq = 0
	e.lastSyncAt = 0
	e.mu.Unlock()
	if prevKR != nil {
		prevKR.Destroy()
	}

	e.blobTransfer.ClearSessionState()

	e.pokeMu.Lock()
	e.maxSeenPokeSeq = 0
	e.maxSeenRatchetGen = 0
	e.pokeMu.Unlock()

	e.client.clearSession(newGen)

	if e.creds != nil && serverURL != "" && userID != "" {
		_ = e.creds.DeleteSecret(platform.FormatCredentialAccount(serverURL, userID))
	}
	if err := e.store.ClearSyncBinding(ctx); err != nil {
		e.cycleMu.Unlock()
		return nil, err
	}
	if _, err := e.cfgMgr.Update(func(c *config.AppConfig) error {
		c.SyncEnabled = false
		c.SyncUserID = ""
		c.SyncUsername = ""
		return nil
	}); err != nil {
		e.cycleMu.Unlock()
		return nil, err
	}
	e.cycleMu.Unlock()

	e.emitStatusAsync()
	return e.GetStatus(ctx)
}

func (e *Engine) InitVault(ctx context.Context, syncPassphrase string) (*model.SyncStatus, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if syncPassphrase == "" {
		return nil, crypto.ErrEmptyPassphrase
	}

	e.sessionOpMu.Lock()
	defer e.sessionOpMu.Unlock()

	sess := e.snapshotSession()
	if sess.userID == "" || sess.serverURL == "" {
		return nil, ErrNotAuthenticated
	}

	salt, err := crypto.GenerateRandomBytes(crypto.VaultSaltLen)
	if err != nil {
		return nil, err
	}
	bundle, err := crypto.InitForwardSecureVault(syncPassphrase, salt, e.kdfParams, sess.userID, 1)
	if err != nil {
		return nil, err
	}
	kr := bundle.KeyRing

	meta, err := e.client.PutVault(ctx, sess.gen, syncproto.PutVaultRequest{
		ExpectedEpoch:   0,
		KeyGen:          bundle.KeyGen,
		VaultPubKey:     bundle.VaultPubKey,
		VaultSalt:       salt,
		KDFTime:         e.kdfParams.Time,
		KDFMemoryKB:     e.kdfParams.MemoryKB,
		KDFThreads:      e.kdfParams.Threads,
		WrappedVaultKey: bundle.WrappedIdentityKey,
		WrappedChainKey: bundle.WrappedChainKey,
	})
	if err != nil {
		kr.Destroy()
		if isVaultEpochMismatchError(err) {
			if latest, gErr := e.client.GetVault(ctx, sess.gen); gErr == nil {
				e.mu.Lock()
				if e.gen == sess.gen {
					e.vaultMeta = *latest
				}
				e.mu.Unlock()
			}
		}
		return nil, err
	}

	e.cycleMu.Lock()
	initNowMs := time.Now().UnixMilli()
	if err := e.store.BindSyncAccount(ctx, sess.serverURL, sess.userID, sess.username, sess.deviceID, meta.VaultEpoch, initNowMs); err != nil {
		e.cycleMu.Unlock()
		kr.Destroy()
		return nil, err
	}
	_ = e.store.SetSyncKeyGen(ctx, meta.KeyGen, true)
	if curCfg := e.cfgMgr.Get(); curCfg.SyncSettingsEnabled {
		effOS := e.effectiveOS()
		common, osPart := curCfg.ExtractSyncedSettings(effOS)
		_ = e.store.SeedInitialSettingsIfUnset(ctx, config.NormalizeSettingsOSKey(effOS), common, osPart, true, 1)
	}
	authSnap := e.client.snapshotAuth()
	if err := e.saveKeyRingCredential(sess.serverURL, sess.userID, authSnap.refreshToken, kr, meta.VaultEpoch); err != nil {
		e.cycleMu.Unlock()
		kr.Destroy()
		return nil, err
	}

	e.mu.Lock()
	oldKR := e.keyRing
	e.vaultMeta = *meta
	e.keyRing = kr
	e.circuit = circuitNone
	e.lastError = ""
	if e.cfgMgr.Get().SyncEnabled {
		e.state = model.SyncStateIdle
	} else {
		e.state = model.SyncStateDisabled
	}
	e.mu.Unlock()
	if oldKR != nil && oldKR != kr {
		oldKR.Destroy()
	}
	e.cycleMu.Unlock()

	e.reconcileWS()
	e.wakeImmediate()
	e.emitStatusAsync()
	return e.GetStatus(ctx)
}

func (e *Engine) UnlockVault(ctx context.Context, syncPassphrase string) (*model.SyncStatus, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if syncPassphrase == "" {
		return nil, crypto.ErrEmptyPassphrase
	}

	e.sessionOpMu.Lock()
	defer e.sessionOpMu.Unlock()

	sess := e.snapshotSession()
	if sess.userID == "" || sess.serverURL == "" {
		return nil, ErrNotAuthenticated
	}

	meta, err := e.client.GetVault(ctx, sess.gen)
	if err != nil {
		return nil, err
	}
	if !meta.Initialized || meta.VaultEpoch <= 0 {
		return nil, ErrVaultNotInitialized
	}

	params := crypto.KDFParams{
		Time:     meta.KDFTime,
		MemoryKB: meta.KDFMemoryKB,
		Threads:  meta.KDFThreads,
	}
	var kr *crypto.KeyRing
	if meta.KeyGen >= 1 && len(meta.VaultPubKey) == crypto.X25519PublicKeyLen {
		kr, err = crypto.UnlockForwardSecureVault(
			meta.WrappedVaultKey,
			meta.WrappedChainKey,
			meta.VaultPubKey,
			syncPassphrase,
			meta.VaultSalt,
			params,
			sess.userID,
			meta.VaultEpoch,
			meta.KeyGen,
		)
		if err != nil {
			return nil, err
		}
	} else {
		vaultKey, unwrapErr := crypto.UnwrapVaultKey(meta.WrappedVaultKey, syncPassphrase, meta.VaultSalt, params, sess.userID, meta.VaultEpoch)
		if unwrapErr != nil {
			return nil, unwrapErr
		}
		kr, err = crypto.NewKeyRing(vaultKey)
		crypto.ZeroBytes(vaultKey)
		if err != nil {
			return nil, err
		}
	}

	e.cycleMu.Lock()
	binding, err := e.store.GetSyncBinding(ctx)
	if err != nil {
		e.cycleMu.Unlock()
		kr.Destroy()
		return nil, err
	}
	nowMs := time.Now().UnixMilli()
	if binding.VaultEpoch > 0 && binding.VaultEpoch != meta.VaultEpoch {
		if err := e.store.ResetForNewVaultEpoch(ctx, meta.VaultEpoch, nowMs); err != nil {
			e.cycleMu.Unlock()
			kr.Destroy()
			return nil, err
		}
	} else {
		if err := e.store.BindSyncAccount(ctx, sess.serverURL, sess.userID, sess.username, sess.deviceID, meta.VaultEpoch, nowMs); err != nil {
			e.cycleMu.Unlock()
			kr.Destroy()
			return nil, err
		}
	}
	_ = e.store.SetSyncKeyGen(ctx, meta.KeyGen, true)
	updatedBinding, _ := e.store.GetSyncBinding(ctx)

	authSnap := e.client.snapshotAuth()
	if err := e.saveKeyRingCredential(sess.serverURL, sess.userID, authSnap.refreshToken, kr, meta.VaultEpoch); err != nil {
		e.cycleMu.Unlock()
		kr.Destroy()
		return nil, err
	}

	e.mu.Lock()
	oldKR := e.keyRing
	e.vaultMeta = *meta
	e.keyRing = kr
	e.circuit = circuitNone
	e.lastError = ""
	if updatedBinding != nil {
		e.lastPulledSeq = updatedBinding.LastPulledSeq
		e.lastSyncAt = updatedBinding.LastSyncAt
	}
	if e.cfgMgr.Get().SyncEnabled {
		e.state = model.SyncStateIdle
	} else {
		e.state = model.SyncStateDisabled
	}
	e.mu.Unlock()
	if oldKR != nil && oldKR != kr {
		oldKR.Destroy()
	}
	e.cycleMu.Unlock()

	e.reconcileWS()
	e.wakeImmediate()
	e.emitStatusAsync()
	return e.GetStatus(ctx)
}

func (e *Engine) ChangePassphrase(ctx context.Context, oldPassphrase, newPassphrase string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if oldPassphrase == "" || newPassphrase == "" {
		return crypto.ErrEmptyPassphrase
	}

	e.sessionOpMu.Lock()
	defer e.sessionOpMu.Unlock()

	sess := e.snapshotSession()
	if sess.userID == "" || sess.serverURL == "" {
		return ErrNotAuthenticated
	}

	meta, err := e.client.GetVault(ctx, sess.gen)
	if err != nil {
		return err
	}
	if !meta.Initialized || meta.VaultEpoch <= 0 {
		return ErrVaultNotInitialized
	}

	oldParams := crypto.KDFParams{
		Time:     meta.KDFTime,
		MemoryKB: meta.KDFMemoryKB,
		Threads:  meta.KDFThreads,
	}
	newSalt, err := crypto.GenerateRandomBytes(crypto.VaultSaltLen)
	if err != nil {
		return err
	}

	var putReq syncproto.PutVaultRequest
	if meta.KeyGen >= 1 && len(meta.VaultPubKey) == crypto.X25519PublicKeyLen {
		reWrapped, rwErr := crypto.RewrapForwardSecureVaultPassphrase(
			meta.WrappedVaultKey,
			meta.VaultPubKey,
			oldPassphrase, oldParamsWithSalt(meta.VaultSalt), oldParams,
			newPassphrase, newSalt, e.kdfParams,
			sess.userID, meta.VaultEpoch,
		)
		if rwErr != nil {
			return rwErr
		}
		putReq = syncproto.PutVaultRequest{
			ExpectedEpoch:   meta.VaultEpoch,
			KeyGen:          meta.KeyGen,
			VaultPubKey:     meta.VaultPubKey,
			VaultSalt:       newSalt,
			KDFTime:         e.kdfParams.Time,
			KDFMemoryKB:     e.kdfParams.MemoryKB,
			KDFThreads:      e.kdfParams.Threads,
			WrappedVaultKey: reWrapped,
			WrappedChainKey: meta.WrappedChainKey,
		}
	} else {
		vaultKey, uwErr := crypto.UnwrapVaultKey(meta.WrappedVaultKey, oldPassphrase, meta.VaultSalt, oldParams, sess.userID, meta.VaultEpoch)
		if uwErr != nil {
			return uwErr
		}
		reWrapped, rwErr := crypto.WrapVaultKey(vaultKey, newPassphrase, newSalt, e.kdfParams, sess.userID, meta.VaultEpoch)
		crypto.ZeroBytes(vaultKey)
		if rwErr != nil {
			return rwErr
		}
		putReq = syncproto.PutVaultRequest{
			ExpectedEpoch:   meta.VaultEpoch,
			VaultSalt:       newSalt,
			KDFTime:         e.kdfParams.Time,
			KDFMemoryKB:     e.kdfParams.MemoryKB,
			KDFThreads:      e.kdfParams.Threads,
			WrappedVaultKey: reWrapped,
		}
	}

	updatedMeta, err := e.client.PutVault(ctx, sess.gen, putReq)
	if err != nil {
		return err
	}

	e.mu.Lock()
	if e.gen == sess.gen {
		e.vaultMeta = *updatedMeta
	}
	e.mu.Unlock()
	return nil
}

func (e *Engine) ResetVault(ctx context.Context, newPassphrase string) (*model.SyncStatus, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if newPassphrase == "" {
		return nil, crypto.ErrEmptyPassphrase
	}

	e.sessionOpMu.Lock()
	defer e.sessionOpMu.Unlock()

	sess := e.snapshotSession()
	if sess.userID == "" || sess.serverURL == "" {
		return nil, ErrNotAuthenticated
	}

	e.stopWS()
	e.blobTransfer.ClearPrefetchQueue()

	e.cycleMu.Lock()
	currentMeta, err := e.client.GetVault(ctx, sess.gen)
	if err != nil {
		e.cycleMu.Unlock()
		e.reconcileWS()
		return nil, err
	}
	expectedEpoch := 0
	if currentMeta.Initialized {
		expectedEpoch = currentMeta.VaultEpoch
	}
	targetEpoch := expectedEpoch + 1

	newSalt, err := crypto.GenerateRandomBytes(crypto.VaultSaltLen)
	if err != nil {
		e.cycleMu.Unlock()
		return nil, err
	}
	bundle, err := crypto.InitForwardSecureVault(newPassphrase, newSalt, e.kdfParams, sess.userID, targetEpoch)
	if err != nil {
		e.cycleMu.Unlock()
		return nil, err
	}
	newKR := bundle.KeyRing

	resetMeta, err := e.client.ResetVault(ctx, sess.gen, syncproto.ResetVaultRequest{
		ExpectedEpoch:   expectedEpoch,
		KeyGen:          bundle.KeyGen,
		VaultPubKey:     bundle.VaultPubKey,
		VaultSalt:       newSalt,
		KDFTime:         e.kdfParams.Time,
		KDFMemoryKB:     e.kdfParams.MemoryKB,
		KDFThreads:      e.kdfParams.Threads,
		WrappedVaultKey: bundle.WrappedIdentityKey,
		WrappedChainKey: bundle.WrappedChainKey,
	})
	if err != nil {
		newKR.Destroy()
		e.cycleMu.Unlock()
		e.reconcileWS()
		return nil, err
	}

	resetNowMs := time.Now().UnixMilli()
	if err := e.store.ResetForNewVaultEpoch(ctx, resetMeta.VaultEpoch, resetNowMs); err != nil {
		newKR.Destroy()
		e.cycleMu.Unlock()
		return nil, err
	}
	_ = e.store.SetSyncKeyGen(ctx, resetMeta.KeyGen, true)
	if curCfg := e.cfgMgr.Get(); curCfg.SyncSettingsEnabled {
		effOS := e.effectiveOS()
		common, osPart := curCfg.ExtractSyncedSettings(effOS)
		_ = e.store.SeedInitialSettingsIfUnset(ctx, config.NormalizeSettingsOSKey(effOS), common, osPart, true, 1)
	}

	authSnap := e.client.snapshotAuth()
	if err := e.saveKeyRingCredential(sess.serverURL, sess.userID, authSnap.refreshToken, newKR, resetMeta.VaultEpoch); err != nil {
		newKR.Destroy()
		e.cycleMu.Unlock()
		return nil, err
	}

	e.mu.Lock()
	e.gen++
	newGen := e.gen
	oldKR := e.keyRing
	e.vaultMeta = *resetMeta
	e.keyRing = newKR
	e.usedBytes = 0
	e.circuit = circuitNone
	e.lastError = ""
	e.lastPulledSeq = 0
	e.lastSyncAt = 0
	if e.cfgMgr.Get().SyncEnabled {
		e.state = model.SyncStateIdle
	} else {
		e.state = model.SyncStateDisabled
	}
	e.mu.Unlock()
	if oldKR != nil && oldKR != newKR {
		oldKR.Destroy()
	}
	e.blobTransfer.ClearSessionState()

	e.pokeMu.Lock()
	e.maxSeenPokeSeq = 0
	e.maxSeenRatchetGen = 0
	e.pokeMu.Unlock()

	e.client.setSession(newGen, sess.serverURL, sess.userID, sess.deviceID, authSnap.accessToken, authSnap.refreshToken, authSnap.expiresAtMs)
	e.cycleMu.Unlock()

	e.reconcileWS()
	e.wakeImmediate()
	e.emitStatusAsync()
	return e.GetStatus(ctx)
}

func oldParamsWithSalt(salt []byte) []byte {
	return salt
}

func (e *Engine) TriggerSyncNow(ctx context.Context) (*model.SyncStatus, error) {
	return e.triggerManualCycle(ctx, false)
}

// RotateSyncKeys 先冲刷本机同步出箱，再立即推进一次免主密码的前向安全密钥棘轮（重包云端存活实体 78B DEK 头部并永久擦除旧代数密钥与未引用本地 BlobDEK）。
func (e *Engine) RotateSyncKeys(ctx context.Context) (*model.SyncStatus, error) {
	return e.triggerManualCycle(ctx, true)
}

func (e *Engine) triggerManualCycle(ctx context.Context, rotateKeys bool) (*model.SyncStatus, error) {
	if ctx == nil {
		ctx = context.Background()
	}

	e.startMu.Lock()
	started := e.started
	rootCtx := e.rootCtx
	e.startMu.Unlock()

	if !started {
		err := e.runManualSyncDirect(ctx, rotateKeys)
		st, _ := e.GetStatus(ctx)
		return st, err
	}

	req := manualSyncRequest{rotateKeys: rotateKeys, doneCh: make(chan error, 1)}
	select {
	case e.manualReqCh <- req:
	case <-ctx.Done():
		st, _ := e.GetStatus(context.Background())
		return st, ctx.Err()
	case <-rootCtx.Done():
		st, _ := e.GetStatus(context.Background())
		return st, rootCtx.Err()
	}

	select {
	case err := <-req.doneCh:
		st, _ := e.GetStatus(ctx)
		return st, err
	case <-ctx.Done():
		st, _ := e.GetStatus(context.Background())
		return st, ctx.Err()
	case <-rootCtx.Done():
		st, _ := e.GetStatus(context.Background())
		return st, rootCtx.Err()
	}
}

func (e *Engine) ListDevices(ctx context.Context) ([]model.DeviceInfo, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	sess := e.snapshotSession()
	if sess.userID == "" {
		return nil, ErrNotAuthenticated
	}
	return e.client.ListDevices(ctx, sess.gen)
}

func (e *Engine) RenameDevice(ctx context.Context, deviceID, newName string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	sess := e.snapshotSession()
	if sess.userID == "" {
		return ErrNotAuthenticated
	}
	trimmedID := strings.TrimSpace(deviceID)
	trimmedName := strings.TrimSpace(newName)
	if err := e.client.RenameDevice(ctx, sess.gen, trimmedID, trimmedName); err != nil {
		return err
	}
	if trimmedID == sess.deviceID && trimmedName != "" {
		_, _ = e.cfgMgr.Update(func(c *config.AppConfig) error {
			c.DeviceName = trimmedName
			return nil
		})
	}
	return nil
}

func (e *Engine) RevokeDevice(ctx context.Context, deviceID string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	sess := e.snapshotSession()
	if sess.userID == "" {
		return ErrNotAuthenticated
	}
	return e.client.RevokeDevice(ctx, sess.gen, deviceID)
}

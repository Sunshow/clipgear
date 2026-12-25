package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"clipgear/internal/server/auth"
	"clipgear/internal/server/config"
	"clipgear/internal/server/hub"
	"clipgear/internal/server/repo"
	"clipgear/internal/server/s3store"
	"clipgear/pkg/syncproto"
)

const (
	defaultBodyLimitBytes      int64 = 2 << 20  // 2 MiB
	pushBodyLimitBytes         int64 = 64 << 20 // 64 MiB
	bytesPerMB                 int64 = 1024 * 1024
	defaultMaintenanceInterval       = 6 * time.Hour
	presignPutExpiry                 = 10 * time.Minute
	presignGetExpiry                 = 15 * time.Minute
)

type authSessionKey struct{}

type authSession struct {
	userID   string
	deviceID string
}

// Option 配置 API Server 可选行为。
type Option func(*Server)

// WithClock 注入自定义时钟函数（主要用于单测精确控制时间）。
func WithClock(nowFn func() time.Time) Option {
	return func(s *Server) {
		if nowFn != nil {
			s.now = nowFn
		}
	}
}

// WithMaintenanceInterval 自定义后台垃圾回收周期（默认 6h）。
func WithMaintenanceInterval(d time.Duration) Option {
	return func(s *Server) {
		if d > 0 {
			s.maintenanceInterval = d
		}
	}
}

// Server 承载 ClipGear 自托管零知识同步服务的 HTTP REST 与 WebSocket 路由。
type Server struct {
	regModeMu sync.RWMutex
	regMode   config.RegistrationMode

	defaultUserQuotaBytes  int64
	maxSingleBlobBytes     int64
	tombstoneRetentionDays int
	maintenanceInterval    time.Duration
	now                    func() time.Time

	repo repo.Repository
	s3   s3store.ObjectStore
	auth *auth.Manager
	hub  *hub.Hub
	mux  *http.ServeMux

	bgMu      sync.Mutex
	bgCtx     context.Context
	bgCancel  context.CancelFunc
	bgStarted bool
	closed    bool
	bgWG      sync.WaitGroup
}

// NewServer 初始化服务端 HTTP/WS API 实例并挂载全部 v1 路由。
func NewServer(
	cfg *config.ServeConfig,
	r repo.Repository,
	s3 s3store.ObjectStore,
	authMgr *auth.Manager,
	wsHub *hub.Hub,
	opts ...Option,
) *Server {
	regMode := config.RegistrationModeInviteCode
	quotaBytes := config.DefaultUserQuotaMB * bytesPerMB
	maxBlobBytes := config.DefaultMaxSingleBlobMB * bytesPerMB
	tombDays := config.DefaultTombstoneDays

	if cfg != nil {
		if cfg.RegistrationMode.IsValid() {
			regMode = cfg.RegistrationMode
		}
		if cfg.DefaultUserQuotaBytes > 0 {
			quotaBytes = cfg.DefaultUserQuotaBytes
		} else if cfg.DefaultUserQuotaMB > 0 {
			quotaBytes = cfg.DefaultUserQuotaMB * bytesPerMB
		}
		if cfg.MaxSingleBlobBytes > 0 {
			maxBlobBytes = cfg.MaxSingleBlobBytes
		} else if cfg.MaxSingleBlobMB > 0 {
			maxBlobBytes = cfg.MaxSingleBlobMB * bytesPerMB
		}
		if cfg.TombstoneRetentionDays > 0 {
			tombDays = cfg.TombstoneRetentionDays
		}
	}

	if wsHub == nil {
		wsHub = hub.NewHub()
	}

	bgCtx, bgCancel := context.WithCancel(context.Background())

	s := &Server{
		regMode:                regMode,
		defaultUserQuotaBytes:  quotaBytes,
		maxSingleBlobBytes:     maxBlobBytes,
		tombstoneRetentionDays: tombDays,
		maintenanceInterval:    defaultMaintenanceInterval,
		now:                    time.Now,
		repo:                   r,
		s3:                     s3,
		auth:                   authMgr,
		hub:                    wsHub,
		mux:                    http.NewServeMux(),
		bgCtx:                  bgCtx,
		bgCancel:               bgCancel,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(s)
		}
	}
	s.registerRoutes()
	return s
}

func (s *Server) registerRoutes() {
	s.mux.HandleFunc("GET /healthz", s.handleHealthz)

	// 本地磁盘存储模式（STORAGE_DRIVER=local）下直接挂载带 HMAC 签名的对象直传/直下路由
	if localHandler, ok := s.s3.(interface{ ObjectHTTPHandler() http.Handler }); ok && localHandler.ObjectHTTPHandler() != nil {
		h := localHandler.ObjectHTTPHandler()
		s.mux.Handle("PUT "+s3store.LocalObjectRoutePrefix, h)
		s.mux.Handle("GET "+s3store.LocalObjectRoutePrefix, h)
	}

	// 公开认证接口
	s.mux.HandleFunc("POST /api/v1/auth/register", s.handleRegister)
	s.mux.HandleFunc("POST /api/v1/auth/login", s.handleLogin)
	s.mux.HandleFunc("POST /api/v1/auth/refresh", s.handleRefresh)

	// 受保护认证与设备管理接口
	s.mux.HandleFunc("POST /api/v1/auth/logout", s.requireAuth(s.handleLogout))
	s.mux.HandleFunc("GET /api/v1/devices", s.requireAuth(s.handleListDevices))
	s.mux.HandleFunc("PATCH /api/v1/devices/{deviceId}", s.requireAuth(s.handleRenameDevice))
	s.mux.HandleFunc("DELETE /api/v1/devices/{deviceId}", s.requireAuth(s.handleRevokeDevice))

	// 零知识保险库与前向安全棘轮接口
	s.mux.HandleFunc("GET /api/v1/vault", s.requireAuth(s.handleGetVault))
	s.mux.HandleFunc("PUT /api/v1/vault", s.requireAuth(s.handlePutVault))
	s.mux.HandleFunc("POST /api/v1/vault/reset", s.requireAuth(s.handleResetVault))
	s.mux.HandleFunc("GET /api/v1/vault/ratchet-headers", s.requireAuth(s.handleGetRatchetHeaders))
	s.mux.HandleFunc("POST /api/v1/vault/ratchet", s.requireAuth(s.handleRatchetVault))

	// 两阶段加密 Blob 接口
	s.mux.HandleFunc("POST /api/v1/blobs/presign-upload", s.requireAuth(s.handlePresignUpload))
	s.mux.HandleFunc("POST /api/v1/blobs/confirm", s.requireAuth(s.handleConfirmBlobs))
	s.mux.HandleFunc("POST /api/v1/blobs/presign-download", s.requireAuth(s.handlePresignDownload))

	// 增量实体同步与 WebSocket 控制流接口
	s.mux.HandleFunc("POST /api/v1/sync/push", s.requireAuth(s.handleSyncPush))
	s.mux.HandleFunc("GET /api/v1/sync/changes", s.requireAuth(s.handleSyncChanges))
	s.mux.HandleFunc("GET /api/v1/sync/ws", s.requireAuth(s.handleSyncWS))
}

// Handler 返回标准 http.Handler。
func (s *Server) Handler() http.Handler {
	return s.mux
}

// ServeHTTP 实现 http.Handler 接口。
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mux.ServeHTTP(w, r)
}

// RegistrationMode 读取当前注册开放策略。
func (s *Server) RegistrationMode() config.RegistrationMode {
	s.regModeMu.RLock()
	defer s.regModeMu.RUnlock()
	return s.regMode
}

// SetRegistrationMode 动态切换注册开放策略（线程安全，便于单测验证三模式）。
func (s *Server) SetRegistrationMode(mode config.RegistrationMode) {
	if !mode.IsValid() {
		return
	}
	s.regModeMu.Lock()
	s.regMode = mode
	s.regModeMu.Unlock()
}

// StartBackgroundWorkers 启动每 6 小时执行一次的后台孤儿 Blob 与超期墓碑回收协程。
func (s *Server) StartBackgroundWorkers(ctx context.Context) {
	s.bgMu.Lock()
	if s.closed || s.bgStarted {
		s.bgMu.Unlock()
		return
	}
	s.bgStarted = true
	s.bgWG.Add(1)
	s.bgMu.Unlock()

	go func() {
		defer s.bgWG.Done()
		ticker := time.NewTicker(s.maintenanceInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-s.bgCtx.Done():
				return
			case <-ticker.C:
				gcCtx, cancel := context.WithTimeout(s.bgCtx, 5*time.Minute)
				_, _ = s.RunMaintenanceOnce(gcCtx)
				cancel()
			}
		}
	}()
}

// RunMaintenanceOnce 立即执行单轮孤儿 Blob 空间归还、超时上传回收与超期墓碑清理。
func (s *Server) RunMaintenanceOnce(ctx context.Context) (*repo.GCResult, error) {
	res, err := s.repo.RunGarbageCollection(ctx, repo.GCParams{
		NowMs:                  s.now().UnixMilli(),
		TombstoneRetentionDays: s.tombstoneRetentionDays,
	})
	if err != nil {
		return nil, err
	}
	if len(res.DeletedS3Keys) > 0 && s.s3 != nil {
		_ = s.s3.RemoveObjects(ctx, res.DeletedS3Keys)
	}
	return res, nil
}

// Close 停止后台维护与异步 S3 删除任务并等待全部协程干净退出。
func (s *Server) Close() error {
	s.bgMu.Lock()
	if !s.closed {
		s.closed = true
		s.bgCancel()
	}
	s.bgMu.Unlock()

	s.bgWG.Wait()
	return nil
}

func (s *Server) enqueueS3Delete(keys []string) {
	if s.s3 == nil || len(keys) == 0 {
		return
	}
	filtered := make([]string, 0, len(keys))
	for _, k := range keys {
		if k != "" {
			filtered = append(filtered, k)
		}
	}
	if len(filtered) == 0 {
		return
	}

	s.bgMu.Lock()
	if s.closed {
		s.bgMu.Unlock()
		return
	}
	s.bgWG.Add(1)
	s.bgMu.Unlock()

	go func() {
		defer s.bgWG.Done()
		rmCtx, cancel := context.WithTimeout(s.bgCtx, 30*time.Second)
		defer cancel()
		_ = s.s3.RemoveObjects(rmCtx, filtered)
	}()
}

func (s *Server) handleHealthz(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// requireAuth 验签 HS256 JWT 并通过 30s 内存缓存核实账号未禁用且设备未吊销。
func (s *Server) requireAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		token := extractBearerToken(r)
		if token == "" && r.URL.Path == "/api/v1/sync/ws" {
			token = strings.TrimSpace(r.URL.Query().Get("access_token"))
		}
		if token == "" {
			writeError(w, http.StatusUnauthorized, syncproto.ErrCodeUnauthorized, "missing bearer token")
			return
		}

		claims, err := s.auth.VerifyAccessToken(token)
		if err != nil {
			writeError(w, http.StatusUnauthorized, syncproto.ErrCodeUnauthorized, "invalid or expired access token")
			return
		}

		status, err := s.auth.DeviceCache().CheckOrLoad(
			r.Context(),
			claims.UserID,
			claims.DeviceID,
			s.repo.GetDeviceAuthStatus,
		)
		if err != nil {
			if errors.Is(err, repo.ErrUserNotFound) {
				writeError(w, http.StatusUnauthorized, syncproto.ErrCodeUnauthorized, "user not found")
				return
			}
			writeError(w, http.StatusInternalServerError, syncproto.ErrCodeInternal, "failed to verify device status")
			return
		}
		if status.UserDisabled {
			writeError(w, http.StatusForbidden, syncproto.ErrCodeUserDisabled, "user account is disabled")
			return
		}
		if status.DeviceRevoked {
			writeError(w, http.StatusForbidden, syncproto.ErrCodeDeviceRevoked, "device session has been revoked")
			return
		}

		ctx := context.WithValue(r.Context(), authSessionKey{}, authSession{
			userID:   claims.UserID,
			deviceID: claims.DeviceID,
		})
		next(w, r.WithContext(ctx))
	}
}

func sessionFromContext(ctx context.Context) authSession {
	sess, _ := ctx.Value(authSessionKey{}).(authSession)
	return sess
}

func extractBearerToken(r *http.Request) string {
	raw := strings.TrimSpace(r.Header.Get("Authorization"))
	if len(raw) < 7 || !strings.EqualFold(raw[:7], "bearer ") {
		return ""
	}
	return strings.TrimSpace(raw[7:])
}

func extractClientIP(r *http.Request) string {
	if cfIP := strings.TrimSpace(r.Header.Get("CF-Connecting-IP")); cfIP != "" {
		return cfIP
	}
	if xff := strings.TrimSpace(r.Header.Get("X-Forwarded-For")); xff != "" {
		first, _, _ := strings.Cut(xff, ",")
		if ip := strings.TrimSpace(first); ip != "" {
			return ip
		}
	}
	if xrip := strings.TrimSpace(r.Header.Get("X-Real-IP")); xrip != "" {
		return xrip
	}
	host, _, err := net.SplitHostPort(strings.TrimSpace(r.RemoteAddr))
	if err == nil && host != "" {
		return host
	}
	return strings.TrimSpace(r.RemoteAddr)
}

func decodeJSONBody(w http.ResponseWriter, r *http.Request, maxBytes int64, dst any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxBytes)
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(dst); err != nil {
		writeError(w, http.StatusBadRequest, syncproto.ErrCodeBadRequest, "invalid json request body")
		return false
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		writeError(w, http.StatusBadRequest, syncproto.ErrCodeBadRequest, "unexpected trailing data in json body")
		return false
	}
	return true
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeError(w http.ResponseWriter, status int, code, message string, missingBlobIDs ...string) {
	resp := syncproto.ErrorResponse{
		Code:    code,
		Message: message,
	}
	if len(missingBlobIDs) > 0 {
		resp.MissingBlobIDs = missingBlobIDs
	}
	writeJSON(w, status, resp)
}

func writeStaleKeyGenError(w http.ResponseWriter, message string, currentKeyGen int) {
	writeJSON(w, http.StatusConflict, syncproto.ErrorResponse{
		Code:          syncproto.ErrCodeVaultKeyGenStale,
		Message:       message,
		CurrentKeyGen: currentKeyGen,
	})
}

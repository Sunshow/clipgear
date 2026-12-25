package sync

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"runtime"
	"strconv"
	"strings"
	stdsync "sync"
	"time"
	"unicode/utf8"

	"clipgear/internal/platform"
	"clipgear/pkg/model"
	"clipgear/pkg/syncproto"
)

const (
	defaultRESTTimeout    = 30 * time.Second
	defaultRefreshTimeout = 15 * time.Second
	maxAPIResponseBytes   = 64 << 20 // 64 MiB
	tokenRefreshLeewayMs  = 15_000
)

// APIError 表示服务端返回的结构化同步协议错误。
type APIError struct {
	StatusCode     int
	Code           string
	Message        string
	MissingBlobIDs []string
	CurrentKeyGen  int
}

func (e *APIError) Error() string {
	if e == nil {
		return ""
	}
	if e.Code != "" && e.Message != "" {
		return fmt.Sprintf("sync api %d (%s): %s", e.StatusCode, e.Code, e.Message)
	}
	if e.Code != "" {
		return fmt.Sprintf("sync api %d (%s)", e.StatusCode, e.Code)
	}
	return fmt.Sprintf("sync api %d: %s", e.StatusCode, e.Message)
}

func asAPIError(err error) (*APIError, bool) {
	var apiErr *APIError
	if errors.As(err, &apiErr) && apiErr != nil {
		return apiErr, true
	}
	return nil, false
}

func isAuthFatalError(err error) bool {
	apiErr, ok := asAPIError(err)
	if !ok {
		return false
	}
	switch apiErr.Code {
	case syncproto.ErrCodeDeviceRevoked, syncproto.ErrCodeUserDisabled:
		return true
	}
	return apiErr.StatusCode == http.StatusUnauthorized || apiErr.StatusCode == http.StatusForbidden
}

func isDeviceRevokedOrDisabledError(err error) bool {
	apiErr, ok := asAPIError(err)
	if !ok {
		return false
	}
	return apiErr.Code == syncproto.ErrCodeDeviceRevoked ||
		apiErr.Code == syncproto.ErrCodeUserDisabled ||
		apiErr.StatusCode == http.StatusForbidden
}

func isQuotaExceededError(err error) bool {
	apiErr, ok := asAPIError(err)
	if !ok {
		return false
	}
	return apiErr.StatusCode == http.StatusRequestEntityTooLarge || apiErr.Code == syncproto.ErrCodeQuotaExceeded
}

func isVaultEpochMismatchError(err error) bool {
	apiErr, ok := asAPIError(err)
	if !ok {
		return false
	}
	if apiErr.Code == syncproto.ErrCodeVaultKeyGenStale || apiErr.Code == syncproto.ErrCodeRatchetConflict {
		return false
	}
	return apiErr.StatusCode == http.StatusConflict || apiErr.Code == syncproto.ErrCodeVaultEpochMismatch
}

func extractStaleKeyGen(err error) (int, bool) {
	apiErr, ok := asAPIError(err)
	if !ok || apiErr.Code != syncproto.ErrCodeVaultKeyGenStale {
		return 0, false
	}
	return apiErr.CurrentKeyGen, true
}

func isRatchetConflictError(err error) bool {
	apiErr, ok := asAPIError(err)
	return ok && apiErr.Code == syncproto.ErrCodeRatchetConflict
}

func extractMissingBlobIDs(err error) ([]string, bool) {
	apiErr, ok := asAPIError(err)
	if !ok || apiErr.Code != syncproto.ErrCodeMissingBlob {
		return nil, false
	}
	return append([]string(nil), apiErr.MissingBlobIDs...), true
}

var cgnatPrefix = netip.MustParsePrefix("100.64.0.0/10")

// isDirectBypassHost 判断目标主机是否为回环、局域网主机名、RFC1918 私有网段、IPv6 内网或 CGNAT/Tailscale 组网地址。
// 命中时直接绕过系统环境变量 HTTP_PROXY / HTTPS_PROXY，避免局域网 NAS 直连请求误走代理。
func isDirectBypassHost(host string) bool {
	h := strings.TrimSpace(strings.ToLower(host))
	if h == "" {
		return false
	}
	if h == "localhost" || strings.HasSuffix(h, ".localhost") || strings.HasSuffix(h, ".local") {
		return true
	}
	if idx := strings.IndexByte(h, '%'); idx >= 0 {
		h = h[:idx]
	}
	addr, err := netip.ParseAddr(h)
	if err != nil {
		return false
	}
	addr = addr.Unmap()
	return addr.IsLoopback() ||
		addr.IsPrivate() ||
		addr.IsLinkLocalUnicast() ||
		addr.IsLinkLocalMulticast() ||
		cgnatPrefix.Contains(addr)
}

func syncHTTPProxy(req *http.Request) (*url.URL, error) {
	if req != nil && req.URL != nil && isDirectBypassHost(req.URL.Hostname()) {
		return nil, nil
	}
	return http.ProxyFromEnvironment(req)
}

func humanizeSyncTransportError(err error) error {
	if err == nil || errors.Is(err, context.Canceled) {
		return err
	}
	lower := strings.ToLower(err.Error())
	switch {
	case strings.Contains(lower, "server gave http response to https client"):
		return fmt.Errorf("该端口为纯 HTTP 服务，请将服务端地址开头从 https:// 改为 http:// (%w)", err)
	case strings.Contains(lower, "doesn't contain any ip sans") ||
		strings.Contains(lower, "cannot validate certificate for"):
		return fmt.Errorf("HTTPS 证书未包含当前 IP 地址，局域网建议直连同步服务容器自身的 HTTP 端口，如 http://IP:8090 (%w)", err)
	case strings.Contains(lower, "certificate signed by unknown authority"):
		return fmt.Errorf("服务端使用了不受信任的自签名 HTTPS 证书，局域网建议直连同步服务容器自身的 HTTP 端口 (%w)", err)
	default:
		return err
	}
}

func newDefaultHTTPClient() *http.Client {
	dialer := &net.Dialer{
		Timeout:   10 * time.Second,
		KeepAlive: 30 * time.Second,
	}
	tr := &http.Transport{
		Proxy:                 syncHTTPProxy,
		DialContext:           dialer.DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          32,
		MaxIdleConnsPerHost:   16,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
	}
	return &http.Client{Transport: tr}
}

type clientAuthState struct {
	gen          uint64
	serverURL    string
	userID       string
	deviceID     string
	accessToken  string
	refreshToken string
	expiresAtMs  int64
}

// APIClient 封装共享 HTTP/2 Keep-Alive 连接池、互斥单飞 RefreshToken 续期及对象预签名直传/直下。
type APIClient struct {
	httpClient *http.Client

	baseCtxMu stdsync.RWMutex
	baseCtx   context.Context

	mu        stdsync.RWMutex
	authState clientAuthState

	refreshMu stdsync.Mutex

	persistRefresh func(gen uint64, serverURL, userID, refreshToken string) error
	onAuthExpired  func(gen uint64, reason string)
}

func newAPIClient(
	hc *http.Client,
	persistRefresh func(gen uint64, serverURL, userID, refreshToken string) error,
	onAuthExpired func(gen uint64, reason string),
) *APIClient {
	if hc == nil {
		hc = newDefaultHTTPClient()
	}
	return &APIClient{
		httpClient:     hc,
		baseCtx:        context.Background(),
		persistRefresh: persistRefresh,
		onAuthExpired:  onAuthExpired,
	}
}

func (c *APIClient) setBaseContext(ctx context.Context) {
	if ctx == nil {
		ctx = context.Background()
	}
	c.baseCtxMu.Lock()
	c.baseCtx = ctx
	c.baseCtxMu.Unlock()
}

func (c *APIClient) getBaseContext() context.Context {
	c.baseCtxMu.RLock()
	defer c.baseCtxMu.RUnlock()
	if c.baseCtx == nil {
		return context.Background()
	}
	return c.baseCtx
}

func (c *APIClient) HTTPClient() *http.Client {
	return c.httpClient
}

func (c *APIClient) setSession(gen uint64, serverURL, userID, deviceID, accessToken, refreshToken string, expiresAtMs int64) {
	c.mu.Lock()
	c.authState = clientAuthState{
		gen:          gen,
		serverURL:    platform.NormalizeServerURL(serverURL),
		userID:       strings.TrimSpace(userID),
		deviceID:     strings.TrimSpace(deviceID),
		accessToken:  strings.TrimSpace(accessToken),
		refreshToken: strings.TrimSpace(refreshToken),
		expiresAtMs:  expiresAtMs,
	}
	c.mu.Unlock()
}

func (c *APIClient) clearSession(gen uint64) {
	c.mu.Lock()
	c.authState = clientAuthState{gen: gen}
	c.mu.Unlock()
}

func (c *APIClient) snapshotAuth() clientAuthState {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.authState
}

// getValidAccessToken 返回当前有效 AccessToken；若尚未换取或即将过期则触发互斥单飞刷新。
func (c *APIClient) getValidAccessToken(ctx context.Context, expectedGen uint64) (string, error) {
	st := c.snapshotAuth()
	if expectedGen > 0 && st.gen != expectedGen {
		return "", context.Canceled
	}
	nowMs := time.Now().UnixMilli()
	if st.accessToken != "" && (st.expiresAtMs == 0 || nowMs+tokenRefreshLeewayMs < st.expiresAtMs) {
		return st.accessToken, nil
	}
	return c.ensureFreshAccessToken(ctx, expectedGen, st.accessToken)
}

// ensureFreshAccessToken 由 refreshMu 互斥保护：并发遇到 401 时仅首个协程请求 /api/v1/auth/refresh，其余协程直接复用新令牌。
func (c *APIClient) ensureFreshAccessToken(ctx context.Context, expectedGen uint64, failedToken string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}

	c.refreshMu.Lock()
	defer c.refreshMu.Unlock()

	st := c.snapshotAuth()
	if expectedGen > 0 && st.gen != expectedGen {
		return "", context.Canceled
	}
	nowMs := time.Now().UnixMilli()
	if st.accessToken != "" && st.accessToken != failedToken && (st.expiresAtMs == 0 || nowMs+tokenRefreshLeewayMs < st.expiresAtMs) {
		return st.accessToken, nil
	}

	if st.serverURL == "" || st.userID == "" || st.deviceID == "" || st.refreshToken == "" {
		apiErr := &APIError{
			StatusCode: http.StatusUnauthorized,
			Code:       syncproto.ErrCodeUnauthorized,
			Message:    "missing refresh session",
		}
		if c.onAuthExpired != nil {
			c.onAuthExpired(st.gen, apiErr.Message)
		}
		return "", apiErr
	}

	// 使用绑定于引擎根生命周期的独立超时上下文执行轮换请求，避免单个调用方中途取消导致服务端已轮换的 RefreshToken 丢失。
	refCtx, cancel := context.WithTimeout(c.getBaseContext(), defaultRefreshTimeout)
	defer cancel()

	var resp syncproto.RefreshResponse
	err := c.doRawJSON(refCtx, st.serverURL, http.MethodPost, "/api/v1/auth/refresh", "", syncproto.RefreshRequest{
		UserID:       st.userID,
		DeviceID:     st.deviceID,
		RefreshToken: st.refreshToken,
	}, &resp)
	if err != nil {
		if isAuthFatalError(err) && c.onAuthExpired != nil {
			c.onAuthExpired(st.gen, err.Error())
		}
		return "", err
	}

	c.mu.Lock()
	if c.authState.gen != st.gen {
		c.mu.Unlock()
		return "", context.Canceled
	}
	c.authState.accessToken = resp.AccessToken
	c.authState.refreshToken = resp.RefreshToken
	c.authState.expiresAtMs = resp.ExpiresAt
	c.mu.Unlock()

	if c.persistRefresh != nil {
		_ = c.persistRefresh(st.gen, st.serverURL, st.userID, resp.RefreshToken)
	}
	return resp.AccessToken, nil
}

func (c *APIClient) doAuthedJSON(ctx context.Context, expectedGen uint64, method, path string, reqBody any, respOut any) error {
	if ctx == nil {
		ctx = context.Background()
	}
	st := c.snapshotAuth()
	if expectedGen > 0 && st.gen != expectedGen {
		return context.Canceled
	}
	if st.serverURL == "" {
		return errors.New("sync server url is not configured")
	}

	tok, err := c.getValidAccessToken(ctx, expectedGen)
	if err != nil {
		return err
	}

	err = c.doRawJSON(ctx, st.serverURL, method, path, tok, reqBody, respOut)
	if err == nil {
		return nil
	}

	apiErr, isAPI := asAPIError(err)
	if !isAPI {
		return err
	}

	if isDeviceRevokedOrDisabledError(apiErr) {
		if c.onAuthExpired != nil {
			c.onAuthExpired(st.gen, apiErr.Message)
		}
		return apiErr
	}

	if apiErr.StatusCode == http.StatusUnauthorized {
		newTok, refErr := c.ensureFreshAccessToken(ctx, expectedGen, tok)
		if refErr != nil {
			return refErr
		}
		retryErr := c.doRawJSON(ctx, st.serverURL, method, path, newTok, reqBody, respOut)
		if retryErr != nil && isAuthFatalError(retryErr) && c.onAuthExpired != nil {
			c.onAuthExpired(st.gen, retryErr.Error())
		}
		return retryErr
	}

	return apiErr
}

func (c *APIClient) doRawJSON(
	ctx context.Context,
	baseURL string,
	method string,
	path string,
	bearerToken string,
	reqBody any,
	respOut any,
) error {
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, defaultRESTTimeout)
		defer cancel()
	}

	var bodyBytes []byte
	if reqBody != nil {
		var err error
		bodyBytes, err = json.Marshal(reqBody)
		if err != nil {
			return fmt.Errorf("marshal request %s %s: %w", method, path, err)
		}
	}

	var bodyReader io.Reader
	if reqBody != nil {
		bodyReader = bytes.NewReader(bodyBytes)
	}

	req, err := http.NewRequestWithContext(ctx, method, baseURL+path, bodyReader)
	if err != nil {
		return fmt.Errorf("build request %s %s: %w", method, path, err)
	}
	if reqBody != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Accept", "application/json")
	if bearerToken != "" {
		req.Header.Set("Authorization", "Bearer "+bearerToken)
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return humanizeSyncTransportError(err)
	}
	defer resp.Body.Close()

	rawResp, err := io.ReadAll(io.LimitReader(resp.Body, maxAPIResponseBytes))
	if err != nil {
		return fmt.Errorf("read response %s %s: %w", method, path, err)
	}

	if resp.StatusCode >= http.StatusBadRequest {
		var errDto syncproto.ErrorResponse
		_ = json.Unmarshal(rawResp, &errDto)
		msg := summarizeAPIErrorMessage(resp.StatusCode, errDto.Message, rawResp)
		return &APIError{
			StatusCode:     resp.StatusCode,
			Code:           errDto.Code,
			Message:        msg,
			MissingBlobIDs: errDto.MissingBlobIDs,
			CurrentKeyGen:  errDto.CurrentKeyGen,
		}
	}

	if respOut != nil && len(rawResp) > 0 {
		if err := json.Unmarshal(rawResp, respOut); err != nil {
			return fmt.Errorf("decode response %s %s: %w", method, path, err)
		}
	}
	return nil
}

func (c *APIClient) Register(ctx context.Context, serverURL string, req syncproto.RegisterRequest) (*syncproto.AuthResponse, error) {
	if req.Platform == "" {
		req.Platform = runtime.GOOS
	}
	var resp syncproto.AuthResponse
	if err := c.doRawJSON(ctx, platform.NormalizeServerURL(serverURL), http.MethodPost, "/api/v1/auth/register", "", req, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

func (c *APIClient) Login(ctx context.Context, serverURL string, req syncproto.LoginRequest) (*syncproto.AuthResponse, error) {
	if req.Platform == "" {
		req.Platform = runtime.GOOS
	}
	var resp syncproto.AuthResponse
	if err := c.doRawJSON(ctx, platform.NormalizeServerURL(serverURL), http.MethodPost, "/api/v1/auth/login", "", req, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

// RefreshOnce 向指定服务端地址发起一次无内存状态副作用的令牌刷新，用于在线切换服务端地址时核验目标地址是否为同一服务端实例。
func (c *APIClient) RefreshOnce(ctx context.Context, serverURL, userID, deviceID, refreshToken string) (*syncproto.RefreshResponse, error) {
	var resp syncproto.RefreshResponse
	err := c.doRawJSON(ctx, platform.NormalizeServerURL(serverURL), http.MethodPost, "/api/v1/auth/refresh", "", syncproto.RefreshRequest{
		UserID:       strings.TrimSpace(userID),
		DeviceID:     strings.TrimSpace(deviceID),
		RefreshToken: strings.TrimSpace(refreshToken),
	}, &resp)
	if err != nil {
		return nil, err
	}
	return &resp, nil
}

func (c *APIClient) Logout(ctx context.Context, gen uint64) error {
	return c.doAuthedJSON(ctx, gen, http.MethodPost, "/api/v1/auth/logout", map[string]any{}, nil)
}

func (c *APIClient) LogoutWithToken(ctx context.Context, serverURL, accessToken string) error {
	if serverURL == "" || accessToken == "" {
		return nil
	}
	return c.doRawJSON(ctx, platform.NormalizeServerURL(serverURL), http.MethodPost, "/api/v1/auth/logout", accessToken, map[string]any{}, nil)
}

func (c *APIClient) GetVault(ctx context.Context, gen uint64) (*syncproto.VaultMetadata, error) {
	var meta syncproto.VaultMetadata
	if err := c.doAuthedJSON(ctx, gen, http.MethodGet, "/api/v1/vault", nil, &meta); err != nil {
		return nil, err
	}
	return &meta, nil
}

func (c *APIClient) PutVault(ctx context.Context, gen uint64, req syncproto.PutVaultRequest) (*syncproto.VaultMetadata, error) {
	var meta syncproto.VaultMetadata
	if err := c.doAuthedJSON(ctx, gen, http.MethodPut, "/api/v1/vault", req, &meta); err != nil {
		return nil, err
	}
	return &meta, nil
}

func (c *APIClient) ResetVault(ctx context.Context, gen uint64, req syncproto.ResetVaultRequest) (*syncproto.VaultMetadata, error) {
	var meta syncproto.VaultMetadata
	if err := c.doAuthedJSON(ctx, gen, http.MethodPost, "/api/v1/vault/reset", req, &meta); err != nil {
		return nil, err
	}
	return &meta, nil
}

func (c *APIClient) GetRatchetHeaders(ctx context.Context, gen uint64, vaultEpoch int) (*syncproto.RatchetHeadersResponse, error) {
	q := url.Values{}
	q.Set("vault_epoch", strconv.Itoa(vaultEpoch))
	var resp syncproto.RatchetHeadersResponse
	if err := c.doAuthedJSON(ctx, gen, http.MethodGet, "/api/v1/vault/ratchet-headers?"+q.Encode(), nil, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

func (c *APIClient) RatchetVault(ctx context.Context, gen uint64, req syncproto.RatchetVaultRequest) (*syncproto.VaultMetadata, error) {
	var meta syncproto.VaultMetadata
	if err := c.doAuthedJSON(ctx, gen, http.MethodPost, "/api/v1/vault/ratchet", req, &meta); err != nil {
		return nil, err
	}
	return &meta, nil
}

func (c *APIClient) ListDevices(ctx context.Context, gen uint64) ([]model.DeviceInfo, error) {
	var out []model.DeviceInfo
	if err := c.doAuthedJSON(ctx, gen, http.MethodGet, "/api/v1/devices", nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (c *APIClient) RenameDevice(ctx context.Context, gen uint64, deviceID, newName string) error {
	path := "/api/v1/devices/" + url.PathEscape(strings.TrimSpace(deviceID))
	return c.doAuthedJSON(ctx, gen, http.MethodPatch, path, syncproto.RenameDeviceRequest{DeviceName: newName}, nil)
}

func (c *APIClient) RevokeDevice(ctx context.Context, gen uint64, deviceID string) error {
	path := "/api/v1/devices/" + url.PathEscape(strings.TrimSpace(deviceID))
	return c.doAuthedJSON(ctx, gen, http.MethodDelete, path, nil, nil)
}

func (c *APIClient) PresignUpload(ctx context.Context, gen uint64, req syncproto.PresignUploadRequest) (*syncproto.PresignUploadResponse, error) {
	var resp syncproto.PresignUploadResponse
	if err := c.doAuthedJSON(ctx, gen, http.MethodPost, "/api/v1/blobs/presign-upload", req, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

func (c *APIClient) ConfirmBlobs(ctx context.Context, gen uint64, req syncproto.ConfirmBlobsRequest) (*syncproto.ConfirmBlobsResponse, error) {
	var resp syncproto.ConfirmBlobsResponse
	if err := c.doAuthedJSON(ctx, gen, http.MethodPost, "/api/v1/blobs/confirm", req, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

func (c *APIClient) PresignDownload(ctx context.Context, gen uint64, req syncproto.PresignDownloadRequest) (*syncproto.PresignDownloadResponse, error) {
	var resp syncproto.PresignDownloadResponse
	if err := c.doAuthedJSON(ctx, gen, http.MethodPost, "/api/v1/blobs/presign-download", req, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

func (c *APIClient) PushEntities(ctx context.Context, gen uint64, req syncproto.PushRequest) (*syncproto.PushResponse, error) {
	var resp syncproto.PushResponse
	if err := c.doAuthedJSON(ctx, gen, http.MethodPost, "/api/v1/sync/push", req, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

func (c *APIClient) PullChanges(ctx context.Context, gen uint64, vaultEpoch int, afterSeq int64, limit int, opts syncproto.PullOptions) (*syncproto.PullResponse, error) {
	q := url.Values{}
	q.Set("vault_epoch", strconv.Itoa(vaultEpoch))
	q.Set("after_seq", strconv.FormatInt(afterSeq, 10))
	if limit > 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	if opts.Snapshot != "" {
		q.Set("snapshot", opts.Snapshot)
	}
	if opts.ExcludeDeviceID != "" {
		q.Set("exclude_device_id", opts.ExcludeDeviceID)
	}
	var resp syncproto.PullResponse
	if err := c.doAuthedJSON(ctx, gen, http.MethodGet, "/api/v1/sync/changes?"+q.Encode(), nil, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

func (c *APIClient) resolveStorageURL(targetURL string) string {
	trimmed := strings.TrimSpace(targetURL)
	if strings.HasPrefix(trimmed, "/") {
		st := c.snapshotAuth()
		if st.serverURL != "" {
			return st.serverURL + trimmed
		}
	}
	return trimmed
}

// PutPresigned 通过预签名 URL 直传加密二进制到 S3 兼容存储或服务端本地存储路由（不携带服务端 JWT 头）。
func (c *APIClient) PutPresigned(ctx context.Context, uploadURL string, cipherBytes []byte) error {
	resolvedURL := c.resolveStorageURL(uploadURL)
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, resolvedURL, bytes.NewReader(cipherBytes))
	if err != nil {
		return fmt.Errorf("build presigned put request: %w", err)
	}
	req.ContentLength = int64(len(cipherBytes))
	req.Header.Set("Content-Type", "application/octet-stream")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return humanizeSyncTransportError(err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		if detail := readPresignedErrorDetail(resp.Body); detail != "" {
			return fmt.Errorf("blob presigned put failed with status %d: %s", resp.StatusCode, detail)
		}
		return fmt.Errorf("blob presigned put failed with status %d", resp.StatusCode)
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxPresignedErrInspectBytes))
	return nil
}

// GetPresigned 通过预签名 URL 从 S3 兼容存储或服务端本地存储路由直下加密二进制。
func (c *APIClient) GetPresigned(ctx context.Context, downloadURL string) ([]byte, error) {
	resolvedURL := c.resolveStorageURL(downloadURL)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, resolvedURL, nil)
	if err != nil {
		return nil, fmt.Errorf("build presigned get request: %w", err)
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, humanizeSyncTransportError(err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		detail := readPresignedErrorDetail(resp.Body)
		if resp.StatusCode == http.StatusNotFound {
			msg := "blob object not found"
			if detail != "" {
				msg = detail
			}
			return nil, &APIError{
				StatusCode: http.StatusNotFound,
				Code:       syncproto.ErrCodeMissingBlob,
				Message:    msg,
			}
		}
		if detail != "" {
			return nil, fmt.Errorf("blob presigned get failed with status %d: %s", resp.StatusCode, detail)
		}
		return nil, fmt.Errorf("blob presigned get failed with status %d", resp.StatusCode)
	}

	const maxSingleBlobCipherBytes = 128 << 20 // 128 MiB hard cap
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxSingleBlobCipherBytes))
	if err != nil {
		return nil, fmt.Errorf("read blob presigned get body: %w", err)
	}
	return data, nil
}

const (
	maxPresignedErrInspectBytes = 4096
	maxPresignedErrDetailRunes  = 160
)

// readPresignedErrorDetail 从预签名上传/下载的非 2xx 响应体中提取安全的单行简短错误摘要。
// 兼容服务端本地存储纯文本错误（如 http.Error）、JSON 错误响应与 S3 XML <Error>，并自动忽略 HTML 网关错误页。
func readPresignedErrorDetail(body io.Reader) string {
	if body == nil {
		return ""
	}
	raw, _ := io.ReadAll(io.LimitReader(body, maxPresignedErrInspectBytes))
	_, _ = io.Copy(io.Discard, io.LimitReader(body, maxPresignedErrInspectBytes))
	return summarizePresignedErrorBody(raw)
}

func summarizePresignedErrorBody(raw []byte) string {
	if len(raw) == 0 || !utf8.Valid(raw) || bytes.IndexByte(raw, 0) >= 0 {
		return ""
	}
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" {
		return ""
	}

	if strings.HasPrefix(trimmed, "{") {
		var jsonErr struct {
			Message string `json:"message"`
			Error   string `json:"error"`
		}
		if json.Unmarshal([]byte(trimmed), &jsonErr) == nil {
			if msg := strings.TrimSpace(jsonErr.Message); msg != "" {
				return compactPresignedErrorText(msg)
			}
			if errText := strings.TrimSpace(jsonErr.Error); errText != "" {
				return compactPresignedErrorText(errText)
			}
		}
	}

	if strings.HasPrefix(trimmed, "<") {
		lower := strings.ToLower(trimmed)
		if strings.HasPrefix(lower, "<!doctype html") || strings.HasPrefix(lower, "<html") {
			return ""
		}
		var xmlErr struct {
			Code    string `xml:"Code"`
			Message string `xml:"Message"`
		}
		if xml.Unmarshal([]byte(trimmed), &xmlErr) == nil {
			code := strings.TrimSpace(xmlErr.Code)
			msg := strings.TrimSpace(xmlErr.Message)
			switch {
			case code != "" && msg != "":
				return compactPresignedErrorText(code + ": " + msg)
			case msg != "":
				return compactPresignedErrorText(msg)
			case code != "":
				return compactPresignedErrorText(code)
			}
		}
		return ""
	}

	return compactPresignedErrorText(trimmed)
}

func compactPresignedErrorText(s string) string {
	singleLine := strings.Join(strings.Fields(s), " ")
	if singleLine == "" {
		return ""
	}
	runes := []rune(singleLine)
	if len(runes) > maxPresignedErrDetailRunes {
		return string(runes[:maxPresignedErrDetailRunes]) + "..."
	}
	return singleLine
}

func extractHTMLTitleText(raw string) string {
	lower := strings.ToLower(raw)
	start := strings.Index(lower, "<title")
	if start < 0 {
		return ""
	}
	gt := strings.IndexByte(lower[start:], '>')
	if gt < 0 {
		return ""
	}
	contentStart := start + gt + 1
	end := strings.Index(lower[contentStart:], "</title>")
	if end < 0 {
		return ""
	}
	title := raw[contentStart : contentStart+end]
	// 剥离可能嵌套的 HTML 标签
	var b strings.Builder
	inTag := false
	for _, r := range title {
		switch {
		case r == '<':
			inTag = true
		case r == '>':
			inTag = false
		case !inTag:
			b.WriteRune(r)
		}
	}
	return compactPresignedErrorText(b.String())
}

func isLikelyHTMLPayload(lower string) bool {
	return strings.HasPrefix(lower, "<!doctype html") ||
		strings.HasPrefix(lower, "<html") ||
		strings.Contains(lower, "<html") ||
		strings.Contains(lower, "<head>") ||
		strings.Contains(lower, "<body>")
}

// summarizeAPIErrorMessage 提取安全可读的 API 错误摘要，自动清洗反向代理返回的 HTML 错误页并对 HTTP/HTTPS 端口混用给出中文提示。
func summarizeAPIErrorMessage(statusCode int, parsedMsg string, rawResp []byte) string {
	if msg := strings.TrimSpace(parsedMsg); msg != "" {
		return msg
	}
	fallback := http.StatusText(statusCode)
	if fallback == "" {
		fallback = fmt.Sprintf("HTTP %d", statusCode)
	}
	if len(rawResp) == 0 || !utf8.Valid(rawResp) || bytes.IndexByte(rawResp, 0) >= 0 {
		return fallback
	}
	trimmed := strings.TrimSpace(string(rawResp))
	if trimmed == "" {
		return fallback
	}

	if strings.HasPrefix(trimmed, "{") {
		var altErr struct {
			Error string `json:"error"`
		}
		if json.Unmarshal([]byte(trimmed), &altErr) == nil {
			if errText := compactPresignedErrorText(altErr.Error); errText != "" {
				return errText
			}
		}
	}

	lower := strings.ToLower(trimmed)
	if strings.Contains(lower, "plain http request was sent to https port") {
		return "该端口启用了 HTTPS，请将地址开头改为 https://（或改填同步服务容器自身的 HTTP 端口，如 8090）"
	}

	if isLikelyHTMLPayload(lower) {
		if title := extractHTMLTitleText(trimmed); title != "" {
			return title
		}
		return fallback
	}

	if clean := compactPresignedErrorText(trimmed); clean != "" {
		return clean
	}
	return fallback
}

package api_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"clipgear/internal/server/api"
	"clipgear/internal/server/auth"
	"clipgear/internal/server/config"
	"clipgear/internal/server/hub"
	"clipgear/internal/server/repo"
	"clipgear/internal/server/s3store"
	"clipgear/pkg/crypto"
	"clipgear/pkg/model"
	"clipgear/pkg/syncproto"
)

type apiTestEnv struct {
	t       *testing.T
	repo    *repo.MemoryRepo
	s3      *s3store.MemoryObjectStore
	authMgr *auth.Manager
	wsHub   *hub.Hub
	apiSrv  *api.Server
	httpSrv *httptest.Server
	client  *http.Client
}

func newAPITestEnv(t *testing.T, regMode config.RegistrationMode, hasherOpts ...auth.HasherOption) *apiTestEnv {
	t.Helper()

	memRepo := repo.NewMemoryRepo()
	memS3 := s3store.NewMemoryObjectStore()

	baseHasherOpts := []auth.HasherOption{
		auth.WithArgon2Params(auth.Argon2Params{
			Time:     1,
			MemoryKB: 8 * 1024,
			Threads:  1,
			KeyLen:   32,
			SaltLen:  16,
		}),
	}
	baseHasherOpts = append(baseHasherOpts, hasherOpts...)
	hasher := auth.NewPasswordHasher(baseHasherOpts...)

	secret := []byte("0123456789abcdef0123456789abcdef-test-jwt-secret")
	authMgr, err := auth.NewManager(secret, auth.WithPasswordHasher(hasher))
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}

	wsHub := hub.NewHub(
		hub.WithPingInterval(5*time.Second),
		hub.WithPingTimeout(2*time.Second),
		hub.WithWriteTimeout(2*time.Second),
	)

	cfg := &config.ServeConfig{
		RegistrationMode:       regMode,
		DefaultUserQuotaMB:     64,
		DefaultUserQuotaBytes:  64 * 1024 * 1024,
		MaxSingleBlobMB:        16,
		MaxSingleBlobBytes:     16 * 1024 * 1024,
		TombstoneRetentionDays: 60,
	}

	apiSrv := api.NewServer(cfg, memRepo, memS3, authMgr, wsHub)
	httpSrv := httptest.NewServer(apiSrv.Handler())

	env := &apiTestEnv{
		t:       t,
		repo:    memRepo,
		s3:      memS3,
		authMgr: authMgr,
		wsHub:   wsHub,
		apiSrv:  apiSrv,
		httpSrv: httpSrv,
		client:  httpSrv.Client(),
	}

	t.Cleanup(func() {
		wsHub.Close()
		httpSrv.Close()
		_ = apiSrv.Close()
		memS3.Close()
		_ = memRepo.Close()
	})

	return env
}

func (e *apiTestEnv) doJSON(method, path, token string, reqBody any, respOut any) (int, *syncproto.ErrorResponse) {
	e.t.Helper()

	var bodyReader io.Reader
	if reqBody != nil {
		raw, err := json.Marshal(reqBody)
		if err != nil {
			e.t.Fatalf("marshal request body: %v", err)
		}
		bodyReader = bytes.NewReader(raw)
	}

	req, err := http.NewRequest(method, e.httpSrv.URL+path, bodyReader)
	if err != nil {
		e.t.Fatalf("new request %s %s: %v", method, path, err)
	}
	if reqBody != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}

	resp, err := e.client.Do(req)
	if err != nil {
		e.t.Fatalf("do request %s %s: %v", method, path, err)
	}
	defer resp.Body.Close()

	respBytes, err := io.ReadAll(resp.Body)
	if err != nil {
		e.t.Fatalf("read response %s %s: %v", method, path, err)
	}

	if resp.StatusCode >= 400 {
		var errResp syncproto.ErrorResponse
		_ = json.Unmarshal(respBytes, &errResp)
		return resp.StatusCode, &errResp
	}

	if respOut != nil && len(respBytes) > 0 {
		if err := json.Unmarshal(respBytes, respOut); err != nil {
			e.t.Fatalf("decode response %s %s (%s): %v", method, path, string(respBytes), err)
		}
	}
	return resp.StatusCode, nil
}

func (e *apiTestEnv) dialWS(ctx context.Context, token string) *websocket.Conn {
	e.t.Helper()
	var userID string
	var beforeCount int
	if claims, err := e.authMgr.VerifyAccessToken(token); err == nil && claims != nil {
		userID = claims.UserID
		beforeCount = e.wsHub.ActiveDeviceCount(userID)
	}

	wsURL := "ws" + strings.TrimPrefix(e.httpSrv.URL, "http") + "/api/v1/sync/ws"
	hdr := http.Header{}
	hdr.Set("Authorization", "Bearer "+token)
	conn, _, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{
		HTTPHeader: hdr,
	})
	if err != nil {
		e.t.Fatalf("dial ws failed: %v", err)
	}
	if userID != "" {
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			if e.wsHub.ActiveDeviceCount(userID) > beforeCount {
				break
			}
			time.Sleep(time.Millisecond)
		}
	}
	return conn
}

func readWSFrame(t *testing.T, conn *websocket.Conn, timeout time.Duration) syncproto.WSControlFrame {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	_, data, err := conn.Read(ctx)
	if err != nil {
		t.Fatalf("read ws frame: %v", err)
	}
	var frame syncproto.WSControlFrame
	if err := json.Unmarshal(data, &frame); err != nil {
		t.Fatalf("unmarshal ws frame %q: %v", string(data), err)
	}
	return frame
}

func makeHexBlobID(seed string) string {
	sum := sha256.Sum256([]byte(seed))
	return hex.EncodeToString(sum[:])
}

func TestServer_RegistrationModes_And_AuthBusy(t *testing.T) {
	t.Run("Closed_InviteCode_And_Open_Modes", func(t *testing.T) {
		env := newAPITestEnv(t, config.RegistrationModeClosed)

		// 1. closed mode rejects registration with 403 ERR_REGISTRATION_CLOSED.
		status, errResp := env.doJSON(http.MethodPost, "/api/v1/auth/register", "", syncproto.RegisterRequest{
			Username:   "alice",
			Password:   "pass-123456",
			DeviceID:   "dev-a",
			DeviceName: "Alice Mac",
			Platform:   "darwin",
		}, nil)
		if status != http.StatusForbidden || errResp.Code != syncproto.ErrCodeRegistrationClosed {
			t.Fatalf("expected 403 ERR_REGISTRATION_CLOSED, got status=%d err=%+v", status, errResp)
		}

		// 2. invite_code mode requires valid unexhausted invite code.
		env.apiSrv.SetRegistrationMode(config.RegistrationModeInviteCode)
		if err := env.repo.CreateInviteCode(context.Background(), repo.InviteCode{
			Code:      "INV-ONCE",
			MaxUses:   1,
			CreatedAt: time.Now().UnixMilli(),
		}); err != nil {
			t.Fatalf("CreateInviteCode: %v", err)
		}

		status, errResp = env.doJSON(http.MethodPost, "/api/v1/auth/register", "", syncproto.RegisterRequest{
			Username:   "alice",
			Password:   "pass-123456",
			InviteCode: "WRONG-CODE",
			DeviceID:   "dev-a",
			DeviceName: "Alice Mac",
			Platform:   "darwin",
		}, nil)
		if status != http.StatusBadRequest || errResp.Code != syncproto.ErrCodeInvalidInviteCode {
			t.Fatalf("expected 400 ERR_INVALID_INVITE_CODE, got status=%d err=%+v", status, errResp)
		}

		var aliceAuth syncproto.AuthResponse
		status, errResp = env.doJSON(http.MethodPost, "/api/v1/auth/register", "", syncproto.RegisterRequest{
			Username:   "alice",
			Password:   "pass-123456",
			InviteCode: "INV-ONCE",
			DeviceID:   "dev-a",
			DeviceName: "Alice Mac",
			Platform:   "darwin",
		}, &aliceAuth)
		if status != http.StatusOK || errResp != nil {
			t.Fatalf("register with valid invite failed: status=%d err=%+v", status, errResp)
		}
		if aliceAuth.UserID == "" || aliceAuth.AccessToken == "" || aliceAuth.RefreshToken == "" || aliceAuth.Vault.Initialized {
			t.Fatalf("unexpected register response: %+v", aliceAuth)
		}

		// Exhausted invite code must fail on second registration.
		status, errResp = env.doJSON(http.MethodPost, "/api/v1/auth/register", "", syncproto.RegisterRequest{
			Username:   "bob",
			Password:   "pass-123456",
			InviteCode: "INV-ONCE",
			DeviceID:   "dev-b",
			DeviceName: "Bob Mac",
			Platform:   "darwin",
		}, nil)
		if status != http.StatusBadRequest || errResp.Code != syncproto.ErrCodeInvalidInviteCode {
			t.Fatalf("expected 400 ERR_INVALID_INVITE_CODE for exhausted code, got status=%d err=%+v", status, errResp)
		}

		// 3. open mode registers without invite code and enforces unique username.
		env.apiSrv.SetRegistrationMode(config.RegistrationModeOpen)
		var bobAuth syncproto.AuthResponse
		status, errResp = env.doJSON(http.MethodPost, "/api/v1/auth/register", "", syncproto.RegisterRequest{
			Username:   "bob",
			Password:   "pass-654321",
			DeviceID:   "dev-b",
			DeviceName: "Bob Mac",
			Platform:   "darwin",
		}, &bobAuth)
		if status != http.StatusOK || errResp != nil || bobAuth.Username != "bob" {
			t.Fatalf("open register failed: status=%d err=%+v resp=%+v", status, errResp, bobAuth)
		}

		status, errResp = env.doJSON(http.MethodPost, "/api/v1/auth/register", "", syncproto.RegisterRequest{
			Username:   "bob",
			Password:   "pass-654321",
			DeviceID:   "dev-b2",
			DeviceName: "Bob Mac 2",
			Platform:   "darwin",
		}, nil)
		if status != http.StatusConflict || errResp.Code != syncproto.ErrCodeUsernameTaken {
			t.Fatalf("expected 409 ERR_USERNAME_TAKEN, got status=%d err=%+v", status, errResp)
		}
	})

	t.Run("AuthSemaphoreOverload_Returns503AuthBusy", func(t *testing.T) {
		entered := make(chan struct{}, 4)
		release := make(chan struct{})
		var once sync.Once

		env := newAPITestEnv(
			t,
			config.RegistrationModeOpen,
			auth.WithMaxConcurrency(1),
			auth.WithAcquireTimeout(25*time.Millisecond),
			auth.WithComputeHook(func() {
				once.Do(func() {
					entered <- struct{}{}
					<-release
				})
			}),
		)

		firstDone := make(chan int, 1)
		go func() {
			st, _ := env.doJSON(http.MethodPost, "/api/v1/auth/register", "", syncproto.RegisterRequest{
				Username:   "slow-user",
				Password:   "secret-1",
				DeviceID:   "dev-1",
				DeviceName: "Mac 1",
				Platform:   "darwin",
			}, nil)
			firstDone <- st
		}()

		<-entered

		status, errResp := env.doJSON(http.MethodPost, "/api/v1/auth/register", "", syncproto.RegisterRequest{
			Username:   "busy-user",
			Password:   "secret-2",
			DeviceID:   "dev-2",
			DeviceName: "Mac 2",
			Platform:   "darwin",
		}, nil)
		close(release)
		if firstSt := <-firstDone; firstSt != http.StatusOK {
			t.Fatalf("expected first request 200, got %d", firstSt)
		}
		if status != http.StatusServiceUnavailable || errResp.Code != syncproto.ErrCodeAuthBusy {
			t.Fatalf("expected 503 ERR_AUTH_BUSY, got status=%d err=%+v", status, errResp)
		}
	})
}

func TestServer_Login_RefreshRotation_DeviceRevoke_And_ImmediateReloginCacheClear(t *testing.T) {
	env := newAPITestEnv(t, config.RegistrationModeOpen)

	// 1. Register Device A.
	var authA syncproto.AuthResponse
	status, errResp := env.doJSON(http.MethodPost, "/api/v1/auth/register", "", syncproto.RegisterRequest{
		Username:   "alice",
		Password:   "correct-horse-battery",
		DeviceID:   "dev-a",
		DeviceName: "Alice MacBook Pro",
		Platform:   "darwin",
	}, &authA)
	if status != http.StatusOK || errResp != nil {
		t.Fatalf("register dev-a: status=%d err=%+v", status, errResp)
	}

	// Wrong password returns 401 ERR_INVALID_CREDENTIALS.
	status, errResp = env.doJSON(http.MethodPost, "/api/v1/auth/login", "", syncproto.LoginRequest{
		Username:   "alice",
		Password:   "wrong-password",
		DeviceID:   "dev-b",
		DeviceName: "Alice iMac",
		Platform:   "darwin",
	}, nil)
	if status != http.StatusUnauthorized || errResp.Code != syncproto.ErrCodeInvalidCredentials {
		t.Fatalf("expected 401 ERR_INVALID_CREDENTIALS, got status=%d err=%+v", status, errResp)
	}

	// 2. Login Device B and warm up DeviceStatusCache.
	var authB syncproto.AuthResponse
	status, errResp = env.doJSON(http.MethodPost, "/api/v1/auth/login", "", syncproto.LoginRequest{
		Username:   "alice",
		Password:   "correct-horse-battery",
		DeviceID:   "dev-b",
		DeviceName: "Alice iMac",
		Platform:   "darwin",
	}, &authB)
	if status != http.StatusOK || errResp != nil {
		t.Fatalf("login dev-b: status=%d err=%+v", status, errResp)
	}

	// Rotate RefreshToken on Device B; old refresh token must fail immediately.
	var refreshedB syncproto.RefreshResponse
	status, errResp = env.doJSON(http.MethodPost, "/api/v1/auth/refresh", "", syncproto.RefreshRequest{
		UserID:       authB.UserID,
		DeviceID:     "dev-b",
		RefreshToken: authB.RefreshToken,
	}, &refreshedB)
	if status != http.StatusOK || errResp != nil || refreshedB.AccessToken == "" || refreshedB.RefreshToken == "" {
		t.Fatalf("refresh dev-b failed: status=%d err=%+v resp=%+v", status, errResp, refreshedB)
	}
	status, errResp = env.doJSON(http.MethodPost, "/api/v1/auth/refresh", "", syncproto.RefreshRequest{
		UserID:       authB.UserID,
		DeviceID:     "dev-b",
		RefreshToken: authB.RefreshToken,
	}, nil)
	if status != http.StatusUnauthorized || errResp.Code != syncproto.ErrCodeUnauthorized {
		t.Fatalf("expected 401 ERR_UNAUTHORIZED on reused refresh token, got status=%d err=%+v", status, errResp)
	}

	// Access protected endpoint from Device B so its active status is cached in DeviceStatusCache.
	var vaultMeta syncproto.VaultMetadata
	status, errResp = env.doJSON(http.MethodGet, "/api/v1/vault", refreshedB.AccessToken, nil, &vaultMeta)
	if status != http.StatusOK || errResp != nil {
		t.Fatalf("GET /api/v1/vault dev-b: status=%d err=%+v", status, errResp)
	}

	// 3. List active devices & rename dev-b from dev-a.
	var devices []model.DeviceInfo
	status, errResp = env.doJSON(http.MethodGet, "/api/v1/devices", authA.AccessToken, nil, &devices)
	if status != http.StatusOK || len(devices) != 2 {
		t.Fatalf("expected 2 devices, got status=%d devices=%+v", status, devices)
	}

	status, errResp = env.doJSON(http.MethodPatch, "/api/v1/devices/dev-b", authA.AccessToken, syncproto.RenameDeviceRequest{
		DeviceName: "Alice Studio Display Mac",
	}, nil)
	if status != http.StatusOK || errResp != nil {
		t.Fatalf("rename dev-b failed: status=%d err=%+v", status, errResp)
	}

	status, _ = env.doJSON(http.MethodGet, "/api/v1/devices", authA.AccessToken, nil, &devices)
	foundRenamed := false
	for _, d := range devices {
		if d.DeviceID == "dev-b" && d.DeviceName == "Alice Studio Display Mac" && !d.IsCurrent {
			foundRenamed = true
		}
	}
	if !foundRenamed {
		t.Fatalf("renamed device not reflected in list: %+v", devices)
	}

	// Cannot kick current device via DELETE /api/v1/devices/{self}.
	status, errResp = env.doJSON(http.MethodDelete, "/api/v1/devices/dev-a", authA.AccessToken, nil, nil)
	if status != http.StatusBadRequest {
		t.Fatalf("expected 400 when revoking current device, got status=%d err=%+v", status, errResp)
	}

	// 4. Connect Device B WebSocket, then kick Device B from Device A.
	wsCtx, wsCancel := context.WithCancel(context.Background())
	defer wsCancel()
	wsConnB := env.dialWS(wsCtx, refreshedB.AccessToken)
	defer wsConnB.CloseNow()

	status, errResp = env.doJSON(http.MethodDelete, "/api/v1/devices/dev-b", authA.AccessToken, nil, nil)
	if status != http.StatusOK || errResp != nil {
		t.Fatalf("revoke dev-b failed: status=%d err=%+v", status, errResp)
	}

	// Device B WS receives device_revoked frame immediately.
	revFrame := readWSFrame(t, wsConnB, 2*time.Second)
	if revFrame.Type != syncproto.WSFrameDeviceRevoked {
		t.Fatalf("expected WS frame %q, got %+v", syncproto.WSFrameDeviceRevoked, revFrame)
	}

	// Device B holding unexpired AccessToken immediately gets 403 ERR_DEVICE_REVOKED (which also caches DeviceRevoked=true!).
	status, errResp = env.doJSON(http.MethodGet, "/api/v1/vault", refreshedB.AccessToken, nil, nil)
	if status != http.StatusForbidden || errResp.Code != syncproto.ErrCodeDeviceRevoked {
		t.Fatalf("expected immediate 403 ERR_DEVICE_REVOKED for kicked dev-b, got status=%d err=%+v", status, errResp)
	}

	// List devices only returns unrevoked dev-a.
	status, _ = env.doJSON(http.MethodGet, "/api/v1/devices", authA.AccessToken, nil, &devices)
	if status != http.StatusOK || len(devices) != 1 || devices[0].DeviceID != "dev-a" || !devices[0].IsCurrent {
		t.Fatalf("expected only dev-a active after kick, got %+v", devices)
	}

	// 5. Device B immediately re-logins via POST /api/v1/auth/login without waiting 30s TTL:
	// Login MUST invalidate the cached revoked entry so subsequent requests succeed immediately!
	var reloginB syncproto.AuthResponse
	status, errResp = env.doJSON(http.MethodPost, "/api/v1/auth/login", "", syncproto.LoginRequest{
		Username:   "alice",
		Password:   "correct-horse-battery",
		DeviceID:   "dev-b",
		DeviceName: "Alice Studio Reborn",
		Platform:   "darwin",
	}, &reloginB)
	if status != http.StatusOK || errResp != nil {
		t.Fatalf("relogin dev-b failed: status=%d err=%+v", status, errResp)
	}

	status, errResp = env.doJSON(http.MethodGet, "/api/v1/vault", reloginB.AccessToken, nil, &vaultMeta)
	if status != http.StatusOK || errResp != nil {
		t.Fatalf("expected immediate 200 after relogin (no stale 30s cache block), got status=%d err=%+v", status, errResp)
	}
}

func TestServer_Vault_KDFValidation_OptimisticLock_And_ResetBroadcast(t *testing.T) {
	env := newAPITestEnv(t, config.RegistrationModeOpen)

	var authA syncproto.AuthResponse
	status, _ := env.doJSON(http.MethodPost, "/api/v1/auth/register", "", syncproto.RegisterRequest{
		Username:   "vault-user",
		Password:   "login-pass-1",
		DeviceID:   "dev-a",
		DeviceName: "Mac A",
		Platform:   "darwin",
	}, &authA)
	if status != http.StatusOK {
		t.Fatalf("register A failed: %d", status)
	}

	var authB syncproto.AuthResponse
	status, _ = env.doJSON(http.MethodPost, "/api/v1/auth/login", "", syncproto.LoginRequest{
		Username:   "vault-user",
		Password:   "login-pass-1",
		DeviceID:   "dev-b",
		DeviceName: "Mac B",
		Platform:   "darwin",
	}, &authB)
	if status != http.StatusOK {
		t.Fatalf("login B failed: %d", status)
	}

	validSalt := bytes.Repeat([]byte{0x11}, crypto.VaultSaltLen)
	validWrapped := bytes.Repeat([]byte{0x01}, crypto.WrappedVaultKeyLen)

	// 1. Out-of-bounds KDFParams & invalid salt / wrappedVaultKey lengths must be rejected with 400.
	badPutCases := []syncproto.PutVaultRequest{
		{ExpectedEpoch: 0, VaultSalt: []byte("short"), KDFTime: 3, KDFMemoryKB: 65536, KDFThreads: 4, WrappedVaultKey: validWrapped},
		{ExpectedEpoch: 0, VaultSalt: validSalt, KDFTime: 0, KDFMemoryKB: 65536, KDFThreads: 4, WrappedVaultKey: validWrapped},
		{ExpectedEpoch: 0, VaultSalt: validSalt, KDFTime: 99, KDFMemoryKB: 65536, KDFThreads: 4, WrappedVaultKey: validWrapped},
		{ExpectedEpoch: 0, VaultSalt: validSalt, KDFTime: 3, KDFMemoryKB: 1024, KDFThreads: 4, WrappedVaultKey: validWrapped},
		{ExpectedEpoch: 0, VaultSalt: validSalt, KDFTime: 3, KDFMemoryKB: 1024 * 1024, KDFThreads: 4, WrappedVaultKey: validWrapped},
		{ExpectedEpoch: 0, VaultSalt: validSalt, KDFTime: 3, KDFMemoryKB: 65536, KDFThreads: 16, WrappedVaultKey: validWrapped},
		{ExpectedEpoch: 0, VaultSalt: validSalt, KDFTime: 3, KDFMemoryKB: 65536, KDFThreads: 4, WrappedVaultKey: []byte("bad-len")},
	}
	for i, tc := range badPutCases {
		st, errResp := env.doJSON(http.MethodPut, "/api/v1/vault", authA.AccessToken, tc, nil)
		if st != http.StatusBadRequest || errResp.Code != syncproto.ErrCodeBadRequest {
			t.Fatalf("case %d: expected 400 ERR_BAD_REQUEST on PUT /api/v1/vault, got status=%d err=%+v", i, st, errResp)
		}
	}

	stResetBad, errResetBad := env.doJSON(http.MethodPost, "/api/v1/vault/reset", authA.AccessToken, syncproto.ResetVaultRequest{
		ExpectedEpoch:   0,
		VaultSalt:       validSalt,
		KDFTime:         3,
		KDFMemoryKB:     512, // below MinKDFMemoryKB
		KDFThreads:      4,
		WrappedVaultKey: validWrapped,
	}, nil)
	if stResetBad != http.StatusBadRequest || errResetBad.Code != syncproto.ErrCodeBadRequest {
		t.Fatalf("expected 400 ERR_BAD_REQUEST on POST /api/v1/vault/reset, got status=%d err=%+v", stResetBad, errResetBad)
	}

	// 2. Optimistic lock 409 before & after vault initialization.
	stConflict, errConflict := env.doJSON(http.MethodPut, "/api/v1/vault", authA.AccessToken, syncproto.PutVaultRequest{
		ExpectedEpoch:   1,
		VaultSalt:       validSalt,
		KDFTime:         crypto.FastTestKDFParams.Time,
		KDFMemoryKB:     crypto.FastTestKDFParams.MemoryKB,
		KDFThreads:      crypto.FastTestKDFParams.Threads,
		WrappedVaultKey: validWrapped,
	}, nil)
	if stConflict != http.StatusConflict || errConflict.Code != syncproto.ErrCodeVaultEpochMismatch {
		t.Fatalf("expected 409 ERR_VAULT_EPOCH_MISMATCH, got status=%d err=%+v", stConflict, errConflict)
	}

	var initMeta syncproto.VaultMetadata
	status, errResp := env.doJSON(http.MethodPut, "/api/v1/vault", authA.AccessToken, syncproto.PutVaultRequest{
		ExpectedEpoch:   0,
		VaultSalt:       validSalt,
		KDFTime:         crypto.FastTestKDFParams.Time,
		KDFMemoryKB:     crypto.FastTestKDFParams.MemoryKB,
		KDFThreads:      crypto.FastTestKDFParams.Threads,
		WrappedVaultKey: validWrapped,
	}, &initMeta)
	if status != http.StatusOK || errResp != nil || !initMeta.Initialized || initMeta.VaultEpoch != 1 {
		t.Fatalf("vault init failed: status=%d err=%+v meta=%+v", status, errResp, initMeta)
	}

	// Stale expectedEpoch=0 now fails with 409.
	stConflict, errConflict = env.doJSON(http.MethodPut, "/api/v1/vault", authA.AccessToken, syncproto.PutVaultRequest{
		ExpectedEpoch:   0,
		VaultSalt:       validSalt,
		KDFTime:         crypto.FastTestKDFParams.Time,
		KDFMemoryKB:     crypto.FastTestKDFParams.MemoryKB,
		KDFThreads:      crypto.FastTestKDFParams.Threads,
		WrappedVaultKey: validWrapped,
	}, nil)
	if stConflict != http.StatusConflict || errConflict.Code != syncproto.ErrCodeVaultEpochMismatch {
		t.Fatalf("expected 409 on duplicate init, got status=%d err=%+v", stConflict, errConflict)
	}

	// 3. Upload a blob in epoch 1, connect Device B WS, then reset vault from Device A.
	blobID := makeHexBlobID("epoch1-blob")
	var presignResp syncproto.PresignUploadResponse
	status, _ = env.doJSON(http.MethodPost, "/api/v1/blobs/presign-upload", authA.AccessToken, syncproto.PresignUploadRequest{
		VaultEpoch: 1,
		Items: []syncproto.PresignUploadItem{
			{BlobID: blobID, Kind: syncproto.BlobKindBlob, CipherBytes: 32},
		},
	}, &presignResp)
	if status != http.StatusOK || len(presignResp.Items) != 1 {
		t.Fatalf("presign-upload failed: %d", status)
	}
	putReq, _ := http.NewRequest(http.MethodPut, presignResp.Items[0].UploadURL, bytes.NewReader(bytes.Repeat([]byte("z"), 32)))
	putResp, err := env.client.Do(putReq)
	if err != nil || putResp.StatusCode != http.StatusOK {
		t.Fatalf("s3 put failed: resp=%v err=%v", putResp, err)
	}
	putResp.Body.Close()

	status, _ = env.doJSON(http.MethodPost, "/api/v1/blobs/confirm", authA.AccessToken, syncproto.ConfirmBlobsRequest{
		VaultEpoch: 1,
		BlobIDs:    []string{blobID},
	}, nil)
	if status != http.StatusOK || env.s3.ObjectCount() != 1 {
		t.Fatalf("confirm failed: status=%d count=%d", status, env.s3.ObjectCount())
	}

	wsCtx, wsCancel := context.WithCancel(context.Background())
	defer wsCancel()
	wsConnB := env.dialWS(wsCtx, authB.AccessToken)
	defer wsConnB.CloseNow()

	// Wrong expectedEpoch on reset returns 409.
	stResetConflict, errResetConflict := env.doJSON(http.MethodPost, "/api/v1/vault/reset", authA.AccessToken, syncproto.ResetVaultRequest{
		ExpectedEpoch:   5,
		VaultSalt:       bytes.Repeat([]byte{0x22}, crypto.VaultSaltLen),
		KDFTime:         crypto.FastTestKDFParams.Time,
		KDFMemoryKB:     crypto.FastTestKDFParams.MemoryKB,
		KDFThreads:      crypto.FastTestKDFParams.Threads,
		WrappedVaultKey: bytes.Repeat([]byte{0x02}, crypto.WrappedVaultKeyLen),
	}, nil)
	if stResetConflict != http.StatusConflict || errResetConflict.Code != syncproto.ErrCodeVaultEpochMismatch {
		t.Fatalf("expected 409 on wrong reset epoch, got status=%d err=%+v", stResetConflict, errResetConflict)
	}

	var resetMeta syncproto.VaultMetadata
	status, errResp = env.doJSON(http.MethodPost, "/api/v1/vault/reset", authA.AccessToken, syncproto.ResetVaultRequest{
		ExpectedEpoch:   1,
		VaultSalt:       bytes.Repeat([]byte{0x22}, crypto.VaultSaltLen),
		KDFTime:         crypto.FastTestKDFParams.Time,
		KDFMemoryKB:     crypto.FastTestKDFParams.MemoryKB,
		KDFThreads:      crypto.FastTestKDFParams.Threads,
		WrappedVaultKey: bytes.Repeat([]byte{0x02}, crypto.WrappedVaultKeyLen),
	}, &resetMeta)
	if status != http.StatusOK || errResp != nil || resetMeta.VaultEpoch != 2 {
		t.Fatalf("vault reset failed: status=%d err=%+v meta=%+v", status, errResp, resetMeta)
	}

	// Device B receives vault_reset control frame with vaultEpoch=2.
	frame := readWSFrame(t, wsConnB, 2*time.Second)
	if frame.Type != syncproto.WSFrameVaultReset || frame.VaultEpoch != 2 {
		t.Fatalf("expected vault_reset epoch=2, got %+v", frame)
	}

	// Old S3 object is asynchronously cleaned up.
	deadline := time.Now().Add(2 * time.Second)
	for env.s3.ObjectCount() > 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if env.s3.ObjectCount() != 0 {
		t.Fatalf("expected old S3 objects cleaned after vault reset, remaining=%d", env.s3.ObjectCount())
	}
}

func TestServer_Blobs_HexValidation_SizeMismatchCleanup_MissingBlobPush_And_PokeBroadcast(t *testing.T) {
	env := newAPITestEnv(t, config.RegistrationModeOpen)

	var authA syncproto.AuthResponse
	status, _ := env.doJSON(http.MethodPost, "/api/v1/auth/register", "", syncproto.RegisterRequest{
		Username:   "sync-user",
		Password:   "sync-pass-1",
		DeviceID:   "dev-a",
		DeviceName: "Mac A",
		Platform:   "darwin",
	}, &authA)
	if status != http.StatusOK {
		t.Fatalf("register A: %d", status)
	}

	var authB syncproto.AuthResponse
	status, _ = env.doJSON(http.MethodPost, "/api/v1/auth/login", "", syncproto.LoginRequest{
		Username:   "sync-user",
		Password:   "sync-pass-1",
		DeviceID:   "dev-b",
		DeviceName: "Mac B",
		Platform:   "darwin",
	}, &authB)
	if status != http.StatusOK {
		t.Fatalf("login B: %d", status)
	}

	// Initialize vault epoch 1.
	status, _ = env.doJSON(http.MethodPut, "/api/v1/vault", authA.AccessToken, syncproto.PutVaultRequest{
		ExpectedEpoch:   0,
		VaultSalt:       bytes.Repeat([]byte{0x33}, crypto.VaultSaltLen),
		KDFTime:         crypto.FastTestKDFParams.Time,
		KDFMemoryKB:     crypto.FastTestKDFParams.MemoryKB,
		KDFThreads:      crypto.FastTestKDFParams.Threads,
		WrappedVaultKey: bytes.Repeat([]byte{0x01}, crypto.WrappedVaultKeyLen),
	}, nil)
	if status != http.StatusOK {
		t.Fatalf("init vault: %d", status)
	}

	// 1. presign-upload MUST reject non-64-char lowercase hex blobIds (including 0/1-char strings that would panic blobId[:2]).
	illegalBlobIDs := []string{
		"",
		"a",
		"../traversal",
		strings.Repeat("A", 64), // uppercase not allowed
		strings.Repeat("g", 64), // non-hex char
		strings.Repeat("a", 63), // too short
		strings.Repeat("a", 65), // too long
	}
	for _, badID := range illegalBlobIDs {
		st, errResp := env.doJSON(http.MethodPost, "/api/v1/blobs/presign-upload", authA.AccessToken, syncproto.PresignUploadRequest{
			VaultEpoch: 1,
			Items: []syncproto.PresignUploadItem{
				{BlobID: badID, Kind: syncproto.BlobKindBlob, CipherBytes: 64},
			},
		}, nil)
		if st != http.StatusBadRequest || errResp.Code != syncproto.ErrCodeBadRequest {
			t.Fatalf("illegal blobId %q: expected 400 ERR_BAD_REQUEST, got status=%d err=%+v", badID, st, errResp)
		}
	}

	// 2. Presign upload, upload mismatched byte length, confirm -> 400 ERR_BLOB_SIZE_MISMATCH + delete S3 object.
	badSizeBlobID := makeHexBlobID("bad-size-blob")
	var presignBad syncproto.PresignUploadResponse
	status, errResp := env.doJSON(http.MethodPost, "/api/v1/blobs/presign-upload", authA.AccessToken, syncproto.PresignUploadRequest{
		VaultEpoch: 1,
		Items: []syncproto.PresignUploadItem{
			{BlobID: badSizeBlobID, Kind: syncproto.BlobKindBlob, CipherBytes: 128},
		},
	}, &presignBad)
	if status != http.StatusOK || errResp != nil || presignBad.Items[0].Exists {
		t.Fatalf("presign badSizeBlob failed: status=%d err=%+v resp=%+v", status, errResp, presignBad)
	}

	// Upload 50 bytes instead of promised 128 bytes.
	putReq, _ := http.NewRequest(http.MethodPut, presignBad.Items[0].UploadURL, bytes.NewReader(bytes.Repeat([]byte("x"), 50)))
	putResp, err := env.client.Do(putReq)
	if err != nil || putResp.StatusCode != http.StatusOK {
		t.Fatalf("s3 put mismatched bytes failed: %v", err)
	}
	putResp.Body.Close()
	if env.s3.ObjectCount() != 1 {
		t.Fatalf("expected 1 object in S3 before confirm, got %d", env.s3.ObjectCount())
	}

	status, errResp = env.doJSON(http.MethodPost, "/api/v1/blobs/confirm", authA.AccessToken, syncproto.ConfirmBlobsRequest{
		VaultEpoch: 1,
		BlobIDs:    []string{badSizeBlobID},
	}, nil)
	if status != http.StatusBadRequest || errResp.Code != syncproto.ErrCodeBlobSizeMismatch {
		t.Fatalf("expected 400 ERR_BLOB_SIZE_MISMATCH, got status=%d err=%+v", status, errResp)
	}
	if env.s3.ObjectCount() != 0 {
		t.Fatalf("expected mismatched S3 object deleted immediately, remaining=%d", env.s3.ObjectCount())
	}

	// 3. Upload & confirm valid blob1, leave blob2 unconfirmed; Push referencing blob2 -> 400 ERR_MISSING_BLOB with missingBlobIds.
	blob1 := makeHexBlobID("good-blob-1")
	blob2 := makeHexBlobID("unconfirmed-blob-2")
	blob1Payload := bytes.Repeat([]byte{0xAB}, 96)

	var presignGood syncproto.PresignUploadResponse
	status, _ = env.doJSON(http.MethodPost, "/api/v1/blobs/presign-upload", authA.AccessToken, syncproto.PresignUploadRequest{
		VaultEpoch: 1,
		Items: []syncproto.PresignUploadItem{
			{BlobID: blob1, Kind: syncproto.BlobKindBlob, CipherBytes: int64(len(blob1Payload))},
			{BlobID: blob2, Kind: syncproto.BlobKindThumb, CipherBytes: 40},
		},
	}, &presignGood)
	if status != http.StatusOK || len(presignGood.Items) != 2 {
		t.Fatalf("presign good failed: %d", status)
	}

	putReq1, _ := http.NewRequest(http.MethodPut, presignGood.Items[0].UploadURL, bytes.NewReader(blob1Payload))
	putResp1, err := env.client.Do(putReq1)
	if err != nil || putResp1.StatusCode != http.StatusOK {
		t.Fatalf("s3 put blob1 failed: %v", err)
	}
	putResp1.Body.Close()

	var confirmResp syncproto.ConfirmBlobsResponse
	status, errResp = env.doJSON(http.MethodPost, "/api/v1/blobs/confirm", authA.AccessToken, syncproto.ConfirmBlobsRequest{
		VaultEpoch: 1,
		BlobIDs:    []string{blob1},
	}, &confirmResp)
	if status != http.StatusOK || errResp != nil || confirmResp.UsedBytes != int64(len(blob1Payload)) {
		t.Fatalf("confirm blob1 failed: status=%d err=%+v resp=%+v", status, errResp, confirmResp)
	}

	// Push referencing unconfirmed blob2 must return 400 ERR_MISSING_BLOB with missingBlobIds=[blob2].
	status, errResp = env.doJSON(http.MethodPost, "/api/v1/sync/push", authA.AccessToken, syncproto.PushRequest{
		VaultEpoch: 1,
		Items: []syncproto.PushEntityItem{
			{
				EntityType:      syncproto.EntityTypeClipItem,
				EntityID:        "item-missing-blob",
				Ciphertext:      []byte("encrypted-envelope"),
				BlobIDs:         []string{blob1, blob2},
				ClientUpdatedAt: 1000,
			},
		},
	}, nil)
	if status != http.StatusBadRequest || errResp.Code != syncproto.ErrCodeMissingBlob {
		t.Fatalf("expected 400 ERR_MISSING_BLOB, got status=%d err=%+v", status, errResp)
	}
	if len(errResp.MissingBlobIDs) != 1 || errResp.MissingBlobIDs[0] != blob2 {
		t.Fatalf("expected missingBlobIds=[%s], got %+v", blob2, errResp.MissingBlobIDs)
	}

	// 4. Connect Device B WS, push valid entity referencing confirmed blob1 -> 200 + WS poke + presign-download + PullChanges.
	wsCtx, wsCancel := context.WithCancel(context.Background())
	defer wsCancel()
	wsConnB := env.dialWS(wsCtx, authB.AccessToken)
	defer wsConnB.CloseNow()

	var pushResp syncproto.PushResponse
	status, errResp = env.doJSON(http.MethodPost, "/api/v1/sync/push", authA.AccessToken, syncproto.PushRequest{
		VaultEpoch: 1,
		Items: []syncproto.PushEntityItem{
			{
				EntityType:      syncproto.EntityTypeClipItem,
				EntityID:        "item-ok-1",
				Ciphertext:      []byte("encrypted-envelope-ok"),
				BlobIDs:         []string{blob1},
				ClientUpdatedAt: 2000,
			},
		},
	}, &pushResp)
	if status != http.StatusOK || errResp != nil || pushResp.MaxSeq <= 0 {
		t.Fatalf("push valid item failed: status=%d err=%+v resp=%+v", status, errResp, pushResp)
	}

	poke := readWSFrame(t, wsConnB, 2*time.Second)
	if poke.Type != syncproto.WSFramePoke || poke.LatestSeq != pushResp.MaxSeq || poke.FromDeviceID != "dev-a" {
		t.Fatalf("unexpected poke frame: %+v", poke)
	}

	// Device B pulls changes and downloads blob1 via presign-download.
	var pullResp syncproto.PullResponse
	status, errResp = env.doJSON(http.MethodGet, "/api/v1/sync/changes?vault_epoch=1&after_seq=0&limit=50", authB.AccessToken, nil, &pullResp)
	if status != http.StatusOK || errResp != nil || len(pullResp.Items) != 1 || pullResp.Items[0].EntityID != "item-ok-1" {
		t.Fatalf("pull changes on dev-b failed: status=%d err=%+v resp=%+v", status, errResp, pullResp)
	}

	var dlResp syncproto.PresignDownloadResponse
	status, errResp = env.doJSON(http.MethodPost, "/api/v1/blobs/presign-download", authB.AccessToken, syncproto.PresignDownloadRequest{
		VaultEpoch: 1,
		BlobIDs:    []string{blob1},
	}, &dlResp)
	if status != http.StatusOK || errResp != nil || dlResp.URLs[blob1] == "" {
		t.Fatalf("presign-download failed: status=%d err=%+v resp=%+v", status, errResp, dlResp)
	}
	getResp, err := env.client.Get(dlResp.URLs[blob1])
	if err != nil || getResp.StatusCode != http.StatusOK {
		t.Fatalf("s3 get failed: %v", err)
	}
	gotBlob, _ := io.ReadAll(getResp.Body)
	getResp.Body.Close()
	if !bytes.Equal(gotBlob, blob1Payload) {
		t.Fatalf("downloaded blob bytes mismatch")
	}

	// 5. Incremental PullChanges with exclude_device_id suppresses self-echo while advancing nextSeq.
	var pullSelf syncproto.PullResponse
	status, errResp = env.doJSON(
		http.MethodGet,
		"/api/v1/sync/changes?vault_epoch=1&after_seq=0&limit=50",
		authA.AccessToken,
		nil,
		&pullSelf,
	)
	if status != http.StatusOK || errResp != nil || pullSelf.NextSeq != pushResp.MaxSeq {
		t.Fatalf("initial pull A failed: status=%d err=%+v resp=%+v", status, errResp, pullSelf)
	}

	var pushResp2 syncproto.PushResponse
	status, _ = env.doJSON(http.MethodPost, "/api/v1/sync/push", authA.AccessToken, syncproto.PushRequest{
		VaultEpoch: 1,
		Items: []syncproto.PushEntityItem{
			{
				EntityType:      syncproto.EntityTypeCollection,
				EntityID:        "col-1",
				Ciphertext:      []byte("encrypted-col"),
				ClientUpdatedAt: 3000,
			},
		},
	}, &pushResp2)
	if status != http.StatusOK || pushResp2.MaxSeq <= pushResp.MaxSeq {
		t.Fatalf("second push failed: status=%d resp=%+v", status, pushResp2)
	}
	_ = readWSFrame(t, wsConnB, 2*time.Second)

	var pullNoEcho syncproto.PullResponse
	status, errResp = env.doJSON(
		http.MethodGet,
		"/api/v1/sync/changes?vault_epoch=1&after_seq=1&limit=50&exclude_device_id=dev-a",
		authA.AccessToken,
		nil,
		&pullNoEcho,
	)
	if status != http.StatusOK || errResp != nil || len(pullNoEcho.Items) != 0 || pullNoEcho.NextSeq != pushResp2.MaxSeq {
		t.Fatalf("expected 0 self-echo items and nextSeq=%d, got status=%d err=%+v resp=%+v", pushResp2.MaxSeq, status, errResp, pullNoEcho)
	}

	// 6. Quota exceeded returns 413 ERR_QUOTA_EXCEEDED; logout revokes caller's own session.
	if _, err := env.repo.SetUserQuota(context.Background(), authA.UserID, 100, time.Now().UnixMilli()); err != nil {
		t.Fatalf("SetUserQuota: %v", err)
	}
	status, errResp = env.doJSON(http.MethodPost, "/api/v1/blobs/presign-upload", authA.AccessToken, syncproto.PresignUploadRequest{
		VaultEpoch: 1,
		Items: []syncproto.PresignUploadItem{
			{BlobID: makeHexBlobID("over-quota-blob"), Kind: syncproto.BlobKindBlob, CipherBytes: 64},
		},
	}, nil)
	if status != http.StatusRequestEntityTooLarge || errResp.Code != syncproto.ErrCodeQuotaExceeded {
		t.Fatalf("expected 413 ERR_QUOTA_EXCEEDED, got status=%d err=%+v", status, errResp)
	}

	status, errResp = env.doJSON(http.MethodPost, "/api/v1/auth/logout", authB.AccessToken, nil, nil)
	if status != http.StatusOK || errResp != nil {
		t.Fatalf("logout B failed: status=%d err=%+v", status, errResp)
	}
	status, errResp = env.doJSON(http.MethodGet, "/api/v1/vault", authB.AccessToken, nil, nil)
	if status != http.StatusForbidden || errResp.Code != syncproto.ErrCodeDeviceRevoked {
		t.Fatalf("expected 403 ERR_DEVICE_REVOKED after logout, got status=%d err=%+v", status, errResp)
	}

	var health map[string]string
	status, errResp = env.doJSON(http.MethodGet, "/healthz", "", nil, &health)
	if status != http.StatusOK || errResp != nil || health["status"] != "ok" {
		t.Fatalf("healthz failed: status=%d err=%+v body=%+v", status, errResp, health)
	}
}

func TestServer_ForwardSecrecyRatchet_ZeroCopyHeaderRewrap_StaleGuard_And_WSBroadcast(t *testing.T) {
	env := newAPITestEnv(t, config.RegistrationModeOpen)

	var authA syncproto.AuthResponse
	status, errResp := env.doJSON(http.MethodPost, "/api/v1/auth/register", "", syncproto.RegisterRequest{
		Username:   "fs-alice",
		Password:   "login-pass-123",
		DeviceID:   "dev-a",
		DeviceName: "MacBook A",
		Platform:   "darwin",
	}, &authA)
	if status != http.StatusOK || errResp != nil {
		t.Fatalf("register A failed: status=%d err=%+v", status, errResp)
	}

	var authB syncproto.AuthResponse
	status, errResp = env.doJSON(http.MethodPost, "/api/v1/auth/login", "", syncproto.LoginRequest{
		Username:   "fs-alice",
		Password:   "login-pass-123",
		DeviceID:   "dev-b",
		DeviceName: "Desktop B",
		Platform:   "linux",
	}, &authB)
	if status != http.StatusOK || errResp != nil {
		t.Fatalf("login B failed: status=%d err=%+v", status, errResp)
	}

	wsConnB := env.dialWS(context.Background(), authB.AccessToken)
	defer wsConnB.CloseNow()

	// 1. Initialize v2 Forward-Secure Vault (KeyGen = 1)
	salt, _ := crypto.GenerateRandomBytes(crypto.VaultSaltLen)
	bundle, err := crypto.InitForwardSecureVault("sync-pass-v2", salt, crypto.FastTestKDFParams, authA.UserID, 1)
	if err != nil {
		t.Fatalf("InitForwardSecureVault: %v", err)
	}
	var vaultMeta syncproto.VaultMetadata
	status, errResp = env.doJSON(http.MethodPut, "/api/v1/vault", authA.AccessToken, syncproto.PutVaultRequest{
		ExpectedEpoch:   0,
		KeyGen:          1,
		VaultPubKey:     bundle.VaultPubKey,
		VaultSalt:       salt,
		KDFTime:         crypto.FastTestKDFParams.Time,
		KDFMemoryKB:     crypto.FastTestKDFParams.MemoryKB,
		KDFThreads:      crypto.FastTestKDFParams.Threads,
		WrappedVaultKey: bundle.WrappedIdentityKey,
		WrappedChainKey: bundle.WrappedChainKey,
	}, &vaultMeta)
	if status != http.StatusOK || errResp != nil || vaultMeta.KeyGen != 1 {
		t.Fatalf("put v2 vault failed: status=%d err=%+v meta=%+v", status, errResp, vaultMeta)
	}

	// 2. Push two entities at KeyGen = 1, then soft-delete item-del
	krA := bundle.KeyRing
	ctAlive1, err := krA.SealEntity(authA.UserID, 1, syncproto.EntityTypeClipItem, "item-alive", []byte(`{"id":"item-alive","plainText":"keep"}`))
	if err != nil {
		t.Fatalf("SealEntity alive: %v", err)
	}
	ctDel1, err := krA.SealEntity(authA.UserID, 1, syncproto.EntityTypeClipItem, "item-del", []byte(`{"id":"item-del","plainText":"secret"}`))
	if err != nil {
		t.Fatalf("SealEntity del: %v", err)
	}

	var push1 syncproto.PushResponse
	status, errResp = env.doJSON(http.MethodPost, "/api/v1/sync/push", authA.AccessToken, syncproto.PushRequest{
		VaultEpoch: 1,
		Items: []syncproto.PushEntityItem{
			{EntityType: syncproto.EntityTypeClipItem, EntityID: "item-alive", Ciphertext: ctAlive1, ClientUpdatedAt: 1000},
			{EntityType: syncproto.EntityTypeClipItem, EntityID: "item-del", Ciphertext: ctDel1, ClientUpdatedAt: 1001},
		},
	}, &push1)
	if status != http.StatusOK || errResp != nil {
		t.Fatalf("push gen=1 failed: status=%d err=%+v", status, errResp)
	}
	_ = readWSFrame(t, wsConnB, 2*time.Second)

	delAt := int64(1500)
	status, errResp = env.doJSON(http.MethodPost, "/api/v1/sync/push", authA.AccessToken, syncproto.PushRequest{
		VaultEpoch: 1,
		Items: []syncproto.PushEntityItem{
			{EntityType: syncproto.EntityTypeClipItem, EntityID: "item-del", ClientUpdatedAt: 1500, DeletedAt: &delAt},
		},
	}, nil)
	if status != http.StatusOK || errResp != nil {
		t.Fatalf("push tombstone failed: status=%d err=%+v", status, errResp)
	}
	_ = readWSFrame(t, wsConnB, 2*time.Second)

	// 3. Fetch 78B ratchet headers (only alive entities returned)
	var hdrResp syncproto.RatchetHeadersResponse
	status, errResp = env.doJSON(http.MethodGet, "/api/v1/vault/ratchet-headers?vault_epoch=1", authA.AccessToken, nil, &hdrResp)
	if status != http.StatusOK || errResp != nil || hdrResp.KeyGen != 1 || len(hdrResp.Items) != 1 || hdrResp.Items[0].EntityID != "item-alive" {
		t.Fatalf("get ratchet-headers failed: status=%d err=%+v resp=%+v", status, errResp, hdrResp)
	}

	// 4. Ratchet to KeyGen = 2 and verify WS vault_ratchet broadcast to Device B
	wrappedCK2, err := krA.PrepareRatchet(authA.UserID, 1, 2)
	if err != nil {
		t.Fatalf("PrepareRatchet(2): %v", err)
	}
	newHdr2, err := krA.RewrapEntityHeaderV2(authA.UserID, 1, syncproto.EntityTypeClipItem, "item-alive", hdrResp.Items[0].DekWrap, hdrResp.Items[0].BodySHA256, 2)
	if err != nil {
		t.Fatalf("RewrapEntityHeaderV2: %v", err)
	}

	// Wrong expectedSeq must trigger 409 ERR_RATCHET_CONFLICT
	status, errResp = env.doJSON(http.MethodPost, "/api/v1/vault/ratchet", authA.AccessToken, syncproto.RatchetVaultRequest{
		VaultEpoch:      1,
		ExpectedKeyGen:  1,
		NewKeyGen:       2,
		WrappedChainKey: wrappedCK2,
		Items: []syncproto.RatchetEntityUpdate{
			{EntityType: syncproto.EntityTypeClipItem, EntityID: "item-alive", ExpectedSeq: hdrResp.Items[0].ServerSeq + 99, NewDekWrap: newHdr2},
		},
	}, nil)
	if status != http.StatusConflict || errResp == nil || errResp.Code != syncproto.ErrCodeRatchetConflict {
		t.Fatalf("expected 409 ERR_RATCHET_CONFLICT, got status=%d err=%+v", status, errResp)
	}

	var ratchetedMeta syncproto.VaultMetadata
	status, errResp = env.doJSON(http.MethodPost, "/api/v1/vault/ratchet", authA.AccessToken, syncproto.RatchetVaultRequest{
		VaultEpoch:      1,
		ExpectedKeyGen:  1,
		NewKeyGen:       2,
		WrappedChainKey: wrappedCK2,
		Items: []syncproto.RatchetEntityUpdate{
			{EntityType: syncproto.EntityTypeClipItem, EntityID: "item-alive", ExpectedSeq: hdrResp.Items[0].ServerSeq, NewDekWrap: newHdr2},
		},
	}, &ratchetedMeta)
	if status != http.StatusOK || errResp != nil || ratchetedMeta.KeyGen != 2 {
		t.Fatalf("ratchet vault failed: status=%d err=%+v meta=%+v", status, errResp, ratchetedMeta)
	}

	ratchetFrame := readWSFrame(t, wsConnB, 2*time.Second)
	if ratchetFrame.Type != syncproto.WSFrameVaultRatchet || ratchetFrame.VaultEpoch != 1 || ratchetFrame.KeyGen != 2 {
		t.Fatalf("unexpected WS ratchet frame: %+v", ratchetFrame)
	}

	// 5. Pushing stale KeyGen=1 ciphertext after server advanced to KeyGen=2 must return 409 ERR_VAULT_KEY_GEN_STALE with CurrentKeyGen=2
	staleCT, _ := krA.SealEntity(authA.UserID, 1, syncproto.EntityTypeClipItem, "item-stale", []byte(`{"id":"item-stale"}`))
	status, errResp = env.doJSON(http.MethodPost, "/api/v1/sync/push", authB.AccessToken, syncproto.PushRequest{
		VaultEpoch: 1,
		Items: []syncproto.PushEntityItem{
			{EntityType: syncproto.EntityTypeClipItem, EntityID: "item-stale", Ciphertext: staleCT, ClientUpdatedAt: 2000},
		},
	}, nil)
	if status != http.StatusConflict || errResp == nil || errResp.Code != syncproto.ErrCodeVaultKeyGenStale || errResp.CurrentKeyGen != 2 {
		t.Fatalf("expected 409 ERR_VAULT_KEY_GEN_STALE (currentKeyGen=2), got status=%d err=%+v", status, errResp)
	}

	// 6. New Device C unlocks at KeyGen=2 directly and decrypts item-alive without ever having KeyGen=1
	krC, err := crypto.UnlockForwardSecureVault(
		ratchetedMeta.WrappedVaultKey,
		ratchetedMeta.WrappedChainKey,
		ratchetedMeta.VaultPubKey,
		"sync-pass-v2",
		ratchetedMeta.VaultSalt,
		crypto.FastTestKDFParams,
		authA.UserID,
		1,
		ratchetedMeta.KeyGen,
	)
	if err != nil {
		t.Fatalf("UnlockForwardSecureVault(Device C): %v", err)
	}
	var pullC syncproto.PullResponse
	status, errResp = env.doJSON(http.MethodGet, "/api/v1/sync/changes?vault_epoch=1&after_seq=0&limit=50", authB.AccessToken, nil, &pullC)
	if status != http.StatusOK || errResp != nil {
		t.Fatalf("pullC failed: status=%d err=%+v", status, errResp)
	}
	foundAlive := false
	for _, ent := range pullC.Items {
		if ent.EntityID == "item-alive" {
			foundAlive = true
			plain, openErr := krC.OpenEntity(authA.UserID, 1, ent.EntityType, ent.EntityID, ent.Ciphertext)
			if openErr != nil || !strings.Contains(string(plain), `"keep"`) {
				t.Fatalf("krC failed to decrypt rewrapped item-alive: err=%v plain=%q", openErr, plain)
			}
		}
	}
	if !foundAlive {
		t.Fatal("expected item-alive in pullC response")
	}
	if _, err := krC.OpenEntity(authA.UserID, 1, syncproto.EntityTypeClipItem, "item-del", ctDel1); !errors.Is(err, crypto.ErrKeyGenExpired) {
		t.Fatalf("expected captured gen=1 deleted item ciphertext to be undecryptable (ErrKeyGenExpired), got %v", err)
	}
}

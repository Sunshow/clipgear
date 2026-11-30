package auth_test

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"clipgear/internal/server/auth"
	"clipgear/internal/server/config"
)

func TestPasswordHasher_HashVerifyAndConcurrencyLimit(t *testing.T) {
	fastParams := auth.Argon2Params{
		Time:     1,
		MemoryKB: 16 * 1024,
		Threads:  1,
		KeyLen:   32,
		SaltLen:  16,
	}

	hasher := auth.NewPasswordHasher(
		auth.WithArgon2Params(fastParams),
		auth.WithMaxConcurrency(4),
		auth.WithAcquireTimeout(time.Second),
	)

	ctx := context.Background()
	encoded, err := hasher.HashPassword(ctx, "CorrectHorseBatteryStaple!")
	if err != nil {
		t.Fatalf("HashPassword unexpected error: %v", err)
	}
	if !strings.HasPrefix(encoded, "$argon2id$v=19$") {
		t.Fatalf("expected PHC argon2id prefix, got %q", encoded)
	}

	if err := hasher.VerifyPassword(ctx, "CorrectHorseBatteryStaple!", encoded); err != nil {
		t.Fatalf("VerifyPassword with correct password failed: %v", err)
	}
	if err := hasher.VerifyPassword(ctx, "WrongPassword", encoded); !errors.Is(err, auth.ErrPasswordMismatch) {
		t.Fatalf("expected ErrPasswordMismatch, got %v", err)
	}
	if err := hasher.VerifyPassword(ctx, "CorrectHorseBatteryStaple!", "not-a-phc-hash"); !errors.Is(err, auth.ErrInvalidPasswordHash) {
		t.Fatalf("expected ErrInvalidPasswordHash, got %v", err)
	}
	if _, err := hasher.HashPassword(ctx, ""); err == nil {
		t.Fatalf("expected error for empty password")
	}

	// Verify concurrency semaphore limit = 2 returns auth.ErrBusy on timeout.
	entered := make(chan struct{}, 2)
	release := make(chan struct{})
	var hookMu sync.Mutex
	blockActive := true

	limitedHasher := auth.NewPasswordHasher(
		auth.WithArgon2Params(fastParams),
		auth.WithMaxConcurrency(2),
		auth.WithAcquireTimeout(35*time.Millisecond),
		auth.WithComputeHook(func() {
			hookMu.Lock()
			shouldBlock := blockActive
			hookMu.Unlock()
			if !shouldBlock {
				return
			}
			entered <- struct{}{}
			<-release
		}),
	)

	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := limitedHasher.HashPassword(ctx, "slot-holder"); err != nil {
				t.Errorf("slot holder HashPassword failed: %v", err)
			}
		}()
	}

	// Wait until both semaphore slots are occupied.
	for i := 0; i < 2; i++ {
		select {
		case <-entered:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for semaphore slots to fill")
		}
	}

	// Third concurrent HashPassword and VerifyPassword must time out with auth.ErrBusy.
	if _, err := limitedHasher.HashPassword(ctx, "overflow"); !errors.Is(err, auth.ErrBusy) {
		t.Fatalf("expected auth.ErrBusy from HashPassword when semaphore full, got %v", err)
	}
	if err := limitedHasher.VerifyPassword(ctx, "CorrectHorseBatteryStaple!", encoded); !errors.Is(err, auth.ErrBusy) {
		t.Fatalf("expected auth.ErrBusy from VerifyPassword when semaphore full, got %v", err)
	}

	// Release occupied slots and verify subsequent operations succeed.
	hookMu.Lock()
	blockActive = false
	hookMu.Unlock()
	close(release)
	wg.Wait()

	if err := limitedHasher.VerifyPassword(ctx, "CorrectHorseBatteryStaple!", encoded); err != nil {
		t.Fatalf("expected VerifyPassword to succeed after slots released, got %v", err)
	}
}

func TestAccessToken_SignParseExpireAndTamper(t *testing.T) {
	secret := []byte("0123456789abcdef0123456789abcdef-super-secret")
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)

	token, err := auth.SignAccessToken(secret, "user-123", "dev-abc", now, 15*time.Minute)
	if err != nil {
		t.Fatalf("SignAccessToken failed: %v", err)
	}

	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		t.Fatalf("expected 3 JWT segments, got %d", len(parts))
	}
	hdrJSON, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		t.Fatalf("decode header: %v", err)
	}
	var hdr map[string]string
	if err := json.Unmarshal(hdrJSON, &hdr); err != nil {
		t.Fatalf("unmarshal header: %v", err)
	}
	if hdr["alg"] != "HS256" {
		t.Fatalf("expected alg HS256, got %q", hdr["alg"])
	}

	claims, err := auth.ParseAccessToken(secret, token, now.Add(5*time.Minute))
	if err != nil {
		t.Fatalf("ParseAccessToken valid token failed: %v", err)
	}
	if claims.UserID != "user-123" || claims.DeviceID != "dev-abc" {
		t.Fatalf("unexpected claims: %+v", claims)
	}
	if claims.ExpiresAt != now.Add(15*time.Minute).Unix() {
		t.Fatalf("unexpected exp %d", claims.ExpiresAt)
	}

	// Expired token must be rejected.
	if _, err := auth.ParseAccessToken(secret, token, now.Add(15*time.Minute)); !errors.Is(err, auth.ErrTokenExpired) {
		t.Fatalf("expected ErrTokenExpired at exact expiry boundary, got %v", err)
	}
	if _, err := auth.ParseAccessToken(secret, token, now.Add(16*time.Minute)); !errors.Is(err, auth.ErrTokenExpired) {
		t.Fatalf("expected ErrTokenExpired after expiry, got %v", err)
	}

	// Tampered signature must be rejected.
	tamperedSig := parts[0] + "." + parts[1] + "." + parts[2][:len(parts[2])-2] + "AA"
	if _, err := auth.ParseAccessToken(secret, tamperedSig, now); err == nil {
		t.Fatal("expected tampered signature to be rejected")
	}

	// Tampered payload must be rejected.
	altPayload := base64.RawURLEncoding.EncodeToString([]byte(`{"sub":"admin","did":"dev-abc","iat":1796040000,"exp":1996040900}`))
	tamperedPayload := parts[0] + "." + altPayload + "." + parts[2]
	if _, err := auth.ParseAccessToken(secret, tamperedPayload, now); err == nil {
		t.Fatal("expected tampered payload to be rejected")
	}

	// Non-HS256 alg header signed with same HMAC key must still be rejected.
	badHdr := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"HS384","typ":"JWT"}`))
	signingInput := badHdr + "." + parts[1]
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte(signingInput))
	forgedAlgToken := signingInput + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	if _, err := auth.ParseAccessToken(secret, forgedAlgToken, now); err == nil {
		t.Fatal("expected non-HS256 alg token to be rejected")
	}

	// Short secret (< 32B) must be rejected.
	if _, err := auth.SignAccessToken([]byte("short-secret"), "u1", "d1", now, time.Minute); err == nil {
		t.Fatal("expected short secret to fail SignAccessToken")
	}
}

func TestRefreshToken_AndDeviceStatusCache(t *testing.T) {
	raw, hashed, err := auth.GenerateRefreshToken()
	if err != nil {
		t.Fatalf("GenerateRefreshToken failed: %v", err)
	}
	if len(raw) < 32 || len(hashed) != 64 {
		t.Fatalf("unexpected token/hash lengths: raw=%d hash=%d", len(raw), len(hashed))
	}
	if got := auth.HashRefreshToken(raw); got != hashed {
		t.Fatalf("HashRefreshToken mismatch: got %q want %q", got, hashed)
	}

	var clockMu sync.Mutex
	curTime := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	nowFn := func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return curTime
	}
	advance := func(d time.Duration) {
		clockMu.Lock()
		curTime = curTime.Add(d)
		clockMu.Unlock()
	}

	cache := auth.NewDeviceStatusCache(30*time.Second, auth.WithCacheClock(nowFn))

	cache.Set("user1", "devA", auth.DeviceStatus{UserDisabled: false, DeviceRevoked: false})
	cache.Set("user1", "devB", auth.DeviceStatus{UserDisabled: false, DeviceRevoked: false})
	cache.Set("user2", "devC", auth.DeviceStatus{UserDisabled: false, DeviceRevoked: false})

	advance(29 * time.Second)
	if st, ok := cache.Get("user1", "devA"); !ok || !st.IsActive() {
		t.Fatalf("expected (user1, devA) cached active at 29s, ok=%v st=%+v", ok, st)
	}

	// Immediate single-device invalidation.
	cache.InvalidateDevice("user1", "devA")
	if _, ok := cache.Get("user1", "devA"); ok {
		t.Fatal("expected (user1, devA) to be invalidated immediately")
	}
	if _, ok := cache.Get("user1", "devB"); !ok {
		t.Fatal("expected (user1, devB) to remain cached")
	}

	// Immediate whole-user invalidation.
	cache.Set("user1", "devA", auth.DeviceStatus{})
	cache.InvalidateUser("user1")
	if _, ok := cache.Get("user1", "devA"); ok {
		t.Fatal("expected (user1, devA) evicted after InvalidateUser")
	}
	if _, ok := cache.Get("user1", "devB"); ok {
		t.Fatal("expected (user1, devB) evicted after InvalidateUser")
	}
	if _, ok := cache.Get("user2", "devC"); !ok {
		t.Fatal("expected (user2, devC) untouched after InvalidateUser(user1)")
	}

	// TTL 30s expiration.
	advance(2 * time.Second) // total 31s from initial Set for user2/devC
	if _, ok := cache.Get("user2", "devC"); ok {
		t.Fatal("expected (user2, devC) expired after 31s (> 30s TTL)")
	}

	// Verify CheckOrLoad version guard prevents stale loader from re-populating invalidated device.
	loaderEntered := make(chan struct{})
	loaderContinue := make(chan struct{})
	var loadErr error
	var loadedStatus auth.DeviceStatus
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		loadedStatus, loadErr = cache.CheckOrLoad(context.Background(), "user9", "devZ", func(_ context.Context, _, _ string) (auth.DeviceStatus, error) {
			close(loaderEntered)
			<-loaderContinue
			return auth.DeviceStatus{UserDisabled: false, DeviceRevoked: false}, nil
		})
	}()
	<-loaderEntered
	cache.InvalidateDevice("user9", "devZ")
	close(loaderContinue)
	wg.Wait()
	if loadErr != nil || !loadedStatus.IsActive() {
		t.Fatalf("unexpected CheckOrLoad result: err=%v status=%+v", loadErr, loadedStatus)
	}
	if _, ok := cache.Get("user9", "devZ"); ok {
		t.Fatal("expected stale CheckOrLoad result not to be cached after concurrent InvalidateDevice")
	}

	// Verify Manager convenience wrapper.
	mgr, err := auth.NewManager([]byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatalf("NewManager failed: %v", err)
	}
	tok, expMs, err := mgr.IssueAccessToken("user1", "devA")
	if err != nil || tok == "" || expMs <= 0 {
		t.Fatalf("IssueAccessToken failed: tok=%q expMs=%d err=%v", tok, expMs, err)
	}
	parsed, err := mgr.VerifyAccessToken(tok)
	if err != nil || parsed.UserID != "user1" || parsed.DeviceID != "devA" {
		t.Fatalf("VerifyAccessToken failed: claims=%+v err=%v", parsed, err)
	}
}

func TestServerConfig_LoadServeAndAdminConfig(t *testing.T) {
	// LoadAdminConfig requires ONLY DATABASE_URL.
	t.Setenv("DATABASE_URL", "postgres://clipgear:pass@localhost:5432/clipgear?sslmode=disable")
	t.Setenv("JWT_SECRET", "")
	t.Setenv("S3_ENDPOINT", "")
	t.Setenv("S3_ACCESS_KEY", "")
	t.Setenv("S3_SECRET_KEY", "")

	adminCfg, err := config.LoadAdminConfig()
	if err != nil {
		t.Fatalf("LoadAdminConfig should succeed with only DATABASE_URL: %v", err)
	}
	if adminCfg.DefaultUserQuotaBytes != 1024*1024*1024 {
		t.Fatalf("unexpected default quota bytes: %d", adminCfg.DefaultUserQuotaBytes)
	}

	// LoadServeConfig must fail when JWT_SECRET / S3_* are missing.
	if _, err := config.LoadServeConfig(); err == nil {
		t.Fatal("expected LoadServeConfig to fail without JWT_SECRET and S3_*")
	}

	// Populate required serve env vars and check defaults & bounds.
	t.Setenv("JWT_SECRET", "short")
	t.Setenv("S3_ENDPOINT", "localhost:9000")
	t.Setenv("S3_ACCESS_KEY", "minioadmin")
	t.Setenv("S3_SECRET_KEY", "minioadminsecret")
	if _, err := config.LoadServeConfig(); err == nil {
		t.Fatal("expected LoadServeConfig to reject JWT_SECRET < 32 bytes")
	}

	t.Setenv("JWT_SECRET", "0123456789abcdef0123456789abcdef")
	serveCfg, err := config.LoadServeConfig()
	if err != nil {
		t.Fatalf("LoadServeConfig valid env failed: %v", err)
	}
	if serveCfg.ListenAddr != ":8090" {
		t.Fatalf("expected default ListenAddr :8090, got %q", serveCfg.ListenAddr)
	}
	if serveCfg.RegistrationMode != config.RegistrationModeInviteCode {
		t.Fatalf("expected default RegistrationMode invite_code, got %q", serveCfg.RegistrationMode)
	}
	if serveCfg.S3PublicEndpoint != "localhost:9000" {
		t.Fatalf("expected S3PublicEndpoint to default to S3Endpoint, got %q", serveCfg.S3PublicEndpoint)
	}
	if serveCfg.S3Bucket != "clipgear" || serveCfg.S3Region != "us-east-1" || !serveCfg.S3UseSSL || !serveCfg.S3PathStyle {
		t.Fatalf("unexpected S3 defaults: %+v", serveCfg)
	}

	t.Setenv("REGISTRATION_MODE", "invalid_mode")
	if _, err := config.LoadServeConfig(); err == nil {
		t.Fatal("expected invalid REGISTRATION_MODE to fail")
	}
}

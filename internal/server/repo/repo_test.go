package repo_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"os"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"clipgear/internal/server/repo"
	"clipgear/pkg/syncproto"
)

func TestMemoryRepo_ComplianceSuite(t *testing.T) {
	runRepoComplianceSuite(t, func(t *testing.T) repo.Repository {
		t.Helper()
		r := repo.NewMemoryRepo()
		t.Cleanup(func() { _ = r.Close() })
		return r
	})
}

func TestPostgresRepo_ComplianceSuite(t *testing.T) {
	dbURL := strings.TrimSpace(os.Getenv("TEST_DATABASE_URL"))
	if dbURL == "" {
		t.Skip("TEST_DATABASE_URL not set; skipping real PostgreSQL compliance suite")
	}

	runRepoComplianceSuite(t, func(t *testing.T) repo.Repository {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()

		var randSuffix [6]byte
		if _, err := rand.Read(randSuffix[:]); err != nil {
			t.Fatalf("generate schema suffix: %v", err)
		}
		schemaName := "test_clipgear_" + hex.EncodeToString(randSuffix[:])

		adminPool, err := pgxpool.New(ctx, dbURL)
		if err != nil {
			t.Fatalf("connect admin pool: %v", err)
		}
		if _, err := adminPool.Exec(ctx, "CREATE SCHEMA "+schemaName); err != nil {
			adminPool.Close()
			t.Fatalf("create isolated schema %s: %v", schemaName, err)
		}

		cfg, err := pgxpool.ParseConfig(dbURL)
		if err != nil {
			adminPool.Close()
			t.Fatalf("parse db url: %v", err)
		}
		if cfg.ConnConfig.RuntimeParams == nil {
			cfg.ConnConfig.RuntimeParams = make(map[string]string)
		}
		cfg.ConnConfig.RuntimeParams["search_path"] = schemaName

		pool, err := pgxpool.NewWithConfig(ctx, cfg)
		if err != nil {
			_, _ = adminPool.Exec(context.Background(), "DROP SCHEMA IF EXISTS "+schemaName+" CASCADE")
			adminPool.Close()
			t.Fatalf("connect test schema pool: %v", err)
		}

		pgRepo, err := repo.NewPostgresRepoWithPool(ctx, pool)
		if err != nil {
			pool.Close()
			_, _ = adminPool.Exec(context.Background(), "DROP SCHEMA IF EXISTS "+schemaName+" CASCADE")
			adminPool.Close()
			t.Fatalf("init postgres repo: %v", err)
		}

		t.Cleanup(func() {
			_ = pgRepo.Close()
			cleanCtx, cleanCancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cleanCancel()
			_, _ = adminPool.Exec(cleanCtx, "DROP SCHEMA IF EXISTS "+schemaName+" CASCADE")
			adminPool.Close()
		})

		return pgRepo
	})
}

func makeBlobID(tag string) string {
	sum := sha256.Sum256([]byte(tag))
	return hex.EncodeToString(sum[:])
}

func initTestVault(t *testing.T, ctx context.Context, r repo.Repository, userID string, nowMs int64) syncproto.VaultMetadata {
	t.Helper()
	salt := bytes.Repeat([]byte{0xAA}, 32)
	wrapped := bytes.Repeat([]byte{0xBB}, 73)
	meta, err := r.PutVault(ctx, userID, syncproto.PutVaultRequest{
		ExpectedEpoch:   0,
		VaultSalt:       salt,
		KDFTime:         3,
		KDFMemoryKB:     65536,
		KDFThreads:      4,
		WrappedVaultKey: wrapped,
	}, nowMs)
	if err != nil {
		t.Fatalf("PutVault init failed: %v", err)
	}
	if !meta.Initialized || meta.VaultEpoch != 1 {
		t.Fatalf("unexpected initialized vault metadata: %+v", meta)
	}
	return meta
}

func runRepoComplianceSuite(t *testing.T, newRepo func(t *testing.T) repo.Repository) {
	t.Run("InviteCode_UserUniqueness_And_DeviceLifecycle", func(t *testing.T) {
		ctx := context.Background()
		r := newRepo(t)
		nowMs := int64(1_700_000_000_000)

		// 1. Expired invite code must be rejected.
		expiredAt := nowMs - 1
		if err := r.CreateInviteCode(ctx, repo.InviteCode{
			Code:      "INV-EXPIRED",
			MaxUses:   5,
			ExpiresAt: &expiredAt,
			CreatedAt: nowMs - 10_000,
		}); err != nil {
			t.Fatalf("CreateInviteCode expired: %v", err)
		}
		if _, _, err := r.RegisterUser(ctx, repo.RegisterUserParams{
			UserID:        uuid.NewString(),
			Username:      "exp-user",
			PasswordHash:  "hash-exp",
			QuotaBytes:    1024 * 1024,
			ConsumeInvite: true,
			InviteCode:    "INV-EXPIRED",
			Device: repo.UpsertDeviceParams{
				DeviceID:         "dev-1",
				DeviceName:       "Mac",
				Platform:         "darwin",
				RefreshTokenHash: "rt-exp",
				RefreshExpiresAt: nowMs + 86_400_000,
				LastIP:           "127.0.0.1",
			},
			NowMs: nowMs,
		}); !errors.Is(err, repo.ErrInvalidInviteCode) {
			t.Fatalf("expected ErrInvalidInviteCode for expired code, got %v", err)
		}

		// 2. Concurrent atomic deduction of invite code with MaxUses = 3.
		futureExp := nowMs + 600_000
		if err := r.CreateInviteCode(ctx, repo.InviteCode{
			Code:      "INV-ATOMIC-3",
			MaxUses:   3,
			ExpiresAt: &futureExp,
			CreatedAt: nowMs,
		}); err != nil {
			t.Fatalf("CreateInviteCode atomic: %v", err)
		}

		const workers = 16
		var wg sync.WaitGroup
		wg.Add(workers)
		errs := make(chan error, workers)
		for i := 0; i < workers; i++ {
			i := i
			go func() {
				defer wg.Done()
				_, _, err := r.RegisterUser(ctx, repo.RegisterUserParams{
					UserID:        uuid.NewString(),
					Username:      fmt.Sprintf("invitee-%02d", i),
					PasswordHash:  "hash",
					QuotaBytes:    10 * 1024 * 1024,
					ConsumeInvite: true,
					InviteCode:    "INV-ATOMIC-3",
					Device: repo.UpsertDeviceParams{
						DeviceID:         "dev-init",
						DeviceName:       "MacBook",
						Platform:         "darwin",
						RefreshTokenHash: fmt.Sprintf("rt-%d", i),
						RefreshExpiresAt: nowMs + 86_400_000,
					},
					NowMs: nowMs,
				})
				errs <- err
			}()
		}
		wg.Wait()
		close(errs)

		successCount := 0
		invalidInviteCount := 0
		for err := range errs {
			switch {
			case err == nil:
				successCount++
			case errors.Is(err, repo.ErrInvalidInviteCode):
				invalidInviteCount++
			default:
				t.Fatalf("unexpected concurrent RegisterUser error: %v", err)
			}
		}
		if successCount != 3 || invalidInviteCount != workers-3 {
			t.Fatalf("expected 3 successes and %d ErrInvalidInviteCode, got %d and %d", workers-3, successCount, invalidInviteCount)
		}

		inv, err := r.GetInviteCode(ctx, "INV-ATOMIC-3")
		if err != nil {
			t.Fatalf("GetInviteCode: %v", err)
		}
		if inv.UsedCount != 3 {
			t.Fatalf("expected UsedCount=3, got %d", inv.UsedCount)
		}

		// 3. Username uniqueness & invite rollback when username is already taken.
		alice, devA, err := r.RegisterUser(ctx, repo.RegisterUserParams{
			UserID:        uuid.NewString(),
			Username:      "alice",
			PasswordHash:  "hash-alice",
			QuotaBytes:    50 * 1024 * 1024,
			ConsumeInvite: false,
			Device: repo.UpsertDeviceParams{
				DeviceID:         "dev-a",
				DeviceName:       "Alice iMac",
				Platform:         "darwin",
				RefreshTokenHash: "rt-a-1",
				RefreshExpiresAt: nowMs + 90*86_400_000,
				LastIP:           "10.0.0.1",
			},
			NowMs: nowMs,
		})
		if err != nil {
			t.Fatalf("RegisterUser alice: %v", err)
		}
		if devA.RevokedAt != nil {
			t.Fatalf("expected active initial device, got revokedAt=%v", devA.RevokedAt)
		}

		if err := r.CreateInviteCode(ctx, repo.InviteCode{
			Code:      "INV-KEEP-ON-DUP",
			MaxUses:   1,
			CreatedAt: nowMs,
		}); err != nil {
			t.Fatalf("CreateInviteCode dup test: %v", err)
		}
		if _, _, err := r.RegisterUser(ctx, repo.RegisterUserParams{
			UserID:        uuid.NewString(),
			Username:      "alice",
			PasswordHash:  "hash-dup",
			QuotaBytes:    50 * 1024 * 1024,
			ConsumeInvite: true,
			InviteCode:    "INV-KEEP-ON-DUP",
			Device: repo.UpsertDeviceParams{
				DeviceID:         "dev-x",
				DeviceName:       "Dup Mac",
				Platform:         "darwin",
				RefreshTokenHash: "rt-dup",
				RefreshExpiresAt: nowMs + 86_400_000,
			},
			NowMs: nowMs,
		}); !errors.Is(err, repo.ErrUsernameTaken) {
			t.Fatalf("expected ErrUsernameTaken, got %v", err)
		}
		invKeep, err := r.GetInviteCode(ctx, "INV-KEEP-ON-DUP")
		if err != nil {
			t.Fatalf("GetInviteCode INV-KEEP-ON-DUP: %v", err)
		}
		if invKeep.UsedCount != 0 {
			t.Fatalf("expected invite UsedCount=0 after username conflict rollback, got %d", invKeep.UsedCount)
		}

		// 4. Register second device B, rotate token, rename, revoke, filter ListActiveDevices, and reactivate via re-login.
		devB, err := r.UpsertDeviceSession(ctx, repo.UpsertDeviceParams{
			UserID:           alice.ID,
			DeviceID:         "dev-b",
			DeviceName:       "Alice MacBook Air",
			Platform:         "darwin",
			RefreshTokenHash: "rt-b-1",
			RefreshExpiresAt: nowMs + 90*86_400_000,
			LastIP:           "10.0.0.2",
			NowMs:            nowMs + 1000,
		})
		if err != nil {
			t.Fatalf("UpsertDeviceSession dev-b: %v", err)
		}
		if devB.DeviceID != "dev-b" || devB.RevokedAt != nil {
			t.Fatalf("unexpected dev-b: %+v", devB)
		}

		// Rotate refresh token on dev-b; old hash must immediately become invalid.
		rotatedB, err := r.RotateRefreshToken(ctx, repo.RotateRefreshParams{
			UserID:       alice.ID,
			DeviceID:     "dev-b",
			OldTokenHash: "rt-b-1",
			NewTokenHash: "rt-b-2",
			NewExpiresAt: nowMs + 180*86_400_000,
			LastIP:       "10.0.0.3",
			NowMs:        nowMs + 2000,
		})
		if err != nil {
			t.Fatalf("RotateRefreshToken dev-b: %v", err)
		}
		if rotatedB.RefreshTokenHash != "rt-b-2" || rotatedB.LastSeenAt != nowMs+2000 {
			t.Fatalf("unexpected rotated dev-b: %+v", rotatedB)
		}
		if _, err := r.RotateRefreshToken(ctx, repo.RotateRefreshParams{
			UserID:       alice.ID,
			DeviceID:     "dev-b",
			OldTokenHash: "rt-b-1",
			NewTokenHash: "rt-b-3",
			NewExpiresAt: nowMs + 180*86_400_000,
			NowMs:        nowMs + 2001,
		}); !errors.Is(err, repo.ErrInvalidRefreshToken) {
			t.Fatalf("expected ErrInvalidRefreshToken when reusing rotated token, got %v", err)
		}

		if err := r.RenameDevice(ctx, alice.ID, "dev-b", "Alice Studio", nowMs+2500); err != nil {
			t.Fatalf("RenameDevice: %v", err)
		}
		activeDevs, err := r.ListActiveDevices(ctx, alice.ID)
		if err != nil {
			t.Fatalf("ListActiveDevices: %v", err)
		}
		if len(activeDevs) != 2 || activeDevs[0].DeviceID != "dev-b" || activeDevs[0].DeviceName != "Alice Studio" {
			t.Fatalf("unexpected active devices before revoke: %+v", activeDevs)
		}

		// Kick / revoke dev-b.
		if err := r.RevokeDevice(ctx, alice.ID, "dev-b", nowMs+3000); err != nil {
			t.Fatalf("RevokeDevice dev-b: %v", err)
		}
		statusB, err := r.GetDeviceAuthStatus(ctx, alice.ID, "dev-b")
		if err != nil {
			t.Fatalf("GetDeviceAuthStatus dev-b: %v", err)
		}
		if !statusB.DeviceRevoked || statusB.IsActive() {
			t.Fatalf("expected dev-b revoked status, got %+v", statusB)
		}
		if _, err := r.RotateRefreshToken(ctx, repo.RotateRefreshParams{
			UserID:       alice.ID,
			DeviceID:     "dev-b",
			OldTokenHash: "rt-b-2",
			NewTokenHash: "rt-b-4",
			NewExpiresAt: nowMs + 200*86_400_000,
			NowMs:        nowMs + 3100,
		}); !errors.Is(err, repo.ErrDeviceRevoked) {
			t.Fatalf("expected ErrDeviceRevoked on kicked device refresh, got %v", err)
		}

		// ListActiveDevices must strictly filter revoked_at IS NULL.
		activeAfterRevoke, err := r.ListActiveDevices(ctx, alice.ID)
		if err != nil {
			t.Fatalf("ListActiveDevices after revoke: %v", err)
		}
		if len(activeAfterRevoke) != 1 || activeAfterRevoke[0].DeviceID != "dev-a" {
			t.Fatalf("expected only dev-a active after revoking dev-b, got %+v", activeAfterRevoke)
		}

		// Re-login with password on kicked dev-b must clear revoked_at and reactivate it.
		reactivatedB, err := r.UpsertDeviceSession(ctx, repo.UpsertDeviceParams{
			UserID:           alice.ID,
			DeviceID:         "dev-b",
			DeviceName:       "Alice Studio Reconnected",
			Platform:         "darwin",
			RefreshTokenHash: "rt-b-relogin",
			RefreshExpiresAt: nowMs + 250*86_400_000,
			LastIP:           "10.0.0.9",
			NowMs:            nowMs + 4000,
		})
		if err != nil {
			t.Fatalf("re-login UpsertDeviceSession dev-b: %v", err)
		}
		if reactivatedB.RevokedAt != nil {
			t.Fatalf("expected RevokedAt cleared to nil after re-login, got %v", reactivatedB.RevokedAt)
		}
		statusBAfter, err := r.GetDeviceAuthStatus(ctx, alice.ID, "dev-b")
		if err != nil {
			t.Fatalf("GetDeviceAuthStatus after re-login: %v", err)
		}
		if !statusBAfter.IsActive() {
			t.Fatalf("expected dev-b active after re-login, got %+v", statusBAfter)
		}
		activeAfterRelogin, err := r.ListActiveDevices(ctx, alice.ID)
		if err != nil {
			t.Fatalf("ListActiveDevices after re-login: %v", err)
		}
		if len(activeAfterRelogin) != 2 {
			t.Fatalf("expected 2 active devices after re-login, got %+v", activeAfterRelogin)
		}

		// Admin SetUserDisabled and SetUserQuota checks.
		disabledUser, err := r.SetUserDisabled(ctx, alice.ID, true, nowMs+5000)
		if err != nil || !disabledUser.IsDisabled {
			t.Fatalf("SetUserDisabled(true) failed: user=%+v err=%v", disabledUser, err)
		}
		disabledStatus, err := r.GetDeviceAuthStatus(ctx, alice.ID, "dev-a")
		if err != nil || !disabledStatus.UserDisabled || disabledStatus.IsActive() {
			t.Fatalf("expected UserDisabled status, got %+v err=%v", disabledStatus, err)
		}
		if _, err := r.SetUserDisabled(ctx, alice.ID, false, nowMs+5100); err != nil {
			t.Fatalf("SetUserDisabled(false): %v", err)
		}
		updatedQuotaUser, err := r.SetUserQuota(ctx, alice.ID, 200*1024*1024, nowMs+5200)
		if err != nil || updatedQuotaUser.QuotaBytes != 200*1024*1024 {
			t.Fatalf("SetUserQuota failed: user=%+v err=%v", updatedQuotaUser, err)
		}
	})

	t.Run("ConcurrentPushEntities_GaplessSeq_And_InlineLWWConflicts", func(t *testing.T) {
		ctx := context.Background()
		r := newRepo(t)
		nowMs := int64(1_700_000_100_000)

		user, err := r.CreateUser(ctx, repo.CreateUserParams{
			ID:           uuid.NewString(),
			Username:     "push-user",
			PasswordHash: "hash",
			QuotaBytes:   100 * 1024 * 1024,
			NowMs:        nowMs,
		})
		if err != nil {
			t.Fatalf("CreateUser: %v", err)
		}
		initTestVault(t, ctx, r, user.ID, nowMs)

		const goroutines = 10
		const perGoroutine = 15
		const totalItems = goroutines * perGoroutine

		var wg sync.WaitGroup
		wg.Add(goroutines)
		errCh := make(chan error, goroutines)

		for g := 0; g < goroutines; g++ {
			g := g
			go func() {
				defer wg.Done()
				items := make([]syncproto.PushEntityItem, 0, perGoroutine)
				for i := 0; i < perGoroutine; i++ {
					items = append(items, syncproto.PushEntityItem{
						EntityType:      syncproto.EntityTypeClipItem,
						EntityID:        fmt.Sprintf("item-g%02d-i%02d", g, i),
						Ciphertext:      []byte(fmt.Sprintf("cipher-%d-%d", g, i)),
						ClientUpdatedAt: nowMs + int64(i),
					})
				}
				res, err := r.PushEntities(ctx, user.ID, fmt.Sprintf("dev-%02d", g), 1, items)
				if err != nil {
					errCh <- err
					return
				}
				if len(res.Conflicts) != 0 || res.MaxSeq <= 0 {
					errCh <- fmt.Errorf("unexpected push result: %+v", res)
				}
			}()
		}
		wg.Wait()
		close(errCh)
		for err := range errCh {
			t.Fatalf("concurrent PushEntities error: %v", err)
		}

		// Pull all 150 entities across pages and verify server_seq is strictly contiguous without holes.
		var all []syncproto.SyncEntity
		afterSeq := int64(0)
		for {
			page, err := r.PullChanges(ctx, user.ID, 1, afterSeq, 40, syncproto.PullOptions{})
			if err != nil {
				t.Fatalf("PullChanges page: %v", err)
			}
			all = append(all, page.Items...)
			afterSeq = page.NextSeq
			if !page.HasMore {
				break
			}
		}
		if len(all) != totalItems {
			t.Fatalf("expected %d entities, got %d", totalItems, len(all))
		}
		firstSeq := all[0].ServerSeq
		if firstSeq <= 0 {
			t.Fatalf("expected positive first server_seq, got %d", firstSeq)
		}
		for idx, ent := range all {
			expectedSeq := firstSeq + int64(idx)
			if ent.ServerSeq != expectedSeq {
				t.Fatalf("seq hole or disorder at idx=%d: expected %d, got %d", idx, expectedSeq, ent.ServerSeq)
			}
		}

		// Missing blob push must fail with ErrMissingBlob and NOT create a hole in server_seq!
		missingID := makeBlobID("missing-blob")
		_, err = r.PushEntities(ctx, user.ID, "dev-01", 1, []syncproto.PushEntityItem{
			{
				EntityType:      syncproto.EntityTypeClipItem,
				EntityID:        "item-with-missing-blob",
				Ciphertext:      []byte("cipher"),
				BlobIDs:         []string{missingID},
				ClientUpdatedAt: nowMs + 500,
			},
		})
		if !errors.Is(err, repo.ErrMissingBlob) {
			t.Fatalf("expected ErrMissingBlob, got %v", err)
		}
		var mErr *repo.MissingBlobsError
		if !errors.As(err, &mErr) || len(mErr.MissingBlobIDs) != 1 || mErr.MissingBlobIDs[0] != missingID {
			t.Fatalf("expected MissingBlobsError[%s], got %v", missingID, err)
		}

		// LWW conflict check: seed a winning version on dev-m at ts=5000, then push stale and tie-breaking items.
		seedRes, err := r.PushEntities(ctx, user.ID, "dev-m", 1, []syncproto.PushEntityItem{
			{
				EntityType:      syncproto.EntityTypeClipItem,
				EntityID:        "lww-target",
				Ciphertext:      []byte("winner-v1"),
				ClientUpdatedAt: 5000,
			},
		})
		if err != nil {
			t.Fatalf("seed LWW target: %v", err)
		}
		expectedAfterFailedPush := all[len(all)-1].ServerSeq + 1
		if seedRes.MaxSeq != expectedAfterFailedPush {
			t.Fatalf("failed missing-blob push leaked sequence: expected %d, got %d", expectedAfterFailedPush, seedRes.MaxSeq)
		}

		// Lower ClientUpdatedAt (4999 < 5000) and equal ClientUpdatedAt with lower device ("dev-a" < "dev-m") must both lose.
		loseRes, err := r.PushEntities(ctx, user.ID, "dev-a", 1, []syncproto.PushEntityItem{
			{
				EntityType:      syncproto.EntityTypeClipItem,
				EntityID:        "lww-target",
				Ciphertext:      []byte("stale-ts"),
				ClientUpdatedAt: 4999,
			},
			{
				EntityType:      syncproto.EntityTypeClipItem,
				EntityID:        "lww-target",
				Ciphertext:      []byte("tie-lose-dev"),
				ClientUpdatedAt: 5000,
			},
		})
		if err != nil {
			t.Fatalf("PushEntities losing LWW: %v", err)
		}
		if loseRes.MaxSeq != 0 {
			t.Fatalf("expected MaxSeq=0 when all items lose LWW, got %d", loseRes.MaxSeq)
		}
		if len(loseRes.Conflicts) != 2 {
			t.Fatalf("expected 2 inline conflicts, got %d", len(loseRes.Conflicts))
		}
		if !bytes.Equal(loseRes.Conflicts[0].Ciphertext, []byte("winner-v1")) || loseRes.Conflicts[0].OriginDeviceID != "dev-m" {
			t.Fatalf("unexpected conflict entity: %+v", loseRes.Conflicts[0])
		}

		// Equal ClientUpdatedAt with higher device ("dev-z" > "dev-m") must win.
		winTieRes, err := r.PushEntities(ctx, user.ID, "dev-z", 1, []syncproto.PushEntityItem{
			{
				EntityType:      syncproto.EntityTypeClipItem,
				EntityID:        "lww-target",
				Ciphertext:      []byte("winner-v2-tie"),
				ClientUpdatedAt: 5000,
			},
		})
		if err != nil {
			t.Fatalf("PushEntities tie-break win: %v", err)
		}
		if len(winTieRes.Conflicts) != 0 || winTieRes.MaxSeq != seedRes.MaxSeq+1 {
			t.Fatalf("expected tie-break win with seq=%d, got %+v", seedRes.MaxSeq+1, winTieRes)
		}
	})

	t.Run("PullChanges_SelfEchoSuppression_VaultEpoch_And_ResetRequired", func(t *testing.T) {
		ctx := context.Background()
		r := newRepo(t)
		nowMs := int64(1_700_000_200_000)

		user, err := r.CreateUser(ctx, repo.CreateUserParams{
			ID:           uuid.NewString(),
			Username:     "pull-user",
			PasswordHash: "hash",
			QuotaBytes:   50 * 1024 * 1024,
			NowMs:        nowMs,
		})
		if err != nil {
			t.Fatalf("CreateUser: %v", err)
		}

		// Uninitialized vault must reject PullChanges with ErrVaultEpochMismatch.
		if _, err := r.PullChanges(ctx, user.ID, 1, 0, 100, syncproto.PullOptions{}); !errors.Is(err, repo.ErrVaultEpochMismatch) {
			t.Fatalf("expected ErrVaultEpochMismatch before vault init, got %v", err)
		}

		initTestVault(t, ctx, r, user.ID, nowMs)

		// Wrong vaultEpoch must return ErrVaultEpochMismatch.
		if _, err := r.PullChanges(ctx, user.ID, 2, 0, 100, syncproto.PullOptions{}); !errors.Is(err, repo.ErrVaultEpochMismatch) {
			t.Fatalf("expected ErrVaultEpochMismatch for wrong epoch, got %v", err)
		}

		// Initial push from dev-b (seq 1..2), then self-pushes from dev-a (seq 3..5).
		resB, err := r.PushEntities(ctx, user.ID, "dev-b", 1, []syncproto.PushEntityItem{
			{EntityType: syncproto.EntityTypeClipItem, EntityID: "b-1", Ciphertext: []byte("cb1"), ClientUpdatedAt: 100},
			{EntityType: syncproto.EntityTypeClipItem, EntityID: "b-2", Ciphertext: []byte("cb2"), ClientUpdatedAt: 101},
		})
		if err != nil {
			t.Fatalf("PushEntities dev-b: %v", err)
		}

		// Initial full pull (after_seq = 0) for dev-a pulls up to resB.MaxSeq.
		pullInit, err := r.PullChanges(ctx, user.ID, 1, 0, 100, syncproto.PullOptions{ExcludeDeviceID: "dev-a"})
		if err != nil {
			t.Fatalf("initial PullChanges: %v", err)
		}
		if len(pullInit.Items) != 2 || pullInit.NextSeq != resB.MaxSeq || pullInit.HasMore {
			t.Fatalf("unexpected initial pull: %+v", pullInit)
		}

		// Now dev-a pushes 3 items of its own -> high_seq advances to resA.MaxSeq.
		resA, err := r.PushEntities(ctx, user.ID, "dev-a", 1, []syncproto.PushEntityItem{
			{EntityType: syncproto.EntityTypeClipItem, EntityID: "a-1", Ciphertext: []byte("ca1"), ClientUpdatedAt: 200},
			{EntityType: syncproto.EntityTypeClipItem, EntityID: "a-2", Ciphertext: []byte("ca2"), ClientUpdatedAt: 201},
			{EntityType: syncproto.EntityTypeClipItem, EntityID: "a-3", Ciphertext: []byte("ca3"), ClientUpdatedAt: 202},
		})
		if err != nil {
			t.Fatalf("PushEntities dev-a: %v", err)
		}

		// Incremental pull from dev-a (after_seq = resB.MaxSeq, excludeDeviceID = "dev-a"):
		// Must return 0 items AND still advance NextSeq to snapshot high_seq (resA.MaxSeq)!
		pullNoEcho, err := r.PullChanges(ctx, user.ID, 1, resB.MaxSeq, 100, syncproto.PullOptions{ExcludeDeviceID: "dev-a"})
		if err != nil {
			t.Fatalf("incremental PullChanges no-echo: %v", err)
		}
		if len(pullNoEcho.Items) != 0 {
			t.Fatalf("expected 0 self-echo items, got %d", len(pullNoEcho.Items))
		}
		if pullNoEcho.HasMore {
			t.Fatalf("expected HasMore=false, got true")
		}
		if pullNoEcho.NextSeq != resA.MaxSeq {
			t.Fatalf("expected NextSeq to advance to high_seq %d, got %d", resA.MaxSeq, pullNoEcho.NextSeq)
		}

		// Meanwhile full snapshot pull (after_seq = 0) MUST include all 5 items even if excludeDeviceID is passed.
		pullSnapshot, err := r.PullChanges(ctx, user.ID, 1, 0, 100, syncproto.PullOptions{ExcludeDeviceID: "dev-a"})
		if err != nil {
			t.Fatalf("full snapshot PullChanges: %v", err)
		}
		if len(pullSnapshot.Items) != 5 || pullSnapshot.NextSeq != resA.MaxSeq {
			t.Fatalf("expected 5 items on after_seq=0 full snapshot, got %+v", pullSnapshot)
		}

		// Push an expired tombstone and run GC to advance min_retained_seq, then verify after_seq < min_retained_seq triggers ResetRequired.
		expiredDelAt := nowMs - int64(90*24*time.Hour/time.Millisecond)
		resTomb, err := r.PushEntities(ctx, user.ID, "dev-b", 1, []syncproto.PushEntityItem{
			{
				EntityType:      syncproto.EntityTypeClipItem,
				EntityID:        "old-tomb",
				ClientUpdatedAt: expiredDelAt,
				DeletedAt:       &expiredDelAt,
			},
		})
		if err != nil {
			t.Fatalf("push old tombstone: %v", err)
		}
		gcRes, err := r.RunGarbageCollection(ctx, repo.GCParams{
			NowMs:                  nowMs,
			TombstoneRetentionDays: 60,
		})
		if err != nil {
			t.Fatalf("RunGarbageCollection: %v", err)
		}
		if gcRes.MinRetainedSeq < resTomb.MaxSeq {
			t.Fatalf("expected MinRetainedSeq >= %d, got %d", resTomb.MaxSeq, gcRes.MinRetainedSeq)
		}

		stalePull, err := r.PullChanges(ctx, user.ID, 1, resB.MaxSeq, 100, syncproto.PullOptions{ExcludeDeviceID: "dev-a"})
		if err != nil {
			t.Fatalf("stale PullChanges: %v", err)
		}
		if !stalePull.ResetRequired || stalePull.MinRetainedSeq < resTomb.MaxSeq {
			t.Fatalf("expected ResetRequired=true with MinRetainedSeq>=%d, got %+v", resTomb.MaxSeq, stalePull)
		}
	})

	t.Run("PhrasePreconditionAndSnapshotAcrossRetentionFloor", func(t *testing.T) {
		ctx := t.Context()
		r := newRepo(t)
		now := time.Now().UnixMilli()
		u, err := r.CreateUser(ctx, repo.CreateUserParams{ID: uuid.NewString(), Username: "phrases", PasswordHash: "hash", QuotaBytes: 1 << 20, NowMs: now})
		if err != nil {
			t.Fatal(err)
		}
		initTestVault(t, ctx, r, u.ID, now)
		first := syncproto.PushEntityItem{EntityType: syncproto.EntityTypePhraseSlot, EntityID: "default:1", ClientUpdatedAt: 1, Ciphertext: []byte("A")}
		group := syncproto.PushEntityItem{EntityType: syncproto.EntityTypePhraseGroup, EntityID: "default", ClientUpdatedAt: 1, Ciphertext: []byte("g")}
		if _, err := r.PushEntities(ctx, u.ID, "A", 1, []syncproto.PushEntityItem{first, group}); err != nil {
			t.Fatal(err)
		}
		unseen := int64(0)
		second := first
		second.ClientUpdatedAt, second.Ciphertext, second.PhraseObservedSeq = 2, []byte("B"), &unseen
		denied, err := r.PushEntities(ctx, u.ID, "B", 1, []syncproto.PushEntityItem{second})
		if err != nil || denied.MaxSeq != 0 || len(denied.Conflicts) != 1 || string(denied.Conflicts[0].Ciphertext) != "A" {
			t.Fatalf("unseen A was overwritten: %+v %v", denied, err)
		}
		second.PhraseObservedSeq = &denied.Conflicts[0].ServerSeq
		replaced, err := r.PushEntities(ctx, u.ID, "B", 1, []syncproto.PushEntityItem{second})
		if err != nil || replaced.MaxSeq == 0 || len(replaced.Conflicts) != 0 {
			t.Fatalf("retry: %+v %v", replaced, err)
		}

		old := int64(1)
		if _, err := r.PushEntities(ctx, u.ID, "A", 1, []syncproto.PushEntityItem{
			{EntityType: syncproto.EntityTypeClipItem, EntityID: "clip", ClientUpdatedAt: 3, Ciphertext: []byte("clip")},
			{EntityType: syncproto.EntityTypeClipItem, EntityID: "deleted", DeletedAt: &old, ClientUpdatedAt: old},
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := r.RunGarbageCollection(ctx, repo.GCParams{NowMs: now, TombstoneRetentionDays: 1}); err != nil {
			t.Fatal(err)
		}
		opts := syncproto.PullOptions{Snapshot: syncproto.SnapshotPhrases}
		page, err := r.PullChanges(ctx, u.ID, 1, 0, 1, opts)
		if err != nil || !page.HasMore || len(page.Items) != 1 || page.Items[0].EntityID != "default" {
			t.Fatalf("snapshot first page: %+v %v", page, err)
		}
		page, err = r.PullChanges(ctx, u.ID, 1, page.NextSeq, 1, opts)
		if err != nil || page.ResetRequired || page.HasMore || len(page.Items) != 1 || string(page.Items[0].Ciphertext) != "B" {
			t.Fatalf("snapshot second page: %+v %v", page, err)
		}
	})

	t.Run("QuotaLock_BlobLifecycle_VaultReset_And_GarbageCollection", func(t *testing.T) {
		ctx := context.Background()
		r := newRepo(t)
		nowMs := int64(1_700_000_300_000)

		// User quota = 1000 bytes.
		user, err := r.CreateUser(ctx, repo.CreateUserParams{
			ID:           uuid.NewString(),
			Username:     "blob-user",
			PasswordHash: "hash",
			QuotaBytes:   1000,
			NowMs:        nowMs,
		})
		if err != nil {
			t.Fatalf("CreateUser: %v", err)
		}
		initTestVault(t, ctx, r, user.ID, nowMs)

		b1 := makeBlobID("blob-1")
		b2 := makeBlobID("blob-2")
		b3 := makeBlobID("blob-3")
		bStalePending := makeBlobID("blob-stale-pending")

		// 1. Prepare b1 (400B) and b2 (300B) -> total 700B <= 1000B.
		prep1, err := r.PrepareBlobUploads(ctx, user.ID, 1, []syncproto.PresignUploadItem{
			{BlobID: b1, Kind: syncproto.BlobKindBlob, CipherBytes: 400},
			{BlobID: b2, Kind: syncproto.BlobKindThumb, CipherBytes: 300},
		}, nowMs)
		if err != nil {
			t.Fatalf("PrepareBlobUploads initial: %v", err)
		}
		if len(prep1.Items) != 2 || prep1.Items[0].Exists || prep1.Items[1].Exists {
			t.Fatalf("unexpected prep1 items: %+v", prep1.Items)
		}
		s3KeyB1 := prep1.Items[0].S3Key
		s3KeyB2 := prep1.Items[1].S3Key
		if !strings.HasPrefix(s3KeyB1, fmt.Sprintf("u/%s/e1/blob/%s/%s_", user.ID, b1[:2], b1)) {
			t.Fatalf("unexpected S3 key format for b1: %q", s3KeyB1)
		}

		// 2. Unexpired pending with identical parameters must reuse S3Key.
		prepReuse, err := r.PrepareBlobUploads(ctx, user.ID, 1, []syncproto.PresignUploadItem{
			{BlobID: b1, Kind: syncproto.BlobKindBlob, CipherBytes: 400},
		}, nowMs+5_000)
		if err != nil {
			t.Fatalf("PrepareBlobUploads reuse: %v", err)
		}
		if prepReuse.Items[0].S3Key != s3KeyB1 || len(prepReuse.ReplacedS3Keys) != 0 {
			t.Fatalf("expected unexpired same-param pending to reuse S3Key %q, got %+v", s3KeyB1, prepReuse)
		}

		// 3. Pending with changed CipherBytes replaces S3Key and reports old key in ReplacedS3Keys.
		prepReplace, err := r.PrepareBlobUploads(ctx, user.ID, 1, []syncproto.PresignUploadItem{
			{BlobID: b2, Kind: syncproto.BlobKindThumb, CipherBytes: 350},
		}, nowMs+6_000)
		if err != nil {
			t.Fatalf("PrepareBlobUploads replace: %v", err)
		}
		if prepReplace.Items[0].S3Key == s3KeyB2 {
			t.Fatalf("expected new uploadUUID S3Key when CipherBytes changed, still got %q", s3KeyB2)
		}
		if len(prepReplace.ReplacedS3Keys) != 1 || prepReplace.ReplacedS3Keys[0] != s3KeyB2 {
			t.Fatalf("expected ReplacedS3Keys=[%q], got %v", s3KeyB2, prepReplace.ReplacedS3Keys)
		}
		s3KeyB2 = prepReplace.Items[0].S3Key

		// 4. Exceeding quota (active pending 400+350 = 750B, requesting b3 = 300B -> 1050B > 1000B) returns ErrQuotaExceeded.
		if _, err := r.PrepareBlobUploads(ctx, user.ID, 1, []syncproto.PresignUploadItem{
			{BlobID: b3, Kind: syncproto.BlobKindBlob, CipherBytes: 300},
		}, nowMs+7_000); !errors.Is(err, repo.ErrQuotaExceeded) {
			t.Fatalf("expected ErrQuotaExceeded, got %v", err)
		}

		// 5. ConfirmBlobUploads must be strictly idempotent on used_bytes.
		conf1, err := r.ConfirmBlobUploads(ctx, user.ID, 1, []string{b1, b2}, nowMs+10_000)
		if err != nil {
			t.Fatalf("ConfirmBlobUploads 1: %v", err)
		}
		if conf1.UsedBytes != 750 || conf1.QuotaBytes != 1000 {
			t.Fatalf("expected UsedBytes=750 QuotaBytes=1000, got %+v", conf1)
		}
		conf2, err := r.ConfirmBlobUploads(ctx, user.ID, 1, []string{b1, b2}, nowMs+11_000)
		if err != nil {
			t.Fatalf("ConfirmBlobUploads 2 (idempotent): %v", err)
		}
		if conf2.UsedBytes != 750 {
			t.Fatalf("expected idempotent UsedBytes=750 on repeat confirm, got %d", conf2.UsedBytes)
		}

		// Verify GetDownloadBlobs returns both ready S3 keys.
		dlMap, err := r.GetDownloadBlobs(ctx, user.ID, 1, []string{b1, b2, b3})
		if err != nil {
			t.Fatalf("GetDownloadBlobs: %v", err)
		}
		if len(dlMap) != 2 || dlMap[b1] != s3KeyB1 || dlMap[b2] != s3KeyB2 {
			t.Fatalf("unexpected download blobs map: %+v", dlMap)
		}

		// 6. Reference ONLY b1 in an alive clip_item, plus create an alive collection, a soft-deleted clip_item,
		// and an orphan collection_item pointing to the soft-deleted clip_item!
		delTs := nowMs + 12_000
		pushRes, err := r.PushEntities(ctx, user.ID, "dev-1", 1, []syncproto.PushEntityItem{
			{
				EntityType:      syncproto.EntityTypeClipItem,
				EntityID:        "alive-item-with-b1",
				Ciphertext:      []byte("enc-alive"),
				BlobIDs:         []string{b1},
				ClientUpdatedAt: nowMs + 12_000,
			},
			{
				EntityType:      syncproto.EntityTypeCollection,
				EntityID:        "col-1",
				Ciphertext:      []byte("enc-col"),
				ClientUpdatedAt: nowMs + 12_000,
			},
			{
				EntityType:      syncproto.EntityTypeClipItem,
				EntityID:        "deleted-item",
				ClientUpdatedAt: delTs,
				DeletedAt:       &delTs,
			},
			{
				EntityType:      syncproto.EntityTypeCollectionItem,
				EntityID:        syncproto.MakeCollectionItemEntityID("col-1", "deleted-item"),
				Ciphertext:      []byte("enc-orphan-link"),
				ClientUpdatedAt: nowMs + 12_001,
			},
		})
		if err != nil {
			t.Fatalf("PushEntities with blob & orphan link: %v", err)
		}

		// Also create b3 (100B ready, unreferenced) and bStalePending (100B pending).
		prepExtra, err := r.PrepareBlobUploads(ctx, user.ID, 1, []syncproto.PresignUploadItem{
			{BlobID: b3, Kind: syncproto.BlobKindBlob, CipherBytes: 100},
			{BlobID: bStalePending, Kind: syncproto.BlobKindBlob, CipherBytes: 100},
		}, nowMs+20_000)
		if err != nil {
			t.Fatalf("PrepareBlobUploads extra: %v", err)
		}
		s3KeyB3 := prepExtra.Items[0].S3Key
		s3KeyStalePending := prepExtra.Items[1].S3Key

		if _, err := r.ConfirmBlobUploads(ctx, user.ID, 1, []string{b3}, nowMs+21_000); err != nil {
			t.Fatalf("ConfirmBlobUploads b3: %v", err)
		}
		// Now UsedBytes = 400 (b1, referenced) + 350 (b2, unreferenced) + 100 (b3, unreferenced) = 850.

		// Advance clock by 25 hours, EXCEPT refresh b3 via PrepareBlobUploads at +24.5h so b3's updated_at is fresh!
		refreshTime := nowMs + int64((24*time.Hour+30*time.Minute)/time.Millisecond)
		prepHitReady, err := r.PrepareBlobUploads(ctx, user.ID, 1, []syncproto.PresignUploadItem{
			{BlobID: b3, Kind: syncproto.BlobKindBlob, CipherBytes: 100},
		}, refreshTime)
		if err != nil {
			t.Fatalf("PrepareBlobUploads hit ready b3: %v", err)
		}
		if !prepHitReady.Items[0].Exists {
			t.Fatalf("expected Exists=true when PrepareBlobUploads hits ready blob b3, got %+v", prepHitReady.Items[0])
		}

		// Run GC at +25 hours:
		// - b1 (400B, old but referenced by alive-item-with-b1) -> KEPT
		// - b2 (350B, >24h unreferenced ready) -> RECLAIMED (350B refunded -> UsedBytes becomes 500!)
		// - b3 (100B, unreferenced ready, but updated_at refreshed 30m ago) -> KEPT
		// - bStalePending (>2h pending) -> CLEANED
		// - col-1:deleted-item (orphan collection_item) -> CLEANED & advances min_retained_seq to pushRes.MaxSeq!
		gcNow := nowMs + int64(25*time.Hour/time.Millisecond)
		gcRes, err := r.RunGarbageCollection(ctx, repo.GCParams{
			NowMs:                  gcNow,
			PendingTimeout:         2 * time.Hour,
			OrphanBlobGracePeriod:  24 * time.Hour,
			TombstoneRetentionDays: 60,
		})
		if err != nil {
			t.Fatalf("RunGarbageCollection at +25h: %v", err)
		}
		if gcRes.OrphanBlobCount != 1 || gcRes.ReclaimedBytes != 350 {
			t.Fatalf("expected 1 orphan blob (350B) reclaimed, got %+v", gcRes)
		}
		if gcRes.ExpiredPendingCount != 1 {
			t.Fatalf("expected 1 expired pending cleaned, got %+v", gcRes)
		}
		if gcRes.OrphanLinkCount != 1 {
			t.Fatalf("expected 1 orphan collection_item cleaned, got %+v", gcRes)
		}
		if gcRes.MinRetainedSeq < pushRes.MaxSeq {
			t.Fatalf("expected MinRetainedSeq >= %d after orphan link cleanup, got %d", pushRes.MaxSeq, gcRes.MinRetainedSeq)
		}

		expectedDeletedKeys := []string{s3KeyB2, s3KeyStalePending}
		sort.Strings(expectedDeletedKeys)
		gotDeletedKeys := append([]string(nil), gcRes.DeletedS3Keys...)
		sort.Strings(gotDeletedKeys)
		if len(gotDeletedKeys) != 2 || gotDeletedKeys[0] != expectedDeletedKeys[0] || gotDeletedKeys[1] != expectedDeletedKeys[1] {
			t.Fatalf("expected DeletedS3Keys=%v, got %v", expectedDeletedKeys, gotDeletedKeys)
		}

		afterGCUser, err := r.GetUserByID(ctx, user.ID)
		if err != nil {
			t.Fatalf("GetUserByID after GC: %v", err)
		}
		if afterGCUser.UsedBytes != 500 {
			t.Fatalf("expected UsedBytes=500 (400 b1 + 100 refreshed b3) after GC refund, got %d", afterGCUser.UsedBytes)
		}

		dlAfterGC, err := r.GetDownloadBlobs(ctx, user.ID, 1, []string{b1, b2, b3})
		if err != nil {
			t.Fatalf("GetDownloadBlobs after GC: %v", err)
		}
		if len(dlAfterGC) != 2 || dlAfterGC[b1] != s3KeyB1 || dlAfterGC[b3] != s3KeyB3 {
			t.Fatalf("expected b1 and refreshed b3 to remain downloadable after GC, got %+v", dlAfterGC)
		}

		// Verify orphan collection_item is gone on full snapshot pull while alive-item-with-b1, col-1, and deleted-item remain.
		snap, err := r.PullChanges(ctx, user.ID, 1, 0, 100, syncproto.PullOptions{})
		if err != nil {
			t.Fatalf("PullChanges after GC: %v", err)
		}
		if len(snap.Items) != 3 {
			t.Fatalf("expected 3 entities remaining after orphan collection_item GC, got %d: %+v", len(snap.Items), snap.Items)
		}

		// 7. ResetVault increments epoch to 2, clears entities & blobs, resets UsedBytes to 0, and returns remaining S3 keys.
		resetRes, err := r.ResetVault(ctx, user.ID, syncproto.ResetVaultRequest{
			ExpectedEpoch:   1,
			VaultSalt:       bytes.Repeat([]byte{0xCC}, 32),
			KDFTime:         3,
			KDFMemoryKB:     65536,
			KDFThreads:      4,
			WrappedVaultKey: bytes.Repeat([]byte{0xDD}, 73),
		}, gcNow+1000)
		if err != nil {
			t.Fatalf("ResetVault: %v", err)
		}
		if resetRes.Vault.VaultEpoch != 2 || len(resetRes.DeletedS3Keys) != 2 {
			t.Fatalf("unexpected ResetVault result: %+v", resetRes)
		}
		afterResetUser, err := r.GetUserByID(ctx, user.ID)
		if err != nil || afterResetUser.UsedBytes != 0 {
			t.Fatalf("expected UsedBytes=0 after ResetVault, got user=%+v err=%v", afterResetUser, err)
		}
		snapEpoch2, err := r.PullChanges(ctx, user.ID, 2, 0, 100, syncproto.PullOptions{})
		if err != nil {
			t.Fatalf("PullChanges epoch 2: %v", err)
		}
		if len(snapEpoch2.Items) != 0 {
			t.Fatalf("expected 0 entities after ResetVault, got %d", len(snapEpoch2.Items))
		}
	})

	t.Run("DeepCopyIsolation_ExpiredPendingQuotaRelease_And_MixedRaceStress", func(t *testing.T) {
		ctx := context.Background()
		r := newRepo(t)
		nowMs := int64(1_700_000_500_000)

		user, err := r.CreateUser(ctx, repo.CreateUserParams{
			ID:           uuid.NewString(),
			Username:     "stress-user",
			PasswordHash: "hash",
			QuotaBytes:   1000,
			NowMs:        nowMs,
		})
		if err != nil {
			t.Fatalf("CreateUser: %v", err)
		}
		meta := initTestVault(t, ctx, r, user.ID, nowMs)
		// Mutate returned VaultMetadata byte slices; stored vault must remain intact.
		meta.VaultSalt[0] = 0x00
		meta.WrappedVaultKey[0] = 0x00
		reReadVault, err := r.GetVault(ctx, user.ID)
		if err != nil || reReadVault.VaultSalt[0] != 0xAA || reReadVault.WrappedVaultKey[0] != 0xBB {
			t.Fatalf("vault byte slice aliased internal state: %+v err=%v", reReadVault, err)
		}

		// Expired pending (>15m) must NOT block quota and must rotate S3Key on retry.
		bExp := makeBlobID("expired-pending")
		bOther := makeBlobID("other-pending")
		prepExp, err := r.PrepareBlobUploads(ctx, user.ID, 1, []syncproto.PresignUploadItem{
			{BlobID: bExp, Kind: syncproto.BlobKindBlob, CipherBytes: 800},
		}, nowMs)
		if err != nil {
			t.Fatalf("PrepareBlobUploads bExp: %v", err)
		}
		oldKey := prepExp.Items[0].S3Key

		// 16 minutes later, bExp's 800B reservation has expired, so a 600B upload must succeed!
		later16m := nowMs + 16*60*1000
		prepOther, err := r.PrepareBlobUploads(ctx, user.ID, 1, []syncproto.PresignUploadItem{
			{BlobID: bOther, Kind: syncproto.BlobKindBlob, CipherBytes: 600},
		}, later16m)
		if err != nil {
			t.Fatalf("expected expired pending (>15m) not to block quota, got %v", err)
		}
		blobsList, err := r.GetBlobsByIDs(ctx, user.ID, 1, []string{bOther})
		if err != nil || len(blobsList) != 1 || blobsList[0].S3Key != prepOther.Items[0].S3Key {
			t.Fatalf("GetBlobsByIDs unexpected: %+v err=%v", blobsList, err)
		}
		if err := r.DeletePendingBlob(ctx, user.ID, bOther, prepOther.Items[0].S3Key); err != nil {
			t.Fatalf("DeletePendingBlob: %v", err)
		}

		// Re-preparing expired bExp with identical params after >15m must generate a fresh S3Key and list oldKey in ReplacedS3Keys.
		prepExpRetry, err := r.PrepareBlobUploads(ctx, user.ID, 1, []syncproto.PresignUploadItem{
			{BlobID: bExp, Kind: syncproto.BlobKindBlob, CipherBytes: 800},
		}, later16m+1000)
		if err != nil {
			t.Fatalf("PrepareBlobUploads expired retry: %v", err)
		}
		if prepExpRetry.Items[0].S3Key == oldKey || len(prepExpRetry.ReplacedS3Keys) != 1 || prepExpRetry.ReplacedS3Keys[0] != oldKey {
			t.Fatalf("expected expired pending retry to rotate S3Key from %q, got %+v", oldKey, prepExpRetry)
		}
		if _, err := r.ConfirmBlobUploads(ctx, user.ID, 1, []string{bExp}, later16m+2000); err != nil {
			t.Fatalf("ConfirmBlobUploads bExp: %v", err)
		}

		// Mutating input/output slices on PushEntities & PullChanges must not corrupt stored entity.
		inCipher := []byte("immutable-payload")
		inBlobs := []string{bExp}
		if _, err := r.PushEntities(ctx, user.ID, "dev-1", 1, []syncproto.PushEntityItem{
			{
				EntityType:      syncproto.EntityTypeClipItem,
				EntityID:        "iso-1",
				Ciphertext:      inCipher,
				BlobIDs:         inBlobs,
				ClientUpdatedAt: 1000,
			},
		}); err != nil {
			t.Fatalf("PushEntities iso-1: %v", err)
		}
		inCipher[0] = 'X'
		inBlobs[0] = "tampered"

		pulled1, err := r.PullChanges(ctx, user.ID, 1, 0, 10, syncproto.PullOptions{})
		if err != nil || len(pulled1.Items) != 1 {
			t.Fatalf("PullChanges iso-1: %+v err=%v", pulled1, err)
		}
		if string(pulled1.Items[0].Ciphertext) != "immutable-payload" || pulled1.Items[0].BlobIDs[0] != bExp {
			t.Fatalf("input mutation leaked into repo: %+v", pulled1.Items[0])
		}
		pulled1.Items[0].Ciphertext[0] = 'Z'
		pulled1.Items[0].BlobIDs[0] = "mutated-out"

		pulled2, err := r.PullChanges(ctx, user.ID, 1, 0, 10, syncproto.PullOptions{})
		if err != nil || string(pulled2.Items[0].Ciphertext) != "immutable-payload" || pulled2.Items[0].BlobIDs[0] != bExp {
			t.Fatalf("output mutation leaked into repo: %+v err=%v", pulled2, err)
		}

		// Concurrent mixed Push + Pull + GC stress test to verify deadlock-free & race-free execution.
		if _, err := r.SetUserQuota(ctx, user.ID, 10*1024*1024, later16m+3000); err != nil {
			t.Fatalf("SetUserQuota: %v", err)
		}
		var wg sync.WaitGroup
		errCh := make(chan error, 16)
		for w := 0; w < 4; w++ {
			w := w
			wg.Add(3)
			go func() {
				defer wg.Done()
				for i := 0; i < 20; i++ {
					_, err := r.PushEntities(ctx, user.ID, fmt.Sprintf("w-%d", w), 1, []syncproto.PushEntityItem{
						{
							EntityType:      syncproto.EntityTypeClipItem,
							EntityID:        fmt.Sprintf("stress-%d-%d", w, i),
							Ciphertext:      []byte("payload"),
							ClientUpdatedAt: int64(2000 + i),
						},
					})
					if err != nil {
						errCh <- err
						return
					}
				}
			}()
			go func() {
				defer wg.Done()
				var cur int64
				for i := 0; i < 20; i++ {
					res, err := r.PullChanges(ctx, user.ID, 1, cur, 15, syncproto.PullOptions{ExcludeDeviceID: "w-0"})
					if err != nil {
						errCh <- err
						return
					}
					if !res.ResetRequired {
						cur = res.NextSeq
					}
				}
			}()
			go func() {
				defer wg.Done()
				for i := 0; i < 5; i++ {
					if _, err := r.RunGarbageCollection(ctx, repo.GCParams{NowMs: later16m + int64(5000+i)}); err != nil {
						errCh <- err
						return
					}
				}
			}()
		}
		wg.Wait()
		close(errCh)
		for err := range errCh {
			t.Fatalf("mixed concurrent stress error: %v", err)
		}
	})

	t.Run("QuotaOverflowProtection_And_StrictBlobIDValidation", func(t *testing.T) {
		ctx := context.Background()
		r := newRepo(t)
		nowMs := int64(1_700_000_700_000)

		user, err := r.CreateUser(ctx, repo.CreateUserParams{
			ID:           uuid.NewString(),
			Username:     "overflow-guard-user",
			PasswordHash: "hash",
			QuotaBytes:   10_000,
			NowMs:        nowMs,
		})
		if err != nil {
			t.Fatalf("CreateUser: %v", err)
		}
		initTestVault(t, ctx, r, user.ID, nowMs)

		// 1. Invalid blobId formats ("..", single char, multi-byte UTF-8, slash, >128 chars) must return ErrInvalidInput.
		invalidIDs := []string{
			"..",
			".",
			"a",
			"中文blob",
			"ab/cd",
			"ab\\cd",
			"ab.cd",
			strings.Repeat("a", 129),
		}
		for _, badID := range invalidIDs {
			if _, err := r.PrepareBlobUploads(ctx, user.ID, 1, []syncproto.PresignUploadItem{
				{BlobID: badID, Kind: syncproto.BlobKindBlob, CipherBytes: 100},
			}, nowMs); !errors.Is(err, repo.ErrInvalidInput) {
				t.Fatalf("expected ErrInvalidInput for blobId=%q in PrepareBlobUploads, got %v", badID, err)
			}
			if _, err := r.PushEntities(ctx, user.ID, "dev-1", 1, []syncproto.PushEntityItem{
				{
					EntityType:      syncproto.EntityTypeClipItem,
					EntityID:        "bad-blob-ref",
					Ciphertext:      []byte("enc"),
					BlobIDs:         []string{badID},
					ClientUpdatedAt: nowMs,
				},
			}); !errors.Is(err, repo.ErrInvalidInput) {
				t.Fatalf("expected ErrInvalidInput for blobId=%q in PushEntities, got %v", badID, err)
			}
		}

		// Seed 500 bytes of UsedBytes so UsedBytes > 0 when testing math.MaxInt64 wraparound.
		bSeed := makeBlobID("seed-500")
		if _, err := r.PrepareBlobUploads(ctx, user.ID, 1, []syncproto.PresignUploadItem{
			{BlobID: bSeed, Kind: syncproto.BlobKindBlob, CipherBytes: 500},
		}, nowMs); err != nil {
			t.Fatalf("PrepareBlobUploads seed: %v", err)
		}
		if _, err := r.ConfirmBlobUploads(ctx, user.ID, 1, []string{bSeed}, nowMs+10); err != nil {
			t.Fatalf("ConfirmBlobUploads seed: %v", err)
		}

		// 2. Single item CipherBytes = math.MaxInt64 when UsedBytes = 500 must NOT wrap negative to bypass quota!
		bHuge1 := makeBlobID("huge-maxint64")
		if _, err := r.PrepareBlobUploads(ctx, user.ID, 1, []syncproto.PresignUploadItem{
			{BlobID: bHuge1, Kind: syncproto.BlobKindBlob, CipherBytes: math.MaxInt64},
		}, nowMs+20); !errors.Is(err, repo.ErrQuotaExceeded) {
			t.Fatalf("expected ErrQuotaExceeded on CipherBytes=MaxInt64, got %v", err)
		}

		// 3. Even when QuotaBytes = math.MaxInt64, two items summing past MaxInt64 or UsedBytes + item > MaxInt64 must return ErrQuotaExceeded!
		if _, err := r.SetUserQuota(ctx, user.ID, math.MaxInt64, nowMs+30); err != nil {
			t.Fatalf("SetUserQuota MaxInt64: %v", err)
		}
		if _, err := r.PrepareBlobUploads(ctx, user.ID, 1, []syncproto.PresignUploadItem{
			{BlobID: bHuge1, Kind: syncproto.BlobKindBlob, CipherBytes: math.MaxInt64},
		}, nowMs+40); !errors.Is(err, repo.ErrQuotaExceeded) {
			t.Fatalf("expected ErrQuotaExceeded when UsedBytes(500) + MaxInt64 overflows, got %v", err)
		}

		bHuge2 := makeBlobID("huge-part-a")
		bHuge3 := makeBlobID("huge-part-b")
		if _, err := r.PrepareBlobUploads(ctx, user.ID, 1, []syncproto.PresignUploadItem{
			{BlobID: bHuge2, Kind: syncproto.BlobKindBlob, CipherBytes: math.MaxInt64 - 100},
			{BlobID: bHuge3, Kind: syncproto.BlobKindBlob, CipherBytes: 200},
		}, nowMs+50); !errors.Is(err, repo.ErrQuotaExceeded) {
			t.Fatalf("expected ErrQuotaExceeded when multi-item batch sum overflows int64, got %v", err)
		}

		// 4. ConfirmBlobUploads overflow / quota guard when quota was lowered after PrepareBlobUploads.
		bPending := makeBlobID("pending-before-quota-cut")
		if _, err := r.PrepareBlobUploads(ctx, user.ID, 1, []syncproto.PresignUploadItem{
			{BlobID: bPending, Kind: syncproto.BlobKindBlob, CipherBytes: math.MaxInt64 - 1000},
		}, nowMs+60); err != nil {
			t.Fatalf("PrepareBlobUploads before quota cut: %v", err)
		}
		if _, err := r.SetUserQuota(ctx, user.ID, 1000, nowMs+70); err != nil {
			t.Fatalf("SetUserQuota 1000: %v", err)
		}
		if _, err := r.ConfirmBlobUploads(ctx, user.ID, 1, []string{bPending}, nowMs+80); !errors.Is(err, repo.ErrQuotaExceeded) {
			t.Fatalf("expected ErrQuotaExceeded in ConfirmBlobUploads after quota reduction, got %v", err)
		}
	})
}

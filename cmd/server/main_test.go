package main

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"clipgear/internal/server/admin"
	"clipgear/internal/server/auth"
	"clipgear/internal/server/config"
	"clipgear/internal/server/repo"
)

func newTestAdminService(t *testing.T) (*admin.Service, *repo.MemoryRepo) {
	t.Helper()
	memRepo := repo.NewMemoryRepo()
	t.Cleanup(func() { _ = memRepo.Close() })

	hasher := auth.NewPasswordHasher(auth.WithArgon2Params(auth.Argon2Params{
		Time:     1,
		MemoryKB: 8 * 1024,
		Threads:  1,
		KeyLen:   32,
		SaltLen:  16,
	}))
	svc := admin.NewService(memRepo, hasher, 1024*1024*1024)
	return svc, memRepo
}

func TestRunAdminCLI_AllSubcommands(t *testing.T) {
	ctx := context.Background()
	svc, memRepo := newTestAdminService(t)

	// 1. invite create (explicit code and auto-generated code)
	var out bytes.Buffer
	if err := runAdminCLI(ctx, svc, []string{"invite", "create", "--code", "TEAM-2026", "--max-uses", "5", "--expires-hours", "48"}, &out); err != nil {
		t.Fatalf("admin invite create explicit failed: %v", err)
	}
	if !strings.Contains(out.String(), "TEAM-2026") {
		t.Fatalf("expected output to contain invite code TEAM-2026, got %q", out.String())
	}
	inv, err := memRepo.GetInviteCode(ctx, "TEAM-2026")
	if err != nil || inv.MaxUses != 5 || inv.ExpiresAt == nil {
		t.Fatalf("unexpected stored invite code: inv=%+v err=%v", inv, err)
	}

	out.Reset()
	if err := runAdminCLI(ctx, svc, []string{"invite", "create", "--max-uses", "2"}, &out); err != nil {
		t.Fatalf("admin invite create auto code failed: %v", err)
	}
	invites, err := memRepo.ListInviteCodes(ctx)
	if err != nil || len(invites) != 2 {
		t.Fatalf("expected 2 invite codes, got len=%d err=%v", len(invites), err)
	}

	// 2. user create
	out.Reset()
	if err := runAdminCLI(ctx, svc, []string{"user", "create", "--username", "alice", "--password", "StrongPass!1", "--quota-mb", "512"}, &out); err != nil {
		t.Fatalf("admin user create alice failed: %v", err)
	}
	if !strings.Contains(out.String(), "alice") {
		t.Fatalf("expected output to contain username alice, got %q", out.String())
	}
	alice, err := memRepo.GetUserByUsername(ctx, "alice")
	if err != nil || alice.QuotaBytes != 512*1024*1024 || alice.IsDisabled {
		t.Fatalf("unexpected created user alice: user=%+v err=%v", alice, err)
	}

	// 3. user list
	out.Reset()
	if err := runAdminCLI(ctx, svc, []string{"user", "list"}, &out); err != nil {
		t.Fatalf("admin user list failed: %v", err)
	}
	if !strings.Contains(out.String(), "alice") || !strings.Contains(out.String(), "512") {
		t.Fatalf("expected user list output to include alice and 512 MB quota, got %q", out.String())
	}

	// 4. user set-quota
	out.Reset()
	if err := runAdminCLI(ctx, svc, []string{"user", "set-quota", "--username", "alice", "--quota-mb", "2048"}, &out); err != nil {
		t.Fatalf("admin user set-quota failed: %v", err)
	}
	aliceAfterQuota, err := memRepo.GetUserByUsername(ctx, "alice")
	if err != nil || aliceAfterQuota.QuotaBytes != 2048*1024*1024 {
		t.Fatalf("expected alice quota=2048MB, got user=%+v err=%v", aliceAfterQuota, err)
	}

	// 5. user disable (and re-enable via --enable)
	out.Reset()
	if err := runAdminCLI(ctx, svc, []string{"user", "disable", "--username", "alice"}, &out); err != nil {
		t.Fatalf("admin user disable failed: %v", err)
	}
	aliceDisabled, err := memRepo.GetUserByUsername(ctx, "alice")
	if err != nil || !aliceDisabled.IsDisabled {
		t.Fatalf("expected alice IsDisabled=true, got user=%+v err=%v", aliceDisabled, err)
	}

	out.Reset()
	if err := runAdminCLI(ctx, svc, []string{"user", "disable", "--username", "alice", "--enable"}, &out); err != nil {
		t.Fatalf("admin user disable --enable failed: %v", err)
	}
	aliceReenabled, err := memRepo.GetUserByUsername(ctx, "alice")
	if err != nil || aliceReenabled.IsDisabled {
		t.Fatalf("expected alice IsDisabled=false after --enable, got user=%+v err=%v", aliceReenabled, err)
	}
}

func TestAdminConfigOnlyRequiresDatabaseURL(t *testing.T) {
	cfg, err := config.ParseAdminConfig(func(k string) string {
		if k == "DATABASE_URL" {
			return "postgres://clipgear:secret@localhost:5432/clipgear?sslmode=disable"
		}
		return ""
	})
	if err != nil {
		t.Fatalf("expected ParseAdminConfig to succeed with only DATABASE_URL, got %v", err)
	}
	if cfg.DefaultUserQuotaMB != config.DefaultUserQuotaMB {
		t.Fatalf("unexpected default quota: %d", cfg.DefaultUserQuotaMB)
	}

	// Top-level run("admin", ...) without DATABASE_URL fails immediately without needing JWT_SECRET or S3_*.
	var stdout, stderr bytes.Buffer
	err = run(context.Background(), []string{"admin", "user", "list"}, func(string) string { return "" }, &stdout, &stderr)
	if err == nil || !strings.Contains(err.Error(), "DATABASE_URL") {
		t.Fatalf("expected DATABASE_URL error from admin branch, got %v", err)
	}
}

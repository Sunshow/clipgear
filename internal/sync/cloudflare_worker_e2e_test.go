package sync_test

import (
	"bufio"
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"clipgear/internal/capture"
	"clipgear/internal/config"
	"clipgear/internal/platform"
	"clipgear/pkg/model"
)

func startCloudflareWorkerTestBridge(t *testing.T, storageMode string) (baseURL, adminToken, cfDir string) {
	t.Helper()
	nodeBin, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not found in PATH; skipping cross-runtime Cloudflare Worker E2E test")
	}

	wd, err := os.Getwd()
	if err != nil {
		t.Fatalf("Getwd: %v", err)
	}
	cfDir = filepath.Clean(filepath.Join(wd, "..", "..", "deploy", "cloudflare"))
	scriptPath := filepath.Join(cfDir, "test", "local-server.ts")
	adminToken = "cf-go-e2e-admin-token-2026"

	cmd := exec.Command(nodeBin, scriptPath)
	cmd.Dir = cfDir
	cmd.Env = append(os.Environ(),
		"PORT=0",
		"CF_TEST_STORAGE="+storageMode,
		"JWT_SECRET=cf-go-e2e-jwt-secret-key-0123456789abcdef",
		"ADMIN_TOKEN="+adminToken,
		"REGISTRATION_MODE=invite_code",
	)

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatalf("StdoutPipe: %v", err)
	}
	var stderrBuf bytes.Buffer
	cmd.Stderr = &stderrBuf

	if err := cmd.Start(); err != nil {
		t.Fatalf("start node local-server.ts: %v", err)
	}
	t.Cleanup(func() {
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
			_, _ = cmd.Process.Wait()
		}
	})

	readyCh := make(chan string, 1)
	go func() {
		sc := bufio.NewScanner(stdout)
		for sc.Scan() {
			line := strings.TrimSpace(sc.Text())
			if strings.HasPrefix(line, "READY ") {
				readyCh <- strings.TrimSpace(strings.TrimPrefix(line, "READY "))
				return
			}
		}
	}()

	select {
	case u := <-readyCh:
		return u, adminToken, cfDir
	case <-time.After(8 * time.Second):
		t.Fatalf("timed out waiting for Cloudflare Worker local bridge; stderr=%s", stderrBuf.String())
		return "", "", ""
	}
}

func runCloudflareAdminCLI(t *testing.T, cfDir, baseURL, adminToken string, args ...string) string {
	t.Helper()
	cmdArgs := append([]string{filepath.Join(cfDir, "scripts", "admin.mjs")}, args...)
	cmd := exec.Command("node", cmdArgs...)
	cmd.Dir = cfDir
	cmd.Env = append(os.Environ(),
		"CF_SYNC_URL="+baseURL,
		"CF_ADMIN_TOKEN="+adminToken,
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("admin.mjs %v failed: %v\noutput: %s", args, err, string(out))
	}
	return string(out)
}

func TestSyncE2E_CloudflareFreeTierWorker_PureD1AndR2_ForwardSecrecy_WS_AndAdminCLI(t *testing.T) {
	for _, mode := range []string{"d1", "r2"} {
		t.Run("storage_"+mode, func(t *testing.T) {
			workerURL, adminToken, cfDir := startCloudflareWorkerTestBridge(t, mode)
			ctx := context.Background()

			// 1. 使用零依赖 scripts/admin.mjs 创建邀请码
			invOut := runCloudflareAdminCLI(t, cfDir, workerURL, adminToken,
				"invite", "create", "--code", "CF-INVITE-E2E", "--max-uses", "1", "--expires-hours", "24",
			)
			if !strings.Contains(invOut, "CF-INVITE-E2E") {
				t.Fatalf("unexpected admin invite create output: %s", invOut)
			}

			clientA := newDesktopTestClient(t, "CF-A-"+mode, "cf-dev-a")
			clientB := newDesktopTestClient(t, "CF-B-"+mode, "cf-dev-b")

			// 2. 设备 A 凭邀请码注册到 Cloudflare Worker 并初始化前向安全保险库 (KeyGen = 1)
			if _, err := clientA.engine.Register(ctx, model.SyncAuthInput{
				ServerURL:  workerURL,
				Username:   "cf_alice",
				Password:   "cf-login-password-123",
				InviteCode: "CF-INVITE-E2E",
				DeviceName: "Alice CF MacBook",
			}); err != nil {
				t.Fatalf("clientA Register on CF Worker: %v", err)
			}
			initSt, err := clientA.engine.InitVault(ctx, "cf-master-passphrase-2026")
			if err != nil {
				t.Fatalf("clientA InitVault on CF Worker: %v", err)
			}
			if !initSt.ForwardSecrecy || initSt.KeyGen != 1 {
				t.Fatalf("expected ForwardSecrecy=true KeyGen=1, got %+v", initSt)
			}

			// 3. 设备 B 登录到 Cloudflare Worker 并解锁
			if _, err := clientB.engine.Login(ctx, model.SyncAuthInput{
				ServerURL:  workerURL,
				Username:   "cf_alice",
				Password:   "cf-login-password-123",
				DeviceName: "Alice CF Studio",
			}); err != nil {
				t.Fatalf("clientB Login on CF Worker: %v", err)
			}
			if _, err := clientB.engine.UnlockVault(ctx, "cf-master-passphrase-2026"); err != nil {
				t.Fatalf("clientB UnlockVault on CF Worker: %v", err)
			}

			// 4. 设备 A 复制文本、图片与收藏夹 -> 设备 B 通过 Cloudflare Worker Durable Object WS poke 实时同步
			sourceApp := platform.AppInfo{BundleID: "com.apple.Safari", Name: "Safari"}
			if err := clientA.hist.Ingest(ctx, capture.IngestPayload{
				PrimaryType: model.TypeText,
				PlainText:   "delete-me-secret-on-cloudflare",
				SourceApp:   sourceApp,
			}); err != nil {
				t.Fatalf("ingest secret text: %v", err)
			}
			if err := clientA.hist.Ingest(ctx, capture.IngestPayload{
				PrimaryType: model.TypeText,
				PlainText:   "keep-me-note-on-cloudflare",
				SourceApp:   sourceApp,
			}); err != nil {
				t.Fatalf("ingest surviving text: %v", err)
			}
			pngSurviving := makeDeterministicPNG(t, 220, 160, 93)
			if err := clientA.hist.Ingest(ctx, capture.IngestPayload{
				PrimaryType:   model.TypeImage,
				RawImageBytes: pngSurviving,
				SourceApp:     sourceApp,
			}); err != nil {
				t.Fatalf("ingest image: %v", err)
			}

			listA, err := clientA.hist.ListItems(ctx, model.ListQuery{Filter: model.FilterAll, Limit: 10})
			if err != nil || len(listA.Items) != 3 {
				t.Fatalf("expected 3 items on A, got %d err=%v", len(listA.Items), err)
			}
			var secretID, imgBlobHash string
			for _, it := range listA.Items {
				if it.PrimaryType == model.TypeText && it.Snippet == "delete-me-secret-on-cloudflare" {
					secretID = it.ID
				}
				if it.PrimaryType == model.TypeImage {
					imgBlobHash = extractBlobHashFromMeta(it.PreviewMeta)
				}
			}
			if secretID == "" || imgBlobHash == "" {
				t.Fatalf("missing secretID=%q or imgBlobHash=%q", secretID, imgBlobHash)
			}

			waitForCondition(t, 6*time.Second, "B syncs all 3 items via CF Worker WS poke", func() bool {
				listB, err := clientB.hist.ListItems(ctx, model.ListQuery{Filter: model.FilterAll, Limit: 10})
				return err == nil && len(listB.Items) == 3
			})

			// 5. 在设备 A 删除敏感记录并执行前向安全棘轮轮换 (KeyGen 1 -> 2) -> 验证设备 B 通过 CF Worker WS vault_ratchet 同步推进至 KeyGen=2
			if err := clientA.hist.DeleteItem(ctx, secretID); err != nil {
				t.Fatalf("DeleteItem on A: %v", err)
			}
			rotSt, err := clientA.engine.RotateSyncKeys(ctx)
			if err != nil {
				t.Fatalf("RotateSyncKeys against CF Worker: %v", err)
			}
			if rotSt.KeyGen != 2 {
				t.Fatalf("expected KeyGen=2 on A after RotateSyncKeys, got %+v", rotSt)
			}

			waitForCondition(t, 6*time.Second, "B receives vault_ratchet from CF Worker and advances to KeyGen=2", func() bool {
				stB, err := clientB.engine.GetStatus(ctx)
				if err != nil || stB == nil || stB.KeyGen != 2 {
					return false
				}
				listB, err := clientB.hist.ListItems(ctx, model.ListQuery{Filter: model.FilterAll, Limit: 10})
				return err == nil && len(listB.Items) == 2
			})

			// 6. 修改同步主密码并踢下线设备 B -> 验证设备 B 收到 CF Worker WS device_revoked 进入 auth_expired
			if err := clientA.engine.ChangePassphrase(ctx, "cf-master-passphrase-2026", "cf-new-passphrase-777"); err != nil {
				t.Fatalf("ChangePassphrase on CF Worker: %v", err)
			}
			if err := clientA.engine.RevokeDevice(ctx, "cf-dev-b"); err != nil {
				t.Fatalf("RevokeDevice on CF Worker: %v", err)
			}
			waitForCondition(t, 5*time.Second, "B transitions to auth_expired after CF Worker WS device_revoked", func() bool {
				stB, err := clientB.engine.GetStatus(ctx)
				return err == nil && stB != nil && stB.State == model.SyncStateAuthExpired
			})

			// 7. 全新设备 C（0MB 懒加载）连接 Cloudflare Worker 解锁代数 #2 并按需穿透下载存活原图
			clientC := setupDesktopTestClient(t, "CF-C-"+mode, "cf-dev-c", false)
			if _, err := clientC.cfgMgr.Update(func(c *config.AppConfig) error {
				c.AutoPrefetchMaxMB = 0
				return nil
			}); err != nil {
				t.Fatalf("set AutoPrefetchMaxMB=0 on C: %v", err)
			}
			clientC.hist.StartBackgroundWorkers(clientC.ctx)
			clientC.engine.Start(clientC.ctx)

			if _, err := clientC.engine.Login(ctx, model.SyncAuthInput{
				ServerURL:  workerURL,
				Username:   "cf_alice",
				Password:   "cf-login-password-123",
				DeviceName: "Alice CF iMac C",
			}); err != nil {
				t.Fatalf("clientC Login on CF Worker: %v", err)
			}
			unlockC, err := clientC.engine.UnlockVault(ctx, "cf-new-passphrase-777")
			if err != nil {
				t.Fatalf("clientC UnlockVault on CF Worker: %v", err)
			}
			if unlockC.KeyGen != 2 {
				t.Fatalf("expected KeyGen=2 on C, got %+v", unlockC)
			}

			waitForCondition(t, 6*time.Second, "C pulls 2 surviving items from CF Worker", func() bool {
				listC, err := clientC.hist.ListItems(ctx, model.ListQuery{Filter: model.FilterAll, Limit: 10})
				return err == nil && len(listC.Items) == 2
			})

			fetchedPNG, err := clientC.blobs.GetBytesContext(ctx, imgBlobHash)
			if err != nil {
				t.Fatalf("clientC lazy download image from CF Worker (%s): %v", mode, err)
			}
			if !bytes.Equal(fetchedPNG, pngSurviving) {
				t.Fatalf("downloaded PNG bytes mismatch from CF Worker (%s)", mode)
			}

			// 8. 验证运维 CLI user list 与 gc run
			usersOut := runCloudflareAdminCLI(t, cfDir, workerURL, adminToken, "user", "list")
			if !strings.Contains(usersOut, "cf_alice") {
				t.Fatalf("expected cf_alice in admin user list, got: %s", usersOut)
			}
			gcOut := runCloudflareAdminCLI(t, cfDir, workerURL, adminToken, "gc", "run")
			if !strings.Contains(gcOut, "GC completed") {
				t.Fatalf("unexpected admin gc run output: %s", gcOut)
			}
		})
	}
}

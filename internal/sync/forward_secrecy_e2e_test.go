package sync_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"testing"
	"time"

	"clipgear/internal/capture"
	"clipgear/internal/config"
	"clipgear/internal/platform"
	gosync "clipgear/internal/sync"
	"clipgear/pkg/crypto"
	"clipgear/pkg/model"
	"clipgear/pkg/syncproto"
)

func TestSyncE2E_ForwardSecrecy_AutoAndManualRatchet_ZeroBlobReupload_AndPostCompromiseSecurity(t *testing.T) {
	srv := newSyncTestServer(t)
	clientA := newDesktopTestClient(t, "FS-A", "dev-fs-a", gosync.WithAutoRatchetDelay(80*time.Millisecond))
	clientB := newDesktopTestClient(t, "FS-B", "dev-fs-b")
	ctx := context.Background()

	// 1. 设备 A 注册并初始化前向安全保险库（KeyGen = 1）
	regStatus, err := clientA.engine.Register(ctx, model.SyncAuthInput{
		ServerURL:  srv.httpSrv.URL,
		Username:   "fs_alice",
		Password:   "login-pass-fs-alice-123",
		DeviceName: "Alice FS MacBook",
	})
	if err != nil {
		t.Fatalf("clientA Register: %v", err)
	}
	initStatus, err := clientA.engine.InitVault(ctx, "sync-master-secret-999")
	if err != nil {
		t.Fatalf("clientA InitVault: %v", err)
	}
	if !initStatus.ForwardSecrecy || initStatus.KeyGen != 1 {
		t.Fatalf("expected ForwardSecrecy=true KeyGen=1 on InitVault, got %+v", initStatus)
	}

	// 验证系统钥匙串仅保存当前代数 ChainKey 与公钥，绝不留存 VaultKey / 私钥 / 同步主密码
	credAccount := platform.FormatCredentialAccount(srv.httpSrv.URL, regStatus.UserID)
	rawCredGen1, err := clientA.mockPlat.GetSecret(credAccount)
	if err != nil {
		t.Fatalf("GetSecret on A: %v", err)
	}
	var credMapGen1 map[string]any
	if err := json.Unmarshal(rawCredGen1, &credMapGen1); err != nil {
		t.Fatalf("unmarshal keychain secret: %v", err)
	}
	if _, hasLegacyVK := credMapGen1["vaultKeyBase64"]; hasLegacyVK {
		t.Fatalf("v2 forward-secure keychain credential must NOT persist static vaultKeyBase64: %v", credMapGen1)
	}
	if int(credMapGen1["keyGen"].(float64)) != 1 || credMapGen1["chainKeyBase64"] == "" || credMapGen1["vaultPubKeyBase64"] == "" {
		t.Fatalf("unexpected v2 keychain credential fields: %v", credMapGen1)
	}

	// 2. 设备 B 登录并解锁（KeyGen = 1）
	if _, err := clientB.engine.Login(ctx, model.SyncAuthInput{
		ServerURL:  srv.httpSrv.URL,
		Username:   "fs_alice",
		Password:   "login-pass-fs-alice-123",
		DeviceName: "Alice FS Studio",
	}); err != nil {
		t.Fatalf("clientB Login: %v", err)
	}
	unlockB, err := clientB.engine.UnlockVault(ctx, "sync-master-secret-999")
	if err != nil {
		t.Fatalf("clientB UnlockVault: %v", err)
	}
	if !unlockB.ForwardSecrecy || unlockB.KeyGen != 1 {
		t.Fatalf("expected ForwardSecrecy=true KeyGen=1 on B UnlockVault, got %+v", unlockB)
	}

	waitForCondition(t, 5*time.Second, "A and B both idle on WS hub at KeyGen=1", func() bool {
		stA, _ := clientA.engine.GetStatus(ctx)
		stB, _ := clientB.engine.GetStatus(ctx)
		return srv.wsHub.ActiveDeviceCount(regStatus.UserID) == 2 &&
			stA != nil && stA.State == model.SyncStateIdle && stA.KeyGen == 1 &&
			stB != nil && stB.State == model.SyncStateIdle && stB.KeyGen == 1
	})

	// 3. 在代数 #1 写入敏感文本、保留文本、敏感图片、保留图片
	sourceApp := platform.AppInfo{BundleID: "com.apple.Notes", Name: "Notes"}
	if err := clientA.hist.Ingest(ctx, capture.IngestPayload{
		PrimaryType: model.TypeText,
		PlainText:   "TOP-SECRET-API-KEY-GEN1",
		SourceApp:   sourceApp,
	}); err != nil {
		t.Fatalf("ingest secret text: %v", err)
	}
	if err := clientA.hist.Ingest(ctx, capture.IngestPayload{
		PrimaryType: model.TypeText,
		PlainText:   "SURVIVING-NOTE-ACROSS-RATCHETS",
		SourceApp:   sourceApp,
	}); err != nil {
		t.Fatalf("ingest surviving text: %v", err)
	}
	pngDeleted := makeDeterministicPNG(t, 160, 120, 41)
	if err := clientA.hist.Ingest(ctx, capture.IngestPayload{
		PrimaryType:   model.TypeImage,
		RawImageBytes: pngDeleted,
		SourceApp:     sourceApp,
	}); err != nil {
		t.Fatalf("ingest deleted image: %v", err)
	}
	pngSurviving := makeDeterministicPNG(t, 200, 150, 77)
	if err := clientA.hist.Ingest(ctx, capture.IngestPayload{
		PrimaryType:   model.TypeImage,
		RawImageBytes: pngSurviving,
		SourceApp:     sourceApp,
	}); err != nil {
		t.Fatalf("ingest surviving image: %v", err)
	}

	listA, err := clientA.hist.ListItems(ctx, model.ListQuery{Filter: model.FilterAll, Limit: 10})
	if err != nil || len(listA.Items) != 4 {
		t.Fatalf("expected 4 items on A, got len=%d err=%v", len(listA.Items), err)
	}
	var secretTextID, survivingTextID, deletedImgID, deletedBlobHash, survivingImgID, survivingBlobHash string
	for _, it := range listA.Items {
		switch {
		case it.PrimaryType == model.TypeText && it.Snippet == "TOP-SECRET-API-KEY-GEN1":
			secretTextID = it.ID
		case it.PrimaryType == model.TypeText && it.Snippet == "SURVIVING-NOTE-ACROSS-RATCHETS":
			survivingTextID = it.ID
		case it.PrimaryType == model.TypeImage:
			h := extractBlobHashFromMeta(it.PreviewMeta)
			raw, readErr := clientA.blobs.GetBytes(h)
			if readErr != nil {
				t.Fatalf("GetBytes(%s): %v", h, readErr)
			}
			if bytes.Equal(raw, pngDeleted) {
				deletedImgID = it.ID
				deletedBlobHash = h
			} else if bytes.Equal(raw, pngSurviving) {
				survivingImgID = it.ID
				survivingBlobHash = h
			}
		}
	}
	if secretTextID == "" || survivingTextID == "" || deletedImgID == "" || survivingImgID == "" {
		t.Fatalf("failed to locate ingested items on A")
	}

	waitForCondition(t, 6*time.Second, "B pulls all 4 items in Gen 1", func() bool {
		listB, err := clientB.hist.ListItems(ctx, model.ListQuery{Filter: model.FilterAll, Limit: 10})
		return err == nil && len(listB.Items) == 4
	})

	// 验证代数 #1 下本地 sync_blob_keys 确实存有随机 BlobDEK
	deletedBlobCred, found, err := clientA.store.GetBlobCredential(ctx, 1, syncproto.BlobKindBlob, deletedBlobHash)
	if err != nil || !found || deletedBlobCred.BlobID == "" {
		t.Fatalf("expected v2 BlobDEK in A sync_blob_keys before deletion, found=%v err=%v", found, err)
	}

	// 4. 模拟被动监听攻击者在代数 #1 截获云端数据库密文与对象存储密文
	gen1Pull, err := srv.repo.PullChanges(ctx, regStatus.UserID, 1, 0, 50, syncproto.PullOptions{})
	if err != nil {
		t.Fatalf("PullChanges snapshot at Gen 1: %v", err)
	}
	var capturedSecretTextEntity, capturedDeletedImgEntity syncproto.SyncEntity
	for _, ent := range gen1Pull.Items {
		if ent.EntityID == secretTextID {
			capturedSecretTextEntity = ent
			capturedSecretTextEntity.Ciphertext = bytes.Clone(ent.Ciphertext)
		}
		if ent.EntityID == deletedImgID {
			capturedDeletedImgEntity = ent
			capturedDeletedImgEntity.Ciphertext = bytes.Clone(ent.Ciphertext)
		}
	}
	if len(capturedSecretTextEntity.Ciphertext) == 0 || capturedSecretTextEntity.Ciphertext[0] != crypto.CipherVersionV2 {
		t.Fatalf("expected captured Gen 1 entity to use CipherVersionV2")
	}

	s3Keys, err := srv.repo.GetDownloadBlobs(ctx, regStatus.UserID, 1, []string{deletedBlobCred.BlobID})
	if err != nil || s3Keys[deletedBlobCred.BlobID] == "" {
		t.Fatalf("GetDownloadBlobs for deletedBlobCred: keys=%v err=%v", s3Keys, err)
	}
	deletedS3Key := s3Keys[deletedBlobCred.BlobID]
	presignedGetURL, err := srv.s3.PresignGet(ctx, deletedS3Key, time.Minute)
	if err != nil {
		t.Fatalf("PresignGet deleted blob: %v", err)
	}
	respBlob, err := http.Get(presignedGetURL)
	if err != nil {
		t.Fatalf("GET captured S3 blob: %v", err)
	}
	capturedDeletedBlobCiphertext, err := io.ReadAll(respBlob.Body)
	_ = respBlob.Body.Close()
	if err != nil || len(capturedDeletedBlobCiphertext) == 0 || capturedDeletedBlobCiphertext[0] != crypto.CipherVersionV2 {
		t.Fatalf("expected captured S3 blob ciphertext in CipherVersionV2, len=%d err=%v", len(capturedDeletedBlobCiphertext), err)
	}

	s3PutsBeforeRatchet := srv.s3.PutRequests()

	// 5. 让设备 B 暂时断网，在设备 A 删除敏感文本与敏感图片 -> 验证自动棘轮演进 (KeyGen 1 -> 2) 且 0 次 S3 重传
	clientB.gate.SetOffline(true)
	if err := clientA.hist.DeleteItem(ctx, secretTextID); err != nil {
		t.Fatalf("DeleteItem secretText: %v", err)
	}
	if err := clientA.hist.DeleteItem(ctx, deletedImgID); err != nil {
		t.Fatalf("DeleteItem deletedImg: %v", err)
	}

	waitForCondition(t, 6*time.Second, "A auto-ratchets vault to KeyGen=2 after tombstone push", func() bool {
		stA, err := clientA.engine.GetStatus(ctx)
		return err == nil && stA != nil && stA.State == model.SyncStateIdle && stA.KeyGen == 2
	})

	if gotPuts := srv.s3.PutRequests(); gotPuts != s3PutsBeforeRatchet {
		t.Fatalf("forward-secure ratchet must NOT re-upload surviving S3 blobs: puts before=%d after=%d", s3PutsBeforeRatchet, gotPuts)
	}

	// 验证设备 A 本地已擦除被删图片的随机 BlobDEK，同时保留存活图片的 BlobDEK
	if _, found, err := clientA.store.GetBlobCredential(ctx, 1, syncproto.BlobKindBlob, deletedBlobHash); err != nil || found {
		t.Fatalf("expected deleted image BlobDEK to be purged from A after ratchet, found=%v err=%v", found, err)
	}
	if _, found, err := clientA.store.GetBlobCredential(ctx, 1, syncproto.BlobKindBlob, survivingBlobHash); err != nil || !found {
		t.Fatalf("expected surviving image BlobDEK to remain on A, found=%v err=%v", found, err)
	}

	// 6. 离线设备 B 恢复联网 -> 无需重新输入同步主密码即可单向派生追赶至 KeyGen=2 并擦除旧密钥
	clientB.gate.SetOffline(false)
	if _, err := clientB.engine.TriggerSyncNow(ctx); err != nil {
		t.Fatalf("clientB TriggerSyncNow after reconnect: %v", err)
	}
	waitForCondition(t, 6*time.Second, "B catches up to KeyGen=2 without vault_locked and deletes tombstoned items", func() bool {
		stB, err := clientB.engine.GetStatus(ctx)
		if err != nil || stB == nil || stB.State != model.SyncStateIdle || stB.KeyGen != 2 {
			return false
		}
		listB, err := clientB.hist.ListItems(ctx, model.ListQuery{Filter: model.FilterAll, Limit: 10})
		return err == nil && len(listB.Items) == 2
	})

	// 7. 双端在线时在设备 A 显式触发「轮换前向密钥」(KeyGen 2 -> 3) -> 验证 WS vault_ratchet 实时推送使 B 推进至 KeyGen=3
	rotStatus, err := clientA.engine.RotateSyncKeys(ctx)
	if err != nil {
		t.Fatalf("clientA RotateSyncKeys: %v", err)
	}
	if rotStatus.KeyGen != 3 {
		t.Fatalf("expected KeyGen=3 after manual RotateSyncKeys, got %+v", rotStatus)
	}
	waitForCondition(t, 5*time.Second, "online B receives WS vault_ratchet and advances to KeyGen=3", func() bool {
		stB, err := clientB.engine.GetStatus(ctx)
		return err == nil && stB != nil && stB.State == model.SyncStateIdle && stB.KeyGen == 3
	})
	if gotPuts := srv.s3.PutRequests(); gotPuts != s3PutsBeforeRatchet {
		t.Fatalf("manual RotateSyncKeys must NOT re-upload S3 blobs: puts before=%d after=%d", s3PutsBeforeRatchet, gotPuts)
	}
	if _, found, err := clientB.store.GetBlobCredential(ctx, 1, syncproto.BlobKindBlob, deletedBlobHash); err != nil || found {
		t.Fatalf("expected deleted image BlobDEK to be purged from B after ratchet, found=%v err=%v", found, err)
	}

	// 8. 事后全面沦陷验证（Post-Compromise Forward Secrecy）：
	// 即使攻击者在代数 #3 同时攻破设备钥匙串 + 服务端 VaultRecord + 逼出用户同步主密码，也无法解密代数 #1 截获的密文！
	for _, dev := range []*desktopTestClient{clientA, clientB} {
		rawSecret, err := dev.mockPlat.GetSecret(credAccount)
		if err != nil {
			t.Fatalf("GetSecret on %s: %v", dev.name, err)
		}
		var sc struct {
			ChainKeyBase64    string `json:"chainKeyBase64"`
			KeyGen            int    `json:"keyGen"`
			VaultPubKeyBase64 string `json:"vaultPubKeyBase64"`
		}
		if err := json.Unmarshal(rawSecret, &sc); err != nil {
			t.Fatalf("unmarshal secret on %s: %v", dev.name, err)
		}
		if sc.KeyGen != 3 {
			t.Fatalf("expected keychain KeyGen=3 on %s, got %d", dev.name, sc.KeyGen)
		}
		ck3, _ := base64.StdEncoding.DecodeString(sc.ChainKeyBase64)
		pub, _ := base64.StdEncoding.DecodeString(sc.VaultPubKeyBase64)
		stolenKR, err := crypto.NewForwardSecureKeyRing(ck3, sc.KeyGen, pub)
		if err != nil {
			t.Fatalf("NewForwardSecureKeyRing from stolen keychain: %v", err)
		}

		if _, decErr := stolenKR.OpenEntity(
			regStatus.UserID,
			1,
			capturedSecretTextEntity.EntityType,
			capturedSecretTextEntity.EntityID,
			capturedSecretTextEntity.Ciphertext,
		); !errors.Is(decErr, crypto.ErrKeyGenExpired) {
			t.Fatalf("expected ErrKeyGenExpired decrypting Gen 1 text with stolen Gen 3 keychain on %s, got %v", dev.name, decErr)
		}

		if _, decErr := stolenKR.OpenEntity(
			regStatus.UserID,
			1,
			capturedDeletedImgEntity.EntityType,
			capturedDeletedImgEntity.EntityID,
			capturedDeletedImgEntity.Ciphertext,
		); !errors.Is(decErr, crypto.ErrKeyGenExpired) {
			t.Fatalf("expected ErrKeyGenExpired decrypting Gen 1 image metadata with stolen Gen 3 keychain on %s, got %v", dev.name, decErr)
		}
	}

	// 验证即便攻击者拿到服务端当前 VaultRecord 与用户的同步主密码，解锁出的也是代数 #3，同样无法解密代数 #1 密文
	vaultRec, err := srv.repo.GetVault(ctx, regStatus.UserID)
	if err != nil {
		t.Fatalf("GetVault at Gen 3: %v", err)
	}
	unlockedFromPassKR, err := crypto.UnlockForwardSecureVault(
		vaultRec.WrappedVaultKey,
		vaultRec.WrappedChainKey,
		vaultRec.VaultPubKey,
		"sync-master-secret-999",
		vaultRec.VaultSalt,
		crypto.KDFParams{
			Time:     vaultRec.KDFTime,
			MemoryKB: vaultRec.KDFMemoryKB,
			Threads:  vaultRec.KDFThreads,
		},
		regStatus.UserID,
		vaultRec.VaultEpoch,
		vaultRec.KeyGen,
	)
	if err != nil {
		t.Fatalf("UnlockForwardSecureVault at Gen 3: %v", err)
	}
	if unlockedFromPassKR.KeyGen() != 3 {
		t.Fatalf("expected unlocked KeyGen=3, got %d", unlockedFromPassKR.KeyGen())
	}
	if _, decErr := unlockedFromPassKR.OpenEntity(
		regStatus.UserID,
		1,
		capturedSecretTextEntity.EntityType,
		capturedSecretTextEntity.EntityID,
		capturedSecretTextEntity.Ciphertext,
	); !errors.Is(decErr, crypto.ErrKeyGenExpired) {
		t.Fatalf("expected ErrKeyGenExpired even with user passphrase at Gen 3, got %v", decErr)
	}
	// 且尝试用当前钥匙串解密代数 #1 的随机 DEK S3 对象同样彻底失败
	if _, decBlobErr := unlockedFromPassKR.DecryptBlob(
		regStatus.UserID,
		1,
		syncproto.BlobKindBlob,
		deletedBlobHash,
		capturedDeletedBlobCiphertext,
	); decBlobErr == nil {
		t.Fatalf("expected DecryptBlob without purged random BlobDEK to fail")
	}

	// 9. 修改同步主密码 + 全新设备 C（开启 0MB 懒加载）在代数 #3 登录解锁：验证无需重传即可读取并按需下载存活原图
	if err := clientA.engine.ChangePassphrase(ctx, "sync-master-secret-999", "new-fs-passphrase-2026"); err != nil {
		t.Fatalf("ChangePassphrase at Gen 3: %v", err)
	}

	clientC := setupDesktopTestClient(t, "FS-C", "dev-fs-c", false)
	if _, err := clientC.cfgMgr.Update(func(c *config.AppConfig) error {
		c.AutoPrefetchMaxMB = 0
		return nil
	}); err != nil {
		t.Fatalf("configure AutoPrefetchMaxMB=0 on C: %v", err)
	}
	clientC.hist.StartBackgroundWorkers(clientC.ctx)
	clientC.engine.Start(clientC.ctx)

	if _, err := clientC.engine.Login(ctx, model.SyncAuthInput{
		ServerURL:  srv.httpSrv.URL,
		Username:   "fs_alice",
		Password:   "login-pass-fs-alice-123",
		DeviceName: "Alice New iMac C",
	}); err != nil {
		t.Fatalf("clientC Login: %v", err)
	}
	if _, err := clientC.engine.UnlockVault(ctx, "sync-master-secret-999"); err == nil {
		t.Fatalf("expected old passphrase to fail after ChangePassphrase")
	}
	unlockC, err := clientC.engine.UnlockVault(ctx, "new-fs-passphrase-2026")
	if err != nil {
		t.Fatalf("clientC UnlockVault with new passphrase: %v", err)
	}
	if !unlockC.ForwardSecrecy || unlockC.KeyGen != 3 {
		t.Fatalf("expected ForwardSecrecy=true KeyGen=3 on C, got %+v", unlockC)
	}

	waitForCondition(t, 6*time.Second, "C pulls surviving 2 items at KeyGen=3", func() bool {
		listC, err := clientC.hist.ListItems(ctx, model.ListQuery{Filter: model.FilterAll, Limit: 10})
		return err == nil && len(listC.Items) == 2
	})

	// 设备 C 按需穿透拉取代数 #1 上传、历经两次棘轮轮换却从未重传的存活原图，验证随机 BlobDEK 解密字节级一致
	lazyBytes, err := clientC.blobs.GetBytesContext(ctx, survivingBlobHash)
	if err != nil {
		t.Fatalf("clientC GetBytesContext surviving image after 2 ratchets: %v", err)
	}
	if !bytes.Equal(lazyBytes, pngSurviving) {
		t.Fatalf("surviving image bytes mismatch on C after forward-secure ratchets")
	}
}

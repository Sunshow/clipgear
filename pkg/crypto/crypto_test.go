package crypto_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	"clipgear/pkg/crypto"
)

func TestVaultKey_WrapUnwrapRewrapAndBounds(t *testing.T) {
	vaultKey, err := crypto.GenerateVaultKey()
	if err != nil {
		t.Fatalf("GenerateVaultKey() error = %v", err)
	}
	if len(vaultKey) != 32 {
		t.Fatalf("expected 32-byte VaultKey, got %d", len(vaultKey))
	}

	salt, err := crypto.GenerateRandomBytes(crypto.VaultSaltLen)
	if err != nil {
		t.Fatalf("GenerateRandomBytes(32) error = %v", err)
	}
	if len(salt) != 32 {
		t.Fatalf("expected 32-byte salt, got %d", len(salt))
	}
	if bytes.Equal(vaultKey, salt) {
		t.Fatal("expected independent random VaultKey and salt")
	}

	// DefaultKDFParams 必须通过参数校验
	if err := crypto.ValidateKDFParams(salt, crypto.DefaultKDFParams); err != nil {
		t.Fatalf("ValidateKDFParams(DefaultKDFParams) error = %v", err)
	}

	const (
		userID     = "550e8400-e29b-41d4-a716-446655440000"
		vaultEpoch = 1
		pass1      = "correct-horse-battery-staple-1"
		pass2      = "new-passphrase-after-rewrap-2"
	)

	wrapped, err := crypto.WrapVaultKey(vaultKey, pass1, salt, crypto.FastTestKDFParams, userID, vaultEpoch)
	if err != nil {
		t.Fatalf("WrapVaultKey() error = %v", err)
	}
	if len(wrapped) != 73 {
		t.Fatalf("expected 73-byte wrapped vault key ([1B ver][24B nonce][48B sealed]), got %d", len(wrapped))
	}
	if wrapped[0] != crypto.CipherVersionV1 {
		t.Fatalf("expected version byte 0x01, got 0x%02x", wrapped[0])
	}

	unwrapped, err := crypto.UnwrapVaultKey(wrapped, pass1, salt, crypto.FastTestKDFParams, userID, vaultEpoch)
	if err != nil {
		t.Fatalf("UnwrapVaultKey() error = %v", err)
	}
	if !bytes.Equal(unwrapped, vaultKey) {
		t.Fatalf("UnwrapVaultKey() mismatch: got %x, want %x", unwrapped, vaultKey)
	}

	// 错误密码拒绝
	if _, err := crypto.UnwrapVaultKey(wrapped, "wrong-passphrase", salt, crypto.FastTestKDFParams, userID, vaultEpoch); err == nil {
		t.Fatal("expected error with wrong passphrase, got nil")
	}
	// 错误 userID（AAD 不匹配）拒绝
	if _, err := crypto.UnwrapVaultKey(wrapped, pass1, salt, crypto.FastTestKDFParams, "other-user-id", vaultEpoch); err == nil {
		t.Fatal("expected error with wrong userID AAD, got nil")
	}
	// 错误 vaultEpoch（AAD 不匹配）拒绝
	if _, err := crypto.UnwrapVaultKey(wrapped, pass1, salt, crypto.FastTestKDFParams, userID, vaultEpoch+1); err == nil {
		t.Fatal("expected error with wrong vaultEpoch AAD, got nil")
	}
	// 篡改版本字节拒绝
	badVer := bytes.Clone(wrapped)
	badVer[0] = 0x02
	if _, err := crypto.UnwrapVaultKey(badVer, pass1, salt, crypto.FastTestKDFParams, userID, vaultEpoch); !errors.Is(err, crypto.ErrUnsupportedVersion) {
		t.Fatalf("expected ErrUnsupportedVersion, got %v", err)
	}

	// 修改同步主密码（新 Salt 重包），底层 VaultKey 完全不变
	salt2, err := crypto.GenerateRandomBytes(crypto.VaultSaltLen)
	if err != nil {
		t.Fatalf("GenerateRandomBytes(32) #2 error = %v", err)
	}
	rewrapped, err := crypto.WrapVaultKey(unwrapped, pass2, salt2, crypto.FastTestKDFParams, userID, vaultEpoch)
	if err != nil {
		t.Fatalf("rewrap WrapVaultKey() error = %v", err)
	}
	if _, err := crypto.UnwrapVaultKey(rewrapped, pass1, salt2, crypto.FastTestKDFParams, userID, vaultEpoch); err == nil {
		t.Fatal("expected old passphrase to fail on rewrapped vault key")
	}
	unwrappedAfterRewrap, err := crypto.UnwrapVaultKey(rewrapped, pass2, salt2, crypto.FastTestKDFParams, userID, vaultEpoch)
	if err != nil {
		t.Fatalf("UnwrapVaultKey(rewrapped) error = %v", err)
	}
	if !bytes.Equal(unwrappedAfterRewrap, vaultKey) {
		t.Fatal("expected underlying VaultKey to remain identical after passphrase rewrap")
	}

	// KDFParams 与 Salt 越界校验
	invalidCases := []struct {
		name   string
		salt   []byte
		params crypto.KDFParams
	}{
		{
			name:   "memory too low",
			salt:   salt,
			params: crypto.KDFParams{Time: 1, MemoryKB: 1024, Threads: 1},
		},
		{
			name:   "memory too high",
			salt:   salt,
			params: crypto.KDFParams{Time: 1, MemoryKB: 1024 * 1024, Threads: 1},
		},
		{
			name:   "time zero",
			salt:   salt,
			params: crypto.KDFParams{Time: 0, MemoryKB: 16384, Threads: 1},
		},
		{
			name:   "time too high",
			salt:   salt,
			params: crypto.KDFParams{Time: 11, MemoryKB: 16384, Threads: 1},
		},
		{
			name:   "threads zero",
			salt:   salt,
			params: crypto.KDFParams{Time: 1, MemoryKB: 16384, Threads: 0},
		},
		{
			name:   "threads too high",
			salt:   salt,
			params: crypto.KDFParams{Time: 1, MemoryKB: 16384, Threads: 16},
		},
		{
			name:   "salt too short",
			salt:   make([]byte, 16),
			params: crypto.FastTestKDFParams,
		},
		{
			name:   "salt too long",
			salt:   make([]byte, 64),
			params: crypto.FastTestKDFParams,
		},
	}

	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			if err := crypto.ValidateKDFParams(tc.salt, tc.params); !errors.Is(err, crypto.ErrInvalidVaultParams) {
				t.Fatalf("ValidateKDFParams(%s) = %v, want ErrInvalidVaultParams", tc.name, err)
			}
			if _, err := crypto.WrapVaultKey(vaultKey, pass1, tc.salt, tc.params, userID, vaultEpoch); !errors.Is(err, crypto.ErrInvalidVaultParams) {
				t.Fatalf("WrapVaultKey(%s) = %v, want ErrInvalidVaultParams", tc.name, err)
			}
			if _, err := crypto.UnwrapVaultKey(wrapped, pass1, tc.salt, tc.params, userID, vaultEpoch); !errors.Is(err, crypto.ErrInvalidVaultParams) {
				t.Fatalf("UnwrapVaultKey(%s) = %v, want ErrInvalidVaultParams", tc.name, err)
			}
		})
	}
}

func TestEntityEnvelope_GzipThresholdAndAAD(t *testing.T) {
	vaultKey, err := crypto.GenerateVaultKey()
	if err != nil {
		t.Fatalf("GenerateVaultKey() error = %v", err)
	}
	kr, err := crypto.NewKeyRing(vaultKey)
	if err != nil {
		t.Fatalf("NewKeyRing() error = %v", err)
	}

	const (
		userID     = "user-123"
		vaultEpoch = 2
		entityType = "clip_item"
		entityID   = "01937b2a-1111-7000-8000-000000000001"
	)

	// 1. 短 JSON (< 512B)：flags == 0x00
	shortJSON := []byte(`{"id":"01937b2a-1111-7000-8000-000000000001","plainText":"hello zero-knowledge sync"}`)
	if len(shortJSON) >= 512 {
		t.Fatalf("expected shortJSON < 512B, got %d", len(shortJSON))
	}
	shortCT, err := kr.SealEntity(userID, vaultEpoch, entityType, entityID, shortJSON)
	if err != nil {
		t.Fatalf("SealEntity(short) error = %v", err)
	}
	if shortCT[0] != crypto.CipherVersionV1 {
		t.Fatalf("expected version 0x01, got 0x%02x", shortCT[0])
	}
	if shortCT[1] != crypto.EntityFlagNone {
		t.Fatalf("expected flags == 0x00 for <512B JSON, got 0x%02x", shortCT[1])
	}
	gotShort, err := kr.OpenEntity(userID, vaultEpoch, entityType, entityID, shortCT)
	if err != nil {
		t.Fatalf("OpenEntity(short) error = %v", err)
	}
	if !bytes.Equal(gotShort, shortJSON) {
		t.Fatalf("OpenEntity(short) mismatch: got %q, want %q", gotShort, shortJSON)
	}

	// 2. 边界 512B 不压缩 (flags == 0x00)，513B 压缩 (flags == 0x01)
	exact512 := bytes.Repeat([]byte("x"), 512)
	ct512, err := kr.SealEntity(userID, vaultEpoch, entityType, entityID, exact512)
	if err != nil {
		t.Fatalf("SealEntity(512B) error = %v", err)
	}
	if ct512[1] != crypto.EntityFlagNone {
		t.Fatalf("expected flags == 0x00 for exact 512B payload, got 0x%02x", ct512[1])
	}
	exact513 := bytes.Repeat([]byte("x"), 513)
	ct513, err := kr.SealEntity(userID, vaultEpoch, entityType, entityID, exact513)
	if err != nil {
		t.Fatalf("SealEntity(513B) error = %v", err)
	}
	if ct513[1] != crypto.EntityFlagGzip {
		t.Fatalf("expected flags == 0x01 for 513B payload, got 0x%02x", ct513[1])
	}

	// 3. 长重复文本 JSON (4KB)：flags == 0x01 且密文长度显著小于明文长度
	longJSON := []byte(fmt.Sprintf(`{"id":%q,"plainText":%q}`, entityID, strings.Repeat("ClipGearE2EESync-", 250)))
	if len(longJSON) < 4096 {
		t.Fatalf("expected >=4KB payload, got %d", len(longJSON))
	}
	longCT, err := kr.SealEntity(userID, vaultEpoch, entityType, entityID, longJSON)
	if err != nil {
		t.Fatalf("SealEntity(long) error = %v", err)
	}
	if longCT[1] != crypto.EntityFlagGzip {
		t.Fatalf("expected flags == 0x01 for 4KB JSON, got 0x%02x", longCT[1])
	}
	if len(longCT) >= len(longJSON)/4 {
		t.Fatalf("expected compressed ciphertext (%dB) to be significantly smaller than plaintext (%dB)", len(longCT), len(longJSON))
	}
	gotLong, err := kr.OpenEntity(userID, vaultEpoch, entityType, entityID, longCT)
	if err != nil {
		t.Fatalf("OpenEntity(long) error = %v", err)
	}
	if !bytes.Equal(gotLong, longJSON) {
		t.Fatal("OpenEntity(long) restored payload mismatch")
	}

	// 4. AAD 篡改校验
	if _, err := kr.OpenEntity("wrong-user", vaultEpoch, entityType, entityID, longCT); err == nil {
		t.Fatal("expected failure on wrong userID")
	}
	if _, err := kr.OpenEntity(userID, vaultEpoch+1, entityType, entityID, longCT); err == nil {
		t.Fatal("expected failure on wrong vaultEpoch")
	}
	if _, err := kr.OpenEntity(userID, vaultEpoch, "collection", entityID, longCT); err == nil {
		t.Fatal("expected failure on wrong entityType")
	}
	if _, err := kr.OpenEntity(userID, vaultEpoch, entityType, "other-id", longCT); err == nil {
		t.Fatal("expected failure on wrong entityID")
	}

	// 5. 篡改密文任一字节（包括 version、flags、nonce、payload、tag）均解密失败
	for _, sample := range [][]byte{shortCT, longCT} {
		for i := range sample {
			tampered := bytes.Clone(sample)
			tampered[i] ^= 0x01
			if _, err := kr.OpenEntity(userID, vaultEpoch, entityType, entityID, tampered); err == nil {
				t.Fatalf("expected OpenEntity to fail when byte %d/%d is tampered", i, len(sample))
			}
		}
	}

	// 6. 压缩炸弹防护 (> 32MB 解压上限)
	bombPlain := bytes.Repeat([]byte("A"), crypto.MaxEntityDecompressedBytes+1024)
	bombCT, err := kr.SealEntity(userID, vaultEpoch, entityType, entityID, bombPlain)
	if err != nil {
		t.Fatalf("SealEntity(bomb) error = %v", err)
	}
	if _, err := kr.OpenEntity(userID, vaultEpoch, entityType, entityID, bombCT); !errors.Is(err, crypto.ErrDecompressedTooLarge) {
		t.Fatalf("expected ErrDecompressedTooLarge for >32MB payload, got %v", err)
	}
}

func TestDeterministicBlob_ConvergentDedupAndTamperCheck(t *testing.T) {
	vaultKey, err := crypto.GenerateVaultKey()
	if err != nil {
		t.Fatalf("GenerateVaultKey() error = %v", err)
	}
	// 模拟设备 A 与设备 B 持有相同 VaultKey 构建各自的 KeyRing
	krA, err := crypto.NewKeyRing(vaultKey)
	if err != nil {
		t.Fatalf("NewKeyRing(A) error = %v", err)
	}
	krB, err := crypto.NewKeyRing(vaultKey)
	if err != nil {
		t.Fatalf("NewKeyRing(B) error = %v", err)
	}

	const (
		userID     = "user-convergent-1"
		vaultEpoch = 1
	)
	rawBytes := []byte("deterministic-png-binary-content-payload-for-convergent-dedup")
	sum := sha256.Sum256(rawBytes)
	plainSHA := hex.EncodeToString(sum[:])

	blobIDA := krA.DeriveBlobID(crypto.BlobKindBlob, plainSHA)
	blobIDB := krB.DeriveBlobID(crypto.BlobKindBlob, plainSHA)
	if len(blobIDA) != 64 || blobIDA != blobIDB {
		t.Fatalf("expected identical 64-hex blobID across devices, got %q vs %q", blobIDA, blobIDB)
	}

	ctA, err := krA.EncryptBlob(userID, vaultEpoch, crypto.BlobKindBlob, plainSHA, rawBytes)
	if err != nil {
		t.Fatalf("krA.EncryptBlob() error = %v", err)
	}
	ctB, err := krB.EncryptBlob(userID, vaultEpoch, crypto.BlobKindBlob, plainSHA, rawBytes)
	if err != nil {
		t.Fatalf("krB.EncryptBlob() error = %v", err)
	}
	wantLen := 1 + len(rawBytes) + 16
	if len(ctA) != wantLen {
		t.Fatalf("expected ciphertext length %d (1 + len + 16), got %d", wantLen, len(ctA))
	}
	if ctA[0] != crypto.CipherVersionV1 {
		t.Fatalf("expected leading version byte 0x01, got 0x%02x", ctA[0])
	}
	if !bytes.Equal(ctA, ctB) {
		t.Fatal("expected deterministic EncryptBlob to produce identical ciphertext on Device A and Device B")
	}

	decrypted, err := krB.DecryptBlob(userID, vaultEpoch, crypto.BlobKindBlob, plainSHA, ctA)
	if err != nil {
		t.Fatalf("krB.DecryptBlob() error = %v", err)
	}
	if !bytes.Equal(decrypted, rawBytes) {
		t.Fatal("DecryptBlob() plaintext mismatch")
	}

	// kind="thumb" 与 kind="blob" 即使明文相同也派生出不同的 blobID 与密文
	thumbID := krA.DeriveBlobID(crypto.BlobKindThumb, plainSHA)
	if thumbID == blobIDA {
		t.Fatal("expected different blobID between kind=thumb and kind=blob")
	}
	thumbCT, err := krA.EncryptBlob(userID, vaultEpoch, crypto.BlobKindThumb, plainSHA, rawBytes)
	if err != nil {
		t.Fatalf("EncryptBlob(thumb) error = %v", err)
	}
	if bytes.Equal(thumbCT, ctA) {
		t.Fatal("expected different ciphertext between kind=thumb and kind=blob")
	}
	if _, err := krB.DecryptBlob(userID, vaultEpoch, crypto.BlobKindThumb, plainSHA, ctA); err == nil {
		t.Fatal("expected cross-kind decryption to fail")
	}

	// AAD 与密文篡改校验
	if _, err := krB.DecryptBlob("other-user", vaultEpoch, crypto.BlobKindBlob, plainSHA, ctA); err == nil {
		t.Fatal("expected DecryptBlob to fail with wrong userID")
	}
	if _, err := krB.DecryptBlob(userID, vaultEpoch+1, crypto.BlobKindBlob, plainSHA, ctA); err == nil {
		t.Fatal("expected DecryptBlob to fail with wrong vaultEpoch")
	}
	tamperedBlob := bytes.Clone(ctA)
	tamperedBlob[len(tamperedBlob)-1] ^= 0xff
	if _, err := krB.DecryptBlob(userID, vaultEpoch, crypto.BlobKindBlob, plainSHA, tamperedBlob); err == nil {
		t.Fatal("expected DecryptBlob to fail when AEAD tag is tampered")
	}

	// 双重完整性校验：即便 AEAD Tag 与 AAD 通过，若解密后实际明文 SHA-256 与预期 plainSHA256 不符也必须拒绝
	otherBytes := []byte("forged-content-under-claimed-sha256")
	forgedCT, err := krA.EncryptBlob(userID, vaultEpoch, crypto.BlobKindBlob, plainSHA, otherBytes)
	if err != nil {
		t.Fatalf("EncryptBlob(forged) error = %v", err)
	}
	if _, err := krB.DecryptBlob(userID, vaultEpoch, crypto.BlobKindBlob, plainSHA, forgedCT); !errors.Is(err, crypto.ErrBlobHashMismatch) {
		t.Fatalf("expected ErrBlobHashMismatch when decrypted content SHA-256 mismatches expected plainSHA256, got %v", err)
	}
}

func TestKeyRing_ConcurrentRaceSafety(t *testing.T) {
	vaultKey, err := crypto.GenerateVaultKey()
	if err != nil {
		t.Fatalf("GenerateVaultKey() error = %v", err)
	}
	kr, err := crypto.NewKeyRing(vaultKey)
	if err != nil {
		t.Fatalf("NewKeyRing() error = %v", err)
	}

	raw := []byte("concurrent-blob-payload")
	sum := sha256.Sum256(raw)
	plainSHA := hex.EncodeToString(sum[:])
	entityJSON := []byte(`{"id":"c1","name":"Concurrent"}`)

	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			entityID := fmt.Sprintf("col-%d", id)
			ct, err := kr.SealEntity("u1", 1, "collection", entityID, entityJSON)
			if err != nil {
				t.Errorf("SealEntity error: %v", err)
				return
			}
			pt, err := kr.OpenEntity("u1", 1, "collection", entityID, ct)
			if err != nil || !bytes.Equal(pt, entityJSON) {
				t.Errorf("OpenEntity mismatch: err=%v", err)
				return
			}
			_ = kr.DeriveBlobID(crypto.BlobKindBlob, plainSHA)
			bct, err := kr.EncryptBlob("u1", 1, crypto.BlobKindBlob, plainSHA, raw)
			if err != nil {
				t.Errorf("EncryptBlob error: %v", err)
				return
			}
			bpt, err := kr.DecryptBlob("u1", 1, crypto.BlobKindBlob, plainSHA, bct)
			if err != nil || !bytes.Equal(bpt, raw) {
				t.Errorf("DecryptBlob mismatch: err=%v", err)
			}
		}(g)
	}
	wg.Wait()
}

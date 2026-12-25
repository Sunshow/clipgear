package crypto

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math"
	"strconv"

	"golang.org/x/crypto/chacha20poly1305"
)

const (
	EntityCompressThreshold    = 512
	MaxEntityDecompressedBytes = 32 * 1024 * 1024

	EntityFlagNone byte = 0x00
	EntityFlagGzip byte = 0x01

	EntityDEKLen = 32
	BlobDEKLen   = 32

	// EntityHeaderLenV2 = [0x02 (1B)] || [flags (1B)] || [keyGen uint32 BE (4B)] || [wrapNonce (24B)] || [sealed 32B EntityDEK + 16B Tag (48B)] = 78B
	EntityHeaderPrefixLenV2 = 1 + 1 + 4 + chacha20poly1305.NonceSizeX
	EntityHeaderLenV2       = EntityHeaderPrefixLenV2 + EntityDEKLen + chacha20poly1305.Overhead // 78B
	EntityMinBodyLenV2      = chacha20poly1305.NonceSizeX + chacha20poly1305.Overhead            // 40B

	// BlobHeaderLenV2 = [0x02 (1B)] || [randomNonce (24B)] = 25B
	BlobHeaderLenV2 = 1 + chacha20poly1305.NonceSizeX
)

var (
	ErrInvalidBlobDEK    = errors.New("invalid blob dek length")
	ErrInvalidEntityHash = errors.New("invalid entity body sha256 length")
)

func entityAAD(userID string, epoch int, entityType, entityID string) []byte {
	return []byte("clipgear:entity:v1:" + userID + ":" + strconv.Itoa(epoch) + ":" + entityType + ":" + entityID)
}

func entityHeaderAADv2(userID string, epoch, keyGen int, entityType, entityID string, flags byte, bodySHA256 []byte) []byte {
	return []byte(
		"clipgear:entity-hdr:v2:" +
			userID + ":" +
			strconv.Itoa(epoch) + ":" +
			strconv.Itoa(keyGen) + ":" +
			entityType + ":" +
			entityID + ":" +
			strconv.Itoa(int(flags)) + ":" +
			hex.EncodeToString(bodySHA256),
	)
}

func entityBodyAADv2(userID string, epoch int, entityType, entityID string, flags byte) []byte {
	return []byte(
		"clipgear:entity-body:v2:" +
			userID + ":" +
			strconv.Itoa(epoch) + ":" +
			entityType + ":" +
			entityID + ":" +
			strconv.Itoa(int(flags)),
	)
}

func blobAAD(userID string, epoch int, kind, plainSHA256 string) []byte {
	return []byte("clipgear:blob:v1:" + userID + ":" + strconv.Itoa(epoch) + ":" + kind + ":" + plainSHA256)
}

func blobAADv2(userID string, epoch int, kind, blobID, plainSHA256 string) []byte {
	return []byte("clipgear:blob:v2:" + userID + ":" + strconv.Itoa(epoch) + ":" + kind + ":" + blobID + ":" + plainSHA256)
}

func compressEntityPayload(plainJSON []byte) (payload []byte, flags byte, err error) {
	flags = EntityFlagNone
	payload = plainJSON
	if len(plainJSON) > EntityCompressThreshold {
		var buf bytes.Buffer
		gz := gzip.NewWriter(&buf)
		if _, err := gz.Write(plainJSON); err != nil {
			_ = gz.Close()
			return nil, 0, fmt.Errorf("gzip write entity payload: %w", err)
		}
		if err := gz.Close(); err != nil {
			return nil, 0, fmt.Errorf("gzip close entity payload: %w", err)
		}
		payload = buf.Bytes()
		flags = EntityFlagGzip
	}
	return payload, flags, nil
}

func decompressEntityPayload(flags byte, decrypted []byte) ([]byte, error) {
	if flags == EntityFlagGzip {
		gzReader, err := gzip.NewReader(bytes.NewReader(decrypted))
		if err != nil {
			return nil, fmt.Errorf("%w: invalid gzip header: %v", ErrDecryptionFailed, err)
		}
		defer gzReader.Close()

		limited := io.LimitReader(gzReader, MaxEntityDecompressedBytes+1)
		plain, err := io.ReadAll(limited)
		if err != nil {
			return nil, fmt.Errorf("%w: gzip decompress failed: %v", ErrDecryptionFailed, err)
		}
		if len(plain) > MaxEntityDecompressedBytes {
			return nil, ErrDecompressedTooLarge
		}
		if err := gzReader.Close(); err != nil {
			return nil, fmt.Errorf("%w: gzip close failed: %v", ErrDecryptionFailed, err)
		}
		return plain, nil
	}

	// 防御 flags 字节从 0x01 篡改为 0x00 后把 gzip 二进制流当明文 JSON 返回
	if len(decrypted) >= 2 && decrypted[0] == 0x1f && decrypted[1] == 0x8b {
		return nil, ErrInvalidEntityFlags
	}
	if decrypted == nil {
		return []byte{}, nil
	}
	return decrypted, nil
}

func (kr *KeyRing) SealEntity(userID string, epoch int, entityType, entityID string, plainJSON []byte) ([]byte, error) {
	payload, flags, err := compressEntityPayload(plainJSON)
	if err != nil {
		return nil, err
	}

	kr.mu.RLock()
	destroyed := kr.destroyed
	fs := kr.forwardSecure
	keyGen := kr.keyGen
	genAEAD := kr.curGenAEAD
	v1AEAD := kr.entityAEAD
	kr.mu.RUnlock()

	if destroyed {
		return nil, ErrKeyRingDestroyed
	}

	if !fs {
		nonce, err := GenerateRandomBytes(chacha20poly1305.NonceSizeX)
		if err != nil {
			return nil, err
		}
		headerLen := 2 + chacha20poly1305.NonceSizeX
		out := make([]byte, headerLen, headerLen+len(payload)+chacha20poly1305.Overhead)
		out[0] = CipherVersionV1
		out[1] = flags
		copy(out[2:], nonce)
		return v1AEAD.Seal(out, nonce, payload, entityAAD(userID, epoch, entityType, entityID)), nil
	}

	if keyGen < 1 || keyGen > math.MaxUint32 {
		return nil, ErrInvalidKeyGen
	}

	entityDEK, err := GenerateRandomBytes(EntityDEKLen)
	if err != nil {
		return nil, err
	}
	defer ZeroBytes(entityDEK)

	bodyAEAD, err := chacha20poly1305.NewX(entityDEK)
	if err != nil {
		return nil, fmt.Errorf("init entity body aead: %w", err)
	}
	bodyNonce, err := GenerateRandomBytes(chacha20poly1305.NonceSizeX)
	if err != nil {
		return nil, err
	}
	body := make([]byte, chacha20poly1305.NonceSizeX, chacha20poly1305.NonceSizeX+len(payload)+chacha20poly1305.Overhead)
	copy(body, bodyNonce)
	body = bodyAEAD.Seal(body, bodyNonce, payload, entityBodyAADv2(userID, epoch, entityType, entityID, flags))
	bodySHA := sha256.Sum256(body)

	wrapNonce, err := GenerateRandomBytes(chacha20poly1305.NonceSizeX)
	if err != nil {
		return nil, err
	}
	header := make([]byte, EntityHeaderPrefixLenV2, EntityHeaderLenV2+len(body))
	header[0] = CipherVersionV2
	header[1] = flags
	binary.BigEndian.PutUint32(header[2:6], uint32(keyGen))
	copy(header[6:EntityHeaderPrefixLenV2], wrapNonce)

	envelope := genAEAD.Seal(header, wrapNonce, entityDEK, entityHeaderAADv2(userID, epoch, keyGen, entityType, entityID, flags, bodySHA[:]))
	envelope = append(envelope, body...)
	return envelope, nil
}

func (kr *KeyRing) OpenEntity(userID string, epoch int, entityType, entityID string, envelope []byte) ([]byte, error) {
	if len(envelope) == 0 {
		return nil, ErrCiphertextTooShort
	}

	kr.mu.RLock()
	destroyed := kr.destroyed
	fs := kr.forwardSecure
	v1AEAD := kr.entityAEAD
	kr.mu.RUnlock()

	if destroyed {
		return nil, ErrKeyRingDestroyed
	}

	switch envelope[0] {
	case CipherVersionV1:
		if fs {
			return nil, ErrUnsupportedVersion
		}
		minLen := 2 + chacha20poly1305.NonceSizeX + chacha20poly1305.Overhead
		if len(envelope) < minLen {
			return nil, ErrCiphertextTooShort
		}
		flags := envelope[1]
		if flags != EntityFlagNone && flags != EntityFlagGzip {
			return nil, ErrInvalidEntityFlags
		}
		nonce := envelope[2 : 2+chacha20poly1305.NonceSizeX]
		ciphertext := envelope[2+chacha20poly1305.NonceSizeX:]
		decrypted, err := v1AEAD.Open(nil, nonce, ciphertext, entityAAD(userID, epoch, entityType, entityID))
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrDecryptionFailed, err)
		}
		return decompressEntityPayload(flags, decrypted)

	case CipherVersionV2:
		if !fs {
			return nil, ErrUnsupportedVersion
		}
		if len(envelope) < EntityHeaderLenV2+EntityMinBodyLenV2 {
			return nil, ErrCiphertextTooShort
		}
		flags, headerKeyGen, err := InspectEntityHeaderV2(envelope[:EntityHeaderLenV2])
		if err != nil {
			return nil, err
		}

		genAEAD, err := kr.aeadForGen(headerKeyGen)
		if err != nil {
			return nil, err
		}

		header := envelope[:EntityHeaderLenV2]
		body := envelope[EntityHeaderLenV2:]
		bodySHA := sha256.Sum256(body)

		wrapNonce := header[6:EntityHeaderPrefixLenV2]
		sealedDEK := header[EntityHeaderPrefixLenV2:EntityHeaderLenV2]
		entityDEK, err := genAEAD.Open(nil, wrapNonce, sealedDEK, entityHeaderAADv2(userID, epoch, headerKeyGen, entityType, entityID, flags, bodySHA[:]))
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrDecryptionFailed, err)
		}
		defer ZeroBytes(entityDEK)
		if len(entityDEK) != EntityDEKLen {
			return nil, ErrDecryptionFailed
		}

		bodyAEAD, err := chacha20poly1305.NewX(entityDEK)
		if err != nil {
			return nil, fmt.Errorf("init entity body aead: %w", err)
		}
		bodyNonce := body[:chacha20poly1305.NonceSizeX]
		sealedPayload := body[chacha20poly1305.NonceSizeX:]
		decrypted, err := bodyAEAD.Open(nil, bodyNonce, sealedPayload, entityBodyAADv2(userID, epoch, entityType, entityID, flags))
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrDecryptionFailed, err)
		}
		return decompressEntityPayload(flags, decrypted)

	default:
		return nil, ErrUnsupportedVersion
	}
}

// InspectEntityHeaderV2 校验并提取 78 字节 v2 实体信封头中的压缩标志位与棘轮密钥代数。
func InspectEntityHeaderV2(header []byte) (flags byte, keyGen int, err error) {
	if len(header) < EntityHeaderLenV2 {
		return 0, 0, ErrCiphertextTooShort
	}
	if header[0] != CipherVersionV2 {
		return 0, 0, ErrUnsupportedVersion
	}
	flags = header[1]
	if flags != EntityFlagNone && flags != EntityFlagGzip {
		return 0, 0, ErrInvalidEntityFlags
	}
	rawGen := binary.BigEndian.Uint32(header[2:6])
	if rawGen < 1 || rawGen > math.MaxInt32 {
		return 0, 0, ErrInvalidKeyGen
	}
	return flags, int(rawGen), nil
}

// SplitEntityEnvelopeV2 将完整 v2 实体密文拆分为 78 字节 DEK 头部、不可变载荷体及其 SHA-256 摘要，便于服务端分离存储实现 O(1) 零载荷拷贝棘轮重包。
func SplitEntityEnvelopeV2(envelope []byte) (header []byte, body []byte, bodySHA256 []byte, keyGen int, err error) {
	if len(envelope) == 0 {
		return nil, nil, nil, 0, ErrCiphertextTooShort
	}
	if envelope[0] != CipherVersionV2 {
		return nil, nil, nil, 0, ErrUnsupportedVersion
	}
	if len(envelope) < EntityHeaderLenV2+EntityMinBodyLenV2 {
		return nil, nil, nil, 0, ErrCiphertextTooShort
	}
	_, keyGen, err = InspectEntityHeaderV2(envelope[:EntityHeaderLenV2])
	if err != nil {
		return nil, nil, nil, 0, err
	}
	header = bytes.Clone(envelope[:EntityHeaderLenV2])
	body = bytes.Clone(envelope[EntityHeaderLenV2:])
	sum := sha256.Sum256(body)
	return header, body, sum[:], keyGen, nil
}

// RewrapEntityHeaderV2 在不下载、不解密实体载荷 Body 的前提下，将 78 字节 v2 信封头中的 EntityDEK 重包至新棘轮代数 targetKeyGen，并立即擦除明文 EntityDEK。
func (kr *KeyRing) RewrapEntityHeaderV2(
	userID string,
	epoch int,
	entityType, entityID string,
	oldHeader, bodySHA256 []byte,
	targetKeyGen int,
) ([]byte, error) {
	if len(oldHeader) != EntityHeaderLenV2 {
		return nil, ErrCiphertextTooShort
	}
	if len(bodySHA256) != sha256.Size {
		return nil, ErrInvalidEntityHash
	}
	flags, oldKeyGen, err := InspectEntityHeaderV2(oldHeader)
	if err != nil {
		return nil, err
	}
	if targetKeyGen < 1 || targetKeyGen > math.MaxInt32 || targetKeyGen < oldKeyGen {
		return nil, ErrInvalidKeyGen
	}

	oldGenAEAD, err := kr.aeadForGen(oldKeyGen)
	if err != nil {
		return nil, err
	}
	targetGenAEAD, err := kr.aeadForGen(targetKeyGen)
	if err != nil {
		return nil, err
	}

	wrapNonce := oldHeader[6:EntityHeaderPrefixLenV2]
	sealedDEK := oldHeader[EntityHeaderPrefixLenV2:EntityHeaderLenV2]
	entityDEK, err := oldGenAEAD.Open(nil, wrapNonce, sealedDEK, entityHeaderAADv2(userID, epoch, oldKeyGen, entityType, entityID, flags, bodySHA256))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrDecryptionFailed, err)
	}
	defer ZeroBytes(entityDEK)
	if len(entityDEK) != EntityDEKLen {
		return nil, ErrDecryptionFailed
	}

	newNonce, err := GenerateRandomBytes(chacha20poly1305.NonceSizeX)
	if err != nil {
		return nil, err
	}
	out := make([]byte, EntityHeaderPrefixLenV2, EntityHeaderLenV2)
	out[0] = CipherVersionV2
	out[1] = flags
	binary.BigEndian.PutUint32(out[2:6], uint32(targetKeyGen))
	copy(out[6:EntityHeaderPrefixLenV2], newNonce)
	return targetGenAEAD.Seal(out, newNonce, entityDEK, entityHeaderAADv2(userID, epoch, targetKeyGen, entityType, entityID, flags, bodySHA256)), nil
}

// GenerateBlobCredentials 为 v2 前向安全大对象生成随机盲化 blobID（64 位小写 hex）与独立随机 32 字节 BlobDEK。
func GenerateBlobCredentials() (blobID string, blobDEK []byte, err error) {
	rawID, err := GenerateRandomBytes(32)
	if err != nil {
		return "", nil, err
	}
	dek, err := GenerateRandomBytes(BlobDEKLen)
	if err != nil {
		return "", nil, err
	}
	return hex.EncodeToString(rawID), dek, nil
}

// EncryptBlobWithDEK 使用每对象独立随机 BlobDEK 与随机 24B Nonce 加密大对象（v2 格式：[0x02][24B nonce][sealed + 16B tag]）。
// BlobDEK 仅封装于所属实体的 v2 前向安全信封内：实体删除并完成棘轮演进后，即便攻击者截获对象存储密文亦永久无法还原明文。
func EncryptBlobWithDEK(blobDEK []byte, userID string, epoch int, kind, plainSHA256, blobID string, rawBytes []byte) ([]byte, error) {
	if len(blobDEK) != BlobDEKLen {
		return nil, ErrInvalidBlobDEK
	}
	if kind != BlobKindThumb && kind != BlobKindBlob {
		return nil, ErrInvalidBlobKind
	}
	if plainSHA256 == "" || blobID == "" {
		return nil, errors.New("plain sha256 and blobID must not be empty")
	}

	aead, err := chacha20poly1305.NewX(blobDEK)
	if err != nil {
		return nil, fmt.Errorf("init v2 blob aead: %w", err)
	}
	nonce, err := GenerateRandomBytes(chacha20poly1305.NonceSizeX)
	if err != nil {
		return nil, err
	}

	out := make([]byte, BlobHeaderLenV2, BlobHeaderLenV2+len(rawBytes)+chacha20poly1305.Overhead)
	out[0] = CipherVersionV2
	copy(out[1:BlobHeaderLenV2], nonce)
	return aead.Seal(out, nonce, rawBytes, blobAADv2(userID, epoch, kind, blobID, plainSHA256)), nil
}

// DecryptBlobWithDEK 解密 v2 随机 DEK 加密对象，并执行 Poly1305 认证与明文 SHA-256 双重完整性校验。
func DecryptBlobWithDEK(blobDEK []byte, userID string, epoch int, kind, expectedPlainSHA256, blobID string, ciphertext []byte) ([]byte, error) {
	if len(blobDEK) != BlobDEKLen {
		return nil, ErrInvalidBlobDEK
	}
	if kind != BlobKindThumb && kind != BlobKindBlob {
		return nil, ErrInvalidBlobKind
	}
	if expectedPlainSHA256 == "" || blobID == "" {
		return nil, errors.New("expected plain sha256 and blobID must not be empty")
	}
	if len(ciphertext) == 0 {
		return nil, ErrCiphertextTooShort
	}
	if ciphertext[0] != CipherVersionV2 {
		return nil, ErrUnsupportedVersion
	}
	if len(ciphertext) < BlobHeaderLenV2+chacha20poly1305.Overhead {
		return nil, ErrCiphertextTooShort
	}

	aead, err := chacha20poly1305.NewX(blobDEK)
	if err != nil {
		return nil, fmt.Errorf("init v2 blob aead: %w", err)
	}
	nonce := ciphertext[1:BlobHeaderLenV2]
	plain, err := aead.Open(nil, nonce, ciphertext[BlobHeaderLenV2:], blobAADv2(userID, epoch, kind, blobID, expectedPlainSHA256))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrDecryptionFailed, err)
	}
	if plain == nil {
		plain = []byte{}
	}

	sum := sha256.Sum256(plain)
	if hex.EncodeToString(sum[:]) != expectedPlainSHA256 {
		ZeroBytes(plain)
		return nil, ErrBlobHashMismatch
	}
	return plain, nil
}

func (kr *KeyRing) EncryptBlob(userID string, epoch int, kind, plainSHA256 string, rawBytes []byte) ([]byte, error) {
	key, nonce, err := kr.DeriveBlobKeyAndNonce(kind, plainSHA256)
	if err != nil {
		return nil, err
	}
	defer ZeroBytes(key)
	defer ZeroBytes(nonce)

	aead, err := chacha20poly1305.NewX(key)
	if err != nil {
		return nil, fmt.Errorf("init blob aead: %w", err)
	}

	out := make([]byte, 1, 1+len(rawBytes)+chacha20poly1305.Overhead)
	out[0] = CipherVersionV1
	return aead.Seal(out, nonce, rawBytes, blobAAD(userID, epoch, kind, plainSHA256)), nil
}

func (kr *KeyRing) DecryptBlob(userID string, epoch int, kind, expectedPlainSHA256 string, ciphertext []byte) ([]byte, error) {
	if len(ciphertext) == 0 {
		return nil, ErrCiphertextTooShort
	}
	if ciphertext[0] != CipherVersionV1 {
		return nil, ErrUnsupportedVersion
	}
	if len(ciphertext) < 1+chacha20poly1305.Overhead {
		return nil, ErrCiphertextTooShort
	}

	key, nonce, err := kr.DeriveBlobKeyAndNonce(kind, expectedPlainSHA256)
	if err != nil {
		return nil, err
	}
	defer ZeroBytes(key)
	defer ZeroBytes(nonce)

	aead, err := chacha20poly1305.NewX(key)
	if err != nil {
		return nil, fmt.Errorf("init blob aead: %w", err)
	}

	plain, err := aead.Open(nil, nonce, ciphertext[1:], blobAAD(userID, epoch, kind, expectedPlainSHA256))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrDecryptionFailed, err)
	}
	if plain == nil {
		plain = []byte{}
	}

	sum := sha256.Sum256(plain)
	if hex.EncodeToString(sum[:]) != expectedPlainSHA256 {
		return nil, ErrBlobHashMismatch
	}
	return plain, nil
}

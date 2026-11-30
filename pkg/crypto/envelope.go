package crypto

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"strconv"

	"golang.org/x/crypto/chacha20poly1305"
)

const (
	EntityCompressThreshold    = 512
	MaxEntityDecompressedBytes = 32 * 1024 * 1024

	EntityFlagNone byte = 0x00
	EntityFlagGzip byte = 0x01
)

func entityAAD(userID string, epoch int, entityType, entityID string) []byte {
	return []byte("clipgear:entity:v1:" + userID + ":" + strconv.Itoa(epoch) + ":" + entityType + ":" + entityID)
}

func blobAAD(userID string, epoch int, kind, plainSHA256 string) []byte {
	return []byte("clipgear:blob:v1:" + userID + ":" + strconv.Itoa(epoch) + ":" + kind + ":" + plainSHA256)
}

func (kr *KeyRing) SealEntity(userID string, epoch int, entityType, entityID string, plainJSON []byte) ([]byte, error) {
	flags := EntityFlagNone
	payload := plainJSON

	if len(plainJSON) > EntityCompressThreshold {
		var buf bytes.Buffer
		gz := gzip.NewWriter(&buf)
		if _, err := gz.Write(plainJSON); err != nil {
			_ = gz.Close()
			return nil, fmt.Errorf("gzip write entity payload: %w", err)
		}
		if err := gz.Close(); err != nil {
			return nil, fmt.Errorf("gzip close entity payload: %w", err)
		}
		payload = buf.Bytes()
		flags = EntityFlagGzip
	}

	nonce, err := GenerateRandomBytes(chacha20poly1305.NonceSizeX)
	if err != nil {
		return nil, err
	}

	headerLen := 2 + chacha20poly1305.NonceSizeX
	out := make([]byte, headerLen, headerLen+len(payload)+chacha20poly1305.Overhead)
	out[0] = CipherVersionV1
	out[1] = flags
	copy(out[2:], nonce)

	return kr.entityAEAD.Seal(out, nonce, payload, entityAAD(userID, epoch, entityType, entityID)), nil
}

func (kr *KeyRing) OpenEntity(userID string, epoch int, entityType, entityID string, envelope []byte) ([]byte, error) {
	minLen := 2 + chacha20poly1305.NonceSizeX + chacha20poly1305.Overhead
	if len(envelope) == 0 {
		return nil, ErrCiphertextTooShort
	}
	if envelope[0] != CipherVersionV1 {
		return nil, ErrUnsupportedVersion
	}
	if len(envelope) < minLen {
		return nil, ErrCiphertextTooShort
	}

	flags := envelope[1]
	if flags != EntityFlagNone && flags != EntityFlagGzip {
		return nil, ErrInvalidEntityFlags
	}

	nonce := envelope[2 : 2+chacha20poly1305.NonceSizeX]
	ciphertext := envelope[2+chacha20poly1305.NonceSizeX:]
	decrypted, err := kr.entityAEAD.Open(nil, nonce, ciphertext, entityAAD(userID, epoch, entityType, entityID))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrDecryptionFailed, err)
	}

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

func (kr *KeyRing) EncryptBlob(userID string, epoch int, kind, plainSHA256 string, rawBytes []byte) ([]byte, error) {
	key, nonce, err := kr.DeriveBlobKeyAndNonce(kind, plainSHA256)
	if err != nil {
		return nil, err
	}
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

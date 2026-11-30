package crypto

import (
	"bytes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"strconv"

	"golang.org/x/crypto/argon2"
	"golang.org/x/crypto/chacha20poly1305"
	"golang.org/x/crypto/hkdf"
)

const (
	CipherVersionV1 byte = 0x01

	VaultKeyLen        = 32
	VaultSaltLen       = 32
	WrappedVaultKeyLen = 1 + chacha20poly1305.NonceSizeX + VaultKeyLen + chacha20poly1305.Overhead // 73B

	MinKDFTime     = 1
	MaxKDFTime     = 10
	MinKDFMemoryKB = 16 * 1024
	MaxKDFMemoryKB = 256 * 1024
	MinKDFThreads  = 1
	MaxKDFThreads  = 8

	BlobKindThumb = "thumb"
	BlobKindBlob  = "blob"
)

var (
	ErrInvalidVaultParams   = errors.New("invalid vault kdf parameters")
	ErrEmptyPassphrase      = errors.New("sync passphrase must not be empty")
	ErrInvalidVaultKey      = errors.New("invalid vault key length")
	ErrUnsupportedVersion   = errors.New("unsupported ciphertext version")
	ErrCiphertextTooShort   = errors.New("ciphertext too short")
	ErrDecryptionFailed     = errors.New("ciphertext authentication failed")
	ErrInvalidEntityFlags   = errors.New("invalid entity envelope flags")
	ErrDecompressedTooLarge = errors.New("decompressed entity payload exceeds limit")
	ErrInvalidBlobKind      = errors.New("invalid blob kind")
	ErrBlobHashMismatch     = errors.New("decrypted blob sha256 mismatch")
)

type KDFParams struct {
	Time     int `json:"kdfTime"`
	MemoryKB int `json:"kdfMemoryKB"`
	Threads  int `json:"kdfThreads"`
}

var (
	DefaultKDFParams  = KDFParams{Time: 3, MemoryKB: 65536, Threads: 4}
	FastTestKDFParams = KDFParams{Time: 1, MemoryKB: 16384, Threads: 1}
)

func ValidateKDFParams(salt []byte, p KDFParams) error {
	if len(salt) != VaultSaltLen {
		return ErrInvalidVaultParams
	}
	if p.Time < MinKDFTime || p.Time > MaxKDFTime {
		return ErrInvalidVaultParams
	}
	if p.MemoryKB < MinKDFMemoryKB || p.MemoryKB > MaxKDFMemoryKB {
		return ErrInvalidVaultParams
	}
	if p.Threads < MinKDFThreads || p.Threads > MaxKDFThreads {
		return ErrInvalidVaultParams
	}
	return nil
}

func GenerateRandomBytes(n int) ([]byte, error) {
	if n < 0 {
		return nil, errors.New("negative random byte length")
	}
	buf := make([]byte, n)
	if _, err := io.ReadFull(rand.Reader, buf); err != nil {
		return nil, fmt.Errorf("read random bytes: %w", err)
	}
	return buf, nil
}

func GenerateVaultKey() ([]byte, error) {
	return GenerateRandomBytes(VaultKeyLen)
}

func vaultAAD(userID string, epoch int) []byte {
	return []byte("clipgear:vault:v1:" + userID + ":" + strconv.Itoa(epoch))
}

func deriveKEK(passphrase string, salt []byte, p KDFParams) []byte {
	return argon2.IDKey(
		[]byte(passphrase),
		salt,
		uint32(p.Time),
		uint32(p.MemoryKB),
		uint8(p.Threads),
		VaultKeyLen,
	)
}

func WrapVaultKey(vaultKey []byte, passphrase string, salt []byte, params KDFParams, userID string, epoch int) ([]byte, error) {
	if len(vaultKey) != VaultKeyLen {
		return nil, ErrInvalidVaultKey
	}
	if err := ValidateKDFParams(salt, params); err != nil {
		return nil, err
	}
	if passphrase == "" {
		return nil, ErrEmptyPassphrase
	}

	kek := deriveKEK(passphrase, salt, params)
	aead, err := chacha20poly1305.NewX(kek)
	if err != nil {
		return nil, fmt.Errorf("init vault aead: %w", err)
	}
	nonce, err := GenerateRandomBytes(chacha20poly1305.NonceSizeX)
	if err != nil {
		return nil, err
	}

	out := make([]byte, 1+chacha20poly1305.NonceSizeX, WrappedVaultKeyLen)
	out[0] = CipherVersionV1
	copy(out[1:], nonce)
	return aead.Seal(out, nonce, vaultKey, vaultAAD(userID, epoch)), nil
}

func UnwrapVaultKey(wrapped []byte, passphrase string, salt []byte, params KDFParams, userID string, epoch int) ([]byte, error) {
	if err := ValidateKDFParams(salt, params); err != nil {
		return nil, err
	}
	if passphrase == "" {
		return nil, ErrEmptyPassphrase
	}
	if len(wrapped) == 0 {
		return nil, ErrCiphertextTooShort
	}
	if wrapped[0] != CipherVersionV1 {
		return nil, ErrUnsupportedVersion
	}
	if len(wrapped) != WrappedVaultKeyLen {
		return nil, ErrCiphertextTooShort
	}

	kek := deriveKEK(passphrase, salt, params)
	aead, err := chacha20poly1305.NewX(kek)
	if err != nil {
		return nil, fmt.Errorf("init vault aead: %w", err)
	}

	nonce := wrapped[1 : 1+chacha20poly1305.NonceSizeX]
	ciphertext := wrapped[1+chacha20poly1305.NonceSizeX:]
	plain, err := aead.Open(nil, nonce, ciphertext, vaultAAD(userID, epoch))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrDecryptionFailed, err)
	}
	if len(plain) != VaultKeyLen {
		return nil, ErrInvalidVaultKey
	}
	return plain, nil
}

type KeyRing struct {
	vaultKey     []byte
	entityAEAD   cipher.AEAD
	blindHMACKey []byte
}

func NewKeyRing(vaultKey []byte) (*KeyRing, error) {
	if len(vaultKey) != VaultKeyLen {
		return nil, ErrInvalidVaultKey
	}
	vk := bytes.Clone(vaultKey)

	entityKey, err := hkdfExpand(vk, "clipgear:entity-aead:v1", chacha20poly1305.KeySize)
	if err != nil {
		return nil, err
	}
	entityAEAD, err := chacha20poly1305.NewX(entityKey)
	if err != nil {
		return nil, fmt.Errorf("init entity aead: %w", err)
	}

	blindKey, err := hkdfExpand(vk, "clipgear:blind-hmac:v1", sha256.Size)
	if err != nil {
		return nil, err
	}

	return &KeyRing{
		vaultKey:     vk,
		entityAEAD:   entityAEAD,
		blindHMACKey: blindKey,
	}, nil
}

func (kr *KeyRing) VaultKey() []byte {
	return bytes.Clone(kr.vaultKey)
}

func (kr *KeyRing) DeriveBlobID(kind, plainSHA256 string) string {
	mac := hmac.New(sha256.New, kr.blindHMACKey)
	mac.Write([]byte("blob-id:v1:" + kind + ":" + plainSHA256))
	return hex.EncodeToString(mac.Sum(nil))
}

func (kr *KeyRing) DeriveBlobKeyAndNonce(kind, plainSHA256 string) (key []byte, nonce []byte, err error) {
	if kind != BlobKindThumb && kind != BlobKindBlob {
		return nil, nil, ErrInvalidBlobKind
	}
	if plainSHA256 == "" {
		return nil, nil, errors.New("plain sha256 must not be empty")
	}
	key, err = hkdfExpand(kr.vaultKey, "clipgear:blob-key:v1:"+kind+":"+plainSHA256, chacha20poly1305.KeySize)
	if err != nil {
		return nil, nil, err
	}
	nonce, err = hkdfExpand(kr.vaultKey, "clipgear:blob-nonce:v1:"+kind+":"+plainSHA256, chacha20poly1305.NonceSizeX)
	if err != nil {
		return nil, nil, err
	}
	return key, nonce, nil
}

func hkdfExpand(secret []byte, info string, length int) ([]byte, error) {
	r := hkdf.New(sha256.New, secret, nil, []byte(info))
	out := make([]byte, length)
	if _, err := io.ReadFull(r, out); err != nil {
		return nil, fmt.Errorf("hkdf expand %q: %w", info, err)
	}
	return out, nil
}

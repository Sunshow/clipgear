package crypto

import (
	"bytes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"strconv"
	"sync"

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

	MaxRatchetJump = 10000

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

	ErrKeyGenExpired       = errors.New("ratchet key generation has been erased for forward secrecy")
	ErrInvalidKeyGen       = errors.New("invalid ratchet key generation")
	ErrRatchetJumpTooLarge = errors.New("ratchet key generation jump exceeds safety limit")
	ErrKeyRingDestroyed    = errors.New("keyring has been destroyed")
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

func vaultIdentityAAD(userID string, epoch int, vaultPub []byte) []byte {
	return []byte("clipgear:vault-id:v2:" + userID + ":" + strconv.Itoa(epoch) + ":" + hex.EncodeToString(vaultPub))
}

func vaultChainAAD(userID string, epoch, keyGen int) []byte {
	return []byte("clipgear:vault-chain:v2:" + userID + ":" + strconv.Itoa(epoch) + ":" + strconv.Itoa(keyGen))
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
	defer ZeroBytes(kek)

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
	defer ZeroBytes(kek)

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
		ZeroBytes(plain)
		return nil, ErrInvalidVaultKey
	}
	return plain, nil
}

// WrapVaultIdentityKey 使用同步主密码派生的 KEK 包裹 v2 保险库 X25519 私钥（73B，首字节 0x02），并在返回前擦除 KEK。
func WrapVaultIdentityKey(vaultPriv, vaultPub []byte, passphrase string, salt []byte, params KDFParams, userID string, epoch int) ([]byte, error) {
	if len(vaultPriv) != X25519PrivateKeyLen {
		return nil, ErrInvalidPrivateKey
	}
	if err := ValidateX25519PublicKey(vaultPub); err != nil {
		return nil, err
	}
	derivedPub, err := X25519PublicKeyFromPrivate(vaultPriv)
	if err != nil {
		return nil, err
	}
	if subtle.ConstantTimeCompare(derivedPub, vaultPub) != 1 {
		return nil, ErrInvalidPublicKey
	}
	if err := ValidateKDFParams(salt, params); err != nil {
		return nil, err
	}
	if passphrase == "" {
		return nil, ErrEmptyPassphrase
	}

	kek := deriveKEK(passphrase, salt, params)
	defer ZeroBytes(kek)

	aead, err := chacha20poly1305.NewX(kek)
	if err != nil {
		return nil, fmt.Errorf("init vault identity aead: %w", err)
	}
	nonce, err := GenerateRandomBytes(chacha20poly1305.NonceSizeX)
	if err != nil {
		return nil, err
	}

	out := make([]byte, 1+chacha20poly1305.NonceSizeX, WrappedVaultKeyLen)
	out[0] = CipherVersionV2
	copy(out[1:], nonce)
	return aead.Seal(out, nonce, vaultPriv, vaultIdentityAAD(userID, epoch, vaultPub)), nil
}

// UnwrapVaultIdentityKey 解包 v2 保险库 X25519 私钥并核验其导出公钥与 vaultPub 一致。
func UnwrapVaultIdentityKey(wrapped, vaultPub []byte, passphrase string, salt []byte, params KDFParams, userID string, epoch int) ([]byte, error) {
	if err := ValidateKDFParams(salt, params); err != nil {
		return nil, err
	}
	if err := ValidateX25519PublicKey(vaultPub); err != nil {
		return nil, err
	}
	if passphrase == "" {
		return nil, ErrEmptyPassphrase
	}
	if len(wrapped) == 0 {
		return nil, ErrCiphertextTooShort
	}
	if wrapped[0] != CipherVersionV2 {
		return nil, ErrUnsupportedVersion
	}
	if len(wrapped) != WrappedVaultKeyLen {
		return nil, ErrCiphertextTooShort
	}

	kek := deriveKEK(passphrase, salt, params)
	defer ZeroBytes(kek)

	aead, err := chacha20poly1305.NewX(kek)
	if err != nil {
		return nil, fmt.Errorf("init vault identity aead: %w", err)
	}

	nonce := wrapped[1 : 1+chacha20poly1305.NonceSizeX]
	ciphertext := wrapped[1+chacha20poly1305.NonceSizeX:]
	priv, err := aead.Open(nil, nonce, ciphertext, vaultIdentityAAD(userID, epoch, vaultPub))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrDecryptionFailed, err)
	}
	if len(priv) != X25519PrivateKeyLen {
		ZeroBytes(priv)
		return nil, ErrInvalidPrivateKey
	}
	derivedPub, err := X25519PublicKeyFromPrivate(priv)
	if err != nil || subtle.ConstantTimeCompare(derivedPub, vaultPub) != 1 {
		ZeroBytes(priv)
		return nil, fmt.Errorf("%w: public key mismatch", ErrDecryptionFailed)
	}
	return priv, nil
}

// EncapsulateChainKey 无需同步主密码，仅凭保险库 X25519 公钥使用一次性临时密钥封装指定代数的 ChainKey（105B）。
func EncapsulateChainKey(vaultPub, chainKey []byte, userID string, epoch, keyGen int) ([]byte, error) {
	if len(chainKey) != VaultKeyLen {
		return nil, ErrInvalidVaultKey
	}
	if keyGen < 1 {
		return nil, ErrInvalidKeyGen
	}
	if err := ValidateX25519PublicKey(vaultPub); err != nil {
		return nil, err
	}
	return SealHybridX25519(vaultPub, chainKey, vaultChainAAD(userID, epoch, keyGen))
}

// DecapsulateChainKey 使用保险库 X25519 私钥解封当前代数的 ChainKey。
func DecapsulateChainKey(vaultPriv, vaultPub, wrappedChainKey []byte, userID string, epoch, keyGen int) ([]byte, error) {
	if keyGen < 1 {
		return nil, ErrInvalidKeyGen
	}
	if err := ValidateX25519PublicKey(vaultPub); err != nil {
		return nil, err
	}
	if len(wrappedChainKey) == 0 {
		return nil, ErrCiphertextTooShort
	}
	if wrappedChainKey[0] != CipherVersionV2 {
		return nil, ErrUnsupportedVersion
	}
	if len(wrappedChainKey) != WrappedChainKeyLen {
		return nil, ErrCiphertextTooShort
	}
	derivedPub, err := X25519PublicKeyFromPrivate(vaultPriv)
	if err != nil || subtle.ConstantTimeCompare(derivedPub, vaultPub) != 1 {
		return nil, ErrInvalidPrivateKey
	}
	ck, err := OpenHybridX25519(vaultPriv, wrappedChainKey, vaultChainAAD(userID, epoch, keyGen))
	if err != nil {
		return nil, err
	}
	if len(ck) != VaultKeyLen {
		ZeroBytes(ck)
		return nil, ErrInvalidVaultKey
	}
	return ck, nil
}

// StepChainKey 执行单步单向 KDF 棘轮演进：从当前代数 ChainKey 派生当代实体密钥加密密钥（genKey）与下一代 ChainKey（nextChainKey）。
// 由 HKDF-SHA256 单向性保证：持有 nextChainKey 无法逆推前序任何代数的 ChainKey 或 genKey。
func StepChainKey(chainKey []byte, keyGen int) (genKey []byte, nextChainKey []byte, err error) {
	if len(chainKey) != VaultKeyLen {
		return nil, nil, ErrInvalidVaultKey
	}
	if keyGen < 1 {
		return nil, nil, ErrInvalidKeyGen
	}
	genKey, err = hkdfExpand(chainKey, "clipgear:fs-gen-key:v2:"+strconv.Itoa(keyGen), chacha20poly1305.KeySize)
	if err != nil {
		return nil, nil, err
	}
	nextChainKey, err = hkdfExpand(chainKey, "clipgear:fs-chain-next:v2:"+strconv.Itoa(keyGen), VaultKeyLen)
	if err != nil {
		ZeroBytes(genKey)
		return nil, nil, err
	}
	return genKey, nextChainKey, nil
}

// AdvanceChainKey 从 fromGen 单向推演至 toGen 并立即擦除所有中间代数密钥。
func AdvanceChainKey(chainKey []byte, fromGen, toGen int) (targetChainKey []byte, targetGenKey []byte, err error) {
	if len(chainKey) != VaultKeyLen {
		return nil, nil, ErrInvalidVaultKey
	}
	if fromGen < 1 || toGen < 1 {
		return nil, nil, ErrInvalidKeyGen
	}
	if toGen < fromGen {
		return nil, nil, ErrKeyGenExpired
	}
	if toGen-fromGen > MaxRatchetJump {
		return nil, nil, ErrRatchetJumpTooLarge
	}

	curCK := bytes.Clone(chainKey)
	for g := fromGen; g < toGen; g++ {
		gk, nextCK, stepErr := StepChainKey(curCK, g)
		ZeroBytes(curCK)
		ZeroBytes(gk)
		if stepErr != nil {
			return nil, nil, stepErr
		}
		curCK = nextCK
	}

	gk, nextCK, stepErr := StepChainKey(curCK, toGen)
	ZeroBytes(nextCK)
	if stepErr != nil {
		ZeroBytes(curCK)
		return nil, nil, stepErr
	}
	return curCK, gk, nil
}

// ForwardSecureVaultBundle 为初始化或重置 v2 前向安全保险库时生成的一次性物料包。
// 返回时 VaultPrivKey 与 KEK 已在内存中彻底擦除，KeyRing 仅持有代数 1 的 ChainKey 与公开的 VaultPubKey。
type ForwardSecureVaultBundle struct {
	KeyRing            *KeyRing
	KeyGen             int
	VaultPubKey        []byte
	WrappedIdentityKey []byte
	WrappedChainKey    []byte
}

// InitForwardSecureVault 初始化 v2 前向安全保险库（KeyGen = 1）。
func InitForwardSecureVault(passphrase string, salt []byte, params KDFParams, userID string, epoch int) (*ForwardSecureVaultBundle, error) {
	if err := ValidateKDFParams(salt, params); err != nil {
		return nil, err
	}
	if passphrase == "" {
		return nil, ErrEmptyPassphrase
	}

	vaultPriv, vaultPub, err := GenerateX25519KeyPair()
	if err != nil {
		return nil, err
	}
	defer ZeroBytes(vaultPriv)

	chainKey, err := GenerateVaultKey()
	if err != nil {
		return nil, err
	}
	defer ZeroBytes(chainKey)

	wrappedID, err := WrapVaultIdentityKey(vaultPriv, vaultPub, passphrase, salt, params, userID, epoch)
	if err != nil {
		return nil, err
	}
	wrappedChain, err := EncapsulateChainKey(vaultPub, chainKey, userID, epoch, 1)
	if err != nil {
		return nil, err
	}
	kr, err := NewForwardSecureKeyRing(chainKey, 1, vaultPub)
	if err != nil {
		return nil, err
	}

	return &ForwardSecureVaultBundle{
		KeyRing:            kr,
		KeyGen:             1,
		VaultPubKey:        vaultPub,
		WrappedIdentityKey: wrappedID,
		WrappedChainKey:    wrappedChain,
	}, nil
}

// UnlockForwardSecureVault 使用同步主密码一次性解封当前代数的 ChainKey 构建前向安全 KeyRing，并立即擦除 KEK 与 VaultPrivKey。
func UnlockForwardSecureVault(
	wrappedIdentityKey, wrappedChainKey, vaultPub []byte,
	passphrase string,
	salt []byte,
	params KDFParams,
	userID string,
	epoch, keyGen int,
) (*KeyRing, error) {
	vaultPriv, err := UnwrapVaultIdentityKey(wrappedIdentityKey, vaultPub, passphrase, salt, params, userID, epoch)
	if err != nil {
		return nil, err
	}
	defer ZeroBytes(vaultPriv)

	chainKey, err := DecapsulateChainKey(vaultPriv, vaultPub, wrappedChainKey, userID, epoch, keyGen)
	if err != nil {
		return nil, err
	}
	defer ZeroBytes(chainKey)

	return NewForwardSecureKeyRing(chainKey, keyGen, vaultPub)
}

// RewrapForwardSecureVaultPassphrase 在不触碰任何云端密文且保持当前棘轮代数不变的前提下，用新同步主密码重新包裹保险库 X25519 私钥。
func RewrapForwardSecureVaultPassphrase(
	oldWrappedIdentityKey, vaultPub []byte,
	oldPassphrase string,
	oldSalt []byte,
	oldParams KDFParams,
	newPassphrase string,
	newSalt []byte,
	newParams KDFParams,
	userID string,
	epoch int,
) ([]byte, error) {
	if newPassphrase == "" {
		return nil, ErrEmptyPassphrase
	}
	if err := ValidateKDFParams(newSalt, newParams); err != nil {
		return nil, err
	}
	vaultPriv, err := UnwrapVaultIdentityKey(oldWrappedIdentityKey, vaultPub, oldPassphrase, oldSalt, oldParams, userID, epoch)
	if err != nil {
		return nil, err
	}
	defer ZeroBytes(vaultPriv)

	return WrapVaultIdentityKey(vaultPriv, vaultPub, newPassphrase, newSalt, newParams, userID, epoch)
}

// KeyRing 管理客户端内存中的活跃加密密钥环：
//   - v2 前向安全模式（forwardSecure == true）：仅驻留当前代数 keyGen 的 chainKey 与公开的 vaultPubKey，支持单向棘轮演进与旧代数彻底擦除；
//   - v1 兼容模式（forwardSecure == false）：兼容尚未升级的历史 v1 静态 VaultKey 保险库。
type KeyRing struct {
	mu            sync.RWMutex
	destroyed     bool
	forwardSecure bool

	// v2 前向安全棘轮字段
	keyGen      int
	chainKey    []byte
	curGenKey   []byte
	curGenAEAD  cipher.AEAD
	vaultPubKey []byte

	// v1 兼容字段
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
		ZeroBytes(vk)
		return nil, err
	}
	defer ZeroBytes(entityKey)

	entityAEAD, err := chacha20poly1305.NewX(entityKey)
	if err != nil {
		ZeroBytes(vk)
		return nil, fmt.Errorf("init entity aead: %w", err)
	}

	blindKey, err := hkdfExpand(vk, "clipgear:blind-hmac:v1", sha256.Size)
	if err != nil {
		ZeroBytes(vk)
		return nil, err
	}

	return &KeyRing{
		forwardSecure: false,
		vaultKey:      vk,
		entityAEAD:    entityAEAD,
		blindHMACKey:  blindKey,
	}, nil
}

// NewForwardSecureKeyRing 使用指定棘轮代数的 ChainKey 与保险库 X25519 公钥创建 v2 前向安全密钥环。
func NewForwardSecureKeyRing(chainKey []byte, keyGen int, vaultPubKey []byte) (*KeyRing, error) {
	if len(chainKey) != VaultKeyLen {
		return nil, ErrInvalidVaultKey
	}
	if keyGen < 1 {
		return nil, ErrInvalidKeyGen
	}
	if err := ValidateX25519PublicKey(vaultPubKey); err != nil {
		return nil, err
	}

	genKey, nextCK, err := StepChainKey(chainKey, keyGen)
	ZeroBytes(nextCK)
	if err != nil {
		return nil, err
	}
	genAEAD, err := chacha20poly1305.NewX(genKey)
	if err != nil {
		ZeroBytes(genKey)
		return nil, fmt.Errorf("init generation aead: %w", err)
	}

	// blindHMACKey 在 v2 中仅作为未带随机 BlobID 旧记录的兜底盲化标识使用（由当前 chainKey 派生并在棘轮演进时同步轮换擦除）
	blindKey, err := hkdfExpand(chainKey, "clipgear:blind-hmac:v2:"+strconv.Itoa(keyGen), sha256.Size)
	if err != nil {
		ZeroBytes(genKey)
		return nil, err
	}

	return &KeyRing{
		forwardSecure: true,
		keyGen:        keyGen,
		chainKey:      bytes.Clone(chainKey),
		curGenKey:     genKey,
		curGenAEAD:    genAEAD,
		vaultPubKey:   bytes.Clone(vaultPubKey),
		blindHMACKey:  blindKey,
	}, nil
}

func (kr *KeyRing) IsForwardSecure() bool {
	kr.mu.RLock()
	defer kr.mu.RUnlock()
	return kr.forwardSecure
}

func (kr *KeyRing) KeyGen() int {
	kr.mu.RLock()
	defer kr.mu.RUnlock()
	return kr.keyGen
}

func (kr *KeyRing) ChainKey() []byte {
	kr.mu.RLock()
	defer kr.mu.RUnlock()
	if kr.destroyed || !kr.forwardSecure {
		return nil
	}
	return bytes.Clone(kr.chainKey)
}

func (kr *KeyRing) VaultPubKey() []byte {
	kr.mu.RLock()
	defer kr.mu.RUnlock()
	if kr.destroyed || !kr.forwardSecure {
		return nil
	}
	return bytes.Clone(kr.vaultPubKey)
}

func (kr *KeyRing) VaultKey() []byte {
	kr.mu.RLock()
	defer kr.mu.RUnlock()
	if kr.destroyed || kr.forwardSecure {
		return nil
	}
	return bytes.Clone(kr.vaultKey)
}

// PrepareNextRatchet 预演计算下一代（curKeyGen + 1）或目标 targetGen 的封装 ChainKey，用于在服务端事务确认前准备请求载荷。
func (kr *KeyRing) PrepareRatchet(userID string, epoch, targetGen int) (wrappedChainKey []byte, err error) {
	kr.mu.RLock()
	if kr.destroyed {
		kr.mu.RUnlock()
		return nil, ErrKeyRingDestroyed
	}
	if !kr.forwardSecure {
		kr.mu.RUnlock()
		return nil, ErrUnsupportedVersion
	}
	curGen := kr.keyGen
	curCK := bytes.Clone(kr.chainKey)
	pub := bytes.Clone(kr.vaultPubKey)
	kr.mu.RUnlock()
	defer ZeroBytes(curCK)

	if targetGen <= curGen {
		return nil, ErrInvalidKeyGen
	}
	targetCK, targetGK, err := AdvanceChainKey(curCK, curGen, targetGen)
	if err != nil {
		return nil, err
	}
	defer ZeroBytes(targetCK)
	defer ZeroBytes(targetGK)

	return EncapsulateChainKey(pub, targetCK, userID, epoch, targetGen)
}

// RatchetTo 将 KeyRing 单向推进至 targetGen 并原地擦除所有 < targetGen 的旧 ChainKey 与 GenerationKey。
// 推进完成后，任何使用 < targetGen 密封的历史密文（包括已删除记录的网络抓包或数据库快照）将永久返回 ErrKeyGenExpired。
func (kr *KeyRing) RatchetTo(targetGen int) error {
	kr.mu.Lock()
	defer kr.mu.Unlock()

	if kr.destroyed {
		return ErrKeyRingDestroyed
	}
	if !kr.forwardSecure {
		return ErrUnsupportedVersion
	}
	if targetGen < 1 {
		return ErrInvalidKeyGen
	}
	if targetGen < kr.keyGen {
		return ErrKeyGenExpired
	}
	if targetGen == kr.keyGen {
		return nil
	}

	nextCK, nextGK, err := AdvanceChainKey(kr.chainKey, kr.keyGen, targetGen)
	if err != nil {
		return err
	}
	nextAEAD, err := chacha20poly1305.NewX(nextGK)
	if err != nil {
		ZeroBytes(nextCK)
		ZeroBytes(nextGK)
		return fmt.Errorf("init ratcheted generation aead: %w", err)
	}
	nextBlind, err := hkdfExpand(nextCK, "clipgear:blind-hmac:v2:"+strconv.Itoa(targetGen), sha256.Size)
	if err != nil {
		ZeroBytes(nextCK)
		ZeroBytes(nextGK)
		return err
	}

	ZeroBytes(kr.chainKey)
	ZeroBytes(kr.curGenKey)
	ZeroBytes(kr.blindHMACKey)

	kr.keyGen = targetGen
	kr.chainKey = nextCK
	kr.curGenKey = nextGK
	kr.curGenAEAD = nextAEAD
	kr.blindHMACKey = nextBlind
	return nil
}

// Destroy 彻底清零 KeyRing 驻留的全部对称密钥材料（退登、切换账号、保险库重置时调用）。
func (kr *KeyRing) Destroy() {
	if kr == nil {
		return
	}
	kr.mu.Lock()
	defer kr.mu.Unlock()

	ZeroBytes(kr.chainKey)
	ZeroBytes(kr.curGenKey)
	ZeroBytes(kr.vaultKey)
	ZeroBytes(kr.blindHMACKey)
	kr.chainKey = nil
	kr.curGenKey = nil
	kr.curGenAEAD = nil
	kr.vaultKey = nil
	kr.entityAEAD = nil
	kr.blindHMACKey = nil
	kr.destroyed = true
}

func (kr *KeyRing) aeadForGen(targetGen int) (cipher.AEAD, error) {
	kr.mu.RLock()
	if kr.destroyed {
		kr.mu.RUnlock()
		return nil, ErrKeyRingDestroyed
	}
	if !kr.forwardSecure {
		kr.mu.RUnlock()
		return nil, ErrUnsupportedVersion
	}
	if targetGen < 1 {
		kr.mu.RUnlock()
		return nil, ErrInvalidKeyGen
	}
	if targetGen < kr.keyGen {
		kr.mu.RUnlock()
		return nil, ErrKeyGenExpired
	}
	if targetGen == kr.keyGen {
		aead := kr.curGenAEAD
		kr.mu.RUnlock()
		return aead, nil
	}
	curGen := kr.keyGen
	curCK := bytes.Clone(kr.chainKey)
	kr.mu.RUnlock()
	defer ZeroBytes(curCK)

	targetCK, targetGK, err := AdvanceChainKey(curCK, curGen, targetGen)
	if err != nil {
		return nil, err
	}
	ZeroBytes(targetCK)
	defer ZeroBytes(targetGK)

	aead, err := chacha20poly1305.NewX(targetGK)
	if err != nil {
		return nil, fmt.Errorf("init forward generation aead: %w", err)
	}
	return aead, nil
}

func (kr *KeyRing) DeriveBlobID(kind, plainSHA256 string) string {
	kr.mu.RLock()
	key := bytes.Clone(kr.blindHMACKey)
	kr.mu.RUnlock()
	defer ZeroBytes(key)

	mac := hmac.New(sha256.New, key)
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
	kr.mu.RLock()
	destroyed := kr.destroyed
	fs := kr.forwardSecure
	vk := bytes.Clone(kr.vaultKey)
	kr.mu.RUnlock()
	defer ZeroBytes(vk)

	if destroyed {
		return nil, nil, ErrKeyRingDestroyed
	}
	if fs {
		return nil, nil, ErrUnsupportedVersion
	}

	key, err = hkdfExpand(vk, "clipgear:blob-key:v1:"+kind+":"+plainSHA256, chacha20poly1305.KeySize)
	if err != nil {
		return nil, nil, err
	}
	nonce, err = hkdfExpand(vk, "clipgear:blob-nonce:v1:"+kind+":"+plainSHA256, chacha20poly1305.NonceSizeX)
	if err != nil {
		ZeroBytes(key)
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

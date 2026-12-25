package crypto

import (
	"crypto/ecdh"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"fmt"
	"io"

	"golang.org/x/crypto/chacha20poly1305"
	"golang.org/x/crypto/hkdf"
)

const (
	CipherVersionV2 byte = 0x02

	X25519PrivateKeyLen = 32
	X25519PublicKeyLen  = 32

	// HybridX25519Overhead = 1B version + 32B ephemeral X25519 pubkey + 24B XChaCha20 nonce + 16B Poly1305 tag = 73B
	HybridX25519HeaderLen = 1 + X25519PublicKeyLen + chacha20poly1305.NonceSizeX
	HybridX25519Overhead  = HybridX25519HeaderLen + chacha20poly1305.Overhead

	// WrappedChainKeyLen = 73B hybrid header/tag + 32B ChainKey = 105B
	WrappedChainKeyLen = HybridX25519Overhead + VaultKeyLen
)

var (
	ErrInvalidPublicKey  = errors.New("invalid x25519 public key")
	ErrInvalidPrivateKey = errors.New("invalid x25519 private key")
)

// ZeroBytes 原地擦除敏感密钥字节切片，缩短密钥在进程堆内存中的驻留窗口。
func ZeroBytes(b []byte) {
	clear(b)
}

// GenerateX25519KeyPair 生成用于前向安全密钥封装的 X25519 密钥对。
func GenerateX25519KeyPair() (priv []byte, pub []byte, err error) {
	curve := ecdh.X25519()
	sk, err := curve.GenerateKey(rand.Reader)
	if err != nil {
		return nil, nil, fmt.Errorf("generate x25519 key: %w", err)
	}
	return sk.Bytes(), sk.PublicKey().Bytes(), nil
}

// X25519PublicKeyFromPrivate 从 32 字节 X25519 私钥导出对应公钥。
func X25519PublicKeyFromPrivate(priv []byte) ([]byte, error) {
	if len(priv) != X25519PrivateKeyLen {
		return nil, ErrInvalidPrivateKey
	}
	sk, err := ecdh.X25519().NewPrivateKey(priv)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidPrivateKey, err)
	}
	return sk.PublicKey().Bytes(), nil
}

// ValidateX25519PublicKey 校验 32 字节 X25519 公钥格式合法且非全零低阶点。
func ValidateX25519PublicKey(pub []byte) error {
	if len(pub) != X25519PublicKeyLen {
		return ErrInvalidPublicKey
	}
	var zero [X25519PublicKeyLen]byte
	if subtle.ConstantTimeCompare(pub, zero[:]) == 1 {
		return ErrInvalidPublicKey
	}
	if _, err := ecdh.X25519().NewPublicKey(pub); err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidPublicKey, err)
	}
	return nil
}

// SealHybridX25519 使用一次性临时（Ephemeral）X25519 密钥对执行前向安全公钥混合加密：
// 每次调用均生成全新的临时私钥 ephPriv，计算 ECDH 后立即擦除 ephPriv 与共享秘密，
// 确保发送端不留存任何可解密本次封装载荷的临时秘密。
// 输出格式：[0x02 (1B)] || [ephPub (32B)] || [nonce (24B)] || [sealed_plaintext + 16B_tag]。
func SealHybridX25519(recipientPub, plaintext, aad []byte) ([]byte, error) {
	if len(recipientPub) != X25519PublicKeyLen {
		return nil, ErrInvalidPublicKey
	}
	curve := ecdh.X25519()
	peerPub, err := curve.NewPublicKey(recipientPub)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidPublicKey, err)
	}

	ephPriv, err := curve.GenerateKey(rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("generate ephemeral x25519 key: %w", err)
	}
	ephPubBytes := ephPriv.PublicKey().Bytes()

	sharedSecret, err := ephPriv.ECDH(peerPub)
	if err != nil {
		return nil, fmt.Errorf("%w: ecdh failed: %v", ErrInvalidPublicKey, err)
	}
	defer ZeroBytes(sharedSecret)

	aeadKey, err := deriveHybridKEMKey(sharedSecret, ephPubBytes, recipientPub)
	if err != nil {
		return nil, err
	}
	defer ZeroBytes(aeadKey)

	aead, err := chacha20poly1305.NewX(aeadKey)
	if err != nil {
		return nil, fmt.Errorf("init hybrid x25519 aead: %w", err)
	}
	nonce, err := GenerateRandomBytes(chacha20poly1305.NonceSizeX)
	if err != nil {
		return nil, err
	}

	out := make([]byte, HybridX25519HeaderLen, HybridX25519HeaderLen+len(plaintext)+chacha20poly1305.Overhead)
	out[0] = CipherVersionV2
	copy(out[1:1+X25519PublicKeyLen], ephPubBytes)
	copy(out[1+X25519PublicKeyLen:HybridX25519HeaderLen], nonce)
	return aead.Seal(out, nonce, plaintext, aad), nil
}

// OpenHybridX25519 使用接收方 X25519 私钥解封 SealHybridX25519 密文并擦除派生中间密钥。
func OpenHybridX25519(recipientPriv, envelope, aad []byte) ([]byte, error) {
	if len(recipientPriv) != X25519PrivateKeyLen {
		return nil, ErrInvalidPrivateKey
	}
	if len(envelope) == 0 {
		return nil, ErrCiphertextTooShort
	}
	if envelope[0] != CipherVersionV2 {
		return nil, ErrUnsupportedVersion
	}
	if len(envelope) < HybridX25519Overhead {
		return nil, ErrCiphertextTooShort
	}

	curve := ecdh.X25519()
	sk, err := curve.NewPrivateKey(recipientPriv)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidPrivateKey, err)
	}
	recipientPub := sk.PublicKey().Bytes()

	ephPubBytes := envelope[1 : 1+X25519PublicKeyLen]
	ephPub, err := curve.NewPublicKey(ephPubBytes)
	if err != nil {
		return nil, fmt.Errorf("%w: invalid ephemeral public key: %v", ErrDecryptionFailed, err)
	}

	sharedSecret, err := sk.ECDH(ephPub)
	if err != nil {
		return nil, fmt.Errorf("%w: ecdh failed: %v", ErrDecryptionFailed, err)
	}
	defer ZeroBytes(sharedSecret)

	aeadKey, err := deriveHybridKEMKey(sharedSecret, ephPubBytes, recipientPub)
	if err != nil {
		return nil, err
	}
	defer ZeroBytes(aeadKey)

	aead, err := chacha20poly1305.NewX(aeadKey)
	if err != nil {
		return nil, fmt.Errorf("init hybrid x25519 aead: %w", err)
	}

	nonce := envelope[1+X25519PublicKeyLen : HybridX25519HeaderLen]
	ciphertext := envelope[HybridX25519HeaderLen:]
	plain, err := aead.Open(nil, nonce, ciphertext, aad)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrDecryptionFailed, err)
	}
	if plain == nil {
		return []byte{}, nil
	}
	return plain, nil
}

func deriveHybridKEMKey(sharedSecret, ephPub, recipientPub []byte) ([]byte, error) {
	salt := make([]byte, 0, len(ephPub)+len(recipientPub))
	salt = append(salt, ephPub...)
	salt = append(salt, recipientPub...)

	r := hkdf.New(sha256.New, sharedSecret, salt, []byte("clipgear:x25519-kem:v2"))
	out := make([]byte, chacha20poly1305.KeySize)
	if _, err := io.ReadFull(r, out); err != nil {
		return nil, fmt.Errorf("hkdf expand x25519 kem: %w", err)
	}
	return out, nil
}

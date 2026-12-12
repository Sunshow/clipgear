//go:build linux

package linux

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/godbus/dbus/v5"
	"golang.org/x/crypto/chacha20poly1305"

	"clipgear/internal/platform"
)

const (
	secretServiceDest           = "org.freedesktop.secrets"
	secretServicePath           = dbus.ObjectPath("/org/freedesktop/secrets")
	secretServiceDefaultColl    = dbus.ObjectPath("/org/freedesktop/secrets/aliases/default")
	secretServiceIfService      = "org.freedesktop.Secret.Service"
	secretServiceIfCollection   = "org.freedesktop.Secret.Collection"
	secretServiceIfItem         = "org.freedesktop.Secret.Item"
	secretServiceIfSession      = "org.freedesktop.Secret.Session"
	fallbackKeyringFileName     = ".keyring.json"
)

// dbusSecretStruct maps to org.freedesktop.Secret.Secret signature (oayays).
type dbusSecretStruct struct {
	Session     dbus.ObjectPath
	Parameters  []byte
	Value       []byte
	ContentType string
}

func validateCredentialAccount(account string) (string, error) {
	trimmed := strings.TrimSpace(account)
	if trimmed == "" {
		return "", errors.New("empty credential account")
	}
	if !utf8.ValidString(trimmed) || strings.ContainsRune(trimmed, '\x00') {
		return "", errors.New("invalid UTF-8 credential account")
	}
	return trimmed, nil
}

func tryOpenSecretServiceSession() (*dbus.Conn, dbus.ObjectPath, func(), error) {
	if strings.TrimSpace(os.Getenv("CLIPGEAR_LINUX_FILE_KEYRING")) == "1" {
		return nil, "", nil, errors.New("file keyring forced via env")
	}
	conn, err := dbus.ConnectSessionBus()
	if err != nil {
		return nil, "", nil, err
	}
	svcObj := conn.Object(secretServiceDest, secretServicePath)
	var outVar dbus.Variant
	var sessPath dbus.ObjectPath
	if err := svcObj.Call(secretServiceIfService+".OpenSession", 0, "plain", dbus.MakeVariant("")).Store(&outVar, &sessPath); err != nil {
		_ = conn.Close()
		return nil, "", nil, err
	}
	if sessPath == "" || sessPath == "/" {
		_ = conn.Close()
		return nil, "", nil, errors.New("empty secret service session path")
	}
	cleanup := func() {
		_ = conn.Object(secretServiceDest, sessPath).Call(secretServiceIfSession+".Close", 0).Err
		_ = conn.Close()
	}
	return conn, sessPath, cleanup, nil
}

func secretAttributesForAccount(cleanAccount string) map[string]string {
	return map[string]string{
		"service": platform.SyncKeychainService,
		"account": cleanAccount,
	}
}

func setSecretViaDBus(cleanAccount string, secret []byte) error {
	conn, sessPath, cleanup, err := tryOpenSecretServiceSession()
	if err != nil {
		return err
	}
	defer cleanup()

	svcObj := conn.Object(secretServiceDest, secretServicePath)

	// Best-effort unlock default collection if non-interactively unlockable (no prompt blocking).
	var unlocked []dbus.ObjectPath
	var unlockPrompt dbus.ObjectPath
	_ = svcObj.Call(secretServiceIfService+".Unlock", 0, []dbus.ObjectPath{secretServiceDefaultColl}).Store(&unlocked, &unlockPrompt)
	if unlockPrompt != "" && unlockPrompt != "/" {
		return errors.New("secret service collection locked and requires interactive prompt")
	}

	collObj := conn.Object(secretServiceDest, secretServiceDefaultColl)
	props := map[string]dbus.Variant{
		secretServiceIfItem + ".Label":      dbus.MakeVariant("ClipGear Sync Vault (" + cleanAccount + ")"),
		secretServiceIfItem + ".Attributes": dbus.MakeVariant(secretAttributesForAccount(cleanAccount)),
	}
	secVal := dbusSecretStruct{
		Session:     sessPath,
		Parameters:  []byte{},
		Value:       bytes.Clone(secret),
		ContentType: "application/octet-stream",
	}

	var itemPath dbus.ObjectPath
	var createPrompt dbus.ObjectPath
	if err := collObj.Call(secretServiceIfCollection+".CreateItem", 0, props, secVal, true).Store(&itemPath, &createPrompt); err != nil {
		return err
	}
	if (itemPath == "" || itemPath == "/") && createPrompt != "" && createPrompt != "/" {
		return errors.New("secret service CreateItem requires interactive prompt")
	}
	return nil
}

func getSecretViaDBus(cleanAccount string) ([]byte, bool, error) {
	conn, sessPath, cleanup, err := tryOpenSecretServiceSession()
	if err != nil {
		return nil, false, err
	}
	defer cleanup()

	svcObj := conn.Object(secretServiceDest, secretServicePath)
	var unlockedItems []dbus.ObjectPath
	var lockedItems []dbus.ObjectPath
	if err := svcObj.Call(secretServiceIfService+".SearchItems", 0, secretAttributesForAccount(cleanAccount)).Store(&unlockedItems, &lockedItems); err != nil {
		return nil, false, err
	}

	if len(unlockedItems) == 0 && len(lockedItems) > 0 {
		var newlyUnlocked []dbus.ObjectPath
		var prompt dbus.ObjectPath
		if uErr := svcObj.Call(secretServiceIfService+".Unlock", 0, lockedItems).Store(&newlyUnlocked, &prompt); uErr == nil && len(newlyUnlocked) > 0 {
			unlockedItems = append(unlockedItems, newlyUnlocked...)
		}
	}

	if len(unlockedItems) == 0 {
		if len(lockedItems) > 0 {
			return nil, true, errors.New("secret service item is locked")
		}
		return nil, true, platform.ErrSecretNotFound
	}

	var secretsMap map[dbus.ObjectPath]dbusSecretStruct
	if err := svcObj.Call(secretServiceIfService+".GetSecrets", 0, unlockedItems, sessPath).Store(&secretsMap); err != nil {
		return nil, true, err
	}
	for _, p := range unlockedItems {
		if sec, ok := secretsMap[p]; ok {
			return bytes.Clone(sec.Value), true, nil
		}
	}
	return nil, true, platform.ErrSecretNotFound
}

func deleteSecretViaDBus(cleanAccount string) (bool, error) {
	conn, _, cleanup, err := tryOpenSecretServiceSession()
	if err != nil {
		return false, err
	}
	defer cleanup()

	svcObj := conn.Object(secretServiceDest, secretServicePath)
	var unlockedItems []dbus.ObjectPath
	var lockedItems []dbus.ObjectPath
	if err := svcObj.Call(secretServiceIfService+".SearchItems", 0, secretAttributesForAccount(cleanAccount)).Store(&unlockedItems, &lockedItems); err != nil {
		return false, err
	}

	all := append(unlockedItems, lockedItems...)
	for _, itemPath := range all {
		var prompt dbus.ObjectPath
		_ = conn.Object(secretServiceDest, itemPath).Call(secretServiceIfItem+".Delete", 0).Store(&prompt)
	}
	return true, nil
}

// Local encrypted fallback keystore (<dataRoot>/.keyring.json) for minimal tiling WM / headless setups
// where no org.freedesktop.secrets daemon (gnome-keyring / kwallet / oo7) is running.
type encryptedKeyringFile struct {
	Version int               `json:"version"`
	Entries map[string]string `json:"entries"`
}

func (a *Adapter) fallbackKeyringPath() (string, error) {
	root := strings.TrimSpace(a.dataRoot)
	if root == "" {
		cfgDir, err := os.UserConfigDir()
		if err != nil {
			return "", err
		}
		root = filepath.Join(cfgDir, "ClipGear")
	}
	return filepath.Join(root, fallbackKeyringFileName), nil
}

func deriveMachineBoundKey() []byte {
	var machineID string
	for _, p := range []string{"/etc/machine-id", "/var/lib/dbus/machine-id"} {
		if raw, err := os.ReadFile(p); err == nil {
			if trimmed := strings.TrimSpace(string(raw)); trimmed != "" {
				machineID = trimmed
				break
			}
		}
	}
	if machineID == "" {
		host, _ := os.Hostname()
		machineID = "host:" + host
	}
	h := sha256.New()
	h.Write([]byte("clipgear-linux-local-keyring-v1|"))
	h.Write([]byte(platform.SyncKeychainService))
	h.Write([]byte("|"))
	h.Write([]byte(machineID))
	h.Write([]byte("|uid:"))
	h.Write([]byte(strconv.Itoa(os.Getuid())))
	return h.Sum(nil)
}

func encryptLocalSecret(plain []byte) (string, error) {
	aead, err := chacha20poly1305.NewX(deriveMachineBoundKey())
	if err != nil {
		return "", err
	}
	nonce := make([]byte, aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	sealed := aead.Seal(nonce, nonce, plain, []byte(platform.SyncKeychainService))
	return base64.StdEncoding.EncodeToString(sealed), nil
}

func decryptLocalSecret(encoded string) ([]byte, error) {
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(encoded))
	if err != nil {
		return nil, err
	}
	aead, err := chacha20poly1305.NewX(deriveMachineBoundKey())
	if err != nil {
		return nil, err
	}
	if len(raw) < aead.NonceSize() {
		return nil, errors.New("corrupted local keyring entry")
	}
	nonce := raw[:aead.NonceSize()]
	ct := raw[aead.NonceSize():]
	out, err := aead.Open(nil, nonce, ct, []byte(platform.SyncKeychainService))
	if err != nil {
		return nil, err
	}
	if out == nil {
		return []byte{}, nil
	}
	return out, nil
}

func (a *Adapter) loadFallbackKeyringLocked() (encryptedKeyringFile, string, error) {
	krPath, err := a.fallbackKeyringPath()
	if err != nil {
		return encryptedKeyringFile{}, "", err
	}
	kr := encryptedKeyringFile{
		Version: 1,
		Entries: make(map[string]string),
	}
	raw, err := os.ReadFile(krPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return kr, krPath, nil
		}
		return kr, krPath, err
	}
	if err := json.Unmarshal(raw, &kr); err != nil {
		return encryptedKeyringFile{Version: 1, Entries: make(map[string]string)}, krPath, nil
	}
	if kr.Entries == nil {
		kr.Entries = make(map[string]string)
	}
	return kr, krPath, nil
}

func saveFallbackKeyringLocked(krPath string, kr encryptedKeyringFile) error {
	if err := os.MkdirAll(filepath.Dir(krPath), 0o700); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(kr, "", "  ")
	if err != nil {
		return err
	}
	tmpPath := krPath + ".tmp"
	if err := os.WriteFile(tmpPath, raw, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, krPath); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}

func (a *Adapter) SetSecret(account string, secret []byte) error {
	cleanAccount, err := validateCredentialAccount(account)
	if err != nil {
		return err
	}

	a.credMu.Lock()
	defer a.credMu.Unlock()

	if dbusErr := setSecretViaDBus(cleanAccount, secret); dbusErr == nil {
		// Remove any stale fallback entry if D-Bus Secret Service succeeded.
		if kr, krPath, lErr := a.loadFallbackKeyringLocked(); lErr == nil {
			if _, had := kr.Entries[cleanAccount]; had {
				delete(kr.Entries, cleanAccount)
				_ = saveFallbackKeyringLocked(krPath, kr)
			}
		}
		return nil
	}

	enc, err := encryptLocalSecret(secret)
	if err != nil {
		return err
	}
	kr, krPath, err := a.loadFallbackKeyringLocked()
	if err != nil {
		return err
	}
	kr.Entries[cleanAccount] = enc
	return saveFallbackKeyringLocked(krPath, kr)
}

func (a *Adapter) GetSecret(account string) ([]byte, error) {
	cleanAccount, err := validateCredentialAccount(account)
	if err != nil {
		return nil, err
	}

	a.credMu.Lock()
	defer a.credMu.Unlock()

	if val, serviceReachable, dbusErr := getSecretViaDBus(cleanAccount); dbusErr == nil {
		return val, nil
	} else if serviceReachable && !errors.Is(dbusErr, platform.ErrSecretNotFound) {
		// Fall through to local fallback keyring in case secret was stored before keyring daemon started.
	}

	kr, _, err := a.loadFallbackKeyringLocked()
	if err != nil {
		return nil, err
	}
	enc, exists := kr.Entries[cleanAccount]
	if !exists {
		return nil, platform.ErrSecretNotFound
	}
	val, err := decryptLocalSecret(enc)
	if err != nil {
		return nil, fmt.Errorf("decrypt local credential: %w", err)
	}
	return val, nil
}

func (a *Adapter) DeleteSecret(account string) error {
	cleanAccount, err := validateCredentialAccount(account)
	if err != nil {
		return err
	}

	a.credMu.Lock()
	defer a.credMu.Unlock()

	_, _ = deleteSecretViaDBus(cleanAccount)

	kr, krPath, err := a.loadFallbackKeyringLocked()
	if err != nil {
		return nil
	}
	if _, exists := kr.Entries[cleanAccount]; exists {
		delete(kr.Entries, cleanAccount)
		return saveFallbackKeyringLocked(krPath, kr)
	}
	return nil
}

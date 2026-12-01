//go:build windows

package windows

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
	"sync"
	"unicode/utf8"
	"unsafe"

	xwin "golang.org/x/sys/windows"

	"clipgear/internal/platform"
)

var credMu sync.Mutex

func credentialTargetName(account string) (string, error) {
	trimmed := strings.TrimSpace(account)
	if trimmed == "" {
		return "", errors.New("empty credential account")
	}
	if !utf8.ValidString(trimmed) || strings.ContainsRune(trimmed, '\x00') {
		return "", errors.New("invalid UTF-8 credential account")
	}
	return platform.SyncKeychainService + ":" + trimmed, nil
}

func (a *Adapter) SetSecret(account string, secret []byte) error {
	target, err := credentialTargetName(account)
	if err != nil {
		return err
	}
	if len(secret) > credMaxBlobSize {
		return fmt.Errorf("credential secret size %d exceeds Windows Credential Manager max (%d)", len(secret), credMaxBlobSize)
	}

	targetPtr, err := xwin.UTF16PtrFromString(target)
	if err != nil {
		return err
	}
	userPtr, err := xwin.UTF16PtrFromString(strings.TrimSpace(account))
	if err != nil {
		return err
	}

	credMu.Lock()
	defer credMu.Unlock()

	cred := credentialW{
		Type:               credTypeGeneric,
		TargetName:         targetPtr,
		CredentialBlobSize: uint32(len(secret)),
		Persist:            credPersistLocalMachine,
		UserName:           userPtr,
	}
	if len(secret) > 0 {
		cred.CredentialBlob = &secret[0]
	}

	r, _, callErr := procCredWriteW.Call(uintptr(unsafe.Pointer(&cred)), 0)
	if r == 0 {
		return fmt.Errorf("CredWriteW failed: %w", callErr)
	}
	return nil
}

func (a *Adapter) GetSecret(account string) ([]byte, error) {
	target, err := credentialTargetName(account)
	if err != nil {
		return nil, err
	}
	targetPtr, err := xwin.UTF16PtrFromString(target)
	if err != nil {
		return nil, err
	}

	credMu.Lock()
	defer credMu.Unlock()

	var credPtr *credentialW
	r, _, callErr := procCredReadW.Call(
		uintptr(unsafe.Pointer(targetPtr)),
		credTypeGeneric,
		0,
		uintptr(unsafe.Pointer(&credPtr)),
	)
	if r == 0 {
		if errors.Is(callErr, xwin.ERROR_NOT_FOUND) {
			return nil, platform.ErrSecretNotFound
		}
		return nil, fmt.Errorf("CredReadW failed: %w", callErr)
	}
	defer procCredFree.Call(uintptr(unsafe.Pointer(credPtr)))

	if credPtr == nil || credPtr.CredentialBlobSize == 0 || credPtr.CredentialBlob == nil {
		return []byte{}, nil
	}
	raw := unsafe.Slice(credPtr.CredentialBlob, int(credPtr.CredentialBlobSize))
	return bytes.Clone(raw), nil
}

func (a *Adapter) DeleteSecret(account string) error {
	target, err := credentialTargetName(account)
	if err != nil {
		return err
	}
	targetPtr, err := xwin.UTF16PtrFromString(target)
	if err != nil {
		return err
	}

	credMu.Lock()
	defer credMu.Unlock()

	r, _, callErr := procCredDeleteW.Call(
		uintptr(unsafe.Pointer(targetPtr)),
		credTypeGeneric,
		0,
	)
	if r == 0 {
		if errors.Is(callErr, xwin.ERROR_NOT_FOUND) {
			return nil
		}
		return fmt.Errorf("CredDeleteW failed: %w", callErr)
	}
	return nil
}

//go:build darwin

package darwin

/*
#cgo LDFLAGS: -framework Security
#include <stdlib.h>
#include "bridge.h"
*/
import "C"

import (
	"errors"
	"fmt"
	"math"
	"strings"
	"sync"
	"unsafe"

	"clipgear/internal/platform"
)

var _ platform.CredentialStore = (*Adapter)(nil)

const errSecItemNotFound = -25300

var keychainMu sync.Mutex

func (a *Adapter) SetSecret(account string, secret []byte) error {
	if strings.TrimSpace(account) == "" {
		return errors.New("empty credential account")
	}

	keychainMu.Lock()
	defer keychainMu.Unlock()

	cService := C.CString(platform.SyncKeychainService)
	defer C.free(unsafe.Pointer(cService))

	cAccount := C.CString(account)
	defer C.free(unsafe.Pointer(cAccount))

	var cSecret *C.uchar
	if len(secret) > 0 {
		rawPtr := C.CBytes(secret)
		defer C.free(rawPtr)
		cSecret = (*C.uchar)(rawPtr)
	}

	status := int(C.cg_keychain_set(cService, cAccount, cSecret, C.size_t(len(secret))))
	if status != 0 {
		return fmt.Errorf("keychain set failed (OSStatus %d)", status)
	}
	return nil
}

func (a *Adapter) GetSecret(account string) ([]byte, error) {
	if strings.TrimSpace(account) == "" {
		return nil, errors.New("empty credential account")
	}

	keychainMu.Lock()
	defer keychainMu.Unlock()

	cService := C.CString(platform.SyncKeychainService)
	defer C.free(unsafe.Pointer(cService))

	cAccount := C.CString(account)
	defer C.free(unsafe.Pointer(cAccount))

	var cData *C.uchar
	var cLen C.size_t
	status := int(C.cg_keychain_get(cService, cAccount, &cData, &cLen))
	if cData != nil {
		defer C.free(unsafe.Pointer(cData))
	}

	if status == errSecItemNotFound {
		return nil, platform.ErrSecretNotFound
	}
	if status != 0 {
		return nil, fmt.Errorf("keychain get failed (OSStatus %d)", status)
	}
	if cLen == 0 || cData == nil {
		return []byte{}, nil
	}
	if cLen > math.MaxInt32 {
		return nil, errors.New("keychain secret exceeds max supported size")
	}
	return C.GoBytes(unsafe.Pointer(cData), C.int(cLen)), nil
}

func (a *Adapter) DeleteSecret(account string) error {
	if strings.TrimSpace(account) == "" {
		return errors.New("empty credential account")
	}

	keychainMu.Lock()
	defer keychainMu.Unlock()

	cService := C.CString(platform.SyncKeychainService)
	defer C.free(unsafe.Pointer(cService))

	cAccount := C.CString(account)
	defer C.free(unsafe.Pointer(cAccount))

	status := int(C.cg_keychain_delete(cService, cAccount))
	if status != 0 {
		return fmt.Errorf("keychain delete failed (OSStatus %d)", status)
	}
	return nil
}

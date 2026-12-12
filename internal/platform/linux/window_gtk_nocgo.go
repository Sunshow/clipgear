//go:build linux && !cgo

package linux

import "sync"

var (
	winTitleMu sync.RWMutex
	winTitles  = make(map[uintptr]string)
)

func configureNativeGTKFloatingWindow(nativeWindowPtr uintptr, title string) {
	if nativeWindowPtr == 0 || title == "" {
		return
	}
	winTitleMu.Lock()
	winTitles[nativeWindowPtr] = title
	winTitleMu.Unlock()
}

func queryNativeGTKWindowTitle(nativeWindowPtr uintptr) string {
	if nativeWindowPtr == 0 {
		return ""
	}
	winTitleMu.RLock()
	defer winTitleMu.RUnlock()
	return winTitles[nativeWindowPtr]
}

//go:build darwin

package darwin

/*
#include <stdlib.h>
#include "bridge.h"
*/
import "C"

import (
	"unsafe"

	"clipgear/internal/platform"
)

func (a *Adapter) FrontmostApp() (*platform.AppInfo, error) {
	var cBundle, cName *C.char
	C.cg_frontmost_app(&cBundle, &cName)
	defer C.free(unsafe.Pointer(cBundle))
	defer C.free(unsafe.Pointer(cName))

	return &platform.AppInfo{
		BundleID: C.GoString(cBundle),
		Name:     C.GoString(cName),
	}, nil
}

func (a *Adapter) ExtractAppIconPNG(bundleID string) ([]byte, error) {
	cBid := C.CString(bundleID)
	defer C.free(unsafe.Pointer(cBid))

	var outLen C.size_t
	ptr := C.cg_extract_app_icon_png(cBid, &outLen)
	if ptr == nil || outLen == 0 {
		return nil, nil
	}
	defer C.free(unsafe.Pointer(ptr))
	return C.GoBytes(unsafe.Pointer(ptr), C.int(outLen)), nil
}

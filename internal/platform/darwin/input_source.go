//go:build darwin

package darwin

/*
#include <stdlib.h>
#include "bridge.h"
*/
import "C"

import (
	"errors"
	"strings"
	"unsafe"

	"clipgear/pkg/model"
)

func (a *Adapter) ListInputSources() ([]model.InputSourceInfo, error) {
	cList := C.cg_list_input_sources()
	defer C.cg_free_input_sources(cList)

	if cList.count == 0 || cList.items == nil {
		return []model.InputSourceInfo{}, nil
	}
	entries := unsafe.Slice(cList.items, int(cList.count))
	out := make([]model.InputSourceInfo, 0, len(entries))
	for _, e := range entries {
		id := strings.TrimSpace(C.GoString(e.source_id))
		if id == "" {
			continue
		}
		name := strings.TrimSpace(C.GoString(e.name))
		if name == "" {
			name = id
		}
		out = append(out, model.InputSourceInfo{
			ID:      id,
			Name:    name,
			IsASCII: e.is_ascii != 0,
		})
	}
	return out, nil
}

func (a *Adapter) CurrentInputSource(_ uintptr) (string, error) {
	cStr := C.cg_current_input_source()
	if cStr == nil {
		return "", nil
	}
	defer C.free(unsafe.Pointer(cStr))
	return strings.TrimSpace(C.GoString(cStr)), nil
}

func (a *Adapter) SelectInputSource(_ uintptr, sourceID string) error {
	trimmed := strings.TrimSpace(sourceID)
	if trimmed == "" {
		return nil
	}
	cID := C.CString(trimmed)
	defer C.free(unsafe.Pointer(cID))
	if C.cg_select_input_source(cID) == 0 {
		return errors.New("目标输入法不存在或未启用")
	}
	return nil
}

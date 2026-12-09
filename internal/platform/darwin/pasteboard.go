//go:build darwin

package darwin

/*
#cgo CFLAGS: -x objective-c
#cgo LDFLAGS: -framework Cocoa -framework QuartzCore -framework Carbon -framework ApplicationServices -framework ServiceManagement -framework ScreenCaptureKit -framework CoreMedia -framework CoreVideo -framework CoreImage -framework IOKit
#include <stdlib.h>
#include "bridge.h"
*/
import "C"

import (
	"context"
	"errors"
	"math"
	"sync"
	"time"
	"unsafe"

	"clipgear/internal/platform"
	"clipgear/pkg/model"
)

type Adapter struct {
	pollMu    sync.Mutex
	pollNowCh chan chan struct{}
}

var (
	_ platform.ClipboardProvider  = (*Adapter)(nil)
	_ platform.AppDetector        = (*Adapter)(nil)
	_ platform.WindowIntegration  = (*Adapter)(nil)
	_ platform.ScreenCapturer     = (*Adapter)(nil)
	_ platform.InputSourceManager = (*Adapter)(nil)
	_ platform.SleepInhibitor     = (*Adapter)(nil)
)

func NewAdapter() *Adapter {
	return &Adapter{}
}

func (a *Adapter) ReadCurrent() (*platform.RawSnapshot, error) {
	cMarker := C.CString(model.SelfWriteMarkerUTI)
	defer C.free(unsafe.Pointer(cMarker))

	csnap := C.cg_read_pasteboard(cMarker)
	defer C.cg_free_snapshot(csnap)

	out := &platform.RawSnapshot{
		ChangeCount: int64(csnap.change_count),
		IsEmpty:     csnap.is_empty != 0,
		IsSensitive: csnap.is_sensitive != 0,
		IsSelfWrite: csnap.is_self_write != 0,
	}

	if csnap.format_count > 0 && csnap.formats != nil {
		entries := unsafe.Slice(csnap.formats, int(csnap.format_count))
		out.Formats = make([]platform.FormatData, 0, len(entries))
		for _, e := range entries {
			if e.len > math.MaxInt32 {
				continue
			}
			out.Formats = append(out.Formats, platform.FormatData{
				UTI:   C.GoString(e.uti),
				Bytes: C.GoBytes(unsafe.Pointer(e.bytes), C.int(e.len)),
			})
		}
	}

	if csnap.file_count > 0 && csnap.file_paths != nil {
		cPaths := unsafe.Slice(csnap.file_paths, int(csnap.file_count))
		out.FileURLs = make([]string, 0, len(cPaths))
		for _, cp := range cPaths {
			out.FileURLs = append(out.FileURLs, C.GoString(cp))
		}
	}
	return out, nil
}

func (a *Adapter) WatchChanges(ctx context.Context, pollIntervalMs int) (<-chan platform.RawSnapshot, error) {
	if pollIntervalMs <= 0 {
		pollIntervalMs = 250
	}
	ch := make(chan platform.RawSnapshot, 16)
	pollCh := make(chan chan struct{}, 1)
	a.pollMu.Lock()
	a.pollNowCh = pollCh
	a.pollMu.Unlock()
	lastCount := int64(C.cg_pasteboard_change_count())

	go func() {
		defer func() {
			a.pollMu.Lock()
			if a.pollNowCh == pollCh {
				a.pollNowCh = nil
			}
			a.pollMu.Unlock()
			close(ch)
		}()
		ticker := time.NewTicker(time.Duration(pollIntervalMs) * time.Millisecond)
		defer ticker.Stop()

		checkOnce := func() bool {
			cur := int64(C.cg_pasteboard_change_count())
			if cur == lastCount {
				return true
			}
			lastCount = cur
			if snap, err := a.ReadCurrent(); err == nil && snap != nil {
				lastCount = snap.ChangeCount
				select {
				case ch <- *snap:
				case <-ctx.Done():
					return false
				}
			}
			return true
		}

		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if !checkOnce() {
					return
				}
			case ack := <-pollCh:
				ok := checkOnce()
				if ack != nil {
					close(ack)
				}
				if !ok {
					return
				}
			}
		}
	}()
	return ch, nil
}

func (a *Adapter) PollClipboardNow() {
	a.pollMu.Lock()
	pollCh := a.pollNowCh
	a.pollMu.Unlock()
	if pollCh == nil {
		return
	}
	ack := make(chan struct{})
	select {
	case pollCh <- ack:
	default:
		return
	}
	timer := time.NewTimer(80 * time.Millisecond)
	defer timer.Stop()
	select {
	case <-ack:
	case <-timer.C:
	}
}

func (a *Adapter) WriteFormats(formats []platform.FormatData, fileURLs []string, markSelfWrite bool) error {
	_, err := a.WriteFormatsIfUnchanged(-1, formats, fileURLs, markSelfWrite)
	return err
}

func (a *Adapter) WriteFormatsIfUnchanged(expected int64, formats []platform.FormatData, fileURLs []string, markSelfWrite bool) (int64, error) {
	var cMarker *C.char
	if markSelfWrite {
		cMarker = C.CString(model.SelfWriteMarkerUTI)
		defer C.free(unsafe.Pointer(cMarker))
	}

	// 全部数组与缓冲区均在 C 堆通过 calloc/CString/CBytes 分配，零 Go 指针传入 CGo
	var cFormats *C.CGFormatEntry
	var allocatedPtrs []unsafe.Pointer
	defer func() {
		for _, p := range allocatedPtrs {
			C.free(p)
		}
	}()

	if len(formats) > 0 {
		rawArr := C.calloc(C.size_t(len(formats)), C.size_t(unsafe.Sizeof(C.CGFormatEntry{})))
		allocatedPtrs = append(allocatedPtrs, rawArr)
		cFormats = (*C.CGFormatEntry)(rawArr)
		entries := unsafe.Slice(cFormats, len(formats))
		for i, f := range formats {
			cUTI := C.CString(f.UTI)
			allocatedPtrs = append(allocatedPtrs, unsafe.Pointer(cUTI))
			var cBytes *C.uchar
			if len(f.Bytes) > 0 {
				rawPtr := C.CBytes(f.Bytes)
				allocatedPtrs = append(allocatedPtrs, rawPtr)
				cBytes = (*C.uchar)(rawPtr)
			}
			entries[i] = C.CGFormatEntry{
				uti:   cUTI,
				bytes: cBytes,
				len:   C.size_t(len(f.Bytes)),
			}
		}
	}

	var cFiles **C.char
	if len(fileURLs) > 0 {
		var ptrSample *C.char
		rawFiles := C.calloc(C.size_t(len(fileURLs)), C.size_t(unsafe.Sizeof(ptrSample)))
		allocatedPtrs = append(allocatedPtrs, rawFiles)
		cFiles = (**C.char)(rawFiles)
		ptrs := unsafe.Slice(cFiles, len(fileURLs))
		for i, u := range fileURLs {
			cs := C.CString(u)
			allocatedPtrs = append(allocatedPtrs, unsafe.Pointer(cs))
			ptrs[i] = cs
		}
	}

	seq := C.cg_write_pasteboard(cFormats, C.size_t(len(formats)), cFiles, C.size_t(len(fileURLs)), cMarker, C.long(expected))
	if seq == -2 {
		return -1, platform.ErrClipboardChanged
	}
	if seq < 0 {
		return -1, errors.New("write NSPasteboard failed")
	}
	return int64(seq), nil
}

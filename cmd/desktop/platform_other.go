//go:build !darwin && !windows && !linux

package main

import "clipgear/internal/platform"

type fallbackRuntimePlatform struct {
	*platform.MockPlatform
}

func newDesktopPlatform() desktopPlatform {
	return &fallbackRuntimePlatform{MockPlatform: platform.NewMockPlatform()}
}

func (p *fallbackRuntimePlatform) PrepareRuntime() {}

func (p *fallbackRuntimePlatform) AcquireSingleInstance(_ string, _ func()) (func(), bool) {
	return func() {}, false
}

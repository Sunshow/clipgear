//go:build darwin

package main

import "clipgear/internal/platform/darwin"

type darwinRuntimePlatform struct {
	*darwin.Adapter
}

func newDesktopPlatform() desktopPlatform {
	return &darwinRuntimePlatform{Adapter: darwin.NewAdapter()}
}

func (p *darwinRuntimePlatform) PrepareRuntime() {
	p.SetAccessoryPolicy()
}

func (p *darwinRuntimePlatform) AcquireSingleInstance(_ string, _ func()) (func(), bool) {
	return func() {}, false
}

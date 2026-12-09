package app

func SetShellOpenHookForTest(b *ClipGearBinding, fn func(action string, targets []string) error) {
	b.shellOpenHook = fn
}

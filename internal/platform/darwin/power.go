//go:build darwin

package darwin

/*
#include "bridge.h"
*/
import "C"

import "errors"

func (a *Adapter) SetPreventSleep(active bool, preventDisplay bool) error {
	act := 0
	if active {
		act = 1
	}
	disp := 0
	if preventDisplay {
		disp = 1
	}
	if C.cg_set_prevent_sleep(C.int(act), C.int(disp)) == 0 {
		return errors.New("无法更新 macOS 系统防休眠状态")
	}
	return nil
}

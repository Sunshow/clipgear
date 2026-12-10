package platform_test

import (
	"testing"

	"clipgear/internal/platform"
	"clipgear/pkg/model"
)

func TestComputeWindowActionRect_TilingMaximizeAndCenter(t *testing.T) {
	// 奇数宽高工作区（验证左右半屏、上下半屏与四角无缝拼接无 1px 缝隙）
	displays := []platform.DisplayBounds{
		{
			ID:       1,
			Frame:    platform.Rect{X: 0, Y: 0, W: 1921, H: 1080},
			WorkArea: platform.Rect{X: 0, Y: 25, W: 1921, H: 1005},
		},
	}
	curWin := platform.Rect{X: 200, Y: 150, W: 900, H: 600}
	defaultOpts := model.WindowActionOptions{CenterWidthPct: 70, CenterHeightPct: 70}

	// 1. 最大化（占满 WorkArea，而非全屏 Frame）
	maxRect, _, ok := platform.ComputeWindowActionRect(displays, curWin, model.WindowActionMaximize, defaultOpts)
	if !ok || maxRect != (platform.Rect{X: 0, Y: 25, W: 1921, H: 1005}) {
		t.Fatalf("Maximize = (%+v, %v), want WorkArea (0,25,1921,1005)", maxRect, ok)
	}

	// 2. 居中（默认 70% x 70% ≈ 50% 屏幕面积）
	center70, _, ok := platform.ComputeWindowActionRect(displays, curWin, model.WindowActionCenter, model.WindowActionOptions{})
	// round(1921 * 0.7) = 1345, round(1005 * 0.7) = 704
	if !ok || center70.W != 1345 || center70.H != 704 || center70.X != (1921-1345)/2 || center70.Y != 25+(1005-704)/2 {
		t.Fatalf("Center(default 70x70) = %+v, ok=%v", center70, ok)
	}

	// 自定义居中 50% x 80%
	centerCustom, _, ok := platform.ComputeWindowActionRect(displays, curWin, model.WindowActionCenter, model.WindowActionOptions{
		CenterWidthPct:  50,
		CenterHeightPct: 80,
	})
	if !ok || centerCustom.W != 961 || centerCustom.H != 804 {
		t.Fatalf("Center(50x80) = %+v, ok=%v", centerCustom, ok)
	}

	// 3. 左右半屏无缝贴合
	left, _, _ := platform.ComputeWindowActionRect(displays, curWin, model.WindowActionLeftHalf, defaultOpts)
	right, _, _ := platform.ComputeWindowActionRect(displays, curWin, model.WindowActionRightHalf, defaultOpts)
	if left != (platform.Rect{X: 0, Y: 25, W: 960, H: 1005}) {
		t.Fatalf("LeftHalf = %+v", left)
	}
	if right != (platform.Rect{X: 960, Y: 25, W: 961, H: 1005}) || left.Right() != right.X || right.Right() != 1921 {
		t.Fatalf("RightHalf = %+v (seam check failed)", right)
	}

	// 4. 上下半屏无缝贴合
	top, _, _ := platform.ComputeWindowActionRect(displays, curWin, model.WindowActionTopHalf, defaultOpts)
	bottom, _, _ := platform.ComputeWindowActionRect(displays, curWin, model.WindowActionBottomHalf, defaultOpts)
	if top != (platform.Rect{X: 0, Y: 25, W: 1921, H: 502}) {
		t.Fatalf("TopHalf = %+v", top)
	}
	if bottom != (platform.Rect{X: 0, Y: 527, W: 1921, H: 503}) || top.Bottom() != bottom.Y || bottom.Bottom() != 1030 {
		t.Fatalf("BottomHalf = %+v (seam check failed)", bottom)
	}

	// 5. 四角分屏无缝覆盖整个工作区
	tl, _, _ := platform.ComputeWindowActionRect(displays, curWin, model.WindowActionTopLeft, defaultOpts)
	tr, _, _ := platform.ComputeWindowActionRect(displays, curWin, model.WindowActionTopRight, defaultOpts)
	bl, _, _ := platform.ComputeWindowActionRect(displays, curWin, model.WindowActionBottomLeft, defaultOpts)
	br, _, _ := platform.ComputeWindowActionRect(displays, curWin, model.WindowActionBottomRight, defaultOpts)
	if tl != (platform.Rect{X: 0, Y: 25, W: 960, H: 502}) ||
		tr != (platform.Rect{X: 960, Y: 25, W: 961, H: 502}) ||
		bl != (platform.Rect{X: 0, Y: 527, W: 960, H: 503}) ||
		br != (platform.Rect{X: 960, Y: 527, W: 961, H: 503}) {
		t.Fatalf("Quarters mismatch: TL=%+v TR=%+v BL=%+v BR=%+v", tl, tr, bl, br)
	}

	// 6. 单屏下跨屏移动应安全返回 ok=false
	if _, _, ok := platform.ComputeWindowActionRect(displays, curWin, model.WindowActionNextMonitor, defaultOpts); ok {
		t.Fatal("expected NextMonitor on single display to return ok=false")
	}
}

func TestComputeWindowActionRect_MultiMonitorSpatialCycleAndProportionalScaling(t *testing.T) {
	// 故意乱序传入三台显示器：[中屏主屏(0,0,2560x1440), 右屏(2560,0,1920x1080), 左屏(-1440,180,1440x900)]
	displays := []platform.DisplayBounds{
		{
			ID:       10,
			Frame:    platform.Rect{X: 0, Y: 0, W: 2560, H: 1440},
			WorkArea: platform.Rect{X: 0, Y: 25, W: 2560, H: 1335},
		},
		{
			ID:       30,
			Frame:    platform.Rect{X: 2560, Y: 0, W: 1920, H: 1080},
			WorkArea: platform.Rect{X: 2560, Y: 25, W: 1920, H: 1055},
		},
		{
			ID:       20,
			Frame:    platform.Rect{X: -1440, Y: 180, W: 1440, H: 900},
			WorkArea: platform.Rect{X: -1440, Y: 205, W: 1440, H: 875},
		},
	}

	// 中屏右半边窗口 (1280, 25, 1280, 1335)
	midRightHalf := platform.Rect{X: 1280, Y: 25, W: 1280, H: 1335}

	// NextMonitor: 中屏 -> 右屏，保持右半边比例 (2560 + 960 = 3520, 25, 960, 1055)
	toRight, rightWork, ok := platform.ComputeWindowActionRect(displays, midRightHalf, model.WindowActionNextMonitor, model.WindowActionOptions{})
	if !ok || rightWork.X != 2560 || toRight != (platform.Rect{X: 3520, Y: 25, W: 960, H: 1055}) {
		t.Fatalf("Mid -> NextMonitor(Right) = %+v (work=%+v, ok=%v), want (3520,25,960,1055)", toRight, rightWork, ok)
	}

	// NextMonitor wrap-around: 右屏 -> 左屏，依然保持右半边比例 (-1440 + 720 = -720, 205, 720, 875)
	toLeftWrap, leftWork, ok := platform.ComputeWindowActionRect(displays, toRight, model.WindowActionNextMonitor, model.WindowActionOptions{})
	if !ok || leftWork.X != -1440 || toLeftWrap != (platform.Rect{X: -720, Y: 205, W: 720, H: 875}) {
		t.Fatalf("Right -> NextMonitor(Left wrap) = %+v (work=%+v, ok=%v), want (-720,205,720,875)", toLeftWrap, leftWork, ok)
	}

	// PrevMonitor wrap-around: 左屏 -> 右屏
	backToRight, _, ok := platform.ComputeWindowActionRect(displays, toLeftWrap, model.WindowActionPrevMonitor, model.WindowActionOptions{})
	if !ok || backToRight != (platform.Rect{X: 3520, Y: 25, W: 960, H: 1055}) {
		t.Fatalf("Left -> PrevMonitor(Right wrap) = %+v, want (3520,25,960,1055)", backToRight)
	}
}

func TestAdjustPositionForConstrainedSize(t *testing.T) {
	work := platform.Rect{X: 0, Y: 25, W: 1920, H: 1000}

	// 不可缩放小窗（如计算器 260x420）执行右下角动作 -> 紧贴右下边缘
	targetBR := platform.Rect{X: 960, Y: 525, W: 960, H: 500}
	ax, ay := platform.AdjustPositionForConstrainedSize(model.WindowActionBottomRight, work, targetBR, 260, 420)
	if ax != 1920-260 || ay != 1025-420 {
		t.Fatalf("BottomRight fixed-size window = (%d, %d), want (%d, %d)", ax, ay, 1920-260, 1025-420)
	}

	// 不可缩放小窗执行居中动作 -> 以实际尺寸正中对齐
	targetCenter := platform.Rect{X: 288, Y: 175, W: 1344, H: 700}
	cx, cy := platform.AdjustPositionForConstrainedSize(model.WindowActionCenter, work, targetCenter, 260, 420)
	if cx != (1920-260)/2 || cy != 25+(1000-420)/2 {
		t.Fatalf("Center fixed-size window = (%d, %d), want (%d, %d)", cx, cy, (1920-260)/2, 25+(1000-420)/2)
	}

	// 具有最小宽度限制（如 minW=1100 > 半屏 960）的窗口放在右半屏 -> 向左回退确保右边缘不溢出显示器
	targetRH := platform.Rect{X: 960, Y: 25, W: 960, H: 1000}
	rx, ry := platform.AdjustPositionForConstrainedSize(model.WindowActionRightHalf, work, targetRH, 1100, 1000)
	if rx != 1920-1100 || ry != 25 {
		t.Fatalf("RightHalf min-width window = (%d, %d), want (%d, 25)", rx, ry, 1920-1100)
	}
}

package platform

import (
	"cmp"
	"math"
	"slices"

	"clipgear/pkg/model"
)

// Rect 表示以主显示器左上角为原点（X 向右递增，Y 向下递增）的逻辑屏幕坐标矩形。
type Rect struct {
	X int
	Y int
	W int
	H int
}

func (r Rect) Right() int {
	return r.X + r.W
}

func (r Rect) Bottom() int {
	return r.Y + r.H
}

func (r Rect) CenterX() float64 {
	return float64(r.X) + float64(r.W)/2.0
}

func (r Rect) CenterY() float64 {
	return float64(r.Y) + float64(r.H)/2.0
}

func (r Rect) IntersectArea(other Rect) int64 {
	left := max(r.X, other.X)
	top := max(r.Y, other.Y)
	right := min(r.Right(), other.Right())
	bottom := min(r.Bottom(), other.Bottom())
	if right <= left || bottom <= top {
		return 0
	}
	return int64(right-left) * int64(bottom-top)
}

func (r Rect) distanceSquaredToPoint(px, py float64) float64 {
	var dx, dy float64
	if px < float64(r.X) {
		dx = float64(r.X) - px
	} else if px > float64(r.Right()) {
		dx = px - float64(r.Right())
	}
	if py < float64(r.Y) {
		dy = float64(r.Y) - py
	} else if py > float64(r.Bottom()) {
		dy = py - float64(r.Bottom())
	}
	return dx*dx + dy*dy
}

// DisplayBounds 描述单个显示器的物理/逻辑全屏边界 Frame 与扣除菜单栏/Dock/任务栏后的可用工作区 WorkArea。
type DisplayBounds struct {
	ID       int
	Frame    Rect
	WorkArea Rect
}

func (d DisplayBounds) EffectiveWorkArea() Rect {
	if d.WorkArea.W > 0 && d.WorkArea.H > 0 {
		return d.WorkArea
	}
	return d.Frame
}

// SortDisplaysSpatially 按屏幕空间位置从左到右（X 升序）、同列从上到下（Y 升序）稳定排序，
// 确保「上一屏幕 / 下一屏幕」与物理排列方向一致。
func SortDisplaysSpatially(displays []DisplayBounds) []DisplayBounds {
	out := slices.Clone(displays)
	slices.SortStableFunc(out, func(a, b DisplayBounds) int {
		if c := cmp.Compare(a.Frame.X, b.Frame.X); c != 0 {
			return c
		}
		if c := cmp.Compare(a.Frame.Y, b.Frame.Y); c != 0 {
			return c
		}
		return cmp.Compare(a.ID, b.ID)
	})
	return out
}

// SelectDisplayForWindow 选择与当前窗口重叠面积最大的显示器；若窗口完全偏离屏幕则选择距离窗口中心最近的显示器。
func SelectDisplayForWindow(displays []DisplayBounds, win Rect) int {
	if len(displays) == 0 {
		return -1
	}
	bestIdx := 0
	var bestFrameArea int64
	var bestWorkArea int64
	for i, d := range displays {
		fa := win.IntersectArea(d.Frame)
		wa := win.IntersectArea(d.EffectiveWorkArea())
		if fa > bestFrameArea || (fa == bestFrameArea && fa > 0 && wa > bestWorkArea) {
			bestFrameArea = fa
			bestWorkArea = wa
			bestIdx = i
		}
	}
	if bestFrameArea > 0 {
		return bestIdx
	}

	cx := win.CenterX()
	cy := win.CenterY()
	bestDist := math.Inf(1)
	for i, d := range displays {
		dist := d.Frame.distanceSquaredToPoint(cx, cy)
		if dist < bestDist {
			bestDist = dist
			bestIdx = i
		}
	}
	return bestIdx
}

func NormalizeWindowCenterOptions(opts model.WindowActionOptions) (widthPct, heightPct int) {
	widthPct = opts.CenterWidthPct
	if widthPct <= 0 {
		widthPct = model.DefaultWindowCenterWidthPct
	} else if widthPct < model.MinWindowCenterPct {
		widthPct = model.MinWindowCenterPct
	} else if widthPct > model.MaxWindowCenterPct {
		widthPct = model.MaxWindowCenterPct
	}

	heightPct = opts.CenterHeightPct
	if heightPct <= 0 {
		heightPct = model.DefaultWindowCenterHeightPct
	} else if heightPct < model.MinWindowCenterPct {
		heightPct = model.MinWindowCenterPct
	} else if heightPct > model.MaxWindowCenterPct {
		heightPct = model.MaxWindowCenterPct
	}
	return widthPct, heightPct
}

// ComputeWindowActionRect 根据显示器拓扑、当前窗口矩形与目标动作计算目标窗口矩形。
// 返回值 orderedDisplays 为空间排序后的显示器切片，targetDisplayIdx 为目标显示器在 orderedDisplays 中的下标。
// 当单显示器执行跨屏移动或显示器列表为空时，ok 返回 false。
func ComputeWindowActionRect(
	displays []DisplayBounds,
	win Rect,
	action model.WindowAction,
	opts model.WindowActionOptions,
) (target Rect, targetWork Rect, ok bool) {
	if len(displays) == 0 {
		return Rect{}, Rect{}, false
	}
	ordered := SortDisplaysSpatially(displays)
	curIdx := SelectDisplayForWindow(ordered, win)
	if curIdx < 0 {
		return Rect{}, Rect{}, false
	}
	work := ordered[curIdx].EffectiveWorkArea()
	if work.W <= 0 || work.H <= 0 {
		return Rect{}, Rect{}, false
	}

	lw := work.W / 2
	rw := work.W - lw
	th := work.H / 2
	bh := work.H - th

	switch action {
	case model.WindowActionMaximize:
		return work, work, true

	case model.WindowActionCenter:
		wPct, hPct := NormalizeWindowCenterOptions(opts)
		w := max(1, min(work.W, int(math.Round(float64(work.W)*float64(wPct)/100.0))))
		h := max(1, min(work.H, int(math.Round(float64(work.H)*float64(hPct)/100.0))))
		x := work.X + (work.W-w)/2
		y := work.Y + (work.H-h)/2
		return Rect{X: x, Y: y, W: w, H: h}, work, true

	case model.WindowActionLeftHalf:
		return Rect{X: work.X, Y: work.Y, W: lw, H: work.H}, work, true

	case model.WindowActionRightHalf:
		return Rect{X: work.X + lw, Y: work.Y, W: rw, H: work.H}, work, true

	case model.WindowActionTopHalf:
		return Rect{X: work.X, Y: work.Y, W: work.W, H: th}, work, true

	case model.WindowActionBottomHalf:
		return Rect{X: work.X, Y: work.Y + th, W: work.W, H: bh}, work, true

	case model.WindowActionTopLeft:
		return Rect{X: work.X, Y: work.Y, W: lw, H: th}, work, true

	case model.WindowActionTopRight:
		return Rect{X: work.X + lw, Y: work.Y, W: rw, H: th}, work, true

	case model.WindowActionBottomLeft:
		return Rect{X: work.X, Y: work.Y + th, W: lw, H: bh}, work, true

	case model.WindowActionBottomRight:
		return Rect{X: work.X + lw, Y: work.Y + th, W: rw, H: bh}, work, true

	case model.WindowActionPrevMonitor, model.WindowActionNextMonitor:
		if len(ordered) <= 1 {
			return win, work, false
		}
		dstIdx := (curIdx + 1) % len(ordered)
		if action == model.WindowActionPrevMonitor {
			dstIdx = (curIdx - 1 + len(ordered)) % len(ordered)
		}
		dstWork := ordered[dstIdx].EffectiveWorkArea()
		if dstWork.W <= 0 || dstWork.H <= 0 {
			return win, work, false
		}
		return mapWindowRectBetweenWorkAreas(win, work, dstWork), dstWork, true

	default:
		return Rect{}, Rect{}, false
	}
}

func mapWindowRectBetweenWorkAreas(win Rect, srcWork, dstWork Rect) Rect {
	relLeft := float64(win.X-srcWork.X) / float64(srcWork.W)
	relRight := float64(win.Right()-srcWork.X) / float64(srcWork.W)
	relTop := float64(win.Y-srcWork.Y) / float64(srcWork.H)
	relBottom := float64(win.Bottom()-srcWork.Y) / float64(srcWork.H)

	x1 := dstWork.X + int(math.Round(relLeft*float64(dstWork.W)))
	x2 := dstWork.X + int(math.Round(relRight*float64(dstWork.W)))
	y1 := dstWork.Y + int(math.Round(relTop*float64(dstWork.H)))
	y2 := dstWork.Y + int(math.Round(relBottom*float64(dstWork.H)))

	w := x2 - x1
	h := y2 - y1

	minW := min(60, dstWork.W)
	minH := min(50, dstWork.H)
	if w < minW {
		w = minW
	}
	if w > dstWork.W {
		w = dstWork.W
	}
	if h < minH {
		h = minH
	}
	if h > dstWork.H {
		h = dstWork.H
	}

	x := x1
	y := y1
	if x+w > dstWork.Right() {
		x = dstWork.Right() - w
	}
	if x < dstWork.X {
		x = dstWork.X
	}
	if y+h > dstWork.Bottom() {
		y = dstWork.Bottom() - h
	}
	if y < dstWork.Y {
		y = dstWork.Y
	}
	return Rect{X: x, Y: y, W: w, H: h}
}

// AdjustPositionForConstrainedSize 在目标窗口受最小/最大尺寸限制或不可缩放（如计算器、终端字符网格）时，
// 按动作对齐语义微调左上角坐标，保证右半屏/右下角紧贴右边缘与底边缘、居中保持视觉正中，且不越过菜单栏或屏幕边界。
func AdjustPositionForConstrainedSize(
	action model.WindowAction,
	work Rect,
	target Rect,
	actualW, actualH int,
) (adjX, adjY int) {
	if actualW <= 0 || actualH <= 0 || (actualW == target.W && actualH == target.H) {
		return target.X, target.Y
	}
	adjX = target.X
	adjY = target.Y

	switch action {
	case model.WindowActionCenter, model.WindowActionMaximize:
		adjX = work.X + (work.W-actualW)/2
		adjY = work.Y + (work.H-actualH)/2
	case model.WindowActionRightHalf, model.WindowActionTopRight:
		adjX = work.Right() - actualW
	case model.WindowActionBottomHalf, model.WindowActionBottomLeft:
		adjY = work.Bottom() - actualH
	case model.WindowActionBottomRight:
		adjX = work.Right() - actualW
		adjY = work.Bottom() - actualH
	}

	if actualW <= work.W {
		if adjX+actualW > work.Right() {
			adjX = work.Right() - actualW
		}
		if adjX < work.X {
			adjX = work.X
		}
	} else {
		adjX = work.X
	}

	if actualH <= work.H {
		if adjY+actualH > work.Bottom() {
			adjY = work.Bottom() - actualH
		}
		if adjY < work.Y {
			adjY = work.Y
		}
	} else {
		adjY = work.Y
	}
	return adjX, adjY
}

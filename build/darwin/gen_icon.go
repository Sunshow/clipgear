//go:build ignore

package main

import (
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"os/exec"
	"path/filepath"
)

func smoothStep(edge0, edge1, x float64) float64 {
	t := math.Max(0, math.Min(1, (x-edge0)/(edge1-edge0)))
	return t * t * (3 - 2*t)
}

func sdRoundedBox(px, py, cx, cy, halfW, halfH, radius float64) float64 {
	dx := math.Abs(px-cx) - halfW + radius
	dy := math.Abs(py-cy) - halfH + radius
	outside := math.Hypot(math.Max(dx, 0), math.Max(dy, 0))
	inside := math.Min(math.Max(dx, dy), 0)
	return outside + inside - radius
}

func blend(dst, src color.NRGBA, cov float64) color.NRGBA {
	sa := (float64(src.A) / 255.0) * cov
	if sa <= 0 {
		return dst
	}
	da := float64(dst.A) / 255.0
	outA := sa + da*(1-sa)
	if outA <= 0 {
		return color.NRGBA{}
	}
	r := (float64(src.R)*sa + float64(dst.R)*da*(1-sa)) / outA
	g := (float64(src.G)*sa + float64(dst.G)*da*(1-sa)) / outA
	b := (float64(src.B)*sa + float64(dst.B)*da*(1-sa)) / outA
	return color.NRGBA{
		R: uint8(math.Round(math.Max(0, math.Min(255, r)))),
		G: uint8(math.Round(math.Max(0, math.Min(255, g)))),
		B: uint8(math.Round(math.Max(0, math.Min(255, b)))),
		A: uint8(math.Round(math.Max(0, math.Min(255, outA*255)))),
	}
}

func renderIcon(size int) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	s := float64(size)
	aa := math.Max(1.0, s/512.0)

	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			px := float64(x) + 0.5
			py := float64(y) + 0.5
			nx := px / s
			ny := py / s

			var pxCol color.NRGBA

			// 1. macOS 圆角矩形底座（蓝青渐变）
			bgDist := sdRoundedBox(px, py, 0.5*s, 0.5*s, 0.41*s, 0.41*s, 0.185*s)
			bgCov := 1.0 - smoothStep(-aa, aa, bgDist)
			if bgCov > 0 {
				t := math.Max(0, math.Min(1, 0.35*nx+0.65*ny))
				bgCol := color.NRGBA{
					R: uint8(24 + 22*(1-t)),
					G: uint8(82 + 78*(1-t)),
					B: uint8(208 + 38*(1-t)),
					A: 255,
				}
				pxCol = blend(pxCol, bgCol, bgCov)

				// 2. 白色剪贴板主体卡片
				boardDist := sdRoundedBox(px, py, 0.5*s, 0.53*s, 0.225*s, 0.26*s, 0.048*s)
				boardCov := (1.0 - smoothStep(-aa, aa, boardDist)) * bgCov
				if boardCov > 0 {
					pxCol = blend(pxCol, color.NRGBA{R: 248, G: 251, B: 255, A: 250}, boardCov)
				}

				// 3. 顶部金属夹扣底座（深海蓝切槽 + 亮白夹头）
				notchDist := sdRoundedBox(px, py, 0.5*s, 0.27*s, 0.115*s, 0.05*s, 0.024*s)
				notchCov := (1.0 - smoothStep(-aa, aa, notchDist)) * bgCov
				if notchCov > 0 {
					pxCol = blend(pxCol, color.NRGBA{R: 30, G: 96, B: 218, A: 255}, notchCov)
				}
				claspDist := sdRoundedBox(px, py, 0.5*s, 0.265*s, 0.09*s, 0.036*s, 0.018*s)
				claspCov := (1.0 - smoothStep(-aa, aa, claspDist)) * bgCov
				if claspCov > 0 {
					pxCol = blend(pxCol, color.NRGBA{R: 255, G: 255, B: 255, A: 255}, claspCov)
				}

				// 4. 剪贴板内部三条胶囊记录线（高亮第一条代表当前选中项）
				lines := []struct {
					cy    float64
					halfW float64
					col   color.NRGBA
				}{
					{0.44 * s, 0.145 * s, color.NRGBA{R: 37, G: 99, B: 235, A: 255}},
					{0.55 * s, 0.145 * s, color.NRGBA{R: 148, G: 163, B: 184, A: 235}},
					{0.66 * s, 0.105 * s, color.NRGBA{R: 148, G: 163, B: 184, A: 215}},
				}
				for _, ln := range lines {
					cx := 0.5 * s
					if ln.halfW < 0.14*s {
						cx = (0.5 - (0.145 - ln.halfW/s)) * s
					}
					ld := sdRoundedBox(px, py, cx, ln.cy, ln.halfW, 0.024*s, 0.024*s)
					lc := (1.0 - smoothStep(-aa, aa, ld)) * bgCov
					if lc > 0 {
						pxCol = blend(pxCol, ln.col, lc)
					}
				}
			}
			img.SetNRGBA(x, y, pxCol)
		}
	}
	return img
}

func writePNG(path string, img image.Image) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()
	return png.Encode(f, img)
}

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: go run build/darwin/gen_icon.go <output.icns>")
		os.Exit(2)
	}
	outPath := os.Args[1]
	if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
		fmt.Fprintf(os.Stderr, "mkdir output dir: %v\n", err)
		os.Exit(1)
	}

	tmpDir, err := os.MkdirTemp("", "clipgear-icon-*")
	if err != nil {
		fmt.Fprintf(os.Stderr, "mktemp: %v\n", err)
		os.Exit(1)
	}
	defer os.RemoveAll(tmpDir)

	iconsetDir := filepath.Join(tmpDir, "AppIcon.iconset")
	if err := os.MkdirAll(iconsetDir, 0o755); err != nil {
		fmt.Fprintf(os.Stderr, "mkdir iconset: %v\n", err)
		os.Exit(1)
	}

	specs := []struct {
		name string
		size int
	}{
		{"icon_16x16.png", 16},
		{"icon_16x16@2x.png", 32},
		{"icon_32x32.png", 32},
		{"icon_32x32@2x.png", 64},
		{"icon_128x128.png", 128},
		{"icon_128x128@2x.png", 256},
		{"icon_256x256.png", 256},
		{"icon_256x256@2x.png", 512},
		{"icon_512x512.png", 512},
		{"icon_512x512@2x.png", 1024},
	}

	cache := map[int]*image.NRGBA{}
	for _, sp := range specs {
		img, ok := cache[sp.size]
		if !ok {
			img = renderIcon(sp.size)
			cache[sp.size] = img
		}
		if err := writePNG(filepath.Join(iconsetDir, sp.name), img); err != nil {
			fmt.Fprintf(os.Stderr, "write %s: %v\n", sp.name, err)
			os.Exit(1)
		}
	}

	cmd := exec.Command("iconutil", "-c", "icns", "-o", outPath, iconsetDir)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		fmt.Fprintf(os.Stderr, "iconutil failed: %v\n", err)
		os.Exit(1)
	}
}

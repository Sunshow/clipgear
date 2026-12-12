//go:build ignore

package main

import (
	"debug/elf"
	"flag"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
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

			// 1. 圆角矩形底座（蓝青渐变）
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
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()
	return png.Encode(f, img)
}

func verifyELF(binPath, expectedArch string) error {
	f, err := elf.Open(binPath)
	if err != nil {
		return fmt.Errorf("open ELF %q: %w", binPath, err)
	}
	defer f.Close()

	if f.Class != elf.ELFCLASS64 {
		return fmt.Errorf("unexpected ELF class %v in %s (want 64-bit)", f.Class, binPath)
	}
	if f.Type != elf.ET_EXEC && f.Type != elf.ET_DYN {
		return fmt.Errorf("unexpected ELF type %v in %s (want ET_EXEC or ET_DYN)", f.Type, binPath)
	}

	switch expectedArch {
	case "", "any":
		return nil
	case "amd64", "x64", "x86_64":
		if f.Machine != elf.EM_X86_64 {
			return fmt.Errorf("ELF machine mismatch: got %v, want EM_X86_64", f.Machine)
		}
	case "arm64", "aarch64":
		if f.Machine != elf.EM_AARCH64 {
			return fmt.Errorf("ELF machine mismatch: got %v, want EM_AARCH64", f.Machine)
		}
	default:
		return fmt.Errorf("unsupported expected arch %q", expectedArch)
	}
	return nil
}

func main() {
	size := flag.Int("size", 256, "output PNG icon size in pixels")
	verifyPath := flag.String("verify-elf", "", "verify a compiled Linux ELF executable instead of generating an icon")
	arch := flag.String("arch", "", "expected architecture when using -verify-elf (amd64 or arm64)")
	outFlag := flag.String("png", "", "output PNG path (can also be passed as positional arg)")
	flag.Parse()

	if *verifyPath != "" {
		if err := verifyELF(*verifyPath, *arch); err != nil {
			fmt.Fprintf(os.Stderr, "ELF verification failed: %v\n", err)
			os.Exit(1)
		}
		return
	}

	outPath := *outFlag
	if outPath == "" && flag.NArg() > 0 {
		outPath = flag.Arg(0)
	}
	if outPath == "" {
		fmt.Fprintln(os.Stderr, "usage: go run build/linux/gen_icon.go [-size 256] <output.png>")
		os.Exit(2)
	}
	if *size < 16 || *size > 2048 {
		fmt.Fprintf(os.Stderr, "invalid icon size %d (must be between 16 and 2048)\n", *size)
		os.Exit(2)
	}

	img := renderIcon(*size)
	if err := writePNG(outPath, img); err != nil {
		fmt.Fprintf(os.Stderr, "write %s: %v\n", outPath, err)
		os.Exit(1)
	}
}

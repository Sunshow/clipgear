package model

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"image"
	"image/color"
	"image/gif"
	_ "image/jpeg"
	_ "image/png"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	_ "golang.org/x/image/bmp"
	_ "golang.org/x/image/tiff"
	_ "golang.org/x/image/webp"
)

func NewID() (string, error) {
	id, err := uuid.NewV7()
	if err != nil {
		return "", err
	}
	return id.String(), nil
}

func NewDeviceID() string {
	return uuid.NewString()
}

func NormalizeFilePaths(paths []string) []string {
	seen := make(map[string]struct{}, len(paths))
	out := make([]string, 0, len(paths))
	for _, p := range paths {
		trimmed := strings.TrimSpace(p)
		if trimmed == "" {
			continue
		}
		cleaned := filepath.Clean(trimmed)
		if _, ok := seen[cleaned]; ok {
			continue
		}
		seen[cleaned] = struct{}{}
		out = append(out, cleaned)
	}
	sort.Strings(out)
	return out
}

func HashFiles(paths []string) string {
	norm := NormalizeFilePaths(paths)
	h := sha256.New()
	h.Write([]byte("file:"))
	h.Write([]byte(strings.Join(norm, "\n")))
	return hex.EncodeToString(h.Sum(nil))
}

// HashImageFromDecoded 按规范化非预乘 NRGBA 像素矩阵与宽高生成跨编码器一致的图像内容去重哈希。
func HashImageFromDecoded(img image.Image) string {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	hasher := sha256.New()
	hasher.Write([]byte("image-pixels:v1:"))
	var dim [8]byte
	binary.BigEndian.PutUint32(dim[0:4], uint32(w))
	binary.BigEndian.PutUint32(dim[4:8], uint32(h))
	hasher.Write(dim[:])

	switch src := img.(type) {
	case *image.NRGBA:
		for y := b.Min.Y; y < b.Max.Y; y++ {
			off := src.PixOffset(b.Min.X, y)
			hasher.Write(src.Pix[off : off+w*4])
		}
	case *image.RGBA:
		row := make([]byte, w*4)
		for y := b.Min.Y; y < b.Max.Y; y++ {
			srcOff := src.PixOffset(b.Min.X, y)
			srcRow := src.Pix[srcOff : srcOff+w*4]
			for i := 0; i < w*4; i += 4 {
				a := srcRow[i+3]
				if a == 0xff {
					row[i] = srcRow[i]
					row[i+1] = srcRow[i+1]
					row[i+2] = srcRow[i+2]
					row[i+3] = 0xff
				} else if a == 0 {
					row[i], row[i+1], row[i+2], row[i+3] = 0, 0, 0, 0
				} else {
					a32 := uint32(a)
					row[i] = uint8((uint32(srcRow[i])*0xff + a32/2) / a32)
					row[i+1] = uint8((uint32(srcRow[i+1])*0xff + a32/2) / a32)
					row[i+2] = uint8((uint32(srcRow[i+2])*0xff + a32/2) / a32)
					row[i+3] = a
				}
			}
			hasher.Write(row)
		}
	default:
		row := make([]byte, w*4)
		for y := b.Min.Y; y < b.Max.Y; y++ {
			for x := 0; x < w; x++ {
				c := color.NRGBAModel.Convert(img.At(b.Min.X+x, y)).(color.NRGBA)
				i := x * 4
				row[i] = c.R
				row[i+1] = c.G
				row[i+2] = c.B
				row[i+3] = c.A
			}
			hasher.Write(row)
		}
	}
	return hex.EncodeToString(hasher.Sum(nil))
}

func HashImage(normalizedPNG []byte) string {
	if len(normalizedPNG) > 0 {
		if bytes.HasPrefix(normalizedPNG, []byte("GIF8")) {
			if g, err := gif.DecodeAll(bytes.NewReader(normalizedPNG)); err == nil && len(g.Image) > 1 {
				h := sha256.New()
				h.Write([]byte("image:"))
				h.Write(normalizedPNG)
				return hex.EncodeToString(h.Sum(nil))
			}
		}
		if img, _, err := image.Decode(bytes.NewReader(normalizedPNG)); err == nil {
			if b := img.Bounds(); b.Dx() > 0 && b.Dy() > 0 {
				return HashImageFromDecoded(img)
			}
		}
	}
	h := sha256.New()
	h.Write([]byte("image:"))
	h.Write(normalizedPNG)
	return hex.EncodeToString(h.Sum(nil))
}

func HashText(plainText string) string {
	h := sha256.New()
	h.Write([]byte("text:"))
	h.Write([]byte(plainText))
	return hex.EncodeToString(h.Sum(nil))
}

// NormalizePhraseEcho accounts for clipboard encodings and a line ending appended on submit.
// Preserve indentation, spaces, punctuation and internal line breaks.
func NormalizePhraseEcho(text string) string {
	text = strings.TrimLeft(text, "\uFEFF")
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	return strings.TrimRight(text, "\n")
}

func MakeSnippet(s string, maxRunes int) (snippet string, truncated bool) {
	if maxRunes <= 0 {
		return "", len(s) > 0
	}
	if utf8.RuneCountInString(s) <= maxRunes {
		return s, false
	}
	count := 0
	for idx := range s {
		if count == maxRunes {
			return s[:idx], true
		}
		count++
	}
	return s, false
}

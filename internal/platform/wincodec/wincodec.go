package wincodec

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	"image/color"
	_ "image/gif"
	_ "image/jpeg"
	"image/png"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	_ "golang.org/x/image/tiff"
	_ "golang.org/x/image/webp"
)

const (
	cfHTMLHeaderTemplate = "Version:0.9\r\nStartHTML:%010d\r\nEndHTML:%010d\r\nStartFragment:%010d\r\nEndFragment:%010d\r\n"
	cfHTMLHeaderLen      = 105 // Exact byte length of formatted cfHTMLHeaderTemplate for 10-digit offsets

	startFragMarker = "<!--StartFragment-->"
	endFragMarker   = "<!--EndFragment-->"
)

// ParseCFHTML extracts UTF-8 HTML payload from a Windows "HTML Format" (CF_HTML) clipboard buffer.
// If the input does not carry a CF_HTML header, it returns trimmed UTF-8 HTML bytes directly.
func ParseCFHTML(raw []byte) []byte {
	trimmed := bytes.TrimRight(raw, "\x00")
	if len(trimmed) == 0 {
		return nil
	}
	if !bytes.HasPrefix(trimmed, []byte("Version:")) {
		return bytes.Clone(trimmed)
	}

	startHTML := parseCFHTMLOffset(trimmed, "StartHTML:")
	endHTML := parseCFHTMLOffset(trimmed, "EndHTML:")
	startFrag := parseCFHTMLOffset(trimmed, "StartFragment:")
	endFrag := parseCFHTMLOffset(trimmed, "EndFragment:")

	// Prefer StartHTML..EndHTML when valid so <head><style>...</style></head> metadata is preserved
	// for both CSS color extraction and rich-text paste roundtrips.
	if startHTML >= 0 && endHTML > startHTML && endHTML <= len(trimmed) {
		slice := bytes.TrimSpace(trimmed[startHTML:endHTML])
		if len(slice) > 0 {
			return bytes.Clone(slice)
		}
	}
	if startFrag >= 0 && endFrag > startFrag && endFrag <= len(trimmed) {
		slice := bytes.TrimSpace(trimmed[startFrag:endFrag])
		if len(slice) > 0 {
			return bytes.Clone(slice)
		}
	}

	// Fallback: strip header lines up to the first "<" tag.
	if idx := bytes.IndexByte(trimmed, '<'); idx >= 0 {
		return bytes.Clone(trimmed[idx:])
	}
	return bytes.Clone(trimmed)
}

func parseCFHTMLOffset(buf []byte, key string) int {
	limit := min(len(buf), 512)
	head := string(buf[:limit])
	idx := strings.Index(head, key)
	if idx < 0 {
		return -1
	}
	rest := head[idx+len(key):]
	end := strings.IndexAny(rest, "\r\n")
	if end >= 0 {
		rest = rest[:end]
	}
	val, err := strconv.Atoi(strings.TrimSpace(rest))
	if err != nil {
		return -1
	}
	return val
}

// BuildCFHTML wraps UTF-8 HTML bytes into a valid Windows "HTML Format" (CF_HTML) payload
// with exact UTF-8 byte offsets and a trailing NUL terminator for HGLOBAL clipboard storage.
func BuildCFHTML(htmlBytes []byte) []byte {
	clean := bytes.TrimRight(htmlBytes, "\x00")
	if len(clean) == 0 {
		return nil
	}
	if bytes.HasPrefix(clean, []byte("Version:")) && bytes.Contains(clean, []byte("StartFragment:")) {
		out := make([]byte, len(clean)+1)
		copy(out, clean)
		return out
	}

	var body []byte
	var fragStartRel, fragEndRel int

	sIdx := bytes.Index(clean, []byte(startFragMarker))
	eIdx := bytes.Index(clean, []byte(endFragMarker))
	if sIdx >= 0 && eIdx > sIdx+len(startFragMarker) {
		body = clean
		fragStartRel = sIdx + len(startFragMarker)
		fragEndRel = eIdx
	} else {
		prefix := "<html>\r\n<body>\r\n" + startFragMarker
		suffix := endFragMarker + "\r\n</body>\r\n</html>"
		body = make([]byte, 0, len(prefix)+len(clean)+len(suffix))
		body = append(body, prefix...)
		fragStartRel = len(body)
		body = append(body, clean...)
		fragEndRel = len(body)
		body = append(body, suffix...)
	}

	startHTML := cfHTMLHeaderLen
	endHTML := cfHTMLHeaderLen + len(body)
	startFrag := cfHTMLHeaderLen + fragStartRel
	endFrag := cfHTMLHeaderLen + fragEndRel

	header := fmt.Sprintf(cfHTMLHeaderTemplate, startHTML, endHTML, startFrag, endFrag)
	out := make([]byte, 0, len(header)+len(body)+1)
	out = append(out, header...)
	out = append(out, body...)
	out = append(out, 0)
	return out
}

const (
	biRGB            = 0
	biBitfields      = 3
	biPNG            = 5
	biAlphaBitfields = 6
)

// DIBToPNG converts a Windows CF_DIB or CF_DIBV5 memory block (BITMAPINFOHEADER / V4 / V5) into PNG bytes.
func DIBToPNG(dib []byte) ([]byte, error) {
	if len(dib) < 40 {
		return nil, errors.New("dib buffer smaller than BITMAPINFOHEADER (40 bytes)")
	}
	biSize := binary.LittleEndian.Uint32(dib[0:4])
	if biSize < 40 || int(biSize) > len(dib) {
		return nil, fmt.Errorf("invalid dib header size %d (buf len %d)", biSize, len(dib))
	}

	width := int(int32(binary.LittleEndian.Uint32(dib[4:8])))
	rawHeight := int(int32(binary.LittleEndian.Uint32(dib[8:12])))
	planes := binary.LittleEndian.Uint16(dib[12:14])
	bitCount := binary.LittleEndian.Uint16(dib[14:16])
	compression := binary.LittleEndian.Uint32(dib[16:20])
	clrUsed := binary.LittleEndian.Uint32(dib[32:36])

	if planes != 1 || width <= 0 || rawHeight == 0 || width > 32768 {
		return nil, fmt.Errorf("unsupported dib dimensions %dx%d planes=%d", width, rawHeight, planes)
	}
	topDown := rawHeight < 0
	height := rawHeight
	if height < 0 {
		height = -height
	}
	if height > 32768 {
		return nil, fmt.Errorf("unsupported dib height %d", height)
	}

	if compression == biPNG {
		pixelOffset := int(biSize)
		if pixelOffset >= len(dib) {
			return nil, errors.New("dib BI_PNG payload empty")
		}
		if _, err := png.DecodeConfig(bytes.NewReader(dib[pixelOffset:])); err != nil {
			return nil, fmt.Errorf("decode embedded dib png: %w", err)
		}
		return bytes.Clone(dib[pixelOffset:]), nil
	}
	if compression != biRGB && compression != biBitfields && compression != biAlphaBitfields {
		return nil, fmt.Errorf("unsupported dib compression %d", compression)
	}

	var rMask, gMask, bMask, aMask uint32
	tableOffset := int(biSize)

	if compression == biBitfields || compression == biAlphaBitfields {
		if biSize >= 108 {
			// BITMAPV4HEADER / BITMAPV5HEADER embed channel masks inside the header at 40..56
			rMask = binary.LittleEndian.Uint32(dib[40:44])
			gMask = binary.LittleEndian.Uint32(dib[44:48])
			bMask = binary.LittleEndian.Uint32(dib[48:52])
			aMask = binary.LittleEndian.Uint32(dib[52:56])
		} else {
			need := 12
			if compression == biAlphaBitfields {
				need = 16
			}
			if tableOffset+need > len(dib) {
				return nil, errors.New("dib truncated before bitfield masks")
			}
			rMask = binary.LittleEndian.Uint32(dib[tableOffset : tableOffset+4])
			gMask = binary.LittleEndian.Uint32(dib[tableOffset+4 : tableOffset+8])
			bMask = binary.LittleEndian.Uint32(dib[tableOffset+8 : tableOffset+12])
			if compression == biAlphaBitfields {
				aMask = binary.LittleEndian.Uint32(dib[tableOffset+12 : tableOffset+16])
			}
			tableOffset += need
		}
	} else {
		switch bitCount {
		case 32:
			rMask, gMask, bMask, aMask = 0x00FF0000, 0x0000FF00, 0x000000FF, 0xFF000000
		case 16:
			rMask, gMask, bMask = 0x7C00, 0x03E0, 0x001F
		}
	}

	var palette []color.NRGBA
	if bitCount <= 8 {
		numColors := int(clrUsed)
		if numColors == 0 {
			numColors = 1 << bitCount
		}
		if tableOffset+numColors*4 > len(dib) {
			return nil, errors.New("dib truncated in color palette")
		}
		palette = make([]color.NRGBA, numColors)
		for i := 0; i < numColors; i++ {
			off := tableOffset + i*4
			palette[i] = color.NRGBA{
				B: dib[off],
				G: dib[off+1],
				R: dib[off+2],
				A: 255,
			}
		}
		tableOffset += numColors * 4
	} else if clrUsed > 0 && compression == biRGB {
		tableOffset += int(clrUsed) * 4
	}

	stride := ((width*int(bitCount) + 31) / 32) * 4
	requiredBytes := stride * height
	if tableOffset+requiredBytes > len(dib) {
		return nil, fmt.Errorf("dib pixel buffer truncated: need %d bytes at offset %d, have %d", requiredBytes, tableOffset, len(dib))
	}
	pixels := dib[tableOffset : tableOffset+requiredBytes]

	img := image.NewNRGBA(image.Rect(0, 0, width, height))
	anyAlphaNonZero := false

	for row := 0; row < height; row++ {
		dstY := height - 1 - row
		if topDown {
			dstY = row
		}
		srcRow := pixels[row*stride : (row+1)*stride]
		dstRow := img.Pix[dstY*img.Stride : dstY*img.Stride+width*4]

		switch bitCount {
		case 32:
			for x := 0; x < width; x++ {
				px := binary.LittleEndian.Uint32(srcRow[x*4 : x*4+4])
				r := extractMaskedChannel(px, rMask)
				g := extractMaskedChannel(px, gMask)
				b := extractMaskedChannel(px, bMask)
				var a uint8 = 255
				if aMask != 0 {
					a = extractMaskedChannel(px, aMask)
					if a != 0 {
						anyAlphaNonZero = true
					}
				}
				di := x * 4
				dstRow[di] = r
				dstRow[di+1] = g
				dstRow[di+2] = b
				dstRow[di+3] = a
			}
		case 24:
			anyAlphaNonZero = true
			for x := 0; x < width; x++ {
				si := x * 3
				di := x * 4
				dstRow[di] = srcRow[si+2]
				dstRow[di+1] = srcRow[si+1]
				dstRow[di+2] = srcRow[si]
				dstRow[di+3] = 255
			}
		case 16:
			anyAlphaNonZero = true
			for x := 0; x < width; x++ {
				px := uint32(binary.LittleEndian.Uint16(srcRow[x*2 : x*2+2]))
				di := x * 4
				dstRow[di] = extractMaskedChannel(px, rMask)
				dstRow[di+1] = extractMaskedChannel(px, gMask)
				dstRow[di+2] = extractMaskedChannel(px, bMask)
				dstRow[di+3] = 255
			}
		case 8:
			anyAlphaNonZero = true
			for x := 0; x < width; x++ {
				idx := int(srcRow[x])
				var c color.NRGBA
				if idx < len(palette) {
					c = palette[idx]
				} else {
					c = color.NRGBA{A: 255}
				}
				di := x * 4
				dstRow[di], dstRow[di+1], dstRow[di+2], dstRow[di+3] = c.R, c.G, c.B, 255
			}
		case 4:
			anyAlphaNonZero = true
			for x := 0; x < width; x++ {
				bVal := srcRow[x/2]
				var idx int
				if x%2 == 0 {
					idx = int(bVal >> 4)
				} else {
					idx = int(bVal & 0x0F)
				}
				var c color.NRGBA
				if idx < len(palette) {
					c = palette[idx]
				} else {
					c = color.NRGBA{A: 255}
				}
				di := x * 4
				dstRow[di], dstRow[di+1], dstRow[di+2], dstRow[di+3] = c.R, c.G, c.B, 255
			}
		case 1:
			anyAlphaNonZero = true
			for x := 0; x < width; x++ {
				bit := (srcRow[x/8] >> (7 - uint(x%8))) & 1
				var c color.NRGBA
				if int(bit) < len(palette) {
					c = palette[bit]
				} else if bit == 1 {
					c = color.NRGBA{R: 255, G: 255, B: 255, A: 255}
				} else {
					c = color.NRGBA{A: 255}
				}
				di := x * 4
				dstRow[di], dstRow[di+1], dstRow[di+2], dstRow[di+3] = c.R, c.G, c.B, 255
			}
		default:
			return nil, fmt.Errorf("unsupported dib bitCount %d", bitCount)
		}
	}

	// Classic GDI 32bpp BI_RGB bitmaps (e.g. PrintScreen / BitBlt) leave every alpha byte as 0.
	// Treat all-zero alpha on 32bpp bitmaps as opaque 255 so screenshots don't turn invisible.
	if bitCount == 32 && !anyAlphaNonZero {
		for i := 3; i < len(img.Pix); i += 4 {
			img.Pix[i] = 255
		}
	}

	var out bytes.Buffer
	if err := png.Encode(&out, img); err != nil {
		return nil, fmt.Errorf("encode dib to png: %w", err)
	}
	return out.Bytes(), nil
}

func extractMaskedChannel(px, mask uint32) uint8 {
	if mask == 0 {
		return 0
	}
	var shift uint
	m := mask
	for (m & 1) == 0 {
		m >>= 1
		shift++
	}
	val := (px & mask) >> shift
	if m == 0xFF {
		return uint8(val)
	}
	return uint8((uint64(val)*255 + uint64(m)/2) / uint64(m))
}

// ImageBytesToDIBAndPNG decodes PNG/TIFF/JPEG/WebP image bytes and produces both:
// 1) standard PNG bytes (for Windows registered "PNG" clipboard format), and
// 2) a 32-bit bottom-up BGRA CF_DIB (BITMAPINFOHEADER + pixels) for legacy Win32 consumers.
func ImageBytesToDIBAndPNG(rawImg []byte) (dibBytes []byte, pngBytes []byte, err error) {
	img, format, err := image.Decode(bytes.NewReader(rawImg))
	if err != nil {
		return nil, nil, fmt.Errorf("decode clipboard image: %w", err)
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 {
		return nil, nil, fmt.Errorf("invalid image dimensions %dx%d", w, h)
	}

	if format == "png" {
		pngBytes = bytes.Clone(rawImg)
	} else {
		var pBuf bytes.Buffer
		if err := png.Encode(&pBuf, img); err != nil {
			return nil, nil, fmt.Errorf("encode png: %w", err)
		}
		pngBytes = pBuf.Bytes()
	}

	stride := w * 4
	imgSize := stride * h
	dib := make([]byte, 40+imgSize)
	binary.LittleEndian.PutUint32(dib[0:4], 40) // sizeof(BITMAPINFOHEADER)
	binary.LittleEndian.PutUint32(dib[4:8], uint32(int32(w)))
	binary.LittleEndian.PutUint32(dib[8:12], uint32(int32(h))) // positive = bottom-up
	binary.LittleEndian.PutUint16(dib[12:14], 1)               // biPlanes = 1
	binary.LittleEndian.PutUint16(dib[14:16], 32)              // biBitCount = 32
	binary.LittleEndian.PutUint32(dib[16:20], biRGB)           // biCompression = BI_RGB
	binary.LittleEndian.PutUint32(dib[20:24], uint32(imgSize))

	pix := dib[40:]
	for y := 0; y < h; y++ {
		dstRow := pix[(h-1-y)*stride : (h-y)*stride]
		for x := 0; x < w; x++ {
			c := color.NRGBAModel.Convert(img.At(b.Min.X+x, b.Min.Y+y)).(color.NRGBA)
			di := x * 4
			dstRow[di] = c.B
			dstRow[di+1] = c.G
			dstRow[di+2] = c.R
			dstRow[di+3] = c.A
		}
	}
	return dib, pngBytes, nil
}

// BuildDropFilesUTF16 constructs a Win32 DROPFILES structure (20-byte header + UTF-16LE double-NUL file list)
// suitable for SetClipboardData(CF_HDROP, ...).
func BuildDropFilesUTF16(filePaths []string) ([]byte, error) {
	if len(filePaths) == 0 {
		return nil, errors.New("empty file paths")
	}
	var units []uint16
	for _, raw := range filePaths {
		p := strings.TrimSpace(raw)
		if p == "" {
			return nil, errors.New("empty file path entry")
		}
		if strings.ContainsRune(p, '\x00') {
			return nil, errors.New("file path contains NUL")
		}
		encoded := utf16.Encode([]rune(p))
		units = append(units, encoded...)
		units = append(units, 0)
	}
	if len(units) == 0 {
		return nil, errors.New("no valid file paths")
	}
	// Trailing list-terminating NUL
	units = append(units, 0)

	const dropFilesHeaderSize = 20 // pFiles(4) + pt.x(4) + pt.y(4) + fNC(4) + fWide(4)
	out := make([]byte, dropFilesHeaderSize+len(units)*2)
	binary.LittleEndian.PutUint32(out[0:4], dropFilesHeaderSize)
	binary.LittleEndian.PutUint32(out[16:20], 1) // fWide = TRUE (UTF-16LE)
	for i, u := range units {
		binary.LittleEndian.PutUint16(out[dropFilesHeaderSize+i*2:], u)
	}
	return out, nil
}

// ParseDropFilesUTF16 parses a Win32 DROPFILES memory block for verification and testing.
func ParseDropFilesUTF16(buf []byte) ([]string, error) {
	if len(buf) < 22 {
		return nil, errors.New("DROPFILES buffer too short")
	}
	pFiles := int(binary.LittleEndian.Uint32(buf[0:4]))
	fWide := binary.LittleEndian.Uint32(buf[16:20])
	if pFiles < 20 || pFiles >= len(buf) {
		return nil, fmt.Errorf("invalid DROPFILES pFiles offset %d", pFiles)
	}
	if fWide == 0 {
		// ANSI fallback: NUL-separated bytes
		var out []string
		rest := buf[pFiles:]
		for len(rest) > 0 && rest[0] != 0 {
			end := bytes.IndexByte(rest, 0)
			if end < 0 {
				break
			}
			out = append(out, string(rest[:end]))
			rest = rest[end+1:]
		}
		return out, nil
	}

	raw := buf[pFiles:]
	numUnits := len(raw) / 2
	units := make([]uint16, numUnits)
	for i := 0; i < numUnits; i++ {
		units[i] = binary.LittleEndian.Uint16(raw[i*2 : i*2+2])
	}

	var out []string
	start := 0
	for start < len(units) && units[start] != 0 {
		end := start
		for end < len(units) && units[end] != 0 {
			end++
		}
		out = append(out, string(utf16.Decode(units[start:end])))
		start = end + 1
	}
	return out, nil
}

var unsafeAppIDCharsRe = regexp.MustCompile(`[^a-zA-Z0-9._-]+`)

// SanitizeWindowsAppID normalizes a Windows executable base filename (e.g. "Code.exe" or "My App.exe")
// into a deterministic lowercase identifier guaranteed to pass blob.IsValidBundleID (^[a-zA-Z0-9._-]+$).
func SanitizeWindowsAppID(exeBaseName string) string {
	trimmed := strings.TrimSpace(exeBaseName)
	if trimmed == "" || !utf8.ValidString(trimmed) {
		return ""
	}
	lower := strings.ToLower(trimmed)
	ext := ""
	stem := lower
	if strings.HasSuffix(lower, ".exe") {
		ext = ".exe"
		stem = strings.TrimSuffix(lower, ".exe")
	}

	needsHash := unsafeAppIDCharsRe.MatchString(stem) || strings.Contains(stem, "..")
	cleanStem := unsafeAppIDCharsRe.ReplaceAllString(stem, "_")
	cleanStem = strings.ReplaceAll(cleanStem, "..", "_")
	cleanStem = strings.Trim(cleanStem, "._-")

	if needsHash {
		sum := sha256.Sum256([]byte(lower))
		shortHex := hex.EncodeToString(sum[:4])
		if cleanStem == "" {
			cleanStem = "app_" + shortHex
		} else {
			cleanStem = cleanStem + "_" + shortHex
		}
	}
	if cleanStem == "" {
		return ""
	}
	return cleanStem + ext
}

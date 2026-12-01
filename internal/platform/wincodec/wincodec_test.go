package wincodec_test

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/png"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"clipgear/internal/blob"
	"clipgear/internal/platform/wincodec"
)

func TestCFHTML_BuildAndParseRoundtrip(t *testing.T) {
	// 1. Plain HTML fragment (e.g. synced from macOS public.html) -> BuildCFHTML -> ParseCFHTML
	macHTML := `<span style="color: #f5f5f7; background-color: #1e1e20;">你好 ClipGear 🚀</span>`
	cfBuf := wincodec.BuildCFHTML([]byte(macHTML))
	if len(cfBuf) == 0 || cfBuf[len(cfBuf)-1] != 0 {
		t.Fatalf("expected NUL-terminated CF_HTML buffer")
	}
	if !bytes.HasPrefix(cfBuf, []byte("Version:0.9\r\nStartHTML:0000000105\r\n")) {
		t.Fatalf("unexpected CF_HTML header: %q", string(cfBuf[:min(len(cfBuf), 120)]))
	}

	parsed := wincodec.ParseCFHTML(cfBuf)
	if !bytes.Contains(parsed, []byte(macHTML)) {
		t.Fatalf("expected parsed HTML to preserve original fragment, got %q", string(parsed))
	}

	// Re-wrapping already structured HTML with <!--StartFragment--> must not double-wrap <html><body>
	rebuilt := wincodec.BuildCFHTML(parsed)
	reparsed := wincodec.ParseCFHTML(rebuilt)
	if strings.Count(strings.ToLower(string(reparsed)), "<html") != 1 {
		t.Fatalf("expected single <html> root after roundtrip, got %q", string(reparsed))
	}

	// 2. Fragment-only offsets when StartHTML is -1 (used by some Win32 apps)
	rawNegStart := "Version:0.9\r\nStartHTML:-1\r\nEndHTML:-1\r\nStartFragment:0000000083\r\nEndFragment:0000000097\r\n<b>fragment</b>\x00"
	// Adjust exact offsets for test payload
	fragIdx := strings.Index(rawNegStart, "<b>fragment</b>")
	fragEnd := fragIdx + len("<b>fragment</b>")
	customCF := "Version:0.9\r\nStartHTML:-1\r\nEndHTML:-1\r\nStartFragment:" +
		format10(fragIdx) + "\r\nEndFragment:" + format10(fragEnd) + "\r\n<b>fragment</b>\x00"
	// Recompute after formatting 10-digit widths
	fragIdx = strings.Index(customCF, "<b>fragment</b>")
	fragEnd = fragIdx + len("<b>fragment</b>")
	customCF = "Version:0.9\r\nStartHTML:-1\r\nEndHTML:-1\r\nStartFragment:" +
		format10(fragIdx) + "\r\nEndFragment:" + format10(fragEnd) + "\r\n<b>fragment</b>\x00"

	gotFrag := string(wincodec.ParseCFHTML([]byte(customCF)))
	if gotFrag != "<b>fragment</b>" {
		t.Fatalf("expected fragment fallback '<b>fragment</b>', got %q", gotFrag)
	}
}

func format10(v int) string {
	s := "0000000000" + strconv.Itoa(v)
	return s[len(s)-10:]
}

func TestDIB_RoundtripAndScreenshotZeroAlphaGuard(t *testing.T) {
	// 1. Transparent PNG -> DIB + PNG -> DIBToPNG preserves RGB and alpha
	src := image.NewNRGBA(image.Rect(0, 0, 4, 3))
	src.SetNRGBA(0, 0, color.NRGBA{R: 220, G: 40, B: 60, A: 255})
	src.SetNRGBA(3, 2, color.NRGBA{R: 10, G: 132, B: 255, A: 128})
	var srcPNG bytes.Buffer
	if err := png.Encode(&srcPNG, src); err != nil {
		t.Fatalf("png.Encode() error = %v", err)
	}

	dib, outPNG, err := wincodec.ImageBytesToDIBAndPNG(srcPNG.Bytes())
	if err != nil {
		t.Fatalf("ImageBytesToDIBAndPNG() error = %v", err)
	}
	if !bytes.Equal(outPNG, srcPNG.Bytes()) {
		t.Fatal("expected PNG input to be preserved verbatim as PNG output")
	}

	decodedPNG, err := wincodec.DIBToPNG(dib)
	if err != nil {
		t.Fatalf("DIBToPNG() error = %v", err)
	}
	gotImg, err := png.Decode(bytes.NewReader(decodedPNG))
	if err != nil {
		t.Fatalf("png.Decode() error = %v", err)
	}
	c00 := color.NRGBAModel.Convert(gotImg.At(0, 0)).(color.NRGBA)
	c32 := color.NRGBAModel.Convert(gotImg.At(3, 2)).(color.NRGBA)
	if c00 != (color.NRGBA{R: 220, G: 40, B: 60, A: 255}) {
		t.Fatalf("pixel (0,0) = %+v, want {220 40 60 255}", c00)
	}
	if c32 != (color.NRGBA{R: 10, G: 132, B: 255, A: 128}) {
		t.Fatalf("pixel (3,2) = %+v, want {10 132 255 128}", c32)
	}

	// 2. Classic Win32 GDI 32bpp BI_RGB screenshot with all-zero alpha channel -> treated as opaque 255
	gdiDIB := make([]byte, 40+2*2*4)
	binary.LittleEndian.PutUint32(gdiDIB[0:4], 40)
	binary.LittleEndian.PutUint32(gdiDIB[4:8], 2)
	binary.LittleEndian.PutUint32(gdiDIB[8:12], 2)
	binary.LittleEndian.PutUint16(gdiDIB[12:14], 1)
	binary.LittleEndian.PutUint16(gdiDIB[14:16], 32)
	// Bottom-left pixel (row 0 in bottom-up = y=1): B=100, G=150, R=200, A=0
	gdiDIB[40], gdiDIB[41], gdiDIB[42], gdiDIB[43] = 100, 150, 200, 0

	shotPNG, err := wincodec.DIBToPNG(gdiDIB)
	if err != nil {
		t.Fatalf("DIBToPNG(gdi zero-alpha) error = %v", err)
	}
	shotImg, err := png.Decode(bytes.NewReader(shotPNG))
	if err != nil {
		t.Fatalf("png.Decode(shot) error = %v", err)
	}
	cShot := color.NRGBAModel.Convert(shotImg.At(0, 1)).(color.NRGBA)
	if cShot != (color.NRGBA{R: 200, G: 150, B: 100, A: 255}) {
		t.Fatalf("expected opaque pixel {200 150 100 255}, got %+v", cShot)
	}

	// 3. BITMAPV5HEADER (124 bytes) BI_BITFIELDS top-down 32bpp
	v5DIB := make([]byte, 124+4)
	binary.LittleEndian.PutUint32(v5DIB[0:4], 124)
	binary.LittleEndian.PutUint32(v5DIB[4:8], 1)
	negOne := int32(-1)
	binary.LittleEndian.PutUint32(v5DIB[8:12], uint32(negOne)) // top-down
	binary.LittleEndian.PutUint16(v5DIB[12:14], 1)
	binary.LittleEndian.PutUint16(v5DIB[14:16], 32)
	binary.LittleEndian.PutUint32(v5DIB[16:20], 3) // BI_BITFIELDS
	binary.LittleEndian.PutUint32(v5DIB[40:44], 0x00FF0000)
	binary.LittleEndian.PutUint32(v5DIB[44:48], 0x0000FF00)
	binary.LittleEndian.PutUint32(v5DIB[48:52], 0x000000FF)
	binary.LittleEndian.PutUint32(v5DIB[52:56], 0xFF000000)
	binary.LittleEndian.PutUint32(v5DIB[124:128], 0xC0112233) // A=0xC0, R=0x11, G=0x22, B=0x33

	v5PNG, err := wincodec.DIBToPNG(v5DIB)
	if err != nil {
		t.Fatalf("DIBToPNG(V5) error = %v", err)
	}
	v5Img, err := png.Decode(bytes.NewReader(v5PNG))
	if err != nil {
		t.Fatalf("png.Decode(V5) error = %v", err)
	}
	cv5 := color.NRGBAModel.Convert(v5Img.At(0, 0)).(color.NRGBA)
	if cv5 != (color.NRGBA{R: 0x11, G: 0x22, B: 0x33, A: 0xC0}) {
		t.Fatalf("V5 pixel = %+v, want {17 34 51 192}", cv5)
	}
}

func TestDropFilesUTF16_Roundtrip(t *testing.T) {
	in := []string{
		`C:\Users\sunshow\Documents\报告 2026.pdf`,
		`D:\Projects\clipgear\README.md`,
	}
	buf, err := wincodec.BuildDropFilesUTF16(in)
	if err != nil {
		t.Fatalf("BuildDropFilesUTF16() error = %v", err)
	}
	got, err := wincodec.ParseDropFilesUTF16(buf)
	if err != nil {
		t.Fatalf("ParseDropFilesUTF16() error = %v", err)
	}
	if !reflect.DeepEqual(got, in) {
		t.Fatalf("ParseDropFilesUTF16() = %v, want %v", got, in)
	}

	if _, err := wincodec.BuildDropFilesUTF16(nil); err == nil {
		t.Fatal("expected error for empty slice")
	}
	if _, err := wincodec.BuildDropFilesUTF16([]string{"   "}); err == nil {
		t.Fatal("expected error for blank path")
	}
}

func TestSanitizeWindowsAppID_ValidAndNonColliding(t *testing.T) {
	if got := wincodec.SanitizeWindowsAppID("Code.exe"); got != "code.exe" {
		t.Fatalf("SanitizeWindowsAppID(Code.exe) = %q, want code.exe", got)
	}
	if got := wincodec.SanitizeWindowsAppID("1Password.exe"); got != "1password.exe" {
		t.Fatalf("SanitizeWindowsAppID(1Password.exe) = %q, want 1password.exe", got)
	}

	idWeChat := wincodec.SanitizeWindowsAppID("微信.exe")
	idDingTalk := wincodec.SanitizeWindowsAppID("钉钉.exe")
	if !blob.IsValidBundleID(idWeChat) || !blob.IsValidBundleID(idDingTalk) {
		t.Fatalf("expected sanitized non-ASCII app IDs to pass blob.IsValidBundleID: %q, %q", idWeChat, idDingTalk)
	}
	if idWeChat == idDingTalk {
		t.Fatalf("expected distinct sanitized IDs for distinct non-ASCII executables, both got %q", idWeChat)
	}
}

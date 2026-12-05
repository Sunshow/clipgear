//go:build ignore

package main

import (
	"archive/zip"
	"bytes"
	"debug/pe"
	"encoding/binary"
	"flag"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"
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
	aa := math.Max(0.85, s/512.0)

	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			px := float64(x) + 0.5
			py := float64(y) + 0.5
			nx := px / s
			ny := py / s

			var pxCol color.NRGBA

			// Slightly fuller fill (0.45 half-size) on Windows so 16x16/32x32 taskbar/Explorer icons look crisp.
			bgDist := sdRoundedBox(px, py, 0.5*s, 0.5*s, 0.45*s, 0.45*s, 0.20*s)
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

				boardDist := sdRoundedBox(px, py, 0.5*s, 0.535*s, 0.245*s, 0.28*s, 0.052*s)
				boardCov := (1.0 - smoothStep(-aa, aa, boardDist)) * bgCov
				if boardCov > 0 {
					pxCol = blend(pxCol, color.NRGBA{R: 248, G: 251, B: 255, A: 252}, boardCov)
				}

				notchDist := sdRoundedBox(px, py, 0.5*s, 0.255*s, 0.125*s, 0.054*s, 0.026*s)
				notchCov := (1.0 - smoothStep(-aa, aa, notchDist)) * bgCov
				if notchCov > 0 {
					pxCol = blend(pxCol, color.NRGBA{R: 30, G: 96, B: 218, A: 255}, notchCov)
				}
				claspDist := sdRoundedBox(px, py, 0.5*s, 0.25*s, 0.098*s, 0.038*s, 0.019*s)
				claspCov := (1.0 - smoothStep(-aa, aa, claspDist)) * bgCov
				if claspCov > 0 {
					pxCol = blend(pxCol, color.NRGBA{R: 255, G: 255, B: 255, A: 255}, claspCov)
				}

				lines := []struct {
					cy    float64
					halfW float64
					col   color.NRGBA
				}{
					{0.44 * s, 0.155 * s, color.NRGBA{R: 37, G: 99, B: 235, A: 255}},
					{0.555 * s, 0.155 * s, color.NRGBA{R: 148, G: 163, B: 184, A: 235}},
					{0.67 * s, 0.112 * s, color.NRGBA{R: 148, G: 163, B: 184, A: 215}},
				}
				for _, ln := range lines {
					cx := 0.5 * s
					if ln.halfW < 0.15*s {
						cx = (0.5 - (0.155 - ln.halfW/s)) * s
					}
					ld := sdRoundedBox(px, py, cx, ln.cy, ln.halfW, 0.026*s, 0.026*s)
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

type iconFrame struct {
	size int
	png  []byte
}

func generateIconFrames() ([]iconFrame, error) {
	sizes := []int{16, 32, 48, 64, 128, 256}
	frames := make([]iconFrame, 0, len(sizes))
	for _, sz := range sizes {
		var buf bytes.Buffer
		if err := png.Encode(&buf, renderIcon(sz)); err != nil {
			return nil, err
		}
		frames = append(frames, iconFrame{size: sz, png: buf.Bytes()})
	}
	return frames, nil
}

func buildICOFile(frames []iconFrame) []byte {
	var buf bytes.Buffer
	// ICONDIR header (6 bytes)
	_ = binary.Write(&buf, binary.LittleEndian, uint16(0))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(1)) // 1 = icon
	_ = binary.Write(&buf, binary.LittleEndian, uint16(len(frames)))

	offset := uint32(6 + len(frames)*16)
	for _, fr := range frames {
		dim := uint8(fr.size)
		if fr.size >= 256 {
			dim = 0
		}
		buf.WriteByte(dim)                                                 // bWidth
		buf.WriteByte(dim)                                                 // bHeight
		buf.WriteByte(0)                                                   // bColorCount
		buf.WriteByte(0)                                                   // bReserved
		_ = binary.Write(&buf, binary.LittleEndian, uint16(1))             // wPlanes
		_ = binary.Write(&buf, binary.LittleEndian, uint16(32))            // wBitCount
		_ = binary.Write(&buf, binary.LittleEndian, uint32(len(fr.png)))   // dwBytesInRes
		_ = binary.Write(&buf, binary.LittleEndian, offset)                // dwImageOffset
		offset += uint32(len(fr.png))
	}
	for _, fr := range frames {
		buf.Write(fr.png)
	}
	return buf.Bytes()
}

func buildGrpIconDir(frames []iconFrame) []byte {
	var buf bytes.Buffer
	_ = binary.Write(&buf, binary.LittleEndian, uint16(0))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(1))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(len(frames)))

	for i, fr := range frames {
		dim := uint8(fr.size)
		if fr.size >= 256 {
			dim = 0
		}
		buf.WriteByte(dim)
		buf.WriteByte(dim)
		buf.WriteByte(0)
		buf.WriteByte(0)
		_ = binary.Write(&buf, binary.LittleEndian, uint16(1))
		_ = binary.Write(&buf, binary.LittleEndian, uint16(32))
		_ = binary.Write(&buf, binary.LittleEndian, uint32(len(fr.png)))
		_ = binary.Write(&buf, binary.LittleEndian, uint16(i+1)) // nID matches RT_ICON 1..N
	}
	return buf.Bytes()
}

func buildManifestXML() []byte {
	const xml = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<assembly xmlns="urn:schemas-microsoft-com:asm.v1" manifestVersion="1.0" xmlns:asmv3="urn:schemas-microsoft-com:asm.v3">
  <assemblyIdentity type="win32" name="com.sunshow.clipgear" version="1.0.0.0" processorArchitecture="*"/>
  <dependency>
    <dependentAssembly>
      <assemblyIdentity type="win32" name="Microsoft.Windows.Common-Controls" version="6.0.0.0" processorArchitecture="*" publicKeyToken="6595b64144ccf1df" language="*"/>
    </dependentAssembly>
  </dependency>
  <trustInfo xmlns="urn:schemas-microsoft-com:asm.v3">
    <security>
      <requestedPrivileges>
        <requestedExecutionLevel level="asInvoker" uiAccess="false"/>
      </requestedPrivileges>
    </security>
  </trustInfo>
  <compatibility xmlns="urn:schemas-microsoft-com:compatibility.v1">
    <application>
      <supportedOS Id="{8e0f7a12-bfb3-4fe8-b9a5-48fd50a15a9a}"/>
    </application>
  </compatibility>
  <asmv3:application>
    <asmv3:windowsSettings>
      <dpiAware xmlns="http://schemas.microsoft.com/SMI/2005/WindowsSettings">true/pm</dpiAware>
      <dpiAwareness xmlns="http://schemas.microsoft.com/SMI/2016/WindowsSettings">PerMonitorV2, PerMonitor</dpiAwareness>
    </asmv3:windowsSettings>
  </asmv3:application>
</assembly>`
	return []byte(xml)
}

func parseQuadVersion(ver string) [4]uint16 {
	clean := strings.TrimPrefix(strings.TrimSpace(ver), "v")
	if idx := strings.IndexByte(clean, '-'); idx >= 0 {
		clean = clean[:idx]
	}
	parts := strings.Split(clean, ".")
	var out [4]uint16
	for i := 0; i < len(parts) && i < 4; i++ {
		if n, err := strconv.Atoi(parts[i]); err == nil && n >= 0 && n <= 65535 {
			out[i] = uint16(n)
		}
	}
	return out
}

func pad4(buf *bytes.Buffer) {
	for buf.Len()%4 != 0 {
		buf.WriteByte(0)
	}
}

func writeUTF16Z(buf *bytes.Buffer, s string) {
	for _, u := range utf16.Encode([]rune(s)) {
		_ = binary.Write(buf, binary.LittleEndian, u)
	}
	_ = binary.Write(buf, binary.LittleEndian, uint16(0))
}

func buildVersionBlock(key string, value []byte, wType uint16, children [][]byte) []byte {
	var buf bytes.Buffer
	_ = binary.Write(&buf, binary.LittleEndian, uint16(0)) // wLength placeholder
	if wType == 1 {
		// Text value length is in WCHARs (including NUL)
		_ = binary.Write(&buf, binary.LittleEndian, uint16(len(value)/2))
	} else {
		_ = binary.Write(&buf, binary.LittleEndian, uint16(len(value)))
	}
	_ = binary.Write(&buf, binary.LittleEndian, wType)
	writeUTF16Z(&buf, key)
	pad4(&buf)

	if len(value) > 0 {
		buf.Write(value)
		pad4(&buf)
	}
	for _, ch := range children {
		pad4(&buf)
		buf.Write(ch)
	}

	raw := buf.Bytes()
	binary.LittleEndian.PutUint16(raw[0:2], uint16(len(raw)))
	return raw
}

func buildStringEntry(k, v string) []byte {
	var vBuf bytes.Buffer
	writeUTF16Z(&vBuf, v)
	return buildVersionBlock(k, vBuf.Bytes(), 1, nil)
}

func buildVersionInfoResource(versionStr string) []byte {
	q := parseQuadVersion(versionStr)
	verMS := (uint32(q[0]) << 16) | uint32(q[1])
	verLS := (uint32(q[2]) << 16) | uint32(q[3])
	dotVer := fmt.Sprintf("%d.%d.%d.%d", q[0], q[1], q[2], q[3])

	// VS_FIXEDFILEINFO (52 bytes)
	var ffi bytes.Buffer
	_ = binary.Write(&ffi, binary.LittleEndian, uint32(0xFEEF04BD)) // dwSignature
	_ = binary.Write(&ffi, binary.LittleEndian, uint32(0x00010000)) // dwStrucVersion
	_ = binary.Write(&ffi, binary.LittleEndian, verMS)              // dwFileVersionMS
	_ = binary.Write(&ffi, binary.LittleEndian, verLS)              // dwFileVersionLS
	_ = binary.Write(&ffi, binary.LittleEndian, verMS)              // dwProductVersionMS
	_ = binary.Write(&ffi, binary.LittleEndian, verLS)              // dwProductVersionLS
	_ = binary.Write(&ffi, binary.LittleEndian, uint32(0x3F))       // dwFileFlagsMask
	_ = binary.Write(&ffi, binary.LittleEndian, uint32(0))          // dwFileFlags
	_ = binary.Write(&ffi, binary.LittleEndian, uint32(0x00040004)) // VOS_NT_WINDOWS32
	_ = binary.Write(&ffi, binary.LittleEndian, uint32(0x00000001)) // VFT_APP
	_ = binary.Write(&ffi, binary.LittleEndian, uint32(0))          // dwFileSubtype
	_ = binary.Write(&ffi, binary.LittleEndian, uint32(0))          // dwFileDateMS
	_ = binary.Write(&ffi, binary.LittleEndian, uint32(0))          // dwFileDateLS

	stringsTable := buildVersionBlock("040904b0", nil, 1, [][]byte{
		buildStringEntry("CompanyName", "ClipGear"),
		buildStringEntry("FileDescription", "ClipGear"),
		buildStringEntry("FileVersion", dotVer),
		buildStringEntry("InternalName", "ClipGear"),
		buildStringEntry("OriginalFilename", "ClipGear.exe"),
		buildStringEntry("ProductName", "ClipGear"),
		buildStringEntry("ProductVersion", strings.TrimPrefix(strings.TrimSpace(versionStr), "v")),
	})
	stringFileInfo := buildVersionBlock("StringFileInfo", nil, 1, [][]byte{stringsTable})

	var transVal bytes.Buffer
	_ = binary.Write(&transVal, binary.LittleEndian, uint16(0x0409))
	_ = binary.Write(&transVal, binary.LittleEndian, uint16(0x04B0))
	varEntry := buildVersionBlock("Translation", transVal.Bytes(), 0, nil)
	varFileInfo := buildVersionBlock("VarFileInfo", nil, 1, [][]byte{varEntry})

	return buildVersionBlock("VS_VERSION_INFO", ffi.Bytes(), 0, [][]byte{stringFileInfo, varFileInfo})
}

type rsrcLeaf struct {
	typeID uint16
	nameID uint16
	langID uint16
	data   []byte
}

// buildCOFFSyso generates a standard Microsoft PE/COFF .syso object file with a single .rsrc section.
func buildCOFFSyso(arch string, leaves []rsrcLeaf) ([]byte, error) {
	var machine uint16
	var relocType uint16
	switch arch {
	case "amd64", "x64":
		machine = 0x8664   // IMAGE_FILE_MACHINE_AMD64
		relocType = 0x0003 // IMAGE_REL_AMD64_ADDR32NB
	case "arm64":
		machine = 0xAA64   // IMAGE_FILE_MACHINE_ARM64
		relocType = 0x0002 // IMAGE_REL_ARM64_ADDR32NB
	default:
		return nil, fmt.Errorf("unsupported windows arch %q", arch)
	}

	sort.Slice(leaves, func(i, j int) bool {
		if leaves[i].typeID != leaves[j].typeID {
			return leaves[i].typeID < leaves[j].typeID
		}
		if leaves[i].nameID != leaves[j].nameID {
			return leaves[i].nameID < leaves[j].nameID
		}
		return leaves[i].langID < leaves[j].langID
	})

	type nameGroup struct {
		nameID uint16
		langs  []rsrcLeaf
	}
	type typeGroup struct {
		typeID uint16
		names  []nameGroup
	}

	var groups []typeGroup
	for _, lf := range leaves {
		if len(groups) == 0 || groups[len(groups)-1].typeID != lf.typeID {
			groups = append(groups, typeGroup{typeID: lf.typeID})
		}
		tg := &groups[len(groups)-1]
		if len(tg.names) == 0 || tg.names[len(tg.names)-1].nameID != lf.nameID {
			tg.names = append(tg.names, nameGroup{nameID: lf.nameID})
		}
		ng := &tg.names[len(tg.names)-1]
		ng.langs = append(ng.langs, lf)
	}

	// Calculate directory layout sizes inside .rsrc:
	// [Root Dir] -> [Type Subdirs...] -> [Name/Lang Subdirs...] -> [IMAGE_RESOURCE_DATA_ENTRY array] -> [8-byte aligned raw blobs]
	rootDirSize := 16 + len(groups)*8
	typeDirsOffset := rootDirSize
	typeDirsSize := 0
	for _, tg := range groups {
		typeDirsSize += 16 + len(tg.names)*8
	}
	langDirsOffset := typeDirsOffset + typeDirsSize
	langDirsSize := 0
	totalLeaves := 0
	for _, tg := range groups {
		for _, ng := range tg.names {
			langDirsSize += 16 + len(ng.langs)*8
			totalLeaves += len(ng.langs)
		}
	}
	dataEntriesOffset := langDirsOffset + langDirsSize
	dataEntriesSize := totalLeaves * 16
	blobsStartOffset := (dataEntriesOffset + dataEntriesSize + 7) &^ 7

	var rsrc bytes.Buffer
	writeDirHeader := func(idCount int) {
		_ = binary.Write(&rsrc, binary.LittleEndian, uint32(0)) // Characteristics
		_ = binary.Write(&rsrc, binary.LittleEndian, uint32(0)) // TimeDateStamp
		_ = binary.Write(&rsrc, binary.LittleEndian, uint16(0)) // MajorVersion
		_ = binary.Write(&rsrc, binary.LittleEndian, uint16(0)) // MinorVersion
		_ = binary.Write(&rsrc, binary.LittleEndian, uint16(0)) // NumberOfNamedEntries
		_ = binary.Write(&rsrc, binary.LittleEndian, uint16(idCount))
	}
	writeDirEntry := func(id uint16, targetOffset int, isSubdir bool) {
		_ = binary.Write(&rsrc, binary.LittleEndian, uint32(id))
		off := uint32(targetOffset)
		if isSubdir {
			off |= 0x80000000
		}
		_ = binary.Write(&rsrc, binary.LittleEndian, off)
	}

	// 1. Root directory
	writeDirHeader(len(groups))
	curTypeOff := typeDirsOffset
	for _, tg := range groups {
		writeDirEntry(tg.typeID, curTypeOff, true)
		curTypeOff += 16 + len(tg.names)*8
	}

	// 2. Type subdirectories
	curLangOff := langDirsOffset
	for _, tg := range groups {
		writeDirHeader(len(tg.names))
		for _, ng := range tg.names {
			writeDirEntry(ng.nameID, curLangOff, true)
			curLangOff += 16 + len(ng.langs)*8
		}
	}

	// 3. Language subdirectories
	leafIdx := 0
	for _, tg := range groups {
		for _, ng := range tg.names {
			writeDirHeader(len(ng.langs))
			for _, lf := range ng.langs {
				writeDirEntry(lf.langID, dataEntriesOffset+leafIdx*16, false)
				leafIdx++
			}
		}
	}

	// 4. IMAGE_RESOURCE_DATA_ENTRY records + collect relocation offsets
	var relocOffsets []uint32
	var blobsBuf bytes.Buffer
	curBlobOff := blobsStartOffset
	for _, tg := range groups {
		for _, ng := range tg.names {
			for _, lf := range ng.langs {
				relocOffsets = append(relocOffsets, uint32(rsrc.Len())) // OffsetToData is at byte 0 of DATA_ENTRY
				_ = binary.Write(&rsrc, binary.LittleEndian, uint32(curBlobOff))
				_ = binary.Write(&rsrc, binary.LittleEndian, uint32(len(lf.data)))
				_ = binary.Write(&rsrc, binary.LittleEndian, uint32(0)) // CodePage
				_ = binary.Write(&rsrc, binary.LittleEndian, uint32(0)) // Reserved

				blobsBuf.Write(lf.data)
				for blobsBuf.Len()%8 != 0 {
					blobsBuf.WriteByte(0)
				}
				curBlobOff = blobsStartOffset + blobsBuf.Len()
			}
		}
	}

	for rsrc.Len() < blobsStartOffset {
		rsrc.WriteByte(0)
	}
	rsrc.Write(blobsBuf.Bytes())
	rsrcBytes := rsrc.Bytes()

	// Build COFF Relocation Table (10 bytes per IMAGE_RELOCATION: VirtualAddress(4) + SymbolTableIndex(4) + Type(2))
	var relocBuf bytes.Buffer
	for _, vaddr := range relocOffsets {
		_ = binary.Write(&relocBuf, binary.LittleEndian, vaddr)
		_ = binary.Write(&relocBuf, binary.LittleEndian, uint32(0)) // Symbol 0 (.rsrc)
		_ = binary.Write(&relocBuf, binary.LittleEndian, relocType)
	}
	relocBytes := relocBuf.Bytes()

	// Build COFF Symbol Table (18 bytes per symbol) + 4-byte empty String Table
	var symBuf bytes.Buffer
	var symName [8]byte
	copy(symName[:], ".rsrc")
	symBuf.Write(symName[:])
	_ = binary.Write(&symBuf, binary.LittleEndian, uint32(0))  // Value = 0
	_ = binary.Write(&symBuf, binary.LittleEndian, int16(1))   // SectionNumber = 1
	_ = binary.Write(&symBuf, binary.LittleEndian, uint16(0))  // Type = 0
	symBuf.WriteByte(3)                                        // StorageClass = IMAGE_SYM_CLASS_STATIC (3)
	symBuf.WriteByte(0)                                        // NumberOfAuxSymbols = 0
	_ = binary.Write(&symBuf, binary.LittleEndian, uint32(4))  // Empty COFF string table size = 4

	const fileHeaderSize = 20
	const sectionHeaderSize = 40
	rawOffset := uint32(fileHeaderSize + sectionHeaderSize)
	relocOffset := rawOffset + uint32(len(rsrcBytes))
	symTableOffset := relocOffset + uint32(len(relocBytes))

	var out bytes.Buffer
	// IMAGE_FILE_HEADER (20 bytes)
	_ = binary.Write(&out, binary.LittleEndian, machine)
	_ = binary.Write(&out, binary.LittleEndian, uint16(1))              // NumberOfSections = 1
	_ = binary.Write(&out, binary.LittleEndian, uint32(0))              // TimeDateStamp
	_ = binary.Write(&out, binary.LittleEndian, symTableOffset)         // PointerToSymbolTable
	_ = binary.Write(&out, binary.LittleEndian, uint32(1))              // NumberOfSymbols = 1
	_ = binary.Write(&out, binary.LittleEndian, uint16(0))              // SizeOfOptionalHeader = 0
	_ = binary.Write(&out, binary.LittleEndian, uint16(0))              // Characteristics

	// IMAGE_SECTION_HEADER (40 bytes)
	var secName [8]byte
	copy(secName[:], ".rsrc")
	out.Write(secName[:])
	_ = binary.Write(&out, binary.LittleEndian, uint32(0))                    // VirtualSize
	_ = binary.Write(&out, binary.LittleEndian, uint32(0))                    // VirtualAddress
	_ = binary.Write(&out, binary.LittleEndian, uint32(len(rsrcBytes)))       // SizeOfRawData
	_ = binary.Write(&out, binary.LittleEndian, rawOffset)                    // PointerToRawData
	_ = binary.Write(&out, binary.LittleEndian, relocOffset)                  // PointerToRelocations
	_ = binary.Write(&out, binary.LittleEndian, uint32(0))                    // PointerToLinenumbers
	_ = binary.Write(&out, binary.LittleEndian, uint16(len(relocOffsets)))    // NumberOfRelocations
	_ = binary.Write(&out, binary.LittleEndian, uint16(0))                    // NumberOfLinenumbers
	_ = binary.Write(&out, binary.LittleEndian, uint32(0x40000040))           // CNT_INITIALIZED_DATA | MEM_READ

	out.Write(rsrcBytes)
	out.Write(relocBytes)
	out.Write(symBuf.Bytes())
	return out.Bytes(), nil
}

func verifyPEExecutable(exePath, arch string) error {
	f, err := pe.Open(exePath)
	if err != nil {
		return fmt.Errorf("open PE %s: %w", exePath, err)
	}
	defer f.Close()

	var wantMachine uint16
	switch arch {
	case "amd64", "x64":
		wantMachine = pe.IMAGE_FILE_MACHINE_AMD64
	case "arm64":
		wantMachine = pe.IMAGE_FILE_MACHINE_ARM64
	default:
		return fmt.Errorf("unsupported arch %q", arch)
	}
	if f.Machine != wantMachine {
		return fmt.Errorf("PE machine mismatch: got 0x%04x, want 0x%04x", f.Machine, wantMachine)
	}

	opt64, ok := f.OptionalHeader.(*pe.OptionalHeader64)
	if !ok {
		return fmt.Errorf("expected PE32+ OptionalHeader64, got %T", f.OptionalHeader)
	}
	if opt64.Subsystem != pe.IMAGE_SUBSYSTEM_WINDOWS_GUI {
		return fmt.Errorf("expected WINDOWS_GUI subsystem (2), got %d", opt64.Subsystem)
	}

	rsrc := f.Section(".rsrc")
	if rsrc == nil || rsrc.Size == 0 {
		return fmt.Errorf("missing or empty .rsrc section in %s", exePath)
	}
	return nil
}

func writePortableZip(zipPath, exePath string) error {
	if err := os.MkdirAll(filepath.Dir(zipPath), 0o755); err != nil {
		return err
	}
	in, err := os.Open(exePath)
	if err != nil {
		return err
	}
	defer in.Close()

	info, err := in.Stat()
	if err != nil {
		return err
	}

	out, err := os.Create(zipPath)
	if err != nil {
		return err
	}
	defer out.Close()

	zw := zip.NewWriter(out)
	hdr, err := zip.FileInfoHeader(info)
	if err != nil {
		_ = zw.Close()
		return err
	}
	hdr.Name = "ClipGear.exe"
	hdr.Method = zip.Deflate
	hdr.Modified = time.Now().UTC()
	hdr.SetMode(0o755)

	w, err := zw.CreateHeader(hdr)
	if err != nil {
		_ = zw.Close()
		return err
	}
	if _, err := io.Copy(w, in); err != nil {
		_ = zw.Close()
		return err
	}
	return zw.Close()
}

func main() {
	icoPath := flag.String("ico", "", "optional output path for multi-size .ico file")
	sysoPath := flag.String("syso", "", "optional output path for COFF .syso file")
	verifyPE := flag.String("verify-pe", "", "optional Windows .exe path to validate PE header, GUI subsystem, and .rsrc")
	zipOut := flag.String("zip", "", "optional output .zip path for portable Windows archive")
	zipExe := flag.String("zip-exe", "", "path to ClipGear.exe when -zip is specified")
	printQuad := flag.Bool("print-quad-version", false, "print normalized A.B.C.D version to stdout")
	arch := flag.String("arch", "amd64", "target Windows architecture (amd64 or arm64)")
	version := flag.String("version", "0.5.5", "application version string for RT_VERSION")
	flag.Parse()

	if *printQuad {
		q := parseQuadVersion(*version)
		fmt.Printf("%d.%d.%d.%d\n", q[0], q[1], q[2], q[3])
		return
	}

	if *icoPath == "" && *sysoPath == "" && *verifyPE == "" && *zipOut == "" {
		fmt.Fprintln(os.Stderr, "usage: go run build/windows/gen_winres.go [-ico out.ico] [-syso out.syso] [-verify-pe ClipGear.exe] [-zip out.zip -zip-exe ClipGear.exe] [-arch amd64 -version 0.1.1]")
		os.Exit(2)
	}

	if *icoPath != "" || *sysoPath != "" {
		frames, err := generateIconFrames()
		if err != nil {
			fmt.Fprintf(os.Stderr, "generate icon frames: %v\n", err)
			os.Exit(1)
		}

		if *icoPath != "" {
			if err := os.MkdirAll(filepath.Dir(*icoPath), 0o755); err != nil {
				fmt.Fprintf(os.Stderr, "mkdir ico dir: %v\n", err)
				os.Exit(1)
			}
			if err := os.WriteFile(*icoPath, buildICOFile(frames), 0o644); err != nil {
				fmt.Fprintf(os.Stderr, "write ico: %v\n", err)
				os.Exit(1)
			}
		}

		if *sysoPath != "" {
			const (
				rtIcon      = 3
				rtGroupIcon = 14
				rtVersion   = 16
				rtManifest  = 24
				langEnUS    = 0x0409
			)

			var leaves []rsrcLeaf
			for i, fr := range frames {
				leaves = append(leaves, rsrcLeaf{
					typeID: rtIcon,
					nameID: uint16(i + 1),
					langID: langEnUS,
					data:   fr.png,
				})
			}

			grpDir := buildGrpIconDir(frames)
			// Register RT_GROUP_ICON at ID 3 (first icon for Explorer & Wails dialogs/systray) AND 32512 (IDI_APPLICATION for Wails window class)
			leaves = append(leaves,
				rsrcLeaf{typeID: rtGroupIcon, nameID: 3, langID: langEnUS, data: grpDir},
				rsrcLeaf{typeID: rtGroupIcon, nameID: 32512, langID: langEnUS, data: grpDir},
				rsrcLeaf{typeID: rtVersion, nameID: 1, langID: langEnUS, data: buildVersionInfoResource(*version)},
				rsrcLeaf{typeID: rtManifest, nameID: 1, langID: langEnUS, data: buildManifestXML()},
			)

			sysoBytes, err := buildCOFFSyso(*arch, leaves)
			if err != nil {
				fmt.Fprintf(os.Stderr, "build syso: %v\n", err)
				os.Exit(1)
			}
			if err := os.MkdirAll(filepath.Dir(*sysoPath), 0o755); err != nil {
				fmt.Fprintf(os.Stderr, "mkdir syso dir: %v\n", err)
				os.Exit(1)
			}
			if err := os.WriteFile(*sysoPath, sysoBytes, 0o644); err != nil {
				fmt.Fprintf(os.Stderr, "write syso: %v\n", err)
				os.Exit(1)
			}
		}
	}

	if *verifyPE != "" {
		if err := verifyPEExecutable(*verifyPE, *arch); err != nil {
			fmt.Fprintf(os.Stderr, "verify PE failed: %v\n", err)
			os.Exit(1)
		}
	}

	if *zipOut != "" {
		if *zipExe == "" {
			fmt.Fprintln(os.Stderr, "-zip-exe is required when -zip is specified")
			os.Exit(2)
		}
		if err := writePortableZip(*zipOut, *zipExe); err != nil {
			fmt.Fprintf(os.Stderr, "write portable zip: %v\n", err)
			os.Exit(1)
		}
	}
}

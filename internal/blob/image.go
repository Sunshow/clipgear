package blob

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	"image/png"
	"os"

	"golang.org/x/image/draw"
	_ "golang.org/x/image/bmp"
	_ "golang.org/x/image/tiff"
	_ "golang.org/x/image/webp"

	"clipgear/pkg/model"
)

func (m *FSManager) SaveNormalizedImage(rawBytes []byte) (*ImageMeta, error) {
	img, format, err := image.Decode(bytes.NewReader(rawBytes))
	if err != nil {
		return nil, fmt.Errorf("decode image: %w", err)
	}
	bounds := img.Bounds()
	w, h := bounds.Dx(), bounds.Dy()
	if w <= 0 || h <= 0 {
		return nil, fmt.Errorf("invalid image dimensions %dx%d", w, h)
	}

	var pngBytes []byte
	if format == "png" {
		pngBytes = rawBytes
	} else {
		var buf bytes.Buffer
		enc := png.Encoder{CompressionLevel: png.DefaultCompression}
		if err := enc.Encode(&buf, img); err != nil {
			return nil, fmt.Errorf("encode normalized png: %w", err)
		}
		pngBytes = buf.Bytes()
	}

	sum := sha256.Sum256(pngBytes)
	hash := hex.EncodeToString(sum[:])
	if _, _, err := m.putWithHash(hash, pngBytes); err != nil {
		return nil, err
	}

	contentHash := ""
	if format == "gif" {
		contentHash = model.HashImage(rawBytes)
	} else {
		contentHash = model.HashImageFromDecoded(img)
	}

	return &ImageMeta{
		BlobHash:    hash,
		ContentHash: contentHash,
		Width:       w,
		Height:      h,
		ByteSize:    int64(len(pngBytes)),
	}, nil
}

func (m *FSManager) GenerateThumbnail(blobHash string, maxHeightPx int) (string, error) {
	if maxHeightPx <= 0 {
		maxHeightPx = 240
	}
	thumbTarget := m.ThumbPath(blobHash)
	if thumbTarget == "" {
		return "", ErrInvalidHash
	}
	if st, err := os.Stat(thumbTarget); err == nil && !st.IsDir() && st.Size() > 0 {
		return thumbTarget, nil
	}

	raw, err := m.GetBytes(blobHash)
	if err != nil {
		return "", fmt.Errorf("read source image blob: %w", err)
	}
	src, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return "", fmt.Errorf("decode source image blob: %w", err)
	}

	srcBounds := src.Bounds()
	srcW, srcH := srcBounds.Dx(), srcBounds.Dy()
	dstW, dstH := srcW, srcH
	if srcH > maxHeightPx {
		dstH = maxHeightPx
		dstW = max(1, int(float64(srcW)*float64(maxHeightPx)/float64(srcH)))
	}

	var outImg image.Image = src
	if dstW != srcW || dstH != srcH {
		dst := image.NewNRGBA(image.Rect(0, 0, dstW, dstH))
		draw.CatmullRom.Scale(dst, dst.Bounds(), src, srcBounds, draw.Over, nil)
		outImg = dst
	}

	var buf bytes.Buffer
	if err := png.Encode(&buf, outImg); err != nil {
		return "", fmt.Errorf("encode thumbnail: %w", err)
	}
	if err := m.writeFileAtomic(thumbTarget, buf.Bytes(), 0o644, true); err != nil {
		return "", err
	}
	return thumbTarget, nil
}

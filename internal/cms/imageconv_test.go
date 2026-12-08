package cms

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"testing"

	"github.com/gen2brain/webp"
)

// buildJPEG 生成一张左红右蓝的 JPEG，并按需插入 EXIF Orientation。
func buildJPEG(t *testing.T, w, h, orientation int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			if x < w/2 {
				img.Set(x, y, color.RGBA{R: 220, G: 20, B: 20, A: 255})
			} else {
				img.Set(x, y, color.RGBA{R: 20, G: 20, B: 220, A: 255})
			}
		}
	}
	var raw bytes.Buffer
	if err := jpeg.Encode(&raw, img, &jpeg.Options{Quality: 92}); err != nil {
		t.Fatalf("jpeg encode: %v", err)
	}
	if orientation == 1 {
		return raw.Bytes()
	}

	tiff := make([]byte, 26)
	copy(tiff[0:2], "II")
	binary.LittleEndian.PutUint16(tiff[2:4], 42)
	binary.LittleEndian.PutUint32(tiff[4:8], 8)
	binary.LittleEndian.PutUint16(tiff[8:10], 1)       // 1 个 IFD 条目
	binary.LittleEndian.PutUint16(tiff[10:12], 0x0112) // Orientation
	binary.LittleEndian.PutUint16(tiff[12:14], 3)      // SHORT
	binary.LittleEndian.PutUint32(tiff[14:18], 1)      // count = 1
	binary.LittleEndian.PutUint16(tiff[18:20], uint16(orientation))
	binary.LittleEndian.PutUint32(tiff[22:26], 0) // 没有下一个 IFD

	payload := append([]byte("Exif\x00\x00"), tiff...)
	segLen := 2 + len(payload)
	segment := []byte{0xFF, 0xE1, byte(segLen >> 8), byte(segLen)}
	body := raw.Bytes()[2:] // 去掉原 JPEG 的 SOI
	return append(append([]byte{0xFF, 0xD8}, append(segment, payload...)...), body...)
}

func TestConvertImageToWebPRotatesByEXIF(t *testing.T) {
	src := buildJPEG(t, 200, 100, 6) // 6 = 顺时针 90°
	if got := jpegOrientation(src); got != 6 {
		t.Fatalf("jpegOrientation = %d, want 6", got)
	}

	out, w, h, ok := convertImageToWebP(src, ".jpg")
	if !ok {
		t.Fatal("convertImageToWebP 失败")
	}
	if w != 100 || h != 200 {
		t.Fatalf("尺寸 = %dx%d, want 100x200（应已旋转）", w, h)
	}
	img, err := webp.Decode(bytes.NewReader(out))
	if err != nil {
		t.Fatalf("decode webp: %v", err)
	}
	if b := img.Bounds(); b.Dx() != 100 || b.Dy() != 200 {
		t.Fatalf("webp bounds = %v", b)
	}
	// 旋转 90° 顺时针后，原来的左列（红）变成顶部一行。
	if r, _, b, _ := img.At(50, 5).RGBA(); r < 40000 || b > 20000 {
		t.Errorf("顶部应为红色，实际 r=%d b=%d", r>>8, b>>8)
	}
	if r, _, b, _ := img.At(50, 195).RGBA(); b < 40000 || r > 20000 {
		t.Errorf("底部应为蓝色，实际 r=%d b=%d", r>>8, b>>8)
	}
}

func TestConvertImageToWebPKeepsAlpha(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 8, 8))
	for y := 0; y < 8; y++ {
		for x := 0; x < 8; x++ {
			img.Set(x, y, color.NRGBA{R: 255, A: 255})
		}
	}
	img.Set(3, 3, color.NRGBA{})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("png encode: %v", err)
	}

	out, _, _, ok := convertImageToWebP(buf.Bytes(), ".png")
	if !ok {
		t.Fatal("convertImageToWebP 失败")
	}
	decoded, err := webp.Decode(bytes.NewReader(out))
	if err != nil {
		t.Fatalf("decode webp: %v", err)
	}
	if _, _, _, a := decoded.At(3, 3).RGBA(); a > 0x2000 {
		t.Errorf("透明像素 alpha = %d, 期望接近 0", a>>8)
	}
}

func TestConvertImageToWebPSkipsAnimatedGIF(t *testing.T) {
	pal := color.Palette{color.Black, color.White}
	frame := image.NewPaletted(image.Rect(0, 0, 4, 4), pal)
	anim := &gif.GIF{Image: []*image.Paletted{frame, frame}, Delay: []int{10, 10}}
	var buf bytes.Buffer
	if err := gif.EncodeAll(&buf, anim); err != nil {
		t.Fatalf("gif encode: %v", err)
	}
	if _, _, _, ok := convertImageToWebP(buf.Bytes(), ".gif"); ok {
		t.Error("动图 GIF 不应被转换")
	}
}

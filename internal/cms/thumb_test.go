package cms

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"mime/multipart"
	"os"
	"path/filepath"
	"testing"

	"github.com/gen2brain/webp"
)

// buildPNG 生成水平渐变的 PNG，尺寸由调用方指定。
func buildPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.NRGBA{R: uint8(x % 256), G: uint8(y % 256), B: 128, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("png encode: %v", err)
	}
	return buf.Bytes()
}

// newUploadHeader 用 multipart 编码一个文件，返回可直接交给 saveUpload 的头部。
func newUploadHeader(t *testing.T, filename string, data []byte) *multipart.FileHeader {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, err := mw.CreateFormFile("file", filename)
	if err != nil {
		t.Fatalf("create form file: %v", err)
	}
	if _, err := fw.Write(data); err != nil {
		t.Fatalf("write form file: %v", err)
	}
	if err := mw.Close(); err != nil {
		t.Fatalf("close multipart writer: %v", err)
	}
	mr := multipart.NewReader(&buf, mw.Boundary())
	form, err := mr.ReadForm(int64(buf.Len()) + 1<<20)
	if err != nil {
		t.Fatalf("read form: %v", err)
	}
	files := form.File["file"]
	if len(files) != 1 {
		t.Fatalf("multipart 文件数 = %d, want 1", len(files))
	}
	return files[0]
}

func TestThumbnailImageScalesDown(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 1000, 500))
	for y := 0; y < 500; y++ {
		for x := 0; x < 1000; x++ {
			if x < 500 {
				img.Set(x, y, color.NRGBA{R: 220, B: 20, A: 255})
			} else {
				img.Set(x, y, color.NRGBA{R: 20, B: 220, A: 255})
			}
		}
	}
	thumb := thumbnailImage(img, thumbWidth)
	if thumb == nil {
		t.Fatal("thumbnailImage 返回 nil")
	}
	if b := thumb.Bounds(); b.Dx() != 480 || b.Dy() != 240 {
		t.Fatalf("缩略图尺寸 = %dx%d, want 480x240", b.Dx(), b.Dy())
	}
	// 左半红、右半蓝，缩略后仍应是左红右蓝。
	if r, _, b, _ := thumb.At(4, 120).RGBA(); r < 50000 || b > 20000 {
		t.Errorf("左半应为红色，实际 r=%d b=%d", r>>8, b>>8)
	}
	if r, _, b, _ := thumb.At(475, 120).RGBA(); b < 50000 || r > 20000 {
		t.Errorf("右半应为蓝色，实际 r=%d b=%d", r>>8, b>>8)
	}
}

func TestThumbnailImageDoesNotUpscale(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 100, 80))
	img.Set(10, 10, color.NRGBA{R: 200, G: 100, B: 50, A: 255})
	thumb := thumbnailImage(img, thumbWidth)
	if b := thumb.Bounds(); b.Dx() != 100 || b.Dy() != 80 {
		t.Fatalf("小图不应放大，尺寸 = %dx%d, want 100x80", b.Dx(), b.Dy())
	}
	if r, g, b, a := thumb.At(10, 10).RGBA(); r>>8 != 200 || g>>8 != 100 || b>>8 != 50 || a>>8 != 255 {
		t.Errorf("像素被改动: r=%d g=%d b=%d a=%d", r>>8, g>>8, b>>8, a>>8)
	}
}

func TestThumbnailImageKeepsAlpha(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 960, 480))
	// 左半是「全透明黑」，右半是不透明蓝。若按非预乘平均，左半会变成
	// 不透明的黑色块；正确结果应保留 alpha=0。
	for y := 0; y < 480; y++ {
		for x := 0; x < 960; x++ {
			if x >= 480 {
				img.Set(x, y, color.NRGBA{B: 255, A: 255})
			}
		}
	}
	thumb := thumbnailImage(img, thumbWidth)
	if b := thumb.Bounds(); b.Dx() != 480 || b.Dy() != 240 {
		t.Fatalf("缩略图尺寸 = %dx%d, want 480x240", b.Dx(), b.Dy())
	}
	if _, _, _, a := thumb.At(4, 120).RGBA(); a > 0x0800 {
		t.Errorf("透明区域 alpha = %d, 期望接近 0", a>>8)
	}
	if _, _, b, a := thumb.At(475, 120).RGBA(); b < 50000 || a < 0xF000 {
		t.Errorf("不透明区域应为蓝色，实际 b=%d a=%d", b>>8, a>>8)
	}

	// 半透明像素缩放后 alpha 应保持在 128 左右（预乘/解预乘不丢 alpha）。
	half := image.NewNRGBA(image.Rect(0, 0, 960, 480))
	for y := 0; y < 480; y++ {
		for x := 0; x < 960; x++ {
			half.Set(x, y, color.NRGBA{R: 255, A: 128})
		}
	}
	scaled := thumbnailImage(half, thumbWidth)
	if _, _, _, a := scaled.At(4, 120).RGBA(); a < 0x7000 || a > 0x9000 {
		t.Errorf("半透明像素 alpha = %d, want ≈128", a>>8)
	}
}

func TestEncodeThumbnailKeepsAlpha(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 960, 480))
	for y := 0; y < 480; y++ {
		for x := 0; x < 960; x++ {
			if x >= 480 {
				img.Set(x, y, color.NRGBA{R: 255, A: 255})
			}
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("png encode: %v", err)
	}
	out, w, h, ok := encodeThumbnail(buf.Bytes(), thumbWidth)
	if !ok {
		t.Fatal("encodeThumbnail 失败")
	}
	if w != 480 || h != 240 {
		t.Fatalf("尺寸 = %dx%d, want 480x240", w, h)
	}
	decoded, err := webp.Decode(bytes.NewReader(out))
	if err != nil {
		t.Fatalf("decode webp: %v", err)
	}
	if _, _, _, a := decoded.At(4, 120).RGBA(); a > 0x1000 {
		t.Errorf("透明区域 alpha = %d, 期望接近 0", a>>8)
	}
	if r, _, _, a := decoded.At(475, 120).RGBA(); r < 40000 || a < 0xF000 {
		t.Errorf("不透明区域应为红色，实际 r=%d a=%d", r>>8, a>>8)
	}
}

func TestThumbnailKey(t *testing.T) {
	cases := map[string]string{
		"2026/12/abcd.webp":  "2026/12/abcd-480.webp",
		"2026/12/abcd.PNG":   "2026/12/abcd-480.webp",
		"2026/12/noext":      "2026/12/noext-480.webp",
		"2026/12/a.b.c.webp": "2026/12/a.b.c-480.webp",
	}
	for in, want := range cases {
		if got := thumbnailKey(in); got != want {
			t.Errorf("thumbnailKey(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSaveUploadCreatesThumbnail(t *testing.T) {
	a := newTestApp(t)
	fh := newUploadHeader(t, "photo.png", buildPNG(t, 800, 400))
	m, err := a.saveUpload(fh, 0)
	if err != nil {
		t.Fatalf("saveUpload: %v", err)
	}
	if filepath.Ext(m.FileName) != ".webp" {
		t.Fatalf("原图扩展名 = %q, want .webp", filepath.Ext(m.FileName))
	}
	if m.ThumbURL == "" {
		t.Fatal("ThumbURL 为空，应生成缩略图")
	}
	wantKey := thumbnailKey(m.FileName)
	thumbPath := filepath.Join(a.cfg.UploadDir, filepath.FromSlash(wantKey))
	data, err := os.ReadFile(thumbPath)
	if err != nil {
		t.Fatalf("读取缩略图 %s: %v", thumbPath, err)
	}
	img, err := webp.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("decode 缩略图: %v", err)
	}
	if b := img.Bounds(); b.Dx() != 480 || b.Dy() != 240 {
		t.Fatalf("缩略图尺寸 = %dx%d, want 480x240", b.Dx(), b.Dy())
	}
	if want := "/uploads/" + wantKey; m.ThumbURL != want {
		t.Errorf("ThumbURL = %q, want %q", m.ThumbURL, want)
	}
}

func TestSaveUploadPDFHasNoThumbnail(t *testing.T) {
	a := newTestApp(t)
	pdf := []byte("%PDF-1.4\n1 0 obj\n<<>>\nendobj\ntrailer\n<<>>\n%%EOF\n")
	fh := newUploadHeader(t, "doc.pdf", pdf)
	m, err := a.saveUpload(fh, 0)
	if err != nil {
		t.Fatalf("saveUpload: %v", err)
	}
	if m.ThumbURL != "" {
		t.Errorf("PDF 不应有缩略图，ThumbURL = %q", m.ThumbURL)
	}
}

func TestThumbURLFallsBackToOriginal(t *testing.T) {
	a := newTestApp(t)
	withThumb := Media{FileName: "2026/12/a.webp", URL: "/uploads/2026/12/a.webp", ThumbURL: "/uploads/2026/12/a-480.webp", MimeType: "image/webp"}
	noThumb := Media{FileName: "2026/12/b.webp", URL: "/uploads/2026/12/b.webp", MimeType: "image/webp"}
	for _, m := range []*Media{&withThumb, &noThumb} {
		if err := a.db.Create(m).Error; err != nil {
			t.Fatalf("create media: %v", err)
		}
	}

	if got := a.thumbURL(withThumb.URL); got != withThumb.ThumbURL {
		t.Errorf("有缩略图时应返回缩略图，got %q", got)
	}
	if got := a.thumbURL(noThumb.URL); got != noThumb.URL {
		t.Errorf("没有缩略图时应回退原图，got %q", got)
	}
	if got := a.thumbURL("https://example.com/x.jpg"); got != "https://example.com/x.jpg" {
		t.Errorf("媒体库外的地址应原样返回，got %q", got)
	}
	if got := a.thumbURL("  "); got != "" {
		t.Errorf("空地址应返回空串，got %q", got)
	}
}

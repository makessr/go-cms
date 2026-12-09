package cms

import (
	"bytes"
	"image"
	"net/url"
	"strconv"
	"testing"

	"github.com/gen2brain/webp"
	"github.com/gin-gonic/gin"
)

// TestRotateImage90 验证顺时针旋转后的尺寸与像素落点。
func TestRotateImage90(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 2, 3))
	img.Set(0, 0, image.White)
	img.Set(1, 2, image.Black)

	out := rotateImage(img, 90)
	b := out.Bounds()
	if b.Dx() != 3 || b.Dy() != 2 {
		t.Fatalf("旋转 90° 后尺寸 = %dx%d, want 3x2", b.Dx(), b.Dy())
	}
	// 左上角 (0,0) 顺时针转到右上角 (2,0)。
	if r, _, _, _ := out.At(2, 0).RGBA(); r == 0 {
		t.Error("(0,0) 应旋转到 (2,0)")
	}
	// (1,2) 顺时针转到 (0,1)。
	if r, _, _, _ := out.At(0, 1).RGBA(); r != 0 {
		t.Errorf("(1,2) 应旋转到 (0,1)，实际 r=%d", r)
	}
}

// TestScaleToWidthKeepsAspect 验证等比缩小且不放大。
func TestScaleToWidthKeepsAspect(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 1000, 500))
	out := scaleToWidth(img, 200)
	if b := out.Bounds(); b.Dx() != 200 || b.Dy() != 100 {
		t.Fatalf("缩放到 200 宽后尺寸 = %dx%d, want 200x100", b.Dx(), b.Dy())
	}
	if out := scaleToWidth(img, 2000); out.Bounds().Dx() != 1000 {
		t.Errorf("不应放大，宽度 = %d", out.Bounds().Dx())
	}
}

// TestAdminMediaEditRotates 验证在线编辑接口会覆盖原对象并更新宽高。
func TestAdminMediaEditRotates(t *testing.T) {
	a := newTestApp(t)
	chdirModuleRoot(t)
	if err := a.loadTemplates(); err != nil {
		t.Fatalf("加载模板失败: %v", err)
	}
	gin.SetMode(gin.TestMode)
	a.router = a.buildRouter()

	// 200x300 的 PNG 上传后会转成同尺寸 WebP。
	m, err := a.saveUpload(newUploadHeader(t, "photo.png", buildPNG(t, 200, 300)), 0)
	if err != nil {
		t.Fatalf("saveUpload: %v", err)
	}
	if err := a.db.Create(m).Error; err != nil {
		t.Fatalf("写入记录: %v", err)
	}
	if m.Width != 200 || m.Height != 300 {
		t.Fatalf("上传后尺寸 = %dx%d, want 200x300", m.Width, m.Height)
	}

	w := adminPost(t, a, "/admin/media/edit/"+strconv.FormatUint(uint64(m.ID), 10), url.Values{"rotate": {"90"}})
	if w.Code != 302 {
		t.Fatalf("编辑接口状态码 = %d, want 302", w.Code)
	}

	var got Media
	if err := a.db.First(&got, m.ID).Error; err != nil {
		t.Fatalf("重新读取记录: %v", err)
	}
	if got.Width != 300 || got.Height != 200 {
		t.Fatalf("旋转 90° 后记录尺寸 = %dx%d, want 300x200", got.Width, got.Height)
	}

	data, err := a.readMediaObject(&got)
	if err != nil {
		t.Fatalf("读取旋转后的文件: %v", err)
	}
	img, err := webp.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("解码旋转后的 WebP: %v", err)
	}
	if b := img.Bounds(); b.Dx() != 300 || b.Dy() != 200 {
		t.Fatalf("旋转后文件尺寸 = %dx%d, want 300x200", b.Dx(), b.Dy())
	}
	if got.ThumbURL == "" {
		t.Error("旋转后应重新生成缩略图")
	}
}

// TestAdminMediaMigrateMovesRecordToCurrentStorage 验证迁移会把记录更新到当前驱动。
func TestAdminMediaMigrateMovesRecordToCurrentStorage(t *testing.T) {
	a := newTestApp(t)
	chdirModuleRoot(t)
	if err := a.loadTemplates(); err != nil {
		t.Fatalf("加载模板失败: %v", err)
	}
	gin.SetMode(gin.TestMode)
	a.router = a.buildRouter()

	m, err := a.saveUpload(newUploadHeader(t, "photo.png", buildPNG(t, 120, 80)), 0)
	if err != nil {
		t.Fatalf("saveUpload: %v", err)
	}
	// 模拟历史记录：文件其实还在本地，但记录标记为 s3。
	m.Storage = "s3"
	if err := a.db.Create(m).Error; err != nil {
		t.Fatalf("写入记录: %v", err)
	}
	oldURL := m.URL

	w := adminPost(t, a, "/admin/media/migrate", url.Values{})
	if w.Code != 302 {
		t.Fatalf("迁移接口状态码 = %d, want 302", w.Code)
	}
	var got Media
	if err := a.db.First(&got, m.ID).Error; err != nil {
		t.Fatalf("重新读取记录: %v", err)
	}
	if got.Storage != "local" {
		t.Fatalf("迁移后 Storage = %q, want local", got.Storage)
	}
	if got.URL != oldURL {
		t.Errorf("本地存储迁移后地址应保持不变: %q -> %q", oldURL, got.URL)
	}
	if _, err := a.readMediaObject(&got); err != nil {
		t.Errorf("迁移后应能读到文件: %v", err)
	}
}

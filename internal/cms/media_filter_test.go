package cms

import (
	"net/http/httptest"
	"strings"
	"testing"
)

// TestAdminMediaFilter 验证媒体库按文件名搜索与按类型筛选，且与分页共用查询参数。
func TestAdminMediaFilter(t *testing.T) {
	a := newTestApp(t)
	setupAdminRouter(t, a)

	img, err := a.saveUpload(newUploadHeader(t, "holiday-photo.png", buildPNG(t, 20, 20)), 0)
	if err != nil {
		t.Fatalf("上传图片: %v", err)
	}
	doc, err := a.saveUpload(newUploadHeader(t, "meeting-notes.pdf", []byte("%PDF-1.4 test")), 0)
	if err != nil {
		t.Fatalf("上传文档: %v", err)
	}
	for _, m := range []*Media{img, doc} {
		if err := a.db.Create(m).Error; err != nil {
			t.Fatalf("写入媒体记录: %v", err)
		}
	}

	body := func(path string) string {
		w := adminGetAs(t, a, path)
		if w.Code != 200 {
			t.Fatalf("%s 状态码 = %d, body=%s", path, w.Code, w.Body.String())
		}
		return w.Body.String()
	}

	all := body("/admin/media")
	if !strings.Contains(all, "holiday-photo.png") || !strings.Contains(all, "meeting-notes.pdf") {
		head := all
		if len(head) > 600 {
			head = head[:600]
		}
		t.Fatalf("未筛选时应列出全部文件; body head=%s", head)
	}

	searched := body("/admin/media?q=notes")
	if !strings.Contains(searched, "meeting-notes.pdf") || strings.Contains(searched, "holiday-photo.png") {
		t.Fatal("按文件名搜索应只命中 notes")
	}

	onlyImage := body("/admin/media?kind=image")
	if !strings.Contains(onlyImage, "holiday-photo.png") || strings.Contains(onlyImage, "meeting-notes.pdf") {
		t.Fatal("图片筛选应只命中图片")
	}

	onlyFile := body("/admin/media?kind=file")
	if !strings.Contains(onlyFile, "meeting-notes.pdf") || strings.Contains(onlyFile, "holiday-photo.png") {
		t.Fatal("文档筛选应只命中非图片")
	}

	miss := body("/admin/media?q=no-such-file")
	if !strings.Contains(miss, "没有找到匹配的文件") {
		t.Fatal("无匹配时应显示空状态提示")
	}

	if img.MimeType == "" || doc.MimeType == "" {
		t.Fatal("测试数据应带 mime 类型")
	}
	_ = httptest.NewRecorder()
}

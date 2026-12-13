package cms

import "testing"

func TestPrepareUploadRejectsContentMismatch(t *testing.T) {
	html := []byte("<html><script>alert(1)</script></html>")
	if _, err := prepareUpload(newUploadHeader(t, "evil.png", html)); err == nil {
		t.Fatal("伪装成 png 的 HTML 应被拒绝")
	}
	if _, err := prepareUpload(newUploadHeader(t, "evil.jpg", html)); err == nil {
		t.Fatal("伪装成 jpg 的 HTML 应被拒绝")
	}

	if _, err := prepareUpload(newUploadHeader(t, "ok.png", buildPNG(t, 8, 8))); err != nil {
		t.Fatalf("合法 PNG 被拒绝: %v", err)
	}

	// PDF 允许 %PDF- 出现在文件前 1024 字节内。
	pdf := append([]byte("%PDF-1.7\n"), make([]byte, 32)...)
	if _, err := prepareUpload(newUploadHeader(t, "doc.pdf", pdf)); err != nil {
		t.Fatalf("合法 PDF 被拒绝: %v", err)
	}
	if _, err := prepareUpload(newUploadHeader(t, "fake.pdf", []byte("not a pdf"))); err == nil {
		t.Fatal("伪装成 pdf 的文本应被拒绝")
	}
}

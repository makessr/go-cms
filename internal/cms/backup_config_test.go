package cms

import (
	"archive/zip"
	"io"
	"path/filepath"
	"strings"
	"testing"
)

func TestBackupConfigHidesDSN(t *testing.T) {
	a := newTestApp(t)
	dest := filepath.Join(t.TempDir(), "backup.zip")
	if _, _, err := a.buildBackupZip(dest); err != nil {
		t.Fatalf("生成备份失败: %v", err)
	}
	zr, err := zip.OpenReader(dest)
	if err != nil {
		t.Fatalf("打开备份失败: %v", err)
	}
	defer zr.Close()

	found := false
	for _, f := range zr.File {
		if f.Name != backupConfigName {
			continue
		}
		found = true
		rc, err := f.Open()
		if err != nil {
			t.Fatalf("读取 config.json 失败: %v", err)
		}
		raw, err := io.ReadAll(rc)
		rc.Close()
		if err != nil {
			t.Fatalf("读取 config.json 失败: %v", err)
		}
		text := string(raw)
		if !strings.Contains(text, `"dsn": ""`) {
			t.Fatalf("备份 config.json 不应包含数据库 DSN，实际为 %s", text)
		}
		if strings.Contains(strings.ToLower(text), "password") {
			t.Fatalf("备份 config.json 含密码字段: %s", text)
		}
	}
	if !found {
		t.Fatal("备份缺少 config.json")
	}
}

package cms

import (
	"archive/zip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeTestZip(t *testing.T, dest string, files map[string][]byte) {
	t.Helper()
	out, err := os.Create(dest)
	if err != nil {
		t.Fatalf("创建测试 zip 失败: %v", err)
	}
	defer out.Close()
	zw := zip.NewWriter(out)
	for name, body := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatalf("写入 zip 条目失败: %v", err)
		}
		if _, err := w.Write(body); err != nil {
			t.Fatalf("写入 zip 内容失败: %v", err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("关闭 zip 失败: %v", err)
	}
}

func announcementTitles(t *testing.T, app *App) []string {
	t.Helper()
	var titles []string
	if err := app.db.Model(&Announcement{}).Order("id").Pluck("title", &titles).Error; err != nil {
		t.Fatalf("读取公告失败: %v", err)
	}
	return titles
}

func TestBackupZipRoundTrip(t *testing.T) {
	app := newTestApp(t)
	if err := os.MkdirAll(app.cfg.UploadDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(app.cfg.UploadDir, "hello.txt"), []byte("hi"), 0o644); err != nil {
		t.Fatal(err)
	}
	app.db.Create(&Announcement{Title: "备份前", Visible: true, PublishedAt: time.Now()})

	zipPath := filepath.Join(t.TempDir(), "backup.zip")
	manifest, _, err := app.buildBackupZip(zipPath)
	if err != nil {
		t.Fatalf("生成备份失败: %v", err)
	}
	if manifest.App != "gocms" || manifest.Driver != DriverSQLite {
		t.Fatalf("备份清单不对: %+v", manifest)
	}

	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		t.Fatalf("打开备份失败: %v", err)
	}
	names := map[string]bool{}
	for _, f := range zr.File {
		names[f.Name] = true
	}
	zr.Close()
	for _, want := range []string{"cms.db", "manifest.json", "uploads/hello.txt"} {
		if !names[want] {
			t.Fatalf("备份里缺少 %s，实际 %v", want, names)
		}
	}

	// 备份之后再加一条，并删掉附件，恢复后应当都回到备份时的状态。
	app.db.Create(&Announcement{Title: "备份后", Visible: true, PublishedAt: time.Now()})
	if err := os.Remove(filepath.Join(app.cfg.UploadDir, "hello.txt")); err != nil {
		t.Fatal(err)
	}
	if got := announcementTitles(t, app); len(got) != 2 {
		t.Fatalf("恢复前应有 2 条公告，实际 %v", got)
	}

	if err := app.restoreFromZip(zipPath); err != nil {
		t.Fatalf("恢复失败: %v", err)
	}
	got := announcementTitles(t, app)
	if len(got) != 1 || got[0] != "备份前" {
		t.Fatalf("恢复后公告应回到备份时的状态，实际 %v", got)
	}
	if _, err := os.Stat(filepath.Join(app.cfg.UploadDir, "hello.txt")); err != nil {
		t.Fatalf("恢复后附件应存在: %v", err)
	}
	if !app.Installed() {
		t.Fatal("恢复后应标记为已安装")
	}
}

func TestRestoreRejectsZipSlip(t *testing.T) {
	app := newTestApp(t)
	zipPath := filepath.Join(t.TempDir(), "evil.zip")
	writeTestZip(t, zipPath, map[string][]byte{
		"cms.db":     []byte("not a database"),
		"../evil.sh": []byte("rm -rf /"),
	})
	err := app.restoreFromZip(zipPath)
	if err == nil || !strings.Contains(err.Error(), "非法路径") {
		t.Fatalf("应当拒绝路径穿越，实际错误: %v", err)
	}
	if err := app.db.Create(&Announcement{Title: "仍然可用", Visible: true, PublishedAt: time.Now()}).Error; err != nil {
		t.Fatalf("拒绝后数据库应保持可用: %v", err)
	}
}

func TestRestoreRejectsUnknownEntry(t *testing.T) {
	app := newTestApp(t)
	zipPath := filepath.Join(t.TempDir(), "unknown.zip")
	writeTestZip(t, zipPath, map[string][]byte{
		"cms.db":     []byte("x"),
		"notes.txt":  []byte("x"),
		"plugins/a":  []byte("x"),
		"uploads/ok": []byte("x"),
	})
	err := app.restoreFromZip(zipPath)
	if err == nil || !strings.Contains(err.Error(), "未知文件") {
		t.Fatalf("应当拒绝未知文件，实际错误: %v", err)
	}
}

func TestRestoreRequiresDatabase(t *testing.T) {
	app := newTestApp(t)
	zipPath := filepath.Join(t.TempDir(), "nodata.zip")
	writeTestZip(t, zipPath, map[string][]byte{
		"manifest.json": []byte(`{"app":"gocms"}`),
	})
	err := app.restoreFromZip(zipPath)
	if err == nil || !strings.Contains(err.Error(), "cms.db") {
		t.Fatalf("应当提示缺少数据库，实际错误: %v", err)
	}
}

func TestRestoreRejectsBrokenDatabase(t *testing.T) {
	app := newTestApp(t)
	zipPath := filepath.Join(t.TempDir(), "broken.zip")
	writeTestZip(t, zipPath, map[string][]byte{
		"cms.db": []byte("this is not a sqlite database at all"),
	})
	if err := app.restoreFromZip(zipPath); err == nil {
		t.Fatal("损坏的数据库应当被拒绝")
	}
}

func TestRestoreRejectsForeignManifest(t *testing.T) {
	app := newTestApp(t)
	zipPath := filepath.Join(t.TempDir(), "foreign.zip")
	writeTestZip(t, zipPath, map[string][]byte{
		"manifest.json": []byte(`{"app":"other-cms"}`),
		"cms.db":        []byte("x"),
	})
	err := app.restoreFromZip(zipPath)
	if err == nil || !strings.Contains(err.Error(), "不是 GoCMS") {
		t.Fatalf("应当拒绝其他系统的备份，实际错误: %v", err)
	}
}

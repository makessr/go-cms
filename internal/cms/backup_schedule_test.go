package cms

import (
	"archive/zip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRunScheduledBackupWritesStatusAndVerifies(t *testing.T) {
	a := newTestApp(t)
	a.cfg.BackupDir = t.TempDir()
	a.cfg.BackupKeep = 2
	a.cfg.BackupVerify = true

	st, err := a.runScheduledBackup()
	if err != nil {
		t.Fatalf("定时备份失败: %v", err)
	}
	if st.LastFile == "" {
		t.Fatal("LastFile 为空")
	}
	path := filepath.Join(a.cfg.BackupDir, st.LastFile)
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("备份文件不存在: %v", err)
	}
	if _, err := os.Stat(filepath.Join(a.cfg.BackupDir, backupStatusName)); err != nil {
		t.Fatalf("status.json 未写入: %v", err)
	}
	zr, err := zip.OpenReader(path)
	if err != nil {
		t.Fatalf("备份不是有效 zip: %v", err)
	}
	defer zr.Close()
	var hasDB, hasManifest bool
	for _, f := range zr.File {
		switch f.Name {
		case backupDBName:
			hasDB = true
		case backupManifestName:
			hasManifest = true
		}
	}
	if !hasDB || !hasManifest {
		t.Fatalf("备份条目缺少 cms.db/manifest.json: db=%v manifest=%v", hasDB, hasManifest)
	}
	if _, err := a.verifyBackupArchive(path); err != nil {
		t.Fatalf("备份校验失败: %v", err)
	}

	// 状态要能跨进程恢复：模拟重启后重新加载。
	a.backupState = backupStatus{}
	a.loadBackupStatus()
	if a.backupState.LastFile != st.LastFile || a.backupState.LastSuccess.IsZero() {
		t.Fatalf("status 未恢复: %+v", a.backupState)
	}
}

func TestRunScheduledBackupPrunesOldArchives(t *testing.T) {
	a := newTestApp(t)
	a.cfg.BackupDir = t.TempDir()
	a.cfg.BackupKeep = 2
	a.cfg.BackupVerify = false

	base := time.Date(2026, 12, 9, 3, 0, 0, 0, time.Local)
	for i := 0; i < 4; i++ {
		if _, err := a.runBackup("gocms", base.Add(time.Duration(i)*time.Second)); err != nil {
			t.Fatalf("第 %d 次备份失败: %v", i, err)
		}
	}
	archives := a.listBackupArchives(0)
	if len(archives) != 2 {
		t.Fatalf("保留 %d 份，want 2: %+v", len(archives), archives)
	}
	for _, arch := range archives {
		if !strings.HasPrefix(arch.Name, "gocms-") {
			t.Fatalf("意外文件: %s", arch.Name)
		}
	}
}

func TestBackupBeforeUpgradeCreatesPreUpgradeArchive(t *testing.T) {
	old := Version
	Version = "9.9.9"
	t.Cleanup(func() { Version = old })

	a := newTestApp(t)
	a.cfg.BackupDir = t.TempDir()
	if err := a.saveSettings(map[string]string{"app_version": "0.1.0"}); err != nil {
		t.Fatal(err)
	}
	a.backupBeforeUpgrade()
	archives := a.listBackupArchives(0)
	if len(archives) != 1 || !strings.HasPrefix(archives[0].Name, "pre-upgrade-0.1.0-to-9.9.9-") {
		t.Fatalf("升级前备份文件名不对: %+v", archives)
	}

	// 记录版本后，再次启动不应重复备份。
	a.recordAppVersion()
	a.backupBeforeUpgrade()
	if got := len(a.listBackupArchives(0)); got != 1 {
		t.Fatalf("同版本重复备份: %d", got)
	}
}

func TestBackupIntervalText(t *testing.T) {
	cases := map[time.Duration]string{
		0:                "已关闭",
		24 * time.Hour:   "每 24 小时",
		90 * time.Minute: "1h30m0s",
	}
	for d, want := range cases {
		if got := backupIntervalText(d); got != want {
			t.Fatalf("backupIntervalText(%v) = %q, want %q", d, got, want)
		}
	}
}

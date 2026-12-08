package cms

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func encryptedPayload(t *testing.T, size int) (src, enc, passphrase string) {
	t.Helper()
	dir := t.TempDir()
	src = filepath.Join(dir, "payload.bin")
	enc = filepath.Join(dir, "payload.enc")
	passphrase = "正确的口令 with spaces"
	payload := make([]byte, size)
	for i := range payload {
		payload[i] = byte(i * 7)
	}
	if err := os.WriteFile(src, payload, 0o600); err != nil {
		t.Fatalf("写入测试数据失败: %v", err)
	}
	if err := encryptBackupFile(src, enc, passphrase); err != nil {
		t.Fatalf("加密测试数据失败: %v", err)
	}
	return src, enc, passphrase
}

func TestEncryptDecryptRoundTrip(t *testing.T) {
	// 故意跨过 64 KiB 分块边界，覆盖「刚好整块」和「最后不足一块」两种情况。
	size := backupEncChunkSize*3 + 137
	src, enc, passphrase := encryptedPayload(t, size)

	raw, err := os.ReadFile(enc)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(raw, []byte(backupEncMagic)) {
		t.Fatalf("加密文件没有 magic 头: %q", raw[:len(backupEncMagic)])
	}
	chunks := (size + backupEncChunkSize - 1) / backupEncChunkSize
	wantSize := backupEncHeaderSize + size + chunks*backupEncTagSize
	if len(raw) != wantSize {
		t.Fatalf("加密文件长度 = %d, want %d", len(raw), wantSize)
	}

	out := filepath.Join(t.TempDir(), "plain.bin")
	if err := decryptBackupFile(enc, out, passphrase); err != nil {
		t.Fatalf("解密失败: %v", err)
	}
	plain, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	want, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(plain, want) {
		t.Fatal("解密结果与原文不一致")
	}
}

func TestWhitespacePassphraseIsPartOfKey(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "payload.bin")
	if err := os.WriteFile(src, []byte("payload"), 0o600); err != nil {
		t.Fatal(err)
	}
	enc := src + ".enc"
	if err := encryptBackupFile(src, enc, "   "); err != nil {
		t.Fatalf("空白口令应可用于加密: %v", err)
	}
	if err := decryptBackupFile(enc, filepath.Join(dir, "ok.bin"), "   "); err != nil {
		t.Fatalf("同一空白口令应能解密: %v", err)
	}
	if err := decryptBackupFile(enc, filepath.Join(dir, "bad.bin"), " "); err == nil {
		t.Fatal("空白字符也是口令的一部分，不同空白数不应解密成功")
	}
}

func TestDecryptBackupRejectsWrongPassphrase(t *testing.T) {
	_, enc, _ := encryptedPayload(t, 1024)
	out := filepath.Join(t.TempDir(), "wrong.bin")
	err := decryptBackupFile(enc, out, "错误的口令")
	if err == nil || !strings.Contains(err.Error(), "口令错误或文件已损坏") {
		t.Fatalf("错误口令应给出明确中文错误，实际: %v", err)
	}
	if _, statErr := os.Stat(out); !os.IsNotExist(statErr) {
		t.Fatalf("解密失败后不应留下临时文件: %v", statErr)
	}
}

func TestDecryptBackupRejectsTampering(t *testing.T) {
	_, enc, passphrase := encryptedPayload(t, backupEncChunkSize*2+10)
	good, err := os.ReadFile(enc)
	if err != nil {
		t.Fatal(err)
	}

	cases := map[string][]byte{
		"篡改密文":     flipByte(good, len(good)-1),
		"篡改 nonce": flipByte(good, len(backupEncMagic)+3),
		"篡改 magic": flipByte(good, 0),
		"截断到分块边界":  good[:backupEncHeaderSize+(backupEncChunkSize+backupEncTagSize)*2],
		"截断文件头":    good[:backupEncHeaderSize-1],
		"只剩半个认证标签": good[:backupEncHeaderSize+8],
	}
	for name, raw := range cases {
		t.Run(name, func(t *testing.T) {
			bad := filepath.Join(t.TempDir(), "bad.enc")
			if err := os.WriteFile(bad, raw, 0o600); err != nil {
				t.Fatal(err)
			}
			out := filepath.Join(t.TempDir(), "out.bin")
			if err := decryptBackupFile(bad, out, passphrase); err == nil {
				t.Fatal("损坏的密文不应解密成功")
			}
		})
	}
}

func flipByte(raw []byte, offset int) []byte {
	out := append([]byte(nil), raw...)
	out[offset] ^= 0xff
	return out
}

func TestEncryptedBackupEndToEnd(t *testing.T) {
	app := newTestApp(t)
	app.cfg.BackupDir = t.TempDir()
	app.cfg.BackupKeep = 3
	app.cfg.BackupVerify = true
	app.cfg.BackupPassphrase = "roundtrip-pass"
	app.db.Create(&Announcement{Title: "加密前", Visible: true, PublishedAt: time.Now()})

	st, err := app.runBackup("gocms", time.Now())
	if err != nil {
		t.Fatalf("加密备份失败: %v", err)
	}
	if !st.Encrypted || !strings.HasSuffix(st.LastFile, ".enc") {
		t.Fatalf("状态未标记加密: %+v", st)
	}
	path := filepath.Join(app.cfg.BackupDir, st.LastFile)
	encrypted, err := isEncryptedBackupFile(path)
	if err != nil || !encrypted {
		t.Fatalf("备份不是 GCMSENC1 格式: encrypted=%v err=%v", encrypted, err)
	}
	if _, err := os.Stat(strings.TrimSuffix(path, ".enc") + ".zip"); !os.IsNotExist(err) {
		t.Fatalf("加密后不应残留明文 zip: %v", err)
	}
	// 状态要能跨进程恢复。
	app.backupState = backupStatus{}
	app.loadBackupStatus()
	if !app.backupState.Encrypted || app.backupState.LastFile != st.LastFile {
		t.Fatalf("status 未记录加密状态: %+v", app.backupState)
	}
	// 备份目录里的 .enc 也要能直接校验。
	if _, err := app.verifyBackupArchive(path); err != nil {
		t.Fatalf("加密备份校验失败: %v", err)
	}

	// 改数据后从 .enc 解密恢复，应回到备份时的状态。
	app.db.Create(&Announcement{Title: "加密后", Visible: true, PublishedAt: time.Now()})
	plain, err := app.prepareRestoreZip(path, true, t.TempDir())
	if err != nil {
		t.Fatalf("解密备份失败: %v", err)
	}
	if err := app.restoreFromZip(plain); err != nil {
		t.Fatalf("从加密备份恢复失败: %v", err)
	}
	got := announcementTitles(t, app)
	if len(got) != 1 || got[0] != "加密前" {
		t.Fatalf("恢复后公告应为备份时状态，实际 %v", got)
	}
}

func TestBackupStaysPlaintextWithoutPassphrase(t *testing.T) {
	app := newTestApp(t)
	app.cfg.BackupDir = t.TempDir()
	app.cfg.BackupVerify = false

	st, err := app.runScheduledBackup()
	if err != nil {
		t.Fatalf("明文备份失败: %v", err)
	}
	if st.Encrypted || !strings.HasSuffix(st.LastFile, ".zip") {
		t.Fatalf("未配置口令时应保持明文: %+v", st)
	}
	path := filepath.Join(app.cfg.BackupDir, st.LastFile)
	encrypted, err := isEncryptedBackupFile(path)
	if err != nil || encrypted {
		t.Fatalf("明文备份不应有加密头: encrypted=%v err=%v", encrypted, err)
	}
	if _, err := app.verifyBackupArchive(path); err != nil {
		t.Fatalf("明文备份校验失败: %v", err)
	}
}

func TestEncryptedBackupNeedsPassphraseToRestore(t *testing.T) {
	_, enc, _ := encryptedPayload(t, 4096)
	app := newTestApp(t)
	app.cfg.BackupPassphrase = ""
	if _, err := app.prepareRestoreZip(enc, true, t.TempDir()); err == nil ||
		!strings.Contains(err.Error(), "CMS_BACKUP_PASSPHRASE") {
		t.Fatalf("未配置口令时应提示 CMS_BACKUP_PASSPHRASE，实际: %v", err)
	}
	if _, err := app.verifyBackupArchive(enc); err == nil ||
		!strings.Contains(err.Error(), "CMS_BACKUP_PASSPHRASE") {
		t.Fatalf("未配置口令时校验应失败，实际: %v", err)
	}
}

func TestBackupFailurePostsWebhook(t *testing.T) {
	type received struct {
		payload     backupAlertPayload
		contentType string
	}
	ch := make(chan received, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var p backupAlertPayload
		_ = json.NewDecoder(r.Body).Decode(&p)
		ch <- received{payload: p, contentType: r.Header.Get("Content-Type")}
		w.WriteHeader(http.StatusAccepted)
	}))
	defer srv.Close()

	app := newTestApp(t)
	app.cfg.AlertWebhook = srv.URL
	// 用一个普通文件当「目录的父级」，MkdirAll 必然失败。
	blocker := filepath.Join(t.TempDir(), "blocker")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	app.cfg.BackupDir = filepath.Join(blocker, "sub")

	if _, err := app.runBackup("gocms", time.Now()); err == nil {
		t.Fatal("备份目录不可用时应返回错误")
	}

	select {
	case got := <-ch:
		if got.contentType != "application/json" {
			t.Fatalf("Content-Type = %q", got.contentType)
		}
		if got.payload.Event != "backup_failed" {
			t.Fatalf("event = %q", got.payload.Event)
		}
		if !strings.Contains(got.payload.Error, "创建备份目录失败") {
			t.Fatalf("error 字段不对: %q", got.payload.Error)
		}
		if _, err := time.Parse(time.RFC3339, got.payload.Time); err != nil {
			t.Fatalf("time 不是 RFC3339: %q (%v)", got.payload.Time, err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("等待 webhook 请求超时")
	}
}

func TestBackupWebhookFailureDoesNotBreakBackup(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	defer srv.Close()

	app := newTestApp(t)
	app.cfg.AlertWebhook = srv.URL
	blocker := filepath.Join(t.TempDir(), "blocker")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	app.cfg.BackupDir = filepath.Join(blocker, "sub")

	_, err := app.runBackup("gocms", time.Now())
	if err == nil || !strings.Contains(err.Error(), "创建备份目录失败") {
		t.Fatalf("webhook 返回 500 不应覆盖备份本身的错误，实际: %v", err)
	}
}

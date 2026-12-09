package cms

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

type s3UploadCapture struct {
	mu     sync.Mutex
	method string
	path   string
	auth   string
	sha    string
	length int64
	body   []byte
}

func (c *s3UploadCapture) handler(status int) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		c.mu.Lock()
		c.method = r.Method
		c.path = r.URL.Path
		c.auth = r.Header.Get("Authorization")
		c.sha = r.Header.Get("X-Amz-Content-Sha256")
		c.length = r.ContentLength
		c.body = body
		c.mu.Unlock()
		w.WriteHeader(status)
		if status == http.StatusOK {
			_, _ = w.Write([]byte("<PutObjectResult/>"))
		} else {
			_, _ = w.Write([]byte("<Error><Code>InternalError</Code></Error>"))
		}
	}
}

func testS3Target(endpoint string) *backupS3Target {
	return &backupS3Target{
		endpoint:  endpoint,
		bucket:    "gocms-backup",
		region:    "auto",
		accessKey: "AKIDTEST",
		secretKey: "SECRETTEST",
		prefix:    "backups",
		pathStyle: true,
	}
}

func TestUploadBackupToS3StreamsSignedPayload(t *testing.T) {
	var cap s3UploadCapture
	srv := httptest.NewServer(cap.handler(http.StatusOK))
	defer srv.Close()

	dir := t.TempDir()
	path := filepath.Join(dir, "gocms-20261209-120000.zip")
	data := bytes.Repeat([]byte("backup-payload-"), 100000) // ~1.5 MB
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}

	if err := uploadBackupToS3(context.Background(), testS3Target(srv.URL), path, "gocms-20261209-120000.zip"); err != nil {
		t.Fatalf("上传失败: %v", err)
	}

	sum := sha256.Sum256(data)
	if cap.sha != hex.EncodeToString(sum[:]) {
		t.Fatalf("x-amz-content-sha256 不是文件哈希: %q", cap.sha)
	}
	if !strings.HasPrefix(cap.auth, "AWS4-HMAC-SHA256 Credential=AKIDTEST/") {
		t.Fatalf("Authorization 头不对: %q", cap.auth)
	}
	if cap.method != http.MethodPut {
		t.Fatalf("method = %s, want PUT", cap.method)
	}
	if cap.path != "/gocms-backup/backups/gocms-20261209-120000.zip" {
		t.Fatalf("path = %q", cap.path)
	}
	if cap.length != int64(len(data)) {
		t.Fatalf("Content-Length = %d, want %d", cap.length, len(data))
	}
	if !bytes.Equal(cap.body, data) {
		t.Fatalf("上传内容与文件不一致: got %d bytes", len(cap.body))
	}
}

func TestRunBackupUploadsToS3AndMarksRemote(t *testing.T) {
	var cap s3UploadCapture
	srv := httptest.NewServer(cap.handler(http.StatusOK))
	defer srv.Close()

	a := newTestApp(t)
	a.cfg.BackupDir = t.TempDir()
	a.cfg.BackupKeep = 2
	a.cfg.BackupVerify = true
	a.cfg.BackupS3Endpoint = srv.URL
	a.cfg.BackupS3Bucket = "gocms-backup"
	a.cfg.BackupS3AccessKey = "AKIDTEST"
	a.cfg.BackupS3SecretKey = "SECRETTEST"
	a.cfg.BackupS3PathStyle = true

	st, err := a.runBackup("gocms", time.Now())
	if err != nil {
		t.Fatalf("备份失败: %v", err)
	}
	if !st.RemoteOK {
		t.Fatalf("RemoteOK 应为 true: %+v", st)
	}
	if st.S3Target != "s3://gocms-backup/backups" {
		t.Fatalf("S3Target = %q", st.S3Target)
	}
	local, err := os.ReadFile(filepath.Join(a.cfg.BackupDir, st.LastFile))
	if err != nil {
		t.Fatalf("本地备丢失: %v", err)
	}
	if !bytes.Equal(cap.body, local) {
		t.Fatalf("上传内容与本地备份不一致: s3=%d local=%d", len(cap.body), len(local))
	}
	if cap.path != "/gocms-backup/backups/"+st.LastFile {
		t.Fatalf("对象路径 = %q", cap.path)
	}
}

func TestRunBackupKeepsLocalArchivesWhenS3Fails(t *testing.T) {
	var cap s3UploadCapture
	srv := httptest.NewServer(cap.handler(http.StatusInternalServerError))
	defer srv.Close()

	a := newTestApp(t)
	a.cfg.BackupDir = t.TempDir()
	a.cfg.BackupKeep = 1
	a.cfg.BackupVerify = false
	a.cfg.BackupS3Endpoint = srv.URL
	a.cfg.BackupS3Bucket = "gocms-backup"
	a.cfg.BackupS3AccessKey = "AKIDTEST"
	a.cfg.BackupS3SecretKey = "SECRETTEST"
	a.cfg.BackupS3PathStyle = true

	for _, name := range []string{"gocms-20200101-000001.zip", "gocms-20200101-000002.zip", "gocms-20200101-000003.zip"} {
		if err := os.WriteFile(filepath.Join(a.cfg.BackupDir, name), []byte("old"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	_, err := a.runBackup("gocms", time.Now())
	if err == nil {
		t.Fatal("S3 返回 500 时备份应报错")
	}
	if !strings.Contains(err.Error(), "对象存储") {
		t.Fatalf("错误信息应提到对象存储: %v", err)
	}
	if !strings.Contains(a.backupState.LastError, "对象存储") {
		t.Fatalf("LastError 未记录: %q", a.backupState.LastError)
	}
	if a.backupState.RemoteOK {
		t.Fatal("上传失败时 RemoteOK 应为 false")
	}
	if !a.backupState.LastSuccess.IsZero() {
		t.Fatal("上传失败时 LastSuccess 应清空，避免后台显示成功的假象")
	}
	// 新备份必须保留，旧备份在异地成功前也不能被裁剪。
	archives := a.listBackupArchives(0)
	if len(archives) != 4 {
		t.Fatalf("备份数量 = %d, want 4（3 旧 + 1 新）", len(archives))
	}
}

func TestRunBackupRejectsIncompleteS3Config(t *testing.T) {
	a := newTestApp(t)
	a.cfg.BackupDir = t.TempDir()
	a.cfg.BackupVerify = false
	a.cfg.BackupS3Endpoint = "https://example.com" // 缺 Bucket / 凭据

	_, err := a.runBackup("gocms", time.Now())
	if err == nil || !strings.Contains(err.Error(), "配置不完整") {
		t.Fatalf("配置不完整时应报错: %v", err)
	}
	if archives := a.listBackupArchives(0); len(archives) != 1 {
		t.Fatalf("本地备份应已生成: %+v", archives)
	}
}

func TestBackupS3TargetDisabledWhenUnset(t *testing.T) {
	a := newTestApp(t)
	target, err := a.backupS3Target()
	if err != nil || target != nil {
		t.Fatalf("未配置时应返回 nil, nil: %v %v", target, err)
	}
}

func TestAdminBackupPageShowsS3Target(t *testing.T) {
	a := newTestApp(t)
	a.cfg.BackupDir = t.TempDir()
	a.cfg.BackupS3Bucket = "gocms-backup"
	a.cfg.BackupS3Prefix = "backups"

	chdirModuleRoot(t)
	if err := a.loadTemplates(); err != nil {
		t.Skipf("模板不可加载，跳过后台页面渲染断言: %v", err)
	}
	gin.SetMode(gin.TestMode)
	a.router = a.buildRouter()

	w := adminGetAs(t, a, "/admin/backup")
	if w.Code != http.StatusOK {
		t.Fatalf("后台备份页状态码 = %d: %s", w.Code, w.Body.String())
	}
	body := w.Body.String()
	for _, want := range []string{"对象存储", "s3://gocms-backup/backups"} {
		if !strings.Contains(body, want) {
			t.Fatalf("页面缺少 %q", want)
		}
	}
}

// signedS3Request 用与生产代码相同的 signV4 发一个请求，供 MinIO 联调测试使用。
func signedS3Request(target *backupS3Target, method, path string, body []byte) (*http.Response, error) {
	req, err := http.NewRequest(method, target.endpoint+path, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(body)
	hash := hex.EncodeToString(sum[:])
	req.Header.Set("X-Amz-Content-Sha256", hash)
	signV4(req, hash, target.accessKey, target.secretKey, target.region, "s3", time.Now(), []string{
		"host", "x-amz-content-sha256", "x-amz-date",
	})
	client := &http.Client{Timeout: 30 * time.Second}
	return client.Do(req)
}

// TestBackupUploadToMinIO 用真实 MinIO 验证 SigV4 与流式上传（MinIO 会校验签名和负载哈希）。
// 未设置 CMS_TEST_MINIO_ENDPOINT 时跳过，不影响日常 go test。
func TestBackupUploadToMinIO(t *testing.T) {
	endpoint := strings.TrimSpace(os.Getenv("CMS_TEST_MINIO_ENDPOINT"))
	if endpoint == "" {
		t.Skip("未设置 CMS_TEST_MINIO_ENDPOINT，跳过 MinIO 上传联调")
	}
	target := &backupS3Target{
		endpoint:  strings.TrimRight(endpoint, "/"),
		bucket:    "gocms-e2e-" + randomHex(4),
		region:    "us-east-1",
		accessKey: envOr("CMS_TEST_MINIO_ACCESS_KEY", "minioadmin"),
		secretKey: envOr("CMS_TEST_MINIO_SECRET_KEY", "minioadmin"),
		prefix:    "backups",
		pathStyle: true,
	}

	resp, err := signedS3Request(target, http.MethodPut, "/"+target.bucket, nil)
	if err != nil {
		t.Fatalf("创建测试桶失败: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		t.Fatalf("创建测试桶返回 %s", resp.Status)
	}
	t.Cleanup(func() {
		if r, err := signedS3Request(target, http.MethodDelete, "/"+target.bucket, nil); err == nil {
			r.Body.Close()
		}
	})

	name := "gocms-e2e-" + randomHex(4) + ".zip"
	data := bytes.Repeat([]byte("minio-e2e-payload-"), 50000) // ~850 KB
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := uploadBackupToS3(context.Background(), target, path, name); err != nil {
		t.Fatalf("上传到 MinIO 失败: %v", err)
	}

	got, err := minioGetObject(target, "/"+target.bucket+"/backups/"+name)
	if err != nil {
		t.Fatalf("读回对象失败: %v", err)
	}
	if !bytes.Equal(got, data) {
		t.Fatalf("MinIO 里的对象与上传内容不一致: %d vs %d 字节", len(got), len(data))
	}
}

func minioGetObject(target *backupS3Target, path string) ([]byte, error) {
	resp, err := signedS3Request(target, http.MethodGet, path, nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GET %s 返回 %s: %s", path, resp.Status, strings.TrimSpace(string(body)))
	}
	return body, nil
}

package cms

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

// AWS SigV4 官方测试套件里的 get-vanilla 用例：
// 只签 host 与 x-amz-date，用来验证签名字符串拼装是否正确。
func TestSignV4MatchesAWSVanillaVector(t *testing.T) {
	req, err := http.NewRequest(http.MethodGet, "https://example.amazonaws.com/", nil)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2015, 8, 30, 12, 36, 0, 0, time.UTC)
	emptyHash := sha256Hex(nil)

	signV4(req, emptyHash, "AKIDEXAMPLE", "wJalrXUtnFEMI/K7MDENG+bPxRfiCYEXAMPLEKEY", "us-east-1", "service", now, []string{"host", "x-amz-date"})

	auth := req.Header.Get("Authorization")
	const wantSignature = "5fa00fa31553b73ebf1942676e86291e8372ff2a2260956d9b8aae1d763fbf31"
	if !strings.HasSuffix(auth, "Signature="+wantSignature) {
		t.Fatalf("签名不匹配\n got: %s\nwant signature: %s", auth, wantSignature)
	}
	if !strings.Contains(auth, "SignedHeaders=host;x-amz-date") {
		t.Fatalf("SignedHeaders 不正确: %s", auth)
	}
}

// 七牛「管理凭证」文档中的示例，期望 encodedSign 为 1uLvuZM6l6oCzZFqkJ6oI4oFMVQ=。
func TestQiniuManageTokenMatchesDocVector(t *testing.T) {
	token := qiniuManageToken(
		"MY_ACCESS_KEY",
		"MY_SECRET_KEY",
		http.MethodPost,
		"/move/bmV3ZG9jczpmaW5kX21hbi50eHQ=/bmV3ZG9jczpmaW5kLm1hbi50eHQ=",
		"rs.qiniu.com",
		nil,
		"",
	)
	const want = "MY_ACCESS_KEY:1uLvuZM6l6oCzZFqkJ6oI4oFMVQ="
	if token != want {
		t.Fatalf("管理凭证不匹配\n got: %s\nwant: %s", token, want)
	}
}

func TestQiniuUploadTokenShape(t *testing.T) {
	token := qiniuUploadToken("AK", "SK", "bucket", "2026/01/abc.webp", time.Unix(1451491200, 0))
	parts := strings.Split(token, ":")
	if len(parts) != 3 {
		t.Fatalf("上传凭证应为 AK:sign:policy 三段，实际 %d 段: %s", len(parts), token)
	}
	if parts[0] != "AK" || parts[1] == "" || parts[2] == "" {
		t.Fatalf("上传凭证内容不正确: %s", token)
	}
}

func TestObjectKeyAndLocalStorage(t *testing.T) {
	key := objectKey(".webp")
	if !strings.HasSuffix(key, ".webp") {
		t.Fatalf("对象名应保留扩展名: %s", key)
	}
	if !strings.Contains(key, "/") {
		t.Fatalf("对象名应带日期前缀: %s", key)
	}

	dir := t.TempDir()
	store := &localStorage{dir: dir}
	fileURL, err := store.Put(nil, key, []byte("hello"), "image/webp")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(fileURL, "/uploads/") {
		t.Fatalf("本地存储 URL 不正确: %s", fileURL)
	}
	if err := store.Delete(nil, key); err != nil {
		t.Fatal(err)
	}
	if err := store.Delete(nil, key); err != nil {
		t.Fatalf("重复删除应返回 nil: %v", err)
	}
}

func TestStorageConfigValidation(t *testing.T) {
	if _, err := buildStorage(storageConfig{Driver: "s3"}, "dir"); err == nil {
		t.Fatal("S3 缺少字段时应当报错")
	}
	store, err := buildStorage(storageConfig{Driver: "s3", Endpoint: "https://acc.r2.cloudflarestorage.com", Bucket: "b", AccessKey: "a", SecretKey: "s"}, "dir")
	if err != nil {
		t.Fatal(err)
	}
	want := "https://b.acc.r2.cloudflarestorage.com/2026/01/x.webp"
	if got := store.URL("2026/01/x.webp"); got != want {
		t.Fatalf("virtual-host URL 不正确\n got: %s\nwant: %s", got, want)
	}

	pathStore, err := buildStorage(storageConfig{Driver: "s3", Endpoint: "localhost:9000", Bucket: "b", AccessKey: "a", SecretKey: "s", PathStyle: true}, "dir")
	if err != nil {
		t.Fatal(err)
	}
	wantPath := "https://localhost:9000/b/2026/01/x.webp"
	if got := pathStore.URL("2026/01/x.webp"); got != wantPath {
		t.Fatalf("path-style URL 不正确\n got: %s\nwant: %s", got, wantPath)
	}
}

func TestEscapeObjectKey(t *testing.T) {
	got := escapeObjectKey("2026/01/a b.webp")
	u, err := url.PathUnescape(got)
	if err != nil {
		t.Fatal(err)
	}
	if u != "2026/01/a b.webp" {
		t.Fatalf("转义后无法还原: %s -> %s", got, u)
	}
	if strings.Contains(got, "%2F") {
		t.Fatalf("斜杠不应被转义: %s", got)
	}
}

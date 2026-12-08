package cms

// 对象存储抽象层。
//
// 支持四类驱动：
//   - local  本地磁盘（默认，文件落在 data/uploads）
//   - s3     S3 协议（Cloudflare R2、腾讯云 COS、MinIO、AWS S3、Backblaze B2）
//   - oss    阿里云对象存储 OSS（原生 V1 签名）
//   - qiniu  七牛云 Kodo（原生上传凭证）
//
// 所有请求都手写签名，不引入云厂商 SDK，保持项目「零 CGO、少依赖」的约束。

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Storage 是存储驱动的公共接口。
type Storage interface {
	// Name 返回驱动标识（local/s3/oss/qiniu），会记录到 Media.Storage。
	Name() string
	// Put 保存对象，返回可公开访问的 URL。
	Put(ctx context.Context, key string, data []byte, contentType string) (string, error)
	// Delete 删除对象；对象本就不存在时返回 nil。
	Delete(ctx context.Context, key string) error
	// URL 返回对象的公开访问地址。
	URL(key string) string
}

// storageConfig 是驱动配置，全部来自 settings 表。
type storageConfig struct {
	Driver     string
	Endpoint   string
	Region     string
	Bucket     string
	AccessKey  string
	SecretKey  string
	PublicBase string
	PathStyle  bool
}

// storageDrivers 供设置页下拉使用。
var storageDrivers = []struct{ Value, Label string }{
	{"local", "本地磁盘"},
	{"s3", "S3 协议（Cloudflare R2 / 腾讯 COS / MinIO / AWS）"},
	{"oss", "阿里云 OSS"},
	{"qiniu", "七牛云 Kodo"},
}

func storageConfigFromSettings(m map[string]string) storageConfig {
	return storageConfig{
		Driver:     strings.TrimSpace(m["storage_driver"]),
		Endpoint:   strings.TrimSpace(m["storage_endpoint"]),
		Region:     strings.TrimSpace(m["storage_region"]),
		Bucket:     strings.TrimSpace(m["storage_bucket"]),
		AccessKey:  strings.TrimSpace(m["storage_access_key"]),
		SecretKey:  strings.TrimSpace(m["storage_secret_key"]),
		PublicBase: strings.TrimRight(strings.TrimSpace(m["storage_public_base"]), "/"),
		PathStyle:  m["storage_path_style"] == "1",
	}
}

var storageHTTPClient = &http.Client{Timeout: 30 * time.Second}

// newStorage 按当前设置创建驱动；配置不完整时返回错误。
func (a *App) newStorage() (Storage, error) {
	return buildStorage(storageConfigFromSettings(a.settingsMap()), a.cfg.UploadDir)
}

func buildStorage(cfg storageConfig, localDir string) (Storage, error) {
	switch cfg.Driver {
	case "", "local":
		return &localStorage{dir: localDir}, nil
	case "s3":
		if cfg.Endpoint == "" || cfg.Bucket == "" || cfg.AccessKey == "" || cfg.SecretKey == "" {
			return nil, fmt.Errorf("S3 协议需要填写 Endpoint、Bucket、AccessKey、SecretKey")
		}
		if cfg.Region == "" {
			cfg.Region = "auto"
		}
		return &s3Storage{cfg: cfg}, nil
	case "oss":
		if cfg.Endpoint == "" || cfg.Bucket == "" || cfg.AccessKey == "" || cfg.SecretKey == "" {
			return nil, fmt.Errorf("阿里云 OSS 需要填写 Endpoint、Bucket、AccessKey、SecretKey")
		}
		return &ossStorage{cfg: cfg}, nil
	case "qiniu":
		if cfg.Bucket == "" || cfg.AccessKey == "" || cfg.SecretKey == "" || cfg.PublicBase == "" {
			return nil, fmt.Errorf("七牛云需要填写 Bucket、AccessKey、SecretKey 和公开访问域名")
		}
		return &qiniuStorage{cfg: cfg}, nil
	}
	return nil, fmt.Errorf("未知的存储驱动: %s", cfg.Driver)
}

// objectKey 生成对象名：年/月/随机串+扩展名，天然分散且不暴露原文件名。
func objectKey(ext string) string {
	return time.Now().Format("2006/01") + "/" + randomHex(8) + ext
}

func escapeObjectKey(key string) string {
	parts := strings.Split(key, "/")
	for i, p := range parts {
		parts[i] = url.PathEscape(p)
	}
	return strings.Join(parts, "/")
}

func normalizeEndpoint(raw string) (string, error) {
	raw = strings.TrimRight(strings.TrimSpace(raw), "/")
	if raw == "" {
		return "", fmt.Errorf("Endpoint 不能为空")
	}
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return "", fmt.Errorf("Endpoint 格式不正确: %s", raw)
	}
	return u.Scheme + "://" + u.Host, nil
}

// ---------------------------------------------------------------- 本地磁盘

type localStorage struct {
	dir string
}

func (s *localStorage) Name() string { return "local" }

func (s *localStorage) URL(key string) string { return "/uploads/" + escapeObjectKey(key) }

func (s *localStorage) Put(_ context.Context, key string, data []byte, _ string) (string, error) {
	target := filepath.Join(s.dir, filepath.FromSlash(key))
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return "", fmt.Errorf("创建目录失败: %w", err)
	}
	if err := os.WriteFile(target, data, 0o644); err != nil {
		return "", fmt.Errorf("写入文件失败: %w", err)
	}
	return s.URL(key), nil
}

func (s *localStorage) Delete(_ context.Context, key string) error {
	err := os.Remove(filepath.Join(s.dir, filepath.FromSlash(key)))
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// ---------------------------------------------------------------- S3 协议

type s3Storage struct {
	cfg storageConfig
}

func (s *s3Storage) Name() string { return "s3" }

func (s *s3Storage) URL(key string) string {
	escaped := escapeObjectKey(key)
	if s.cfg.PublicBase != "" {
		return s.cfg.PublicBase + "/" + escaped
	}
	base, err := normalizeEndpoint(s.cfg.Endpoint)
	if err != nil {
		return ""
	}
	u, err := url.Parse(base)
	if err != nil {
		return ""
	}
	if s.cfg.PathStyle {
		return base + "/" + s.cfg.Bucket + "/" + escaped
	}
	return u.Scheme + "://" + s.cfg.Bucket + "." + u.Host + "/" + escaped
}

func (s *s3Storage) requestURL(key string) (string, error) {
	base, err := normalizeEndpoint(s.cfg.Endpoint)
	if err != nil {
		return "", err
	}
	u, err := url.Parse(base)
	if err != nil {
		return "", err
	}
	escaped := escapeObjectKey(key)
	if s.cfg.PathStyle {
		return base + "/" + s.cfg.Bucket + "/" + escaped, nil
	}
	return u.Scheme + "://" + s.cfg.Bucket + "." + u.Host + "/" + escaped, nil
}

func (s *s3Storage) do(ctx context.Context, method, key string, body []byte, contentType string) (*http.Response, error) {
	raw, err := s.requestURL(key)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, method, raw, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(body)
	payloadHash := hex.EncodeToString(sum[:])
	req.Header.Set("X-Amz-Content-Sha256", payloadHash)
	headers := []string{"host", "x-amz-content-sha256", "x-amz-date"}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
		headers = append(headers, "content-type")
	}
	signV4(req, payloadHash, s.cfg.AccessKey, s.cfg.SecretKey, s.cfg.Region, "s3", time.Now().UTC(), headers)

	resp, err := storageHTTPClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("请求 %s 失败: %w", s.cfg.Endpoint, err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		defer resp.Body.Close()
		snippet, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		return nil, fmt.Errorf("S3 返回 %s: %s", resp.Status, strings.TrimSpace(string(snippet)))
	}
	return resp, nil
}

func (s *s3Storage) Put(ctx context.Context, key string, data []byte, contentType string) (string, error) {
	resp, err := s.do(ctx, http.MethodPut, key, data, contentType)
	if err != nil {
		return "", err
	}
	resp.Body.Close()
	return s.URL(key), nil
}

func (s *s3Storage) Delete(ctx context.Context, key string) error {
	resp, err := s.do(ctx, http.MethodDelete, key, nil, "")
	if err != nil {
		return err
	}
	resp.Body.Close()
	return nil
}

// signV4 为请求计算 AWS Signature V4。
// signedHeaders 需按字典序传入（内部也会再排序），其中 host 从 req.URL 取。
func signV4(req *http.Request, payloadHash, accessKey, secretKey, region, service string, now time.Time, signedHeaders []string) {
	now = now.UTC()
	amzDate := now.Format("20060102T150405Z")
	day := now.Format("20060102")
	req.Header.Set("X-Amz-Date", amzDate)

	headers := append([]string(nil), signedHeaders...)
	sort.Strings(headers)

	var canonicalHeaders strings.Builder
	for _, h := range headers {
		value := ""
		if h == "host" {
			value = req.URL.Host
			if req.Host != "" {
				value = req.Host
			}
		} else {
			value = strings.TrimSpace(req.Header.Get(h))
		}
		canonicalHeaders.WriteString(h)
		canonicalHeaders.WriteString(":")
		canonicalHeaders.WriteString(value)
		canonicalHeaders.WriteString("\n")
	}
	signedHeadersValue := strings.Join(headers, ";")

	canonicalRequest := strings.Join([]string{
		req.Method,
		req.URL.EscapedPath(),
		req.URL.RawQuery,
		canonicalHeaders.String(),
		signedHeadersValue,
		payloadHash,
	}, "\n")

	scope := day + "/" + region + "/" + service + "/aws4_request"
	stringToSign := strings.Join([]string{
		"AWS4-HMAC-SHA256",
		amzDate,
		scope,
		sha256Hex([]byte(canonicalRequest)),
	}, "\n")

	key := hmacSHA256([]byte("AWS4"+secretKey), []byte(day))
	key = hmacSHA256(key, []byte(region))
	key = hmacSHA256(key, []byte(service))
	key = hmacSHA256(key, []byte("aws4_request"))
	signature := hex.EncodeToString(hmacSHA256(key, []byte(stringToSign)))

	req.Header.Set("Authorization", fmt.Sprintf(
		"AWS4-HMAC-SHA256 Credential=%s/%s, SignedHeaders=%s, Signature=%s",
		accessKey, scope, signedHeadersValue, signature,
	))
}

// ---------------------------------------------------------------- 阿里云 OSS

type ossStorage struct {
	cfg storageConfig
}

func (s *ossStorage) Name() string { return "oss" }

func (s *ossStorage) URL(key string) string {
	escaped := escapeObjectKey(key)
	if s.cfg.PublicBase != "" {
		return s.cfg.PublicBase + "/" + escaped
	}
	return "https://" + s.cfg.Bucket + "." + strings.TrimPrefix(s.cfg.Endpoint, "https://") + "/" + escaped
}

func (s *ossStorage) requestURL(key string) (string, error) {
	base, err := normalizeEndpoint(s.cfg.Endpoint)
	if err != nil {
		return "", err
	}
	u, err := url.Parse(base)
	if err != nil {
		return "", err
	}
	return u.Scheme + "://" + s.cfg.Bucket + "." + u.Host + "/" + escapeObjectKey(key), nil
}

// do 使用 OSS 的 V1 签名（HMAC-SHA1 + Base64）。
func (s *ossStorage) do(ctx context.Context, method, key string, body []byte, contentType string) (*http.Response, error) {
	raw, err := s.requestURL(key)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, method, raw, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	date := time.Now().UTC().Format(http.TimeFormat)
	req.Header.Set("Date", date)
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}

	var sb strings.Builder
	sb.WriteString(method)
	sb.WriteString("\n")
	sb.WriteString("\n") // Content-MD5 留空
	sb.WriteString(contentType)
	sb.WriteString("\n")
	sb.WriteString(date)
	sb.WriteString("\n")
	sb.WriteString("/")
	sb.WriteString(s.cfg.Bucket)
	sb.WriteString("/")
	sb.WriteString(key)
	signature := base64.StdEncoding.EncodeToString(
		hmacSHA1([]byte(s.cfg.SecretKey), []byte(sb.String())),
	)
	req.Header.Set("Authorization", "OSS "+s.cfg.AccessKey+":"+signature)

	resp, err := storageHTTPClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("请求 %s 失败: %w", s.cfg.Endpoint, err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		defer resp.Body.Close()
		snippet, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		return nil, fmt.Errorf("OSS 返回 %s: %s", resp.Status, strings.TrimSpace(string(snippet)))
	}
	return resp, nil
}

func (s *ossStorage) Put(ctx context.Context, key string, data []byte, contentType string) (string, error) {
	resp, err := s.do(ctx, http.MethodPut, key, data, contentType)
	if err != nil {
		return "", err
	}
	resp.Body.Close()
	return s.URL(key), nil
}

func (s *ossStorage) Delete(ctx context.Context, key string) error {
	resp, err := s.do(ctx, http.MethodDelete, key, nil, "")
	if err != nil {
		return err
	}
	resp.Body.Close()
	return nil
}

// ---------------------------------------------------------------- 七牛云 Kodo

type qiniuStorage struct {
	cfg storageConfig
}

func (s *qiniuStorage) Name() string { return "qiniu" }

func (s *qiniuStorage) URL(key string) string {
	if s.cfg.PublicBase == "" {
		return ""
	}
	return s.cfg.PublicBase + "/" + escapeObjectKey(key)
}

func (s *qiniuStorage) uploadHost() string {
	if s.cfg.Endpoint != "" {
		return s.cfg.Endpoint
	}
	return "upload.qiniup.com"
}

func (s *qiniuStorage) Put(ctx context.Context, key string, data []byte, contentType string) (string, error) {
	token := qiniuUploadToken(s.cfg.AccessKey, s.cfg.SecretKey, s.cfg.Bucket, key, time.Now().Add(time.Hour))

	var buf bytes.Buffer
	writer := multipart.NewWriter(&buf)
	_ = writer.WriteField("token", token)
	_ = writer.WriteField("key", key)
	part, err := writer.CreateFormFile("file", path.Base(key))
	if err != nil {
		return "", err
	}
	if _, err := part.Write(data); err != nil {
		return "", err
	}
	if err := writer.Close(); err != nil {
		return "", err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://"+s.uploadHost()+"/", &buf)
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", writer.FormDataContentType())
	resp, err := storageHTTPClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("上传到七牛失败: %w", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("七牛返回 %s: %s", resp.Status, strings.TrimSpace(string(body)))
	}
	var result struct {
		Key string `json:"key"`
	}
	if err := json.Unmarshal(body, &result); err != nil {
		return "", fmt.Errorf("七牛返回格式无法解析: %s", truncateRunes(string(body), 160))
	}
	return s.URL(key), nil
}

func (s *qiniuStorage) Delete(ctx context.Context, key string) error {
	encoded := base64.URLEncoding.EncodeToString([]byte(s.cfg.Bucket + ":" + key))
	reqPath := "/delete/" + encoded
	token := qiniuManageToken(s.cfg.AccessKey, s.cfg.SecretKey, http.MethodPost, reqPath, "rs.qiniu.com", nil, "")

	// 七牛历史上两种 Authorization 前缀都出现过，401 时换另一种重试。
	for _, prefix := range []string{"QBox ", "Qiniu "} {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://rs.qiniu.com"+reqPath, nil)
		if err != nil {
			return err
		}
		req.Header.Set("Authorization", prefix+token)
		resp, err := storageHTTPClient.Do(req)
		if err != nil {
			return fmt.Errorf("删除七牛对象失败: %w", err)
		}
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		resp.Body.Close()
		if resp.StatusCode == http.StatusUnauthorized {
			continue
		}
		if resp.StatusCode != http.StatusOK {
			return fmt.Errorf("七牛返回 %s: %s", resp.Status, strings.TrimSpace(string(body)))
		}
		return nil
	}
	return fmt.Errorf("七牛鉴权失败，请检查 AccessKey/SecretKey")
}

// qiniuUploadToken 生成上传凭证（见七牛文档「上传凭证」）。
func qiniuUploadToken(accessKey, secretKey, bucket, key string, deadline time.Time) string {
	policy, _ := json.Marshal(struct {
		Scope    string `json:"scope"`
		Deadline int64  `json:"deadline"`
	}{
		Scope:    bucket + ":" + key,
		Deadline: deadline.Unix(),
	})
	encodedPolicy := base64.URLEncoding.EncodeToString(policy)
	sign := base64.URLEncoding.EncodeToString(hmacSHA1([]byte(secretKey), []byte(encodedPolicy)))
	return accessKey + ":" + sign + ":" + encodedPolicy
}

// qiniuManageToken 生成管理凭证（见七牛文档「管理凭证」）。
func qiniuManageToken(accessKey, secretKey, method, reqPath, host string, body []byte, contentType string) string {
	var sb strings.Builder
	sb.WriteString(method)
	sb.WriteString(" ")
	sb.WriteString(reqPath)
	sb.WriteString("\nHost: ")
	sb.WriteString(host)
	if contentType != "" {
		sb.WriteString("\nContent-Type: ")
		sb.WriteString(contentType)
	}
	sb.WriteString("\n\n")
	if len(body) > 0 && contentType != "" && contentType != "application/octet-stream" {
		sb.Write(body)
	}
	sign := base64.URLEncoding.EncodeToString(hmacSHA1([]byte(secretKey), []byte(sb.String())))
	return accessKey + ":" + sign
}

// ---------------------------------------------------------------- 小工具

func hmacSHA1(key, data []byte) []byte {
	mac := hmac.New(sha1.New, key)
	mac.Write(data)
	return mac.Sum(nil)
}

func hmacSHA256(key, data []byte) []byte {
	mac := hmac.New(sha256.New, key)
	mac.Write(data)
	return mac.Sum(nil)
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// testStorage 往存储里写入再删除一个探针对象，用来验证配置。
func testStorage(ctx context.Context, st Storage) error {
	key := "_connectivity/" + randomHex(6) + ".txt"
	if _, err := st.Put(ctx, key, []byte("ok "+time.Now().Format(time.RFC3339)), "text/plain"); err != nil {
		return err
	}
	return st.Delete(ctx, key)
}

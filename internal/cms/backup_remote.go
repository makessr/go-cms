package cms

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

// backupS3Target 是一次备份上传的目标配置；nil 表示未启用。
type backupS3Target struct {
	endpoint  string // 已规范化：scheme://host
	bucket    string
	region    string
	accessKey string
	secretKey string
	prefix    string
	pathStyle bool
}

const backupS3UploadTimeout = 15 * time.Minute

// backupS3Target 读取环境变量拼上传目标。未配置返回 (nil, nil)；
// 只配了一半返回错误，避免静默跳过异地备份。
func (a *App) backupS3Target() (*backupS3Target, error) {
	cfg := a.cfg
	if cfg.BackupS3Endpoint == "" && cfg.BackupS3Bucket == "" {
		return nil, nil
	}
	if cfg.BackupS3Endpoint == "" || cfg.BackupS3Bucket == "" || cfg.BackupS3AccessKey == "" || cfg.BackupS3SecretKey == "" {
		return nil, errors.New("对象存储备份配置不完整：需要 CMS_BACKUP_S3_ENDPOINT / BUCKET / ACCESS_KEY / SECRET_KEY")
	}
	endpoint, err := normalizeEndpoint(cfg.BackupS3Endpoint)
	if err != nil {
		return nil, fmt.Errorf("对象存储 Endpoint 无效: %w", err)
	}
	region := strings.TrimSpace(cfg.BackupS3Region)
	if region == "" {
		region = "auto"
	}
	prefix := strings.Trim(strings.TrimSpace(cfg.BackupS3Prefix), "/")
	if prefix == "" {
		prefix = "backups"
	}
	return &backupS3Target{
		endpoint:  endpoint,
		bucket:    cfg.BackupS3Bucket,
		region:    region,
		accessKey: cfg.BackupS3AccessKey,
		secretKey: cfg.BackupS3SecretKey,
		prefix:    prefix,
		pathStyle: cfg.BackupS3PathStyle,
	}, nil
}

// describe 返回可写进后台页面的目标描述，不含任何凭据。
func (t *backupS3Target) describe() string {
	return "s3://" + t.bucket + "/" + t.prefix
}

// backupS3Label 只根据配置拼出展示用目标（不校验凭据），供后台页面显示。
func backupS3Label(cfg Config) string {
	bucket := strings.TrimSpace(cfg.BackupS3Bucket)
	if bucket == "" {
		return ""
	}
	prefix := strings.Trim(strings.TrimSpace(cfg.BackupS3Prefix), "/")
	if prefix == "" {
		prefix = "backups"
	}
	return "s3://" + bucket + "/" + prefix
}

func (t *backupS3Target) objectKey(name string) string {
	return t.prefix + "/" + name
}

func (t *backupS3Target) objectURL(name string) (string, error) {
	u, err := url.Parse(t.endpoint)
	if err != nil {
		return "", err
	}
	key := escapeObjectKey(t.objectKey(name))
	if t.pathStyle {
		return t.endpoint + "/" + t.bucket + "/" + key, nil
	}
	return u.Scheme + "://" + t.bucket + "." + u.Host + "/" + key, nil
}

// uploadBackupToS3 把备份文件流式上传到私有桶。
// 分两遍读文件：第一遍算 SHA256 供 SigV4 使用，第二遍交给 http 客户端流式发送，
// 全程不会把备份包整体读进内存。
func uploadBackupToS3(ctx context.Context, target *backupS3Target, path, name string) error {
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("读取备份文件信息失败: %w", err)
	}
	if info.IsDir() {
		return fmt.Errorf("备份路径是目录: %s", path)
	}

	hash, err := fileSHA256(path)
	if err != nil {
		return err
	}

	f, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("打开备份文件失败: %w", err)
	}
	defer f.Close()

	raw, err := target.objectURL(name)
	if err != nil {
		return fmt.Errorf("拼接对象地址失败: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, raw, io.NewSectionReader(f, 0, info.Size()))
	if err != nil {
		return fmt.Errorf("构造上传请求失败: %w", err)
	}
	req.ContentLength = info.Size()
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("X-Amz-Content-Sha256", hash)
	signV4(req, hash, target.accessKey, target.secretKey, target.region, "s3", time.Now(), []string{
		"host", "x-amz-content-sha256", "x-amz-date", "content-type",
	})

	client := &http.Client{Timeout: backupS3UploadTimeout}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("上传到 %s 失败: %w", target.endpoint, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		snippet, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		return fmt.Errorf("对象存储返回 %s: %s", resp.Status, strings.TrimSpace(string(snippet)))
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
	return nil
}

func fileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", fmt.Errorf("打开备份文件失败: %w", err)
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", fmt.Errorf("计算备份文件哈希失败: %w", err)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

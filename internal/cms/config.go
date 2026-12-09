package cms

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Config 保存站点运行所需的全部配置，全部可通过环境变量覆盖。
type Config struct {
	Addr      string // 监听地址，如 :8080
	DataDir   string // 数据目录（数据库、上传文件）
	UploadDir string
	DBPath    string
	Driver    string // sqlite / mysql / postgres
	DSN       string // 数据库连接串
	Debug     bool
	SeedUser  string // 首次启动时创建的管理员账号
	SeedPass  string
	SeedEmail string
	SeedDemo  int    // >0 时补齐对应数量的 Markdown 教程示例文章
	BaseURL   string // 可选，用于生成绝对地址

	// 自动备份：本地目录 + 可选的异地目录（挂载的网络盘、同步盘都行）
	// + 可选的 S3 协议对象存储。
	BackupDir       string
	BackupRemoteDir string
	// 备份上传私有对象存储（S3 协议：R2 / COS / MinIO / AWS）。
	// Endpoint、Bucket、AccessKey、SecretKey 全齐才启用；Prefix 默认 backups。
	BackupS3Endpoint  string
	BackupS3Bucket    string
	BackupS3Region    string
	BackupS3AccessKey string
	BackupS3SecretKey string
	BackupS3Prefix    string
	BackupS3PathStyle bool
	BackupInterval    time.Duration // 0 表示关闭定时备份
	BackupKeep        int
	BackupVerify      bool // 备份完成后自动校验压缩包
	// 非空时新备份用 AES-256-GCM 加密成 .enc；原样作为口令，不做 trim。
	BackupPassphrase string
	// 非空时备份失败会向该地址 POST JSON 告警。
	AlertWebhook string
}

// runtimeConfig 是安装向导写入 data/config.json 的内容。
type runtimeConfig struct {
	Driver string `json:"driver"`
	DSN    string `json:"dsn"`
}

// LoadConfig 读取环境变量与 data/config.json；两者都没有数据库信息时
// 驱动留空，由安装向导接管（已有 SQLite 文件的老站点会自动沿用）。
func LoadConfig() Config {
	dataDir := envOr("CMS_DATA_DIR", "data")
	cfg := Config{
		Addr:      envOr("CMS_ADDR", ":8080"),
		DataDir:   dataDir,
		UploadDir: filepath.Join(dataDir, "uploads"),
		DBPath:    filepath.ToSlash(filepath.Join(dataDir, "cms.db")),
		Debug:     os.Getenv("CMS_DEBUG") == "1",
		SeedUser:  envOr("CMS_ADMIN_USER", "admin"),
		SeedPass:  envOr("CMS_ADMIN_PASS", "admin123"),
		SeedEmail: envOr("CMS_ADMIN_EMAIL", "admin@example.com"),
		BaseURL:   os.Getenv("CMS_BASE_URL"),
	}
	// 自动备份默认开启：每 24 小时一份，本地保留 7 份。
	cfg.BackupDir = envOr("CMS_BACKUP_DIR", filepath.Join(dataDir, "backups"))
	cfg.BackupRemoteDir = os.Getenv("CMS_BACKUP_REMOTE_DIR")
	cfg.BackupInterval = 24 * time.Hour
	cfg.BackupKeep = 7
	cfg.BackupVerify = os.Getenv("CMS_BACKUP_VERIFY") != "0" && os.Getenv("CMS_BACKUP_VERIFY") != "false"
	cfg.BackupPassphrase = os.Getenv("CMS_BACKUP_PASSPHRASE")
	cfg.AlertWebhook = strings.TrimSpace(os.Getenv("CMS_ALERT_WEBHOOK"))
	cfg.BackupS3Endpoint = strings.TrimSpace(os.Getenv("CMS_BACKUP_S3_ENDPOINT"))
	cfg.BackupS3Bucket = strings.TrimSpace(os.Getenv("CMS_BACKUP_S3_BUCKET"))
	cfg.BackupS3Region = envOr("CMS_BACKUP_S3_REGION", "auto")
	cfg.BackupS3AccessKey = strings.TrimSpace(os.Getenv("CMS_BACKUP_S3_ACCESS_KEY"))
	cfg.BackupS3SecretKey = strings.TrimSpace(os.Getenv("CMS_BACKUP_S3_SECRET_KEY"))
	cfg.BackupS3Prefix = strings.Trim(strings.TrimSpace(envOr("CMS_BACKUP_S3_PREFIX", "backups")), "/")
	cfg.BackupS3PathStyle = os.Getenv("CMS_BACKUP_S3_PATH_STYLE") == "1" || strings.EqualFold(os.Getenv("CMS_BACKUP_S3_PATH_STYLE"), "true")
	if v := os.Getenv("CMS_BACKUP_INTERVAL"); v != "" {
		if d, err := time.ParseDuration(v); err == nil && d >= 0 {
			cfg.BackupInterval = d
		}
	}
	if v := os.Getenv("CMS_BACKUP_KEEP"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 1 && n <= 365 {
			cfg.BackupKeep = n
		}
	}
	if v := os.Getenv("CMS_SEED_DEMO"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			if n > 2000 {
				n = 2000
			}
			cfg.SeedDemo = n
		}
	}

	if raw, err := os.ReadFile(filepath.Join(dataDir, "config.json")); err == nil {
		var rc runtimeConfig
		if json.Unmarshal(raw, &rc) == nil && rc.Driver != "" {
			cfg.Driver = rc.Driver
			cfg.DSN = rc.DSN
		}
	}
	if v := os.Getenv("CMS_DB_DRIVER"); v != "" {
		cfg.Driver = v
	}
	if v := os.Getenv("CMS_DB_DSN"); v != "" {
		cfg.DSN = v
	}
	// 老站点没有 config.json，但已经有 SQLite 文件：沿用即可，不弹安装向导。
	if cfg.Driver == "" {
		if _, err := os.Stat(cfg.DBPath); err == nil {
			cfg.Driver = DriverSQLite
			cfg.DSN = cfg.DBPath
		}
	}
	return cfg
}

// saveRuntimeConfig 把数据库配置写到 data/config.json（仅所有者可读写）。
func saveRuntimeConfig(dataDir, driver, dsn string) error {
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(runtimeConfig{Driver: driver, DSN: dsn}, "", "  ")
	if err != nil {
		return err
	}
	path := filepath.Join(dataDir, "config.json")
	if err := os.WriteFile(path, append(raw, '\n'), 0o600); err != nil {
		return err
	}
	return nil
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

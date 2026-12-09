package cms

import (
	"archive/zip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
)

// 备份文件的固定内容：一个 SQLite 快照、可选的上传目录和站点配置。
const (
	backupManifestName = "manifest.json"
	backupDBName       = "cms.db"
	backupConfigName   = "config.json"
	backupUploadsDir   = "uploads/"
	maxRestoreBytes    = 1 << 30 // 1 GiB，足够覆盖个人站的附件
)

type backupManifest struct {
	App       string    `json:"app"`
	Version   string    `json:"version"`
	CreatedAt time.Time `json:"created_at"`
	Driver    string    `json:"driver"`
	SiteTitle string    `json:"site_title"`
	Format    string    `json:"format,omitempty"` // sqlite 或 sql；旧备份没有这个字段时按 SQLite 处理
}

type backupStats struct {
	Driver      string
	SQLite      bool
	Restore     bool
	DBLabel     string
	DBPath      string
	DBSize      int64
	UploadCount int
	UploadSize  int64
}

// backupSupported 三种驱动都支持在线备份：SQLite 打包数据库文件，
// MySQL/PostgreSQL 生成 dump.sql。
func (a *App) backupSupported() bool {
	switch a.cfg.Driver {
	case "", DriverSQLite, DriverMySQL, DriverPostgres:
		return true
	}
	return false
}

// databaseLabel 展示数据源位置，但不把连接串里的密码带到页面上。
func (a *App) databaseLabel() string {
	dsn := a.cfg.DSN
	switch a.cfg.Driver {
	case DriverMySQL:
		// user:pass@tcp(host:port)/dbname?params
		if at := strings.Index(dsn, "@tcp("); at >= 0 {
			rest := dsn[at+len("@tcp("):]
			if end := strings.Index(rest, ")/"); end >= 0 {
				host := rest[:end]
				db := rest[end+2:]
				if q := strings.IndexByte(db, '?'); q >= 0 {
					db = db[:q]
				}
				return host + "/" + db
			}
		}
	case DriverPostgres:
		fields := map[string]string{}
		for _, part := range strings.Fields(dsn) {
			kv := strings.SplitN(part, "=", 2)
			if len(kv) == 2 {
				fields[kv[0]] = kv[1]
			}
		}
		host, db := fields["host"], fields["dbname"]
		if host != "" || db != "" {
			if host == "" {
				host = "localhost"
			}
			return host + "/" + db
		}
	}
	return "外部数据库（连接串已隐藏）"
}

func (a *App) sqliteDBPath() string {
	if a.cfg.DBPath != "" {
		return a.cfg.DBPath
	}
	dsn := a.cfg.DSN
	if i := strings.IndexByte(dsn, '?'); i >= 0 {
		dsn = dsn[:i]
	}
	return dsn
}

// backupStats 统计数据库与附件的体积，用于后台展示。
func (a *App) backupStats() backupStats {
	stats := backupStats{Driver: a.cfg.Driver, SQLite: a.cfg.Driver == "" || a.cfg.Driver == DriverSQLite, Restore: true}
	if stats.Driver == "" {
		stats.Driver = DriverSQLite
	}
	if stats.SQLite {
		stats.DBPath = a.sqliteDBPath()
		if info, err := os.Stat(stats.DBPath); err == nil {
			stats.DBSize = info.Size()
		}
	} else {
		stats.DBLabel = a.databaseLabel()
	}
	_ = filepath.WalkDir(a.cfg.UploadDir, func(_ string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if info, err := d.Info(); err == nil {
			stats.UploadCount++
			stats.UploadSize += info.Size()
		}
		return nil
	})
	return stats
}

// buildBackupZip 生成备份文件，返回 manifest 与最终文件路径。
// 配置了 CMS_BACKUP_PASSPHRASE 时，先在同一目录写临时 zip，再加密成
// dest（调用方应传 .enc 路径）并删除明文 zip。
func (a *App) buildBackupZip(dest string) (backupManifest, string, error) {
	if !a.backupEncryptionEnabled() {
		manifest, err := a.buildBackupZipPlain(dest)
		return manifest, dest, err
	}
	plainPath := dest + ".zip.tmp"
	defer os.Remove(plainPath)
	manifest, err := a.buildBackupZipPlain(plainPath)
	if err != nil {
		return manifest, "", err
	}
	if err := encryptBackupFile(plainPath, dest, a.cfg.BackupPassphrase); err != nil {
		return manifest, "", err
	}
	return manifest, dest, nil
}

// buildBackupZipPlain 生成明文 zip 备份包（旧行为）。
func (a *App) buildBackupZipPlain(dest string) (backupManifest, error) {
	manifest := backupManifest{
		App:       "gocms",
		Version:   "1",
		CreatedAt: time.Now(),
		Driver:    a.cfg.Driver,
		SiteTitle: a.setting("site_title", ""),
	}
	if !a.backupSupported() {
		return manifest, errors.New("当前数据库不支持在线备份")
	}
	if a.logicalBackup() {
		manifest.Format = "sql"
	} else {
		manifest.Format = "sqlite"
	}

	tmpDir, err := os.MkdirTemp(a.cfg.DataDir, "backup-")
	if err != nil {
		return manifest, fmt.Errorf("创建临时目录失败: %w", err)
	}
	defer os.RemoveAll(tmpDir)

	snapshot := filepath.Join(tmpDir, backupDBName)
	if !a.logicalBackup() {
		// VACUUM INTO 会生成一致性快照，WAL 里的数据也会包含进去。
		// 路径用单引号包住，反斜杠在 SQLite 字符串里不是转义字符。
		quoted := strings.ReplaceAll(snapshot, "'", "''")
		if err := a.db.Exec("VACUUM INTO '" + quoted + "'").Error; err != nil {
			return manifest, fmt.Errorf("导出数据库失败: %w", err)
		}
	}

	out, err := os.Create(dest)
	if err != nil {
		return manifest, fmt.Errorf("创建备份文件失败: %w", err)
	}
	defer out.Close()

	zw := zip.NewWriter(out)
	addFile := func(name, src string) error {
		info, err := os.Stat(src)
		if err != nil {
			return err
		}
		header, err := zip.FileInfoHeader(info)
		if err != nil {
			return err
		}
		header.Name = name
		header.Method = zip.Deflate
		header.Modified = time.Now()
		w, err := zw.CreateHeader(header)
		if err != nil {
			return err
		}
		f, err := os.Open(src)
		if err != nil {
			return err
		}
		defer f.Close()
		_, err = io.Copy(w, f)
		return err
	}

	if a.logicalBackup() {
		header := &zip.FileHeader{Name: backupDumpName, Method: zip.Deflate}
		header.Modified = time.Now()
		dump, err := zw.CreateHeader(header)
		if err != nil {
			return manifest, err
		}
		if err := a.writeLogicalDump(dump); err != nil {
			return manifest, fmt.Errorf("导出数据库失败: %w", err)
		}
	} else if err := addFile(backupDBName, snapshot); err != nil {
		return manifest, fmt.Errorf("写入数据库快照失败: %w", err)
	}

	// 备份里只保留驱动名：数据库密码/主机路径不能进备份包，恢复也不依赖它。
	cfgRaw, err := json.MarshalIndent(runtimeConfig{Driver: a.cfg.Driver}, "", "  ")
	if err != nil {
		return manifest, err
	}
	cfgHeader := &zip.FileHeader{Name: backupConfigName, Method: zip.Deflate}
	cfgHeader.Modified = time.Now()
	cfgWriter, err := zw.CreateHeader(cfgHeader)
	if err != nil {
		return manifest, err
	}
	if _, err := cfgWriter.Write(cfgRaw); err != nil {
		return manifest, err
	}

	uploadsRoot := a.cfg.UploadDir
	if info, err := os.Stat(uploadsRoot); err == nil && info.IsDir() {
		walkErr := filepath.WalkDir(uploadsRoot, func(p string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return nil
			}
			rel, err := filepath.Rel(uploadsRoot, p)
			if err != nil {
				return nil
			}
			name := backupUploadsDir + filepath.ToSlash(rel)
			return addFile(name, p)
		})
		if walkErr != nil {
			return manifest, fmt.Errorf("打包附件失败: %w", walkErr)
		}
	}

	raw, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return manifest, err
	}
	mw, err := zw.Create(backupManifestName)
	if err != nil {
		return manifest, err
	}
	if _, err := mw.Write(raw); err != nil {
		return manifest, err
	}

	if err := zw.Close(); err != nil {
		return manifest, fmt.Errorf("完成备份失败: %w", err)
	}
	return manifest, nil
}

// restoreFromZip 校验并应用备份：SQLite 备份替换数据库文件，
// MySQL/PostgreSQL 备份执行包内的 dump.sql。
func (a *App) restoreFromZip(zipPath string) error {
	if !a.backupSupported() {
		return errors.New("当前数据库不支持在线恢复")
	}
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return fmt.Errorf("不是有效的 zip 文件: %w", err)
	}
	defer zr.Close()

	extractDir, err := os.MkdirTemp(a.cfg.DataDir, "restore-")
	if err != nil {
		return fmt.Errorf("创建临时目录失败: %w", err)
	}
	defer os.RemoveAll(extractDir)

	hasManifest := false
	for _, f := range zr.File {
		name := strings.TrimPrefix(f.Name, "./")
		if name == "" {
			continue
		}
		if path.IsAbs(name) {
			return fmt.Errorf("备份包含非法路径: %s", f.Name)
		}
		clean := path.Clean(name)
		if clean == "." {
			continue
		}
		if clean == ".." || strings.HasPrefix(clean, "../") {
			return fmt.Errorf("备份包含非法路径: %s", f.Name)
		}
		if !allowedRestoreEntry(clean) {
			return fmt.Errorf("备份包含未知文件: %s", f.Name)
		}
		if f.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("备份包含符号链接: %s", f.Name)
		}
		target := filepath.Join(extractDir, filepath.FromSlash(clean))
		if !strings.HasPrefix(target, extractDir+string(os.PathSeparator)) {
			return fmt.Errorf("备份包含非法路径: %s", f.Name)
		}
		if f.FileInfo().IsDir() {
			continue
		}
		if clean == backupManifestName {
			hasManifest = true
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		if err := extractZipFile(f, target); err != nil {
			return fmt.Errorf("解压 %s 失败: %w", f.Name, err)
		}
	}

	var manifest backupManifest
	if hasManifest {
		if raw, err := os.ReadFile(filepath.Join(extractDir, backupManifestName)); err == nil {
			if json.Unmarshal(raw, &manifest) == nil && manifest.App != "" && manifest.App != "gocms" {
				return fmt.Errorf("这个压缩包不是 GoCMS 的备份（app=%s）", manifest.App)
			}
		}
	}

	newDB := filepath.Join(extractDir, backupDBName)
	dumpPath := filepath.Join(extractDir, backupDumpName)
	_, dbErr := os.Stat(newDB)
	_, dumpErr := os.Stat(dumpPath)

	switch {
	case dbErr == nil && dumpErr == nil:
		return errors.New("备份里同时有 cms.db 和 dump.sql，无法判断备份格式")
	case dumpErr == nil:
		if !a.logicalBackup() {
			return errors.New("这个备份是 MySQL/PostgreSQL 逻辑备份，不能恢复到 SQLite")
		}
		if manifest.Driver != "" && manifest.Driver != a.cfg.Driver {
			return fmt.Errorf("备份来自 %s，当前数据库是 %s，不能直接恢复", manifest.Driver, a.cfg.Driver)
		}
		if manifest.Format != "" && manifest.Format != "sql" {
			return fmt.Errorf("备份格式是 %s，与 dump.sql 不符", manifest.Format)
		}
		if err := a.restoreLogicalDump(dumpPath); err != nil {
			return err
		}
	case dbErr == nil:
		if a.cfg.Driver != "" && a.cfg.Driver != DriverSQLite {
			return errors.New("当前数据库不是 SQLite，不能用 cms.db 恢复，请使用逻辑备份的 dump.sql")
		}
		if manifest.Format != "" && manifest.Format != "sqlite" {
			return fmt.Errorf("备份格式是 %s，与 cms.db 不符", manifest.Format)
		}
		if err := validateSQLiteBackup(newDB); err != nil {
			return err
		}
		if err := a.restoreSQLiteFile(newDB); err != nil {
			return err
		}
	default:
		return errors.New("备份里缺少 cms.db（MySQL/PostgreSQL 备份应包含 dump.sql），无法恢复")
	}

	// 数据库恢复成功后再同步附件；失败只记日志，不回滚数据库。
	if err := copyRestoredUploads(filepath.Join(extractDir, "uploads"), a.cfg.UploadDir); err != nil {
		logErrorf("恢复附件失败: %v", err)
	}

	a.invalidateSensitiveWords()
	a.cache.Bump()
	return nil
}

// restoreSQLiteFile 用备份里的 cms.db 替换当前数据库文件。
func (a *App) restoreSQLiteFile(newDB string) error {
	// 从这里开始会短暂关闭数据库，用互斥锁避免并发恢复。
	a.restoreMu.Lock()
	defer a.restoreMu.Unlock()

	dbPath := a.sqliteDBPath()
	// 先确保备份文件已经在同一磁盘上，方便原子 rename。
	sqlDB, err := a.db.DB()
	if err != nil {
		return fmt.Errorf("获取数据库连接失败: %w", err)
	}
	if err := sqlDB.Close(); err != nil {
		return fmt.Errorf("关闭数据库失败: %w", err)
	}
	// 旧库的 WAL/SHM 必须一起清理，否则会和新的主库文件拼出损坏的数据。
	_ = os.Remove(dbPath + "-wal")
	_ = os.Remove(dbPath + "-shm")

	stamp := time.Now().Format("20060102-150405")
	oldPath := ""
	if _, err := os.Stat(dbPath); err == nil {
		oldPath = dbPath + ".bak-" + stamp
		if err := os.Rename(dbPath, oldPath); err != nil {
			_ = a.reopenDatabase()
			return fmt.Errorf("备份现有数据库失败: %w", err)
		}
	}
	if err := os.Rename(newDB, dbPath); err != nil {
		if oldPath != "" {
			_ = os.Rename(oldPath, dbPath)
		}
		_ = a.reopenDatabase()
		return fmt.Errorf("写入新数据库失败: %w", err)
	}
	if err := a.reopenDatabase(); err != nil {
		_ = os.Remove(dbPath)
		if oldPath != "" {
			_ = os.Rename(oldPath, dbPath)
		}
		_ = a.reopenDatabase()
		return fmt.Errorf("重新打开数据库失败: %w", err)
	}
	return nil
}

func allowedRestoreEntry(name string) bool {
	if name == backupDBName || name == backupDumpName || name == backupManifestName || name == backupConfigName {
		return true
	}
	return strings.HasPrefix(name, backupUploadsDir)
}

func extractZipFile(f *zip.File, target string) error {
	src, err := f.Open()
	if err != nil {
		return err
	}
	defer src.Close()
	dst, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	defer dst.Close()
	_, err = io.Copy(dst, io.LimitReader(src, maxRestoreBytes))
	return err
}

// validateSQLiteBackup 打开备份里的数据库做一次完整性与结构检查。
func validateSQLiteBackup(dbPath string) error {
	db, err := openDB(DriverSQLite, dbPath)
	if err != nil {
		return fmt.Errorf("备份里的数据库无法打开: %w", err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		return err
	}
	defer sqlDB.Close()

	var result string
	if err := db.Raw("PRAGMA integrity_check").Scan(&result).Error; err != nil {
		return fmt.Errorf("数据库完整性检查失败: %w", err)
	}
	if result != "ok" {
		return fmt.Errorf("数据库完整性检查未通过: %s", result)
	}
	if !db.Migrator().HasTable("settings") || !db.Migrator().HasTable("users") {
		return errors.New("备份里的数据库缺少 settings/users 表，可能不是站点备份")
	}
	return nil
}

func copyRestoredUploads(srcRoot, dstRoot string) error {
	if info, err := os.Stat(srcRoot); err != nil || !info.IsDir() {
		return nil
	}
	if err := os.MkdirAll(dstRoot, 0o755); err != nil {
		return err
	}
	return filepath.WalkDir(srcRoot, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(srcRoot, p)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		target := filepath.Join(dstRoot, rel)
		if !strings.HasPrefix(target, filepath.Clean(dstRoot)+string(os.PathSeparator)) {
			return fmt.Errorf("附件路径越界: %s", rel)
		}
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		if d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		return copyFile(p, target)
	})
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	defer out.Close()
	_, err = io.Copy(out, in)
	return err
}

func (a *App) reopenDatabase() error {
	db, err := openDB(a.cfg.Driver, a.cfg.DSN)
	if err != nil {
		return err
	}
	a.db = db
	if err := a.migrate(); err != nil {
		return err
	}
	a.setInstalled(true)
	return nil
}

// adminBackup 渲染备份页。
func (a *App) adminBackup(c *gin.Context) {
	a.adminRender(c, http.StatusOK, "admin/backup", gin.H{
		"title":             "备份",
		"active":            "backup",
		"stats":             a.backupStats(),
		"schedule":          a.backupStatusView(),
		"archives":          a.listBackupArchives(20),
		"version":           Version,
		"interval":          backupIntervalText(a.cfg.BackupInterval),
		"encryptionEnabled": a.backupEncryptionEnabled(),
	})
}

func (a *App) redirectWithError(c *gin.Context, target, message string) {
	a.SetFlash(c, "error", message)
	c.Redirect(http.StatusFound, target)
}

// adminBackupDownload 生成并下载备份压缩包。
func (a *App) adminBackupDownload(c *gin.Context) {
	if !a.backupSupported() {
		a.redirectWithError(c, "/admin/backup", "当前数据库不支持在线备份")
		return
	}
	tmpDir, err := os.MkdirTemp("", "gocms-download-")
	if err != nil {
		a.redirectWithError(c, "/admin/backup", "创建临时目录失败: "+err.Error())
		return
	}
	defer os.RemoveAll(tmpDir)

	ext := ".zip"
	if a.backupEncryptionEnabled() {
		ext = ".enc"
	}
	name := "gocms-backup-" + time.Now().Format("20060102-150405") + ext
	archivePath := filepath.Join(tmpDir, name)
	_, built, err := a.buildBackupZip(archivePath)
	if err != nil {
		a.alertBackupFailure(err)
		a.redirectWithError(c, "/admin/backup", err.Error())
		return
	}
	c.FileAttachment(built, name)
}

// adminBackupRestore 接收上传的备份并在线恢复。
func (a *App) adminBackupRestore(c *gin.Context) {
	if !a.backupSupported() {
		a.redirectWithError(c, "/admin/backup", "当前数据库不支持在线恢复")
		return
	}
	file, err := c.FormFile("file")
	if err != nil {
		a.redirectWithError(c, "/admin/backup", "请选择要恢复的备份文件")
		return
	}
	if file.Size > maxRestoreBytes {
		a.redirectWithError(c, "/admin/backup", "备份文件超过 1 GiB，无法在线上恢复")
		return
	}
	tmpDir, err := os.MkdirTemp(a.cfg.DataDir, "restore-upload-")
	if err != nil {
		a.redirectWithError(c, "/admin/backup", "创建临时目录失败: "+err.Error())
		return
	}
	defer os.RemoveAll(tmpDir)

	uploadPath := filepath.Join(tmpDir, "backup-upload")
	if err := c.SaveUploadedFile(file, uploadPath); err != nil {
		a.redirectWithError(c, "/admin/backup", "保存上传文件失败: "+err.Error())
		return
	}
	// .enc 先解密到临时 zip，再交给现有的 zip 校验与恢复流程。
	encryptedHint := strings.HasSuffix(strings.ToLower(file.Filename), ".enc")
	zipPath, err := a.prepareRestoreZip(uploadPath, encryptedHint, tmpDir)
	if err != nil {
		a.redirectWithError(c, "/admin/backup", "恢复失败: "+err.Error())
		return
	}
	if err := a.restoreFromZip(zipPath); err != nil {
		a.redirectWithError(c, "/admin/backup", "恢复失败: "+err.Error())
		return
	}
	a.SetFlash(c, "success", "已从备份恢复")
	c.Redirect(http.StatusFound, "/admin/backup")
}

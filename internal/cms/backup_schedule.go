package cms

import (
	"archive/zip"
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
)

// backupStatus 是自动备份的最近一次运行结果，会持久化到 <备份目录>/status.json，
// 重启后仍能在后台看到上次备份时间和错误。
type backupStatus struct {
	Enabled      bool      `json:"enabled"`
	Dir          string    `json:"dir"`
	RemoteDir    string    `json:"remote_dir"`
	S3Target     string    `json:"s3_target"`
	Keep         int       `json:"keep"`
	LastRun      time.Time `json:"last_run"`
	LastSuccess  time.Time `json:"last_success"`
	LastError    string    `json:"last_error"`
	LastFile     string    `json:"last_file"`
	LastSize     int64     `json:"last_size"`
	Encrypted    bool      `json:"encrypted"`
	RemoteOK     bool      `json:"remote_ok"`
	Running      bool      `json:"-"`
	NextRun      time.Time `json:"-"`
	IntervalSecs int64     `json:"-"`
}

type backupArchive struct {
	Name      string
	Size      int64
	ModTime   time.Time
	Encrypted bool
}

const backupStatusName = "status.json"

// backupBeforeUpgrade 在 migrate 之前、发现 app_version 与当前二进制不同时，
// 先把旧库完整备份一份。备份失败只记日志，不阻止站点启动。
func (a *App) backupBeforeUpgrade() {
	if Version == "dev" || strings.TrimSpace(a.cfg.BackupDir) == "" || a.db == nil || !a.db.Migrator().HasTable(&Setting{}) {
		return
	}
	var s Setting
	if err := a.db.Where(&Setting{Key: "app_version"}).First(&s).Error; err != nil || s.Value == "" || s.Value == Version {
		return
	}
	from := s.Value
	prefix := "pre-upgrade-" + safeFilePart(from) + "-to-" + safeFilePart(Version)
	log.Printf("检测到版本升级 %s -> %s，先创建升级前备份", from, Version)
	if _, err := a.runBackup(prefix, time.Now()); err != nil {
		logErrorf("升级前备份失败（继续启动，请手工备份）: %v", err)
	}
}

// recordAppVersion 在迁移成功后记录当前版本，下次启动据此判断是否需要升级前备份。
func (a *App) recordAppVersion() {
	if Version == "dev" {
		return
	}
	if err := a.saveSettings(map[string]string{"app_version": Version}); err != nil {
		logErrorf("记录版本号失败: %v", err)
	}
}

func safeFilePart(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '.', r == '-', r == '_':
			b.WriteRune(r)
		default:
			b.WriteByte('-')
		}
	}
	out := b.String()
	if out == "" {
		return "unknown"
	}
	return out
}

var insertTablePattern = regexp.MustCompile(`(?m)^INSERT INTO [` + "`" + `"]?([A-Za-z0-9_]+)`)

// startBackupScheduler 启动定时备份。默认每 24 小时一次，CMS_BACKUP_INTERVAL=0 关闭。
// 定时器从进程启动开始计，第一次备份在一个周期之后；管理员也可以在后台点「立即备份」。
func (a *App) startBackupScheduler() {
	if a.cfg.BackupInterval <= 0 || strings.TrimSpace(a.cfg.BackupDir) == "" {
		return
	}
	a.backupStarted = time.Now()
	a.loadBackupStatus()
	a.backupState.Enabled = true
	a.backupState.Dir = a.cfg.BackupDir
	a.backupState.RemoteDir = a.cfg.BackupRemoteDir
	a.backupState.S3Target = backupS3Label(a.cfg)
	a.backupState.Keep = a.cfg.BackupKeep
	a.backupState.IntervalSecs = int64(a.cfg.BackupInterval / time.Second)
	a.backupOnce.Do(func() { go a.backupLoop() })
}

func (a *App) backupLoop() {
	ticker := time.NewTicker(a.cfg.BackupInterval)
	defer ticker.Stop()
	for range ticker.C {
		if !a.Installed() {
			continue
		}
		if _, err := a.runScheduledBackup(); err != nil {
			logErrorf("定时备份失败: %v", err)
		}
	}
}

// runScheduledBackup 生成一份常规备份；失败时不删除已生成的本地文件，方便排查。
func (a *App) runScheduledBackup() (backupStatus, error) {
	return a.runBackup("gocms", time.Now())
}

// runBackup 是定时备份、手动备份和升级前备份的共同入口。
// prefix 决定文件名前缀；升级前备份会单独按 pre-upgrade-*.zip 保留 3 份。
func (a *App) runBackup(prefix string, now time.Time) (backupStatus, error) {
	if a.db == nil {
		err := errors.New("数据库尚未就绪，无法备份")
		a.alertBackupFailure(err)
		return a.backupStatusView(), err
	}
	a.backupMu.Lock()
	defer a.backupMu.Unlock()
	if a.backupState.Running {
		return a.backupStatusView(), errors.New("已有备份任务正在进行，请稍后再试")
	}
	a.backupState.Running = true
	defer func() {
		a.backupState.Running = false
		a.saveBackupStatus()
	}()

	// 备份期间不允许恢复替换数据库，避免拿到半截状态。
	a.restoreMu.Lock()
	defer a.restoreMu.Unlock()

	// 多实例部署时再拿一把数据库会话级锁，避免两个进程写同名备份。
	lock, err := a.acquireBackupLock()
	if err != nil {
		a.recordBackupError(now, fmt.Errorf("获取备份锁失败: %w", err))
		return a.backupStatusView(), errors.New(a.backupState.LastError)
	}
	if lock == nil {
		return a.backupStatusView(), errors.New("另一个实例正在备份，请稍后再试")
	}
	defer lock.Release()

	dir := strings.TrimSpace(a.cfg.BackupDir)
	if dir == "" {
		err := errors.New("未配置备份目录")
		a.alertBackupFailure(err)
		return a.backupStatusView(), err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		a.recordBackupError(now, fmt.Errorf("创建备份目录失败: %w", err))
		return a.backupStatusView(), errors.New(a.backupState.LastError)
	}

	encrypted := a.backupEncryptionEnabled()
	ext := ".zip"
	if encrypted {
		ext = ".enc"
	}
	name := prefix + "-" + now.Format("20060102-150405") + ext
	final := filepath.Join(dir, name)
	if _, err := os.Stat(final); err == nil {
		name = fmt.Sprintf("%s-%s-%d%s", prefix, now.Format("20060102-150405"), now.Nanosecond(), ext)
		final = filepath.Join(dir, name)
	}
	part := final + ".part"
	defer os.Remove(part)

	manifest, archivePath, err := a.buildBackupZip(part)
	if err != nil {
		a.recordBackupError(now, err)
		return a.backupStatusView(), err
	}
	if err := os.Rename(archivePath, final); err != nil {
		a.recordBackupError(now, fmt.Errorf("保存备份文件失败: %w", err))
		return a.backupStatusView(), errors.New(a.backupState.LastError)
	}
	a.backupState.Encrypted = encrypted
	info, _ := os.Stat(final)
	size := int64(0)
	if info != nil {
		size = info.Size()
	}

	if a.cfg.BackupVerify {
		if msg, err := a.verifyBackupArchive(final); err != nil {
			a.recordBackupError(now, fmt.Errorf("备份写入成功但校验失败: %w", err))
			return a.backupStatusView(), errors.New(a.backupState.LastError)
		} else {
			log.Printf("备份校验通过: %s (%s)", name, msg)
		}
	}

	a.backupState.LastRun = now
	a.backupState.LastFile = name
	a.backupState.LastSize = size
	a.backupState.LastError = ""
	a.backupState.LastSuccess = time.Now()

	remoteOK := false
	target, terr := a.backupS3Target()
	if terr != nil {
		a.recordBackupError(now, fmt.Errorf("本地备份已生成，对象存储配置有误: %w", terr))
		a.backupState.LastSuccess = time.Time{}
		return a.backupStatusView(), errors.New(a.backupState.LastError)
	}
	if target != nil {
		ctx, cancel := context.WithTimeout(context.Background(), backupS3UploadTimeout)
		err := uploadBackupToS3(ctx, target, final, name)
		cancel()
		if err != nil {
			// 本地备份保留；上传失败不裁剪旧备份，避免异地断档后本地也断档。
			a.recordBackupError(now, fmt.Errorf("本地备份已生成，上传对象存储失败: %w", err))
			a.backupState.LastSuccess = time.Time{}
			return a.backupStatusView(), errors.New(a.backupState.LastError)
		}
		remoteOK = true
		a.backupState.S3Target = target.describe()
		log.Printf("备份已上传对象存储: %s/%s", target.describe(), name)
	}
	if remote := strings.TrimSpace(a.cfg.BackupRemoteDir); remote != "" {
		if err := copyBackupFile(final, remote, name); err != nil {
			a.recordBackupError(now, fmt.Errorf("本地备份已生成，复制到异地目录失败: %w", err))
			a.backupState.LastSuccess = time.Time{}
			return a.backupStatusView(), errors.New(a.backupState.LastError)
		}
		remoteOK = true
		_ = pruneBackups(remote, backupPatterns(prefix), a.keepFor(prefix))
	}
	a.backupState.RemoteOK = remoteOK
	_ = pruneBackups(dir, backupPatterns(prefix), a.keepFor(prefix))

	log.Printf("已生成备份 %s（%d 字节，格式 %s，加密 %v）", final, size, manifest.Format, encrypted)
	return a.backupStatusView(), nil
}

func backupIntervalText(d time.Duration) string {
	if d <= 0 {
		return "已关闭"
	}
	if d%time.Hour == 0 {
		return fmt.Sprintf("每 %d 小时", int(d/time.Hour))
	}
	return d.String()
}

func backupPatterns(prefix string) []string {
	if strings.HasPrefix(prefix, "pre-upgrade-") {
		return []string{"pre-upgrade-*.zip", "pre-upgrade-*.enc"}
	}
	return []string{"gocms-*.zip", "gocms-*.enc"}
}

func (a *App) keepFor(prefix string) int {
	if strings.HasPrefix(prefix, "pre-upgrade-") {
		return 3
	}
	if a.cfg.BackupKeep > 0 {
		return a.cfg.BackupKeep
	}
	return 7
}

func copyBackupFile(src, dir, name string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	dst := filepath.Join(dir, name)
	tmp := dst + ".part"
	defer os.Remove(tmp)
	if err := copyFile(src, tmp); err != nil {
		return err
	}
	return os.Rename(tmp, dst)
}

// pruneBackups 只保留最新的 keep 份匹配文件；按文件名排序（文件名含时间戳）。
func pruneBackups(dir string, patterns []string, keep int) error {
	if keep < 1 {
		return nil
	}
	var matches []string
	for _, pattern := range patterns {
		found, err := filepath.Glob(filepath.Join(dir, pattern))
		if err != nil {
			return err
		}
		matches = append(matches, found...)
	}
	if len(matches) <= keep {
		return nil
	}
	sort.Sort(sort.Reverse(sort.StringSlice(matches)))
	for _, old := range matches[keep:] {
		if err := os.Remove(old); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}

func (a *App) backupStatusView() backupStatus {
	s := a.backupState
	s.Enabled = a.cfg.BackupInterval > 0 && strings.TrimSpace(a.cfg.BackupDir) != ""
	s.Dir = a.cfg.BackupDir
	s.RemoteDir = a.cfg.BackupRemoteDir
	s.S3Target = backupS3Label(a.cfg)
	s.Keep = a.cfg.BackupKeep
	s.IntervalSecs = int64(a.cfg.BackupInterval / time.Second)
	if s.Enabled {
		s.NextRun = a.backupStarted.Add(a.cfg.BackupInterval)
	}
	return s
}

func (a *App) recordBackupError(now time.Time, err error) {
	a.backupState.LastRun = now
	a.backupState.LastError = err.Error()
	a.alertBackupFailure(err)
}

// backupAlertPayload 是失败告警的 JSON 结构。
type backupAlertPayload struct {
	Event string `json:"event"`
	Error string `json:"error"`
	Time  string `json:"time"`
}

// alertBackupFailure 向 CMS_ALERT_WEBHOOK POST 一条失败告警。
// 5 秒超时，任何发送错误只记日志，不影响备份本身的结果。
func (a *App) alertBackupFailure(err error) {
	webhook := strings.TrimSpace(a.cfg.AlertWebhook)
	if webhook == "" || err == nil {
		return
	}
	payload := backupAlertPayload{
		Event: "backup_failed",
		Error: err.Error(),
		Time:  time.Now().Format(time.RFC3339),
	}
	body, merr := json.Marshal(payload)
	if merr != nil {
		logErrorf("备份失败告警序列化失败: %v", merr)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, rerr := http.NewRequestWithContext(ctx, http.MethodPost, webhook, bytes.NewReader(body))
	if rerr != nil {
		logErrorf("备份失败告警请求构造失败: %v", rerr)
		return
	}
	req.Header.Set("Content-Type", "application/json")
	client := &http.Client{Timeout: 5 * time.Second}
	resp, derr := client.Do(req)
	if derr != nil {
		logErrorf("备份失败告警发送失败: %v", derr)
		return
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		logErrorf("备份失败告警返回 HTTP %d", resp.StatusCode)
	}
}

func (a *App) statusPath() string {
	dir := strings.TrimSpace(a.cfg.BackupDir)
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, backupStatusName)
}

func (a *App) loadBackupStatus() {
	path := a.statusPath()
	if path == "" {
		return
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return
	}
	var s backupStatus
	if json.Unmarshal(raw, &s) == nil {
		s.Running = false
		a.backupState = s
	}
}

func (a *App) saveBackupStatus() {
	path := a.statusPath()
	if path == "" {
		return
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return
	}
	raw, err := json.MarshalIndent(a.backupState, "", "  ")
	if err != nil {
		return
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(raw, '\n'), 0o600); err != nil {
		return
	}
	_ = os.Rename(tmp, path)
}

// listBackupArchives 按修改时间从新到旧列出备份文件。
func (a *App) listBackupArchives(limit int) []backupArchive {
	dir := strings.TrimSpace(a.cfg.BackupDir)
	if dir == "" {
		return nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	out := make([]backupArchive, 0, len(entries))
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		lower := strings.ToLower(e.Name())
		encrypted := strings.HasSuffix(lower, ".enc")
		if !encrypted && !strings.HasSuffix(lower, ".zip") {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		out = append(out, backupArchive{Name: e.Name(), Size: info.Size(), ModTime: info.ModTime(), Encrypted: encrypted})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ModTime.After(out[j].ModTime) })
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out
}

func (a *App) latestBackupPath() (string, error) {
	archives := a.listBackupArchives(1)
	if len(archives) == 0 {
		return "", errors.New("备份目录里还没有备份文件")
	}
	return filepath.Join(a.cfg.BackupDir, archives[0].Name), nil
}

// verifyBackupArchive 做一次不需要停机、不碰当前数据库的恢复演练：
// SQLite 真正打开快照做 integrity_check；MySQL/PostgreSQL 检查 dump.sql 的结构和 INSERT 覆盖表。
// 外部数据库要完整恢复到临时库，仍建议按 DEPLOY 文档手工演练。
func (a *App) verifyBackupArchive(zipPath string) (string, error) {
	encrypted, err := isEncryptedBackupFile(zipPath)
	if err != nil {
		return "", err
	}
	if encrypted {
		if !a.backupEncryptionEnabled() {
			return "", errors.New("备份已加密，请先配置 CMS_BACKUP_PASSPHRASE 再校验")
		}
		tmpDir, err := os.MkdirTemp(a.cfg.DataDir, "backup-verify-")
		if err != nil {
			return "", err
		}
		defer os.RemoveAll(tmpDir)
		plainPath := filepath.Join(tmpDir, "decrypted.zip")
		if err := decryptBackupFile(zipPath, plainPath, a.cfg.BackupPassphrase); err != nil {
			return "", err
		}
		return a.verifyBackupArchive(plainPath)
	}

	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return "", fmt.Errorf("不是有效的 zip 文件: %w", err)
	}
	defer zr.Close()

	var manifest backupManifest
	var dbEntry, dumpEntry *zip.File
	uploads := 0
	for _, f := range zr.File {
		name := strings.TrimPrefix(f.Name, "./")
		clean := pathClean(name)
		if clean == "" || clean == "." {
			continue
		}
		switch {
		case clean == backupManifestName:
			rc, err := f.Open()
			if err != nil {
				return "", err
			}
			raw, err := io.ReadAll(io.LimitReader(rc, 1<<20))
			rc.Close()
			if err != nil {
				return "", err
			}
			if err := json.Unmarshal(raw, &manifest); err != nil {
				return "", fmt.Errorf("manifest.json 无法解析: %w", err)
			}
		case clean == backupDBName:
			dbEntry = f
		case clean == backupDumpName:
			dumpEntry = f
		case strings.HasPrefix(clean, backupUploadsDir):
			uploads++
		}
	}
	if manifest.App != "" && manifest.App != "gocms" {
		return "", fmt.Errorf("不是 GoCMS 的备份（app=%s）", manifest.App)
	}
	if manifest.Driver != "" && manifest.Driver != a.cfg.Driver {
		return "", fmt.Errorf("备份来自 %s，当前是 %s，不能在本机恢复", manifest.Driver, a.cfg.Driver)
	}

	if dbEntry != nil && dumpEntry != nil {
		return "", errors.New("备份里同时有 cms.db 和 dump.sql")
	}
	switch {
	case dbEntry != nil:
		tmpDir, err := os.MkdirTemp("", "gocms-verify-")
		if err != nil {
			return "", err
		}
		defer os.RemoveAll(tmpDir)
		dst := filepath.Join(tmpDir, backupDBName)
		rc, err := dbEntry.Open()
		if err != nil {
			return "", err
		}
		out, err := os.Create(dst)
		if err != nil {
			rc.Close()
			return "", err
		}
		_, copyErr := io.Copy(out, io.LimitReader(rc, maxRestoreBytes+1))
		rc.Close()
		out.Close()
		if copyErr != nil {
			return "", copyErr
		}
		if err := validateSQLiteBackup(dst); err != nil {
			return "", err
		}
		return fmt.Sprintf("SQLite 快照完整，附件 %d 个", uploads), nil
	case dumpEntry != nil:
		rc, err := dumpEntry.Open()
		if err != nil {
			return "", err
		}
		defer rc.Close()
		tables, size, err := inspectDumpSQL(rc)
		if err != nil {
			return "", err
		}
		if size == 0 {
			return "", errors.New("dump.sql 是空文件")
		}
		if len(tables) == 0 {
			return "", errors.New("dump.sql 里没有任何 INSERT 数据")
		}
		return fmt.Sprintf("dump.sql 可读，%d 张表有数据，共 %.1f MB，附件 %d 个", len(tables), float64(size)/1024/1024, uploads), nil
	default:
		return "", errors.New("备份里缺少 cms.db 或 dump.sql")
	}
}

// inspectDumpSQL 流式读取 dump，统计有 INSERT 的表，避免把大文件整个读进内存。
func inspectDumpSQL(r io.Reader) (map[string]struct{}, int64, error) {
	tables := map[string]struct{}{}
	var size int64
	br := bufio.NewReaderSize(r, 256<<10)
	for {
		line, err := br.ReadString('\n')
		size += int64(len(line))
		if m := insertTablePattern.FindStringSubmatch(line); m != nil {
			tables[m[1]] = struct{}{}
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, size, err
		}
	}
	return tables, size, nil
}

// adminBackupRun 立即在备份目录生成一份常规备份（与定时任务同一入口）。
func (a *App) adminBackupRun(c *gin.Context) {
	st, err := a.runScheduledBackup()
	if err != nil {
		a.redirectWithError(c, "/admin/backup", err.Error())
		return
	}
	a.SetFlash(c, "success", "已生成备份 "+st.LastFile)
	c.Redirect(http.StatusFound, "/admin/backup")
}

// adminBackupVerify 对最新一份备份做只读校验，不解压覆盖当前数据。
func (a *App) adminBackupVerify(c *gin.Context) {
	path, err := a.latestBackupPath()
	if err != nil {
		a.redirectWithError(c, "/admin/backup", err.Error())
		return
	}
	msg, err := a.verifyBackupArchive(path)
	if err != nil {
		a.redirectWithError(c, "/admin/backup", "校验失败: "+err.Error())
		return
	}
	a.SetFlash(c, "success", "校验通过："+msg)
	c.Redirect(http.StatusFound, "/admin/backup")
}

// adminBackupArchive 下载备份目录里已有的备份包。
func (a *App) adminBackupArchive(c *gin.Context) {
	name := filepath.Base(strings.TrimSpace(c.Query("name")))
	lower := strings.ToLower(name)
	if name == "." || name == "" || !(strings.HasSuffix(lower, ".zip") || strings.HasSuffix(lower, ".enc")) {
		a.redirectWithError(c, "/admin/backup", "备份文件名无效")
		return
	}
	dir := strings.TrimSpace(a.cfg.BackupDir)
	if dir == "" {
		a.redirectWithError(c, "/admin/backup", "未配置备份目录")
		return
	}
	path := filepath.Join(dir, name)
	if info, err := os.Stat(path); err != nil || info.IsDir() {
		a.redirectWithError(c, "/admin/backup", "备份文件不存在")
		return
	}
	c.FileAttachment(path, name)
}

func pathClean(name string) string {
	name = strings.ReplaceAll(name, "\\", "/")
	clean := strings.TrimPrefix(name, "/")
	parts := make([]string, 0, 4)
	for _, part := range strings.Split(clean, "/") {
		if part == "" || part == "." {
			continue
		}
		if part == ".." {
			return ""
		}
		parts = append(parts, part)
	}
	return strings.Join(parts, "/")
}

package cms

import (
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestBuildDSN(t *testing.T) {
	dsn, err := buildDSN(dbForm{Driver: DriverSQLite, Path: "data/cms.db"})
	if err != nil || dsn != "data/cms.db" {
		t.Fatalf("sqlite dsn = %q, err = %v", dsn, err)
	}
	if _, err := buildDSN(dbForm{Driver: DriverSQLite, Path: "  "}); err == nil {
		t.Fatal("空 sqlite 路径应当报错")
	}

	dsn, err = buildDSN(dbForm{Driver: DriverMySQL, Host: "db.local", User: "root", Pass: "p@ss", Name: "gocms"})
	if err != nil {
		t.Fatalf("mysql: %v", err)
	}
	want := "root:p@ss@tcp(db.local:3306)/gocms?charset=utf8mb4&parseTime=True&loc=Local"
	if dsn != want {
		t.Fatalf("mysql dsn = %q, want %q", dsn, want)
	}

	dsn, err = buildDSN(dbForm{Driver: DriverPostgres, Host: "pg.local", User: "postgres", Pass: "x", Name: "gocms"})
	if err != nil {
		t.Fatalf("postgres: %v", err)
	}
	for _, part := range []string{"host=pg.local", "port=5432", "user=postgres", "dbname=gocms", "sslmode=disable"} {
		if !strings.Contains(dsn, part) {
			t.Fatalf("postgres dsn %q 缺少 %q", dsn, part)
		}
	}

	if _, err := buildDSN(dbForm{Driver: "oracle"}); err == nil {
		t.Fatal("不支持的驱动应当报错")
	}
}

func TestMysqlDSNInterpolateParams(t *testing.T) {
	cases := []struct{ in, want string }{
		{
			"u:p@tcp(h:3306)/db?charset=utf8mb4&parseTime=True&loc=Local",
			"u:p@tcp(h:3306)/db?charset=utf8mb4&parseTime=True&loc=Local&interpolateParams=true",
		},
		{"u:p@tcp(h:3306)/db", "u:p@tcp(h:3306)/db?interpolateParams=true"},
		{"u:p@tcp(h:3306)/db?", "u:p@tcp(h:3306)/db?interpolateParams=true"},
		{
			"u:p@tcp(h:3306)/db?charset=utf8mb4&",
			"u:p@tcp(h:3306)/db?charset=utf8mb4&interpolateParams=true",
		},
		// 显式写了 interpolateParams（无论真假）都尊重调用方。
		{
			"u:p@tcp(h:3306)/db?interpolateParams=false&charset=utf8mb4",
			"u:p@tcp(h:3306)/db?interpolateParams=false&charset=utf8mb4",
		},
		{
			"u:p@tcp(h:3306)/db?interpolateParams=true",
			"u:p@tcp(h:3306)/db?interpolateParams=true",
		},
	}
	for _, c := range cases {
		if got := mysqlDSN(c.in); got != c.want {
			t.Fatalf("mysqlDSN(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func newTestApp(t *testing.T) *App {
	t.Helper()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "cms.db")
	a := &App{
		cfg: Config{
			DataDir:   dir,
			UploadDir: filepath.Join(dir, "uploads"),
			SeedUser:  "admin",
			SeedPass:  "admin123",
			SeedEmail: "admin@example.com",
		},
		md:      newMarkdown(),
		limiter: newLoginLimiter(6, time.Minute),
		cache:   newCacheStore(),
	}
	if err := a.connectDatabase(DriverSQLite, dbPath, 0); err != nil {
		t.Fatalf("连接测试库失败: %v", err)
	}
	t.Cleanup(func() {
		if sqlDB, err := a.db.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})
	return a
}

func TestGenerateDemoPosts(t *testing.T) {
	a := newTestApp(t)

	created, err := a.generateDemoPosts(3)
	if err != nil {
		t.Fatalf("生成示例文章失败: %v", err)
	}
	if created != 3 {
		t.Fatalf("created = %d, want 3", created)
	}

	var count int64
	a.db.Model(&Post{}).Where("slug LIKE ?", "md-tutorial-%").Count(&count)
	if count != 3 {
		t.Fatalf("示例文章数量 = %d, want 3", count)
	}

	// 重复执行应当幂等。
	again, err := a.generateDemoPosts(3)
	if err != nil || again != 0 {
		t.Fatalf("重复生成应当跳过: created=%d err=%v", again, err)
	}

	var p Post
	if err := a.db.Where("slug = ?", "md-tutorial-001").First(&p).Error; err != nil {
		t.Fatalf("找不到 md-tutorial-001: %v", err)
	}
	if p.Format != FormatMarkdown || p.Status != StatusPublish {
		t.Fatalf("示例文章状态不对: format=%q status=%q", p.Format, p.Status)
	}
	if !strings.Contains(p.Content, "## 核心要点") || len([]rune(p.Content)) < 500 {
		t.Fatalf("示例文章内容过短或缺少小节: %d 字符", len([]rune(p.Content)))
	}
	if p.Excerpt == "" || len([]rune(p.Title)) < 5 {
		t.Fatalf("示例文章缺少标题或摘要: %q / %q", p.Title, p.Excerpt)
	}
}

package cms

import (
	"archive/zip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSplitSQLStatements(t *testing.T) {
	input := `-- 头部注释
SET NAMES utf8mb4;
INSERT INTO ` + "`t`" + ` (` + "`name`" + `) VALUES ('a;b');
INSERT INTO ` + "`t`" + ` (` + "`name`" + `) VALUES ('it''s');
/* 块注释里的分号; */
INSERT INTO ` + "`t`" + ` (` + "`name`" + `) VALUES ('line\nbreak');
INSERT INTO ` + "`t`" + ` (` + "`name`" + `) VALUES ("双引号;");
`
	stmts, err := splitSQLStatements(input)
	if err != nil {
		t.Fatalf("切分失败: %v", err)
	}
	if len(stmts) != 5 {
		t.Fatalf("语句数 = %d, want 5: %#v", len(stmts), stmts)
	}
	if !strings.Contains(stmts[0], "SET NAMES") {
		t.Fatalf("第一条语句不对: %q", stmts[0])
	}
	if !strings.Contains(stmts[1], "a;b") {
		t.Fatalf("字符串里的分号被切开了: %q", stmts[1])
	}
	if !strings.Contains(stmts[2], "it''s") {
		t.Fatalf("转义引号被破坏: %q", stmts[2])
	}
	if !strings.Contains(stmts[3], `line\nbreak`) {
		t.Fatalf("换行转义被破坏: %q", stmts[3])
	}
}

func TestSplitSQLStatementsRejectsUnclosed(t *testing.T) {
	if _, err := splitSQLStatements("INSERT INTO t VALUES ('x);"); err == nil {
		t.Fatal("未闭合的字符串应当报错")
	}
}

func TestSQLValueLiteral(t *testing.T) {
	cases := []struct {
		value  any
		dbType string
		driver string
		want   string
	}{
		{nil, "TEXT", DriverMySQL, "NULL"},
		{true, "TINYINT", DriverMySQL, "1"},
		{false, "BOOLEAN", DriverPostgres, "FALSE"},
		{int64(42), "BIGINT", DriverMySQL, "42"},
		{"it's", "TEXT", DriverMySQL, `'it\'s'`},
		{"back\\slash", "TEXT", DriverPostgres, `E'back\\slash'`},
		{"a\nb", "TEXT", DriverMySQL, `'a\nb'`},
		{[]byte("hi"), "TEXT", DriverMySQL, "'hi'"},
		{[]byte{0xde, 0xad}, "BLOB", DriverMySQL, "X'DEAD'"},
		{[]byte{0xde, 0xad}, "BYTEA", DriverPostgres, `'\xDEAD'::bytea`},
		{time.Date(2026, 12, 9, 10, 11, 12, 0, time.UTC), "DATETIME", DriverMySQL, "'2026-12-09 10:11:12'"},
	}
	for _, tc := range cases {
		if got := sqlValueLiteral(tc.value, tc.dbType, tc.driver); got != tc.want {
			t.Errorf("sqlValueLiteral(%v, %s, %s) = %s, want %s", tc.value, tc.dbType, tc.driver, got, tc.want)
		}
	}
}

func TestQuoteSQLIdent(t *testing.T) {
	if got := quoteSQLIdent("order", DriverMySQL); got != "`order`" {
		t.Fatalf("MySQL 标识符 = %s", got)
	}
	if got := quoteSQLIdent(`we"ird`, DriverPostgres); got != `"we""ird"` {
		t.Fatalf("PostgreSQL 标识符 = %s", got)
	}
}

func TestDatabaseLabelHidesPassword(t *testing.T) {
	a := &App{cfg: Config{Driver: DriverMySQL, DSN: "gocms:secret@tcp(127.0.0.1:3307)/gocms?charset=utf8mb4"}}
	if got := a.databaseLabel(); got != "127.0.0.1:3307/gocms" {
		t.Fatalf("MySQL 数据源标签 = %q", got)
	}
	if strings.Contains(a.databaseLabel(), "secret") {
		t.Fatal("数据源标签泄漏了密码")
	}
	a = &App{cfg: Config{Driver: DriverPostgres, DSN: "host=127.0.0.1 port=5433 user=postgres password=secret dbname=gocms_it sslmode=disable"}}
	if got := a.databaseLabel(); got != "127.0.0.1/gocms_it" {
		t.Fatalf("PostgreSQL 数据源标签 = %q", got)
	}
}

func TestLogicalBackupRoundTrip(t *testing.T) {
	targets := []struct {
		name   string
		driver string
		env    string
	}{
		{"mysql", DriverMySQL, "CMS_TEST_MYSQL_DSN"},
		{"postgres", DriverPostgres, "CMS_TEST_PG_DSN"},
	}
	ran := 0
	for _, target := range targets {
		dsn := os.Getenv(target.env)
		if dsn == "" {
			t.Logf("%s: 未设置 %s，跳过", target.name, target.env)
			continue
		}
		ran++
		t.Run(target.name, func(t *testing.T) {
			a := newDialectApp(t, target.driver, dsn)
			title := "备份标记-" + randomHex(6)
			if err := a.db.Create(&Announcement{Title: title, Visible: true, PublishedAt: time.Now()}).Error; err != nil {
				t.Fatalf("写入测试公告失败: %v", err)
			}

			zipPath := filepath.Join(t.TempDir(), "backup.zip")
			manifest, _, err := a.buildBackupZip(zipPath)
			if err != nil {
				t.Fatalf("生成备份失败: %v", err)
			}
			if manifest.Format != "sql" || manifest.Driver != target.driver {
				t.Fatalf("清单不对: %+v", manifest)
			}
			if !zipHasEntry(t, zipPath, "dump.sql") {
				t.Fatal("逻辑备份里缺少 dump.sql")
			}

			// 备份之后改数据，恢复后应当回到备份时的状态。
			a.db.Where("title = ?", title).Delete(&Announcement{})
			a.db.Create(&Announcement{Title: "备份后新增", Visible: true, PublishedAt: time.Now()})

			if err := a.restoreFromZip(zipPath); err != nil {
				t.Fatalf("恢复失败: %v", err)
			}
			var count int64
			a.db.Model(&Announcement{}).Where("title = ?", title).Count(&count)
			if count != 1 {
				t.Fatalf("恢复后应找回测试公告，实际 %d 条", count)
			}
			a.db.Model(&Announcement{}).Where("title = ?", "备份后新增").Count(&count)
			if count != 0 {
				t.Fatal("恢复后不应保留备份之后新增的数据")
			}

			// 恢复后继续写入，验证自增序列没有落后（PostgreSQL 尤其重要）。
			if err := a.db.Create(&Announcement{Title: "恢复后新增", Visible: true, PublishedAt: time.Now()}).Error; err != nil {
				t.Fatalf("恢复后新增数据失败（自增序列可能没更新）: %v", err)
			}
		})
	}
	if ran == 0 {
		t.Skip("没有配置真实数据库连接串，跳过逻辑备份验证")
	}
}

func zipHasEntry(t *testing.T, zipPath, name string) bool {
	t.Helper()
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		t.Fatalf("打开备份失败: %v", err)
	}
	defer zr.Close()
	for _, f := range zr.File {
		if f.Name == name {
			return true
		}
	}
	return false
}

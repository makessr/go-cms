package cms

import (
	"fmt"
	"log"
	"os"
	"strings"
	"time"

	"github.com/glebarez/sqlite"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"
)

// 支持的数据库驱动。
const (
	DriverSQLite   = "sqlite"
	DriverMySQL    = "mysql"
	DriverPostgres = "postgres"
)

// dbDriver 是安装向导里的数据库选项。
type dbDriver struct {
	Value string
	Label string
	Note  string
}

// dbDrivers 是安装向导里可选的数据库。
// SQLite 驱动（DriverSQLite）只保留给本地构建、测试与旧站点兼容，
// 不再出现在安装向导和部署文档推荐的数据库列表中。
var dbDrivers = []dbDriver{
	{Value: DriverMySQL, Label: "MySQL / MariaDB", Note: "5.7+ 或 8.x，最常见的托管数据库"},
	{Value: DriverPostgres, Label: "PostgreSQL", Note: "12+，功能和类型更严格"},
}

func validDriver(driver string) bool {
	for _, d := range dbDrivers {
		if d.Value == driver {
			return true
		}
	}
	return false
}

// buildDSN 根据安装表单拼出驱动所需的连接串。
type dbForm struct {
	Driver string
	Path   string // sqlite 文件路径
	Host   string
	Port   string
	User   string
	Pass   string
	Name   string
	SSL    string // postgres 的 sslmode
}

func buildDSN(f dbForm) (string, error) {
	switch f.Driver {
	case DriverSQLite:
		// 安装向导不提供 SQLite；这个分支只用于本地构建、测试与旧站点兼容。
		path := strings.TrimSpace(f.Path)
		if path == "" {
			return "", fmt.Errorf("请填写 SQLite 数据库文件路径")
		}
		return path, nil
	case DriverMySQL:
		host, port := fallback(f.Host, "127.0.0.1"), fallback(f.Port, "3306")
		if f.User == "" || f.Name == "" {
			return "", fmt.Errorf("MySQL 需要填写用户名和数据库名")
		}
		return fmt.Sprintf("%s:%s@tcp(%s:%s)/%s?charset=utf8mb4&parseTime=True&loc=Local",
			f.User, f.Pass, host, port, f.Name), nil
	case DriverPostgres:
		host, port := fallback(f.Host, "127.0.0.1"), fallback(f.Port, "5432")
		ssl := fallback(f.SSL, "disable")
		if f.User == "" || f.Name == "" {
			return "", fmt.Errorf("PostgreSQL 需要填写用户名和数据库名")
		}
		return fmt.Sprintf("host=%s port=%s user=%s password=%s dbname=%s sslmode=%s",
			host, port, f.User, f.Pass, f.Name, ssl), nil
	}
	return "", fmt.Errorf("不支持的数据库类型: %s", f.Driver)
}

func fallback(v, def string) string {
	if v = strings.TrimSpace(v); v != "" {
		return v
	}
	return def
}

// mysqlDSN 为 MySQL 连接串补上 interpolateParams=true。客户端插值会把
// 「预编译 + 执行」的多次网络往返合并成一次；在跨主机/容器转发、预编译
// 往返延迟较高的环境里，这能显著缩短每个请求的数据库等待时间。调用方若
// 显式写了 interpolateParams（无论 true/false），则原样尊重。
func mysqlDSN(dsn string) string {
	if strings.Contains(dsn, "interpolateParams=") {
		return dsn
	}
	if strings.Contains(dsn, "?") {
		if strings.HasSuffix(dsn, "?") || strings.HasSuffix(dsn, "&") {
			return dsn + "interpolateParams=true"
		}
		return dsn + "&interpolateParams=true"
	}
	return dsn + "?interpolateParams=true"
}

// openDB 按驱动打开数据库并设置连接池。
func openDB(driver, dsn string) (*gorm.DB, error) {
	dbLogger := gormlogger.New(log.New(os.Stdout, "\r\n", log.LstdFlags), gormlogger.Config{
		SlowThreshold:             500 * time.Millisecond,
		LogLevel:                  gormlogger.Warn,
		IgnoreRecordNotFoundError: true,
		Colorful:                  true,
	})
	conf := &gorm.Config{Logger: dbLogger}

	var (
		db  *gorm.DB
		err error
	)
	switch driver {
	case DriverMySQL:
		db, err = gorm.Open(mysql.Open(mysqlDSN(dsn)), conf)
	case DriverPostgres:
		db, err = gorm.Open(postgres.Open(dsn), conf)
	default:
		// SQLite 走纯 Go 驱动，DSN 上补上并发与 WAL 参数。
		db, err = gorm.Open(sqlite.Open(sqliteDSN(dsn)), conf)
	}
	if err != nil {
		return nil, fmt.Errorf("连接数据库失败: %w", err)
	}

	sqlDB, err := db.DB()
	if err != nil {
		return nil, fmt.Errorf("获取数据库连接失败: %w", err)
	}
	if driver == "" || driver == DriverSQLite {
		// SQLite 同一时刻只允许一个写者，单连接可以彻底避免 "database is locked"。
		sqlDB.SetMaxOpenConns(1)
		sqlDB.SetMaxIdleConns(1)
	} else {
		sqlDB.SetMaxOpenConns(20)
		sqlDB.SetMaxIdleConns(5)
		sqlDB.SetConnMaxLifetime(time.Hour)
	}
	return db, nil
}

func sqliteDSN(path string) string {
	if strings.Contains(path, "?_pragma") {
		return path
	}
	return path + "?_pragma=busy_timeout(10000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)"
}

# 参与开发

## 环境

- Go 1.27.4 或更高（见 `go.mod`），不需要 Node，也没有前端构建步骤
- 本地运行：`go run .`，首次访问会进安装向导（生产数据库只提供 MySQL / PostgreSQL；本地如需 SQLite，用 `CMS_DB_DRIVER=sqlite CMS_DB_DSN=data/cms.db go run .` 或 `data/config.json`，仅本地构建、测试与旧站兼容）
- 测试：`go test ./...`；格式化：`gofmt -w .`；静态检查：`go vet ./...`
- 默认单元测试使用临时 SQLite，不需要外部数据库；MySQL / PostgreSQL 的集成测试按环境变量门控，默认跳过（见 `internal/cms/dialect_integration_test.go`、`backup_logical_test.go`、`backup_lock_test.go`）

## 外部数据库集成测试

CI（`.github/workflows/ci.yml`）在 `go` 作业里跑 `go test ./...`（SQLite 单元测试），并另起 `integration-mysql`（mysql:8.4）与 `integration-postgres`（postgres:16-alpine）两个作业，各建一个 `gocms_it` 库（用户/密码 `gocms`）跑同一组用例：

```bash
go test ./internal/cms -run 'TestDatabaseDialect|TestLogicalBackupRoundTrip|TestAcquireBackupLockCrossProcess' -count=1 -v
```

本地要跑这两组测试时，先启动 MySQL 8.4 / PostgreSQL 16（或复用 compose 里的数据库服务，需要把端口映射到本机）并建好 `gocms_it` 库，再设置对应 DSN：

```bash
# MySQL
export CMS_TEST_MYSQL_DSN='gocms:gocms@tcp(127.0.0.1:3306)/gocms_it?charset=utf8mb4&parseTime=True&loc=Local'
# PostgreSQL
export CMS_TEST_PG_DSN='host=127.0.0.1 port=5432 user=gocms password=gocms dbname=gocms_it sslmode=disable'

go test ./internal/cms -run 'TestDatabaseDialect|TestLogicalBackupRoundTrip|TestAcquireBackupLockCrossProcess' -count=1 -v
```

未设置 DSN 时这些用例会跳过；`CMS_TEST_MYSQL_DSN` / `CMS_TEST_PG_DSN` 只用于集成测试，与运行时的 `CMS_DB_DSN` 互不影响。

## 代码结构

| 目录 | 内容 |
| --- | --- |
| `internal/cms/` | 路由、模型、前台与后台逻辑，测试与实现放在一起 |
| `templates/` | `html/template` 模板，`admin/` 与 `front/` 分开 |
| `static/` | `admin.css` / `front.css` 与对应 JS，没有打包步骤 |
| `themes/` | 前台主题 |
| `docs/` | 部署手册、变更记录、截图 |

## 提交约定

- 一个提交做一件事；提交信息说清**为什么**改，中英文都可以
- 提交前跑 `gofmt`、`go vet ./...`、`go test ./...`
- 新功能先开 issue 描述场景与预期，避免大改之后才发现方向不一致
- 新增第三方依赖请先在 issue 里说明必要性：项目刻意保持单二进制、无前端构建、依赖尽量少
- 改数据库结构时同步 `SchemaVersion` 与迁移，并在 `docs/CHANGELOG.md` 记录改了什么、怎么验证的

## 文案与注释

- 前台文案在 `internal/cms/front_i18n.go`，新增中文文案要同时补英文
- 后台新增字段的提示文字走模板里的现有写法，保持中英一致
- 注释写「为什么」，不写「做什么」；中文注释

## 安全

发现安全问题不要开公开 issue，按 [SECURITY.md](SECURITY.md) 私下报。

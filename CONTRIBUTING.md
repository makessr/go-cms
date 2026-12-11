# 参与开发

## 环境

- Go 1.27.4 或更高（见 `go.mod`），不需要 Node，也没有前端构建步骤
- 本地运行：`go run .`，首次访问会进安装向导
- 测试：`go test ./...`；格式化：`gofmt -w .`；静态检查：`go vet ./...`
- MySQL / PostgreSQL 的集成测试按环境变量门控，默认只跑 SQLite（见 `internal/cms/dialect_integration_test.go`）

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

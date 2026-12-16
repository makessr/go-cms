# GoCMS

用 Go 实现的 WordPress 风格内容管理系统：自带管理后台、社区论坛与商城，单二进制运行，不需要 Node 和前端构建。

<details>
<summary><strong>English</strong></summary>

GoCMS is a single-binary content management system written in Go (Gin + GORM, server-rendered templates, no Node.js build step).

- Posts, pages, categories and tags; Markdown with GFM tables, task lists and syntax highlighting; scheduled publishing, revisions and autosave
- Reading experience: auto-generated table of contents, reading progress, previous / next post, one-click code copy, click-to-zoom images
- Full-text search with highlighted matched snippets and category facets
- Comments with moderation, community Q&A, members, notifications and private messages
- Storefront: products, cart, orders and coupons, with manual payment confirmation and CSV export
- Admin: media library with WebP conversion, global search, dark mode, site settings, backups (local, S3, WebDAV)
- Install wizard, one-command upgrades with automatic backup, Chinese and English UI
- Production databases: MySQL / MariaDB and PostgreSQL; SQLite is kept for local builds, tests and legacy sites only

Quick start, configuration and deployment are documented below in Chinese; the commands, environment variables and paths are language-neutral. See [docs/](docs/) for details, [CONTRIBUTING.md](CONTRIBUTING.md) to contribute, and [SECURITY.md](SECURITY.md) to report a vulnerability privately.

MIT licensed.

</details>

[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)
[![Go](https://img.shields.io/badge/Go-1.27.4-00ADD8?logo=go&logoColor=white)](go.mod)
[![Docker](https://img.shields.io/badge/ghcr.io-makessr%2Fgo--cms-2496ED?logo=docker&logoColor=white)](https://github.com/makessr/go-cms/pkgs/container/go-cms)

## 截图

| 前台首页 | 文章页（目录 / 点击放大） |
| --- | --- |
| ![首页](docs/screenshots/home.png) | ![文章页](docs/screenshots/post.png) |

| 搜索结果（按分类收窄） | 商城 |
| --- | --- |
| ![搜索](docs/screenshots/search.png) | ![商城](docs/screenshots/shop.png) |

| 后台（暗色） | 移动端 |
| --- | --- |
| ![后台](docs/screenshots/admin.png) | ![移动端](docs/screenshots/mobile.png) |

安装向导：

![安装向导](docs/screenshots/install.png)

> 截图为 1.5.1 版本：安装向导只提供 MySQL / MariaDB 与 PostgreSQL，SQLite 仅用于本地构建、测试与旧站兼容。

## 特性

### 内容管理

- 文章与页面：草稿 / 已发布 / 回收站，定时发布、摘要、特色图片、父子分类、标签、批量操作
- 阅读体验：正文自动生成目录（至少 3 个小标题才出现，可折叠）、顶部阅读进度条、上一篇 / 下一篇、代码块一键复制、正文图片点击放大（支持方向键翻图）
- 搜索：结果围绕命中词截取摘要并高亮，可按分类收窄
- 相关阅读：优先同分类、其次同标签，不足再按最新补齐
- 标签：首页、文章页与分类归档右栏展示热门标签，可在后台「侧栏模块」里排序或关闭；`/tags` 汇总全部标签与文章数
- 两种编辑器：Markdown（工具栏、实时预览）与富文本（保存前做白名单清洗），编辑页可互相切换
- 版本历史与自动保存：手动保存 / 恢复前各留快照，编辑停顿 3 秒自动写草稿，不覆盖正文
- 评论：待审核 / 已批准 / 垃圾 / 回收站，蜜罐防机器人，可关闭全站评论或强制审核
- 外观：三套内置主题、主色与圆角、页面宽度、Logo 与 favicon、菜单与侧栏小部件、首页幻灯片、站点公告
- 固定链接前缀、SEO 标题 / 描述 / 分享图 / 规范链接、sitemap.xml、robots.txt、RSS 2.0、JSON-LD
- 后台全局搜索：顶栏搜索框一次查文章、页面、订单、商品、用户、媒体与评论，每类展示前 8 条并给出总数，直达对应编辑页
- 邮件模板：通知汇总、测试邮件、验证码邮件与异地登录提醒都可在「设置 → 邮件」自定义主题 / 纯文本 / HTML（支持 `{code}`、`{name}`、`{ip}` 等占位符），留空用内置文案；每组模板都带「预览」（用示例数据渲染当前未保存内容）与「发送测试」（可指定收件邮箱，留空发给管理员邮箱）按钮

### 社区（BBS）

- 提问 / 回答 / 评论 / 采纳，关注问题、@ 提醒、站内通知与私信（含拉黑）；评论审核、举报处理与订单状态也会推送站内通知
- 举报与审核队列：问题、回答、评论都可举报；开启审核后先审后发，作者可对拒绝结果提交一次申诉
- 敏感词：普通词按字面匹配，`re:` 开头按正则，支持白名单、等长打码或拒绝提交，命中记录可导出 CSV
- 贡献榜按「问题 ×2 + 回答 + 采纳 ×5」计分，成员资料页展示统计与最近内容

### 商城与支付

- 商品、购物车、多商品订单：下单在事务里逐行校验上架与库存，条件扣减，任一行失败整单回滚
- 运费与优惠券：满额免运费；固定金额券与百分比券，可设最低金额、次数上限、有效期
- 订单状态单向流转（待处理 → 已付款 → 已发货 → 已完成），支持订单级全额 / 部分退款与可选库存回补
- 前台订单中心：按状态筛选 / 分页，未付款订单可自助取消（自动退回库存与优惠券），已付款及之后可提交退款申请，由站长在后台人工处理
- 物流跟踪：后台发货时登记快递公司与运单号（可从常见快递里选），买家订单详情直接显示；运单号填错可随时改，首次发货时间保留
- 在线支付：易支付（彩虹通用协议）与虎皮椒，回调先验签、再比金额、最后幂等更新
- 退款流程为本站记账 + 管理员到商户后台人工操作，不调用渠道退款 API
- 后台订单支持按状态、关键词（订单号 / 买家 / 电话 / 商品）与下单日期区间筛选，CSV 导出沿用当前筛选，含物流与退款申请信息；订单详情可打开收据页，浏览器打印或另存 PDF 用于记账 / 报销
- 后台订单 CSV 与按天对账，关闭商城后前台相关页面统一返回 404

### 媒体与存储

- 上传即转 WebP（保留透明通道、按 EXIF 摆正），自动生成 480px 缩略图，单文件上限 10 MB
- 媒体库：按文件名搜索、按图片 / 文档类型筛选；批量删除、替换文件（地址不变）、图片在线旋转 / 缩放（覆盖原文件）、编辑器内上传与「从媒体库选择」
- 存储可切本地磁盘、S3 兼容（Cloudflare R2 / 腾讯 COS / MinIO / AWS S3）、阿里云 OSS、七牛云 Kodo；切换后可一键把旧文件迁移到当前存储

### 搜索

- MySQL / PostgreSQL（生产部署）使用 `LIKE`；SQLite（仅本地构建、测试与旧站兼容）上使用 FTS5 trigram 索引（文章 + 社区问题），3 个字及以上走索引，1–2 个字或含空白回退 `LIKE`
- 索引随内容增删改自动同步，`gocms reindex` 可重建（只对 SQLite FTS5 生效）；MySQL / PostgreSQL 会提示无需重建
- 搜索短词、特殊字符都做了转义，不会因为输入 `%` 或 `_` 把全表捞出来
- 可选接入外部 Meilisearch：后台「设置 → 搜索」启用并填写服务地址与 API Key 后，文章与社区问答搜索改走 Meilisearch，索引随内容增删改同步；`gocms reindex-search` 或设置页「重建搜索索引」按钮可全量重建。不装不影响任何功能，服务不可达时自动回退内置搜索，详见 [docs/DEPLOY.md](docs/DEPLOY.md) 第 9 节

### 备份与运维

- 备份：后台一键或定时执行；生产数据库 MySQL / PostgreSQL 生成逻辑备份（`dump.sql`），SQLite（仅本地/测试/旧站）用 `VACUUM INTO` 生成快照，统一打包成 zip
- 加密：设置口令后备份加密为 AES-256-GCM（`GCMSENC1` 格式，流式分块），恢复与校验自动解密
- 异地：可复制到第二块盘 / UNC 目录，或流式上传到 S3 协议的私有桶，上传成功后才裁剪本地旧包
- 校验与告警：备份后立即校验完整性，失败可 POST 到 `CMS_ALERT_WEBHOOK`
- 升级：启动时若版本变化先自动备份，`schema_migrations` 台账 + `gocms migrate` 预检，schema 降级保护
- 观测：内置请求数、状态码分布、P95 延迟与最近 5xx 明细（`/admin/metrics`、`/healthz`），每个请求带 `X-Request-ID`

### 账号安全

- 两步验证：TOTP（Google Authenticator、1Password 等），后台与前台登录都可开启；后台个人资料页与前台「安全设置」页直接显示二维码，扫码即可添加，验证码校验通过后才建立会话，临时登录令牌 5 分钟过期
- 两步登录提示：开启后密码通过先停在「第 2 步 / 共 2 步」页面再输入验证码，页面明确区分用户名密码与验证码两个阶段；未开启两步验证的管理员会在仪表盘看到开启提醒，用户列表也能看到每个账号的开启状态
- 恢复码：开启两步验证后可生成 10 个一次性恢复码，库里只存 SHA-256 哈希；验证器丢失时在登录第二步用恢复码代替动态码，用过的码立即作废，关闭两步验证时清空
- 备用邮箱：验证后可在验证器丢失时把登录验证码发到备用邮箱；设置、修改、清除都需当前密码，修改后需重新验证
- 前台安全设置：成员登录后在 `/settings/security` 管理备用邮箱、开关两步验证、生成恢复码，并查看最近 10 条登录记录（时间、方式、IP、结果）
- 会员头像：任何注册会员登录后都能在 `/settings/profile` 上传或移除头像，支持 JPG / PNG / GIF / WebP（最大 10MB，上传后自动转 WebP），头像显示在个人主页、评论和社区；上传失败时保留原头像
- 异地登录告警：新 IP 登录成功后写一条「安全」站内通知并给账号邮箱发提醒邮件；同一 IP 不重复告警，首次登录无基线不告警
- 登录审计：密码与验证码两个阶段都记录账号、IP、客户端与结果，后台「登录审计」可按成功 / 失败筛选、分页查看
- 登录限流：真实客户端 IP + 账号维度双层计数（10 次 / 15 分钟），可信反向代理可在后台设置，默认只信任本机，伪造 `X-Forwarded-For` 无法换桶

### 部署

- 单二进制、无 CGO、无前端构建，同时产出 Windows amd64、Linux amd64 / arm64
- 生产数据库二选一：MySQL / MariaDB、PostgreSQL（安装向导只提供这两种，默认 MySQL）；SQLite 仅用于本地构建、测试与旧站兼容
- 提供两份 Docker Compose 配置：默认 `docker-compose.yml`（GoCMS + MySQL 8.4）与 `docker-compose.postgres.yml`（GoCMS + PostgreSQL 16）
- 支持 systemd、Windows 服务、Nginx 反向代理与 Docker Compose
- 后台与前台均支持中 / 英界面切换，前后台都带亮 / 暗色主题（共用偏好，首次跟随系统）

### 性能

- 内置轻量压测工具 [`tools/perf-load`](tools/perf-load/main.go)（仅 Go 标准库），方法与完整数据见 [docs/PERF-REPORT.md](docs/PERF-REPORT.md)
- 本机 6 核 12 线程实测单进程峰值：MySQL / PostgreSQL 下首页、文章页约 **800–900 RPS**（并发 32–64），搜索约 **260–420 RPS**，`/healthz` 与静态资源约 **5.3–5.6k RPS**；SQLite 约 **430–460 RPS**（单连接串行）
- MySQL 连接串自动启用参数插值（`interpolateParams=true`，未显式指定时），省掉每条 SQL 的服务端预编译往返；本机 Docker 环境下首页 / 文章页 RPS 因此提升 18–26 倍
- 生产高并发建议 MySQL / PostgreSQL + 页面级缓存或 CDN（见 [docs/DEPLOY.md](docs/DEPLOY.md) 第 7 节），SQLite 仅用于本地、测试与旧站

## 快速开始

### 方式一：Docker Compose（推荐）

```bash
git clone https://github.com/makessr/go-cms
cd go-cms
cp .env.example .env     # 可选；两份 compose 都已带默认值
docker compose up -d     # GoCMS + MySQL 8.4
```

打开 <http://localhost:8080> 即为已安装的站点。首次启动会自动建库、迁移并写入 `.env` 里的管理员（`CMS_ADMIN_USER` / `CMS_ADMIN_PASS` / `CMS_ADMIN_EMAIL`，默认 `admin` / `admin123` / `admin@example.com`）；登录后请立刻在「个人资料」里改密码并开启两步验证。后台地址是 <http://localhost:8080/admin>。

数据库账号密码同样来自 `.env`（`CMS_DB_USER` / `CMS_DB_PASSWORD` / `CMS_DB_NAME` 默认都是 `gocms`，MySQL root 默认密码 `gocms-root`），**正式上线前请改成强密码**。数据持久化在两个卷里：`gocms-data`（`/app/data`，含上传文件、`config.json` 与本地备份）和 `mysql-data`（MySQL 数据）；升级镜像不会丢数据。

改用 PostgreSQL 16：

```bash
docker compose down      # 两份 compose 共用项目名与 gocms-data 卷，切换前必须先停掉 MySQL 这一套
docker compose -f docker-compose.postgres.yml up -d
```

PostgreSQL 的数据在 `postgres-data` 卷，库/用户/密码默认同样是 `gocms`。`CMS_DB_DRIVER` 与 DSN 已在两份 compose 里配好；想走安装向导，把对应 compose 里的 `CMS_DB_DRIVER` / `CMS_DB_DSN` 两行删掉再启动（向导只提供 MySQL / MariaDB 与 PostgreSQL，不再显示 SQLite 选项）。

单独 `docker run ghcr.io/makessr/go-cms:latest` 时容器里没有数据库，需要用 `CMS_DB_DRIVER` / `CMS_DB_DSN` 指向外部 MySQL / PostgreSQL，或仅用于本地/旧站的 SQLite；生产部署请直接用上面的 compose 或第 5 节的 MySQL / PostgreSQL 路径。

### 方式二：下载发布包

在 [GitHub Releases](https://github.com/makessr/go-cms/releases) 下载对应平台的包，并用同目录的 `SHA256SUMS` 核对校验和：

- Windows：解压 `gocms-windows-amd64.zip`，双击 `gocms.exe`（或在 PowerShell 里执行 `.\gocms.exe`）
- Linux（amd64 / arm64）：解压 `gocms-linux-*.tar.gz`，进入目录执行 `./gocms`

运行时的当前工作目录必须是解压出来的产物根目录（模板、静态资源、主题都在里面），数据默认写在同目录的 `data/`。

### 方式三：从源码运行

需要 Go 1.27.4 或更高版本（见 `go.mod`）：

```bash
git clone https://github.com/makessr/go-cms
cd go-cms
go run .
```

打开 <http://localhost:8080> 进入安装向导，选择 MySQL / PostgreSQL 并填写连接参数（可先「测试连接」）。

本地开发/测试也可以用 SQLite（**不用于生产**）：显式指定驱动与文件路径即可，或在 `data/config.json` 写入 `{"driver":"sqlite","dsn":"data/cms.db"}`；已存在 `data/cms.db` 的老站点即使没有 `config.json` 也会自动按 SQLite 启动。环境变量优先于 `data/config.json`：

```bash
CMS_DB_DRIVER=sqlite CMS_DB_DSN=data/cms.db go run .
```

连接 MySQL / PostgreSQL 时（生产只支持这两种；建库 SQL 与 DSN 细节见 [docs/DEPLOY.md](docs/DEPLOY.md) 第 5 节）：

```bash
CMS_DB_DRIVER=mysql CMS_DB_DSN='gocms:强密码@tcp(127.0.0.1:3306)/gocms?charset=utf8mb4&parseTime=True&loc=Local' go run .
CMS_DB_DRIVER=postgres CMS_DB_DSN='host=127.0.0.1 port=5432 user=gocms password=强密码 dbname=gocms sslmode=disable' go run .
```

首次初始化会按 `CMS_ADMIN_USER` / `CMS_ADMIN_PASS` / `CMS_ADMIN_EMAIL` 创建管理员（默认 `admin` / `admin123` / `admin@example.com`）。

## 环境变量

| 变量 | 默认值 | 说明 |
| --- | --- | --- |
| `CMS_ADDR` | `:8080` | 监听地址，例如 `127.0.0.1:8080` |
| `CMS_DATA_DIR` | `data` | 数据目录：上传文件、`config.json`、备份（本地 SQLite 兼容模式下还有 `cms.db`） |
| `CMS_DB_DRIVER` | 空 | 生产只支持 `mysql` / `postgres`；`sqlite` 仅本地构建、测试与旧站兼容。留空读 `data/config.json`，都没有则进安装向导 |
| `CMS_DB_DSN` | 空 | 连接串：MySQL 如 `gocms:强密码@tcp(127.0.0.1:3306)/gocms?charset=utf8mb4&parseTime=True&loc=Local`；PostgreSQL 如 `host=127.0.0.1 port=5432 user=gocms password=强密码 dbname=gocms sslmode=disable`；SQLite 本地写文件路径（如 `data/cms.db`） |
| `CMS_BASE_URL` | 空 | 站点对外地址，用于 RSS 等绝对链接；留空按请求 Host 推断 |
| `CMS_ADMIN_USER` | `admin` | 首次初始化时创建的管理员用户名 |
| `CMS_ADMIN_PASS` | `admin123` | 首次初始化时的管理员密码 |
| `CMS_ADMIN_EMAIL` | `admin@example.com` | 首次初始化时的管理员邮箱 |
| `CMS_DEBUG` | 空 | 设为 `1` 打开 Gin 调试模式 |

完整清单（备份、对象存储、支付、邮件、告警等）见 [docs/DEPLOY.md](docs/DEPLOY.md)。

使用 Docker Compose 时还会读取 `.env` 里的 `CMS_DB_USER` / `CMS_DB_PASSWORD` / `CMS_DB_NAME`（默认 `gocms`）与 `MYSQL_ROOT_PASSWORD`（默认 `gocms-root`），见 `.env.example`。

## 文档

| 文档 | 内容 |
| --- | --- |
| [docs/DEPLOY.md](docs/DEPLOY.md) | 部署手册：Docker Compose（MySQL / PostgreSQL）、二进制包、systemd、Nginx、备份与升级 |
| [docs/CREDENTIALS.md](docs/CREDENTIALS.md) | 外部凭据准备：在线支付、对象存储、备份上传、邮件 |
| [docs/CHANGELOG.md](docs/CHANGELOG.md) | 变更与实测记录：每个版本做了什么、怎么验证的 |
| [docs/PERF-REPORT.md](docs/PERF-REPORT.md) | 性能压测报告：SQLite / MySQL / PostgreSQL 单进程吞吐、延迟与容量解读 |
| [SECURITY.md](SECURITY.md) | 安全问题怎么报、支持哪些版本 |
| [CONTRIBUTING.md](CONTRIBUTING.md) | 本地开发、测试与提交约定 |

## 开发

```bash
go test ./...                       # 单元测试用临时 SQLite；MySQL / PostgreSQL 集成测试按环境变量门控
pwsh -File scripts/build.ps1        # Windows：产出三平台目录与压缩包
bash scripts/build.sh               # Linux / macOS：同上
```

压测用同仓库的 `tools/perf-load`（用法与基线与 [docs/PERF-REPORT.md](docs/PERF-REPORT.md) 一致）：

```bash
go run ./tools/perf-load -base http://127.0.0.1:8080 -c 32 -d 8s / /archives/go "/search?q=Go"
```

单元测试与默认的 `go test ./...` 使用临时 SQLite，不需要外部数据库。MySQL / PostgreSQL 集成测试默认跳过，配上 DSN 后才会执行；CI 的 `integration-mysql` / `integration-postgres` 两个作业会分别起 MySQL 8.4 与 PostgreSQL 16 服务自动运行：

```bash
CMS_TEST_MYSQL_DSN='gocms:gocms@tcp(127.0.0.1:3306)/gocms_it?charset=utf8mb4&parseTime=True&loc=Local' \
  go test ./internal/cms -run 'TestDatabaseDialect|TestLogicalBackupRoundTrip|TestAcquireBackupLockCrossProcess' -count=1 -v

CMS_TEST_PG_DSN='host=127.0.0.1 port=5432 user=gocms password=gocms dbname=gocms_it sslmode=disable' \
  go test ./internal/cms -run 'TestDatabaseDialect|TestLogicalBackupRoundTrip|TestAcquireBackupLockCrossProcess' -count=1 -v
```

数据库建库、DSN、备份恢复与集成测试说明见 [docs/DEPLOY.md](docs/DEPLOY.md) 第 5、10 节与 [CONTRIBUTING.md](CONTRIBUTING.md)。

三个运维子命令：

- `gocms migrate`：执行尚未应用的数据库迁移并打印 `schema_migrations` 台账，适合在升级停服窗口先跑一遍
- `gocms reindex`：重建 SQLite 的 FTS5 搜索索引（仅 SQLite 本地/测试/旧站；索引损坏或手工改过表结构时使用；MySQL / PostgreSQL 搜索走 `LIKE`，会提示无需重建）
- `gocms reindex-search`：全量重建外部搜索（Meilisearch）索引，把已发布文章与问答推入 Meilisearch；需先在后台「设置 → 搜索」启用并保存配置，未配置时会中文提示并以退出码 1 结束（配置与限制见 [docs/DEPLOY.md](docs/DEPLOY.md) 第 9 节）

## 许可证

[MIT](LICENSE)

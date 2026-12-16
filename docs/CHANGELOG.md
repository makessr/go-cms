# 变更与实测记录

用 Go 实现的 WordPress 风格内容管理系统：自带管理后台（文章 / 页面 / 媒体 / 评论 / 分类标签 / 用户 / 设置）和一套轻量前台主题，单二进制运行、无需前端构建。

## 版本 1.6.0（2026-12-16）

- **MySQL 连接自动启用参数插值**：`internal/cms/db.go` 新增 `mysqlDSN`，对未显式指定 `interpolateParams` 的 MySQL DSN 自动追加 `interpolateParams=true`（已显式指定则保持原值）。`go-sql-driver/mysql` 默认的服务端预编译在本机 Docker Desktop 环境下每次往返约 44ms，导致 1.5.1 的 MySQL 首页 / 文章页只有 35–45 RPS；开启参数插值后单请求从 0.4–1 秒降到 10–40ms，RPS 提升 18–26 倍（首页 44.5 → 806.6、文章 33.5 → 878.5 @ 并发 32），与 PostgreSQL 持平。
- **修复 MySQL 搜索 500（`LIKE ... ESCAPE '\'` 非法）**：`internal/cms/public.go` 将 `LIKE` 转义字符统一改为 `!`（`likeEscapeChar` / `escapeLike` / `likePattern` / 新增 `likeAny`），后台文章、媒体、评论、订单、报表及全局搜索等 10 处 `LIKE` 调用全部同步；`%`、`_`、`!` 在 SQLite / MySQL / PostgreSQL 上均按字面匹配。1.5.1 的 MySQL `/search?q=Go` 全部 500，修复后 200 且并发 32 时 417.9 RPS。
- **压测工具**：新增 [`tools/perf-load`](../tools/perf-load/main.go)（仅 Go 标准库，支持 `-base` / `-c` / `-d` / `-warmup` / `-timeout`，输出 RPS、成功失败、p50/p90/p95/p99/max 与状态码分布）。
- **性能实测报告**：新增 [`docs/PERF-REPORT.md`](PERF-REPORT.md)，在同一台机器、同一份演示站数据（420 篇文章、13 条问答、4 条评论、4 件商品、4 个订单）上对比 SQLite / MySQL 8.4 / PostgreSQL 16。单进程峰值：MySQL / PostgreSQL 首页、文章页约 800–900 RPS（并发 32–64），搜索 260–420 RPS，`/healthz` 约 5.3–5.9k RPS，静态资源约 5.5k RPS；SQLite 约 430–460 RPS（单连接串行）；峰值约用 3–3.7 核。报告含 1.5.1 对比、MySQL 预编译往返定位过程、容量换算与局限说明。
- **测试**：`db_test.go` 新增 `TestMysqlDSNInterpolateParams`（6 用例）；`public_search_test.go` 新增 `TestEscapeLikeHelpers` / `TestLikeEscapeMatchesLiterals`；`dialect_integration_test.go` 新增 `checkLikeEscapeDialect`，MySQL 8.4 与 PostgreSQL 16 集成测试均通过；全量 `go test ./... -count=1` 通过（214.8s）。
- **文档**：`README.md` 新增「性能」章节与压测用法，文档表加入 `docs/PERF-REPORT.md`。

## 版本 1.5.1（2026-12-15）

- **后台表格溢出修复**：`static/admin.css` 中 `.admin-content .table { min-width: 680px; }` 的保底宽度收窄为只作用于 `.card-flush` 与 `.table-responsive` 滚动容器内的表格；仪表盘「最近文章」与报表页 `grid-2` 卡片内的表格不再撑出卡片（此前右侧「状态 / 更新时间」两列会被相邻卡片遮住，1440px 下实测表格右界由 973px 回到卡片内）。
- **截图重拍**：`docs/screenshots/` 14 张截图按 1.5.1 重新生成（20 篇已发布文章、4 条评论；安装向导只显示 MySQL / MariaDB 与 PostgreSQL；后台暗色仪表盘为修复后效果；订单、商城、搜索、移动端同步更新）；`README.md` 中截图版本说明改为 1.5.1。
- **清理**：删除仓库内 `.tmp` 临时目录（约 2 GB 构建/截图/旧进程残留）与根目录遗留的 smoke 测试库 `cms.db*`。

## 版本 1.5.0（2026-12-14）

- **SQLite 收缩为本地构建、测试与旧站兼容**：产品与部署侧只交付 MySQL / MariaDB 与 PostgreSQL，SQLite 仅保留给本地构建、`go test ./...` 临时库与已有 `data/cms.db` 的旧站兼容，不用于生产；`buildDSN` / `openDB` 的 sqlite 分支与显式 `CMS_DB_DRIVER=sqlite` 仍保留。FTS5 全文索引仅 SQLite（本地/测试/旧站）可用，MySQL / PostgreSQL 搜索走 `LIKE`；`gocms reindex` 在非 SQLite 上提示无需重建。
- **安装向导只提供 MySQL / MariaDB 与 PostgreSQL**：`/install` 移除 SQLite 选项与字段，默认 MySQL `127.0.0.1:3306`（root/gocms）；直接提交 `driver=sqlite` 会被拒绝并提示「请选择支持的数据库类型」；默认连接参数与安装校验已补测试（`internal/cms/install_db_test.go`）。
- **Docker Compose 双数据库**：`docker-compose.yml` 改为 `gocms` + `mysql:8.4`（默认 `gocms` 库/用户/密码、root 默认 `gocms-root`、healthcheck、`mysql-data` 卷）；新增 `docker-compose.postgres.yml` 为 `gocms` + `postgres:16-alpine`（`postgres-data` 卷）。两份 compose 共用项目名与 `gocms-data` 卷，切换前需先 `docker compose down`；`.env.example` 新增 `CMS_DB_USER` / `CMS_DB_PASSWORD` / `CMS_DB_NAME` / `MYSQL_ROOT_PASSWORD`（默认 `gocms` / `gocms` / `gocms` / `gocms-root`）。
- **CI 外置数据库集成测试**：原 `go` 作业保留并更名为「gofmt + vet + build + test（SQLite 单元测试）」；新增 `integration-mysql`（`mysql:8.4`，`gocms_it` 库）与 `integration-postgres`（`postgres:16-alpine`，`gocms_it` 库）两个作业，通过 `CMS_TEST_MYSQL_DSN` / `CMS_TEST_PG_DSN` 运行 `TestDatabaseDialect`、`TestLogicalBackupRoundTrip`、`TestAcquireBackupLockCrossProcess`。
- **实测**：本机 Docker 上 MySQL 8.4 与 PostgreSQL 16 下上述三个集成用例全部通过（MySQL 约 20–30 秒，PostgreSQL 约 1–3 秒）；两份 compose 通过 `docker compose config -q` 校验；安装向导 3 个新用例通过。
- **文档同步**：`README.md`、`docs/DEPLOY.md`、`docs/CREDENTIALS.md`、`CONTRIBUTING.md`、`SECURITY.md`、`Agent.md` 与本文档统一为「生产 MySQL / PostgreSQL，SQLite 仅本地构建、测试与旧站兼容」；备份恢复演练脚本 `scripts/restore-drill.ps1/.sh` 明确只覆盖 SQLite（本地/测试/旧站），生产使用逻辑备份与 `gocms dump` / `gocms load`。

## 版本 1.4.0（2026-12-14）

- **在线支付双通道**：虎皮椒支付宝与微信改为两个独立通道配置（各自网关、APPID、APPSECRET），订单按支付渠道发起、回调按渠道验签；旧版单组配置仍兼容为默认通道。真实网关的 40029 仍取决于商户后台微信 appid 绑定，本站只能把网关错误原样展示；支付宝通道已有真实商户联调记录。
- **可选外部搜索 Meilisearch**：后台「设置 → 搜索」可切换 `builtin` / `meilisearch`，配置地址、API Key 与前缀；已发布文章与开放问答的增删改自动同步索引，`gocms reindex-search` 与设置页按钮全量重建，5 秒超时自动回退内置 FTS/LIKE；不新增依赖。真 Meilisearch v1.11 联调：420 篇文章与 13 条问答重建成功、搜索命中与停服回退均通过。
- **跨库迁移修复与实测**：修复 MySQL 严格模式下写零值过期时间的报错（`User.VerifyCodeExpiresAt` / `LoginCodeExpiresAt` 改可空指针），`gocms dump` 跳过无数据库列名的关联字段并兼容旧 dump 导入；`gocms reindex` 在 MySQL / PostgreSQL 不再因无 FTS5 失败（退出码 0）。Docker MySQL 8.0 与 PostgreSQL 16 实测 SQLite → 两库 `load --force` 38 表 1366 行成功、`migrate` 至 `schema_version=16`、实例启动与 `/healthz` 200。
- **真实浏览器回归**：Edge 158 headless 19 步 / 26 个页面状态通过，修复购物车移动端撑破与结算卡网格、文章封面裁切、后台移动端抽屉开关（`open`/`show` 类名不匹配）、前台首次访问跟随系统深色、侧栏二级菜单箭头嵌套与 `aria-expanded`、购物车按钮无障碍名称。

## 版本 1.3.0（2026-12-14）

- **权限与安全**：后台权限从"登录即可"改为分组矩阵（文章/评论/商城/订单/设置各自要求角色），作者角色不再能看订单与改商品；游客会话 cookie 标记 HttpOnly；支付回调缺少金额时不再跳过校验；备份口令从 SHA-256 单轮改为 PBKDF2-SHA256 10 万次（格式仍兼容旧备份）；上传按文件头校验扩展名并限制解压像素数；安装令牌只允许使用一次，安装完成后不可重跑。
- **配置可信代理**：新增 `trusted_proxies` 设置与校验，登录限流按真实客户端 IP 计；`SetTrustedProxies` 在启动时生效。
- **性能**：设置项按请求快照缓存（60 秒或保存后失效），移除每次请求 3–5 次全表读；文章浏览数改为内存累加批量落库；媒体缩略图按 URL 缓存 10 分钟；`media.url` 加索引；社区回答列表去掉逐条查询的 N+1；写操作缓存失效只在成功响应后触发；静态资源请求不再经过会话与用户预加载。
- **商城**：新增按地区与重量的运费模板（34 个省级地区、首重/续重、未命中回退全站运费），订单快照省份与计费重量；补齐订单发票页面与导出。
- **邮件**：退订页支持填写原因（迁移 15，历史退订幂等回填）；邮件模板变量在保存/预览/测试时校验，避免未知占位符静默替换为空。
- **跨库迁移**：新增 `gocms dump` / `gocms load`，把全库导出为与驱动无关的 JSON 并在另一数据库重放，用于 SQLite → MySQL/PostgreSQL；含敏感列（密码哈希、两步验证密钥），文件默认 0600。
- **运维文档**：补单实例部署约束、SQLite 表结构变更步骤、CDN 整页缓存按 Cookie 分键示例、备份桶生命周期、备份恢复演练脚本（`scripts/restore-drill.ps1/.sh`）。
- **前台**：修复移动端首页 hero 留白、购物车表格溢出、抽屉被箭头误关；深色模式去掉硬编码浅色块；补封面图尺寸与宽高比、图表/菜单的可访问性。
- **英文界面**：前台英文翻译补齐 106 个键，新增模板键完整性测试 `TestFrontENMatchesTemplates`。
- **测试**：新增权限矩阵、设置缓存、浏览数批量、上传文件头、运费计算、dump/load 往返、安装检查、恢复演练等回归用例；`go vet` 0 问题。

## 技术栈与选型

| 关注点 | 选择 | 说明 |
| --- | --- | --- |
| Web 框架 | [Gin](https://github.com/gin-gonic/gin) | Go 生态使用最广的 HTTP 框架，中间件、路由参数、表单绑定都成熟 |
| ORM | [GORM](https://gorm.io) | 自动建表、关联预加载，减少手写 SQL |
| 数据库 | MySQL / PostgreSQL（生产） | 安装向导与 compose 只提供这两种（默认 MySQL）；SQLite 仅本地构建、测试与旧站兼容，用纯 Go 驱动 [glebarez/sqlite](https://github.com/glebarez/sqlite)。MySQL 用 go-sql-driver/mysql，PostgreSQL 用 pgx，均**不需要 CGO** |
| 模板 | 标准库 `html/template` | 服务端渲染，无 Node/打包步骤 |
| Markdown | [goldmark](https://github.com/yuin/goldmark) | CommonMark + GFM 表格/删除线 |
| 富文本 HTML | 自研白名单清洗（golang.org/x/net/html） | 只放行排版标签，脚本 / 事件属性 / `javascript:` 一律剔除 |
| 图片转码 | [gen2brain/webp](https://github.com/gen2brain/webp) | libwebp 转译为纯 Go，免 CGO；上传即转 WebP |
| 对象存储 | 标准库手写 S3 SigV4 / 阿里云 OSS V1 / 七牛上传凭证 | 不引入云厂商 SDK：本地磁盘、Cloudflare R2、腾讯 COS、MinIO、AWS S3、阿里云 OSS、七牛云 Kodo 共用一套 `Storage` 接口 |
| 社区 | 自建 BBS（问题 / 回答 / 评论 / 标签 / 敏感词 / 排行） | 复用现有用户、会话、闪存与 CSRF，不引入论坛框架 |
| IP 归属地 | [ip2region](https://github.com/lionsoul2014/ip2region) + 离线 `assets/ip2region_v4.xdb` | 纯 Go 查询，不调外部 API；库缺失时自动降级为不显示归属地 |
| 密码 | `golang.org/x/crypto/bcrypt` | 只存哈希 |
| 前端 | 原生 CSS + 少量原生 JS | 无构建步骤；前台主题支持亮色 / 暗色，编辑器后续可直接替换 |

之所以不用 Hugo/GoHugo 那类静态生成器，是因为目标是「像 WordPress 一样在线管理内容」；也不用 Next.js 等前后端分离方案，是为了保持单进程部署、极简运维。

## 快速开始

```powershell
cd gocms
go run .
```

打开 <http://localhost:8080>，后台在 <http://localhost:8080/admin>。

全新数据目录首次启动会进入安装向导，选择 MySQL / MariaDB 或 PostgreSQL 并填写连接参数。本地开发/测试也可以用 SQLite（**不用于生产**）：

```powershell
$env:CMS_DB_DRIVER='sqlite'; $env:CMS_DB_DSN='data/cms.db'
go run .
```

首次初始化会创建数据库、示例内容和管理员：

- 用户名：`admin`
- 密码：`admin123`

> 登录后请立刻在「个人资料」里改密码。

### 打包与部署

```powershell
pwsh -NoProfile -ExecutionPolicy Bypass -File scripts/build.ps1      # Windows
bash scripts/build.sh                                                # Linux / macOS
```

产出 `dist/gocms-<os>-<arch>/`（含模板、静态资源、主题、`assets/`、空的 `data/uploads/`）和对应压缩包，默认 `windows/amd64`、`linux/amd64`、`linux/arm64`。数据库选型、Nginx、systemd、备份与上线清单见 [DEPLOY.md](DEPLOY.md)。

### 环境变量

| 变量 | 默认值 | 说明 |
| --- | --- | --- |
| `CMS_ADDR` | `:8080` | 监听地址，例如 `127.0.0.1:9000` |
| `CMS_DATA_DIR` | `data` | 数据目录（上传文件 + config.json；本地 SQLite 兼容模式下还有数据库文件） |
| `CMS_DB_DRIVER` | 空 | 生产只支持 `mysql` / `postgres`；`sqlite` 仅本地构建、测试与旧站兼容。留空时读 `data/config.json`，都没有则进入安装向导 |
| `CMS_DB_DSN` | 空 | 数据库连接串（MySQL / PostgreSQL 的 DSN 示例见 [DEPLOY.md](DEPLOY.md) 第 5 节）；SQLite 本地写文件路径 |
| `CMS_SEED_DEMO` | 空 | 设为数字（如 `200`）时，启动后把 Markdown 教程示例文章补齐到该数量，已存在则跳过 |
| `CMS_DEBUG` | 空 | 设为 `1` 打开 Gin 调试模式 |
| `CMS_ADMIN_USER` | `admin` | 首次播种的管理员用户名 |
| `CMS_ADMIN_PASS` | `admin123` | 首次播种的管理员密码 |
| `CMS_ADMIN_EMAIL` | `admin@example.com` | 首次播种的管理员邮箱 |
| `CMS_BASE_URL` | 空 | 站点外部地址，用于 RSS 绝对链接；留空时用请求 Host |

生产环境示例：

```powershell
$env:CMS_ADDR='0.0.0.0:80'
$env:CMS_DATA_DIR='D:\gocms-data'
go run .
```

## 目录结构

```
main.go                     启动、优雅关闭
internal/cms/
  config.go                 配置与默认值
  models.go                 User/Session/Post/Category/Tag/Comment/Media/Setting/MenuItem/Question 等
  app.go                    依赖装配、自动迁移、首次播种（含默认菜单）、站点设置
  router.go                 路由表
  render.go                 模板加载、内置函数、CSRF、Flash、分页
  auth.go                   会话、登录限流、权限校验
  helpers.go                slug、标签解析、Markdown 去格式、上传与存储写入
  imageconv.go              图片解码、EXIF 方向修正、WebP 转码
  storage.go                存储抽象：本地磁盘 / S3 协议 / 阿里云 OSS / 七牛云
  forum_models.go           社区模型：Question/Answer/ForumComment/ForumTag/SensitiveWord/AuthorRank
  forum.go                  社区服务层：过滤条件、标签统计、贡献榜、注册统计、敏感词匹配
  forum_public.go           前台社区：列表/详情/提问/回答/评论/采纳/标签/排行/注册与登录
  forum_admin.go            后台社区：问题、回答、评论、标签、敏感词
  forum_moderation.go       社区审核：待审队列、批准 / 拒绝、作者申诉与「我的内容」
  geo.go                    IP 归属地：ip2region 查询、内网判断、地区名收敛
  geo_seo.go                GEO：JSON-LD、llms.txt、robots.txt、sitemap.xml
  admin_posts.go            后台文章 / 页面
  admin_content.go          后台媒体 / 评论 / 分类 / 标签
  admin_menus.go            后台外观 → 菜单（侧栏导航项）
  admin_themes.go           后台外观 → 主题（切换主题包、主色 / 圆角 / 宽度）
  admin_system.go           后台仪表盘 / 用户 / 设置 / 个人资料
  shop.go                   商城：商品与订单模型、前台下单、后台订单处理
  coupons.go                优惠券：模型、金额计算、占用/退回、后台增删改
  public.go                 前台列表、详情、归档、搜索、评论、RSS
templates/
  partials.html             flash、分页片段
  admin/                    后台布局与页面
  front/                    前台布局与页面
static/                     admin.css / admin.js / front.css / front.js
themes/                     可切换主题包（<名称>/theme.json + static/theme.css + 可选 templates/）
scripts/                    构建脚本：build.ps1（Windows）/ build.sh（Linux、macOS）
DEPLOY.md              部署手册：反向代理、systemd、数据库、备份、安全清单
docs/CREDENTIALS.md         支付/对象存储/AI 审核等需外部凭据能力的准备与验收清单
screenshots/           前台真实渲染截图
assets/ip2region_v4.xdb     离线 IP 归属地库（11 MB）
data/                       运行时生成：uploads/、config.json（本地 SQLite 兼容模式下还有 cms.db）
```

## 功能对照

**安装与示例内容**

- 首次启动打开安装向导（`/install`）选择 **MySQL / MariaDB 或 PostgreSQL**，填写连接参数后可先「测试连接」再安装（SQLite 仅本地/旧站兼容，不再出现在向导里）
- 安装时写入 `data/config.json`（仅所有者可读），之后可用 `CMS_DB_DRIVER` / `CMS_DB_DSN` 覆盖
- 安装时可勾选生成 **200 篇 Markdown 教程示例文章**（可改数量或填 0）；每篇约 2500 字，含系列导航、语法示例、常见坑、FAQ
- 已安装的站点访问 `/install` 会跳回后台；只有 `data/cms.db` 的老站点自动按 SQLite 启动，不弹向导（本地/旧站兼容）
- 想补示例文章：`CMS_SEED_DEMO=200 go run .`，已存在的 slug 会跳过，可重复执行

**内容**

- 文章与页面（独立类型、固定链接 `/archives/:slug`、`/page/:slug`，前缀可改）
- 草稿 / 已发布 / 回收站，支持还原与永久删除；`published_at` 定时发布时间
- 摘要、特色图片、分类（支持父子层级）、标签（多对多）
- 批量操作：列表勾选后批量发布、转草稿、移入回收站、恢复、永久删除
- 版本历史：手动保存与恢复前各留一份快照（最近 60 条），可查看并一键恢复
- 自动保存：编辑已有文章时输入停止 3 秒或每 30 秒写一份自动草稿（不覆盖正文），页头徽章显示时间

**编辑器**

- 格式二选一：**Markdown** 或 **富文本**，编辑页可切换（Markdown → 富文本直接渲染，反向做基础转换）
- Markdown 工具栏、实时预览、`Ctrl/Cmd + S` 保存、标题自动生成 slug
- 富文本正文保存前走白名单清洗，只保留排版标签；脚本、事件属性、`javascript:` 链接被剔除
- 编辑器内上传：工具栏「图片 / 附件」、拖到编辑框、`Ctrl+V` 粘贴图片都会上传并插入正文

**媒体**

- 多文件上传（jpg / png / gif / webp / pdf，单文件 ≤10 MB），自动转 WebP（质量 82）、按 EXIF 摆正、保留透明通道
- 缩略图、尺寸、体积、复制地址、删除；支持勾选批量删除
- 「替换」：同类型替换后地址不变，类型变化才换新地址
- 「从媒体库选择」：编辑器弹窗分页挑图，可切换「仅图片」
- 存储可选本地磁盘或对象存储（R2 / COS / MinIO / S3 / OSS / 七牛），见[存储与上传](#存储与上传)

**评论**

- 前台评论表单（蜜罐防机器人），待审核 / 已批准 / 垃圾 / 回收站，后台一键处理
- 可关闭全站评论或强制审核

**社区（BBS）**

- 提问（标题 6–120 字、Markdown 正文、最多 5 个标签）、回答、评论、采纳（作者或管理员，一题一个）
- 列表支持最新 / 热门 / 待回答、关键词搜索、标签归档与分页；详情页含相关问题与采纳标记
- 关注问题：有新回答时给关注者发站内通知
- 举报：问题、回答、评论都可举报，后台「社区 → 举报」按状态处理
- 审核队列：开启设置「内容需要审核」后，新的提问、回答、评论先进入 `/admin/forum/moderation` 待审，通过后才在公开列表和详情显示；作者可在「我的内容」看到审核中 / 未通过状态并收到站内通知；被拒绝的内容可由作者提交一次申诉，后台可维持或撤销拒绝
- 私信：成员之间一对一消息，会话列表显示未读数，打开即已读
- 通知与 @ 提醒：回答、评论、采纳、@用户名 都会生成站内通知，顶栏铃铛显示未读数
- 敏感词：普通词按字面匹配，`re:` 开头按正则匹配（如 `re:1[3-9]\d{9}`），可设白名单；命中后替换为 `**` 或拒绝提交
- 贡献榜按「问题 ×2 + 回答 + 采纳 ×5」计分；后台可隐藏 / 关闭 / 删除内容，删除问题级联清理回答、评论与标签关联

**商城（购物车 + 多商品订单）**

- 商品：标题、slug、简介、Markdown / 富文本说明、价格（分）、库存（-1 表示不限量）、封面、实物 / 虚拟类型、上架 / 草稿、排序
- 前台 `/shop` 商品墙 + `/shop/:slug` 详情；登录后填数量与联系方式下单，实物必须填收货地址，虚拟商品不要求
- 购物车：`/cart` 可加购、改数量（单件上限 99，有限库存按库存封顶）、删除、一次结算多件商品；登录用户按 `user_id` 存，访客用 `cms_cart` Cookie 令牌存，登录 / 注册成功后自动把访客购物车合并进账号
- 多商品订单：`Order` 仍是金额汇总，商品逐行存在 `order_items`（标题与单价是下单快照）；下单在同一个事务里逐项校验上架与库存、条件扣库存、占用优惠券，任一行失败整单回滚
- 旧数据：`SchemaVersion` 升到 4；迁移后会把没有明细的旧订单按原 `product_id` / 数量补一行 `order_items`，商品已删除时保留订单里的标题与单价，回填幂等可重复执行
- 订单：下单走事务扣库存（`stock >= 数量` 才更新，卖完自动置「已售罄」）；状态为待处理 / 已付款 / 已发货 / 已完成 / 已退款 / 已取消，只能按单向流转推进（待处理→已付款/已取消，已付款→已发货/已退款，已发货→已完成/已退款，已完成→已退款），不能把已付款改回待处理
- 运费：设置 →「商城」可填运费与免运费门槛（都按元输入、按分存储）；订单商品金额（各行小计之和）达到门槛免运费，否则加收固定运费。默认都为 0，即包邮
- 优惠券：后台「商城 → 优惠券」新建固定金额券（按分）或百分比券，可设最低商品金额、使用次数上限、生效/失效时间与启用开关；前台下单页填优惠码，校验通过后在下单事务里占用一次，金额不足或次数用完都会整单回滚
- 金额明细：订单的 `Total = 各行小计之和 + 运费 - 优惠`，不会小于 0；前台订单详情、后台订单详情与 CSV 都分别列出商品金额 / 运费 / 优惠 / 实付 / 优惠码
- 买家 `/orders` 看自己的订单与进度条，只能看自己的订单（非本人且非编辑以上 → 404）；订单详情与后台详情按行展示多件商品
- 后台「商城 → 商品 / 订单 / 优惠券」：上下架、改价改库存、按状态筛选订单、写处理备注；优惠券的增删改（优惠码唯一）；退款必须填退款说明并二次确认，可填退款金额（留空=全额，支持部分退款），可勾选是否回补库存（未发货订单自动回补，已发货 / 已完成默认不回补），回补时按 `order_items` 每行的数量逐项加回；有订单（含明细里的商品）的商品删除时改为下架，不物理删除
- 在线支付：可接**易支付（彩虹通用协议）**或**虎皮椒**，后台填参数即启用；未配置时仍是线下付款，后台改状态推进流程
- 支付回调：验签 → 校验金额（以订单 `Total` 为准）→ 幂等更新（只对 `pending` 生效），重复通知不会重复发货，金额被改过直接拒绝

**成员与注册**

- 前台开放注册（用户名 3–20 位字母数字下划线、邮箱唯一、密码 ≥8 位），注册即登录
- 前台 `/login` 登录后停在社区；管理员登录后进后台，普通成员访问 `/admin` 返回 403
- 注册趋势（近 14 天）柱状图显示在仪表盘

**GEO 与 IP 归属地**

- 首页 `WebSite` + `SearchAction`、文章 `BlogPosting`、问题 `QAPage` 结构化数据
- `/llms.txt`、`/robots.txt`、`/sitemap.xml`
- 提问 / 回答 / 评论记录 IP，经 ip2region 换算成省份或国家显示；内网显示「内网」，库缺失时自动隐藏

**外观与设置**

- 主题系统：内置默认 / 午夜 / 纸张三套，可只覆盖 CSS 也可覆盖模板；主色、圆角全局生效，切换失败自动回退
- 站点 Logo 与图标：设置 →「站点 Logo 与图标」可上传 **站点 Logo** 与 **favicon**（未设置时用内置图标），前台左上角、后台侧栏与浏览器标签页同步生效
- 页面宽度：设置 →「阅读」可调前台内容区最大宽度（960–1600px，默认 **1200px**），窄屏自动收窄
- 菜单（外观 → 菜单）：增删改、图标、隐藏、新窗口、拖拽排序、两级子菜单
- 侧栏与导航开关：搜索框、分类列表可单独隐藏
- 侧栏小部件：四张卡片（站点概览 / 热门阅读 / 最新回复 / 订阅卡片）可单独开关、改标题与正文（HTML 白名单清洗），留空回落内置内容
- 侧栏方案：首页 / 文章页 / 独立页面 / 分类·标签·搜索 四类页面分别选择显示哪些模块，并各自排序（站点公告、站点概览、热门阅读、最新回复、订阅卡片）
- 首页幻灯片：设置 →「首页幻灯片」最多配三张（图片 + 标题 + 说明 + 链接），首页自动轮播（6 秒、左右按钮、圆点，悬停暂停）；一张都不配时显示原来的站点介绍卡片
- 站点公告：设置 →「站点公告」可改标题、正文（HTML 白名单清洗）与详情链接，显示在右侧栏最上方，关闭开关即隐藏
- 悬浮按钮：设置 →「悬浮按钮」最多三个自定义入口，前台右下角竖排显示（按钮上取文字首字，悬停看全称），另带「回到顶部」；小屏自动隐藏
- 站点设置：标题、描述、关键词、页脚、每页文章数、评论策略、固定链接前缀、默认分享图、社区开关、每页问题数、敏感词策略、文件存储（含测试连接）

**系统与安全**

- 用户与角色：管理员 / 编辑 / 作者 / 成员（作者只能管理自己的文章）
- 会话存库、可失效；登录失败限流（6 次 / 15 分钟）；首次登录提示改密
- 后台侧栏按「内容 / 社区 / 外观 / 结构 / 系统」分组，分组可折叠并记住状态，当前页所在分组自动展开
- 后台界面中 / 英切换（`internal/cms/i18n.go`），前台界面中 / 英切换（`internal/cms/front_i18n.go`）
- 缓存层：前台侧栏聚合数据缓存 30 秒，任何写请求立刻失效
- 静态资源带内容版本号（`?v=`）；后端渲染错误写日志，前端脚本异常在页面顶部提示
- bcrypt、CSRF double-submit、HttpOnly SameSite Cookie、上传扩展名与 MIME 双重校验、模板自动转义

**前台**

- 布局：居中容器三栏（左栏 240px + 正文 + 右栏 300px，窗口两侧留边距，不贴边）：左侧是容器内吸附的导航（品牌、搜索、菜单、常显分类、主题与语言开关、登录/注册），中间是顶部 hero + 单列大条目信息流，右侧是公告 / 概览 / 热门 / 回复 / 订阅小部件（由后台「侧栏方案」按页面类型决定，`body[data-aside="1"]`）；分享 / 回顶按钮固定在窗口右下角
- 卡片流：192×120 缩略图（无图时用首字渐变占位）、分类徽章、两行摘要、阅读 / 评论数、右对齐的相对时间，支持最新 / 热门
- 首页 hero、分类 / 标签归档、搜索、文章页、独立页面、404
- 首页信息流滚动到底自动加载下一页（键盘 / 按钮 / 分页三种兜底都在：`#feedMore` 按钮、底部 `pagination`，脚本失败时用手点或用底部分页）
- 文章页：作者与阅读信息、Markdown / 富文本正文、标签、相关阅读、评论
- 响应式（≤1024 左栏变抽屉、≤700 卡片缩略图缩小、≤480 单列）、亮 / 暗色切换、RSS 2.0

## 前台设计

视觉参考 <https://www.tenlonstudio.com/> 的「左侧固定导航 + 单列大条目信息流 + 大标题区块头 + 顶部 banner + 右侧 300px 小部件列」结构，用原生 CSS 重写，未引入任何 UI 框架；卡片圆角 18px、内边距 20px、缩略图 16:10、标题 16px/700、摘要 13px、区块标题 33px/750、双层柔和阴影，均取自参考站实测值。

![首页](screenshots/home.png)

![文章页](screenshots/post.png)

设计要点：

| 项目 | 取值 |
| --- | --- |
| 底色 / 卡片 | `#f4f7f9` / `#ffffff`（暗色 `#0d1117` / `#151b24`） |
| 主色 / 辅助色 | `#3a6df0`（暗色 `#6d8dff`）/ 成功 `#12b76a`、警示 `#f79009`、危险 `#e5484d` |
| 圆角 | 卡片 14px、缩略图 12px、左栏激活项 12px、按钮胶囊 |
| 字体 | 正文 `-apple-system / Segoe UI / PingFang SC / Microsoft YaHei`，代码 `Consolas` |
| 交互 | 卡片 hover 加深阴影（不再位移），左栏激活项蓝底白字，锚点平滑滚动（尊重 `prefers-reduced-motion`） |

暗色模式与窄屏效果：

![暗色模式](screenshots/home-dark.png)

![移动端](screenshots/mobile.png)

## 社区互动

| 能力 | 说明 |
| --- | --- |
| 通知 | 回答、评论、@ 提醒、回答被采纳、私信、举报处理、评论审核结果与订单状态都会生成通知；前台侧栏「通知」与后台顶栏均显示未读数，打开通知中心即自动标记已读（页面保留本次的未读高亮），也可点「全部标记已读」手动清空 |
| @ 提醒 | 在提问、回答、评论正文里写 `@用户名`，会给对方发一条「提到了你」的通知（最多去重，不会重复打扰） |
| 关注问题 | 问题页「关注问题」，该问题有新回答时通知关注者；再次点击取消关注 |
| 举报 | 问题 / 回答 / 评论都可举报（广告、攻击、隐私、违法等）；同一人对同一目标只保留一条待处理记录；后台「社区 → 举报」可标记已处理、忽略或删除 |
| 私信 | 用户之间一对一私信，收件人写用户名；会话列表显示未读数，打开会话即标记已读；支持按内容搜索与拉黑（拉黑后双方都发不出，会话从收件箱隐藏） |
| 敏感词 | 普通词按字面匹配、`re:` 开头的按正则匹配（例如 `re:1[3-9]\d{9}`）；白名单里的片段不参与匹配与打码；命中后可按等长星号打码或直接拒绝提交；每次命中会在「社区 → 命中记录」留档 |
| 通知偏好 | 「通知设置」可按类型开关站内提醒（回答 / 评论 / @ / 采纳 / 私信），并可单独打开邮件提醒 |
| 邮件通知 | 后台「设置 → 邮件通知」配置 SMTP（主机、端口、账号、发件人），用户开启邮件提醒后，站内通知会同步发一封邮件（465 走 TLS，其它端口尝试 STARTTLS） |

> 通知默认只存站内；在后台配置 SMTP 且用户主动开启「邮件通知」后才会发邮件。未读数在每次页面渲染时查询，适合中小站点。

## 商城

| 能力 | 说明 |
| --- | --- |
| 商品 | 价格以「分」存储，列表与详情用 `money` 模板函数格式化成 `¥1,299.00`；库存 `-1` 显示「现货，不限量」，`0` 显示「已售罄」并隐藏下单表单 |
| 购物车 | `cart_items` 表：登录用户 `user_id`，访客 `user_id = 0` + `cms_cart` Cookie 令牌（HttpOnly，30 天）。支持加入、改数量、删除、查看与结算；同款自动合并，单件上限 99，有限库存按库存封顶。登录 / 注册成功后 `mergeGuestCart` 把访客条目并入账号并清 Cookie |
| 下单 | 购物车结算 `POST /cart/checkout` 与单商品 `POST /shop/:slug/order` 共用 `createOrder`：事务里逐行重新读取商品、校验上架与库存，`UPDATE products SET stock = stock - ? WHERE id = ? AND stock >= ?`，任一行失败整单回滚；购物车结算需登录，单商品入口保持可用 |
| 联系信息 | 填称呼、手机号 / 联系方式、备注；实物商品额外要求收货地址。下单时把每件商品的标题与单价快照进 `order_items`，之后改商品不影响历史订单 |
| 运费 | 设置 →「商城」的 `shop_shipping_fee`（运费，分，默认 0）与 `shop_free_shipping`（满此商品金额免运费，分，默认 0 表示不设门槛）。下单时按「商品金额 = 各行小计之和」算：达到门槛则运费 0，否则加收固定运费；运费对所有订单生效（含虚拟商品，默认 0 时不影响） |
| 优惠券 | `amount` 券按分直减，`percent` 券按商品金额百分比减免（向下取整）；单张券最多抵到商品金额，实付不低于 0。校验顺序：存在 → 启用 → 未开始/未过期 → 商品金额达到 `min_total` → 次数未超 `max_uses`。下单事务里用 `UPDATE coupons SET used = used + 1 WHERE id = ? AND used < max_uses` 条件更新占用，失败整单回滚 |
| 金额明细 | `Total = 商品金额 + 运费 - 优惠`，小于 0 时按 0 处理；前台订单详情、后台订单详情与订单 CSV 都分别显示商品金额 / 运费 / 优惠 / 实付 / 优惠码，订单详情按行展示每件商品与小计 |
| 退款与回补 | 仍按订单级全额 / 部分退款；需要回补库存时读取 `order_items`，按每行的 `product_id` / `quantity` 逐项加回，`stock_restored` 保证只回补一次。没有明细的旧订单回退到订单主商品字段 |
| 状态流转 | 待处理 → 已付款 → 已发货 → 已完成；只能单向推进：待处理 → 已付款 / 已取消，已付款 → 已发货 / 已退款，已发货 → 已完成 / 已退款，已完成 → 已退款。未付款取消与未发货退款自动回补库存，已发货 / 已完成的退款需勾选回补 |
| 在线支付 | 待处理订单可「去支付」：易支付跳转收银台，虎皮椒手机端跳支付页、PC 端本站出二维码并轮询到账；回调成功后订单自动变「已付款」并写入交易号与到账时间；金额校验以订单 `Total` 为准 |
| 权限 | 购物车结算需登录（未登录跳 `/login?next=/cart`）；单商品下单同样需登录；`/orders/:no` 只对本人和编辑以上开放，越权返回 404 |
| 后台 | 「商城 → 商品」增删改、上下架、改价改库存；「商城 → 订单」按状态筛选、写处理备注、推进状态；「商城 → 优惠券」新建 / 编辑 / 删除优惠码 |
| 开关 | 设置 →「商城」可整体关闭（前台 `/shop`、`/cart`、`/orders` 返回 404，后台入口保留），调整每页商品数（4–48，默认 12），并设置运费与免运费门槛 |

![商城列表](screenshots/shop.png)

![商品详情与下单](screenshots/shop-product.png)

后台的订单处理界面：

![后台订单](screenshots/admin-orders.png)

> **优惠券退回规则：管理员取消订单时退回一次使用次数（`used - 1`，不低于 0）；退款不退券。** 原因是一次下单已经消耗了优惠预算，退款属于售后，券额已体现在退款金额里，再退次数会被重复套利。取消与退款都在 `transitionOrder` 的同一事务内完成。
>
> 已知限制：库存扣减与优惠券占用都是单机数据库事务，多实例部署时需要额外的分布式锁或数据库行锁方案；购物车按登录用户或访客 Cookie 保存，换浏览器 / 清 Cookie 后访客购物车会丢失；暂不支持部分商品退款（退款仍是订单级金额，库存按行回补）。运费对所有订单生效（虚拟商品也会加收，默认 0 时无影响）。

### 在线支付（易支付 / 虎皮椒）

两种网关都在「设置 → 在线支付」里配置（易支付与虎皮椒不能同时启用；虎皮椒再分支付宝 / 微信两个独立通道，各自网关、APPID、APPSECRET）；`pay_enabled` 关闭或参数不全时，下单后回到订单页走线下付款，不会出现死链。

| 网关 | 关键参数 | 下单方式 | 异步通知 |
| --- | --- | --- | --- |
| 易支付（彩虹通用协议） | 接口地址 `epay_gateway`、商户 ID `epay_pid`、密钥 `epay_key`、渠道 `epay_type`（alipay / wxpay）、可选 `epay_sitename` | 浏览器 302 到 `<接口地址>/submit.php?...&sign=MD5`，签名参数 ASCII 升序后拼密钥取 MD5 | `GET /pay/notify/epay`，校验 `sign` 后回纯文本 `success` |
| 虎皮椒 | 接口地址 `hupijiao_gateway`（默认官方 `/payment/do.html`）、`hupijiao_appid`、`hupijiao_secret` | 服务端 POST JSON 换支付地址；手机 UA 跳 `url`，PC 端渲染 `url_qrcode` 二维码页并每 4 秒轮询 `/pay/order/:no/status` | `POST /pay/notify/hupijiao`，校验 `hash` 后回 `success` |

几条实现上的注意：

- 回调一律「先验签、再比金额（`money` / `total_fee` 必须等于订单存的分）、最后条件更新」；`UPDATE ... WHERE id = ? AND status = 'pending'` 保证重复通知只生效一次
- 通知路径在 `csrfMiddleware` 里豁免（外部服务器没有本站 Cookie），安全性由签名保证
- 站点地址必须能在公网访问，否则收不到通知；本地调试可用反向代理或内网穿透后改 `site_url`
- 密钥字段是密码框，保存后不回显；留空表示不修改

![后台订单（含支付方式与交易号）](screenshots/admin-orders.png)

## 头像与身份标识

- 头像：用户表新增 `avatar` 字段（站内 `/uploads/...` 或 http(s) 外链）。后台「用户 → 编辑」和「个人资料」都可以直接上传图片（走媒体库，自动转 WebP）或填地址；前台没有头像时回落为姓名首字 + 渐变底色。
- 身份标识：`roleTitle` 把角色映射为站长 / 编辑 / 作者 / 普通用户；评论、问答、成员榜、私信列表都以徽章显示，未登录的评论标「游客」。
- 登录用户评论会写入 `user_id`，前台渲染头像、徽章，并把作者名链接到 `/u/:username`。
- 个人资料页 `/u/:username`：头像、角色徽章、个人简介、加入时间、文章/提问/回答/评论统计，以及最近发布与最近提问。
- 后台「用户 → 新建」可选「普通用户 member」，与站长 / 编辑 / 作者一样能登录前台，但没有后台权限。

## 两步验证与登录审计

- 两步验证：后台「个人资料 → 两步验证」生成密钥（Base32、20 字节随机）与 `otpauth://` 链接，页面同时内联展示二维码（纯 Go 生成 SVG，不依赖外部服务），扫码或手动输入密钥后填验证器 6 位验证码开启；关闭需再输入密码 + 验证码。前台登录同样支持
- 登录流程：密码通过但账号开启了两步验证时，不建会话，改为在同页出示验证码表单；pending 令牌 5 分钟有效（含 remember 与 next），签名密钥取站点 `app_secret`（首次自动生成）
- 登录审计：每次密码校验、两步验证校验都写 `login_logs`（账号 / IP / UA / 阶段 / 结果 / 原因）；后台「用户 → 登录审计」可按成功 / 失败筛选、分页
- 迁移 6 `auth-2fa-audit`：`users` 加 `two_factor_secret` / `two_factor_enabled`，新建 `login_logs`；`SchemaVersion=6`
- 限制：没有备用邮箱与异地登录告警；审计记录保留策略未做

## 两步验证恢复码

- 个人资料「两步验证」区域可生成 10 个一次性恢复码，需输入当前密码；明文只在生成页展示一次，`two_factor_recovery_codes` 表只存 SHA-256 哈希
- 登录第二步的输入框同时接受 6 位动态码与恢复码（自动折叠大小写、空格与 `-`）；恢复码用条件更新标记已用，同一个码并发重放只会成功一次
- 审计：恢复码登录记为 `method=recovery` 成功；码无效或已用记为 `method=2fa` / `reason=recovery` 失败
- 关闭两步验证时清空该账号全部恢复码；重新生成会立即作废旧码
- 迁移 7 `auth-recovery-codes`：新建 `two_factor_recovery_codes`；`SchemaVersion=7`

## 备用邮箱与异地登录告警

- 个人资料「备用邮箱」：填写备用邮箱需输入当前密码，站点向该地址发送 6 位验证码；验证通过后状态为「已验证」，修改邮箱需重新验证，清除备用邮箱也要当前密码
- 验证器丢失找回：登录第二步页在账号有已验证备用邮箱时显示「发送验证码到备用邮箱」，服务端把 6 位登录验证码发到备用邮箱（10 分钟有效、一次性）；第二步输入框同时接受动态码、恢复码与邮箱验证码，邮箱验证码登录记为 `method=email-recovery`
- 异地登录告警：登录成功后若该 IP 从未在此账号成功登录过（且账号已有历史成功登录），写入一条「安全」类站内通知，并给账号邮箱发提醒邮件；同一 IP 不重复告警，首次登录无基线不告警
- 邮件发送失败时接口返回明确提示（提示检查站点邮件通知与 SMTP 配置），不会写入半成品状态
- 迁移 8 `auth-recovery-email`：`users` 增加备用邮箱、验证状态、验证码哈希与登录验证码哈希 / 过期字段；`SchemaVersion=8`
- 站内通知新增 `security` 类型，前台通知列表显示「安全」标签；安全通知不进通知偏好开关，登录成功即写

## 前台安全设置

- 新增 `/settings/security` 页（左栏「安全设置」入口），普通成员无需进后台即可管理账号安全：备用邮箱（发送验证码 / 确认 / 清除）、两步验证（生成密钥并展示二维码、开启、关闭、重新生成恢复码）、最近 10 条登录记录（时间 / 方式 / IP / 结果）
- 与后台「个人资料」共用同一套动作实现（`internal/cms/security_center.go`），后台处理器改为薄封装，避免两处校验逻辑漂移；所有敏感动作仍要求当前密码，验证码规则与后台一致
- 登录记录展示方式标签（密码登录 / 两步验证 / 恢复码）与失败原因，不暴露 UA 等无关信息
- 未新增数据库迁移，`SchemaVersion` 不变

## 前台订单中心

- `/orders` 增加状态筛选（全部 / 待处理 / 已付款 / 已发货 / 已完成 / 已取消 / 已退款，带各状态数量）与分页，每页 10 条
- 未付款订单可由买家自助取消：取消后库存回补、优惠券次数退回，并给买家发一条站内通知；已付款及之后的状态只能走退款流程
- 已付款 / 已发货 / 已完成订单可提交一次退款申请（可选原因，500 字上限），申请只做记录，实际退款仍由站长在后台人工确认
- 后台订单详情显示「买家申请退款」时间与原因，处理状态流转的原有逻辑不变
- 迁移 9 `shop-refund-request`：`orders` 增加 `refund_requested_at` / `refund_request_note`；`SchemaVersion=9`

## 订单物流跟踪

- 后台订单详情新增「物流信息」：填快递公司（常见快递可下拉选）与运单号后保存；已付款订单保存即标记「已发货」并通知买家，已发货 / 已完成订单可改单号（填错重录），首次发货时间保留
- 前台订单详情新增物流卡片：快递公司、运单号、发货时间；未填写物流时不显示
- 迁移 10 `shop-shipping-info`：`orders` 增加 `carrier` / `tracking_no` / `shipped_at`；`SchemaVersion=10`

## 两步验证登录提示与提醒

- 开启两步验证后，密码校验通过会停在验证码页：后台与前台登录页都标出「第 2 步 / 共 2 步 · 密码已验证」，只保留验证码 / 恢复码输入，不再显示用户名密码框，避免误以为还在第一步
- 后台用户列表新增「两步验证」列，管理员可看到每个账号是否已开启
- 管理员未开启两步验证时，后台仪表盘显示提醒卡片并链接到个人资料页；开启后自动消失
- 新增测试：两阶段页面标记与字段、用户列表状态列、管理员提醒的显示与消失；未新增数据库迁移，`SchemaVersion` 不变

## 后台全局搜索

- 后台顶栏新增搜索框（仅管理员可见），`GET /admin/search?q=` 一次查找文章、页面、订单、商品、用户、媒体与评论
- 每类最多展示前 8 条并显示命中总数，点结果直达对应编辑页 / 列表页；媒体结果跳到媒体库并带上文件名关键词
- 关键词走 LIKE 查询并转义 `%`、`_`，不会变成通配符；空关键词时显示使用提示
- 搜索页仅管理员可访问（与用户管理一致），编辑器访问返回 403
- 测试覆盖跨实体命中、通配符转义、空关键词提示、编辑角色 403、超过 8 条时的截断提示；未新增数据库迁移，`SchemaVersion` 不变

## 邮件模板预览与测试发送

- 「设置 → 邮件」四个模板分组（通知汇总、测试邮件、验证码邮件、登录提醒）都新增「预览」与「发送测试」按钮，直接使用表单里当前（包括未保存）的内容
- 预览用示例数据渲染：验证码 `123456`、有效期 10 分钟、演示 IP `203.0.113.50`；弹窗展示主题、纯文本与 HTML（HTML 用沙箱 iframe 渲染），留空时明确提示按纯文本发送
- 发送测试可指定收件邮箱，留空发给「管理员邮箱」；站内「保存并发送测试邮件」按钮保留，用于先保存再发
- 新增 `POST /admin/settings/mail-preview`、`POST /admin/settings/mail-test-tpl`（仅管理员、走 CSRF 头校验），模板渲染复用了真实发送用的 `applyMailTemplateParts`，避免预览与实际内容不一致
- 测试覆盖未保存内容的渲染、内置文案回退、未知模板类型拒绝、自定义收件人与管理员邮箱回退；未新增数据库迁移

## 邮件模板自定义

- 设置 → 邮件新增「安全邮件模板」：验证码邮件（备用邮箱 / 找回 / 登录验证码共用）与异地登录提醒都可自定义主题、纯文本与 HTML，占位符 `{code}`、`{minutes}`、`{name}`、`{ip}`、`{ua}`、`{site}`、`{date}`
- 模板留空时沿用内置文案；HTML 留空按纯文本发送；未知占位符原样保留
- 实现集中在 `internal/cms/mail_templates.go` 的 `applyMailTemplate`，`sendSecurityCode` 与 `maybeAlertNewLogin` 走同一套替换逻辑
- 测试覆盖自定义模板替换、留空回退、登录提醒模板；未新增数据库迁移，`SchemaVersion` 不变

## 媒体库搜索与筛选

- `/admin/media` 支持按文件名（原始名或存储名）搜索、按「图片 / 文档与其他」筛选，统计条数与占用空间随筛选变化
- 分页链接自动带上 `q` 与 `kind`，翻页不丢筛选；空结果有独立提示与「清除筛选」
- 关键词做了 LIKE 转义，输入 `%` / `_` 不会变成通配符
- 测试覆盖搜索、两类类型筛选与空结果提示；未新增迁移

## 订单导出增强与收据页

- 后台订单列表新增关键词（订单号 / 买家 / 联系电话 / 商品）与下单日期区间筛选，URL 参数 `q`、`from`、`to`
- CSV 导出沿用列表当前筛选（最多 5 万行），新增「快递公司、运单号、发货时间、退款申请时间、退款申请备注」列
- 新增订单收据打印页 `/admin/orders/:id/invoice`：商品明细、金额汇总、购买方信息，浏览器直接打印或另存 PDF；明示为收据而非税务发票；打印样式隐藏侧栏与顶栏
- 测试覆盖关键词 / 日期 / 状态筛选导出与收据页渲染；未新增迁移

## 界面主题与深色模式

- 后台新增深色模式：顶栏月亮/太阳按钮切换，偏好写入 `localStorage`（键 `cms-theme`），与前台共用；首次访问跟随系统 `prefers-color-scheme`
- 深色令牌覆盖背景、表面、边框、文字、状态色与侧栏，原生控件通过 `color-scheme` 一并转暗
- 修复后台在窄屏下左边距未归零导致内容被挤到右侧的问题（v2 样式优先级覆盖了响应式规则）

## 阅读体验：目录、进度与上下篇

- 正文出现 3 个及以上二级 / 三级标题时，自动在文章开头生成「本文目录」，窄屏默认折叠、宽屏展开，点击可跳转，滚动时高亮当前小节，到页尾强制高亮最后一节
- 页面顶部加 3px 阅读进度条，按整页滚动比例填充，不额外占位
- 文末新增「上一篇 / 下一篇」，按发布时间与 ID 排序，只连已发布文章（不含页面与草稿）；只有一侧时整行显示
- 标题生成 id 时保留中文，同一篇文章内重名标题自动追加序号；`scroll-margin-top` 避免跳转后标题贴住视口顶部
- 实现：`public.go` 的 `adjacentPosts`、`templates/front/single.html`、`static/front.js`、`static/front.css`；测试 `public_adjacent_test.go` 覆盖跳过草稿与页面、跨发布时间的顺序、无发布时间时不连接

## 代码块复制与图片灯箱

- 代码块右上角新增「复制」按钮，优先 `navigator.clipboard`，不可用时回退 `document.execCommand("copy")`；窄屏常显，桌面悬停或键盘聚焦时出现
- 正文图片可点击放大：`Esc`、点背景、点右上角关闭；多张图可用 `←` / `→` 切换；打开时锁定页面滚动，关闭后焦点回到触发图
- 图片被链接包住时保持原有链接行为；图片按原始尺寸展示，超过 94vw / 82vh 才缩放
- 实现：`static/front.js`、`static/front.css`，文案走 `data-lb-*` 属性与 i18n；未新增数据库迁移

## 搜索命中摘要与分类筛选

- 搜索结果卡片改为围绕命中词截取摘要（前 30 字、后 90 字），命中词加底色与下划线；匹配忽略大小写，摘要逐字转义后再拼 `<mark>`，正文里的 HTML 不会被当标签渲染
- 结果页新增「按分类筛选」筛选条，带每类命中数，`?q=&cat=<slug>` 可组合分页；选中分类无结果时仍保留该分类，避免「共 0 篇」看不出筛了什么
- 命中分类的统计与列表使用同一套条件，翻页不丢筛选；未命中时退回正文开头，与旧行为一致
- 实现：`internal/cms/search_snippet.go`、`public.go` 的 `searchFacets`、`templates/front/archive.html`；测试 `public_search_test.go` 覆盖摘要起点、无命中回退、大小写、HTML 转义与分类筛选

## 定时发布

- 文章状态新增「定时发布」：`scheduled` + 发布时间，保存后不在前台出现（首页、归档、RSS、sitemap 都不包含），到点自动转为已发布
- 定时任务随进程启动，每分钟扫描一次到期的文章；升级后沿用同一套缓存失效逻辑，发布后立即可见
- 后台文章列表新增「定时」页签与「定时发布」筛选项，行内显示计划发布时间；仪表盘「已发布文章」卡片补一行「草稿 N 篇 · 定时 N 篇」
- 定时时间不填或早于当前时间时给出明确提示：缺时间拒绝保存，早于当前时间直接按已发布处理
- 实现：`models.go` 的 `StatusScheduled`、`publish_schedule.go`、`admin_posts.go`、`templates/admin/post_form.html`；测试 `publish_schedule_test.go`

## 后台表格与批量操作

- 每张后台表格包一层可横向滚动的容器，两侧渐隐只在真的溢出时出现，并常驻一条细滚动条；窄屏在表格上方提示「左右滑动查看完整表格」
- 操作、日期这类短字段不折行，避免窄屏下操作列把整行撑到两百多像素高；文章列表在 390 宽下由 232px 降到 88px
- 批量操作按钮在未勾选任何行时禁用，改动选中状态即时同步；删除按钮禁用时同样转为中性色，不再保持红底
- 实现：`static/admin.js`、`static/admin.css`；无服务端改动

## 相关阅读

- 相关阅读按「同分类 → 同标签 → 站内最新」补满 3 篇，去重并排除当前文章；替代原来只按最新取的逻辑
- 测试覆盖三档优先级、去重、不足 3 篇时的降级

## 安装向导容错

- 修复：数据目录为空、浏览器里又残留 `cms_session` Cookie 时，打开安装向导会因数据库句柄为空而 500；会话中间件在没有数据库时直接放过请求
- 同一主机的不同端口共享 Cookie，改端口或重装站点后很容易踩到，回归测试 `install_guard_test.go`

## 多语言

- 后台：顶栏语言下拉，覆盖导航、分组标题、登录页与主要按钮；文案表在 `internal/cms/i18n.go`
- 前台：侧栏底部的语言下拉（`POST /lang`，写 `cms_lang` cookie，有效期 1 年），覆盖导航、按钮、表单、社区、通知、私信、登录注册等界面文案；文案表在 `internal/cms/front_i18n.go`，以中文原文为键，缺省时原样回落中文
- 不翻译用户内容：文章标题与正文、分类/标签名、菜单自定义标题、「站点设置」里的站点标题与简介
- 相对时间：`relTime` 模板函数按当前语言输出（英文为 `5 minutes ago` / `yesterday` / `Jan 2, 2006`），实现见 `internal/cms/i18n_time.go`
- 已知限制：少量动态拼接的句子（例如「共 N 篇内容」的语序）英文读起来仍有点生硬

## 路由一览

| 方法 | 路径 | 说明 |
| --- | --- | --- |
| GET | `/` | 首页 |
| GET | `/archives/:slug` | 文章 |
| GET | `/page/:slug` | 独立页面 |
| GET | `/category/:slug`、`/tag/:slug` | 归档 |
| GET | `/search?q=` | 搜索 |
| POST | `/comments` | 提交评论 |
| GET | `/feed.xml` | RSS |
| GET | `/community`、`/community/tags`、`/community/tag/:slug`、`/community/users` | 社区列表 / 标签 / 标签归档 / 贡献榜 |
| GET | `/community/q/:id` | 问题详情（回答 + 评论） |
| GET/POST | `/community/ask` | 提问 |
| POST | `/community/q/:id/answer`、`/community/q/:id/accept/:aid`、`/community/comment` | 回答、采纳、评论 |
| GET/POST | `/login`、`/register`、`/logout` | 成员登录 / 注册 / 退出 |
| POST | `/lang` | 切换前台界面语言（写 `cms_lang` cookie 后回跳） |
| POST | `/community/q/:id/follow` | 关注 / 取消关注问题（有新回答时通知） |
| POST | `/community/report` | 举报问题 / 回答 / 评论 |
| GET/POST | `/notifications`、`/notifications/read` | 通知中心、全部标记已读 |
| GET | `/messages`、`/messages/:id` | 私信会话列表、会话详情（打开即标记已读） |
| POST | `/messages/send` | 发送私信（收件人写用户名） |
| GET | `/messages/blocked` | 私信黑名单 |
| POST | `/messages/block/:id`、`/messages/unblock/:id` | 拉黑 / 解除拉黑 |
| GET/POST | `/settings/notifications` | 通知偏好（站点内提醒按类型开关 + 邮件提醒） |
| GET | `/u/:username` | 成员资料页（头像、身份标识、个人简介、统计、最近发布与提问） |
| GET | `/shop`、`/shop/:slug` | 商品墙与商品详情 |
| POST | `/shop/:slug/order` | 提交单商品订单（需登录，保留的「立即购买」入口） |
| GET | `/cart` | 购物车（登录用户或访客 Cookie） |
| POST | `/cart/add`、`/cart/update`、`/cart/remove` | 加购、改数量、删除 |
| POST | `/cart/checkout` | 从购物车一次结算多件商品（需登录） |
| GET | `/orders`、`/orders/:no` | 我的订单、订单详情（仅本人与编辑以上） |
| GET | `/pay/order/:no` | 发起支付：易支付跳收银台，虎皮椒跳转或出二维码 |
| GET | `/pay/order/:no/status` | 二维码页轮询用，返回 `{status, paid}` |
| GET/POST | `/pay/notify/:provider` | 支付网关异步通知（`epay` / `hupijiao`，验签后回 `success`） |
| GET | `/pay/return/:provider` | 支付完成后浏览器回跳，只提示不改状态 |
| POST | `/admin/settings/mail-test` | 发送测试邮件（需管理员） |
| GET | `/unsubscribe?token=` | 邮件退订确认页（链接带 HMAC 令牌，无需登录） |
| POST | `/unsubscribe` | 确认退订，只关邮件提醒，站内通知保留 |
| GET/POST | `/admin/announcements`、`/admin/announcements/new`、`/admin/announcements/:id/edit`、`/admin/announcements/save`、`/admin/announcements/delete/:id` | 公告的增删改（标题 / 正文 / 链接 / 发布时间 / 是否显示） |
| GET/POST | `/admin/backup`、`/admin/backup/download`、`/admin/backup/restore` | 备份页、下载 zip（GET）、上传 zip 恢复（POST）；MySQL / PostgreSQL 与 SQLite（本地/测试/旧站）都支持，仅管理员 |
| GET | `/admin/metrics` | 运行指标：请求总数、状态码分布、平均 / P95 延迟、最近 5xx，仅管理员 |
| GET | `/admin/forum/hits` | 敏感词命中记录（含高频词与来源聚合） |
| GET | `/admin/forum/hits/export.csv` | 命中记录 CSV 导出（UTF-8 BOM、公式转义） |
| POST | `/admin/forum/hits/delete/:id`、`/admin/forum/hits/clear` | 删除命中记录 / 清空 |
| GET | `/llms.txt`、`/robots.txt`、`/sitemap.xml` | GEO 端点 |
| GET/POST | `/admin/login`、`/admin/logout` | 登录 / 退出 |
| GET | `/admin` | 仪表盘 |
| GET/POST | `/admin/posts`、`/admin/posts/new`、`/admin/posts/edit/:id`、`/admin/posts/save`、`/admin/posts/action/:id` | 文章与页面 |
| GET/POST | `/admin/media`、`/admin/media/upload`、`/admin/media/delete/:id`、`/admin/media/batch-delete`、`/admin/media/replace/:id` | 媒体库（上传、删除、批量删除、替换文件） |
| GET | `/admin/media/json` | 媒体库选择弹窗的数据接口（分页、`?type=image` 过滤） |
| POST | `/admin/upload` | 编辑器上传接口（返回 JSON，X-CSRF-Token 鉴权） |
| GET/POST | `/admin/comments`、`/admin/comments/action/:id` | 评论审核 |
| GET/POST | `/admin/categories`、`/admin/tags`、`/admin/terms/save`、`/admin/terms/delete/:id` | 分类与标签 |
| GET/POST | `/admin/menus`、`/admin/menus/save`、`/admin/menus/delete/:id`、`/admin/menus/move/:id`、`/admin/menus/reorder` | 前台侧栏菜单（增删改、二级子菜单、拖拽排序、上下排序） |
| GET/POST | `/admin/themes`、`/admin/themes/appearance` | 切换主题、保存主色 / 圆角 / 内容宽度 |
| GET | `/theme.css` | 当前主题的额外样式（无主题样式时 404） |
| GET/POST | `/admin/users`、`/admin/users/new`、`/admin/users/edit/:id`、`/admin/users/save`、`/admin/users/delete/:id` | 用户（仅管理员） |
| GET/POST | `/admin/forum/questions`、`/admin/forum/questions/:id` | 社区问题列表与详情（隐藏 / 关闭 / 删除） |
| POST | `/admin/forum/answers/:id`、`/admin/forum/comments/:id` | 回答与评论的审核操作 |
| GET/POST | `/admin/forum/tags`、`/admin/forum/tags/save`、`/admin/forum/tags/delete/:id` | 社区标签 |
| GET/POST | `/admin/forum/words`、`/admin/forum/words/save`、`/admin/forum/words/delete/:id` | 敏感词库（普通词 / 正则）与过滤策略、白名单 |
| GET/POST | `/admin/forum/reports`、`/admin/forum/reports/:id` | 举报列表与处理（已处理 / 忽略 / 删除） |
| GET/POST | `/admin/shop`、`/admin/shop/new`、`/admin/shop/edit/:id`、`/admin/shop/save`、`/admin/shop/delete/:id` | 商品管理（新增、编辑、上下架、改价改库存、删除即下架） |
| GET/POST | `/admin/coupons`、`/admin/coupons/new`、`/admin/coupons/edit/:id`、`/admin/coupons/save`、`/admin/coupons/delete/:id` | 优惠券管理（固定金额 / 百分比、最低金额、次数上限、有效期、启用开关，仅管理员） |
| GET/POST | `/admin/orders`、`/admin/orders/:id`、`/admin/orders/:id/status` | 订单列表（按状态筛选）、订单详情、推进状态与写处理备注 |
| GET/POST | `/admin/settings`、`/admin/settings/storage-test` | 站点与存储设置、存储连通性测试（仅管理员） |
| POST | `/admin/lang` | 切换后台界面语言 |
| GET/POST | `/admin/profile`、`/admin/profile/password` | 个人资料与改密 |

## 存储与上传

媒体与编辑器上传共用一套存储抽象（`internal/cms/storage.go`），在「设置 → 文件存储」里切换，填写后点「保存并测试连接」会写入并删除一个探针对象来验证配置。

| 驱动 | 适用 | 关键字段 |
| --- | --- | --- |
| `local` | 默认，文件落在 `data/uploads/<年>/<月>/<随机名>` | 无 |
| `s3` | Cloudflare R2、腾讯 COS、MinIO、AWS S3 及任何 S3 兼容服务 | Endpoint、Region、Bucket、AccessKey、SecretKey，自建服务勾选 Path-Style |
| `oss` | 阿里云 OSS（原生 V1 签名） | Endpoint（如 `oss-cn-hangzhou.aliyuncs.com`）、Bucket、AccessKey、SecretKey |
| `qiniu` | 七牛云 Kodo（上传凭证 + 管理凭证） | Bucket、AccessKey、SecretKey、**公开访问域名**（必填） |

几个约定：

- 地址里的对象名是 `<年>/<月>/<随机串>.<扩展名>`，原始文件名另存一列，媒体库里仍按原名显示
- 上传 jpg/png/webp 时会在原图同目录再生成一档缩略图 `<原名>-480.webp`：宽 480px、等比缩放、不放大，用标准库 `image` 做区域平均降采样，不新增依赖；缩略图失败只记日志，不影响上传，列表展示时自动回退原图
- 缩略图只给 jpg/png/webp 这类静态图生成；动图 GIF 原样保留，PDF 没有缩略图
- 填了「公开访问域名」就用它拼 URL（CDN），否则按各家的默认规则拼
- SecretKey 只写不读：页面上永远不回显，留空表示保持原值
- 切换驱动只影响之后的文件；已上传的文件仍记着自己是哪个驱动，删除时按原驱动处理，跨驱动删除会在页面上提示「请到原存储中手动删除」
- 媒体页对图片提供「编辑」：可顺时针旋转 90°/180°/270°、按宽度等比缩小（只缩小不放大），编码回原格式后覆盖同一对象，文章里的旧地址继续可用；GIF 动图不支持在线编辑，请用「替换」
- 切换驱动后，媒体页会出现「迁移到当前存储」：逐个读取旧对象写入当前驱动并更新记录（图片重新生成缩略图）。本地旧文件迁移成功后自动删除；远程旧对象因为拿不到源桶凭据，只提示手动清理。读取旧文件优先走公开地址，因此源桶必须保持公开读
- 这些桶需要开启公开读（或自行配 CDN），否则前台引用的地址会 403

> 说明：单元测试里用 AWS 官方 SigV4 测试向量与七牛文档示例的签名做了校验，但本机没有各家云账号，**真实桶只验证了本地磁盘**。换成云存储后请先点「保存并测试连接」，再上传一张图片确认前台能正常显示。

## 备份与恢复

「设置 → 备份」（`/admin/backup`）MySQL / PostgreSQL 与 SQLite（仅本地/测试/旧站）都支持，下载的 zip 里都有 `uploads/` 本地附件、`config.json`（存在时）和 `manifest.json`。生产使用 MySQL / PostgreSQL 的逻辑备份；SQLite 快照仅适用于本地、测试与旧站：

- SQLite（仅本地/测试/旧站）：`cms.db` 用 `VACUUM INTO` 生成一致快照（WAL 里的数据也会带上）
- MySQL / PostgreSQL：`dump.sql` 由 Go 在同一个只读一致性快照里生成（`DELETE` + `INSERT`，MySQL 关外键检查、PostgreSQL 用一条 `TRUNCATE ... CASCADE` 并按表 `setval` 修正自增序列），不依赖 `mysqldump` / `pg_dump`，部署机不用装数据库客户端
- 恢复 SQLite（仅本地/测试/旧站）：逐条校验 zip 条目（拒绝绝对路径、`../` 越界、符号链接、白名单之外的文件），要求快照能打开且 `PRAGMA integrity_check` 为 `ok`、含 `settings` / `users` 表；`manifest.json` 里 app 不是 `gocms` 会直接拒绝
- 恢复 SQLite 覆盖前把旧库重命名为 `cms.db.bak-<时间戳>` 保留，替换后重新执行 `AutoMigrate`；中途失败会回滚旧库
- 恢复 MySQL / PostgreSQL：在单条连接的事务里逐条执行 `dump.sql`，失败自动 `ROLLBACK`；目标库的表结构要先由同版本 GoCMS 建好（启动一次即可），也可以直接用 `mysql` / `psql` 导入
- 附件是合并写回而不是整目录替换，恢复只会新增/覆盖同名文件
- 恢复后浏览器里的会话可能失效（旧快照里没有当前会话），重新登录即可
- 备份包含用户密码哈希和设置里的密钥，请按敏感文件保管

### 自动备份

后台「备份」页可以打开自动备份，也可以只用环境变量配置（`CMS_BACKUP_INTERVAL=0` 关闭）：

| 环境变量 | 默认值 | 说明 |
| --- | --- | --- |
| `CMS_BACKUP_DIR` | `<数据目录>/backups` | 本地备份目录，写 `.part` 后原子改名 |
| `CMS_BACKUP_INTERVAL` | `24h` | 间隔，支持 `30m` / `24h`，从进程启动开始计时 |
| `CMS_BACKUP_KEEP` | `7` | 本地保留份数（1–365），成功写入后才裁剪旧包；升级前备份固定保留 3 份 |
| `CMS_BACKUP_REMOTE_DIR` | 空 | 可选的第二块盘 / UNC 目录，复制成功才算完成 |
| `CMS_BACKUP_S3_ENDPOINT` | 空 | S3 协议地址（R2 / COS / MinIO / AWS），与 Bucket、AccessKey、SecretKey 同时配置才启用 |
| `CMS_BACKUP_S3_BUCKET` | 空 | 私有桶，不要复用媒体库的公开桶 |
| `CMS_BACKUP_S3_REGION` | `auto` | SigV4 签名区域；R2 用 `auto` |
| `CMS_BACKUP_S3_ACCESS_KEY` / `CMS_BACKUP_S3_SECRET_KEY` | 空 | 只写备份前缀的凭据，建议单独建一个只能写该前缀的账号 |
| `CMS_BACKUP_S3_PREFIX` | `backups` | 对象前缀；文件名与本地一致 |
| `CMS_BACKUP_S3_PATH_STYLE` | `0` | 设 `1` 走 path-style（MinIO 需要；R2 / COS 默认虚拟主机风格） |
| `CMS_BACKUP_VERIFY` | `1` | 备份后立即校验：SQLite 解出 `cms.db` 跑 `integrity_check`，逻辑备份统计表数与 `INSERT` 行数 |
| `CMS_BACKUP_PASSPHRASE` | 空 | 设置后新备份加密成 `<name>.enc`；恢复、校验、下载都是加密包 |
| `CMS_ALERT_WEBHOOK` | 空 | 备份失败时 POST JSON 告警，5 秒超时，失败只记日志 |

对象存储上传：配置齐全后，每次备份在本地校验通过后流式上传到私有桶。上传分两遍读文件——第一遍算 SHA256 供 SigV4 签名，第二遍用 `io.SectionReader` 交给 HTTP 客户端，整包不进内存（超时 15 分钟）。**上传成功才裁剪本地旧备份**；失败时本地包保留、清空“上次成功”并按 `CMS_ALERT_WEBHOOK` 告警，不会删除桶里的旧对象（桶内保留策略建议用生命周期规则）。后台「备份」页会显示对象存储目标与最近一次异地成功。

备份加密：设置 `CMS_BACKUP_PASSPHRASE` 后，`buildBackupZip` 先照常生成 zip，再用 AES-256-GCM 加密成同名 `.enc` 并删除明文 zip。文件格式是 `GCMSENC1`（8 字节 magic）+ 12 字节随机 nonce + 密文，密钥为 `SHA-256(口令)`；加密按 64 KiB 分块流式写入，内存占用与备份大小无关。备份列表会标“已加密”，上传或备份目录里的 `.enc` 会先解密到临时文件再走原有 zip 校验；口令错误或文件被篡改时提示“备份解密失败：口令错误或文件已损坏”。

> **口令丢失 = 备份不可恢复。** 口令只从环境变量读取，不写进数据库、备份包或日志；请把口令和备份分开保管（例如密码管理器 + 离线副本）。换口令不会重新加密旧备份，旧包仍需旧口令解开。

失败告警：设置 `CMS_ALERT_WEBHOOK` 后，定时备份、后台「立即备份」或下载备份失败时会向该地址 `POST`：

```json
{"event":"backup_failed","error":"具体错误","time":"2026-12-09T02:35:19+08:00"}
```

请求超时 5 秒；webhook 不可达、返回非 2xx 都只写日志，不会改变备份本身的成功/失败结果。页面不显示 webhook 地址，避免泄露内网告警入口。

状态写在 `<备份目录>/status.json`，页面显示上次成功时间、上次错误、下次计划，并记录上次备份是否加密（`encrypted`）。每次启动连接数据库后、`AutoMigrate` 之前，如果 `settings.app_version` 与当前 `VERSION` 不同，会先生成 `pre-upgrade-<旧>-to-<新>-*.zip`；备份失败只记日志，不阻塞启动（`CMS_UPGRADE_BACKUP=required` 可改为强制）。

## 运维观测

进程内置轻量指标，不依赖 Prometheus，也不新增构建步骤；数据只保存在当前进程内存里，重启清零。

### 指标与后台页

后台「运行指标」（`/admin/metrics`，仅管理员）展示：

- 总请求数，以及 2xx / 3xx / 4xx / 5xx 分段计数与占比
- 启动以来的平均延迟与 P95 延迟（滑动窗口保留最近 1000 条请求耗时）
- 最近 50 条 5xx 明细：时间、方法、路径、状态、耗时、`request_id`

`GET /healthz` 额外返回 `requests_total`（已完成的请求数），原有字段与状态码不变，旧客户端可继续按原结构解析。

内存占用有界：耗时窗口 1000 个 float64、5xx 明细最多 50 条、路径截断到 300 字符。多实例部署时每个实例各自统计，不做聚合。

### 请求 ID 与访问日志

- 每个请求的响应头都会带回 `X-Request-ID`；客户端已带合法值（1–128 个字母、数字、`-`、`_`、`.`）时原样透传，否则自动生成。
- 5xx 响应额外向 stderr 输出一行 JSON，可直接被日志采集器按字段检索：

```json
{"time":"2026-12-09T02:57:56.2822443+08:00","level":"ERROR","msg":"http_request_5xx","request_id":"63825c459a63f40eac99aa63d0ad2540","method":"GET","path":"/panic","status":500,"duration_ms":2.09,"ip":"192.0.2.1"}
```

- 访问日志与 5xx 日志只记录 URL 路径，不记录查询串，避免退订令牌等敏感参数落盘（gin 访问日志已开启 `SkipQueryString`）。

已知限制：指标是单实例进程内数据、不做跨实例聚合；重启清零；P95 是最近 1000 条样本的近似值（排序后取第 95 百分位）。

## 版本与升级

- 版本号唯一来源是仓库根 `VERSION`；`scripts/build.ps1` / `build.sh` 通过 `-X gocms/internal/cms.Version=... -X gocms/internal/cms.BuildTime=...` 注入，`gocms version` 打印版本/构建时间/平台，启动日志也会打印
- 发布目录里带 `VERSION` 与 `SHA256SUMS`，升级前先核对校验和
- `internal/cms/version.go` 的 `SchemaVersion` 是数据库结构版本：`migrate()` 发现库里的 `settings.schema_version` 高于当前程序会拒绝启动，避免旧二进制跑在新库上写坏数据；版本升上去后要回滚，必须同时恢复升级前备份
- 迁移台账在 `schema_migrations` 表（版本 / 名称 / 应用时间），`gocms migrate` 会执行未应用的迁移、打印台账后退出，适合在停服窗口先跑一遍再启动；老库第一次升级会把已有的 `schema_version` 之前的步骤登记为已应用，不会重跑历史数据迁移
- 搜索索引：SQLite（仅本地/测试/旧站）上用 FTS5（`post_fts` / `question_fts`，external-content + trigram），3 个字以上的词走索引，1–2 字或含空白仍回退 `LIKE`；由迁移 5（`search-fts`）创建，INSERT/UPDATE/DELETE 触发器随内容同步；`gocms migrate` 输出里的 `search_index=fts5(trigram)` 表示索引模式，索引损坏或手工改过表结构时用 `gocms reindex` 重建，MySQL / PostgreSQL 没有 FTS5，继续用 `LIKE`
- 两步验证：迁移 6（`auth-2fa-audit`）为 `users` 增加 `two_factor_secret` / `two_factor_enabled`，并新建 `login_logs` 审计表；`SchemaVersion=6`，`gocms migrate` 台账应显示到 6
- 恢复码：迁移 7（`auth-recovery-codes`）新建 `two_factor_recovery_codes`（只存哈希，`used_at` 标记已用）；`SchemaVersion=7`，`gocms migrate` 台账应显示到 7
- 备用邮箱与登录告警：迁移 8（`auth-recovery-email`）给 `users` 增加备用邮箱、验证状态、验证码哈希与登录验证码哈希 / 过期字段；`SchemaVersion=8`，台账应显示到 8；`gocms migrate` 输出里的 `schema_version=8` 即到位
- 前台退款申请：迁移 9（`shop-refund-request`）给 `orders` 增加 `refund_requested_at` / `refund_request_note`；`SchemaVersion=9`，台账应显示到 9；`gocms migrate` 输出里的 `schema_version=9` 即到位
- 订单物流：迁移 10（`shop-shipping-info`）给 `orders` 增加 `carrier` / `tracking_no` / `shipped_at`；`SchemaVersion=10`，台账应显示到 10；`gocms migrate` 输出里的 `schema_version=10` 即到位
- 升级步骤：停服务 → 备份（或让启动自动备份）→ 保留旧目录 → 解压新版本 → `gocms migrate` 预检 → 启动 → 抽查；回滚 = 停服务 → 切回旧目录 → 用 `pre-upgrade` 包恢复数据
- 升级演练（不碰生产）：把 `pre-upgrade-*.zip` 解到临时目录（**删掉包里的 `config.json`**，否则它会指回原库），`CMS_DATA_DIR=<临时目录> gocms migrate` 看台账，再用同一目录起一个临时端口登录抽查；降级保护可用测试 `TestMigrateRejectsNewerSchema` 验证

## 静态资源与缓存

- `/static/*` 与 `/uploads/*` 都由 `internal/cms/assets.go` 统一出口：带 `ETag`（弱校验，大小 + 修改时间），命中 `If-None-Match` 直接 304
- 地址里带 `?v=` 的静态资源返回 `public, max-age=31536000, immutable`；不带版本号的 `/static/*` 缓存 1 小时，附件缓存 30 天，避免改样式后拿不到新文件
- `?v=` 的值是 `static/` 下所有文件「路径 + 内容」的 SHA-256 前 10 位（`assetVersion`），改任何一个 CSS/JS 都会变；主题样式单独用内容指纹（`themeVersion`）
- HTML 只做协商缓存（`ETag` + `Cache-Control: no-cache`），**没有做共享整页缓存**：评论表单里是每个会话独立的 CSRF token，公共缓存会把 token 串给别人，代价远大于收益。需要提速请在前面挂 CDN，并按 `Cookie` 区分缓存键
- 开发提示：版本号在进程内只算一次（`sync.Once`），改了 `static/` 下的文件要重启进程才会换新的 `?v=`；否则浏览器里 immutable 的旧缓存会一直命中到重启为止
- 文本响应按需 gzip（`internal/cms/gzip.go`）：只压缩 `text/html`、`application/json`、`text/css`、`application/javascript`、`text/plain`、`application/xml`（含 `text/javascript` / `text/xml` 别名），客户端 `Accept-Encoding` 带 gzip 才生效，并写 `Vary: Accept-Encoding`；`/events`、`/api/stream`、`/uploads/`、`/static/` 以及已有 `Content-Encoding` 的响应一律跳过，SSE 的 `Flush` 原样透传，不会被缓冲
- 图片、zip 等已压缩内容不会再压一遍；压缩后去掉 `Content-Length`，交给分块传输

## 验证情况

已用一份 48 项的 PowerShell 冒烟脚本覆盖并通过：匿名跳转、登录 / 错误密码 / 退出、文章增改删、草稿隐藏、回收站还原、页面、分类与标签归档、搜索、Markdown 渲染、评论提交 → 待审 → 批准 → 前台展示、媒体上传、设置保存、改密、用户创建。

前台改版后另做了逐页渲染核对（headless Edge 截图，见 `screenshots/`）：亮色首页、文章页（含评论）、搜索结果页、第 2 页分页、暗色模式、500px 窄屏均无布局溢出；中文标题文章生成 `/archives/%e7%a7%bb…` 这类可访问链接（HTTP 200）。示例内容整理后重新截了首页、文章页、暗色首页与 500px 窄屏四张（截图脚本用 `/html[data-theme]` 改写页取暗色版，未改站点代码）。

图片转码有单元测试覆盖（`go test ./internal/cms/`）：EXIF Orientation=6 的 240×120 JPEG 转出 120×240 WebP 且红蓝位置正确、带透明通道的 PNG 转出后 alpha 仍为 0、动图 GIF 不被转换；另外实测通过后台上传 jpg/png/gif/pdf，落盘分别为 `.webp`/`.webp`/`.gif`/`.pdf`，`/uploads/*.webp` 返回 `Content-Type: image/webp`。

存储层也有单元测试：S3 签名对齐 AWS 官方 `get-vanilla` 向量（期望 `5fa00fa3…fbf31`）、七牛管理凭证对齐官方文档示例、虚拟主机 / Path-Style 两种 URL 拼装、对象名带日期前缀、设置表单的 SecretKey 留空保持原值且非法驱动回落 `local`。实测 `/admin/upload` 返回 `{ok:true,url:"/uploads/2026/12/xxxx.webp",size,width,height}` 并把文件写入本地磁盘，「保存并测试连接」对 `local` 返回「连接正常，测试对象已自动清理」。

媒体库选择弹窗实测：`/admin/media/json` 分页与 `?type=image` 过滤正常（图片 5 条时非图片条目为 0），弹窗的网格、分页、仅图片开关、无图占位用真实数据渲染核对过；选择后插入的是 `![名称](地址)`，点选「仅图片」不会出现 pdf。

菜单与侧栏开关实测：新增/上下移动/隐藏/删除菜单项后前台导航条数随之变化（4 → 5 → 3 → 4），隐藏的菜单项不出现在前台；`/page/about` 页面对应菜单项正确高亮；关闭「左侧栏显示搜索框」后首页不再输出搜索框，取消「右侧显示热门阅读」后该小部件消失，重新勾选后恢复，站点标题等既有设置不受影响。首次启动会自动写入 4 条默认菜单（仅在表为空时）。

社区模块实测：注册（302 并自动登录）→ 提问（302，前台列表出现）→ 管理员回答 → 回答下评论 → 作者采纳（页面出现「已采纳」徽章）→ 贡献榜出现积分；`/llms.txt` 含「## 社区问答」，`/sitemap.xml` 含 `/community` 与问题地址，问题页输出 `QAPage` JSON-LD；管理员把问题设为隐藏后前台详情 404、列表不显示，恢复后 200；成员访问 `/admin` 与后台社区路由均 403。

敏感词实测：后台批量添加两个词后，成员评论里的词被替换成 `**`（页面显示「这是一句**测试」）；把策略改为「拒绝提交」后保存返回 302。另有单元测试覆盖 `shortenRegion`（省份名收敛、境外回退国家名、超长截断）、`normalizeIP`（带端口 / IPv6）、`isPrivateIP`、缺失 xdb 时 geo 服务返回 nil、用户名正则。

侧栏方案实测：把「文章页」配成只留「站点概览 + 订阅卡片」、把「分类·标签·搜索」配成全部隐藏后，文章页右栏只剩两块、搜索页右栏为空，首页不受影响；恢复默认后各页回到「公告 / 概览 / 热门 / 回复 / 订阅」。侧栏小部件实测：把「热门阅读」标题改成「推荐阅读」、正文写入含 `<script>` 的 HTML 后，前台只保留 `<p>`/`<ul>`/`<li>`，脚本被清洗；「站点概览」自定义标题与正文替换了内置统计；清空标题/正文并重新勾选后，四张卡片恢复默认内容。

页面尺寸一致性核对（本轮）：用注入脚本在 1440 / 1200 / 1024 / 500 四档窗口下量测 10 个前台页面的 `.feed` 与 `.aside` 实际几何值（1440 宽下首页、社区、商城、文章页、搜索结果、个人页此前就已经一致：`feed 788px @ x=277`、`aside 300px @ x=1077`）。查出的三处不一致已修：①「关于本站」这类独立页面当时没有侧栏，正文被拉到 1100px —— 现在四类页面默认都有侧栏（`sidebar_layout_page` 默认 `announce:1,stats:2,subscribe:3`，新装同样生效），万一后台把某一类关空，正文也收在 788px 并保持左对齐；②页面标题存在三套字号（页面 32px / 文章 34px / 区块 33px），统一成 `clamp(25px, 3.2vw, 34px)`；③社区问题标题 16.5px/720 与首页卡片 16px/700 不一致，统一为 16px/700。另外首页在幻灯片模式下没有 `<h1>`，补了一个 `.sr-only` 的站点标题；桌面端常驻滚动条（`@media (min-width:1025px)` 时 `html { overflow-y: scroll }`，配合 `scrollbar-gutter: stable`），避免长页面与短页面切换时整页左右跳 15px。

多语言与缓存实测：登录页切到 English 后标题变为 `Sign in`、按钮为 `Sign in`，登录后侧栏导航变为 Dashboard / Posts / Content / Sign out，切回中文恢复；新建文章后首页「文章」统计立即 +1、删除后立即回落（说明写请求让侧栏缓存失效），期间侧栏数据仍走缓存。

固定链接与 SEO 实测：把前缀改成 `writing` 后 `/writing/hello-world` 与旧的 `/archives/hello-world` 同时 200，后台与 canonical 都改用新前缀；给文章手填 SEO 标题/描述/分享图/规范链接后，前台 `<title>`、description、og:title、og:image、canonical 全部按手填值输出，勾选「不让搜索引擎收录」后出现 `noindex`；清空后自动回落到标题与摘要。搜索页 canonical 带 `?q=`。

文章批量操作实测：勾选两篇草稿批量发布后状态变为「已发布」；批量移入回收站再恢复均生效；批量删除后列表不再出现。
版本历史实测：同一篇文章连续保存两次后「版本」页有 2 条记录；恢复最旧版本后正文回到旧内容，并新增一条「恢复前快照」；自动保存接口返回 200 且版本页出现「自动保存草稿」卡片；后台文章列表的全选/批量条、编辑页的「历史版本」入口与自动保存徽章布局已截图核对。

新增单元测试覆盖菜单树组装（子项归组 / 孤儿提升 / 三级降级）、`menuActive` 路径匹配、`settingsKVFromForm` 的小部件字段解析；用 CDP 实测拖拽：把第 1 行拖到第 3 行上后 DOM 顺序与刷新后的服务端顺序一致（`1,2,3 → 2,1,3`），并弹出「菜单顺序已保存」，编辑器工具栏按钮与媒体库弹窗在重写 admin.js 后回归通过。

社区互动实测：testuser2 提问后站长用 `@testuser2` 回答，testuser2 收到「@ 提醒」与「有新的回答」两条未读通知；站长关注该问题后，testuser2 再回答会收到关注通知；testuser2 采纳回答后站长收到「你的回答被采纳了」；testuser2 评论回答后站长收到「有新的评论」；站长给 testuser2 发私信后，收件箱出现会话与未读角标，打开会话后未读清零、顶栏小圆点消失；testuser2 举报回答后后台「社区 → 举报」出现记录（目标被删除时显示「目标已被删除」），重复举报被去重，标记「已处理」后从待处理列表移出。

敏感词增强实测：后台添加普通词「坏话」与正则 `re:1[3-9]\d{9}`，白名单填「测试环境」，评论「这里有一句坏话，电话 13800138000，测试环境不算。」在前台显示为「这里有一句**，电话 ***********，测试环境不算。」——正则命中且等长打码、白名单片段未被替换。另有单元测试覆盖普通词 + 正则 + 白名单 + 拒绝模式。

前台多语言实测：侧栏切到 English 后，导航变为 Home / Search / About / RSS feed / Community，顶栏变为 Notifications / Messages / Subscribe / My community，首页 hero 为 Total 10 posts / 4 categories / 27 views / Start reading，社区页与问题页按钮（Ask a question、Follow、Report、Accepted）均为英文；切回中文恢复，文章标题与分类名保持原文。
Logo / 图标与页面宽度实测：后台上传 128×128 PNG 作为 Logo（自动转 WebP）后，前台 `.brand-mark` 变为 `<img>`、`<link rel="icon">` 指向同一文件，`--shell-w` 由 1080 生效（内容区明显收窄）；把 `site_logo` / `site_favicon` 清空、宽度改回 1200 后，前台恢复内置六边形图标与 1200px。`localAssetURL` 只放行 `/` 开头或 `http(s)://`，`javascript:` 等被丢弃，宽度超出 960–1600 回落 1200，均有单测覆盖（`TestSettingsKVFromFormBrandFields`、`TestLocalAssetURL`）。

后台导航折叠实测（CDP）：登 录后台后折叠「系统」分组，`.nav-item.is-hidden` 生效且 `localStorage.cms-nav-collapsed` 记录「系统」；刷新页面分组保持折叠；进入 `/admin/settings` 时该分组自动展开并显示高亮的「设置」，不会出现「当前页被折叠看不到」的情况。

后台菜单与设置页重新归类实测（本轮）：侧栏按功能域分为 6 组——内容（仪表盘 / 文章[分类·标签] / 页面 / 媒体库 / 评论）、社区（问题 / 社区标签 / 举报 / 敏感词 / 命中记录）、商城（商品 / 订单）、外观（主题 / 菜单 / 公告）、用户（用户 / 个人资料）、系统（设置 / 备份）；20 个后台页面逐个访问均 200 且高亮落在正确分组，菜单比一屏长时当前项自动 `scrollIntoView({block:"nearest"})`，实测进入 `/admin/settings` 后侧栏自动滚到「系统」组并露出高亮的「设置」。设置页拆成 6 个页签（常规 / 外观 / 内容 / 社区 / 商城 / 存储与邮件），仍是同一个表单一次提交：`/admin/settings#payment` 这类深链会打开「商城」页签并把地址栏改写成 `#shop`，隐藏页签里的必填项校验失败时会自动切到对应页签（`invalid` 事件捕获阶段处理），避免 Chrome 报「invalid form control is not focusable」。截图：`screenshots/admin-nav.png`、`admin-settings.png`。
安装向导实测（全新临时数据目录 + 空端口）：未安装时 `/` 与 `/admin` 均 302 到 `/install`，安装页可渲染；「测试连接」对 SQLite 返回「连接成功」；提交后 302 到 `/admin/login`，`data/config.json` 写入 `{"driver":"sqlite","dsn":"<绝对路径>"}`，用向导里设置的管理员登录返回 302、`/admin` 返回 200，站点标题按向导填写生效，示例文章按数量生成。已安装后再次访问 `/install` 会 302 回 `/admin`。MySQL / PostgreSQL 的 DSN 拼接有单元测试覆盖（默认端口 3306 / 5432、sslmode 默认 disable、非法驱动报错）；MySQL 已在 8.4 实例上真实联调（见下文「数据库与邮件实测」），PostgreSQL 因本机拉不到镜像仍未联调。

200 篇示例文章实测：`CMS_SEED_DEMO=200` 启动后总数为 210 篇（原有 10 篇 + 200 篇教程），首页分页到第 21 页仍 200，`/archives/md-tutorial-200` 200，`/sitemap.xml` 共 215 条 URL；随机抽查第 100 篇正文约 2500 字，含「系列导航」上下篇链接、「核心要点」「最小示例」代码块、「常见坑」「常见问题」「小结」共 14 个二级标题；重复执行不会产生重复文章（按 slug 跳过）。

示例内容整理实测（本轮）：把 200 篇 `md-tutorial-*` 从 `publish` 改为 `draft`（只改状态、不删数据，后台筛选草稿可以改回）后，首页显示「共 10 篇内容」，`/sitemap.xml` 剩 17 条 URL，`/archives/md-tutorial-001`、`/archives/md-tutorial-050` 均 404，`/?page=2` 仍 200；保留的 10 篇文章各配一张 1200×750 WebP 封面（写入 `media` 表并回填 `posts.featured_image`），首页 10 张卡片全部出图、文章页 `og:image` 指向封面；`id=11` 的「移动端的排版细节」修掉了中文 slug（改为 `mobile-typography`）、补了分类「设计观察」与摘要、正文里误写成 `` `n `` 的换行恢复成真换行；两张横幅换成深色新图并改指向 `/archives/go`，公告正文与链接同步更新。改库前用 sqlite3 备份 API 另存了一份 `data/cms.db.bak-<时间戳>`。
本轮新增能力实测：

- 相对时间与文案：切到 English 后文章页显示「6 hours ago」、通知页显示「just now / minutes ago」、归档与导航均为英文；中文界面不变。
- 通知偏好：关闭「回答提醒」后，他人再次回答不再产生 answer 通知；`@` 提醒与私信提醒不受影响。
- 敏感词命中：添加普通词后，成员评论「再来一句坏话做测试」被等长打码，后台「社区 → 命中记录」出现 1 条（已打码、命中词、查看链接指向原评论），单条删除与清空均生效。
- 私信黑名单与搜索：`/messages?q=评审` 只显示命中的会话并展示命中片段；拉黑后双方发送均被拦下（提示「你已把对方加入黑名单」/「对方已将你加入黑名单」），被拉黑方的会话从收件箱隐藏、出现在 `/messages/blocked`，解除后恢复。
- 邮件：只验证了「未配置 SMTP 时提示未启用」的分支；后续用本机 SMTP 收件端做了真实投递实测（见「数据库与邮件实测」）。

本轮（前端收尾 / 备份 / 缓存 / 邮件与命中统计）实测：

- 公告：设置页只剩「显示公告」开关与面板标题，正文/链接/时间挪到 `/admin/announcements`；新建一条带正文与链接的公告后首页出现 `.announce-list`，按发布时间倒序、日期列 + 可展开正文 + 「查看详情」链接；删除后立即消失。老库里的 `announce_content` / `announce_link` 只在首次启动迁移成一条公告，之后即使清空也不会重复生成（`announce_migrated` 标记）。
- 侧栏排序：设置页的序号输入框换成隐藏域 + ↑↓ 按钮，提交后 `sidebarLayoutForms` 按存储顺序回显；曾出现过「未启用模块的默认序号与已存序号撞号、顺序错乱」的 bug，已改为先排已存模块再补未出现模块，并有单测锁定（`TestSidebarLayoutFormsFollowStoredOrder`）。
- 外观对齐：整页改成居中容器三栏（`.shell` 为 `max-width:1400px` 的两列 grid：左栏 240px + 正文，正文内部再分 `feed` + 300px 右栏，列间距 12px，容器左右各留 24px 内边距，所以 1440 宽下左栏离窗口 37px、右栏结束在 1389px）；左栏是容器内 `position:sticky` 的透明导航（品牌竖排、白底搜索、蓝底激活项、分类常显、底部「主题 + 语言」并排、登录/注册主按钮）；正文是单列大条目（192×120 缩略图 + 16px/700 标题 + 13px 两行摘要 + 右对齐时间，卡片 18px 圆角、20px 内边距、双层柔和阴影），区块头是 33px/750 大标题 + 行内副标题 + 胶囊筛选；右栏是白底 18px 圆角小部件（公告 / 概览 / 热门 / 回复 / 订阅），由后台「侧栏方案」控制；分享 / 回顶按钮固定在窗口右下角，≤1024 变抽屉并隐藏右栏与按钮。实测 1440 宽：`feed 788px`、`aside 300px`、卡片实测 `radius 18px / padding 20px / 缩略图 192×120 / 标题 16px 700 / 摘要 13px / 区块标题 33px 750`，与参考站实测值一致；430 宽下按钮与右栏都隐藏、卡片单列。
- 备份：`/admin/backup/download` 下载的 zip 含 `cms.db` + `uploads/*` + `manifest.json`（278 KB），恢复同一份快照后公告、附件、登录态都回到备份时状态，旧库保留为 `cms.db.bak-<时间戳>`；用上一轮会话之前下载的旧快照恢复会跳回登录页，属预期。单测覆盖 zip-slip（`../evil.sh`）、未知条目、缺库、坏库、伪造 `manifest.json` 五种拒绝路径。
- 缓存：`/static/front.css?v=<hash>` 返回 `Cache-Control: public, max-age=31536000, immutable`，带 `If-None-Match` 再次请求 304 且响应体为空；不带 `v` 时降为 1 小时；`/uploads/2026/12/*.webp` 为 30 天；首页 HTML 返回强 `ETag` + `no-cache`，同一 cookie 下二次请求 304。注意用 PowerShell 5.1 的 `curl.exe -H` 传 ETag 时要写成 `W/\"…\"`，否则引号会被吞掉，看起来像 304 不生效。
- 敏感词命中：列表页新增「当前筛选命中 / 涉及成员 / 高频命中词」三张统计卡与来源分布，`/admin/forum/hits/export.csv` 导出带 UTF-8 BOM，命中词里的 `=`、`+`、`-`、`@` 开头会被加 `'` 转义防公式注入；单测覆盖聚合排序、来源中文标签、去重成员数、CSV 表头与行数。
- 邮件：多条通知按 3 分钟窗口合并成一封（超过 50 条立即发），同时产出纯文本与 HTML 两个版本，正文带退订链接；退订令牌是 `HMAC(站点密钥, "unsub:<用户ID>")`，链接可直接打开确认页，提交后只关闭邮件、站内提醒保留，换一个站点密钥（新库）后旧令牌立即失效。`/admin/settings/mail-test` 会同时发 HTML 版本；真实投递已用本机 SMTP 收件端实测（见「数据库与邮件实测」）。主题、纯文本、HTML 三个模板都能在「设置 → 邮件通知」里改（`mail_tpl_digest_*` / `mail_tpl_test_*`，变量 `{site}` `{name}` `{count}` `{items}` `{unsubscribe}`），每次投递（含失败原因）写入 `mail_logs` 表，可在「设置 → 发信记录」查看，默认保留 30 天（`mail_log_retention_days`）。

本轮（头像与身份标识）实测：

- 头像：后台上传 96×96 PNG 作为站长头像后，`users.avatar` 写入 `/uploads/2026/12/<hash>.webp`（媒体库同步多一条记录），文章页作者行、评论区、侧栏「最新回复」、资料页都换成 `<img>`；清空后回落首字。上传走 `avatarFromForm`（`avatar_file` 优先，其次 `avatar` 地址），站内路径或 http(s) 外链才收，`javascript:` / `data:` / `//` 被丢弃。
- 身份标识：`roleTitle` 映射站长 / 编辑 / 作者 / 普通用户，评论与问答按角色渲染徽章；未登录评论显示「游客」。以站长身份发评论（默认进待审核，后台批准后）页面输出 `<a href="/u/admin">站长</a><span class="role-badge">站长</span>` 与头像，游客评论仍是首字 + 「游客」。
- 资料页：`/u/admin` 200 且含头像、角色徽章、`@admin`、简介、加入时间、文章/提问/回答/评论统计、最近发布与最近提问；`/u/nobody` 404。资料页的统计键用 `counts` 而不是 `stats`，否则会命中侧栏的社区分支渲染出「社区概览/热门标签/贡献榜」。
- 后台：`/admin/users/new` 与 `/admin/users/edit/:id` 都多了「头像地址」「上传头像」两个字段（表单 `enctype=multipart/form-data`），角色下拉多了「普通用户 member」（可登录前台、无后台权限）。
- 单测：`TestRoleTitle`、`TestCleanAvatarURL`、`TestPublicUserProfilePage`（含 404）、`TestLoggedInCommentKeepsIdentity`（评论写入 `user_id`、使用账号昵称与邮箱、批准后渲染资料页链接与徽章）。
- 顺带修掉一个样式冲突：社区的 `.comment-form { display:flex }` 也命中了博客评论区表单，导致「发表评论」标题竖排、字段挤一行；已把该规则收窄为 `.q-detail .comment-form, .answer .comment-form`。

页脚实测：设置页「页脚文字」改成 textarea 且支持 HTML（写入 `© 2026 拾光笔记 · 由 <a href="/page/about">拾光</a> 用 Go 搭建` 后前台渲染成链接，并自动补 `rel="noopener noreferrer"`）；新增「页脚链接」按「文字|链接」每行一条，`mailto:`、`//` 开头等非法地址被丢弃，最多 8 条、文字截到 20 字，留空回落默认的 RSS / 关于 / 管理后台。页脚也从正文列移到页面级容器（`max-width:1400px; margin:0 auto`），实测 `.foot` 左缘 13px、宽 1400px、中心 713px 与视口中心一致；单测覆盖 `parseFooterLinks` 与 `cleanLinkURL`。

商城与自动加载实测（本轮）：用 `.tmp/shop_test.py`（urllib + cookie 会话，20 条断言）跑了一遍完整流程——后台建商品（价格填 `12.5`，前台渲染成 `¥12.50`，库存 3）→ `/shop` 与详情页出现该商品 → 登录后下单 2 件（订单号 `OD20261208…`，302 到 `/orders/<订单号>`）→ 详情页库存变为「库存 1」→ 再下 3 件被库存校验拦下 → 后台订单列表出现该单、取消并写处理备注 → 库存回到「库存 3」→ 匿名访问 `/orders/<订单号>` 被 302 到 `/login?next=/orders` → 删除该商品时因为已有订单改为下架而不是物理删除。20 条断言全部通过，测试数据跑完已清理。
首页自动加载用 headless Edge 的 `--dump-dom` 验过：`posts_per_page` 设成 6 时首页初始 6 张卡片、`#feedMore` 带 `data-next="/?page=2"`；把视口拉到 2600px 让按钮进入 `IntersectionObserver` 的 600px 预加载范围后再 dump，DOM 里变成 10 张卡片、按钮带 `hidden`、提示文字为「已经到底了。」——说明 fetch + DOMParser 追加、按钮隐藏、到底提示三条分支都走通了。示例站因此把每页文章数调成 6（原来 10），好让「加载更多」在首页可见。

在线支付实测（本轮）：单测 `internal/cms/pay_test.go` 覆盖签名固定向量（易支付与虎皮椒同规则，`sign` 与 `hash` 两个字段名都验）、密钥为空 / 金额被改 / 字段名不对三种拒绝路径、金额分元互转、`epaySubmitURL` 的 `submit.php` 补全与重复补全、`ready()` 五种参数组合、以及 `completePay` 的订单不存在 / 网关不符 / 金额不符 / 首次成功 / 重复通知幂等 / 已取消订单六条分支。端到端用 `.tmp/pay_e2e.py`：脚本起一个本地假网关（Python `BaseHTTPRequestHandler`）加一个独立的临时实例（`:8095`，独立 `CMS_DATA_DIR`），26 条断言全部通过——易支付下单 302 到 `submit.php?...` 且假网关侧验签通过、`money=25.00`、`notify_url` 指回本站；模拟通知后订单变 `paid` 并写入交易号；重复通知仍回 `success` 且交易号不被覆盖；金额改小后回 `fail`；虎皮椒下单 POST JSON 侧验签通过、`total_fee=12.50`、`trade_order_id` 一致、PC UA 渲染二维码页（含 `qr.png` 与「扫码支付」）、POST 通知后订单 `paid` 并显示交易号；最后走后台「设置」表单验证了 `pay_enabled` / 渠道 / 账号写入、密钥留空不覆盖、虎皮椒网关留空回默认。跑完临时实例与假网关都已关闭，演示库未被改动。

两步验证与登录审计实测（本轮）：单测 `internal/cms/twofa_test.go` 覆盖 RFC 6238 向量（T=59 → 287082 等）、前后各一个步长接受 / 超过拒绝、错误密码写入审计、后台登录密码通过后停在校验页（标题「两步验证」、无会话）、错误验证码 401 且 `login_logs` 记为 `method=2fa` / `reason=totp`、正确验证码 302 并建会话、前台登录同样走两阶段且跳回 `/community`、个人资料「生成密钥 → 错误码不开启 → 正确码开启 → 密码+验证码关闭」全流程、登录审计页按成功 / 失败筛选。全量 `go test ./internal/cms/ -count=1` 通过。

## 数据库与邮件实测（本轮）

数据库：用容器 `mysql:8.4`（端口 3307，库 `gocms`，utf8mb4）做真实联调。启动时自动迁移 28 张表（含商城 `products` / `orders`）并写入默认站点配置；`admin` 登录（302 → `/admin`）、后台仪表盘/文章/评论/分类/标签/媒体/菜单/公告/设置/用户/主题/社区五个页面/资料页/页面编辑/版本历史/媒体 JSON 全部 200；发文走 `POST /admin/posts/save` 后 `/archives/mysql-smoke-post` 200 且标签、分类正确，首页出现该卡片；社区注册后自动登录、提问后 `/community/q/1` 可访问；MySQL 下后台备份页的 zip 内含 `dump.sql` + 附件，已在 `gocms` 库上做「下载 → 改数据 → 恢复」往返验证。

修掉三处只有 MySQL 才暴露的问题：

- `settings.key` 在 MySQL 里是保留字，`"key = ?"` 写法直接让启动失败（`Error 1064 near 'key = ?'`）。改成 `Where(&Setting{Key: k})` 让 GORM 自动加反引号（`app.go:194`、`app.go:315`）。
- 论坛「注册趋势」原本按 SQL 日期函数分组，MySQL 的 `DATETIME` 是不带时区的墙上时间、PostgreSQL 的 `timestamptz` 带时区，在 UTC+8 凌晨会把「今天」算成昨天。现在改为把 `created_at` 取回后在 Go 里按本地时区逐日分桶（`forum.go:372`），不再依赖各驱动的日期函数。
- 反向代理终止 HTTPS 时 `c.Request.TLS` 为空，登录 Cookie 一直不带 `Secure`。新增 `requestSecure()` 同时识别 `X-Forwarded-Proto`（`render.go`），会话 / CSRF / Flash 三处 Cookie 统一使用；实测带 `X-Forwarded-Proto: https` 的响应为 `cms_csrf=…; HttpOnly; Secure; SameSite=Lax`，不带该头则没有 `Secure`。

新增集成测试 `TestDatabaseDialect`（`internal/cms/dialect_integration_test.go`），用 `CMS_TEST_MYSQL_DSN` / `CMS_TEST_PG_DSN` 门控，未设置时 skip，不会污染日常 `go test`。覆盖：站点设置读写与 upsert、文章排序分页（`published_at desc, id desc` + Limit/Offset）、分类与标签预加载、模糊搜索、浏览量自增、论坛标签聚合（`count(*)` + 多表 Join + 排序）、注册趋势统计。本机 MySQL 8.4 与 PostgreSQL 16 两个分支都通过。

PostgreSQL：本机 Docker Hub 直连拉取镜像失败（`registry-1.docker.io ... EOF`），改用镜像源 `m.daocloud.io/docker.io/library/postgres:16-alpine` 起了容器 `gocms-postgres`（`5433->5432`，库 `gocms_it`），`TestDatabaseDialect` 通过；`TestLogicalBackupRoundTrip` 也在 PostgreSQL 上通过（备份 → 删除/新增数据 → 恢复 → 校验 → 恢复后继续新增），确认 `TRUNCATE ... CASCADE` 与 `setval` 序列修正在真实库上有效。复验命令见 `DEPLOY.md` 第 5 节。

邮件：用标准库写了一个最小 SMTP 收件端（`.tmp/smtp_sink.py`，127.0.0.1:2525，支持 EHLO/MAIL/RCPT/DATA，不支持 STARTTLS），后台「设置 → 保存并发送测试邮件」真实投递成功：抓到 `multipart/alternative`（`text/plain` + `text/html`，都是 base64），中文主题按 RFC 2047 编码。本机发出的邮件缺 `Date` 与 `Message-ID` 会被不少邮件服务判为可疑，已补上（`mailer.go`）。把 SMTP 端口改成没有监听的 2527 后，后台提示里原样出现 `dial tcp 127.0.0.1:2527: connectex: No connection could be made…`，失败路径也没问题。

构建与部署：`scripts/build.ps1`（Windows，支持 `-Targets`、`-Version`、`-NoArchive`）与 `scripts/build.sh` 用 `CGO_ENABLED=0 -trimpath -ldflags "-s -w"` 产出 windows/amd64、linux/amd64、linux/arm64 三个目录与压缩包，把模板、静态资源、主题、`assets/`、`DEPLOY.md` 一并打进去。实测 `dist/gocms-windows-amd64.zip` 18.2 MB、`dist/gocms-linux-amd64.tar.gz` 17.2 MB。`DEPLOY.md` 覆盖产物结构、环境变量、三种数据库、systemd 与 Windows 服务、Nginx 反向代理（含 `X-Forwarded-Proto` 与上传体积）、备份升级、上线安全清单和排查表。

## 内容标签侧栏与标签页

- 首页、文章页与分类归档的右栏新增「热门标签」模块：按已发布文章数倒序取前 12 个，标签胶囊链到 `/tag/:slug`，底部「全部标签」链到新增的 `/tags` 页（全量标签 + 文章数，空态有提示）。模块走现有侧栏管线，后台「设置 → 侧栏」可按页面类型排序、勾选或关闭；独立页面默认不挂，仍可手动勾选。
- 数据取自已发布的 `posts` 与 `post_tags`，草稿和独立页面上的标签不计入；结果复用 `frontSidebarData` 的 30 秒缓存，文章发布/删除后最多延迟 30 秒刷新。
- 迁移 14（`content-tags-sidebar`，`Version: 14`）给已显式保存过布局的 `home` / `post` / `archive` 追加 `post_tags:99`，空值、`none` 与已含该模块的布局不动；新装站点的默认布局直接带 `post_tags`。升级后无需手工改设置。
- 英文界面补齐两条文案；`README.md` 特性列表同步。
- 验证：`internal/cms/tags_public_test.go` 覆盖计数（只算已发布文章）、首页/文章/分类三处侧栏渲染、`/tags` 页与迁移幂等；`go test ./internal/cms -run 'TestParseSidebarLayout|TestContentTags|TestMigrateContentTagsSidebar'` 通过，全量 `go test ./...` 通过。

## 社区指南

- 新增 `/community/guide` 指南索引页：读取「使用帮助」标签下的社区问题，按创建顺序排列，显示序号、预计阅读分钟、标题、摘要、标签与作者；每篇教程仍是普通问题，可直接评论、搜索并出现在标签页。
- 社区首页头部加「社区指南」入口，带「使用帮助」标签的问题在列表和详情页显示「指南」徽章；英文界面补齐对应文案。
- 线上库已写入 11 篇按功能拆分的图文教程（入门、内容发布、分类标签、媒体库、页面菜单、社区问答、通知私信、评论审核、商城订单、优惠券退款、站点设置与备份），并把「社区指南」菜单从 `/community/tags` 指向 `/community/guide`。
- 验证：`TestCommunityGuide` 覆盖指南页只收「使用帮助」标签、社区页入口与徽章；`go test ./internal/cms -run 'Community|Guide'` 通过，11 篇详情页均返回 200，`/community/guide` 与菜单链接线上实测 200。
- 注意：教程正文是线上数据，不在迁移里；全新安装的站点指南页为空，需要按需导入内容。

## 自定义文件选择与下拉

- 前台资料设置、后台用户/资料/备份页的文件选择不再显示浏览器原生的「选择文件 / 未选择文件」：`.file-pick` 用透明原生 input 覆盖整行，自绘蓝色按钮，选中后由 JS 显示真实文件名；仍保留原生 input 的表单提交能力。
- 前台与后台所有普通 `<select>`（语言、存储驱动、角色、状态筛选等）展开时改为站点自绘面板：原生 select 继续负责表单值、`change` 事件和键盘操作，脚本只拦截 `mousedown` / `click`，按选项生成固定定位的 `.pick-menu`；支持方向键、Enter/Space、Esc、点击外部关闭，窗口缩放时重新定位。
- 未引入依赖、未新增构建步骤；安装向导的独立页面不加载 `admin.js`，其 `pg_ssl` 仍是原生 select。
- 验证：Edge headless 预览前台/后台控件；CDP 真实鼠标点击验证下拉展开、选项点击后 `select.value` 与 `change` 事件同步、菜单关闭；线上首页语言下拉实测 `menus=1`、2 个选项。`static/front.js`、`static/admin.js` 通过 `node --check`。

## 后续可以做的

1. 从 SQLite / MySQL 迁移数据到另一种数据库的向导（目前只有备份包恢复，且要求同版本表结构）
2. 安装向导补充目录写权限检查、HTTPS 提示、导入已有站点配置
3. 邮件：退订原因收集、模板变量校验（模板替换、预览与测试发送已支持）
4. 商城：按地区 / 重量计费的运费模板；多实例下库存与优惠券扣减的分布式锁（发票、退款流水与部分退款已完成；退款仍按业务人工到商户后台操作，不接渠道退款 API）
5. 缓存：CDN 整页共享缓存需要先改造「每会话一个 CSRF token」（按 Cookie 分键的样例与风险已写进 `DEPLOY.md` 第 7 节）
6. 数据库结构迁移：改列类型、拆表这类 SQLite 做不到的变更仍需手写迁移步骤（步骤已写进 `DEPLOY.md` 第 5 节；`schema_migrations` 台账与 `gocms migrate` 已支持）
7. 性能：MySQL / PostgreSQL 搜索仍是 `LIKE`，外部搜索引擎（Meilisearch 之类）未接；SQLite 已换 FTS5（trigram，3 字以上走索引）
8. 示例文章正文偏短（保留的 10 篇多为 130–420 字的短记），要当作品集用可以再扩写成完整长文
9. 真机浏览器回归：360 / 375px、深色切换、购物车、私信、后台仪表盘仍需人工过一遍（沙箱无浏览器）

> 已完成：安装向导与 SQLite / MySQL / PostgreSQL 支持、200 篇 Markdown 教程示例、主题系统（`themes/` 目录 + 外观设置）、富文本编辑器、媒体库批量删除与替换、菜单二级子菜单与拖拽排序、菜单与侧栏开关、侧栏小部件自定义标题/内容、批量操作/版本历史/自动保存、固定链接与 SEO 字段、后台与前台中/英界面、缓存层、后台 UI 视觉升级、编辑器上传与媒体库选择、对象存储、社区通知/@ 提醒/关注/举报/私信、敏感词正则与白名单、通知偏好与邮件通知、敏感词命中记录、私信黑名单与搜索、相对时间与剩余文案翻译、按页面类型配置侧栏模块、多条站点公告、侧栏顺序 ↑↓ 调整、SQLite 备份下载与恢复、静态资源内容指纹与 ETag/304、通知邮件合并与 HTML 版本 + 退订链接、敏感词命中聚合与 CSV 导出、前台外观对齐参考站（固定左栏 + 单列大条目 + 悬浮工具条）、用户头像上传与站长/编辑/作者/普通用户/游客身份徽章、成员资料页 `/u/:username`、示例内容整理（200 篇教程转草稿、保留的 10 篇配封面图、横幅与公告改指向现存文章、截图更新）、MySQL 8.4 真实联调与方言修正（保留字、按天统计、备份分支）、跨数据库集成测试、反向代理下的 Secure Cookie、SMTP 真实投递实测、跨平台构建脚本与 `DEPLOY.md` 部署手册、商城（商品 / 下单 / 库存扣减与回补 / 后台订单处理）、在线支付（易支付通用网关 + 虎皮椒，验签 / 金额校验 / 幂等回调 / 二维码轮询）、首页信息流滚动到底自动加载（保留按钮与分页兜底）、前台页面尺寸与标题字号一致性修正、订单单向状态机与退款（退款说明、二次确认、可选的库存回补、退款流水）、MySQL / PostgreSQL 逻辑备份与在线恢复、商城运费与优惠券（满额免运费、金额/百分比券、次数与有效期校验、条件更新防超发、取消退券 / 退款不退券）、PostgreSQL 16 容器真实联调、按天统计的本地时区修正、版本号注入与 `gocms version`、schema 版本降级保护、升级前自动备份、每日定时备份与保留/校验/异地目录、后台订单 CSV 与按天对账报表、举报 CSV 导出与「全部」筛选修复、可编辑邮件模板与发信记录、SEO 设置页（sitemap 开关/分类标签/RSS 条数/robots/JSON-LD）与 sitemap ETag、搜索 `LIKE` 转义与 noindex、SQLite FTS5 中文搜索索引（trigram，迁移 5 `search-fts` + `gocms reindex`，3 字以上走索引、短词回退 LIKE）、TOTP 两步验证与登录审计（迁移 6 `auth-2fa-audit`，后台与前台双阶段登录 + `login_logs` 审计页）、两步验证恢复码（迁移 7 `auth-recovery-codes`，10 个一次性码、SHA-256 哈希、单次使用、登录可替代动态码）。

> 已完成（2026-12 补记，原「后续可以做的」里已经做完或过期的条目）：举报申诉与审核队列（`forum_moderation.go`、`/admin/forum/moderation`、`/admin/forum/appeals/:id`）、备用邮箱（登录第二步与登录失败页可用备用邮箱收验证码）、订单发票打印（`/admin/orders/:id/invoice` + `templates/admin/invoice.html`）、异地登录告警（`login_alert.go`：新 IP 登录成功后写「安全」站内通知并给账号邮箱发提醒，同 IP 不重复、首次登录无基线不告警）、备份恢复演练脚本（`scripts/restore-drill.ps1` / `scripts/restore-drill.sh`）、`DEPLOY.md` 补齐部署拓扑与单实例约束、CDN 按 Cookie 分键样例、对象存储生命周期规则。

## 2026-12-13 安全与性能加固

一轮针对「安全边界、写放大、移动端回归」的集中优化，共 20 项，全部有代码与测试对应。

### 安全

- 登录与两步验证限流改为「真实客户端 IP（`c.ClientIP()`）+ 账号维度（10 次 / 15 分钟）」双层。可信代理收紧到 `127.0.0.1,::1` 后，直连客户端无法再用伪造的 `X-Forwarded-For` 换桶；账号维度计数保证反代后面同一出口 IP 的不同账号互不牵连。用户不存在或哈希为空时也跑一次同 cost 的 bcrypt 比较，避免按响应时间枚举账号。
- 后台新增「可信反向代理」设置项（`trusted_proxies`，支持 IP / CIDR，逗号分隔），保存时校验格式，非法值直接提示；未配置时只信任本机代理。
- 后台商城路由（商品、订单、优惠券、报表、导出、开票、改状态、填单号）统一收进管理员角色组，作者 / 编辑角色不再能查看订单等客户信息。
- 支付回调金额为空时直接拒绝（原先跳过校验，等于允许伪造或漏传金额）。
- 上传文件按文件头魔数复核扩展名（jpg / png / gif / webp / pdf），图片在解码前限制 4000 万像素，防伪造类型与解压炸弹。
- 备份加密升级为 `GCMSENC2`：magic + 随机 16 字节盐 + 迭代次数（100000，读取时限制 1000–1000 万防 DoS）+ nonce，密钥用 PBKDF2-HMAC-SHA256；旧 `GCMSENC1` 备份仍可解密。
- 安装向导：已安装后一律 404；非本机请求必须携带 `install_token`（本机免令牌），令牌写入日志、设置表并在安装页表单里回填，远程安装不会再被裸奔的 `/install` 打穿。

### 性能

- 设置项读取改为进程内 60 秒快照（`settingsSnapshot` / `setting` / `settingsMap`），每个后台请求的配置查询从 3–5 次全表读降到 0–1 次；任何保存立即失效，不等 TTL。
- 媒体缩略图映射加 10 分钟 / 4096 条缓存，替换与删除时整表失效；媒体库不再为每张图各查一次库。
- `media.url` 加索引（迁移 13 `media-url-index`），缩略图查找走索引。
- `/static/`、`/uploads/`、`/theme.css` 不再经过访客会话查询。
- 文章浏览量改为内存批量累加（64 次或 2 分钟落库），公开页 GET 不再每次写库。
- 缓存失效只发生在成功的写请求（状态码 < 400），GET 与失败的 POST 不再清空全站缓存。
- 社区帖子列表的回答评论由「逐条回答各查一次」改为一次 `IN` 查询。

### 前端

- 移动端 hero 内边距不再被桌面设计规范覆盖（360px 下左右 22px）。
- 购物车表格在窄屏只横向滚动表格本身，不再撑破整页。
- 前台抽屉关闭后 `visibility:hidden`，Tab 不再聚焦到屏幕外的导航；点击箭头不再误关抽屉。
- 深色模式下私信提示块、大图查看器改用主题变量（二维码白底保留）。
- 文章封面声明 16:9 宽高比并补 `width`/`height` 属性，消除 CLS。
- `resize` 监听加 150ms 防抖、`scroll` 监听加 `{passive:true}`；后台仪表盘柱状图补 `role` / `aria-label` / 屏读文本。

### 迁移与兼容

- schema 版本 13；`migrations_test` 断言迁移表严格升序且末条版本等于 `SchemaVersion`，防止新增迁移时插错位置。
- 旧备份格式、旧安装流程（本机安装）保持可用。

### 遗留

- 中文后台「外观 / 区块」等页面仍有 82 个未翻译键，本轮未做（需要人工级翻译，机器直译会破坏语气）。
- 后台用户列表仍一次加载全部用户，未分页；只在几千人以上才有感知。
- 本轮未做真机浏览器回归（沙箱无浏览器、未占用 8080 端口）：360 / 375px、深色切换、购物车、私信、后台仪表盘建议人工过一遍。

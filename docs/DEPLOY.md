# GoCMS 部署手册

面向「把 GoCMS 放到一台服务器上长期跑」的场景。开发调试看 [README](../README.md)，这里只讲部署。

## 0. 最快上线

两种方式任选一种。生产数据库只提供 MySQL / PostgreSQL（SQLite 仅用于本地构建、测试与旧站兼容，不在部署流程中提供）。上传文件、`config.json`、备份都在 `CMS_DATA_DIR`（Docker 容器里是 `/app/data`），数据库在 MySQL / PostgreSQL 里，**生产备份 = 数据库逻辑备份 + 这个目录**。

### docker compose（推荐，默认 MySQL 8.4）

```bash
git clone https://github.com/makessr/go-cms
cd go-cms
cp .env.example .env     # 可选；两份 compose 都已带默认值
docker compose up -d
```

仓库根目录的 `docker-compose.yml` 起 `gocms` + `mysql:8.4` 两个服务。首次启动会自动建库、迁移并写入 `.env` 里的管理员（`CMS_ADMIN_USER` / `CMS_ADMIN_PASS` / `CMS_ADMIN_EMAIL`，默认 `admin` / `admin123` / `admin@example.com`），所以打开 <http://localhost:8080> 就是已安装的站点。数据库账号密码同样来自 `.env`（`CMS_DB_USER` / `CMS_DB_PASSWORD` / `CMS_DB_NAME` 默认 `gocms`，MySQL root 默认密码 `gocms-root`），**上线前请改成强密码**。想走安装向导，把 compose 里的 `CMS_DB_DRIVER` / `CMS_DB_DSN` 两行删掉再启动（向导只提供 MySQL / MariaDB 与 PostgreSQL，不再显示 SQLite 选项）。

### docker compose（PostgreSQL 16）

```bash
docker compose down      # 两份 compose 共用项目名与 gocms-data 卷，切换前必须先停掉 MySQL 这一套
docker compose -f docker-compose.postgres.yml up -d
```

`docker-compose.postgres.yml` 起 `gocms` + `postgres:16-alpine`，数据库数据在 `postgres-data` 卷，库/用户/密码默认同样是 `gocms`；`CMS_DB_DRIVER=postgres` 与 DSN 已配好。两个 compose 的卷、容器名与切换细节见第 2 节。

### 二进制包

从 [GitHub Releases](https://github.com/makessr/go-cms/releases) 下载对应平台的包，用同目录的 `SHA256SUMS` 核对校验和后解压。二进制包本身不带数据库，启动前先按第 5 节准备好 MySQL / PostgreSQL 的库与账号，在产物根目录执行：

```bash
./gocms        # Linux / macOS
.\gocms.exe    # Windows
```

浏览器打开 <http://localhost:8080> 完成安装向导（选择 MySQL / PostgreSQL，填好连接参数后可先「测试连接」）。生产环境务必把 `CMS_ADDR` 绑到 `127.0.0.1:8080` 并在前面配 Nginx（见第 7 节），同时把 `CMS_BASE_URL` 设为站点对外地址，保证 RSS 与支付回调里的链接正确。

## 1. 产物与目录

`scripts/build.ps1`（Windows）或 `scripts/build.sh`（Linux/macOS）会生成：

```
dist/gocms-linux-amd64/
  gocms              可执行文件（Windows 上是 gocms.exe）
  templates/         模板，改完不需要重新编译
  static/            前台与后台的 CSS/JS
  assets/            ip2region_v4.xdb，用于评论/提问的归属地
  themes/            可切换的主题（paper / midnight）
  docs/DEPLOY.md
  README.md
  data/              运行期数据（数据库、上传、备份、config.json）
    uploads/
```

运行期只依赖当前工作目录下的这几个目录，所以**启动时的工作目录必须是产物根目录**（或把 `CMS_DATA_DIR` 指到别处）。数据库、上传文件都写在 `data/` 下，备份就是备份这个目录。

## 2. 部署拓扑与单实例约束

**当前版本只支持单实例**：同一份 `CMS_DATA_DIR` 只能由一个 gocms 进程读写，也不要把流量分摊到多个进程或多台机器上（数据库换成 MySQL / PostgreSQL 只解决并发与容量，不改变「应用进程只能一个」）。限制不在前端，而在四处进程内状态与单机假设：

| 位置 | 现状 | 多实例的后果 |
| --- | --- | --- |
| 登录失败限流 | 进程内 map（`auth.go:190` 按客户端 IP 计数，`auth.go:239` 再按账号 10 次 / 15 分钟），重启清零 | 每个实例各记各的，攻击者轮换实例即可绕过；反代后没有可信代理配置还会共用一个桶 |
| 运行指标 | 进程内计数器和环形窗口（`metrics.go`，后台 `/admin/metrics`），重启清零、不聚合 | 每台机器只看到自己那部分流量，告警与容量判断失真 |
| 库存 / 优惠券扣减 | 依赖单机数据库事务与条件更新（`CHANGELOG.md` 已知限制） | 多实例并发下单会超卖；要跨实例必须改成数据库行锁或分布式锁 |
| 备份调度与设置缓存 | 自动备份调度器在每个进程里各跑一份；后台「系统 → 站点设置」的缓存失效只在当前进程内广播 | 多实例会重复上传、重复裁剪；改了站点设置后另一台继续返回旧页面直到 TTL 到期 |

会话本身已经落在数据库（跨实例可读），CSRF 是双提交 Cookie（不依赖服务端 session），所以这两项不是首要阻塞，但在限流和指标外置之前仍应让同一访客固定落到同一实例。

推荐拓扑（单机、足够跑个人站与低并发团队站）：

```
访客 / 后台 ──HTTPS──▶ Nginx / Caddy ──127.0.0.1:8080──▶ 1 × gocms
                         │                                │
                         ├─ 静态资源 /uploads 直接读磁盘   ├─ CMS_DATA_DIR（本地盘，定时备份）
                         └─ TLS、gzip、限流（可选）         └─ MySQL / PostgreSQL（compose 内置或独立部署）
```

- 一个 Nginx（或 Caddy）+ 一个 gocms 进程 + MySQL / PostgreSQL 就是完整生产形态；数据库选 MySQL 还是 PostgreSQL 不改变「应用进程只能一个」。
- gocms 只监听 `127.0.0.1`，HTTPS 与静态资源交给反向代理（配置见第 7 节）；`CMS_DATA_DIR` 放本地盘并单独做快照备份，不要放 NFS 后让多个进程共享。
- 数据库独立部署时，仍然只启动一个 gocms 进程；数据库可以主从/托管，但应用侧不要横向扩。

### Compose 部署形态与切换

| 配置文件 | 容器 | 数据库卷 | 应用卷 | 默认数据库账号 |
| --- | --- | --- | --- | --- |
| `docker-compose.yml` | `gocms`、`gocms-mysql`（`mysql:8.4`） | `mysql-data` | `gocms-data` | 库/用户/密码 `gocms`，root 密码 `gocms-root` |
| `docker-compose.postgres.yml` | `gocms`、`gocms-postgres`（`postgres:16-alpine`） | `postgres-data` | `gocms-data` | 库/用户/密码 `gocms` |

- 两份 compose 共用项目名与 `gocms-data` 卷（挂到 `/app/data`，放上传文件、`config.json` 与本地备份）；数据库数据分别落在 `mysql-data` / `postgres-data` 卷。**切换数据库前必须先 `docker compose down` 停掉当前一套**，再启动另一份 `-f` 配置，否则同项目名、同容器名与卷会冲突。
- `gocms` 通过 `depends_on` 等数据库 `healthcheck` 通过后再启动；连接参数来自 `.env` 的 `CMS_DB_USER` / `CMS_DB_PASSWORD` / `CMS_DB_NAME`（以及 MySQL 的 `MYSQL_ROOT_PASSWORD`）。
- 切换后是空库：需要把数据带过去时，按第 10 节「换数据库（dump / load）」导出导入；`gocms-data` 卷里的 `uploads/` 会随卷保留，但两个数据库的数据卷互不相通。

扩容前必须先改造的四项，缺一项都不要加进程：

1. **限流外置**：把登录、两步验证的失败计数挪到 Redis（或交给网关 / WAF），保留 IP + 账号两个维度并设过期时间；否则多实例限流形同虚设。
2. **库存 / 优惠券用行锁**：`SELECT ... FOR UPDATE` 或乐观版本号 + 条件更新，在事务里完成扣减与回补；目前实现仍是单机数据库事务，跨实例需要改成行锁或分布式锁。
3. **指标外置**：接 Prometheus exporter / push gateway 或 Redis 聚合，`/healthz` 只留存活语义，不要让它成为唯一监控数据源。
4. **会话 / CSRF 粘滞**：会话与 CSRF 虽可跨实例，但登录待验证状态、限流、缓存失效广播仍在进程内，未改造前用 `ip_hash` 或 Cookie 粘滞，后台操作固定到一个实例。

> **不要直接加进程数。** `docker compose up --scale gocms=2`、Kubernetes 多副本、双机双活，在上面四项完成前都会踩到「限流可绕过、库存超卖、指标清零、重复备份」中的至少一项。改造完成前只能纵向扩容（更大 CPU / 内存），并保持单进程。

## 3. 构建

```powershell
# Windows（如果提示「禁止运行脚本」，用 -ExecutionPolicy Bypass 绕过本次）
pwsh -ExecutionPolicy Bypass -File scripts/build.ps1
pwsh -ExecutionPolicy Bypass -File scripts/build.ps1 -Targets linux/amd64,linux/arm64
```

```bash
# Linux / macOS
./scripts/build.sh
TARGETS="linux/amd64" NO_ARCHIVE=1 ./scripts/build.sh
```

默认产物：`windows/amd64`、`linux/amd64`、`linux/arm64`。构建使用 `CGO_ENABLED=0`，不依赖目标机上的 C 库；`-trimpath -ldflags "-s -w"` 去掉本机路径与调试符号。

## 4. 配置

所有配置都可用环境变量覆盖，优先级：环境变量 > `data/config.json`（安装向导写入）> 默认值。

| 变量 | 默认值 | 说明 |
| --- | --- | --- |
| `CMS_ADDR` | `:8080` | 监听地址；放在 Nginx 后面建议 `127.0.0.1:8080` |
| `CMS_DATA_DIR` | `data` | 数据目录：`uploads/`、`config.json`、备份临时文件（本地 SQLite 兼容模式下还有 `cms.db`） |
| `CMS_DB_DRIVER` | 空 | 生产只支持 `mysql` / `postgres`；`sqlite` 仅本地构建、测试与旧站兼容（见第 5 节）；留空时读 `data/config.json`，都没有则进安装向导 |
| `CMS_DB_DSN` | 空 | 连接串：MySQL / PostgreSQL 见第 5 节；SQLite 本地/旧站写文件路径（如 `data/cms.db`） |
| `CMS_DEBUG` | 空 | `1` 打开 Gin 调试模式（生产不要开） |
| `CMS_ADMIN_USER` / `CMS_ADMIN_PASS` / `CMS_ADMIN_EMAIL` | `admin` / `admin123` / `admin@example.com` | 首次建库时创建的管理员 |
| `CMS_SEED_DEMO` | 空 | 填数字时补齐对应数量的 Markdown 示例文章（`md-tutorial-*`），已存在则跳过 |
| `CMS_BASE_URL` | 空 | 站点外部地址，用于 RSS / 邮件里的绝对链接；留空时用请求 Host |

生产环境示例（数据库二选一：MySQL 或 PostgreSQL）：

```bash
export CMS_ADDR=127.0.0.1:8080
export CMS_DATA_DIR=/var/lib/gocms
export CMS_BASE_URL=https://example.com
# MySQL
export CMS_DB_DRIVER=mysql
export CMS_DB_DSN='gocms:强密码@tcp(127.0.0.1:3306)/gocms?charset=utf8mb4&parseTime=True&loc=Local'
# 或 PostgreSQL
# export CMS_DB_DRIVER=postgres
# export CMS_DB_DSN='host=127.0.0.1 port=5432 user=gocms password=强密码 dbname=gocms sslmode=disable'
./gocms
```

## 5. 数据库

生产部署只支持 MySQL / PostgreSQL：安装向导、compose 与部署流程都以这两种为交付路径（默认 MySQL）。SQLite 仅用于本地构建、测试与旧站兼容，不用于生产，见本节末尾「SQLite（本地开发、测试与旧站兼容）」。

### MySQL / MariaDB（生产）

建库与账号（库名、账号可按需替换，与 DSN 保持一致）：

```sql
CREATE DATABASE gocms CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci;
CREATE USER 'gocms'@'%' IDENTIFIED BY '强密码';
GRANT ALL PRIVILEGES ON gocms.* TO 'gocms'@'%';
FLUSH PRIVILEGES;
```

```bash
export CMS_DB_DRIVER=mysql
export CMS_DB_DSN='gocms:强密码@tcp(127.0.0.1:3306)/gocms?charset=utf8mb4&parseTime=True&loc=Local'
./gocms
```

用 compose 时不需要手工建库：`docker-compose.yml` 会用 `mysql:8.4` 建好 `gocms` 库与账号（默认 `gocms` / `gocms`，root 默认 `gocms-root`，都来自 `.env`）。

启动时会自动迁移 28 张表（含商城 products / orders）并写入默认数据。已在本机 MySQL 8.4 上实测（见第 12 节），MariaDB 10.x 语法兼容，未单独实测。

MySQL 下后台「备份」页同样可以一键下载：zip 里的 `dump.sql` 是纯 Go 生成的数据脚本（`DELETE` + `INSERT`，恢复时关外键检查），不需要在服务器上安装 `mysqldump`。想用原生工具做定时备份也可以：

```bash
mysqldump --single-transaction --default-character-set=utf8mb4 \
  -u gocms -p gocms | gzip > gocms-$(date +%F).sql.gz
```

### PostgreSQL（生产）

建库与账号：

```sql
CREATE USER gocms WITH PASSWORD '强密码';
CREATE DATABASE gocms OWNER gocms ENCODING 'UTF8';
```

```bash
export CMS_DB_DRIVER=postgres
export CMS_DB_DSN='host=127.0.0.1 port=5432 user=gocms password=强密码 dbname=gocms sslmode=disable'
./gocms
```

用 compose 时不需要手工建库：`docker-compose.postgres.yml` 会起 `postgres:16-alpine` 并建好 `gocms` 库与账号（默认 `gocms` / `gocms`，来自 `.env`）。

建表、查询里与 SQLite 不同的写法（按天统计、保留字列名等）已按驱动分支适配，并在本机 `postgres:16-alpine` 容器与 CI `integration-postgres` 上真实联调（本机历史联调时容器端口映射到 5433，compose 与 CI 用 5432）：

```bash
# 本地跑集成测试（先把端口映射到本机的 PostgreSQL 16 起起来并建好 gocms_it 库）
export CMS_TEST_PG_DSN='host=127.0.0.1 port=5433 user=postgres password=你的密码 dbname=gocms_it sslmode=disable'
go test ./internal/cms -run 'TestDatabaseDialect|TestLogicalBackupRoundTrip|TestAcquireBackupLockCrossProcess' -count=1 -v
```

后台备份页在 PostgreSQL 下会导出 `dump.sql`（`TRUNCATE ... CASCADE` + `INSERT` + 每表 `setval` 修正自增序列），恢复在单连接事务里执行，失败回滚。

### SQLite（本地开发、测试与旧站兼容）

SQLite 不再出现在安装向导和部署流程里，只保留给本地构建、`go test ./...` 临时库与已有 `data/cms.db` 的老站点兼容，**不用于生产**。`data/cms.db` 就是全部数据，启动时自动建表、写入默认配置与管理员；后台「备份」页仍支持一键导出（`VACUUM INTO` 生成一致性快照，连 WAL 一起打包）与页面上传恢复，但只适用于本地、测试与旧站场景，生产请用 MySQL / PostgreSQL 的逻辑备份。

显式启用方式（环境变量优先于 `data/config.json`；已存在 `data/cms.db` 的老站点即使没有 `config.json` 也会自动按 SQLite 启动）：

```bash
export CMS_DB_DRIVER=sqlite
export CMS_DB_DSN=data/cms.db
./gocms
```

并发上限就是一个写者：SQLite 连接池被限制成 1，也不支持多机共享数据文件。它适合本地开发与测试；生产与多实例场景使用 MySQL / PostgreSQL。

#### SQLite 的表结构变更（本地/旧站）

启动时的迁移器只做**增量**：建表、加列、加索引、写新设置，并且按 `schema_migrations` 台账只补未应用的步骤。它不会改列类型、不会拆表、不会换主键——SQLite 的 `ALTER TABLE` 本身也不支持这些。遇到必须重建表的版本，按下面手工步骤做（先停服务，别在有写入时操作）：

1. **备份**：后台「备份」页下载一份 zip，离线留一份；记下当前 `./gocms migrate` 输出的 `schema_version`。
2. **建新表**：按目标结构建 `posts_new` 之类的表，用 `INSERT INTO posts_new (...) SELECT ... FROM posts` 搬数据并做类型转换；搬完比对行数，`PRAGMA foreign_key_check` 与 `PRAGMA integrity_check` 都要通过。
3. **换表**：`PRAGMA foreign_keys=OFF; BEGIN; DROP TABLE posts; ALTER TABLE posts_new RENAME TO posts; COMMIT; PRAGMA foreign_keys=ON;`。有外键引用的表要按依赖顺序整组替换，不能只换主表。
4. **重建索引与搜索**：删表会连带删索引，按迁移文件里的定义重建；搜索索引跑 `./gocms reindex`（SQLite 上重建 `post_fts` / `question_fts`）。
5. **校验**：`./gocms migrate` 应正常打印 `schema_version` 与 `search_index=fts5(trigram)` 且不报错；再起一个临时端口抽查文章、订单与后台列表，通过后才删旧库文件。
6. **回滚**：保留步骤 1 的备份和旧库文件（在线恢复生成的 `cms.db.bak-<时间戳>` 只覆盖恢复场景），演练失败直接换回。

注意：手工改过结构后 `schema_migrations` 不会自动记录这次改动；如果它要随版本发布，仍应写成新的迁移步骤（`Version` 递增），否则下一个版本升级会认为结构没变。MySQL / PostgreSQL 的 `ALTER TABLE` 能改列类型，但同样要手写迁移步骤并在预发库验证，不要直接在生产库上试。

## 6. 以服务方式常驻

### systemd（Linux）

```ini
# /etc/systemd/system/gocms.service
[Unit]
Description=GoCMS
After=network.target

[Service]
Type=simple
User=gocms
WorkingDirectory=/opt/gocms
Environment=CMS_ADDR=127.0.0.1:8080
Environment=CMS_DATA_DIR=/var/lib/gocms
Environment=CMS_BASE_URL=https://example.com
ExecStart=/opt/gocms/gocms
Restart=on-failure
RestartSec=3
TimeoutStopSec=15

[Install]
WantedBy=multi-user.target
```

```bash
sudo systemctl daemon-reload
sudo systemctl enable --now gocms
journalctl -u gocms -f
```

数据目录要单独授权：`sudo install -d -o gocms -g gocms /var/lib/gocms`。程序收到 SIGTERM 会做 5 秒优雅关闭，`TimeoutStopSec=15` 留足余量。

### Windows 服务

用 `sc.exe` 直接注册并指定工作目录：

```powershell
sc.exe create GoCMS binPath= '"F:\gocms\gocms.exe"' start= auto
sc.exe description GoCMS "GoCMS 内容站"
# 工作目录由服务控制管理器决定，推荐用 winsw 或任务计划程序包一层再设置 WorkingDirectory
sc.exe start GoCMS
```

更省事的做法是用 [WinSW](https://github.com/winsw/winsw) 或 NSSM：它们支持配置 `workingdirectory`、日志重定向与失败重启。

## 7. Nginx 反向代理

```nginx
server {
    listen 80;
    server_name example.com;
    return 301 https://$host$request_uri;
}

server {
    listen 443 ssl http2;
    server_name example.com;

    ssl_certificate     /etc/letsencrypt/live/example.com/fullchain.pem;
    ssl_certificate_key /etc/letsencrypt/live/example.com/privkey.pem;

    client_max_body_size 32m;   # 后台上传上限；媒体库单文件限制见「存储与上传」

    location / {
        proxy_pass         http://127.0.0.1:8080;
        proxy_http_version 1.1;
        proxy_set_header   Host              $host;
        proxy_set_header   X-Real-IP         $remote_addr;
        proxy_set_header   X-Forwarded-For   $proxy_add_x_forwarded_for;
        proxy_set_header   X-Forwarded-Proto $scheme;
        proxy_read_timeout 60s;
    }

    # 静态资源与上传文件交给 Nginx 直接读磁盘更快；不想配就让 Go 处理
    location /static/  { alias /opt/gocms/static/;  expires 7d; access_log off; }
    location /uploads/ { alias /var/lib/gocms/uploads/; expires 30d; access_log off; }
}
```

注意三点：

- 站点要识别真实协议与来源 IP，Nginx 必须传 `X-Forwarded-For` / `X-Forwarded-Proto`；HTTPS 终止在 Nginx 时，Cookie 由程序按请求协议决定 `Secure`。
- 若 GoCMS 前面还有一层代理（CDN、负载均衡），把该层地址填进后台「设置 → 基本信息 → 可信反向代理」（英文逗号分隔，默认 `127.0.0.1,::1` 只信任本机）。不填则只有本机 Nginx 转发来的 `X-Forwarded-For` 会被采信，登录限流按真实客户端 IP 计数；填错会让限流失效或全部访客共用一个限流桶，修改后需重启进程。
- 后台「系统 → 站点地址」要填 `https://example.com`，否则 RSS、邮件里的链接会是内网地址。

### CDN 整页缓存

GoCMS 的 HTML 页面**不能直接开整页缓存**：每个访客首次请求就会拿到一个独立的 CSRF 双提交 Cookie（`cms_csrf`，HttpOnly，7 天），页面里的表单会带上与之匹配的 `_csrf` 字段，提交时服务端要求两者一致。如果 CDN 把 A 的 HTML 发给 B，B 提交登录/评论/发帖/加购时就会收到「CSRF 校验失败，请刷新页面后重试」；另外登录后的页头会渲染当前用户与未读数，整页共享会串号。

按风险从低到高有三种做法：

1. **只缓存静态资源（推荐）**：`/static/`、`/uploads/`、`/theme.css` 交给 CDN 或 Nginx，HTML 全部回源。程序已给静态文件加内容指纹（`?v=`）与 `Cache-Control: public, max-age=31536000, immutable`，见本节 Nginx 示例。
2. **按 Cookie 分键**：把 `$cookie_cms_session`（登录会话）或 `$cookie_cms_csrf`（访客 CSRF 令牌）拼进缓存键，登录用户与后台强制回源（`proxy_cache_bypass` + `proxy_no_cache`）。风险：
   - 用 `cms_session` 分键时，未登录访客没有这个 Cookie，仍会共用同一份 HTML，而访客页面里同样有带 `_csrf` 的表单 → 依旧会串 token。
   - 用 `cms_csrf` 分键才安全，但每个访客的 token 都不同，等于每人一个缓存条目，命中率接近 0，只剩「同一访客重复访问」的收益。
   - 程序更新内容后不会主动 purge CDN，只能等短 TTL 或调 CDN 的刷新接口；公告、菜单、价格这类内容会延迟。
3. **改造后再共享缓存**：把 CSRF token 改成站点级签名 token，并把页头用户信息改为客户端渲染；这是代码改造，当前版本没有做。

如果只是想在 CDN 上缓存访客 HTML，示例（Nginx，仅未登录访客进缓存，后台/登录/支付/安装一律回源）：

```nginx
proxy_cache_path /var/cache/nginx/gocms levels=1:2 keys_zone=gocms:10m inactive=10m max_size=1g;

# 有登录会话 Cookie 就绕过缓存；访客用 cms_csrf 分键，避免串 token
map $cookie_cms_session $gocms_logged_in {
    default 1;
    ""      0;
}
server {
    location / {
        proxy_cache            gocms;
        proxy_cache_key        $scheme$host$request_uri$cookie_cms_csrf;
        proxy_cache_valid      200 60s;
        proxy_cache_bypass     $gocms_logged_in$http_authorization;
        proxy_no_cache         $gocms_logged_in$http_authorization;
        proxy_cache_use_stale  error timeout updating;
        add_header             X-Cache-Status $upstream_cache_status;
        # 其余 proxy_set_header / proxy_pass 与本节开头的示例相同
    }
    # 后台、登录与支付回调不进缓存
    location ~ ^/(admin|login|pay|install)/ {
        proxy_pass http://127.0.0.1:8080;
        proxy_set_header Host $host;
        proxy_set_header X-Real-IP $remote_addr;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto $scheme;
    }
}
```

注意 `proxy_cache_bypass` 只影响读缓存，`proxy_no_cache` 才决定是否写入，两者必须都设，否则登录用户的页面仍可能被写进缓存。上线前用未登录、已登录两个浏览器各刷两次，确认 `X-Cache-Status` 是 `HIT` / `BYPASS`，再在后台改一次站点名，看旧页面是否在 60 秒内更新。

## 8. 在线支付（可选）

商城默认线下收款；要收在线支付，在后台「设置 → 在线支付」填参数即可，程序里没有额外环境变量。

| 网关          | 必填                                                                  | 回调地址（要能被公网访问）                        |
| ----------- | ------------------------------------------------------------------- | ------------------------------------ |
| 易支付（彩虹通用协议） | 接口地址、商户 ID、商户密钥；渠道选支付宝 / 微信                                         | `https://<站点地址>/pay/notify/epay`     |
| 虎皮椒         | 支付宝通道与微信通道**各填一组**接口地址、APPID、APPSECRET（默认 `https://api.xunhupay.com/payment/do.html`） | `https://<站点地址>/pay/notify/hupijiao` |

虎皮椒后台的支付宝与微信是两个独立通道，各自的 APPID/APPSECRET/网关不能混用；后台「设置 → 在线支付」里分两组填写，都配好后订单详情页会出现「使用支付宝支付」「使用微信支付」两个按钮，回调按订单记录的渠道用对应密钥验签。

注意：

- 后台「站点地址」必须是公网地址（`https://...`），程序用它拼 `notify_url` / `return_url`；本地调试要么做内网穿透，要么临时改这里。
- 回调路径已豁免 CSRF（外部服务器没有本站 Cookie），安全性靠签名 + 金额校验 + `status = 'pending'` 条件更新三重保障。
- 只支持「付款成功即把订单改成已付款」，没有退款接口；需要退款时在网关后台操作，再回本站把订单改为已取消（会把库存加回去）。
- 换网关只影响新发起的支付；已下的订单仍按订单上记录的网关回调。
- 密钥是密码框，保存后不回显；要清空请直接改动数据库。

## 9. 外部搜索（Meilisearch，可选）

默认搜索走内置实现（MySQL / PostgreSQL 上为 `LIKE`；SQLite 本地/旧站上为 FTS5 trigram）。内容量大、需要更好的相关性排序或拼写容错时，可接入 Meilisearch。它是**可选的外部服务**：不装不影响任何功能，不改数据库结构；GoCMS 只用标准库 `net/http` 调它的 HTTP API，不新增依赖。推荐 Meilisearch v1.6 及以上。

### 启动服务（Docker Compose 示例）

```yaml
services:
  meilisearch:
    image: getmeili/meilisearch:v1.12
    restart: unless-stopped
    environment:
      # 至少 16 字节的随机字符串；它同时是管理密钥，不要提交到仓库或暴露给前端
      MEILI_MASTER_KEY: "change-me-to-a-long-random-string"
      MEILI_NO_ANALYTICS: "true"
    ports:
      - "127.0.0.1:7700:7700"   # 只给本机 / 内网访问，不要直接暴露公网
    volumes:
      - ./meili-data:/meili_data
```

- 若 GoCMS 与 Meilisearch 不在同一台机器，把 7700 绑到内网地址并加防火墙规则；`meili_url` 填 `http://<内网地址>:7700`。
- 索引名为 `<meili_index_prefix>_posts` 与 `<meili_index_prefix>_questions`（默认 `gocms_posts`、`gocms_questions`）；`searchableAttributes` 与 `filterableAttributes`（`status`、`type`、`category`）在重建时尽力设置，失败只记日志。

### 后台配置

打开后台「设置 → 搜索」，在「外部搜索（Meilisearch）」区块填写（设置项保存在 `settings` 表，随备份与 `gocms dump` 导出）：

| 设置键 | 默认值 | 说明 |
| --- | --- | --- |
| `search_engine` | `builtin` | `builtin`（内置）或 `meilisearch`；其它值按 `builtin` 处理 |
| `meili_url` | 空 | Meilisearch 地址，必须以 `http://` 或 `https://` 开头，例如 `http://127.0.0.1:7700`；保存时去掉尾部 `/` |
| `meili_api_key` | 空 | API Key（master key，或具备索引读写权限的 key）；密码框不回显，留空保存不会覆盖已有密钥 |
| `meili_index_prefix` | `gocms` | 索引前缀，只保留字母、数字、`_`、`-`（其它字符丢弃），首尾 `_` / `-` 去掉，空值回落 `gocms`，最长 40 字符；改前缀后旧前缀的索引不会自动删除 |

- **首次启用后请先重建一次索引**（见下节）：重建会创建索引并写入 `searchableAttributes` / `filterableAttributes`。单条内容同步只写文档、不配置索引；如果没重建过，搜索请求里的 `filter` 可能因属性不可过滤而失败，此时会回退到内置搜索。
- 只索引已发布内容：文章（`type=post` 且 `status=publish`）与问答（`status` 为 `open` / `closed`）；草稿、定时发布、回收站、页面、待审 / 隐藏 / 驳回的问答都不会进索引。
- 文章或问答的创建、编辑、发布、下架、删除、审核通过、隐藏 / 显示、关闭 / 重开等操作，在 `search_engine=meilisearch` 时会同步写入或删除对应文档；同步失败只记日志，不影响保存、发问、审核等主流程。Meilisearch 响应慢时，该次请求最多多等约 5 秒（HTTP 超时）。
- 保存设置时若启用 Meilisearch 但未填地址，设置仍会保存并给出提示，前台搜索回退到内置实现；地址不是 http / https 则整单拒绝保存。

### 重建索引

启用、切换引擎、批量导入内容或索引被清空后，需要全量重建：

```bash
# 读取 data/config.json 里已保存的搜索设置；未启用 / 未填地址时中文提示并以退出码 1 结束
./gocms reindex-search
# 成功输出示例：Meilisearch 索引已重建：文章 210 篇，问答 34 条
```

也可以点后台「设置 → 搜索」里的「重建搜索索引」按钮（POST + CSRF）：会先保存当前表单里填写的搜索字段，再执行同一套重建逻辑。重建会先清空两个索引里的旧文档，再分批（每批 100 条）推入全部已发布内容；清空到写入完成之间结果可能短暂不全。该命令不修改内置 FTS 索引，重建内置索引仍用 `gocms reindex`。

### 回退与限制

- 前台文章搜索（`/search`）与社区问答搜索在 `search_engine=meilisearch` 时先查 Meilisearch，只取命中文档的 ID；**不可达、超时（5 秒）、返回非 200、未配置或未启用时自动回退**到现有 FTS / LIKE 实现并记一条日志，页面不会 500。拿到 ID 后仍会在数据库里按发布状态重新过滤，避免 Meilisearch 中的陈旧文档泄露草稿或未发布内容。
- 摘要与高亮仍由站内实现按关键词截取（文档里保存了纯文本正文与摘要），不依赖 Meilisearch 的 `_formatted`；结果记录与模板结构不变。Meilisearch 只负责判定哪些文档命中（单次最多取相关度最高的 100 条），列表顺序仍沿用站内原有规则（文章按发布时间、问答按最新 / 热门等），命中集之外的同义结果不会出现。
- 不索引页面、草稿、商品、评论；不做同义词、停用词等自定义分词配置，中文分词使用 Meilisearch 默认规则。
- Meilisearch 的索引设置与文档写入是异步任务，接口返回 202 只代表任务已排队；重建后立刻搜索不到可稍等片刻，或查看 Meilisearch 日志。
- 本实现既有 `httptest` 假服务覆盖（请求路径、`Authorization`、`filter`、文档同步与失败回退），也已用真实 Meilisearch v1.11 容器联调：后台保存 `search_engine=meilisearch` 等 4 个键后执行 `gocms reindex-search`，输出「文章 420 篇，问答 13 条」，索引 `gocms_posts` 420 文档 / `gocms_questions` 13 文档，带 `filter` 的搜索命中 5 条，站点 `/search?q=深色` 返回 200 并包含目标文章；停掉 Meilisearch 后同一请求回退内置搜索仍 200，日志记录「Meilisearch 文章搜索失败，回退到内置搜索」。
- `meili_api_key` 明文保存在数据库 `settings` 表里（与其它密钥一致）；master key 权限过大，生产环境建议给 GoCMS 单独创建一个只对 `gocms_*` 索引有读写权限的 API Key。

## 10. 备份与升级

备份分两半：数据库 + `data/uploads/`。

- MySQL / PostgreSQL 与 SQLite（仅本地/测试/旧站）都可以在后台「备份」页下载 zip（含数据库快照或 `dump.sql`、config.json、uploads），也是恢复入口。备份里的 `config.json` 只写驱动名，不含数据库密码或原始 DSN。
- SQLite（仅本地/测试/旧站）的快照用 `VACUUM INTO` 生成，恢复前会把旧库重命名为 `cms.db.bak-<时间戳>`；生产 MySQL / PostgreSQL 使用下面的逻辑备份，不适用 SQLite 快照。
- MySQL / PostgreSQL 的 `dump.sql` 在同一个只读一致性快照里生成，只含数据；恢复前目标库要先由同版本 GoCMS 建好表结构（启动一次即可）；恢复在单连接事务里执行，失败回滚。仍建议保留 `mysqldump --single-transaction` / `pg_dump -Fc` 的定时任务作为第二份备份。
- 备份包含用户密码哈希与设置里的密钥，请按敏感文件保管；上传到对象存储时不要公开读。
- 自动备份：设置 `CMS_BACKUP_DIR`（默认 `data/backups`）、`CMS_BACKUP_INTERVAL`（默认 `24h`，`0` 关闭）、`CMS_BACKUP_KEEP`（默认 7）、可选的 `CMS_BACKUP_REMOTE_DIR`（第二块盘 / UNC）；状态在 `status.json`，后台「备份」页能看到上次成功/失败与下次计划。系统计划任务也可以直接调后台的「立即备份」接口，但需要管理员会话，独立定时推荐用环境变量。
- 备份上传对象存储（S3 协议）：设置 `CMS_BACKUP_S3_ENDPOINT`、`CMS_BACKUP_S3_BUCKET`、`CMS_BACKUP_S3_REGION`（默认 `auto`）、`CMS_BACKUP_S3_ACCESS_KEY`、`CMS_BACKUP_S3_SECRET_KEY`、`CMS_BACKUP_S3_PREFIX`（默认 `backups`）；四个必填项缺一个就按“配置不完整”报错并告警，不会静默跳过。MinIO 另加 `CMS_BACKUP_S3_PATH_STYLE=1`。桶必须私有；上传成功后才裁剪本地旧备份，失败保留本地包并走 `CMS_ALERT_WEBHOOK`，桶内旧对象不自动删除（建议配生命周期规则）。上传超时 15 分钟，备份包整包不进内存。
- 加密备份：设置 `CMS_BACKUP_PASSPHRASE` 后，新备份会在原 zip 生成后加密为同名 `.enc` 并删除明文 zip（格式 `GCMSENC1` + 12 字节 nonce + AES-256-GCM 密文，密钥 `SHA-256(口令)`，64 KiB 分块流式读写，内存占用与备份大小无关）。备份列表标“已加密”，上传或备份目录里的 `.enc` 会先解密到临时文件再按原 zip 校验；后台下载得到的也是 `.enc`。恢复、校验、下载都需要同一个 `CMS_BACKUP_PASSPHRASE`，口令错误或文件损坏会明确提示“口令错误或文件已损坏”。
  - **口令丢失 = 备份不可恢复。** 口令只从环境变量读取，不写入数据库、备份包或日志；请与备份分开保管（密码管理器 + 离线副本）。换口令不会重新加密旧备份，旧包仍需旧口令打开。
  - 未配置 `CMS_BACKUP_PASSPHRASE` 时行为与旧版本一致，仍生成明文 zip；后台会显示“未配置口令”提示。确定要加密时，建议先手动加密备份一次并演练恢复，再清掉历史明文包。
- 失败告警：设置 `CMS_ALERT_WEBHOOK` 后，定时备份、后台「立即备份」或下载备份失败会向该地址 `POST` JSON `{"event":"backup_failed","error":"...","time":"RFC3339"}`，超时 5 秒；webhook 不可达或返回非 2xx 只记日志，不影响备份主流程，也不会改变备份成功/失败结果。告警地址只从环境变量读取，不会显示在后台页面。
- 升级：停服务 → 备份（或依赖启动时自动的 `pre-upgrade-*.zip`）→ 保留旧目录 → 解压新版本 → `./gocms migrate` 预检 → 启动。启动时自动做数据库迁移，旧表只加不删；`settings.schema_version` 高于当前程序时**旧版本会拒绝启动**，回滚必须同时恢复升级前备份。确认没问题再删旧备份。
- 迁移台账：`schema_migrations` 表记录每个已应用步骤（版本/名称/时间），`./gocms migrate` 执行未应用的迁移、打印 `schema_version`、`search_index` 与台账后退出，不监听端口。老库第一次升级时会把 `settings.schema_version` 之前的步骤登记为已应用，不重跑历史数据迁移。
- 搜索索引：SQLite（本地/测试/旧站）上迁移 5（`search-fts`）会建 FTS5 `post_fts` / `question_fts`（external-content + trigram，3 字以上走索引，短词回退 `LIKE`），`./gocms migrate` 输出 `search_index=fts5(trigram)` 即生效；升级后搜索结果异常、或手工重建过 `posts` / `questions` 表时，跑一次 `./gocms reindex` 重建（MySQL / PostgreSQL 不支持 FTS5，会提示无需重建）。
- 升级演练（推荐在临时目录，不碰生产）：解压一个 `pre-upgrade-*.zip` 到临时目录并**删掉其中的 `config.json`**（它会指回原库），设 `CMS_DATA_DIR=<临时目录>` 后跑 `./gocms migrate`；再用同一数据目录起临时端口，登录抽查文章/订单/附件。降级保护由 `TestMigrateRejectsNewerSchema` 覆盖。
- 发布包带 `VERSION` 与 `SHA256SUMS`；`./gocms version` 输出的版本应与目录里的 `VERSION` 一致，不一致说明拿错了包或构建没注入版本。

### 备份桶清理（对象存储生命周期）

程序只负责**上传**：`CMS_BACKUP_S3_*` 上传成功后按 `CMS_BACKUP_KEEP` 裁剪**本地**旧备份，桶里的旧对象不会自动删除。不配生命周期规则，桶会一直涨到配额上限。建议在桶上按前缀配规则，让「本地少留、远端多留」：

```json
{
  "Rules": [
    {
      "ID": "gocms-backups-retention",
      "Filter": { "Prefix": "backups/" },
      "Status": "Enabled",
      "Expiration": { "Days": 30 },
      "NoncurrentVersionExpiration": { "NoncurrentDays": 7 },
      "AbortIncompleteMultipartUpload": { "DaysAfterInitiation": 1 }
    }
  ]
}
```

```bash
# S3 / 兼容服务（AWS CLI）
aws s3api put-bucket-lifecycle-configuration \
  --bucket my-gocms-backups \
  --lifecycle-configuration file://lifecycle.json
aws s3api get-bucket-lifecycle-configuration --bucket my-gocms-backups

# MinIO（mc；不同版本命令名略异，以 mc ilm --help 为准）
mc ilm rule add myminio/my-gocms-backups --prefix "backups/" --expire-days 30
mc ilm rule list myminio/my-gocms-backups
```

要点：

- 规则前缀要与 `CMS_BACKUP_S3_PREFIX`（默认 `backups`）一致；改过前缀的旧对象要单独补规则或手工清。
- 保留期要覆盖「两次演练 + 一次升级回滚」，一般远端 30 天；`CMS_BACKUP_KEEP` 管的是本地目录，两者互不影响。
- 开了版本控制的桶要同时配 `NoncurrentVersionExpiration`，否则旧版本会一直占空间；`AbortIncompleteMultipartUpload` 用来清断点续传残留。
- 生命周期由服务端异步执行（S3 通常每天评估一次，MinIO 看扫描周期），不是上传后立刻删；不要拿它当「保留恰好 N 份」的精确策略。
- 删除失败/上传失败会走 `CMS_ALERT_WEBHOOK` 告警，但生命周期删除本身不产生本站告警；靠云厂商的桶指标和账单监控兜底。

### 备份恢复演练脚本

`scripts/restore-drill.ps1`（Windows，兼容 PowerShell 5.1）与 `scripts/restore-drill.sh`（Linux / macOS）用于验证「备份真的能恢复」，不碰生产数据：把备份 zip 解到临时目录、还原成独立 `data` 目录、用同一个二进制在 `127.0.0.1:<Port>` 起临时实例，30 秒内要求首页与 `/healthz` 返回 200（`/sitemap.xml` 返回 404 时按站点关闭了 sitemap 跳过）。它**只覆盖 SQLite 明文备份（本地、测试与旧站）**，不能验证生产 MySQL / PostgreSQL 逻辑备份；生产恢复请用后台备份页的 `dump.sql` 在预发库演练，或用 `gocms dump` / `gocms load` 导入后抽查。

```powershell
# Windows：二进制默认 .\gocms.exe，临时目录默认 .\.tmp\restore-drill
pwsh -ExecutionPolicy Bypass -File scripts/restore-drill.ps1 -BackupFile .\data\backups\backup-20261214-030000.zip
pwsh -ExecutionPolicy Bypass -File scripts/restore-drill.ps1 -BackupFile D:\cms.zip -Binary .\dist\gocms-windows-amd64\gocms.exe -Port 8299 -Keep
```

```bash
# Linux / macOS：二进制默认 ./gocms
./scripts/restore-drill.sh --backup-file ./data/backups/backup-20261214-030000.zip
./scripts/restore-drill.sh --backup-file ./cms.zip --binary ./dist/gocms-linux-amd64/gocms --port 8299 --keep
```

- 通过返回 0，任何一步失败返回 1；失败时保留临时目录与 `gocms.stdout.log` / `gocms.stderr.log` 供排查，通过后默认清理（`-Keep` / `--keep` 保留）。
- 只自动演练 **SQLite 明文 zip**（本地/测试/旧站）。`.enc` 备份没有 CLI 解密命令，脚本会提示先在后台「备份」页用同一 `CMS_BACKUP_PASSPHRASE` 恢复；`dump.sql`（MySQL / PostgreSQL 逻辑备份）需要先有同版本表结构的外部库，脚本会明确拒绝而不是假装通过。生产 MySQL / PostgreSQL 的备份恢复验证不在两个脚本的自动覆盖范围内，请按本节与第 5 节在预发库人工演练。
- 二进制所在目录必须带 `templates/`、`static/`（GoCMS 按工作目录加载资源），脚本启动前会检查；临时实例会清空继承的 `CMS_DB_*` / `CMS_BACKUP_*` 环境变量，避免误连生产库或触发自动备份。
- 解包后会按 `manifest.json` 校验 `app=gocms`、`driver=sqlite`（备份里的 `config.json` 只写 driver、DSN 为空），脚本**不拷贝**备份包里的 `config.json`，而是用 `CMS_DB_DRIVER=sqlite` + `CMS_DB_DSN=<临时 data>/cms.db` 显式指向恢复出来的库。
- 建议每月至少跑一次，或在每次升级前用升级前备份跑一次；它不等价于后台「备份 → 恢复」接口的在线恢复测试（后者会替换运行中的数据库，只能在预发机做）。

### 换数据库（dump / load）

需要把整站数据换到另一种数据库（旧 SQLite 站点迁移到 MySQL / PostgreSQL，或 MySQL ↔ PostgreSQL）时，用 `gocms dump` / `gocms load` 导出再导入；这是 CLI 操作，**不支持在线热迁移**，必须单实例停机、先备份。生产库之间的切换同样走这套流程，SQLite 只作为迁移来源或本地/旧站目标。

```bash
# 1. 停服务，先做一份完整备份（后台「备份」页或启动时自动的 pre-upgrade-*.zip）

# 2. 旧库导出（-o 省略时写 gocms-data.json；-o - 输出到 stdout）
./gocms dump -o gocms-data.json

# 3. 新库配置：环境变量优先，也可写 data/config.json
CMS_DB_DRIVER=mysql CMS_DB_DSN='user:pass@tcp(127.0.0.1:3306)/gocms?charset=utf8mb4&parseTime=True&loc=Local' \
  ./gocms load gocms-data.json --force

# 4. 校验迁移与索引，然后启动
./gocms migrate
./gocms reindex        # 仅目标库为 SQLite 时需要；MySQL / PostgreSQL 会提示无需重建
```

要点：

- `dump` 导出 GoCMS 管理的全部表（含 `post_tags` / `question_tags` 关联表），按外键依赖排序，行数据用具体模型类型序列化，主键、外键、时间、金额、布尔值原样保留；不导出旧 SQLite 站点的 FTS5 影子表，SQLite 目标库的搜索索引靠 `gocms reindex` 重建（MySQL / PostgreSQL 会提示无需重建）。
- **dump 文件包含用户密码哈希、邮箱、两步验证密钥与设置里的密钥**，默认权限 0600（Windows 忽略权限位），请按敏感文件保管：不要提交到版本库、不要上传公开位置。
- 目标库已有数据时 `load` 会拒绝并按退出码 2 结束；确认覆盖（含全新库启动时写入的默认管理员/设置/菜单）后加 `--force`，程序会在一个事务里按依赖逆序清空、按顺序导入（每批 200 行），失败整体回滚，目标库保持原样。
- 导入结束会打印每张表行数；MySQL / PostgreSQL 会尽力修正自增起点（`ALTER TABLE … AUTO_INCREMENT` / `setval`），失败只告警，不影响数据本身。
- 文件格式带 `schema_version`：比当前程序新时拒绝导入（先升级程序）；比当前程序旧时提示先在旧库 `gocms migrate` 升级并重新 dump。
- 同一张库两次 dump 除 `created_at` 外内容一致，可以直接重放；导入后再 `load` 同一文件结果也一致（幂等）。
- 建议顺序：旧库 dump → 新库配置 → `load --force` → `migrate` 校验 `schema_version` 与 `search_index` → `reindex`（仅目标库为 SQLite 时需要）→ 启动并登录抽查文章/评论/订单/搜索 → 确认无误后再下线旧库。
- 数据量大（几十万行以上）时 dump/load 会逐表读入内存、整库单事务导入，内存与耗时都会明显上升；更大体量建议在业务低峰分批操作或改用数据库原生工具（但需自行处理关联表与自增）。

## 11. 上线安全清单

- [ ] 改掉默认管理员密码（`admin` / `admin123`），或首次启动就用 `CMS_ADMIN_PASS` 指定强密码
- [ ] `CMS_BASE_URL` 填公网地址，后台站点地址一致
- [ ] 全站 HTTPS，且 Nginx 传 `X-Forwarded-Proto`
- [ ] MySQL 不要对公网开放 3306，PostgreSQL 不要开放 5432；DSN 用最小权限账号
- [ ] `CMS_DEBUG` 不要设为 `1`
- [ ] 确认 `data/` 只有运行账号可写，`config.json` 里可能有数据库密码
- [ ] 开启「敏感词过滤」与评论审核；社区开放注册时先设好审核策略
- [ ] 开启在线支付前，先在小额订单上走一遍真实回调（网关后台能看到通知记录），确认站点地址公网可达

## 12. 实测记录（2026-12-08 / 12-09 / 12-14）

| 项目 | 结论 |
| --- | --- |
| SQLite | 全量 `go test ./...` 通过；前台首页、文章页、社区、搜索、RSS、sitemap 均 200 |
| MySQL 8.4 | 起容器 `mysql:8.4` 实测：自动迁移 28 张表、写入默认站点配置；管理员登录、发文（含标签）、前台文章页与首页卡片、社区注册发问、20+ 个后台页面全部正常 |
| 订单状态机与退款 | `internal/cms/shop_test.go` 9 个用例通过：单向流转白名单、未付款取消只回补一次库存、未发货退款自动回补、已发货退款按勾选回补、退款后时间线仍保留发货步骤、后台退款缺少二次确认被拒、部分退款金额落库、退款金额解析边界（超总额/0 元/三位小数） |
| 逻辑备份 | MySQL 8.4 与 PostgreSQL 16 容器上 `TestLogicalBackupRoundTrip` 通过：生成 `dump.sql`、改数据、恢复、校验、恢复后继续新增；SQLite 原备份/恢复与 5 条拒绝路径测试保持通过 |
| MySQL 方言修正 | 修了 3 处 SQLite 特有写法：`settings.key` 是 MySQL 保留字（改为结构化条件自动加引号）、按天统计（改为 Go 内按本地时区分桶）、后台备份入口在非 SQLite 下给出明确提示 |
| PostgreSQL 16 | 起容器 `postgres:16-alpine`（5433）真实联调：`TestDatabaseDialect` 通过；`TestLogicalBackupRoundTrip` 通过（备份 → 改数据 → 恢复 → 校验 → 恢复后继续写入），`TRUNCATE ... CASCADE` 与 `setval` 序列修正生效 |
| SMTP | 本机起最小 SMTP 收件端实测：后台「保存并发送测试邮件」能真实投递，抓到的邮件是 `multipart/alternative`，纯文本与 HTML 两段 base64 正常，中文主题正确编码；本轮补上了缺失的 `Date` 与 `Message-ID` 头；SMTP 端口不通时错误会原样显示在后台提示里 |
| 构建脚本 | `scripts/build.ps1` 与 `scripts/build.sh` 产出 windows/amd64、linux/amd64、linux/arm64 三个目录与压缩包，产物自带模板/静态资源/主题/assets |
| 在线支付 | 用本地假网关（Python 实现 `submit.php` 与 `/payment/do.html`）加独立临时实例跑 26 条端到端断言，全部通过：易支付跳转与签名、虎皮椒 JSON 下单与二维码页、两类回调改状态、重复通知幂等、坏签名被拒、后台参数保存与密钥留空不覆盖；**虎皮椒支付宝已用真实商户号联调**：真实下单返回 `url`/`url_qrcode`、本站二维码页 200、按真实密钥签名的异步通知把订单改为已付款；真实网关的 `openid` 在数字与字符串间变化，已修兼容（`TestHupijiaoResponseToleratesOpenidTypes`）；微信 appid 的密钥被网关判 40029，待商户后台重新核对 |
| 版本与升级备份 | `VERSION` 1.0.0 注入 `gocms version` 与启动日志；`backup_schedule_test.go` 覆盖备份落盘/status 重载/保留 2 份裁剪/升级前备份命名不重复；`TestMigrateRejectsNewerSchema` 验证 `schema_version` 更高时拒绝迁移 |
| 显式迁移与升级演练 | `schema_migrations` 台账覆盖新库登记、重复迁移幂等、老库按 `schema_version` 补登记（`migrations_test.go`）；用 1.0.0 的 `pre-upgrade` 包在临时目录实测 `gocms migrate`：1.0.0 库升级到 `schema_version=4`、台账 1–4，登录后 `/admin/*`、`/cart` 全部 200；把 `schema_version` 改成 99 后 `gocms migrate` 以退出码 1 拒绝并提示「请升级程序」；备份里的 `config.json` 已验证不含 DSN |
| 搜索 FTS5 | `search_index_test.go` 覆盖触发器随增删改同步、触发器丢失后启动自动重建、`gocms reindex` 全量重建、短词 / 带空白 / 非 SQLite 回退 `LIKE` 的判定；真实数据副本（210 篇文章）上对 45 个词逐一比较 FTS 与 `LIKE` 命中数，全部一致；在副本上起实例，`/search?q=深色模式`（4 字）返回「共 1 篇内容」、`/search?q=评论`（2 字）返回「共 3 篇内容」、不存在的词返回 0；1.2.1 库实测 `gocms migrate` 应用迁移 5 并打印 `search_index=fts5(trigram)`，`gocms reindex` 输出「搜索索引已重建（fts5(trigram)）」；全新空目录下 `gocms migrate` 提示「数据库尚未配置」并退出码 1（不再空指针崩溃） |
| 外部搜索 Meilisearch | `meili_test.go` 用 `httptest` 假服务覆盖：搜索请求路径 / `q` / `limit` / `filter` / `Authorization`、草稿与待审内容不泄露、文章与问答的 upsert / delete 生命周期、重建（清空旧文档后写入示例文章与已发布问答，排除草稿 / 页面 / 待审 / 隐藏）、重建按钮保存搜索字段并失效缓存、未配置 / 非法地址 / 非 200 / 服务关闭时的回退、设置保存（密钥留空不覆盖、URL 与前缀校验、非法引擎回落 `builtin`）。真实 Meilisearch v1.11 容器（`getmeili/meilisearch:v1.11`）联调：SQLite 副本配置 4 个搜索键后 `gocms reindex-search` 退出码 0，Meilisearch stats 确认 `gocms_posts` 420 文档、`gocms_questions` 13 文档；带 `filter` 的搜索返回 5 条命中；站点 `/search?q=深色` 200 且包含目标文章；停掉 Meilisearch 后同一请求回退内置搜索仍 200 并记日志 |
| 订单导出与对账 | `admin_reports_test.go` 覆盖 CSV 表头/买家邮箱/BOM 文件名、举报状态 `all` 归一化、举报 CSV、schema 拒绝；后台 `/admin/reports` 与 `/admin/orders/export` 在 8123 冒烟实例上 200 |
| 邮件模板与日志 | 测试覆盖 `{items}` 模板替换与 `mail_logs` 落库；后台 `/admin/mail-logs` 空态与统计正常；模板在设置页可编辑，保留天数 1–365 |
| SEO | sitemap 尊重 `seo_sitemap_enabled`/`no_index`/分类标签开关并带稳定 ETag（`If-None-Match` 304 实测，注意 curl 经 PowerShell 会吞引号，改用 `Invoke-WebRequest` 验证）；robots 可关后台路径；搜索查询转义 `% _ \` 并加 noindex |
| 冒烟 | 8123 临时实例（`.tmp\smoke-p3`）完成安装 → 登录 → `/admin/reports`、`/admin/orders/export`、`/admin/mail-logs`、`/admin/settings`、`/admin/backup`、`/admin/forum/reports`、`/sitemap.xml`、`/robots.txt` 全部 200 |
| 备份恢复演练脚本 | 本机 `go build -buildvcs=false` 出 1.2.6 的 `gocms.exe`，起种子实例（SQLite、3 篇示例文章）安装后从后台下载备份 zip（58 KB）作为输入；`powershell -NoProfile -ExecutionPolicy Bypass -File scripts\restore-drill.ps1 -BackupFile .tmp\seed\backup.zip -Port 8199` 在 Windows PowerShell 5.1 上实跑通过：解包 → 起临时实例 → `/`、`/healthz`、`/sitemap.xml` 均 200（恢复出的 `cms.db` 692 KB），退出码 0，恢复实例启动日志无错误；故意传非 zip 文件时解包失败、退出码 1 并保留临时目录与日志。`bash -n scripts/restore-drill.sh` 通过（Git bash 5.3.20），但本机 Git bash 未装 `unzip`，`.sh` 版未实跑 |
| 跨库迁移（Docker 实测） | Docker `mysql:8.0`（13306）与 `postgres:16`（15432）：SQLite 开发库 dump（38 表 1366 行）→ `load --force` 两库成功，`migrate` 后 `schema_version=16`、`search_index=like`，`reindex` 退出码 0；新/旧两种 dump 均可导入；两库起实例 `/healthz` 与 `/` 均 200。本轮修复了 MySQL 严格模式零日期报错、dump 关联字段空键与旧 dump 兼容、非 FTS5 驱动 reindex 失败 |
| 真实浏览器回归（Edge 158 headless + CDP） | 19 步 / 26 个页面状态全部通过：首页、文章、商城、商品、购物车、后台仪表盘、后台 390 抽屉、前台 390 抽屉与二级菜单、系统深色首次访问、私信深色提示条。修复 6 项：购物车移动端溢出与结算卡网格、文章封面裁切、后台抽屉类名不匹配（`is-open` vs `open`）、前台首次访问跟随系统深色、侧栏二级菜单箭头与 `aria-expanded`、购物车按钮 `aria-label`。报告与截图保存在 `%TEMP%\gocms-edge-run\` |

### 2026-12-14（1.5.0：SQLite 收缩为本地构建、测试与旧站兼容）

- **MySQL 8.4 集成测试**：Docker `mysql:8.4` 上 `CMS_TEST_MYSQL_DSN` 指向测试库，`TestDatabaseDialect`、`TestLogicalBackupRoundTrip`、`TestAcquireBackupLockCrossProcess` 全部通过；MySQL 侧耗时约 20–30 秒。
- **PostgreSQL 16 集成测试**：Docker `postgres:16-alpine` 上 `CMS_TEST_PG_DSN` 指向测试库，同样三个用例全部通过，耗时约 1–3 秒。
- **安装向导与提交校验**：安装页不再显示 SQLite 选项，默认 MySQL 127.0.0.1:3306；`internal/cms/install_db_test.go` 的 `TestInstallWizardDropsSQLite`、`TestInstallPageHidesSQLite`、`TestInstallRejectsSQLiteSubmit` 通过，直接提交 `driver=sqlite` 会被拒（提示「请选择支持的数据库类型」且不写 `config.json`）。
- **Compose 配置**：`docker-compose.yml`（`gocms` + `mysql:8.4`）与 `docker-compose.postgres.yml`（`gocms` + `postgres:16-alpine`）均通过 `docker compose config -q` 校验；两份共用项目名与 `gocms-data` 卷，切换前需 `docker compose down`。
- **CI**：`go` 作业保留 SQLite 单元测试，新增 `integration-mysql` 与 `integration-postgres` 两个作业分别跑上述集成测试。
- 之前 1.4.0 的 SQLite 实跑记录保留在上表，作为历史记录；1.5.0 起 SQLite 只用于本地构建、测试与旧站兼容，生产只交付 MySQL / PostgreSQL。

## 13. 已知问题

- **虎皮椒微信支付返回 `40029`**：此前真实商户号联调时，微信 appid 被虎皮椒网关判为 `40029`，下单直接失败。原因之一是虎皮椒的支付宝与微信是两个独立通道、各有自己的 APPID/APPSECRET/网关，只配一组会让两个渠道混用凭据；v1.4.0 起后台分「支付宝通道」「微信通道」两组配置，订单详情页按渠道发起支付、回调按渠道验签。若两组都填对后微信仍报 `40029`，再到虎皮椒商户后台核对微信 appid 与账号绑定关系，并用 0.01 元订单走一遍真实回调；本站无法自证 appid 归属。
- **不支持多实例**：登录限流、指标、库存/优惠券扣减、备份调度与设置缓存都是单进程或单机假设，直接加副本会出现限流被绕过、库存超卖、指标清零、重复备份等问题，扩容前先看第 2 节。
- **CDN 整页共享缓存未支持**：HTML 里带每个会话独立的 CSRF token，不能直接开整页缓存；目前只能缓存静态资源，或按 Cookie 分键（命中率很低），详见第 7 节「CDN 整页缓存」。
- **改列类型 / 拆表要手写迁移**：迁移器只做增量（加表、加列、加索引），不会重建表；MySQL / PostgreSQL 的 `ALTER TABLE` 能改列类型但同样要写成迁移步骤，SQLite（本地/旧站）的手工步骤见第 5 节「SQLite 的表结构变更」。
- **没有渠道退款 API**：只能到支付网关后台人工退款，再回本站把订单改为已取消/已退款；退款流水与库存回补由本站记录，不走网关接口，见第 8 节。
- **恢复演练脚本覆盖有限**：只自动验证 SQLite 明文备份（仅本地、测试与旧站）；`.enc` 与 MySQL / PostgreSQL 的逻辑备份（`dump.sql`）需要人工按第 10 节步骤演练，生产恢复以逻辑备份 / `gocms dump`、`gocms load` 为准。

## 14. 排查

| 现象 | 处理 |
| --- | --- |
| 启动提示 `初始化失败` + SQL 错误 | 看驱动与 DSN 是否匹配；MySQL 检查库是否存在、字符集是否 utf8mb4；PostgreSQL 检查库/账号/`sslmode`；SQLite（仅本地/旧站）检查文件路径与目录写权限 |
| 后台能进但样式/图片 404 | 工作目录不对，`templates/`、`static/`、`assets/` 必须与二进制同级 |
| 上传失败 | 检查 `data/uploads/` 权限与 Nginx `client_max_body_size` |
| 邮件发不出去 | 后台「设置 → 邮件通知」里先点「保存并发送测试邮件」，错误会直接显示；465 端口走隐式 TLS，587 走 STARTTLS |
| 安装向导没有 SQLite 选项 / 提交 `driver=sqlite` 被拒 | 1.5.0 起安装向导只提供 MySQL / MariaDB 与 PostgreSQL，会提示「请选择支持的数据库类型」；本地 SQLite 用 `CMS_DB_DRIVER=sqlite` + `CMS_DB_DSN` 或 `data/config.json`，见第 5 节 |
| 访问 `/install` 又跳回后台 | 已安装站点会跳 `/admin`；要重装请先停服务并移走 `data/config.json`（SQLite 本地/旧站还要移走 `data/cms.db`；MySQL / PostgreSQL 则清空对应库） |
| 时间显示差 8 小时 | MySQL DSN 必须有 `loc=Local`；服务器时区建议 `Asia/Shanghai` |

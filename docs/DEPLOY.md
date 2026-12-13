# GoCMS 部署手册

面向「把 GoCMS 放到一台服务器上长期跑」的场景。开发调试看 [README](../README.md)，这里只讲部署。

## 0. 最快上线

三种方式任选一种。数据（数据库、上传文件、`config.json`、备份）都在 `CMS_DATA_DIR`，Docker 容器里是 `/app/data`，**备份只需要备份这个目录**。

### Docker

```bash
docker run -d --name gocms -p 8080:8080 -v gocms-data:/app/data ghcr.io/makessr/go-cms:latest
```

打开 <http://localhost:8080> 走安装向导（默认管理员 `admin` / `admin123`，登录后立刻改密码）。

### docker compose

仓库根目录的 `docker-compose.yml` 已配好镜像、端口映射与 `gocms-data` 数据卷，在仓库根目录执行：

```bash
docker compose up -d
```

它通过环境变量直接建 SQLite 库并写入默认管理员（管理员账号可用根目录的 `.env.example` 复制成 `.env` 覆盖），所以打开 <http://localhost:8080> 就是已安装的站点；想走安装向导，把 compose 里的 `CMS_DB_DRIVER` / `CMS_DB_DSN` 两行删掉再启动。

### 二进制包

从 [GitHub Releases](https://github.com/makessr/go-cms/releases) 下载对应平台的包，用同目录的 `SHA256SUMS` 核对校验和后解压，在产物根目录执行：

```bash
./gocms        # Linux / macOS
.\gocms.exe    # Windows
```

浏览器打开 <http://localhost:8080> 完成安装向导。生产环境务必把 `CMS_ADDR` 绑到 `127.0.0.1:8080` 并在前面配 Nginx（见第 6 节），同时把 `CMS_BASE_URL` 设为站点对外地址，保证 RSS 与支付回调里的链接正确。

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

## 2. 构建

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

## 3. 配置

所有配置都可用环境变量覆盖，优先级：环境变量 > `data/config.json`（安装向导写入）> 默认值。

| 变量 | 默认值 | 说明 |
| --- | --- | --- |
| `CMS_ADDR` | `:8080` | 监听地址；放在 Nginx 后面建议 `127.0.0.1:8080` |
| `CMS_DATA_DIR` | `data` | 数据目录：`cms.db`、`uploads/`、`config.json`、备份临时文件 |
| `CMS_DB_DRIVER` | 空 | `sqlite` / `mysql` / `postgres`；留空时读 `data/config.json` |
| `CMS_DB_DSN` | 空 | 连接串；SQLite 直接写文件路径 |
| `CMS_DEBUG` | 空 | `1` 打开 Gin 调试模式（生产不要开） |
| `CMS_ADMIN_USER` / `CMS_ADMIN_PASS` / `CMS_ADMIN_EMAIL` | `admin` / `admin123` / `admin@example.com` | 首次建库时创建的管理员 |
| `CMS_SEED_DEMO` | 空 | 填数字时补齐对应数量的 Markdown 示例文章（`md-tutorial-*`），已存在则跳过 |
| `CMS_BASE_URL` | 空 | 站点外部地址，用于 RSS / 邮件里的绝对链接；留空时用请求 Host |

生产环境示例：

```bash
export CMS_ADDR=127.0.0.1:8080
export CMS_DATA_DIR=/var/lib/gocms
export CMS_BASE_URL=https://example.com
./gocms
```

## 4. 数据库

### SQLite（默认，推荐单机小站）

零配置，`data/cms.db` 就是全部数据，启动时自动建表、写入默认配置与管理员。后台「备份」页支持一键导出（`VACUUM INTO` 生成一致性快照，连 WAL 一起打包），也能在页面上传备份文件恢复。

并发上限就是一个写者：SQLite 连接池被限制成 1，适合个人站点与低并发团队站。日 PV 上万再考虑 MySQL。

### MySQL / MariaDB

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

启动时会自动迁移 28 张表（含商城 products / orders）并写入默认数据。已在本机 MySQL 8.4 上实测（见第 9 节），MariaDB 10.x 语法兼容，未单独实测。

MySQL 下后台「备份」页同样可以一键下载：zip 里的 `dump.sql` 是纯 Go 生成的数据脚本（`DELETE` + `INSERT`，恢复时关外键检查），不需要在服务器上安装 `mysqldump`。想用原生工具做定时备份也可以：

```bash
mysqldump --single-transaction --default-character-set=utf8mb4 \
  -u gocms -p gocms | gzip > gocms-$(date +%F).sql.gz
```

### PostgreSQL

DSN 形如 `host=127.0.0.1 port=5432 user=gocms password=强密码 dbname=gocms sslmode=disable`。建表、查询里与 SQLite 不同的写法（按天统计、保留字列名等）已按驱动分支适配，并在本机 `postgres:16-alpine` 容器上做过真实联调（容器端口映射到 5433）：

```bash
export CMS_TEST_PG_DSN='host=127.0.0.1 port=5433 user=postgres password=你的密码 dbname=gocms_it sslmode=disable'
go test ./internal/cms -run TestDatabaseDialect -v
go test ./internal/cms -run TestLogicalBackupRoundTrip -v
```

后台备份页在 PostgreSQL 下会导出 `dump.sql`（`TRUNCATE ... CASCADE` + `INSERT` + 每表 `setval` 修正自增序列），恢复在单连接事务里执行，失败回滚。

## 5. 以服务方式常驻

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

## 6. Nginx 反向代理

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

## 7. 在线支付（可选）

商城默认线下收款；要收在线支付，在后台「设置 → 在线支付」填参数即可，程序里没有额外环境变量。

| 网关 | 必填 | 回调地址（要能被公网访问） |
| --- | --- | --- |
| 易支付（彩虹通用协议） | 接口地址、商户 ID、商户密钥；渠道选支付宝 / 微信 | `https://<站点地址>/pay/notify/epay` |
| 虎皮椒 | 接口地址（默认 `https://api.xunhupay.com/payment/do.html`）、APPID、APPSECRET | `https://<站点地址>/pay/notify/hupijiao` |

注意：

- 后台「站点地址」必须是公网地址（`https://...`），程序用它拼 `notify_url` / `return_url`；本地调试要么做内网穿透，要么临时改这里。
- 回调路径已豁免 CSRF（外部服务器没有本站 Cookie），安全性靠签名 + 金额校验 + `status = 'pending'` 条件更新三重保障。
- 只支持「付款成功即把订单改成已付款」，没有退款接口；需要退款时在网关后台操作，再回本站把订单改为已取消（会把库存加回去）。
- 换网关只影响新发起的支付；已下的订单仍按订单上记录的网关回调。
- 密钥是密码框，保存后不回显；要清空请直接改动数据库。

## 8. 备份与升级

备份分两半：数据库 + `data/uploads/`。

- 三种数据库都可以在后台「备份」页下载 zip（含数据库快照或 `dump.sql`、config.json、uploads），也是恢复入口。备份里的 `config.json` 只写驱动名，不含数据库密码或原始 DSN。
- SQLite 的快照用 `VACUUM INTO` 生成，恢复前会把旧库重命名为 `cms.db.bak-<时间戳>`。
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
- 搜索索引：SQLite 上迁移 5（`search-fts`）会建 FTS5 `post_fts` / `question_fts`（external-content + trigram，3 字以上走索引，短词回退 `LIKE`），`./gocms migrate` 输出 `search_index=fts5(trigram)` 即生效；升级后搜索结果异常、或手工重建过 `posts` / `questions` 表时，跑一次 `./gocms reindex` 重建（MySQL / PostgreSQL 不支持 FTS5，会提示无需重建）。
- 升级演练（推荐在临时目录，不碰生产）：解压一个 `pre-upgrade-*.zip` 到临时目录并**删掉其中的 `config.json`**（它会指回原库），设 `CMS_DATA_DIR=<临时目录>` 后跑 `./gocms migrate`；再用同一数据目录起临时端口，登录抽查文章/订单/附件。降级保护由 `TestMigrateRejectsNewerSchema` 覆盖。
- 发布包带 `VERSION` 与 `SHA256SUMS`；`./gocms version` 输出的版本应与目录里的 `VERSION` 一致，不一致说明拿错了包或构建没注入版本。

## 9. 上线安全清单

- [ ] 改掉默认管理员密码（`admin` / `admin123`），或首次启动就用 `CMS_ADMIN_PASS` 指定强密码
- [ ] `CMS_BASE_URL` 填公网地址，后台站点地址一致
- [ ] 全站 HTTPS，且 Nginx 传 `X-Forwarded-Proto`
- [ ] MySQL 不要对公网开放 3306；DSN 用最小权限账号
- [ ] `CMS_DEBUG` 不要设为 `1`
- [ ] 确认 `data/` 只有运行账号可写，`config.json` 里可能有数据库密码
- [ ] 开启「敏感词过滤」与评论审核；社区开放注册时先设好审核策略
- [ ] 开启在线支付前，先在小额订单上走一遍真实回调（网关后台能看到通知记录），确认站点地址公网可达

## 10. 实测记录（2026-12-08 / 12-09）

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
| 订单导出与对账 | `admin_reports_test.go` 覆盖 CSV 表头/买家邮箱/BOM 文件名、举报状态 `all` 归一化、举报 CSV、schema 拒绝；后台 `/admin/reports` 与 `/admin/orders/export` 在 8123 冒烟实例上 200 |
| 邮件模板与日志 | 测试覆盖 `{items}` 模板替换与 `mail_logs` 落库；后台 `/admin/mail-logs` 空态与统计正常；模板在设置页可编辑，保留天数 1–365 |
| SEO | sitemap 尊重 `seo_sitemap_enabled`/`no_index`/分类标签开关并带稳定 ETag（`If-None-Match` 304 实测，注意 curl 经 PowerShell 会吞引号，改用 `Invoke-WebRequest` 验证）；robots 可关后台路径；搜索查询转义 `% _ \` 并加 noindex |
| 冒烟 | 8123 临时实例（`.tmp\smoke-p3`）完成安装 → 登录 → `/admin/reports`、`/admin/orders/export`、`/admin/mail-logs`、`/admin/settings`、`/admin/backup`、`/admin/forum/reports`、`/sitemap.xml`、`/robots.txt` 全部 200 |

## 11. 排查

| 现象 | 处理 |
| --- | --- |
| 启动提示 `初始化失败` + SQL 错误 | 看驱动与 DSN 是否匹配；MySQL 检查库是否存在、字符集是否 utf8mb4 |
| 后台能进但样式/图片 404 | 工作目录不对，`templates/`、`static/`、`assets/` 必须与二进制同级 |
| 上传失败 | 检查 `data/uploads/` 权限与 Nginx `client_max_body_size` |
| 邮件发不出去 | 后台「设置 → 邮件通知」里先点「保存并发送测试邮件」，错误会直接显示；465 端口走隐式 TLS，587 走 STARTTLS |
| 访问 `/install` 又跳回后台 | 已安装站点会跳 `/admin`；要重装请先停服务并移走 `data/config.json` 与数据库文件 |
| 时间显示差 8 小时 | MySQL DSN 必须有 `loc=Local`；服务器时区建议 `Asia/Shanghai` |

# GoCMS 部署手册

面向「把 GoCMS 放到一台服务器上长期跑」的场景。开发调试看 [README](../README.md)，这里只讲部署。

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

MySQL 下后台「备份」页会提示「请在数据库端备份」，用 `mysqldump`：

```bash
mysqldump --single-transaction --default-character-set=utf8mb4 \
  -u gocms -p gocms | gzip > gocms-$(date +%F).sql.gz
```

### PostgreSQL

DSN 形如 `host=127.0.0.1 port=5432 user=gocms password=强密码 dbname=gocms sslmode=disable`。建表、查询里与 SQLite 不同的写法（按天统计、保留字列名等）已经按驱动分支适配，但**这一轮没有可用的 PostgreSQL 实例，未做真实联调**，上线前请先跑一遍：

```bash
export CMS_TEST_PG_DSN='host=127.0.0.1 port=5432 user=gocms password=强密码 dbname=gocms_it sslmode=disable'
go test ./internal/cms -run TestDatabaseDialect -v
```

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

注意两点：

- 站点要识别真实协议与来源 IP，Nginx 必须传 `X-Forwarded-For` / `X-Forwarded-Proto`；HTTPS 终止在 Nginx 时，Cookie 由程序按请求协议决定 `Secure`。
- 后台「系统 → 站点地址」要填 `https://example.com`，否则 RSS、邮件里的链接会是内网地址。

## 7. 备份与升级

备份分两半：数据库 + `data/uploads/`。

- SQLite：后台「备份」页一键下载 zip（含数据库快照、config.json、uploads），也是恢复入口。
- MySQL：`mysqldump` 定时任务 + `rsync`/`rclone` 同步 `data/uploads/`。
- 升级：停服务 → 备份 → 覆盖二进制与 `templates/ static/ assets/ themes/` → 启动。启动时自动做数据库迁移，旧表只加不删；确认没问题再删旧备份。

## 8. 上线安全清单

- [ ] 改掉默认管理员密码（`admin` / `admin123`），或首次启动就用 `CMS_ADMIN_PASS` 指定强密码
- [ ] `CMS_BASE_URL` 填公网地址，后台站点地址一致
- [ ] 全站 HTTPS，且 Nginx 传 `X-Forwarded-Proto`
- [ ] MySQL 不要对公网开放 3306；DSN 用最小权限账号
- [ ] `CMS_DEBUG` 不要设为 `1`
- [ ] 确认 `data/` 只有运行账号可写，`config.json` 里可能有数据库密码
- [ ] 开启「敏感词过滤」与评论审核；社区开放注册时先设好审核策略

## 9. 本轮实测记录（2026-12-08）

| 项目 | 结论 |
| --- | --- |
| SQLite | 全量 `go test ./...` 通过；前台首页、文章页、社区、搜索、RSS、sitemap 均 200 |
| MySQL 8.4 | 起容器 `mysql:8.4` 实测：自动迁移 28 张表、写入默认站点配置；管理员登录、发文（含标签）、前台文章页与首页卡片、社区注册发问、20+ 个后台页面全部正常 |
| MySQL 方言修正 | 修了 3 处 SQLite 特有写法：`settings.key` 是 MySQL 保留字（改为结构化条件自动加引号）、按天统计的 `strftime`（改为按驱动分支）、后台备份入口在非 SQLite 下给出明确提示 |
| PostgreSQL | 语法已按驱动适配，但本机拉不到 `postgres` 镜像（registry 网络不可达），**未做真实联调** |
| SMTP | 本机起最小 SMTP 收件端实测：后台「保存并发送测试邮件」能真实投递，抓到的邮件是 `multipart/alternative`，纯文本与 HTML 两段 base64 正常，中文主题正确编码；本轮补上了缺失的 `Date` 与 `Message-ID` 头；SMTP 端口不通时错误会原样显示在后台提示里 |
| 构建脚本 | `scripts/build.ps1` 与 `scripts/build.sh` 产出 windows/amd64、linux/amd64、linux/arm64 三个目录与压缩包，产物自带模板/静态资源/主题/assets |

## 10. 排查

| 现象 | 处理 |
| --- | --- |
| 启动提示 `初始化失败` + SQL 错误 | 看驱动与 DSN 是否匹配；MySQL 检查库是否存在、字符集是否 utf8mb4 |
| 后台能进但样式/图片 404 | 工作目录不对，`templates/`、`static/`、`assets/` 必须与二进制同级 |
| 上传失败 | 检查 `data/uploads/` 权限与 Nginx `client_max_body_size` |
| 邮件发不出去 | 后台「设置 → 邮件通知」里先点「保存并发送测试邮件」，错误会直接显示；465 端口走隐式 TLS，587 走 STARTTLS |
| 访问 `/install` 又跳回后台 | 已安装站点会跳 `/admin`；要重装请先停服务并移走 `data/config.json` 与数据库文件 |
| 时间显示差 8 小时 | MySQL DSN 必须有 `loc=Local`；服务器时区建议 `Asia/Shanghai` |

#!/usr/bin/env bash
#
# 备份恢复演练（Linux / macOS）：把备份包解到临时目录、起临时实例、做 HTTP 健康检查。
#
# 与 scripts/restore-drill.ps1 同一套流程，用于验证「备份真的能恢复」，不碰生产数据：
#   说明：本脚本只自动演练 SQLite 备份（本地 / 测试 / 旧站兼容场景）；生产 MySQL / PostgreSQL
#   的备份恢复请按 docs/DEPLOY.md「备份与升级」用逻辑备份到后台「备份 → 恢复」或 gocms load。
#   1. 校验备份文件（只支持 GoCMS 明文 zip；.enc 需先在后台解密，
#      MySQL / PostgreSQL 的 dump.sql 需要外部数据库，脚本都会明确报错）；
#   2. 解包到 <WorkDir>/extract，按 manifest.json 校验 app=gocms，
#      把 cms.db 与 uploads/ 放进 <WorkDir>/data；备份包里的 config.json 不拷贝
#      （它记录的是生产环境的数据库路径），改用 CMS_DB_DRIVER / CMS_DB_DSN 指向临时库；
#   3. 以二进制所在目录为工作目录启动实例（GoCMS 按当前目录加载 templates/static/themes/assets），
#      CMS_DATA_DIR 指向临时数据目录，只监听 127.0.0.1:<Port>；启动前清空从当前会话继承的
#      CMS_DB_* / CMS_BACKUP_* / CMS_ALERT_WEBHOOK，避免误连生产库或触发自动备份；
#   4. 30 秒内轮询 / 与 /healthz，返回 200 即通过；/sitemap.xml 要求 200，站点设置里关闭了
#      sitemap（seo_sitemap_enabled=false）时返回 404 按「跳过」处理；
#   5. 结束时停掉进程：通过后清理临时目录（--keep 保留），失败时保留目录与日志。
#
# 任何一步失败都以退出码 1 结束。
#
# 说明：GoCMS 没有 `gocms restore` CLI，恢复入口是后台「备份 → 恢复」；本脚本把备份内容
# 还原成一个 data 目录再启动同一二进制，相当于在另一台机器上恢复后抽查。
#
# 用法：
#   ./scripts/restore-drill.sh --backup-file ./data/backups/backup-20261214-030000.zip
#   ./scripts/restore-drill.sh --backup-file ./cms.zip --binary ./dist/gocms-linux-amd64/gocms --port 8299 --keep
#
set -euo pipefail

usage() {
    cat <<'USAGE'
用法: restore-drill.sh --backup-file <备份zip> [选项]

必填:
  --backup-file <路径>   后台「备份」页下载的 zip，或 CMS_BACKUP_DIR 里的备份文件

可选:
  --binary <路径>        gocms 可执行文件，默认 ./gocms（所在目录须带 templates/ 与 static/）
  --work-dir <路径>      临时目录，默认 ./.tmp/restore-drill（已存在时需 --force）
  --port <端口>          临时实例端口，默认 8199（只绑 127.0.0.1）
  --keep                 演练通过后也保留临时目录
  --force                临时目录已存在时先清空
  -h, --help             显示本帮助

退出码: 0 通过，1 失败。
USAGE
}

BACKUP_FILE=""
BINARY="./gocms"
WORK_DIR="./.tmp/restore-drill"
PORT=8199
KEEP=0
FORCE=0

fail() {
    echo "备份恢复演练失败：$*" >&2
    exit 1
}

while [ $# -gt 0 ]; do
    case "$1" in
        --backup-file)
            [ $# -ge 2 ] || fail "--backup-file 需要一个参数"
            BACKUP_FILE="$2"
            shift 2
            ;;
        --backup-file=*)
            BACKUP_FILE="${1#*=}"
            shift
            ;;
        --binary)
            [ $# -ge 2 ] || fail "--binary 需要一个参数"
            BINARY="$2"
            shift 2
            ;;
        --binary=*)
            BINARY="${1#*=}"
            shift
            ;;
        --work-dir)
            [ $# -ge 2 ] || fail "--work-dir 需要一个参数"
            WORK_DIR="$2"
            shift 2
            ;;
        --work-dir=*)
            WORK_DIR="${1#*=}"
            shift
            ;;
        --port)
            [ $# -ge 2 ] || fail "--port 需要一个参数"
            PORT="$2"
            shift 2
            ;;
        --port=*)
            PORT="${1#*=}"
            shift
            ;;
        --keep)
            KEEP=1
            shift
            ;;
        --force)
            FORCE=1
            shift
            ;;
        -h|--help)
            usage
            exit 0
            ;;
        *)
            usage >&2
            fail "未知参数：$1"
            ;;
    esac
done

if [ -z "$BACKUP_FILE" ]; then
    usage >&2
    fail "缺少必填参数 --backup-file"
fi
case "$PORT" in
    ''|*[!0-9]*) fail "--port 必须是数字，收到：$PORT" ;;
esac
if [ "$PORT" -lt 1 ] || [ "$PORT" -gt 65535 ]; then
    fail "--port 必须在 1-65535 之间，收到：$PORT"
fi

for tool in curl unzip; do
    command -v "$tool" >/dev/null 2>&1 || fail "缺少命令 $tool，请先安装"
done

echo "==> 检查备份文件"
[ -f "$BACKUP_FILE" ] || fail "备份文件不存在或不是文件：$BACKUP_FILE"
BACKUP_FILE="$(cd "$(dirname "$BACKUP_FILE")" && pwd)/$(basename "$BACKUP_FILE")"
case "$BACKUP_FILE" in
    *.enc)
        fail "备份已加密（.enc）：GoCMS 没有 CLI 解密命令。请先在后台「备份」页用同一个 CMS_BACKUP_PASSPHRASE 解密/恢复，或把明文 zip 交给本脚本。"
        ;;
esac
BACKUP_SIZE="$(du -h "$BACKUP_FILE" | cut -f1 | tr -d ' ')"

echo "==> 检查可执行文件"
[ -f "$BINARY" ] || fail "gocms 可执行文件不存在：$BINARY（默认 ./gocms，可用 --binary 指定）"
[ -x "$BINARY" ] || fail "gocms 不可执行：$BINARY（chmod +x 后再试）"
BINARY="$(cd "$(dirname "$BINARY")" && pwd)/$(basename "$BINARY")"
BIN_DIR="$(dirname "$BINARY")"
for needle in templates static; do
    [ -d "$BIN_DIR/$needle" ] || fail "二进制目录缺少 $needle/：GoCMS 按工作目录加载模板与静态资源。请用完整发布目录里的 gocms，或把二进制放到产物根目录。"
done

echo "==> 准备临时目录"
mkdir -p "$(dirname "$WORK_DIR")"
WORK_DIR="$(cd "$(dirname "$WORK_DIR")" && pwd)/$(basename "$WORK_DIR")"
case "$WORK_DIR" in
    /|/root|/home|"$HOME") fail "拒绝把临时目录设为 $WORK_DIR" ;;
esac
if [ -e "$WORK_DIR" ]; then
    if [ "$FORCE" -ne 1 ]; then
        fail "临时目录已存在：$WORK_DIR。确认可以清空后加 --force，或换一个 --work-dir。"
    fi
    rm -rf -- "$WORK_DIR"
fi
mkdir -p "$WORK_DIR/data"
DATA_DIR="$WORK_DIR/data"
EXTRACT_DIR="$WORK_DIR/extract"

echo "==> 检查端口 $PORT 是否可用"
if (echo >"/dev/tcp/127.0.0.1/$PORT") 2>/dev/null; then
    fail "端口 $PORT 已被占用，换个 --port 再试。"
fi

echo "==> 解包备份（$BACKUP_SIZE）"
unzip -q "$BACKUP_FILE" -d "$EXTRACT_DIR" || fail "解包失败：$BACKUP_FILE"
[ -f "$EXTRACT_DIR/manifest.json" ] || fail "解包后没有 manifest.json，这不像是 GoCMS 的备份包。"
grep -Eq '"app"[[:space:]]*:[[:space:]]*"gocms"' "$EXTRACT_DIR/manifest.json" \
    || fail "manifest.json 里没有 app=gocms，这不是 GoCMS 的备份包。"
if [ -f "$EXTRACT_DIR/cms.db" ]; then
    cp -f "$EXTRACT_DIR/cms.db" "$DATA_DIR/cms.db"
elif [ -f "$EXTRACT_DIR/dump.sql" ]; then
    fail "备份是 MySQL / PostgreSQL 逻辑备份（dump.sql），需要外部数据库：先启动同版本 GoCMS 让它建表，再到后台「备份 → 恢复」导入；本脚本只自动演练 SQLite 备份。"
else
    fail "备份包里没有 cms.db 或 dump.sql，备份可能不完整。"
fi
# config.json 不拷贝：里面是生产环境的 driver/DSN，可能指回生产库；改用下面的环境变量。
[ -d "$EXTRACT_DIR/uploads" ] && cp -R "$EXTRACT_DIR/uploads" "$DATA_DIR/uploads"

echo "==> 启动临时实例 http://127.0.0.1:$PORT/（数据目录 $DATA_DIR）"
unset_names="CMS_ADDR CMS_DATA_DIR CMS_BASE_URL CMS_DB_DRIVER CMS_DB_DSN \
CMS_BACKUP_INTERVAL CMS_BACKUP_DIR CMS_BACKUP_KEEP CMS_BACKUP_REMOTE_DIR CMS_BACKUP_PASSPHRASE \
CMS_BACKUP_S3_ENDPOINT CMS_BACKUP_S3_BUCKET CMS_BACKUP_S3_REGION CMS_BACKUP_S3_ACCESS_KEY \
CMS_BACKUP_S3_SECRET_KEY CMS_BACKUP_S3_PREFIX CMS_BACKUP_S3_PATH_STYLE CMS_ALERT_WEBHOOK CMS_SEED_DEMO"
for name in $unset_names; do
    unset "$name" 2>/dev/null || true
done
export CMS_ADDR="127.0.0.1:$PORT"
export CMS_DATA_DIR="$DATA_DIR"
export CMS_BASE_URL="http://127.0.0.1:$PORT"
export CMS_BACKUP_INTERVAL="0"
export CMS_DB_DRIVER="sqlite"
export CMS_DB_DSN="$DATA_DIR/cms.db"

STDOUT_LOG="$WORK_DIR/gocms.stdout.log"
STDERR_LOG="$WORK_DIR/gocms.stderr.log"
PID=""
cleanup() {
    if [ -n "$PID" ] && kill -0 "$PID" 2>/dev/null; then
        kill "$PID" 2>/dev/null || true
        wait "$PID" 2>/dev/null || true
    fi
}
trap cleanup EXIT

# 以二进制所在目录为工作目录启动；exec 让子 shell 直接变成 gocms，$! 就是它的 PID。
(
    cd "$BIN_DIR"
    exec "$BINARY"
) >"$STDOUT_LOG" 2>"$STDERR_LOG" &
PID=$!

http_status() {
    curl -s -o /dev/null -w '%{http_code}' --max-time 3 "$1" 2>/dev/null || true
}

echo "==> 轮询 / 与 /healthz（超时 30 秒）"
BASE_URL="http://127.0.0.1:$PORT"
BASE_STATUS="000"
HEALTH_STATUS="000"
SITEMAP_STATUS="000"
DEADLINE=$((SECONDS + 30))
while [ "$SECONDS" -lt "$DEADLINE" ]; do
    if ! kill -0 "$PID" 2>/dev/null; then
        fail "临时实例启动后退出。stderr 尾部：$(printf '\n%s' "$(tail -n 20 "$STDERR_LOG" 2>/dev/null || true)")"
    fi
    BASE_STATUS="$(http_status "$BASE_URL/")"
    HEALTH_STATUS="$(http_status "$BASE_URL/healthz")"
    SITEMAP_STATUS="$(http_status "$BASE_URL/sitemap.xml")"
    if [ "$BASE_STATUS" = "200" ] && [ "$HEALTH_STATUS" = "200" ]; then
        break
    fi
    sleep 0.5
done

if ! kill -0 "$PID" 2>/dev/null; then
    fail "临时实例启动后退出。stderr 尾部：$(printf '\n%s' "$(tail -n 20 "$STDERR_LOG" 2>/dev/null || true)")"
fi
if [ "$BASE_STATUS" != "200" ] || [ "$HEALTH_STATUS" != "200" ]; then
    fail "30 秒内首页或健康检查未返回 200（/=$BASE_STATUS，/healthz=$HEALTH_STATUS）。stderr 尾部：$(printf '\n%s' "$(tail -n 20 "$STDERR_LOG" 2>/dev/null || true)")"
fi
case "$SITEMAP_STATUS" in
    200)
        echo "    / = 200，/healthz = 200，/sitemap.xml = 200"
        ;;
    404)
        echo "    / = 200，/healthz = 200；/sitemap.xml = 404（站点可能关闭了 sitemap，跳过）"
        ;;
    *)
        fail "/sitemap.xml 未返回 200 或 404（状态码 $SITEMAP_STATUS），恢复后的站点可能不完整。"
        ;;
esac

DB_SIZE="$(du -h "$DATA_DIR/cms.db" | cut -f1 | tr -d ' ')"
echo "    恢复出的 SQLite 库：$DATA_DIR/cms.db（$DB_SIZE）"

cleanup
PID=""
echo "备份恢复演练通过：$BACKUP_FILE"
if [ "$KEEP" -eq 1 ]; then
    echo "临时目录保留在 $WORK_DIR"
else
    rm -rf -- "$WORK_DIR"
    echo "临时目录已清理（--keep 可保留）"
fi
exit 0

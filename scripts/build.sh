#!/usr/bin/env bash
# 构建可发布的 GoCMS 目录与压缩包（Linux/macOS 用；Windows 请用 scripts/build.ps1）。
#
#   ./scripts/build.sh                    # 默认 linux/amd64 linux/arm64
#   TARGETS="linux/amd64" ./scripts/build.sh
#   TARGETS="darwin/arm64" NO_ARCHIVE=1 ./scripts/build.sh
set -euo pipefail

cd "$(dirname "$0")/.."

VERSION="${VERSION:-$(cat VERSION 2>/dev/null || echo dev)}"
BUILD_TIME="${BUILD_TIME:-$(date -u +%Y-%m-%dT%H:%M:%SZ)}"
TARGETS="${TARGETS:-linux/amd64 linux/arm64}"
OUT_DIR="${OUT_DIR:-dist}"
NO_ARCHIVE="${NO_ARCHIVE:-0}"
RUNTIME_DIRS="templates static assets themes"

for dir in $RUNTIME_DIRS; do
  [ -d "$dir" ] || { echo "缺少运行期目录: $dir" >&2; exit 1; }
done

rm -rf "$OUT_DIR"
mkdir -p "$OUT_DIR"

for target in $TARGETS; do
  goos="${target%%/*}"
  goarch="${target##*/}"
  [ -n "$goos" ] && [ -n "$goarch" ] && [ "$goos" != "$goarch" ] || {
    echo "目标格式应为 os/arch，例如 linux/amd64，收到: $target" >&2
    exit 1
  }

  name="gocms-$goos-$goarch"
  dest="$OUT_DIR/$name"
  mkdir -p "$dest"

  exe="gocms"
  [ "$goos" = "windows" ] && exe="gocms.exe"

  echo "构建 $goos/$goarch ..."
  CGO_ENABLED=0 GOOS="$goos" GOARCH="$goarch" \
    go build -trimpath -ldflags "-s -w -X gocms/internal/cms.Version=$VERSION -X gocms/internal/cms.BuildTime=$BUILD_TIME" -o "$dest/$exe" .

  for dir in $RUNTIME_DIRS; do
    cp -R "$dir" "$dest/$dir"
  done
  cp README.md "$dest/"
  cp docs/DEPLOY.md "$dest/"

  printf '%s\n' "$VERSION" > "$dest/VERSION"

  mkdir -p "$dest/data/uploads"
  : > "$dest/data/.keep"

  if [ "$NO_ARCHIVE" != "1" ]; then
    if [ "$goos" = "windows" ]; then
      ( cd "$dest" && zip -qr "../$name.zip" . )
      echo "  $name.zip"
    else
      tar -czf "$OUT_DIR/$name.tar.gz" -C "$dest" .
      echo "  $name.tar.gz"
    fi
  fi
done

if command -v sha256sum >/dev/null 2>&1; then
  ( cd "$OUT_DIR" && sha256sum *.zip *.tar.gz 2>/dev/null > SHA256SUMS || true )
fi

echo "完成，版本 $VERSION，输出目录: $OUT_DIR"

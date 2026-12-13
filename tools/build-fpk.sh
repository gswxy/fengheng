#!/bin/bash
# 打包风衡 fpk（飞牛 fnOS 应用包）。
# 结构与官方 fnpack 产物一致：外层 gzip tar（manifest+cmd+wizard+app.tgz），
# 内层 app.tgz（bin/config/ui），manifest.checksum = md5(app.tgz)。
set -euo pipefail
cd "$(dirname "$0")/.."
GO=$(command -v go || echo /usr/local/go/bin/go)
VER=$(awk '/^version/ {print $3}' manifest)
echo "== 版本 $VER：编译后端 =="
( cd backend
  CGO_ENABLED=0 GOOS=linux GOARCH=amd64 "$GO" build -o ../app/bin/fengheng ./cmd/fengheng
  CGO_ENABLED=0 GOOS=linux GOARCH=amd64 "$GO" build -o ../app/bin/fh-guard  ./cmd/guard
  CGO_ENABLED=0 GOOS=linux GOARCH=amd64 "$GO" build -o ../app/bin/fh-audit ./cmd/audit )
echo "== 编译前端 =="
( cd frontend && npm run build >/dev/null )
echo "== 组装 =="
STAGE=$(mktemp -d); OUT=$(mktemp -d); trap 'rm -rf "$STAGE" "$OUT"' EXIT
cp -r app/bin "$STAGE/"
cp -r app/ui  "$STAGE/"
mkdir -p "$STAGE/config" && cp config/privilege config/resource "$STAGE/config/"
cp packaging/ui/config "$STAGE/ui/config"
cp -r packaging/ui/images "$STAGE/ui/images"
tar czf "$OUT/app.tgz" -C "$STAGE" bin config ui
SUM=$(md5sum "$OUT/app.tgz" | cut -d' ' -f1)
cp manifest "$OUT/manifest"
echo "checksum                   = $SUM" >> "$OUT/manifest"
cp LICENSE "$OUT/" 2>/dev/null || true
cp -r cmd config wizard ICON.PNG ICON_256.PNG "$OUT/"
PKG="fengheng-$VER.fpk"
tar czf "$PKG" -C "$OUT" app.tgz LICENSE cmd config ICON.PNG ICON_256.PNG manifest wizard
echo "== 完成：$PKG ($(du -h "$PKG" | cut -f1)) =="

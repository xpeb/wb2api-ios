#!/usr/bin/env bash
# 同步 workbuddy2api-panel 上游源码到 gateway/ 目录。
#
# 用法:
#   bash scripts/sync-gateway.sh [REF] [REPO]
#     REF  上游分支 / tag / commit（默认 main）
#     REPO owner/name（默认 misakano7545/workbuddy2api-panel）
#
# 行为:
#   - 下载 codeload tarball 解压，替换 gateway/ 中除本地新增文件以外的内容；
#   - 保留 cmd/server/ios_export.go、cmd/server/gateway_entry.go（本地集成层）；
#   - 只保留 cmd/server 的跨平台源码，剔除 *_test.go、testdata 与 Windows 专用桌面文件；
#   - 对 cmd/server/main.go 应用 scripts/patch-main.py（拆出 runGateway）；
#   - 写回 UPSTREAM.txt（记录上游仓库、commit、同步时间）。

set -euo pipefail

REF="${1:-main}"
REPO="${2:-misakano7545/workbuddy2api-panel}"

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
GW="$ROOT/gateway"

TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT

echo "==> 下载 $REPO @ $REF"
curl -fsSL --retry 3 -o "$TMP/src.tar.gz" "https://codeload.github.com/$REPO/tar.gz/$REF"
mkdir -p "$TMP/src"
tar -xzf "$TMP/src.tar.gz" -C "$TMP/src" --strip-components=1
SRC="$TMP/src"

# 解析真实 commit SHA（用于可追溯）；有 GITHUB_TOKEN 时带上，避免匿名 API 限流
CURL_AUTH=()
if [ -n "${GITHUB_TOKEN:-}" ]; then CURL_AUTH=(-H "Authorization: Bearer $GITHUB_TOKEN"); fi
COMMIT="$(curl -fsSL ${CURL_AUTH[@]+"${CURL_AUTH[@]}"} "https://api.github.com/repos/$REPO/commits/$REF" | python3 -c 'import json,sys; print(json.load(sys.stdin).get("sha","unknown"))' 2>/dev/null || echo "$REF")"

# 1) 备份本地集成层文件
mkdir -p "$TMP/keep"
for f in ios_export.go gateway_entry.go; do
  if [ -f "$GW/cmd/server/$f" ]; then
    cp "$GW/cmd/server/$f" "$TMP/keep/$f"
  fi
done

# 2) 清掉旧快照，拷入新快照
rm -rf "$GW/cmd" "$GW/internal"
mkdir -p "$GW/cmd/server" "$GW/internal"

cp "$SRC/go.mod" "$SRC/go.sum" "$GW/"

# cmd/server：只保留跨平台源码（Windows 托盘/桌面日志不进 App）
for f in "$SRC"/cmd/server/*.go; do
  case "$(basename "$f")" in
    *_test.go) continue ;;
    desktop_windows.go | desktop_log_windows.go) continue ;;
  esac
  cp "$f" "$GW/cmd/server/"
done

# internal：全部非测试源码；保留运行时 go:embed 资源（panel 前端 / prompt / model.json）
cp -R "$SRC/internal" "$GW/internal"
find "$GW/internal" -name '*_test.go' -type f -delete
find "$GW/internal" -type d -name testdata -prune -exec rm -rf {} +
rm -f "$GW/internal/ratelimit/README.md"

# 3) 恢复本地集成层文件
for f in ios_export.go gateway_entry.go; do
  if [ -f "$TMP/keep/$f" ]; then
    cp "$TMP/keep/$f" "$GW/cmd/server/$f"
  fi
done

# 4) 拆分 main.go（拆出 runGateway 供 c-archive 调用）
python3 "$ROOT/scripts/patch-main.py" "$GW/cmd/server/main.go"

# 5) 写回 UPSTREAM.txt
DEFAULT_VER="$(grep -m1 'var appVersion = ' "$GW/cmd/server/main.go" | sed -E 's/.*"([^"]+)".*/\1/')"
cat > "$GW/UPSTREAM.txt" <<EOF
上游仓库: https://github.com/$REPO
上游 commit: $COMMIT
上游 ref（本次同步输入）: $REF
网关默认版本串（构建时用 -X main.appVersion 注入日期版本）: $DEFAULT_VER
同步时间（UTC）: $(date -u +%Y-%m-%dT%H:%M:%SZ)
说明: gateway/ 是该仓库的精简源码快照（cmd/server 跨平台源码、internal/、go.mod/go.sum 与运行时 go:embed 资源；已剔除 *_test.go、testdata、其它 cmd 工具与 Windows 专用桌面文件）。
本地对上游的改动:
  1. cmd/server/main.go：main() 拆为 main() + runGateway(cfgPath)；log.Fatalf 改走 gatewayFatal、signal.NotifyContext 改走 gatewaySignalContext（scripts/patch-main.py 自动应用）。
  2. cmd/server/gateway_entry.go：CLI 模式的 gatewayFatal / gatewaySignalContext 实现（!carchive）。
  3. cmd/server/ios_export.go：c-archive 入口，导出 WbStart/WbStop/WbStatus/WbFree（carchive）。
同步上游请运行 scripts/sync-gateway.sh [ref]（或在 GitHub Actions 手动运行 sync-gateway 工作流），脚本会自动保留 ios_export.go / gateway_entry.go 并重新应用补丁。
EOF
echo "==> 同步完成：$GW"

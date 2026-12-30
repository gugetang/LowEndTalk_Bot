#!/bin/sh
# LowEndTalk_Bot 一键安装脚本（作者：Alilang）
#
# 用法：
#   curl -fsSL https://raw.githubusercontent.com/gugetang/LowEndTalk_Bot/main/install.sh | sudo sh
#   sudo sh install.sh                 # 本地执行
#   LET_BOT_VERSION=v1.0.0 sudo -E sh install.sh   # 指定版本（默认最新 release）
#
# 做什么：检测架构 -> 从 GitHub Release 下载对应二进制并校验 checksums ->
#         建系统用户 lowendtalk 与目录 -> 写 .env 模板（已存在不覆盖）->
#         装 systemd 服务 lowendtalk-bot（engine+admin 同进程）并启用。
# 可覆盖变量：LET_BOT_REPO（默认 gugetang/LowEndTalk_Bot）、LET_BOT_VERSION、
#             INSTALL_BIN（默认 /usr/local/bin/lowendtalk_bot）、
#             CONF_DIR（默认 /etc/lowendtalk-bot）、DATA_ROOT（默认 /var/lib/lowendtalk-bot）
set -eu

REPO="${LET_BOT_REPO:-gugetang/LowEndTalk_Bot}"
VERSION="${LET_BOT_VERSION:-}"
INSTALL_BIN="${INSTALL_BIN:-/usr/local/bin/lowendtalk_bot}"
CONF_DIR="${CONF_DIR:-/etc/lowendtalk-bot}"
DATA_ROOT="${DATA_ROOT:-/var/lib/lowendtalk-bot}"
SERVICE_USER="lowendtalk"

log() { printf '%s\n' "$*"; }
die() { printf '错误: %s\n' "$*" >&2; exit 1; }

# ---------- 前置检查 ----------
[ "$(uname -s)" = "Linux" ] || die "只支持 Linux，当前系统 $(uname -s)"
if [ "$(id -u)" -ne 0 ]; then
  die "需要 root 权限，请用 sudo 运行：curl -fsSL .../install.sh | sudo sh"
fi
command -v curl >/dev/null 2>&1 || command -v wget >/dev/null 2>&1 \
  || die "需要 curl 或 wget，请先安装其一"
command -v tar >/dev/null 2>&1 || die "需要 tar"

download() { # download URL 输出文件
  if command -v curl >/dev/null 2>&1; then
    curl -fsSL --retry 3 -o "$2" "$1"
  else
    wget -q -O "$2" "$1"
  fi
}
fetch_stdout() { # fetch_stdout URL
  if command -v curl >/dev/null 2>&1; then
    curl -fsSL --retry 3 "$1"
  else
    wget -q -O - "$1"
  fi
}

# ---------- 架构检测 ----------
case "$(uname -m)" in
  x86_64|amd64)        ARCH="amd64" ;;
  aarch64|arm64)       ARCH="arm64" ;;
  armv7l|armv7|armhf)  ARCH="armv7" ;;
  armv6l|armv6)        die "暂不支持 armv6，请用源码构建（go build）" ;;
  *)                   die "不支持的架构 $(uname -m)，请用源码构建（go build）" ;;
esac
log "架构: linux/$ARCH"

# ---------- 版本 ----------
if [ -z "$VERSION" ]; then
  VERSION="$(fetch_stdout "https://api.github.com/repos/${REPO}/releases/latest" \
    | sed -n 's/.*"tag_name"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' | head -n 1)"
  [ -n "$VERSION" ] || die "查不到最新 release，请用 LET_BOT_VERSION=vX.Y.Z 指定版本"
fi
case "$VERSION" in v*) ;; *) VERSION="v$VERSION" ;; esac
VER_NUM="${VERSION#v}"
ASSET="lowendtalk_bot_${VER_NUM}_linux_${ARCH}.tar.gz"
BASE_URL="https://github.com/${REPO}/releases/download/${VERSION}"
log "版本: $VERSION（$ASSET）"

# ---------- 下载与校验 ----------
TMP_DIR="$(mktemp -d)"
trap 'rm -rf "$TMP_DIR"' EXIT INT TERM
download "${BASE_URL}/${ASSET}" "${TMP_DIR}/${ASSET}" \
  || die "下载失败: ${BASE_URL}/${ASSET}（该版本可能还没发布此架构包）"

if download "${BASE_URL}/checksums.txt" "${TMP_DIR}/checksums.txt" 2>/dev/null; then
  EXPECTED="$(awk -v f="$ASSET" '$2 == f || $2 == "*" f {print $1}' "${TMP_DIR}/checksums.txt" | head -n 1)"
  if [ -n "$EXPECTED" ]; then
    if command -v sha256sum >/dev/null 2>&1; then
      ACTUAL="$(sha256sum "${TMP_DIR}/${ASSET}" | awk '{print $1}')"
    elif command -v shasum >/dev/null 2>&1; then
      ACTUAL="$(shasum -a 256 "${TMP_DIR}/${ASSET}" | awk '{print $1}')"
    else
      ACTUAL=""
      log "警告: 无 sha256sum/shasum，跳过校验"
    fi
    if [ -n "$ACTUAL" ]; then
      [ "$ACTUAL" = "$EXPECTED" ] || die "校验失败：期望 $EXPECTED，实际 $ACTUAL"
      log "sha256 校验通过"
    fi
  else
    log "警告: checksums.txt 里没有 $ASSET，跳过校验"
  fi
else
  log "警告: 下载不到 checksums.txt，跳过校验"
fi

tar -xzf "${TMP_DIR}/${ASSET}" -C "$TMP_DIR"
[ -f "${TMP_DIR}/lowendtalk_bot" ] || die "压缩包里没有 lowendtalk_bot 二进制"

# ---------- 用户与目录 ----------
if ! id "$SERVICE_USER" >/dev/null 2>&1; then
  if command -v useradd >/dev/null 2>&1; then
    useradd --system --no-create-home --shell /usr/sbin/nologin "$SERVICE_USER" 2>/dev/null \
      || useradd -r -M -s /bin/false "$SERVICE_USER"
  elif command -v adduser >/dev/null 2>&1; then
    adduser -S -D -H "$SERVICE_USER"
  else
    die "找不到 useradd/adduser，无法创建用户 $SERVICE_USER"
  fi
  log "已创建系统用户 $SERVICE_USER"
fi
mkdir -p "$(dirname "$INSTALL_BIN")" "$CONF_DIR" "${DATA_ROOT}/data"
install -m 0755 "${TMP_DIR}/lowendtalk_bot" "$INSTALL_BIN"
chown -R "${SERVICE_USER}:${SERVICE_USER}" "$DATA_ROOT"
log "二进制已安装: $INSTALL_BIN（$("$INSTALL_BIN" version 2>/dev/null || echo 版本未知)）"

# ---------- .env 模板（不覆盖已有） ----------
if [ -f "${CONF_DIR}/.env" ]; then
  log "保留已有配置 ${CONF_DIR}/.env"
else
  # 优先用压缩包里的 .env.example，拿不到就写内置最小模板
  if [ -f "${TMP_DIR}/.env.example" ]; then
    cp "${TMP_DIR}/.env.example" "${CONF_DIR}/.env"
  else
    cat > "${CONF_DIR}/.env" <<'EOF'
# LowEndTalk_Bot 配置（完整说明见仓库 .env.example）
AI_BASE_URL=https://api.openai.com/v1
AI_API_KEY=
AI_MODEL=
TG_BOT_TOKEN=
TG_CHAT_ID=
ADMIN_USERNAME=admin
ADMIN_PASSWORD=
ADMIN_HOST=0.0.0.0
ADMIN_PORT=3344
EOF
  fi
  chmod 0600 "${CONF_DIR}/.env"
  chown "${SERVICE_USER}:${SERVICE_USER}" "${CONF_DIR}/.env" 2>/dev/null || true
  log "已生成配置模板 ${CONF_DIR}/.env（务必修改 ADMIN_PASSWORD、TG_*、AI_*）"
fi

# ---------- systemd ----------
if command -v systemctl >/dev/null 2>&1 && [ -d /run/systemd/system ]; then
  # 优先用压缩包里的 unit，拿不到就写内置版
  if [ -f "${TMP_DIR}/deploy/systemd/lowendtalk-bot.service" ]; then
    cp "${TMP_DIR}/deploy/systemd/lowendtalk-bot.service" /etc/systemd/system/lowendtalk-bot.service
  else
    cat > /etc/systemd/system/lowendtalk-bot.service <<EOF
[Unit]
Description=LowEndTalk_Bot (engine + admin)
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
User=${SERVICE_USER}
Group=${SERVICE_USER}
WorkingDirectory=${DATA_ROOT}
EnvironmentFile=${CONF_DIR}/.env
Environment=DATA_DIR=${DATA_ROOT}/data
ExecStart=${INSTALL_BIN} all
Restart=on-failure
RestartSec=5
NoNewPrivileges=true
PrivateTmp=true
ProtectSystem=full
ProtectHome=true
ReadWritePaths=${DATA_ROOT}

[Install]
WantedBy=multi-user.target
EOF
  fi
  systemctl daemon-reload
  systemctl enable lowendtalk-bot >/dev/null 2>&1 || true
  if systemctl restart lowendtalk-bot; then
    log "systemd 服务 lowendtalk-bot 已启动（engine + admin）"
  else
    log "警告: 服务启动失败，查日志：journalctl -u lowendtalk-bot -n 50"
  fi
else
  log "未检测到 systemd，跳过服务安装。手动运行："
  log "  DATA_DIR=${DATA_ROOT}/data ${INSTALL_BIN} all"
fi

log ""
log "完成。下一步："
log "  1. 编辑配置:  vi ${CONF_DIR}/.env"
log "  2. 重启服务:  systemctl restart lowendtalk-bot"
log "  3. 打开后台:  http://服务器IP:3344"
log "  4. 看日志:    journalctl -u lowendtalk-bot -f"

#!/bin/sh
# LowEndTalk_Bot 入口：root 启动先修数据目录权限，再降权到 appuser 运行。
# 宿主机 bind mount ./data 常为 root 所有，appuser 直接写会 permission denied。
set -e

DATA_DIR="${DATA_DIR:-/app/data}"

if [ "$(id -u)" = "0" ]; then
    mkdir -p "$DATA_DIR"
    chown -R 10001:10001 "$DATA_DIR"
    exec su-exec appuser /app/lowendtalk_bot "$@"
fi

exec /app/lowendtalk_bot "$@"

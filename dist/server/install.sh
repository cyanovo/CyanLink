#!/usr/bin/env bash
# CyanLink 服务端一键安装 / 升级脚本（Ubuntu / Debian）
# 用法：
#   CYANLINK_ADMIN_PASSWORD='你的密码' bash install.sh
# 重复执行是安全的：会保留已有的 /etc/cyanlink/config.json 与 /var/lib/cyanlink 数据。
set -euo pipefail

HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ADMIN_USER="${CYANLINK_ADMIN_USER:-cyan}"
ADMIN_PASSWORD="${CYANLINK_ADMIN_PASSWORD:-}"

echo "[1/6] 安装可执行文件 -> /usr/local/bin/cyanlink-server"
install -m 0755 "$HERE/cyanlink-server" /usr/local/bin/cyanlink-server

echo "[2/6] 创建运行用户与目录"
if ! id -u cyanlink >/dev/null 2>&1; then
  useradd --system --no-create-home --shell /usr/sbin/nologin cyanlink
fi
install -d -o cyanlink -g cyanlink -m 0700 /var/lib/cyanlink
install -d -m 0755 /etc/cyanlink
if [ ! -f /etc/cyanlink/config.json ]; then
  install -m 0644 "$HERE/config.json" /etc/cyanlink/config.json
  echo "      已写入 /etc/cyanlink/config.json"
else
  echo "      保留已有 /etc/cyanlink/config.json"
fi

echo "[3/6] 安装 systemd 服务"
install -m 0644 "$HERE/cyanlink.service" /etc/systemd/system/cyanlink.service
systemctl daemon-reload
systemctl enable cyanlink >/dev/null 2>&1 || true

echo "[4/6] 初始化管理员账号"
if [ -n "$ADMIN_PASSWORD" ]; then
  runuser -u cyanlink -- env CYANLINK_ADMIN_PASSWORD="$ADMIN_PASSWORD" \
    /usr/local/bin/cyanlink-server -init-admin -user "$ADMIN_USER" -role admin \
    -config /etc/cyanlink/config.json
else
  echo "      未提供 CYANLINK_ADMIN_PASSWORD，跳过（已有账号不受影响）"
fi

echo "[5/6] 启动服务"
systemctl restart cyanlink
sleep 1
systemctl --no-pager --lines=0 status cyanlink || true

echo "[6/6] 自检"
if command -v curl >/dev/null 2>&1; then
  curl -fsS -m 5 "http://127.0.0.1/api/info" && echo
else
  python3 - <<'PY'
import urllib.request
print(urllib.request.urlopen('http://127.0.0.1/api/info', timeout=5).read().decode())
PY
fi
ss -tlnp 2>/dev/null | grep -E ':(80|7000) ' || true
PID="$(systemctl show -p MainPID --value cyanlink)"
if [ -n "$PID" ] && [ "$PID" != "0" ]; then
  awk '/VmRSS/{printf "服务端常驻内存：%.1f MB\n", $2/1024}' "/proc/$PID/status" 2>/dev/null || true
fi
echo "完成。面板地址：http://$(hostname -I | awk '{print $1}')/"

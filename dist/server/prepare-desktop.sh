#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")"
exec 9>/run/lock/cyanlink-prepare.lock
flock -w 60 9
test "$(uname -sm)" = 'Linux x86_64' || { echo '需要 x86_64 Linux 服务器' >&2; exit 1; }
command -v systemctl >/dev/null && command -v python3 >/dev/null || { echo '需要 systemd 和 python3' >&2; exit 1; }
ip=$1
device_hash=$2
[[ "$device_hash" =~ ^[0-9a-f]{64}$ ]]
requested_port=${3:-0}
operation=${4:-install}
config=/etc/cyanlink/config.json
unit=/etc/systemd/system/cyanlink.service
binary=/usr/local/bin/cyanlink-server
[[ "$requested_port" =~ ^[0-9]{1,5}$ ]] && (( requested_port <= 65535 )) || { echo '无效的服务监听端口' >&2; exit 1; }
if [[ "$operation" == uninstall ]]; then
  python3 - "$config" "$device_hash" "$requested_port" <<'PYVERIFY'
import hashlib,json,pathlib,ssl,sys
cfg=json.loads(pathlib.Path(sys.argv[1]).read_text())
cert=(pathlib.Path(cfg.get("data_dir","/var/lib/cyanlink"))/"server.crt").read_text()
if hashlib.sha256(ssl.PEM_cert_to_DER_cert(cert)).hexdigest()!=sys.argv[2] or cfg.get("control_port",7000)!=int(sys.argv[3]):
    sys.exit("服务器证书或监听端口与所选记录不符，已取消卸载")
PYVERIFY
  if [[ -f "$unit" ]]; then
    grep -Fxq 'ExecStart=/usr/local/bin/cyanlink-server -config /etc/cyanlink/config.json' "$unit" || { echo '服务单元与 CyanLink 安装不符' >&2; exit 1; }
    systemctl disable --now cyanlink
    rm -f -- "$unit"
  fi
  systemctl daemon-reload
  if systemctl is-active --quiet cyanlink; then echo '服务仍在运行' >&2; exit 1; fi
  rm -f -- "$binary"
  echo 'uninstalled'
  exit 0
fi
[[ "$operation" == install ]]
id cyanlink >/dev/null 2>&1 || useradd --system --user-group --no-create-home --shell /usr/sbin/nologin cyanlink
install -d -m 0755 /etc/cyanlink
if [[ -f "$config" && -e "$unit" && "$requested_port" != 0 ]]; then
  existing=$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1])).get("control_port",7000))' "$config")
  [[ "$existing" == "$requested_port" ]] || { echo "此服务器的 CyanLink 已监听 $existing，请填写该端口。" >&2; exit 1; }
fi
if [[ ! -e "$config" || ! -e "$unit" ]]; then
  tmp=$(mktemp /etc/cyanlink/.config-XXXXXX)
  python3 - "$ip" "$requested_port" "$config" >"$tmp" <<'PY'
import json, os, socket, sys
cfg=json.load(open(sys.argv[3])) if os.path.isfile(sys.argv[3]) else dict(public_host=sys.argv[1],panel_port=17080,bind_panel="127.0.0.1",port_range=[9000,9999])
port=int(sys.argv[2]) or cfg.get("control_port",7000)
if port==cfg.get("panel_port",80): sys.exit("服务监听端口与面板端口冲突")
with socket.socket() as probe:
    probe.bind((cfg.get("bind_control","0.0.0.0"),port))
cfg["control_port"]=port
json.dump(cfg,sys.stdout)
PY
  chmod 0644 "$tmp"
  mv "$tmp" "$config"
fi
data=$(python3 -c 'import json,sys;print(json.load(open(sys.argv[1])).get("data_dir","/var/lib/cyanlink"))' "$config")
install -d -o cyanlink -g cyanlink -m 0700 "$data" "$data/paired-devices"
changed=0
if ! cmp -s cyanlink-server /usr/local/bin/cyanlink-server; then
  install -m 0755 cyanlink-server /usr/local/bin/.cyanlink-server.new
  mv -f /usr/local/bin/.cyanlink-server.new /usr/local/bin/cyanlink-server
  changed=1
fi
if ! cmp -s cyanlink.service /etc/systemd/system/cyanlink.service; then
  install -m 0644 cyanlink.service /etc/systemd/system/cyanlink.service
  systemctl daemon-reload
  changed=1
fi
systemctl enable cyanlink >/dev/null
if (( changed )); then systemctl restart cyanlink; else systemctl start cyanlink; fi
install -o cyanlink -g cyanlink -m 0600 /dev/null "$data/paired-devices/$device_hash"
python3 - "$config" "$data" <<'PY'
import hashlib,json,pathlib,ssl,sys,socket,time
cfg=json.load(open(sys.argv[1]))
port=cfg.get("control_port",7000)
addr=cfg.get("bind_control","0.0.0.0")
addr="127.0.0.1" if addr=="0.0.0.0" else addr
for attempt in range(30):
    try:
        with socket.create_connection((addr,port),1): break
    except OSError:
        if attempt==29: raise
        time.sleep(.25)
cert=ssl.PEM_cert_to_DER_cert((pathlib.Path(sys.argv[2])/"server.crt").read_text())
print(json.dumps(dict(pin=hashlib.sha256(cert).hexdigest(),control=port,panel=cfg.get("panel_port",80),ports=cfg.get("port_range",[9000,9999]))))
PY

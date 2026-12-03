package client

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"cyanlink/internal/auth"
	"cyanlink/internal/proto"
	"cyanlink/internal/tlsutil"
)

type setupRequest struct {
	Host        string
	User        string
	Password    string
	Port        int
	ControlPort int
}

type setupReply struct {
	Pin     string
	Control int
	Panel   int
	Ports   [2]int
}

// The password and archive travel inside the same authenticated SSH session.
// sudo reads only the password line. The installed daemon never receives it.
const remotePrepare = `set -eu
umask 077
d=$(mktemp -d)
trap 'rm -rf -- "$d"' EXIT
IFS= read -r elevation
tar -xzf - -C "$d"
if [ "$(id -u)" = 0 ]; then
  bash "$d/prepare-desktop.sh" "$@"
else
  printf '%s\n' "$elevation" | sudo -S -p '' -- bash "$d/prepare-desktop.sh" "$@"
fi`

func (c *Core) handlePrepare(w http.ResponseWriter, r *http.Request) {
	var in setupRequest
	if err := ldecode(r, &in); err != nil {
		lwErr(w, 400, "服务器资料格式错误")
		return
	}
	if err := in.validate(); err != nil {
		lwErr(w, 400, err.Error())
		return
	}
	if err := c.deploy(r.Context(), in); err != nil {
		lwErr(w, 502, err.Error())
		return
	}
	lwOK(w, c.state())
}

func (in *setupRequest) validate() error {
	ip := net.ParseIP(strings.TrimSpace(in.Host))
	if ip == nil || ip.To4() == nil || !regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_.-]{0,63}$`).MatchString(in.User) || in.Password == "" || strings.ContainsAny(in.Password, "\x00\r\n") || in.Port < 1 || in.Port > 65535 || in.ControlPort < 0 || in.ControlPort > 65535 {
		return fmt.Errorf("请检查 IPv4 地址、SSH 凭据和端口（1–65535）")
	}
	if in.Port == in.ControlPort {
		return fmt.Errorf("服务监听端口不能和 SSH 端口相同")
	}
	in.Host = ip.String()
	return nil
}

func (c *Core) deploy(parent context.Context, in setupRequest) error {
	if !c.prepareMu.TryLock() {
		return fmt.Errorf("服务器正在准备中")
	}
	defer c.prepareMu.Unlock()
	cfg := c.config()
	if cfg.LoggedIn() {
		return fmt.Errorf("此服务器已有连接")
	}
	ctx, cancel := context.WithTimeout(parent, 4*time.Minute)
	defer cancel()
	token := "device." + auth.HashToken("ssh-device\x00"+c.apiTok+"\x00"+in.Host+"\x00"+strconv.Itoa(in.Port)+"\x00"+in.User)
	reply, err := c.prepareSSH(ctx, in, token)
	if err != nil {
		return err
	}
	if in.ControlPort != 0 && in.ControlPort != reply.Control {
		return fmt.Errorf("服务端返回端口 %d，与选择的 %d 不符", reply.Control, in.ControlPort)
	}
	cfg.ServerHost, cfg.ControlPort, cfg.PanelPort, cfg.PortRange = in.Host, reply.Control, reply.Panel, reply.Ports
	cfg.SSHPort = in.Port
	cfg.Pin, cfg.Token, cfg.Username = reply.Pin, token, in.User
	if _, err := cfg.queryPort(0); err != nil {
		return fmt.Errorf("服务已安装，但控制端口 %d 无法使用。请检查云安全组和服务器防火墙后重试：%v", cfg.ControlPort, err)
	}
	c.mu.Lock()
	if err = cfg.Save(c.cfgPath); err == nil {
		c.cfg = cfg
		c.lastErr = ""
		c.login = LoginState{Status: "idle"}
	}
	c.mu.Unlock()
	if err != nil {
		return fmt.Errorf("保存设备配置失败：%w", err)
	}
	c.signalWake()
	return nil
}

func (c *Core) prepareSSH(ctx context.Context, in setupRequest, token string) (setupReply, error) {
	var reply setupReply
	out, err := c.runAdmin(ctx, in, in.Host, auth.HashToken(token), strconv.Itoa(in.ControlPort), "install")
	if err != nil {
		return reply, err
	}
	if err = json.Unmarshal(out, &reply); err != nil {
		return reply, fmt.Errorf("服务端没有返回安装结果")
	}
	pin, err := hex.DecodeString(reply.Pin)
	if err != nil || len(pin) != 32 || reply.Control < 1 || reply.Control > 65535 || reply.Panel < 1 || reply.Panel > 65535 || reply.Ports[0] < 1 || reply.Ports[1] > 65535 || reply.Ports[0] > reply.Ports[1] {
		return reply, fmt.Errorf("服务端返回的端口或证书指纹无效")
	}
	return reply, nil
}

func (c *Core) runAdmin(ctx context.Context, in setupRequest, args ...string) ([]byte, error) {
	self, err := os.Executable()
	if err != nil {
		return nil, err
	}
	bundle, err := os.Open(filepath.Join(filepath.Dir(self), "server.tar.gz"))
	if err != nil {
		return nil, fmt.Errorf("安装包缺少服务端组件，请重新安装")
	}
	defer bundle.Close()
	command := "bash -c '" + strings.ReplaceAll(remotePrepare, "'", "'\"'\"'") + "' prepare " + strings.Join(args, " ")
	knownHosts := filepath.ToSlash(filepath.Join(c.dataDir, "ssh_known_hosts"))
	cmd := exec.CommandContext(ctx, "ssh", "-F", "none", "-T", "-o", "StrictHostKeyChecking=accept-new", "-o", `UserKnownHostsFile="`+knownHosts+`"`,
		"-o", "PreferredAuthentications=password,keyboard-interactive", "-o", "NumberOfPasswordPrompts=1", "-o", "ConnectTimeout=12",
		"-p", strconv.Itoa(in.Port), "-l", in.User, in.Host, command)
	cmd.Env = append(os.Environ(), "SSH_ASKPASS="+self, "SSH_ASKPASS_REQUIRE=force", "DISPLAY=cyanlink", "CYANLINK_ASKPASS="+in.Password)
	cmd.Stdin = io.MultiReader(strings.NewReader(in.Password+"\n"), bundle)
	var out, diagnostic bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &diagnostic
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return nil, fmt.Errorf("准备超时，请检查服务器连接")
		}
		msg := strings.TrimSpace(strings.ReplaceAll(diagnostic.String(), in.Password, "***"))
		if msg == "" {
			msg = err.Error()
		}
		return nil, fmt.Errorf("SSH 操作失败：%s", msg)
	}
	return out.Bytes(), nil
}

func (cfg Config) queryPort(port int) (proto.Msg, error) {
	var empty proto.Msg
	t, err := tlsutil.Client(cfg.Pin)
	if err != nil {
		return empty, err
	}
	conn, err := tls.DialWithDialer(&net.Dialer{Timeout: 8 * time.Second}, "tcp", cfg.ServerControlAddr(), t)
	if err != nil {
		return empty, err
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(8 * time.Second))
	op := "port-check"
	if port == 0 {
		op = "port-auto"
	}
	if err := proto.NewFrameWriter(conn).WriteMsg(&proto.Msg{Type: op, Token: cfg.Token, RemotePort: port}); err != nil {
		return empty, err
	}
	m, err := proto.ReadMsg(conn)
	if err != nil {
		return empty, err
	}
	if m.Type != op {
		return empty, fmt.Errorf("服务器拒绝端口请求：%s", m.Message)
	}
	return *m, nil
}

package client

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"cyanlink/internal/auth"
	"cyanlink/internal/proto"
	"cyanlink/internal/tlsutil"
)

// 默认值；构建时可用 -ldflags -X 覆盖。
var (
	defaultHost        = "161.114.15.129"
	defaultPanelPort   = 80
	defaultControlPort = 7000
	defaultLocalPort   = 37901
	defaultRangeLo     = 9000
	defaultRangeHi     = 9999
)

// Options 启动参数。
type Options struct {
	DataDir     string // 数据目录（默认 %APPDATA%\CyanLink）
	Version     string
	APIAddr     string // 本地控制 API 监听地址
	Host        string // 覆盖服务器地址
	PanelPort   int
	ControlPort int
}

// LoginState 设备登录流程状态。
type LoginState struct {
	Status    string `json:"status"` // idle | waiting | approved | denied | expired | error
	UserCode  string `json:"user_code,omitempty"`
	VerifyURL string `json:"verify_url,omitempty"`
	Error     string `json:"error,omitempty"`
	ExpiresAt int64  `json:"expires_at,omitempty"`
}

// TunnelState 给启动器渲染的单条穿透状态。
type TunnelState struct {
	ID         string `json:"id"`
	LocalPort  int    `json:"local_port"`
	RemotePort int    `json:"remote_port"`
	Enabled    bool   `json:"enabled"`
	Status     string `json:"status"` // online | offline | disabled | error | pending
	Error      string `json:"error,omitempty"`
	PublicURL  string `json:"public_url"`
	Conns      int64  `json:"conns"`
	BytesIn    int64  `json:"bytes_in"`
	BytesOut   int64  `json:"bytes_out"`
}

// State 本地 API /state 的返回。
type State struct {
	SSHPort       int           `json:"ssh_port"`
	ControlPort   int           `json:"control_port"`
	PanelPort     int           `json:"panel_port"`
	LoggedIn      bool          `json:"logged_in"`
	Username      string        `json:"username"`
	Server        string        `json:"server"`
	Panel         string        `json:"panel"`
	Connected     bool          `json:"connected"`
	Version       string        `json:"version"`
	ServerVersion string        `json:"server_version"`
	Tunnels       []TunnelState `json:"tunnels"`
	Login         LoginState    `json:"login"`
	LastError     string        `json:"last_error"`
	Logs          []string      `json:"logs"`
	AutoStart     bool          `json:"auto_start"`
	LocalPort     int           `json:"local_port"`
	PortRange     [2]int        `json:"port_range"`
}

type controlConn struct {
	conn   net.Conn
	fw     *proto.FrameWriter
	closed chan struct{}
	once   sync.Once
	mu     sync.Mutex
}

func (cc *controlConn) send(m *proto.Msg) error {
	cc.mu.Lock()
	defer cc.mu.Unlock()
	_ = cc.conn.SetWriteDeadline(time.Now().Add(15 * time.Second))
	return cc.fw.WriteMsg(m)
}

func (cc *controlConn) close() {
	cc.once.Do(func() {
		close(cc.closed)
		_ = cc.conn.Close()
	})
}

// Core 客户端核心。
type Core struct {
	prepareMu sync.Mutex
	mu        sync.Mutex
	cfg       Config
	cfgPath   string
	dataDir   string
	apiTok    string
	version   string
	apiAddr   string

	conn      *controlConn
	connected bool
	active    map[int]bool
	regErr    map[int]string
	stats     map[int]proto.TunnelStat

	login         LoginState
	lastErr       string
	serverVersion string

	logs     *ringLog
	stopCh   chan struct{}
	stopOnce sync.Once
	wake     chan struct{}

	httpc  *http.Client
	apiSrv *http.Server
}

// New 初始化核心（不启动网络）。
func New(opts Options) (*Core, error) {
	dataDir := opts.DataDir
	if dataDir == "" {
		ucd, err := os.UserConfigDir()
		if err != nil {
			return nil, fmt.Errorf("找不到用户配置目录: %w", err)
		}
		dataDir = filepath.Join(ucd, "CyanLink")
	}
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return nil, err
	}
	cfgPath := filepath.Join(dataDir, "config.json")
	cfg, err := LoadConfig(cfgPath)
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	if opts.Host != "" {
		cfg.ServerHost = opts.Host
	}
	if opts.PanelPort > 0 {
		cfg.PanelPort = opts.PanelPort
	}
	if opts.ControlPort > 0 {
		cfg.ControlPort = opts.ControlPort
	}
	cfg.normalize()
	if _, err := os.Stat(cfgPath); os.IsNotExist(err) {
		_ = cfg.Save(cfgPath)
	}

	apiTok, err := loadOrCreateToken(filepath.Join(dataDir, "local_token"))
	if err != nil {
		return nil, err
	}
	logs, err := newRingLog(filepath.Join(dataDir, "logs"))
	if err != nil {
		return nil, err
	}
	apiAddr := opts.APIAddr
	if apiAddr == "" {
		apiAddr = fmt.Sprintf("127.0.0.1:%d", cfg.LocalPort)
	}
	c := &Core{
		cfg:     cfg,
		cfgPath: cfgPath,
		dataDir: dataDir,
		apiTok:  apiTok,
		version: opts.Version,
		apiAddr: apiAddr,
		active:  map[int]bool{},
		regErr:  map[int]string{},
		stats:   map[int]proto.TunnelStat{},
		logs:    logs,
		stopCh:  make(chan struct{}),
		wake:    make(chan struct{}, 1),
		httpc:   &http.Client{Timeout: 15 * time.Second},
		login:   LoginState{Status: "idle"},
	}
	return c, nil
}

// APIToken 本地 API 的访问令牌（启动器从 local_token 文件读同一个值）。
func (c *Core) APIToken() string { return c.apiTok }

// Run 启动本地 API 与控制连接循环，阻塞到 Shutdown。
func (c *Core) Run() error {
	ln, err := net.Listen("tcp", c.apiAddr)
	if err != nil {
		return fmt.Errorf("本地控制端口 %s 被占用: %w", c.apiAddr, err)
	}
	fleet, err := loadFleet(c)
	if err != nil {
		ln.Close()
		return err
	}
	defer fleet.close()
	c.apiSrv = &http.Server{Handler: fleet.routes(), ReadHeaderTimeout: 5 * time.Second}
	go func() {
		if err := c.apiSrv.Serve(ln); err != nil && err != http.ErrServerClosed {
			c.logf("本地 API 退出: %v", err)
		}
	}()
	c.logf("CyanLink 核心已启动 (本地 API %s)", c.apiAddr)
	go c.connectLoop()
	<-c.stopCh
	return nil
}

// Shutdown 停止核心。
func (c *Core) Shutdown() {
	c.stopOnce.Do(func() {
		close(c.stopCh)
		c.mu.Lock()
		cc := c.conn
		c.conn = nil
		c.connected = false
		c.mu.Unlock()
		if cc != nil {
			cc.close()
		}
		if c.apiSrv != nil {
			_ = c.apiSrv.Close()
		}
		c.logf("CyanLink 核心已停止")
		c.logs.mu.Lock()
		if c.logs.f != nil {
			c.logs.f.Close()
			c.logs.f = nil
		}
		c.logs.mu.Unlock()
	})
}

func (c *Core) config() Config {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cfg
}

func (c *Core) setConnected(v bool) {
	c.mu.Lock()
	c.connected = v
	c.mu.Unlock()
}

func (c *Core) setLastErr(s string) {
	c.mu.Lock()
	c.lastErr = s
	c.mu.Unlock()
}

func (c *Core) setConn(cc *controlConn) {
	c.mu.Lock()
	c.conn = cc
	c.mu.Unlock()
}

func (c *Core) clearConn(cc *controlConn) {
	c.mu.Lock()
	if c.conn == cc {
		c.conn = nil
	}
	c.connected = false
	c.active = map[int]bool{}
	c.regErr = map[int]string{}
	c.stats = map[int]proto.TunnelStat{}
	c.mu.Unlock()
}

func (c *Core) signalWake() {
	select {
	case c.wake <- struct{}{}:
	default:
	}
}

// ---------- 连接循环 ----------

func (c *Core) connectLoop() {
	backoff := 2 * time.Second
	for {
		select {
		case <-c.stopCh:
			return
		default:
		}
		cfg := c.config()
		if cfg.Token == "" || cfg.Pin == "" {
			c.setConnected(false)
			if !c.sleep(3 * time.Second) {
				return
			}
			continue
		}
		wasConnected := false
		start := time.Now()
		err := c.sessionOnce(cfg)
		if time.Since(start) > 5*time.Second {
			wasConnected = true
		}
		c.setConnected(false)
		if err != nil {
			c.setLastErr(err.Error())
			c.logf("服务器 %s 连接中断或失败: %v", cfg.ServerControlAddr(), err)
		}
		if wasConnected {
			backoff = 2 * time.Second
		}
		select {
		case <-c.stopCh:
			return
		case <-c.wake:
			backoff = 2 * time.Second
		case <-time.After(backoff):
			c.logf("正在重连 %s（等待 %v）", cfg.ServerControlAddr(), backoff)
		}
		if backoff < 30*time.Second {
			backoff *= 2
			if backoff > 30*time.Second {
				backoff = 30 * time.Second
			}
		}
	}
}

func (c *Core) sleep(d time.Duration) bool {
	select {
	case <-c.stopCh:
		return false
	case <-time.After(d):
		return true
	}
}

func (c *Core) sessionOnce(cfg Config) error {
	tlsCfg, err := tlsutil.Client(cfg.Pin)
	if err != nil {
		return err
	}
	dialer := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 15 * time.Second}
	conn, err := tls.DialWithDialer(dialer, "tcp", cfg.ServerControlAddr(), tlsCfg)
	if err != nil {
		return fmt.Errorf("连不上服务器 %s（%v）", cfg.ServerControlAddr(), err)
	}
	cc := &controlConn{conn: conn, fw: proto.NewFrameWriter(conn), closed: make(chan struct{})}
	c.setConn(cc)
	defer func() {
		cc.close()
		c.clearConn(cc)
	}()

	hostname, _ := os.Hostname()
	if err := cc.send(&proto.Msg{
		Type:    proto.TypeHello,
		Version: proto.Version,
		Token:   cfg.Token,
		Client:  &proto.ClientInfo{Name: hostname, OS: runtime.GOOS},
	}); err != nil {
		return err
	}
	_ = conn.SetReadDeadline(time.Now().Add(15 * time.Second))
	m, err := proto.ReadMsg(conn)
	if err != nil {
		return fmt.Errorf("服务器无响应: %w", err)
	}
	switch m.Type {
	case proto.TypeError:
		c.setLastErr(m.Message)
		return errors.New(m.Message)
	case proto.TypeWelcome:
		c.mu.Lock()
		c.lastErr = ""
		c.serverVersion = m.Message
		c.mu.Unlock()
	default:
		return fmt.Errorf("协议异常: %s", m.Type)
	}

	c.setConnected(true)
	c.logf("已连接服务器 %s（账号 %s）", cfg.ServerHost, cfg.Username)
	c.registerNow()

	for {
		_ = conn.SetReadDeadline(time.Now().Add(90 * time.Second))
		msg, err := proto.ReadMsg(conn)
		if err != nil {
			return err
		}
		switch msg.Type {
		case proto.TypeRegistered:
			c.applyRegistered(msg.Results)
		case proto.TypeOpen:
			go c.handleOpen(msg.Stream, msg.RemotePort)
		case proto.TypeUnregister:
			c.applyUnregister(msg.RemotePort)
		case proto.TypeStats:
			c.applyStats(msg.Stats)
		case proto.TypePing:
			_ = cc.send(&proto.Msg{Type: proto.TypePong, Ts: msg.Ts})
		case proto.TypePong:
		case proto.TypeError:
			return errors.New(msg.Message)
		}
	}
}

func (c *Core) registerNow() {
	c.mu.Lock()
	cc := c.conn
	c.mu.Unlock()
	if cc == nil {
		return
	}
	cfg := c.config()
	specs := make([]proto.TunnelSpec, 0, len(cfg.Tunnels))
	for _, t := range cfg.Tunnels {
		if t.Enabled {
			specs = append(specs, proto.TunnelSpec{PublicAddress: t.PublicAddress, LocalPort: t.LocalPort, RemotePort: t.RemotePort})
		}
	}
	c.mu.Lock()
	c.regErr = map[int]string{}
	c.active = map[int]bool{}
	c.mu.Unlock()
	if err := cc.send(&proto.Msg{Type: proto.TypeRegister, Tunnels: specs}); err != nil {
		c.logf("发送穿透注册失败: %v", err)
	}
}

func (c *Core) applyRegistered(results []proto.TunnelResult) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.active = map[int]bool{}
	c.regErr = map[int]string{}
	for _, r := range results {
		if r.OK {
			c.active[r.RemotePort] = true
			c.logf("穿透已就绪: 公网 :%d → 本地 :%d", r.RemotePort, r.LocalPort)
		} else {
			c.regErr[r.RemotePort] = r.Error
			c.logf("穿透失败: 公网 :%d → 本地 :%d（%s）", r.RemotePort, r.LocalPort, r.Error)
		}
	}
}

func (c *Core) applyUnregister(port int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.active, port)
	c.regErr[port] = "服务器已断开该端口，可在启动器里关闭后重新启用"
	c.logf("服务器断开了公网端口 :%d", port)
}

func (c *Core) applyStats(stats []proto.TunnelStat) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.stats = map[int]proto.TunnelStat{}
	for _, s := range stats {
		c.stats[s.RemotePort] = s
	}
}

// ---------- 处理公网连接 ----------

func (c *Core) handleOpen(stream string, remotePort int) {
	cfg := c.config()
	t := cfg.FindTunnel(remotePort)
	if t == nil || !t.Enabled {
		c.failData(cfg, stream, "未配置该端口")
		return
	}
	local, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", t.LocalPort), 5*time.Second)
	if err != nil {
		c.logf("本机 :%d 连接失败（服务没启动？）: %v", t.LocalPort, err)
		c.failData(cfg, stream, err.Error())
		return
	}
	dc, err := c.dialData(cfg, stream)
	if err != nil {
		_ = local.Close()
		c.logf("建立数据通道失败: %v", err)
		return
	}
	if t.HTTPS && (t.CertFile != "" || t.KeyFile != "") {
		pair, err := tls.LoadX509KeyPair(t.CertFile, t.KeyFile)
		if err == nil {
			visitor := tls.Server(dc, &tls.Config{Certificates: []tls.Certificate{pair}, MinVersion: tls.VersionTLS12})
			_ = visitor.SetDeadline(time.Now().Add(10 * time.Second))
			err = visitor.Handshake()
			if err == nil {
				_ = visitor.SetDeadline(time.Time{})
				proxyConns(local, visitor)
				return
			}
		}
		c.logf("HTTPS :%d 握手失败: %v", remotePort, err)
		local.Close()
		dc.Close()
		return
	}
	proxyConns(local, dc)
}

func (c *Core) failData(cfg Config, stream, reason string) {
	dc, err := c.dialData(cfg, stream)
	if err != nil {
		return
	}
	_ = dc.Close()
}

func (c *Core) dialData(cfg Config, stream string) (net.Conn, error) {
	tlsCfg, err := tlsutil.Client(cfg.Pin)
	if err != nil {
		return nil, err
	}
	dialer := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 15 * time.Second}
	conn, err := tls.DialWithDialer(dialer, "tcp", cfg.ServerControlAddr(), tlsCfg)
	if err != nil {
		return nil, err
	}
	fw := proto.NewFrameWriter(conn)
	if err := fw.WriteMsg(&proto.Msg{Type: proto.TypeData, Stream: stream, Token: cfg.Token}); err != nil {
		_ = conn.Close()
		return nil, err
	}
	_ = conn.SetDeadline(time.Time{})
	return conn, nil
}

func closeWrite(c net.Conn) {
	if cw, ok := c.(interface{ CloseWrite() error }); ok {
		_ = cw.CloseWrite()
	}
}

func proxyConns(a, b net.Conn) {
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		_, _ = io.Copy(a, b)
		closeWrite(a)
	}()
	go func() {
		defer wg.Done()
		_, _ = io.Copy(b, a)
		closeWrite(b)
	}()
	wg.Wait()
	_ = a.Close()
	_ = b.Close()
}

// ---------- 登录流程 ----------

func (c *Core) startLogin() (LoginState, error) {
	cfg := c.config()
	hostname, _ := os.Hostname()
	data, err := c.postServer(cfg, "/api/device/start", map[string]any{
		"client_name": hostname,
		"os":          runtime.GOOS,
	}, "")
	if err != nil {
		return LoginState{}, err
	}
	dc := strVal(data["device_code"])
	uc := strVal(data["user_code"])
	url := strVal(data["verify_url"])
	exp := intVal(data["expires_in"])
	if dc == "" || uc == "" || url == "" {
		return LoginState{}, errors.New("服务器返回的登录信息不完整")
	}
	st := LoginState{
		Status:    "waiting",
		UserCode:  uc,
		VerifyURL: url,
		ExpiresAt: time.Now().Add(time.Duration(exp) * time.Second).Unix(),
	}
	c.mu.Lock()
	c.login = st
	c.mu.Unlock()
	c.logf("等待浏览器确认登录")
	go c.pollDevice(cfg, dc, time.Duration(exp)*time.Second)
	return st, nil
}

func (c *Core) pollDevice(cfg Config, deviceCode string, ttl time.Duration) {
	deadline := time.Now().Add(ttl)
	for time.Now().Before(deadline) {
		if !c.sleep(2 * time.Second) {
			return
		}
		data, err := c.postServer(cfg, "/api/device/poll", map[string]any{"device_code": deviceCode}, "")
		if err != nil {
			continue
		}
		switch strVal(data["status"]) {
		case "pending":
			continue
		case "approved":
			c.mu.Lock()
			c.cfg.Token = strVal(data["token"])
			c.cfg.Pin = strVal(data["pin"])
			c.cfg.Username = strVal(data["username"])
			if h := strVal(data["host"]); h != "" {
				c.cfg.ServerHost = h
			}
			if v := intVal(data["control_port"]); v > 0 {
				c.cfg.ControlPort = v
			}
			if v := intVal(data["panel_port"]); v > 0 {
				c.cfg.PanelPort = v
			}
			if arr, ok := data["port_range"].([]any); ok && len(arr) == 2 {
				c.cfg.PortRange = [2]int{intVal(arr[0]), intVal(arr[1])}
			}
			saved := c.cfg
			c.login = LoginState{Status: "approved"}
			c.lastErr = ""
			c.mu.Unlock()
			if err := saved.Save(c.cfgPath); err != nil {
				c.logf("保存登录信息失败: %v", err)
			}
			c.logf("登录成功：%s", saved.Username)
			c.signalWake()
			return
		case "denied":
			c.mu.Lock()
			c.login = LoginState{Status: "denied", Error: "已在浏览器中拒绝登录"}
			c.mu.Unlock()
			return
		case "expired":
			c.mu.Lock()
			c.login = LoginState{Status: "expired", Error: "授权码已过期，请重新点击登录"}
			c.mu.Unlock()
			return
		}
	}
	c.mu.Lock()
	if c.login.Status == "waiting" {
		c.login = LoginState{Status: "expired", Error: "授权码已过期，请重新点击登录"}
	}
	c.mu.Unlock()
}

func (c *Core) logout() {
	c.mu.Lock()
	c.cfg.Token = ""
	c.cfg.Pin = ""
	c.cfg.Username = ""
	saved := c.cfg
	cc := c.conn
	c.conn = nil
	c.connected = false
	c.active = map[int]bool{}
	c.regErr = map[int]string{}
	c.stats = map[int]proto.TunnelStat{}
	c.login = LoginState{Status: "idle"}
	c.lastErr = ""
	c.mu.Unlock()
	if cc != nil {
		cc.close()
	}
	_ = saved.Save(c.cfgPath)
	c.logf("已退出登录")
	c.signalWake()
}

// ---------- 穿透配置管理 ----------

var errNotLoggedIn = errors.New("请先在启动器里登录")

func (c *Core) addTunnel(localPort, remotePort int, options TunnelTLS) error {
	if !options.Valid() {
		return errors.New("公网域名格式无效，请只填写域名或 IP")
	}
	if options.CertFile != "" || options.KeyFile != "" {
		if !options.HTTPS || !filepath.IsAbs(options.CertFile) || !filepath.IsAbs(options.KeyFile) {
			return errors.New("请选择本机 HTTPS 证书与私钥文件")
		}
		pair, err := tls.LoadX509KeyPair(options.CertFile, options.KeyFile)
		if err != nil {
			return fmt.Errorf("无法读取匹配的 PEM 证书和私钥: %w", err)
		}
		host := options.Host
		if host == "" {
			host = c.config().ServerHost
		}
		leaf, err := x509.ParseCertificate(pair.Certificate[0])
		if err != nil {
			return err
		}
		if err = leaf.VerifyHostname(host); err != nil {
			return fmt.Errorf("证书与公网名称不匹配: %w", err)
		}
	}
	if err := auth.CheckPort(localPort); err != nil {
		return fmt.Errorf("本地端口不合法")
	}
	if err := auth.CheckPort(remotePort); err != nil {
		return fmt.Errorf("公网端口不合法")
	}
	c.mu.Lock()
	cfg := c.cfg
	if !cfg.LoggedIn() {
		c.mu.Unlock()
		return errNotLoggedIn
	}
	for _, t := range cfg.Tunnels {
		if t.RemotePort == remotePort {
			c.mu.Unlock()
			return fmt.Errorf("公网端口 %d 已经有一条穿透了", remotePort)
		}
	}
	cfg.Tunnels = append(cfg.Tunnels, Tunnel{
		TunnelTLS:  options,
		ID:         auth.RandHex(8),
		LocalPort:  localPort,
		RemotePort: remotePort,
		Enabled:    true,
		Created:    time.Now().Unix(),
	})
	c.cfg = cfg
	c.mu.Unlock()
	if err := cfg.Save(c.cfgPath); err != nil {
		return err
	}
	c.logf("线路 %s 创建 本地 :%d → 公网 :%d", cfg.Tunnels[len(cfg.Tunnels)-1].ID, localPort, remotePort)
	c.registerNow()
	return nil
}

func (c *Core) updateTunnel(id string, localPort, remotePort int, enabled *bool) error {
	c.mu.Lock()
	cfg := c.cfg
	t := cfg.FindTunnelByID(id)
	if t == nil {
		c.mu.Unlock()
		return fmt.Errorf("穿透不存在")
	}
	if localPort > 0 {
		if err := auth.CheckPort(localPort); err != nil {
			c.mu.Unlock()
			return fmt.Errorf("本地端口不合法")
		}
		t.LocalPort = localPort
	}
	if remotePort > 0 && remotePort != t.RemotePort {
		if err := auth.CheckPort(remotePort); err != nil {
			c.mu.Unlock()
			return fmt.Errorf("公网端口不合法")
		}
		for _, x := range cfg.Tunnels {
			if x.ID != id && x.RemotePort == remotePort {
				c.mu.Unlock()
				return fmt.Errorf("公网端口 %d 已经有一条穿透了", remotePort)
			}
		}
		t.RemotePort = remotePort
	}
	if enabled != nil {
		t.Enabled = *enabled
	}
	c.cfg = cfg
	c.mu.Unlock()
	if err := cfg.Save(c.cfgPath); err != nil {
		return err
	}
	c.logf("线路 %s 更新 本地 :%d → 公网 :%d 启用=%t", id, t.LocalPort, t.RemotePort, t.Enabled)
	c.registerNow()
	return nil
}

func (c *Core) deleteTunnel(id string) error {
	c.mu.Lock()
	cfg := c.cfg
	found := false
	out := cfg.Tunnels[:0]
	for _, t := range cfg.Tunnels {
		if t.ID == id {
			found = true
			continue
		}
		out = append(out, t)
	}
	if !found {
		c.mu.Unlock()
		return fmt.Errorf("穿透不存在")
	}
	cfg.Tunnels = out
	c.cfg = cfg
	c.mu.Unlock()
	if err := cfg.Save(c.cfgPath); err != nil {
		return err
	}
	c.logf("线路 %s 已删除", id)
	c.registerNow()
	return nil
}

// LoggedIn 是否已有账号令牌。
func (c *Config) LoggedIn() bool { return c.Token != "" }

// ---------- 端口工具 ----------

func (c *Core) checkRemotePort(port int) (bool, string, error) {
	cfg := c.config()
	if cfg.Token == "" {
		return false, "", errNotLoggedIn
	}
	if strings.HasPrefix(cfg.Token, "device.") {
		m, err := cfg.queryPort(port)
		return m.Message == "", m.Message, err
	}
	data, err := c.postServerAuth(cfg, "/api/ports/check", map[string]any{"port": port})
	if err != nil {
		return false, "", err
	}
	avail, _ := data["available"].(bool)
	return avail, strVal(data["reason"]), nil
}

func (c *Core) autoRemotePort() (int, error) {
	cfg := c.config()
	if cfg.Token == "" {
		return 0, errNotLoggedIn
	}
	if strings.HasPrefix(cfg.Token, "device.") {
		m, err := cfg.queryPort(0)
		if err == nil && m.Message != "" {
			err = errors.New(m.Message)
		}
		return m.RemotePort, err
	}
	data, err := c.postServerAuth(cfg, "/api/ports/auto", map[string]any{})
	if err != nil {
		return 0, err
	}
	port := intVal(data["port"])
	if port <= 0 {
		return 0, errors.New("服务器没有返回可用端口")
	}
	return port, nil
}

func (c *Core) checkLocalPort(port int) (bool, string) {
	if err := auth.CheckPort(port); err != nil {
		return false, "端口号不合法"
	}
	conn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), 1500*time.Millisecond)
	if err != nil {
		return false, "本机这个端口上没有检测到服务（如果你还没启动它，属正常）"
	}
	_ = conn.Close()
	return true, "本机端口正常监听"
}

// ---------- 服务器 HTTP 调用 ----------

func (c *Core) postServer(cfg Config, path string, body any, token string) (map[string]any, error) {
	return c.doJSON("POST", cfg.ServerHTTPBase()+path, body, token)
}

func (c *Core) postServerAuth(cfg Config, path string, body any) (map[string]any, error) {
	return c.doJSON("POST", cfg.ServerHTTPBase()+path, body, cfg.Token)
}

func (c *Core) doJSON(method, url string, body any, token string) (map[string]any, error) {
	var rdr io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		rdr = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, url, rdr)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Requested-With", "CyanLink")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := c.httpc.Do(req)
	if err != nil {
		return nil, fmt.Errorf("无法连接服务器: %w", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var env struct {
		OK    bool           `json:"ok"`
		Error string         `json:"error"`
		Data  map[string]any `json:"data"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, fmt.Errorf("服务器返回格式异常（HTTP %d）", resp.StatusCode)
	}
	if !env.OK {
		msg := env.Error
		if msg == "" {
			msg = fmt.Sprintf("服务器返回 HTTP %d", resp.StatusCode)
		}
		return nil, errors.New(msg)
	}
	return env.Data, nil
}

// ---------- 状态与日志 ----------

func (c *Core) state() State {
	c.mu.Lock()
	cfg := c.cfg
	connected := c.connected
	active := make(map[int]bool, len(c.active))
	for k, v := range c.active {
		active[k] = v
	}
	regErr := make(map[int]string, len(c.regErr))
	for k, v := range c.regErr {
		regErr[k] = v
	}
	stats := make(map[int]proto.TunnelStat, len(c.stats))
	for k, v := range c.stats {
		stats[k] = v
	}
	login := c.login
	lastErr := c.lastErr
	serverVersion := c.serverVersion
	c.mu.Unlock()

	tunnels := make([]TunnelState, 0, len(cfg.Tunnels))
	for _, t := range cfg.Tunnels {
		ts := TunnelState{
			ID:         t.ID,
			LocalPort:  t.LocalPort,
			RemotePort: t.RemotePort,
			Enabled:    t.Enabled,
			PublicURL:  t.URL(cfg.ServerHost, t.RemotePort),
		}
		switch {
		case !t.Enabled:
			ts.Status = "disabled"
		case !connected:
			ts.Status = "offline"
		case regErr[t.RemotePort] != "":
			ts.Status = "error"
			ts.Error = regErr[t.RemotePort]
		case active[t.RemotePort]:
			ts.Status = "online"
		default:
			ts.Status = "pending"
		}
		if s, ok := stats[t.RemotePort]; ok {
			ts.Conns = s.Conns
			ts.BytesIn = s.BytesIn
			ts.BytesOut = s.BytesOut
		}
		tunnels = append(tunnels, ts)
	}
	sort.Slice(tunnels, func(i, j int) bool { return tunnels[i].RemotePort < tunnels[j].RemotePort })

	return State{SSHPort: cfg.SSHPort, ControlPort: cfg.ControlPort, PanelPort: cfg.PanelPort,
		LoggedIn:      cfg.Token != "",
		Username:      cfg.Username,
		Server:        cfg.ServerHost,
		Panel:         cfg.ServerHTTPBase(),
		Connected:     connected,
		Version:       c.version,
		ServerVersion: serverVersion,
		Tunnels:       tunnels,
		Login:         login,
		LastError:     lastErr,
		Logs:          c.logs.tail(80),
		AutoStart:     cfg.AutoStart,
		LocalPort:     cfg.LocalPort,
		PortRange:     cfg.PortRange,
	}
}

func (c *Core) setAutoStart(v bool) error {
	c.mu.Lock()
	c.cfg.AutoStart = v
	cfg := c.cfg
	c.mu.Unlock()
	return cfg.Save(c.cfgPath)
}

func (c *Core) logf(format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	c.logs.printf(time.Now().Format("2006-01-02 15:04:05 -07:00") + " " + msg)
}

// ---------- 工具函数 ----------

func loadOrCreateToken(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err == nil {
		s := strings.TrimSpace(string(data))
		if len(s) >= 16 {
			return s, nil
		}
	}
	tok := auth.RandHex(32)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return "", err
	}
	if err := os.WriteFile(path, []byte(tok), 0o600); err != nil {
		return "", err
	}
	return tok, nil
}

func strVal(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}

func intVal(v any) int {
	switch n := v.(type) {
	case float64:
		return int(n)
	case int:
		return n
	case json.Number:
		i, _ := n.Int64()
		return int(i)
	}
	return 0
}

// ---------- 日志环 ----------

type ringLog struct {
	size  int64
	mu    sync.Mutex
	lines []string
	max   int
	f     *os.File
	path  string
}

func newRingLog(dir string) (*ringLog, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	path := filepath.Join(dir, "core.log")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, err
	}
	r := &ringLog{max: 300, f: f, path: path}
	if st, err := f.Stat(); err == nil {
		r.size = st.Size()
	}
	return r, nil
}

func (r *ringLog) printf(line string) {
	r.mu.Lock()
	r.lines = append(r.lines, line)
	if len(r.lines) > r.max {
		r.lines = r.lines[len(r.lines)-r.max:]
	}
	if r.f != nil {
		if r.size >= 1<<20 {
			r.f.Close()
			rotateErr := os.Rename(r.path, r.path+".1")
			r.f, _ = os.OpenFile(r.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
			if rotateErr == nil {
				r.size = 0
			}
		}
		if r.f != nil {
			n, _ := r.f.WriteString(strings.NewReplacer("\r", " ", "\n", " ").Replace(line) + "\n")
			r.size += int64(n)
		}
	}
	r.mu.Unlock()
}

func (r *ringLog) tail(n int) []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	if n > len(r.lines) {
		n = len(r.lines)
	}
	out := make([]string, n)
	copy(out, r.lines[len(r.lines)-n:])
	return out
}

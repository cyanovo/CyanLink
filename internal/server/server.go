package server

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"cyanlink/internal/auth"
	"cyanlink/internal/proto"
	"cyanlink/internal/tlsutil"
)

// CookieName 浏览器登录态 cookie 名。
const CookieName = "cl_session"

// pendingStream 公网连接等待对应数据连接接入的中间态。
type pendingStream struct {
	tunnel *Tunnel
	ch     chan net.Conn
	done   chan struct{}
	once   sync.Once
}

func (p *pendingStream) finish() { p.once.Do(func() { close(p.done) }) }

type challenge struct {
	username string
	expires  time.Time
}

type loginAttempt struct {
	failures     int
	blockedUntil time.Time
	last         time.Time
}

type rateBucket struct {
	count  int
	window time.Time
}

// Server CyanLink 服务端。
type Server struct {
	Cfg     Config
	Version string
	Log     *log.Logger

	users   *UserStore
	tokens  *TokenStore
	devices *deviceStore

	tlsCert  tls.Certificate
	Pin      string
	tlsConf  *tls.Config
	cookieKey []byte

	tunnels *TunnelManager

	sessMu   sync.Mutex
	sessions map[string]*ClientSession

	pendMu  sync.Mutex
	pending map[string]*pendingStream

	chMu       sync.Mutex
	challenges map[string]*challenge

	attMu    sync.Mutex
	attempts map[string]*loginAttempt

	rateMu sync.Mutex
	rates  map[string]*rateBucket

	started  time.Time
	httpSrv  *http.Server
	ctrlLn   net.Listener
	stopCh   chan struct{}
	stopOnce sync.Once
}

// New 初始化服务端（加载配置、证书、用户与令牌）。
func New(cfg Config, version string, logger *log.Logger) (*Server, error) {
	cfg = cfg.Normalize()
	if err := os.MkdirAll(cfg.DataDir, 0o700); err != nil {
		return nil, fmt.Errorf("创建数据目录失败: %w", err)
	}
	if logger == nil {
		logger = log.New(os.Stdout, "", log.LstdFlags)
	}
	cert, pin, err := tlsutil.LoadOrCreate(
		filepath.Join(cfg.DataDir, "server.crt"),
		filepath.Join(cfg.DataDir, "server.key"),
	)
	if err != nil {
		return nil, fmt.Errorf("加载/生成 TLS 证书失败: %w", err)
	}
	cookieKey, err := loadOrCreateKey(filepath.Join(cfg.DataDir, "cookie.key"))
	if err != nil {
		return nil, fmt.Errorf("加载 cookie 密钥失败: %w", err)
	}
	users, err := NewUserStore(filepath.Join(cfg.DataDir, "users.json"))
	if err != nil {
		return nil, err
	}
	tokens, err := NewTokenStore(filepath.Join(cfg.DataDir, "tokens.json"), cfg.TokenTTL)
	if err != nil {
		return nil, err
	}
	s := &Server{
		Cfg:        cfg,
		Version:    version,
		Log:        logger,
		users:      users,
		tokens:     tokens,
		devices:    newDeviceStore(),
		tlsCert:    cert,
		Pin:        pin,
		tlsConf:    tlsutil.Server(cert),
		cookieKey:  cookieKey,
		sessions:   map[string]*ClientSession{},
		pending:    map[string]*pendingStream{},
		challenges: map[string]*challenge{},
		attempts:   map[string]*loginAttempt{},
		rates:      map[string]*rateBucket{},
		started:    time.Now(),
		stopCh:     make(chan struct{}),
	}
	s.tunnels = newTunnelManager(s)
	return s, nil
}

func loadOrCreateKey(path string) ([]byte, error) {
	data, err := os.ReadFile(path)
	if err == nil {
		b, err2 := hex.DecodeString(strings.TrimSpace(string(data)))
		if err2 == nil && len(b) >= 32 {
			return b, nil
		}
	}
	key, err := hex.DecodeString(auth.RandHex(32))
	if err != nil {
		return nil, err
	}
	if err := atomicWrite(path, []byte(hex.EncodeToString(key)), 0o600); err != nil {
		return nil, err
	}
	return key, nil
}

// Run 启动服务并阻塞到收到关闭信号。
func (s *Server) Run() error {
	ctrlAddr := net.JoinHostPort(s.Cfg.BindControl, strconv.Itoa(s.Cfg.ControlPort))
	ln, err := tls.Listen("tcp", ctrlAddr, s.tlsConf)
	if err != nil {
		return fmt.Errorf("监听控制端口 %s 失败: %w", ctrlAddr, err)
	}
	s.ctrlLn = ln
	go s.acceptControlLoop(ln)

	panelAddr := net.JoinHostPort(s.Cfg.BindPanel, strconv.Itoa(s.Cfg.PanelPort))
	s.httpSrv = &http.Server{
		Addr:              panelAddr,
		Handler:           s.routes(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       90 * time.Second,
		ErrorLog:          log.New(os.Stderr, "http: ", log.LstdFlags),
	}
	errCh := make(chan error, 1)
	go func() {
		if err := s.httpSrv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			errCh <- err
		}
	}()

	s.Log.Printf("CyanLink %s 已启动 | 面板 %s | 控制端口 %d | 穿透端口 %d~%d | 证书指纹 %s…",
		s.Version, s.panelBaseURL(), s.Cfg.ControlPort, s.Cfg.PortRange[0], s.Cfg.PortRange[1], s.Pin[:16])
	if s.users.Empty() {
		s.Log.Printf("⚠ 当前还没有任何账号：请先用 -init-admin 创建管理员")
	}
	s.background()

	select {
	case err := <-errCh:
		s.Shutdown()
		return err
	case <-s.stopCh:
		return nil
	}
}

// Shutdown 优雅关闭。
func (s *Server) Shutdown() {
	s.stopOnce.Do(func() {
		s.Log.Printf("收到退出信号，正在关闭…")
		close(s.stopCh)
		if s.httpSrv != nil {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			_ = s.httpSrv.Shutdown(ctx)
			cancel()
		}
		if s.ctrlLn != nil {
			_ = s.ctrlLn.Close()
		}
		s.tunnels.RemoveAll()
		s.sessMu.Lock()
		for _, c := range s.sessions {
			c.close()
		}
		s.sessMu.Unlock()
		s.tokens.Flush()
	})
}

// ---------- 地址拼接 ----------

func (s *Server) publicURL(port int) string {
	return fmt.Sprintf("http://%s:%d", s.Cfg.PublicHost, port)
}

func (s *Server) panelBaseURL() string {
	if s.Cfg.PanelPort == 80 {
		return "http://" + s.Cfg.PublicHost
	}
	return fmt.Sprintf("http://%s:%d", s.Cfg.PublicHost, s.Cfg.PanelPort)
}

func (s *Server) verifyURL(userCode string) string {
	return s.panelBaseURL() + "/device?code=" + userCode
}

// ---------- 待接入连接 ----------

func (s *Server) addPending(sid string, t *Tunnel) *pendingStream {
	s.pendMu.Lock()
	defer s.pendMu.Unlock()
	if len(s.pending) > 4096 {
		return nil
	}
	p := &pendingStream{tunnel: t, ch: make(chan net.Conn, 1), done: make(chan struct{})}
	s.pending[sid] = p
	return p
}

func (s *Server) takePending(sid string) *pendingStream {
	s.pendMu.Lock()
	defer s.pendMu.Unlock()
	p := s.pending[sid]
	if p != nil {
		delete(s.pending, sid)
	}
	return p
}

func (s *Server) dropPending(sid string) {
	s.pendMu.Lock()
	p := s.pending[sid]
	if p != nil {
		delete(s.pending, sid)
	}
	s.pendMu.Unlock()
	if p != nil {
		p.finish()
	}
}

func (s *Server) closePendingByTunnel(t *Tunnel) {
	s.pendMu.Lock()
	var victims []*pendingStream
	for sid, p := range s.pending {
		if p.tunnel == t {
			delete(s.pending, sid)
			victims = append(victims, p)
		}
	}
	s.pendMu.Unlock()
	for _, p := range victims {
		p.finish()
	}
}

// ---------- 登录态 cookie ----------

func (s *Server) signSession(user string) string {
	exp := time.Now().Add(7 * 24 * time.Hour).Unix()
	payload := fmt.Sprintf("%s|%d", user, exp)
	b := base64.RawURLEncoding.EncodeToString([]byte(payload))
	mac := hmac.New(sha256.New, s.cookieKey)
	mac.Write([]byte(b))
	return b + "." + hex.EncodeToString(mac.Sum(nil))
}

func (s *Server) parseSession(v string) (*User, bool) {
	i := strings.LastIndex(v, ".")
	if i <= 0 || i >= len(v)-1 {
		return nil, false
	}
	b, sig := v[:i], v[i+1:]
	mac := hmac.New(sha256.New, s.cookieKey)
	mac.Write([]byte(b))
	want := hex.EncodeToString(mac.Sum(nil))
	if !hmac.Equal([]byte(sig), []byte(want)) {
		return nil, false
	}
	raw, err := base64.RawURLEncoding.DecodeString(b)
	if err != nil {
		return nil, false
	}
	parts := strings.SplitN(string(raw), "|", 2)
	if len(parts) != 2 {
		return nil, false
	}
	exp, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil || time.Now().Unix() > exp {
		return nil, false
	}
	u := s.users.Get(parts[0])
	if u == nil || u.Disabled {
		return nil, false
	}
	return u, true
}

// ---------- 登录挑战 ----------

func (s *Server) addChallenge(username string) string {
	nonce := auth.RandHex(16)
	s.chMu.Lock()
	defer s.chMu.Unlock()
	if len(s.challenges) > 10000 {
		// 极简清理，防止异常情况下无限增长
		for k, v := range s.challenges {
			if time.Now().After(v.expires) {
				delete(s.challenges, k)
			}
		}
	}
	s.challenges[nonce] = &challenge{username: username, expires: time.Now().Add(2 * time.Minute)}
	return nonce
}

func (s *Server) takeChallenge(nonce string) (string, bool) {
	s.chMu.Lock()
	defer s.chMu.Unlock()
	c, ok := s.challenges[nonce]
	if !ok {
		return "", false
	}
	delete(s.challenges, nonce)
	if time.Now().After(c.expires) {
		return "", false
	}
	return c.username, true
}

// ---------- 登录限速 ----------

func (s *Server) loginBlocked(ip string) (bool, int) {
	s.attMu.Lock()
	defer s.attMu.Unlock()
	a := s.attempts[ip]
	if a == nil {
		return false, 0
	}
	if time.Now().Before(a.blockedUntil) {
		return true, int(time.Until(a.blockedUntil).Seconds()) + 1
	}
	return false, 0
}

func (s *Server) recordLoginFail(ip string) {
	s.attMu.Lock()
	defer s.attMu.Unlock()
	a := s.attempts[ip]
	if a == nil || time.Since(a.last) > 15*time.Minute {
		a = &loginAttempt{}
		s.attempts[ip] = a
	}
	a.last = time.Now()
	a.failures++
	if a.failures >= 5 {
		a.blockedUntil = time.Now().Add(60 * time.Second)
		a.failures = 0
	}
}

func (s *Server) clearLoginFails(ip string) {
	s.attMu.Lock()
	defer s.attMu.Unlock()
	delete(s.attempts, ip)
}

// allowRate 简易限流：key 在 window 内最多 limit 次。
func (s *Server) allowRate(key string, limit int, window time.Duration) bool {
	s.rateMu.Lock()
	defer s.rateMu.Unlock()
	now := time.Now()
	b := s.rates[key]
	if b == nil || now.Sub(b.window) > window {
		s.rates[key] = &rateBucket{count: 1, window: now}
		return true
	}
	if b.count >= limit {
		return false
	}
	b.count++
	return true
}

// ---------- 会话表 ----------

func (s *Server) addSession(cs *ClientSession) {
	s.sessMu.Lock()
	defer s.sessMu.Unlock()
	s.sessions[cs.ID] = cs
}

func (s *Server) removeSession(cs *ClientSession) {
	s.sessMu.Lock()
	defer s.sessMu.Unlock()
	delete(s.sessions, cs.ID)
}

// OnlineClients 在线客户端数（管理员视图用）。
func (s *Server) OnlineClients() int {
	s.sessMu.Lock()
	defer s.sessMu.Unlock()
	return len(s.sessions)
}

// ---------- 后台任务 ----------

func (s *Server) background() {
	go func() {
		tick := time.NewTicker(5 * time.Second)
		clean := time.NewTicker(30 * time.Second)
		flush := time.NewTicker(5 * time.Minute)
		defer tick.Stop()
		defer clean.Stop()
		defer flush.Stop()
		for {
			select {
			case <-s.stopCh:
				return
			case <-tick.C:
				s.sessMu.Lock()
				sess := make([]*ClientSession, 0, len(s.sessions))
				for _, c := range s.sessions {
					sess = append(sess, c)
				}
				s.sessMu.Unlock()
				for _, c := range sess {
					if stats := s.tunnels.stats(c); len(stats) > 0 {
						_ = c.send(&proto.Msg{Type: proto.TypeStats, Stats: stats})
					}
				}
			case <-clean.C:
				s.devices.mu.Lock()
				s.devices.cleanupLocked()
				s.devices.mu.Unlock()
				s.chMu.Lock()
				for k, v := range s.challenges {
					if time.Now().After(v.expires) {
						delete(s.challenges, k)
					}
				}
				s.chMu.Unlock()
				s.attMu.Lock()
				for k, v := range s.attempts {
					if time.Since(v.last) > 30*time.Minute {
						delete(s.attempts, k)
					}
				}
				s.attMu.Unlock()
			case <-flush.C:
				s.tokens.Flush()
			}
		}
	}()
}

// rssMB 当前进程常驻内存（Linux 读 statm；其它平台退回 Alloc）。
func rssMB() int64 {
	data, err := os.ReadFile("/proc/self/statm")
	if err == nil {
		var size, resident int64
		if _, err := fmt.Sscanf(string(data), "%d %d", &size, &resident); err == nil {
			return resident * int64(os.Getpagesize()) / (1024 * 1024)
		}
	}
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	return int64(ms.Alloc / (1024 * 1024))
}

// Uptime 运行时长（秒）。
func (s *Server) Uptime() int64 { return int64(time.Since(s.started).Seconds()) }

// clientIP 取请求来源 IP。
func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

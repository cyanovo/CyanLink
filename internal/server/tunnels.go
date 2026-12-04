package server

import (
	"fmt"
	"io"
	"math/rand"
	"net"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"cyanlink/internal/auth"
	"cyanlink/internal/proto"
)

// Tunnel 一条已绑定的「公网端口 -> 客户端本地端口」穿透。
type Tunnel struct {
	proto.PublicAddress
	RemotePort int
	LocalPort  int
	User       string
	Session    *ClientSession
	ln         net.Listener
	Created    time.Time

	conns    atomic.Int64
	bytesIn  atomic.Int64 // 公网 -> 本地
	bytesOut atomic.Int64 // 本地 -> 公网
	peersMu  sync.Mutex
	peers    map[net.Conn]struct{}
	closed   atomic.Bool
}

// TunnelView 给面板/API 用的快照。
type TunnelView struct {
	RemotePort int    `json:"remote_port"`
	LocalPort  int    `json:"local_port"`
	User       string `json:"user"`
	ClientName string `json:"client_name"`
	ClientIP   string `json:"client_ip"`
	PublicURL  string `json:"public_url"`
	Online     bool   `json:"online"`
	Conns      int64  `json:"conns"`
	BytesIn    int64  `json:"bytes_in"`
	BytesOut   int64  `json:"bytes_out"`
	Created    int64  `json:"created"`
}

// TunnelManager 管理端口绑定与公网连接接入。
type TunnelManager struct {
	srv    *Server
	mu     sync.Mutex
	byPort map[int]*Tunnel
}

func newTunnelManager(s *Server) *TunnelManager {
	return &TunnelManager{srv: s, byPort: map[int]*Tunnel{}}
}

// Register 用客户端上报的完整列表替换它当前的穿透集合。
// 同账号重连时允许"接管"旧会话还占着同端口的穿透（解决断线重连竞态）。
func (m *TunnelManager) Register(sess *ClientSession, specs []proto.TunnelSpec) []proto.TunnelResult {
	m.mu.Lock()
	defer m.mu.Unlock()

	cfg := m.srv.Cfg
	lo, hi := cfg.PortRange[0], cfg.PortRange[1]

	want := make(map[int]proto.TunnelSpec, len(specs))
	results := make([]proto.TunnelResult, 0, len(specs))
	index := map[int]int{}

	for _, sp := range specs {
		r := proto.TunnelResult{RemotePort: sp.RemotePort, LocalPort: sp.LocalPort}
		switch {
		case !sp.PublicAddress.Valid():
			r.Error = "公网名称无效"
		case sp.RemotePort < lo || sp.RemotePort > hi:
			r.Error = fmt.Sprintf("公网端口必须在 %d~%d 之间", lo, hi)
		case auth.CheckPort(sp.LocalPort) != nil:
			r.Error = "本地端口不合法"
		default:
			if _, dup := want[sp.RemotePort]; dup {
				r.Error = "同一个公网端口重复出现"
			} else {
				want[sp.RemotePort] = sp
				index[sp.RemotePort] = len(results)
				r.OK = true
			}
		}
		results = append(results, r)
	}

	// 1) 关闭本会话这次没有请求的旧穿透
	for port, t := range m.byPort {
		if t.Session == sess {
			if _, keep := want[port]; !keep {
				m.closeLocked(t)
			}
		}
	}

	// 2) 绑定/更新本次请求的穿透
	for port, sp := range want {
		i := index[port]
		r := &results[i]
		if t, ok := m.byPort[port]; ok {
			if t.Session == sess {
				t.LocalPort = sp.LocalPort
				t.PublicAddress = sp.PublicAddress
				r.OK = true
				r.PublicURL = sp.URL(cfg.PublicHost, port)
				continue
			}
			if t.User == sess.User {
				// 同账号的旧会话（多半是断线残留）→ 直接接管
				m.closeLocked(t)
			} else {
				r.OK = false
				r.Error = "该公网端口已被其他账号占用"
				continue
			}
		}
		ln, err := net.Listen("tcp", fmt.Sprintf(":%d", port))
		if err != nil {
			r.OK = false
			r.Error = "服务器上该端口被系统或其他程序占用，换一个试试"
			continue
		}
		t := &Tunnel{
			PublicAddress: sp.PublicAddress,
			RemotePort:    port,
			LocalPort:     sp.LocalPort,
			User:          sess.User,
			Session:       sess,
			ln:            ln,
			Created:       time.Now(),
		}
		m.byPort[port] = t
		go m.acceptLoop(t)
		r.OK = true
		r.PublicURL = sp.URL(cfg.PublicHost, port)
	}
	return results
}

func (m *TunnelManager) closeLocked(t *Tunnel) {
	if t.closed.Swap(true) {
		return
	}
	if _, ok := m.byPort[t.RemotePort]; ok {
		delete(m.byPort, t.RemotePort)
	}
	if t.ln != nil {
		_ = t.ln.Close()
	}
	m.srv.closePendingByTunnel(t)
	t.peersMu.Lock()
	for peer := range t.peers {
		_ = peer.Close()
	}
	t.peersMu.Unlock()
}

// Close 关闭某条穿透（管理员/用户主动断开）。
func (m *TunnelManager) Close(port int) *Tunnel {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.byPort[port]
	if !ok {
		return nil
	}
	m.closeLocked(t)
	return t
}

// Get 返回某端口上的穿透（只读）。
func (m *TunnelManager) Get(port int) *Tunnel {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.byPort[port]
}

// RemoveAll 关闭全部穿透（服务端退出时）。
func (m *TunnelManager) RemoveAll() {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, t := range m.byPort {
		m.closeLocked(t)
	}
}

// RemoveSession 会话断开时清掉它的全部穿透。
func (m *TunnelManager) RemoveSession(sess *ClientSession) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, t := range m.byPort {
		if t.Session == sess {
			m.closeLocked(t)
		}
	}
}

// List 返回穿透快照；user 为空表示全部（管理员视图）。
func (m *TunnelManager) List(user string) []TunnelView {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]TunnelView, 0, len(m.byPort))
	for _, t := range m.byPort {
		if user != "" && t.User != user {
			continue
		}
		v := TunnelView{
			RemotePort: t.RemotePort,
			LocalPort:  t.LocalPort,
			User:       t.User,
			PublicURL:  t.URL(m.srv.Cfg.PublicHost, t.RemotePort),
			Online:     !t.closed.Load(),
			Conns:      t.conns.Load(),
			BytesIn:    t.bytesIn.Load(),
			BytesOut:   t.bytesOut.Load(),
			Created:    t.Created.Unix(),
		}
		if t.Session != nil {
			v.ClientName = t.Session.ClientName
			v.ClientIP = t.Session.ClientIP
		}
		out = append(out, v)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].RemotePort < out[j].RemotePort })
	return out
}

// Count 在线穿透数。
func (m *TunnelManager) Count() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.byPort)
}

// CheckPort 检查某个端口当前能否绑定（供"查看端口是否空闲"）。
func (m *TunnelManager) CheckPort(port int) (bool, string) {
	m.mu.Lock()
	if t, ok := m.byPort[port]; ok {
		msg := "该端口已被占用"
		if t.User != "" {
			msg = "该端口已被占用（" + t.User + " 的穿透）"
		}
		m.mu.Unlock()
		return false, msg
	}
	m.mu.Unlock()

	ln, err := net.Listen("tcp", fmt.Sprintf(":%d", port))
	if err != nil {
		return false, "服务器上该端口已被其他程序占用"
	}
	_ = ln.Close()
	return true, ""
}

// AutoPort 在允许范围内随机挑一个空闲端口。
func (m *TunnelManager) AutoPort() (int, error) {
	lo, hi := m.srv.Cfg.PortRange[0], m.srv.Cfg.PortRange[1]
	for i := 0; i < 300; i++ {
		port := lo + rand.Intn(hi-lo+1)
		m.mu.Lock()
		_, used := m.byPort[port]
		m.mu.Unlock()
		if used {
			continue
		}
		ln, err := net.Listen("tcp", fmt.Sprintf(":%d", port))
		if err != nil {
			continue
		}
		_ = ln.Close()
		return port, nil
	}
	return 0, fmt.Errorf("端口范围 %d~%d 内暂时找不到空闲端口", lo, hi)
}

// stats 返回某会话各穿透的实时计数。
func (m *TunnelManager) stats(sess *ClientSession) []proto.TunnelStat {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []proto.TunnelStat
	for _, t := range m.byPort {
		if t.Session != sess {
			continue
		}
		out = append(out, proto.TunnelStat{
			RemotePort: t.RemotePort,
			Conns:      t.conns.Load(),
			BytesIn:    t.bytesIn.Load(),
			BytesOut:   t.bytesOut.Load(),
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].RemotePort < out[j].RemotePort })
	return out
}

func (m *TunnelManager) acceptLoop(t *Tunnel) {
	for {
		c, err := t.ln.Accept()
		if err != nil {
			return
		}
		go m.handlePublic(t, c)
	}
}

// handlePublic 公网来了一个连接：通知客户端"开一条数据连接"，再双向转发。
func (m *TunnelManager) handlePublic(t *Tunnel, pub net.Conn) {
	if t.closed.Load() {
		_ = pub.Close()
		return
	}
	sid := auth.RandHex(16)
	p := m.srv.addPending(sid, t)
	if p == nil {
		_ = pub.Close()
		return
	}
	if err := t.Session.send(&proto.Msg{Type: proto.TypeOpen, Stream: sid, RemotePort: t.RemotePort}); err != nil {
		m.srv.dropPending(sid)
		_ = pub.Close()
		return
	}
	t.conns.Add(1)

	select {
	case dc := <-p.ch:
		if dc == nil {
			_ = pub.Close()
			return
		}
		t.peersMu.Lock()
		if t.closed.Load() {
			t.peersMu.Unlock()
			pub.Close()
			dc.Close()
			return
		}
		if t.peers == nil {
			t.peers = make(map[net.Conn]struct{})
		}
		t.peers[pub] = struct{}{}
		t.peers[dc] = struct{}{}
		t.peersMu.Unlock()
		m.proxy(pub, dc, t)
		t.peersMu.Lock()
		delete(t.peers, pub)
		delete(t.peers, dc)
		t.peersMu.Unlock()
	case <-p.done:
		_ = pub.Close()
	case <-time.After(20 * time.Second):
		m.srv.dropPending(sid)
		_ = pub.Close()
	case <-t.Session.closed:
		m.srv.dropPending(sid)
		_ = pub.Close()
	}
}

type tallyWriter struct {
	w io.Writer
	n *atomic.Int64
}

func (tw tallyWriter) Write(p []byte) (int, error) {
	n, err := tw.w.Write(p)
	tw.n.Add(int64(n))
	return n, err
}

func closeWrite(c net.Conn) {
	if cw, ok := c.(interface{ CloseWrite() error }); ok {
		_ = cw.CloseWrite()
	}
}

func (m *TunnelManager) proxy(pub, dc net.Conn, t *Tunnel) {
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		_, _ = io.Copy(tallyWriter{dc, &t.bytesIn}, pub)
		closeWrite(dc)
	}()
	go func() {
		defer wg.Done()
		_, _ = io.Copy(tallyWriter{pub, &t.bytesOut}, dc)
		closeWrite(pub)
	}()
	wg.Wait()
	_ = pub.Close()
	_ = dc.Close()
}

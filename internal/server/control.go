package server

import (
	"crypto/tls"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"cyanlink/internal/auth"
	"cyanlink/internal/proto"
)

func authRandHex(n int) string { return auth.RandHex(n) }

func clientName(m *proto.Msg) string {
	if m.Client != nil && m.Client.Name != "" {
		return m.Client.Name
	}
	return "未知设备"
}

func clientIPOf(c net.Conn) string {
	host, _, err := net.SplitHostPort(c.RemoteAddr().String())
	if err != nil {
		return c.RemoteAddr().String()
	}
	return host
}

// ClientSession 一条客户端控制连接（一个启动器实例）。
type ClientSession struct {
	srv        *Server
	conn       *tls.Conn
	fw         *proto.FrameWriter
	ID         string
	User       string
	ClientName string
	ClientIP   string
	Version    int
	ConnTime   time.Time

	closed chan struct{}
	once   sync.Once
}

// send 向客户端写一条消息（带写超时，避免对端卡死拖住服务端）。
func (c *ClientSession) send(m *proto.Msg) error {
	_ = c.conn.SetWriteDeadline(time.Now().Add(15 * time.Second))
	return c.fw.WriteMsg(m)
}

func (c *ClientSession) close() {
	c.once.Do(func() {
		close(c.closed)
		_ = c.conn.Close()
	})
}

func (s *Server) acceptControlLoop(ln net.Listener) {
	for {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		tc, ok := conn.(*tls.Conn)
		if !ok {
			_ = conn.Close()
			continue
		}
		go s.handleConn(tc)
	}
}

// handleConn 新连接：先 TLS 握手，再读第一帧按 type 分流。
func (s *Server) handleConn(c *tls.Conn) {
	_ = c.SetDeadline(time.Now().Add(20 * time.Second))
	if err := c.Handshake(); err != nil {
		_ = c.Close()
		return
	}
	m, err := proto.ReadMsg(c)
	if err != nil {
		_ = c.Close()
		return
	}
	switch m.Type {
	case proto.TypeHello:
		s.serveControl(c, m)
	case "port-check", "port-auto":
		defer c.Close()
		if _, ok := s.tunnelIdentity(m.Token); !ok {
			s.rejectConn(c, "设备凭据无效")
			return
		}
		port := m.RemotePort
		var reason string
		if m.Type == "port-auto" {
			var err error
			port, err = s.tunnels.AutoPort()
			if err != nil {
				reason = err.Error()
			}
		} else if ok, why := s.tunnels.CheckPort(port); !ok {
			reason = why
		}
		_ = proto.NewFrameWriter(c).WriteMsg(&proto.Msg{Type: m.Type, RemotePort: port, Message: reason})
	case proto.TypeData:
		s.serveData(c, m)
	default:
		_ = c.Close()
	}
}

// SSH 安装的设备凭据由服务器管理员登记，只用于穿透协议。
func (s *Server) tunnelIdentity(token string) (string, bool) {
	if strings.HasPrefix(token, "device.") {
		hash := auth.HashToken(token)
		fi, err := os.Stat(filepath.Join(s.Cfg.DataDir, "paired-devices", hash))
		return "@device-" + hash[:16], err == nil && fi.Mode().IsRegular()
	}
	t, _ := s.tokens.Lookup(token)
	if t == nil {
		return "", false
	}
	u := s.users.Get(t.User)
	return t.User, u != nil && !u.Disabled
}

// serveControl 控制通道主循环。
func (s *Server) serveControl(c *tls.Conn, hello *proto.Msg) {
	user, valid := s.tunnelIdentity(hello.Token)
	if !valid {
		s.rejectConn(c, "登录凭证无效或已过期，请在启动器里重新登录")
		return
	}

	cs := &ClientSession{
		srv:        s,
		conn:       c,
		fw:         proto.NewFrameWriter(c),
		ID:         authRandHex(8),
		User:       user,
		ClientName: clientName(hello),
		ClientIP:   clientIPOf(c),
		Version:    hello.Version,
		ConnTime:   time.Now(),
		closed:     make(chan struct{}),
	}
	s.addSession(cs)
	defer func() {
		cs.close()
		s.tunnels.RemoveSession(cs)
		s.removeSession(cs)
		s.Log.Printf("客户端离线: %s (%s) 用户=%s", cs.ClientName, cs.ClientIP, cs.User)
	}()

	s.Log.Printf("客户端上线: %s (%s) 用户=%s", cs.ClientName, cs.ClientIP, cs.User)

	if err := cs.send(&proto.Msg{Type: proto.TypeWelcome, Version: proto.Version, Message: user, Ts: time.Now().Unix()}); err != nil {
		return
	}

	// 心跳：服务端每 25s 发 ping，客户端回 pong；读超时 90s。
	go func() {
		t := time.NewTicker(25 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-cs.closed:
				return
			case <-s.stopCh:
				return
			case <-t.C:
				if err := cs.send(&proto.Msg{Type: proto.TypePing, Ts: time.Now().Unix()}); err != nil {
					cs.close()
					return
				}
			}
		}
	}()

	for {
		_ = c.SetReadDeadline(time.Now().Add(90 * time.Second))
		m, err := proto.ReadMsg(c)
		if err != nil {
			return
		}
		switch m.Type {
		case proto.TypeRegister:
			results := s.tunnels.Register(cs, m.Tunnels)
			if err := cs.send(&proto.Msg{Type: proto.TypeRegistered, Results: results}); err != nil {
				return
			}
			for _, r := range results {
				if r.OK {
					s.Log.Printf("穿透已建立: 公网 :%d -> 本地 :%d (用户=%s)", r.RemotePort, r.LocalPort, cs.User)
				}
			}
		case proto.TypePing:
			_ = cs.send(&proto.Msg{Type: proto.TypePong, Ts: m.Ts})
		case proto.TypePong:
			// 收到即可，读超时已刷新
		}
	}
}

// serveData 数据连接：一条公网连接对应一条这样的 TLS 连接。
func (s *Server) serveData(c *tls.Conn, head *proto.Msg) {
	_ = c.SetReadDeadline(time.Now().Add(10 * time.Second))
	user, valid := s.tunnelIdentity(head.Token)
	if !valid {
		_ = c.Close()
		return
	}
	p := s.takePending(head.Stream)
	if p == nil || p.tunnel.User != user {
		if p != nil {
			p.finish()
		}
		_ = c.Close()
		return
	}
	_ = c.SetDeadline(time.Time{})
	select {
	case p.ch <- c:
	case <-p.done:
		_ = c.Close()
	}
}

// rejectConn 用一条 error 消息回绝连接后再关。
func (s *Server) rejectConn(c *tls.Conn, msg string) {
	fw := proto.NewFrameWriter(c)
	_ = c.SetWriteDeadline(time.Now().Add(5 * time.Second))
	_ = fw.WriteMsg(&proto.Msg{Type: proto.TypeError, Message: msg})
	_ = c.Close()
}

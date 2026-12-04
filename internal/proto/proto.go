// Package proto 定义 CyanLink 控制通道的帧格式与消息结构。
//
// 帧格式：4 字节大端长度 + JSON 字节（与 web 面板无关，只用于客户端<->服务端）。
// 一条 TLS 连接上跑的可能是控制通道，也可能是某条被穿透连接的"数据连接"，
// 两者都在读完第一帧后按 type 分流。
package proto

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net"
	"sync"
	"time"
)

const (
	// MaxFrame 单帧 JSON 上限，防御性限制。
	MaxFrame = 1 << 20
	// Version 控制协议版本。
	Version = 1
)

// 消息类型常量。
const (
	TypeHello      = "hello"
	TypeWelcome    = "welcome"
	TypeRegister   = "register"
	TypeRegistered = "registered"
	TypeOpen       = "open"
	TypeData       = "data"
	TypePing       = "ping"
	TypePong       = "pong"
	TypeStats      = "stats"
	TypeUnregister = "unregister"
	TypeError      = "error"
)

// ClientInfo 客户端自报信息。
type ClientInfo struct {
	Name string `json:"name"`
	OS   string `json:"os"`
}

// TunnelSpec 客户端希望注册的一条穿透。
type TunnelSpec struct {
	PublicAddress
	LocalPort  int `json:"local_port"`
	RemotePort int `json:"remote_port"`
}

// TunnelResult 服务端对单条穿透的处理结果。
type TunnelResult struct {
	RemotePort int    `json:"remote_port"`
	LocalPort  int    `json:"local_port"`
	OK         bool   `json:"ok"`
	Error      string `json:"error,omitempty"`
	PublicURL  string `json:"public_url,omitempty"`
}

// TunnelStat 单条穿透的实时计数。
type TunnelStat struct {
	RemotePort int   `json:"remote_port"`
	Conns      int64 `json:"conns"`
	BytesIn    int64 `json:"bytes_in"`  // 公网 -> 本地
	BytesOut   int64 `json:"bytes_out"` // 本地 -> 公网
}

// Msg 所有控制消息共用一种结构，按 Type 取不同字段。
type Msg struct {
	Type       string         `json:"type"`
	Version    int            `json:"version,omitempty"`
	Token      string         `json:"token,omitempty"`
	Stream     string         `json:"stream,omitempty"`
	Client     *ClientInfo    `json:"client,omitempty"`
	Tunnels    []TunnelSpec   `json:"tunnels,omitempty"`
	Results    []TunnelResult `json:"results,omitempty"`
	Stats      []TunnelStat   `json:"stats,omitempty"`
	RemotePort int            `json:"remote_port,omitempty"`
	LocalPort  int            `json:"local_port,omitempty"`
	Ts         int64          `json:"ts,omitempty"`
	Message    string         `json:"message,omitempty"`
}

// FrameWriter 串行化对一条连接的写，避免并发写导致帧交错。
type FrameWriter struct {
	mu sync.Mutex
	w  io.Writer
}

// NewFrameWriter 包装连接。
func NewFrameWriter(w io.Writer) *FrameWriter { return &FrameWriter{w: w} }

// WriteMsg 写一条 JSON 帧。
func (fw *FrameWriter) WriteMsg(m *Msg) error {
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	if len(b) > MaxFrame {
		return errors.New("帧过大")
	}
	var hdr [4]byte
	binary.BigEndian.PutUint32(hdr[:], uint32(len(b)))
	fw.mu.Lock()
	defer fw.mu.Unlock()
	if _, err := fw.w.Write(hdr[:]); err != nil {
		return err
	}
	_, err = fw.w.Write(b)
	return err
}

// ReadMsg 读一条 JSON 帧。会先读满 4 字节长度。
func ReadMsg(r io.Reader) (*Msg, error) {
	var hdr [4]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return nil, err
	}
	n := binary.BigEndian.Uint32(hdr[:])
	if n == 0 || n > MaxFrame {
		return nil, errors.New("非法帧长度")
	}
	buf := make([]byte, n)
	if _, err := io.ReadFull(r, buf); err != nil {
		return nil, err
	}
	var m Msg
	if err := json.Unmarshal(buf, &m); err != nil {
		return nil, err
	}
	return &m, nil
}

// DeadlineSetter 抽象 net.Conn / tls.Conn 共有的设置读超时能力。
type DeadlineSetter interface {
	SetDeadline(t time.Time) error
}

// Now 便于测试注入。
var Now = time.Now

// EnsureConn 编译期断言 *net.TCPConn 满足接口（仅提示用途）。
var _ DeadlineSetter = net.Conn(nil)

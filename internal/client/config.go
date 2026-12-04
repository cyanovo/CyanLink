// Package client 是 Windows 端"核心"：负责设备登录、与控制端口保持长连接、
// 把公网连接转发到本机端口，并向上层启动器暴露一个只监听 127.0.0.1 的 HTTP API。
package client

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"cyanlink/internal/auth"
	"cyanlink/internal/proto"
)

// TunnelTLS stores local paths only. Keys stay on the client.
type TunnelTLS struct {
	proto.PublicAddress
	CertFile string `json:"cert_file,omitempty"`
	KeyFile  string `json:"key_file,omitempty"`
}

type Tunnel struct {
	TunnelTLS
	ID         string `json:"id"`
	LocalPort  int    `json:"local_port"`
	RemotePort int    `json:"remote_port"`
	Enabled    bool   `json:"enabled"`
	Created    int64  `json:"created"`
}

// Config 客户端配置，存 %APPDATA%\CyanLink\config.json。
type Config struct {
	SSHPort     int      `json:"ssh_port,omitempty"`
	ServerHost  string   `json:"server_host"`
	PanelPort   int      `json:"panel_port"`
	ControlPort int      `json:"control_port"`
	Pin         string   `json:"pin"`
	Token       string   `json:"token"`
	Username    string   `json:"username"`
	Tunnels     []Tunnel `json:"tunnels"`
	LocalPort   int      `json:"local_port"`
	AutoStart   bool     `json:"auto_start"`
	PortRange   [2]int   `json:"port_range"`
}

// DefaultConfig 首次运行的配置。
func DefaultConfig() Config {
	return Config{
		ServerHost:  defaultHost,
		PanelPort:   defaultPanelPort,
		ControlPort: defaultControlPort,
		Tunnels:     []Tunnel{},
		LocalPort:   defaultLocalPort,
		AutoStart:   false,
		PortRange:   [2]int{defaultRangeLo, defaultRangeHi},
	}
}

// LoadConfig 读配置；文件不存在时返回默认配置和 os.ErrNotExist。
func LoadConfig(path string) (Config, error) {
	cfg := DefaultConfig()
	data, err := os.ReadFile(path)
	if err != nil {
		return cfg, err
	}
	if err := json.Unmarshal(data, &cfg); err != nil {
		return cfg, fmt.Errorf("配置文件损坏: %w", err)
	}
	cfg.normalize()
	return cfg, nil
}

func (c *Config) normalize() {
	if c.ServerHost == "" {
		c.ServerHost = defaultHost
	}
	if c.PanelPort <= 0 {
		c.PanelPort = defaultPanelPort
	}
	if c.ControlPort <= 0 {
		c.ControlPort = defaultControlPort
	}
	if c.LocalPort <= 0 {
		c.LocalPort = defaultLocalPort
	}
	if c.PortRange[0] < 1 || c.PortRange[1] > 65535 || c.PortRange[0] > c.PortRange[1] {
		c.PortRange = [2]int{defaultRangeLo, defaultRangeHi}
	}
	if c.Tunnels == nil {
		c.Tunnels = []Tunnel{}
	}
	for i := range c.Tunnels {
		if c.Tunnels[i].ID == "" {
			c.Tunnels[i].ID = auth.RandHex(8)
		}
		if c.Tunnels[i].Created == 0 {
			c.Tunnels[i].Created = time.Now().Unix()
		}
	}
}

// Save 原子写配置（0600）。
func (c *Config) Save(path string) error {
	c.normalize()
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".cfg-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name)
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	_ = os.Chmod(name, 0o600)
	return os.Rename(name, path)
}

// ServerHTTPBase 面板地址，例如 http://161.114.15.129。
func (c *Config) ServerHTTPBase() string {
	if c.PanelPort == 80 {
		return "http://" + c.ServerHost
	}
	return fmt.Sprintf("http://%s:%d", c.ServerHost, c.PanelPort)
}

// ServerControlAddr 控制端口地址，例如 161.114.15.129:7000。
func (c *Config) ServerControlAddr() string {
	return fmt.Sprintf("%s:%d", c.ServerHost, c.ControlPort)
}

// FindTunnel 按远端端口查配置。
func (c *Config) FindTunnel(remotePort int) *Tunnel {
	for i := range c.Tunnels {
		if c.Tunnels[i].RemotePort == remotePort {
			return &c.Tunnels[i]
		}
	}
	return nil
}

// FindTunnelByID 按 ID 查配置。
func (c *Config) FindTunnelByID(id string) *Tunnel {
	for i := range c.Tunnels {
		if c.Tunnels[i].ID == id {
			return &c.Tunnels[i]
		}
	}
	return nil
}

// EnabledSpecs 返回需要注册到服务端的穿透列表。
func (c *Config) EnabledSpecs() []TunnelSpecLite {
	var out []TunnelSpecLite
	for _, t := range c.Tunnels {
		if t.Enabled {
			out = append(out, TunnelSpecLite{ID: t.ID, LocalPort: t.LocalPort, RemotePort: t.RemotePort})
		}
	}
	return out
}

// TunnelSpecLite 简化结构，避免上层直接依赖 proto。
type TunnelSpecLite struct {
	ID         string
	LocalPort  int
	RemotePort int
}

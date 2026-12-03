package client

import (
	"context"
	"encoding/hex"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"sync"
	"time"

	"cyanlink/internal/auth"
)

// The original config directory is the first profile, including on upgrades.
type profile struct {
	core   *Core
	api    http.Handler
	writes sync.Mutex
}
type fleet struct {
	root     *Core
	mu       sync.RWMutex
	ops      sync.Mutex
	profiles map[string]*profile
}

func newProfile(c *Core) *profile { return &profile{core: c, api: c.localRoutes()} }
func loadFleet(root *Core) (*fleet, error) {
	f := &fleet{root: root, profiles: map[string]*profile{"default": newProfile(root)}}
	dirs, err := os.ReadDir(filepath.Join(root.dataDir, "servers"))
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	for _, d := range dirs {
		if !d.IsDir() {
			continue
		}
		path := filepath.Join(root.dataDir, "servers", d.Name())
		cfg, err := LoadConfig(filepath.Join(path, "config.json"))
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if !cfg.LoggedIn() && cfg.SSHPort == 0 {
			continue
		}
		c, err := New(Options{DataDir: path, Version: root.version})
		if err != nil {
			return nil, err
		}
		f.profiles[d.Name()] = newProfile(c)
	}
	for _, p := range f.profiles {
		if p.core != root {
			go p.core.connectLoop()
		}
	}
	return f, nil
}
func (f *fleet) close() {
	f.ops.Lock()
	defer f.ops.Unlock()
	for _, p := range f.profiles {
		if p.core != f.root {
			p.core.Shutdown()
		}
	}
}
func (f *fleet) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /servers", f.list)
	mux.HandleFunc("POST /servers/add", f.add)
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		id := r.Header.Get("X-CyanLink-Server")
		if id == "" {
			id = "default"
		}
		f.mu.RLock()
		p := f.profiles[id]
		f.mu.RUnlock()
		if p == nil {
			lwErr(w, 404, "服务器已移除")
			return
		}
		if r.Method != "GET" {
			if !p.writes.TryLock() {
				lwErr(w, 409, "这台服务器正在处理另一个操作")
				return
			}
			defer p.writes.Unlock()
		}
		if r.Method == "POST" && r.URL.Path == "/uninstall" {
			f.uninstall(w, r, id, p)
			return
		}
		if r.URL.Path == "/autostart" {
			f.mu.RLock()
			p = f.profiles["default"]
			f.mu.RUnlock()
		}
		r.Header.Set("X-Local-Token", p.core.apiTok)
		p.api.ServeHTTP(w, r)
	})
	return f.root.guard(mux.ServeHTTP)
}

type profileView struct {
	ID         string `json:"id"`
	Host       string `json:"host"`
	Port       int    `json:"port"`
	Online     bool   `json:"online"`
	Configured bool   `json:"configured"`
	Channels   int    `json:"channels"`
}

func (f *fleet) list(w http.ResponseWriter, r *http.Request) {
	f.mu.RLock()
	defer f.mu.RUnlock()
	views := make([]profileView, 0, len(f.profiles))
	for id, p := range f.profiles {
		c := p.core
		c.mu.Lock()
		view := profileView{id, c.cfg.ServerHost, c.cfg.ControlPort, c.connected, c.cfg.LoggedIn() || c.cfg.SSHPort != 0, len(c.cfg.Tunnels)}
		c.mu.Unlock()
		if id == "default" && !view.Configured && len(f.profiles) > 1 && view.Channels == 0 {
			continue
		}
		views = append(views, view)
	}
	sort.Slice(views, func(i, j int) bool {
		if views[i].ID == "default" {
			return views[j].ID != "default"
		}
		if views[j].ID == "default" {
			return false
		}
		return views[i].Host < views[j].Host
	})
	lwOK(w, map[string]any{"servers": views, "auto_start": f.root.config().AutoStart})
}
func (f *fleet) add(w http.ResponseWriter, r *http.Request) {
	var in setupRequest
	if err := ldecode(r, &in); err != nil {
		lwErr(w, 400, "请输入服务器资料")
		return
	}
	if err := in.validate(); err != nil {
		lwErr(w, 400, err.Error())
		return
	}
	if !f.ops.TryLock() {
		lwErr(w, 409, "另一项部署正在进行")
		return
	}
	defer f.ops.Unlock()
	id := auth.HashToken(in.Host + "|" + strconv.Itoa(in.Port))[:24]
	primary := f.root.config()
	if !primary.LoggedIn() && (primary.SSHPort == 0 && len(primary.Tunnels) == 0 || primary.ServerHost == in.Host && primary.SSHPort == in.Port) {
		id = "default"
	}
	f.mu.RLock()
	for existing, p := range f.profiles {
		cfg := p.core.config()
		if cfg.ServerHost == in.Host && (cfg.SSHPort == in.Port || cfg.ControlPort == in.ControlPort) {
			if cfg.LoggedIn() {
				f.mu.RUnlock()
				lwErr(w, 409, "此服务器已经添加")
				return
			}
			id = existing
		}
	}
	p := f.profiles[id]
	f.mu.RUnlock()
	fresh := p == nil
	if fresh {
		c, err := New(Options{DataDir: filepath.Join(f.root.dataDir, "servers", id), Version: f.root.version})
		if err != nil {
			lwErr(w, 500, err.Error())
			return
		}
		p = newProfile(c)
	}
	if !p.writes.TryLock() {
		lwErr(w, 409, "服务器正在处理另一个操作")
		return
	}
	defer p.writes.Unlock()
	if err := p.core.deploy(r.Context(), in); err != nil {
		if fresh {
			p.core.Shutdown()
		}
		lwErr(w, 502, err.Error())
		return
	}
	if fresh {
		f.mu.Lock()
		f.profiles[id] = p
		f.mu.Unlock()
		go p.core.connectLoop()
	}
	lwOK(w, map[string]string{"id": id})
}

func (f *fleet) uninstall(w http.ResponseWriter, r *http.Request, id string, p *profile) {
	if !f.ops.TryLock() {
		lwErr(w, 409, "另一项服务器操作进行中")
		return
	}
	defer f.ops.Unlock()
	c := p.core
	cfg := c.config()
	var in setupRequest
	if err := ldecode(r, &in); err != nil {
		lwErr(w, 400, "请输入卸载凭据")
		return
	}
	if err := in.validate(); err != nil {
		lwErr(w, 400, err.Error())
		return
	}
	pin, err := hex.DecodeString(cfg.Pin)
	if !cfg.LoggedIn() || len(pin) != 32 || err != nil || in.Host != cfg.ServerHost || in.ControlPort != cfg.ControlPort {
		lwErr(w, 409, "目标服务器已改变，请重新选择")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Minute)
	defer cancel()
	if _, err = c.runAdmin(ctx, in, in.Host, cfg.Pin, strconv.Itoa(cfg.ControlPort), "uninstall"); err != nil {
		lwErr(w, 502, err.Error())
		return
	}
	c.mu.Lock()
	next := DefaultConfig()
	next.AutoStart = cfg.AutoStart
	next.LocalPort = cfg.LocalPort
	if err = next.Save(c.cfgPath); err != nil {
		c.mu.Unlock()
		lwErr(w, 500, fmt.Sprintf("远端服务已卸载，本机记录保存失败：%v", err))
		return
	}
	c.cfg = next
	cc := c.conn
	c.connected = false
	c.login = LoginState{Status: "idle"}
	c.lastErr = ""
	c.mu.Unlock()
	if cc != nil {
		cc.close()
	}
	if c != f.root {
		f.mu.Lock()
		delete(f.profiles, id)
		f.mu.Unlock()
		c.Shutdown()
	} else {
		c.signalWake()
	}
	lwOK(w, map[string]bool{"removed": true})
}

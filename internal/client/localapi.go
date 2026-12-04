package client

import (
	"encoding/json"
	"net/http"
	"strings"
)

type apiEnvelope struct {
	OK    bool   `json:"ok"`
	Error string `json:"error,omitempty"`
	Data  any    `json:"data,omitempty"`
}

func lwOK(w http.ResponseWriter, data any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(apiEnvelope{OK: true, Data: data})
}

func lwErr(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(apiEnvelope{OK: false, Error: msg})
}

func ldecode(r *http.Request, dst any) error {
	defer r.Body.Close()
	return json.NewDecoder(http.MaxBytesReader(nil, r.Body, 1<<16)).Decode(dst)
}

// localRoutes 只监听 127.0.0.1，且每个请求都要带本地令牌。
func (c *Core) localRoutes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /state", c.guard(c.handleState))
	mux.HandleFunc("POST /prepare", c.guard(c.handlePrepare))
	mux.HandleFunc("POST /login/start", c.guard(c.handleLoginStart))
	mux.HandleFunc("POST /logout", c.guard(c.handleLogout))
	mux.HandleFunc("POST /tunnels/add", c.guard(c.handleTunnelAdd))
	mux.HandleFunc("POST /tunnels/update", c.guard(c.handleTunnelUpdate))
	mux.HandleFunc("POST /tunnels/delete", c.guard(c.handleTunnelDelete))
	mux.HandleFunc("POST /ports/check", c.guard(c.handlePortCheck))
	mux.HandleFunc("POST /ports/auto", c.guard(c.handlePortAuto))
	mux.HandleFunc("POST /ports/localcheck", c.guard(c.handlePortLocalCheck))
	mux.HandleFunc("POST /config", c.guard(c.handleConfig))
	mux.HandleFunc("POST /reconnect", c.guard(c.handleReconnect))
	mux.HandleFunc("POST /autostart", c.guard(c.handleAutoStart))
	mux.HandleFunc("GET /health", c.guard(func(w http.ResponseWriter, r *http.Request) {
		lwOK(w, map[string]any{"ok": true, "version": c.version})
	}))
	return mux
}

func (c *Core) guard(next func(http.ResponseWriter, *http.Request)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		tok := r.Header.Get("X-Local-Token")
		if tok == "" {
			tok = r.URL.Query().Get("token")
		}
		if tok != c.apiTok {
			lwErr(w, http.StatusUnauthorized, "本地令牌不正确")
			return
		}
		next(w, r)
	}
}

func (c *Core) handleState(w http.ResponseWriter, r *http.Request) {
	lwOK(w, c.state())
}

func (c *Core) handleLoginStart(w http.ResponseWriter, r *http.Request) {
	st, err := c.startLogin()
	if err != nil {
		lwErr(w, http.StatusBadGateway, err.Error())
		return
	}
	lwOK(w, st)
}

func (c *Core) handleLogout(w http.ResponseWriter, r *http.Request) {
	c.logout()
	lwOK(w, map[string]any{"ok": true})
}

func (c *Core) handleTunnelAdd(w http.ResponseWriter, r *http.Request) {
	var body struct {
		TunnelTLS
		LocalPort  int `json:"local_port"`
		RemotePort int `json:"remote_port"`
	}
	if err := ldecode(r, &body); err != nil {
		lwErr(w, 400, "请求格式错误")
		return
	}
	if err := c.addTunnel(body.LocalPort, body.RemotePort, body.TunnelTLS); err != nil {
		lwErr(w, 400, err.Error())
		return
	}
	lwOK(w, c.state())
}

func (c *Core) handleTunnelUpdate(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ID         string `json:"id"`
		LocalPort  int    `json:"local_port"`
		RemotePort int    `json:"remote_port"`
		Enabled    *bool  `json:"enabled"`
	}
	if err := ldecode(r, &body); err != nil {
		lwErr(w, 400, "请求格式错误")
		return
	}
	if err := c.updateTunnel(body.ID, body.LocalPort, body.RemotePort, body.Enabled); err != nil {
		lwErr(w, 400, err.Error())
		return
	}
	lwOK(w, c.state())
}

func (c *Core) handleTunnelDelete(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ID string `json:"id"`
	}
	if err := ldecode(r, &body); err != nil {
		lwErr(w, 400, "请求格式错误")
		return
	}
	if err := c.deleteTunnel(body.ID); err != nil {
		lwErr(w, 400, err.Error())
		return
	}
	lwOK(w, c.state())
}

func (c *Core) handlePortCheck(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Port int `json:"port"`
	}
	if err := ldecode(r, &body); err != nil {
		lwErr(w, 400, "请求格式错误")
		return
	}
	avail, reason, err := c.checkRemotePort(body.Port)
	if err != nil {
		lwErr(w, 502, err.Error())
		return
	}
	lwOK(w, map[string]any{"port": body.Port, "available": avail, "reason": reason})
}

func (c *Core) handlePortAuto(w http.ResponseWriter, r *http.Request) {
	port, err := c.autoRemotePort()
	if err != nil {
		lwErr(w, 502, err.Error())
		return
	}
	lwOK(w, map[string]any{"port": port})
}

func (c *Core) handlePortLocalCheck(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Port int `json:"port"`
	}
	if err := ldecode(r, &body); err != nil {
		lwErr(w, 400, "请求格式错误")
		return
	}
	ok, reason := c.checkLocalPort(body.Port)
	lwOK(w, map[string]any{"port": body.Port, "listening": ok, "reason": reason})
}

func (c *Core) handleConfig(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Host        string `json:"server_host"`
		PanelPort   int    `json:"panel_port"`
		ControlPort int    `json:"control_port"`
	}
	if err := ldecode(r, &body); err != nil {
		lwErr(w, 400, "请求格式错误")
		return
	}
	c.mu.Lock()
	changed := false
	if body.Host != "" && body.Host != c.cfg.ServerHost {
		c.cfg.ServerHost = strings.TrimSpace(body.Host)
		changed = true
	}
	if body.PanelPort > 0 && body.PanelPort != c.cfg.PanelPort {
		c.cfg.PanelPort = body.PanelPort
		changed = true
	}
	if body.ControlPort > 0 && body.ControlPort != c.cfg.ControlPort {
		c.cfg.ControlPort = body.ControlPort
		changed = true
	}
	if changed {
		c.cfg.Token = ""
		c.cfg.Pin = ""
		c.cfg.Username = ""
		c.connected = false
		c.active = map[int]bool{}
		c.regErr = map[int]string{}
	}
	cfg := c.cfg
	cc := c.conn
	c.mu.Unlock()
	if changed && cc != nil {
		cc.close()
	}
	if err := cfg.Save(c.cfgPath); err != nil {
		lwErr(w, 500, "保存配置失败: "+err.Error())
		return
	}
	if changed {
		c.logf("服务器地址已修改，请重新登录")
		c.signalWake()
	}
	lwOK(w, c.state())
}

func (c *Core) handleReconnect(w http.ResponseWriter, r *http.Request) {
	c.mu.Lock()
	cc := c.conn
	c.mu.Unlock()
	if cc != nil {
		cc.close()
	}
	c.signalWake()
	lwOK(w, map[string]any{"ok": true})
}

func (c *Core) handleAutoStart(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Enabled bool `json:"enabled"`
	}
	if err := ldecode(r, &body); err != nil {
		lwErr(w, 400, "请求格式错误")
		return
	}
	if err := c.setAutoStart(body.Enabled); err != nil {
		lwErr(w, 500, err.Error())
		return
	}
	lwOK(w, map[string]any{"auto_start": body.Enabled})
}

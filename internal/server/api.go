package server

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"cyanlink/internal/auth"
	"cyanlink/internal/proto"
)

// ===== 通用响应 =====

type envelope struct {
	OK    bool   `json:"ok"`
	Error string `json:"error,omitempty"`
	Data  any    `json:"data,omitempty"`
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeOK(w http.ResponseWriter, data any) {
	writeJSON(w, http.StatusOK, envelope{OK: true, Data: data})
}

func writeErr(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, envelope{OK: false, Error: msg})
}

func decodeBody(r *http.Request, dst any) error {
	defer r.Body.Close()
	dec := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 64*1024))
	return dec.Decode(dst)
}

// ===== 鉴权 =====

func (s *Server) sessionUser(r *http.Request) *User {
	c, err := r.Cookie(CookieName)
	if err != nil || c.Value == "" {
		return nil
	}
	u, ok := s.parseSession(c.Value)
	if !ok {
		return nil
	}
	return u
}

func (s *Server) bearerUser(r *http.Request) *User {
	h := r.Header.Get("Authorization")
	const p = "Bearer "
	if !strings.HasPrefix(h, p) {
		return nil
	}
	tok, _ := s.tokens.Lookup(strings.TrimSpace(h[len(p):]))
	if tok == nil {
		return nil
	}
	u := s.users.Get(tok.User)
	if u == nil || u.Disabled {
		return nil
	}
	return u
}

func csrfOK(r *http.Request) bool {
	return r.Header.Get("X-Requested-With") == "CyanLink"
}

func sameOrigin(r *http.Request) bool {
	o := r.Header.Get("Origin")
	if o == "" {
		return true
	}
	u, err := url.Parse(o)
	if err != nil {
		return false
	}
	return u.Host == r.Host
}

// requireAuth 允许 cookie 会话或 Bearer 令牌；浏览器写操作强制同源 + 自定义头。
func (s *Server) requireAuth(w http.ResponseWriter, r *http.Request) (*User, bool) {
	if u := s.sessionUser(r); u != nil {
		if r.Method != http.MethodGet && !(csrfOK(r) && sameOrigin(r)) {
			writeErr(w, http.StatusForbidden, "请求被拒绝：缺少同源凭据")
			return nil, false
		}
		return u, false
	}
	if u := s.bearerUser(r); u != nil {
		return u, true
	}
	writeErr(w, http.StatusUnauthorized, "请先登录")
	return nil, false
}

func (s *Server) requireAdmin(w http.ResponseWriter, r *http.Request) (*User, bool) {
	u, viaBearer := s.requireAuth(w, r)
	if u == nil {
		return nil, false
	}
	if !u.IsAdmin() {
		writeErr(w, http.StatusForbidden, "需要管理员权限")
		return nil, false
	}
	return u, viaBearer
}

// ===== 公开信息 =====

func (s *Server) apiInfo(w http.ResponseWriter, r *http.Request) {
	writeOK(w, map[string]any{
		"name":    s.Cfg.Name,
		"version": s.Version,
		"uptime":  s.Uptime(),
	})
}

// ===== 账号密码登录（挑战-应答） =====

func fakeSalt(username string) string {
	sum := sha256.Sum256([]byte("cyanlink-fake-salt|" + username))
	return hex.EncodeToString(sum[:16])
}

func (s *Server) apiChallenge(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Username string `json:"username"`
	}
	if err := decodeBody(r, &body); err != nil {
		writeErr(w, 400, "请求格式错误")
		return
	}
	body.Username = strings.TrimSpace(body.Username)
	if body.Username == "" {
		writeErr(w, 400, "请输入用户名")
		return
	}
	ip := clientIP(r)
	if !s.allowRate("challenge:"+ip, 40, time.Minute) {
		writeErr(w, 429, "请求过于频繁，请稍后再试")
		return
	}
	u := s.users.Get(body.Username)
	salt, iter := fakeSalt(body.Username), auth.DefaultIter
	if u != nil && !u.Disabled && u.Verifier != "" {
		salt, iter = u.Salt, u.Iter
	}
	nonce := s.addChallenge(body.Username)
	writeOK(w, map[string]any{
		"salt":       salt,
		"iter":       iter,
		"nonce":      nonce,
		"expires_in": 120,
	})
}

func (s *Server) apiLogin(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Username string `json:"username"`
		Nonce    string `json:"nonce"`
		Proof    string `json:"proof"`
	}
	if err := decodeBody(r, &body); err != nil {
		writeErr(w, 400, "请求格式错误")
		return
	}
	ip := clientIP(r)
	if blocked, wait := s.loginBlocked(ip); blocked {
		writeErr(w, 429, fmt.Sprintf("尝试过于频繁，请 %d 秒后再试", wait))
		return
	}
	uname, ok := s.takeChallenge(body.Nonce)
	if !ok || uname != body.Username {
		writeErr(w, 401, "登录已过期，请重试")
		return
	}
	u := s.users.Get(body.Username)
	if u == nil || u.Disabled || u.Verifier == "" {
		s.recordLoginFail(ip)
		writeErr(w, 401, "用户名或密码错误")
		return
	}
	want := auth.Proof(u.Verifier, body.Nonce)
	if want == "" || !auth.Equal(want, body.Proof) {
		s.recordLoginFail(ip)
		writeErr(w, 401, "用户名或密码错误")
		return
	}
	s.clearLoginFails(ip)
	http.SetCookie(w, &http.Cookie{
		Name:     CookieName,
		Value:    s.signSession(u.Username),
		Path:     "/",
		MaxAge:   7 * 24 * 3600,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
	})
	writeOK(w, map[string]any{"username": u.Username, "role": u.Role})
}

func (s *Server) apiLogout(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name:     CookieName,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
	})
	writeOK(w, map[string]any{})
}

func (s *Server) apiMe(w http.ResponseWriter, r *http.Request) {
	u := s.sessionUser(r)
	if u == nil {
		writeErr(w, 401, "未登录")
		return
	}
	writeOK(w, map[string]any{"username": u.Username, "role": u.Role})
}

// ===== 设备授权（浏览器登录启动器） =====

func (s *Server) apiDeviceStart(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ClientName string `json:"client_name"`
		OS         string `json:"os"`
	}
	if err := decodeBody(r, &body); err != nil {
		writeErr(w, 400, "请求格式错误")
		return
	}
	ip := clientIP(r)
	if !s.allowRate("device-start:"+ip, 20, time.Minute) {
		writeErr(w, 429, "请求过于频繁，请稍后再试")
		return
	}
	name := strings.TrimSpace(body.ClientName)
	if name == "" {
		name = "未知设备"
	}
	if len(name) > 64 {
		name = name[:64]
	}
	dc := s.devices.start(name, ip)
	writeOK(w, map[string]any{
		"device_code": dc.DeviceCode,
		"user_code":   dc.UserCode,
		"verify_url":  s.verifyURL(dc.UserCode),
		"expires_in":  int(deviceTTL.Seconds()),
		"interval":    2,
	})
}

func (s *Server) apiDevicePoll(w http.ResponseWriter, r *http.Request) {
	var body struct {
		DeviceCode string `json:"device_code"`
	}
	if err := decodeBody(r, &body); err != nil {
		writeErr(w, 400, "请求格式错误")
		return
	}
	dc := s.devices.byDeviceCode(body.DeviceCode)
	if dc == nil {
		writeOK(w, map[string]any{"status": "expired"})
		return
	}
	switch dc.Status {
	case "pending":
		writeOK(w, map[string]any{"status": "pending", "interval": 2})
	case "denied":
		writeOK(w, map[string]any{"status": "denied"})
	case "approved":
		user := s.users.Get(dc.User)
		if user == nil || user.Disabled {
			writeOK(w, map[string]any{"status": "denied", "error": "账号不可用"})
			return
		}
		token, _, err := s.devices.setTokenIfEmpty(body.DeviceCode, func() (string, string, error) {
			plain, t, err := s.tokens.Create(dc.User, dc.ClientName)
			if err != nil {
				return "", "", err
			}
			return plain, t.ID, nil
		})
		if err != nil {
			writeErr(w, 500, "生成登录凭证失败")
			return
		}
		writeOK(w, map[string]any{
			"status":       "approved",
			"token":        token,
			"pin":          s.Pin,
			"username":     dc.User,
			"host":         s.Cfg.PublicHost,
			"control_port": s.Cfg.ControlPort,
			"panel_port":   s.Cfg.PanelPort,
			"public_host":  s.Cfg.PublicHost,
			"port_range":   s.Cfg.PortRange,
		})
	default:
		writeOK(w, map[string]any{"status": dc.Status})
	}
}

func (s *Server) apiDeviceInfo(w http.ResponseWriter, r *http.Request) {
	u, _ := s.requireAuth(w, r)
	if u == nil {
		return
	}
	var body struct {
		UserCode string `json:"user_code"`
	}
	if err := decodeBody(r, &body); err != nil {
		writeErr(w, 400, "请求格式错误")
		return
	}
	dc := s.devices.byUserCode(strings.ToUpper(strings.TrimSpace(body.UserCode)))
	if dc == nil {
		writeErr(w, 404, "授权码不存在或已过期，请回到启动器重新发起登录")
		return
	}
	writeOK(w, map[string]any{
		"client_name": dc.ClientName,
		"client_ip":   dc.ClientIP,
		"created":     dc.Created.Unix(),
		"expires_in":  int(time.Until(dc.Expires).Seconds()),
		"status":      dc.Status,
	})
}

func (s *Server) apiDeviceApprove(w http.ResponseWriter, r *http.Request) {
	u, _ := s.requireAuth(w, r)
	if u == nil {
		return
	}
	var body struct {
		UserCode string `json:"user_code"`
		Allow    bool   `json:"allow"`
	}
	if err := decodeBody(r, &body); err != nil {
		writeErr(w, 400, "请求格式错误")
		return
	}
	code := strings.ToUpper(strings.TrimSpace(body.UserCode))
	dc := s.devices.byUserCode(code)
	if dc == nil {
		writeErr(w, 404, "授权码不存在或已过期")
		return
	}
	if !body.Allow {
		if _, err := s.devices.deny(code, u.Username); err != nil {
			writeErr(w, 400, err.Error())
			return
		}
		writeOK(w, map[string]any{"status": "denied"})
		return
	}
	plain, tok, err := s.tokens.Create(u.Username, dc.ClientName)
	if err != nil {
		writeErr(w, 500, "生成登录凭证失败")
		return
	}
	if _, err := s.devices.approve(code, u.Username, plain, tok.ID); err != nil {
		_ = s.tokens.Revoke(tok.ID)
		writeErr(w, 400, err.Error())
		return
	}
	s.Log.Printf("设备授权通过: %s 用户=%s", dc.ClientName, u.Username)
	writeOK(w, map[string]any{"status": "approved"})
}

// ===== 面板数据 =====

func (s *Server) apiDashboard(w http.ResponseWriter, r *http.Request) {
	u, _ := s.requireAuth(w, r)
	if u == nil {
		return
	}
	filter := u.Username
	if u.IsAdmin() {
		filter = ""
	}
	writeOK(w, map[string]any{
		"tunnels": s.tunnels.List(filter),
		"me":      map[string]any{"username": u.Username, "role": u.Role},
		"server": map[string]any{
			"name":           s.Cfg.Name,
			"version":        s.Version,
			"uptime":         s.Uptime(),
			"rss_mb":         rssMB(),
			"online_clients": s.OnlineClients(),
			"port_range":     s.Cfg.PortRange,
			"panel_url":      s.panelBaseURL(),
			"public_host":    s.Cfg.PublicHost,
			"tokens":         s.tokens.Count(),
			"users":          s.users.Count(),
		},
	})
}

// ===== 端口 =====

func (s *Server) apiPortsCheck(w http.ResponseWriter, r *http.Request) {
	u, _ := s.requireAuth(w, r)
	if u == nil {
		return
	}
	var body struct {
		Port int `json:"port"`
	}
	if err := decodeBody(r, &body); err != nil {
		writeErr(w, 400, "请求格式错误")
		return
	}
	lo, hi := s.Cfg.PortRange[0], s.Cfg.PortRange[1]
	if body.Port < lo || body.Port > hi {
		writeErr(w, 400, fmt.Sprintf("公网端口必须在 %d~%d 之间", lo, hi))
		return
	}
	ok, reason := s.tunnels.CheckPort(body.Port)
	writeOK(w, map[string]any{"port": body.Port, "available": ok, "reason": reason})
}

func (s *Server) apiPortsAuto(w http.ResponseWriter, r *http.Request) {
	u, _ := s.requireAuth(w, r)
	if u == nil {
		return
	}
	port, err := s.tunnels.AutoPort()
	if err != nil {
		writeErr(w, 503, err.Error())
		return
	}
	writeOK(w, map[string]any{"port": port})
}

func (s *Server) apiTunnelClose(w http.ResponseWriter, r *http.Request) {
	u, viaBearer := s.requireAuth(w, r)
	if u == nil {
		return
	}
	_ = viaBearer
	var body struct {
		Port int `json:"port"`
	}
	if err := decodeBody(r, &body); err != nil {
		writeErr(w, 400, "请求格式错误")
		return
	}
	t := s.tunnels.Get(body.Port)
	if t == nil {
		writeErr(w, 404, "该端口上没有正在运行的穿透")
		return
	}
	if !u.IsAdmin() && t.User != u.Username {
		writeErr(w, 403, "无权操作别人的穿透")
		return
	}
	s.tunnels.Close(body.Port)
	if t.Session != nil {
		_ = t.Session.send(&proto.Msg{Type: proto.TypeUnregister, RemotePort: body.Port})
	}
	writeOK(w, map[string]any{"closed": body.Port})
}

// ===== 账号自助 =====

func validSalt(s string) bool {
	b, err := hex.DecodeString(s)
	return err == nil && len(b) == 16
}

func validVerifier(s string) bool {
	b, err := hex.DecodeString(s)
	return err == nil && len(b) == 32
}

func (s *Server) apiAccountPassword(w http.ResponseWriter, r *http.Request) {
	u, _ := s.requireAuth(w, r)
	if u == nil {
		return
	}
	var body struct {
		Nonce     string `json:"nonce"`
		Proof     string `json:"proof"`
		Salt      string `json:"salt"`
		Verifier  string `json:"verifier"`
		Iter      int    `json:"iter"`
	}
	if err := decodeBody(r, &body); err != nil {
		writeErr(w, 400, "请求格式错误")
		return
	}
	uname, ok := s.takeChallenge(body.Nonce)
	if !ok || uname != u.Username {
		writeErr(w, 401, "验证已过期，请重试")
		return
	}
	if !auth.Equal(auth.Proof(u.Verifier, body.Nonce), body.Proof) {
		writeErr(w, 401, "原密码不正确")
		return
	}
	if !validSalt(body.Salt) || !validVerifier(body.Verifier) {
		writeErr(w, 400, "新密码数据格式错误")
		return
	}
	iter := body.Iter
	if iter <= 0 {
		iter = auth.DefaultIter
	}
	if err := s.users.SetPassword(u.Username, body.Salt, body.Verifier, iter); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	s.Log.Printf("用户 %s 修改了密码", u.Username)
	writeOK(w, map[string]any{"changed": true})
}

// ===== 管理员 =====

func (s *Server) apiAdminUsers(w http.ResponseWriter, r *http.Request) {
	u, _ := s.requireAdmin(w, r)
	if u == nil {
		return
	}
	list := s.users.List()
	out := make([]map[string]any, 0, len(list))
	for _, x := range list {
		out = append(out, x.Public())
	}
	writeOK(w, map[string]any{"users": out})
}

func (s *Server) apiAdminCreateUser(w http.ResponseWriter, r *http.Request) {
	u, _ := s.requireAdmin(w, r)
	if u == nil {
		return
	}
	var body struct {
		Username string `json:"username"`
		Role     string `json:"role"`
		Salt     string `json:"salt"`
		Verifier string `json:"verifier"`
		Iter     int    `json:"iter"`
	}
	if err := decodeBody(r, &body); err != nil {
		writeErr(w, 400, "请求格式错误")
		return
	}
	body.Username = strings.TrimSpace(body.Username)
	if !validSalt(body.Salt) || !validVerifier(body.Verifier) {
		writeErr(w, 400, "密码数据格式错误")
		return
	}
	if _, err := s.users.Create(body.Username, body.Role, body.Salt, body.Verifier, body.Iter); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	s.Log.Printf("管理员 %s 创建了用户 %s", u.Username, body.Username)
	writeOK(w, map[string]any{"created": body.Username})
}

func (s *Server) apiAdminResetPassword(w http.ResponseWriter, r *http.Request) {
	u, _ := s.requireAdmin(w, r)
	if u == nil {
		return
	}
	var body struct {
		Username string `json:"username"`
		Salt     string `json:"salt"`
		Verifier string `json:"verifier"`
		Iter     int    `json:"iter"`
	}
	if err := decodeBody(r, &body); err != nil {
		writeErr(w, 400, "请求格式错误")
		return
	}
	if !validSalt(body.Salt) || !validVerifier(body.Verifier) {
		writeErr(w, 400, "密码数据格式错误")
		return
	}
	if s.users.Get(body.Username) == nil {
		writeErr(w, 404, "用户不存在")
		return
	}
	if err := s.users.SetPassword(body.Username, body.Salt, body.Verifier, body.Iter); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	s.tokens.RevokeByUser(body.Username)
	s.dropUserSessions(body.Username)
	s.Log.Printf("管理员 %s 重置了用户 %s 的密码", u.Username, body.Username)
	writeOK(w, map[string]any{"reset": body.Username})
}

func (s *Server) apiAdminSetDisabled(w http.ResponseWriter, r *http.Request) {
	u, _ := s.requireAdmin(w, r)
	if u == nil {
		return
	}
	var body struct {
		Username string `json:"username"`
		Disabled bool   `json:"disabled"`
	}
	if err := decodeBody(r, &body); err != nil {
		writeErr(w, 400, "请求格式错误")
		return
	}
	target := s.users.Get(body.Username)
	if target == nil {
		writeErr(w, 404, "用户不存在")
		return
	}
	if body.Username == u.Username {
		writeErr(w, 400, "不能禁用自己")
		return
	}
	if body.Disabled && target.IsAdmin() && s.users.AdminCount() <= 1 {
		writeErr(w, 400, "至少要保留一个可用的管理员")
		return
	}
	if err := s.users.SetDisabled(body.Username, body.Disabled); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if body.Disabled {
		s.tokens.RevokeByUser(body.Username)
		s.dropUserSessions(body.Username)
	}
	writeOK(w, map[string]any{"username": body.Username, "disabled": body.Disabled})
}

func (s *Server) apiAdminDeleteUser(w http.ResponseWriter, r *http.Request) {
	u, _ := s.requireAdmin(w, r)
	if u == nil {
		return
	}
	name := r.PathValue("name")
	if name == u.Username {
		writeErr(w, 400, "不能删除自己")
		return
	}
	target := s.users.Get(name)
	if target == nil {
		writeErr(w, 404, "用户不存在")
		return
	}
	if target.IsAdmin() && s.users.AdminCount() <= 1 {
		writeErr(w, 400, "至少要保留一个可用的管理员")
		return
	}
	if err := s.users.Delete(name); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	s.tokens.RevokeByUser(name)
	s.dropUserSessions(name)
	writeOK(w, map[string]any{"deleted": name})
}

func (s *Server) apiAdminTokens(w http.ResponseWriter, r *http.Request) {
	u, _ := s.requireAdmin(w, r)
	if u == nil {
		return
	}
	out := make([]map[string]any, 0, 16)
	for _, t := range s.tokens.ListAll() {
		out = append(out, map[string]any{
			"id":        t.ID,
			"user":      t.User,
			"name":      t.Name,
			"created":   t.Created,
			"last_used": t.LastUsed,
			"expires":   t.Expires,
		})
	}
	writeOK(w, map[string]any{"tokens": out})
}

func (s *Server) apiAdminRevokeToken(w http.ResponseWriter, r *http.Request) {
	u, _ := s.requireAdmin(w, r)
	if u == nil {
		return
	}
	var body struct {
		ID string `json:"id"`
	}
	if err := decodeBody(r, &body); err != nil {
		writeErr(w, 400, "请求格式错误")
		return
	}
	if err := s.tokens.Revoke(body.ID); err != nil {
		writeErr(w, 404, err.Error())
		return
	}
	writeOK(w, map[string]any{"revoked": body.ID})
}

// dropUserSessions 强制下线某用户的所有控制连接。
func (s *Server) dropUserSessions(user string) {
	s.sessMu.Lock()
	var victims []*ClientSession
	for _, c := range s.sessions {
		if c.User == user {
			victims = append(victims, c)
		}
	}
	s.sessMu.Unlock()
	for _, c := range victims {
		c.close()
	}
}

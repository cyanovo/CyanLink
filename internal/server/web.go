package server

import (
	"embed"
	"net/http"
	"strings"
)

//go:embed web
var webFS embed.FS

func (s *Server) routes() http.Handler {
	mux := http.NewServeMux()

	// 面板静态资源与 SPA 入口（/、/device、/admin 等都由前端路由处理）
	mux.HandleFunc("GET /", s.handleIndex)
	mux.HandleFunc("GET /app.js", s.assetHandler("app.js", "application/javascript; charset=utf-8"))
	mux.HandleFunc("GET /app.css", s.assetHandler("app.css", "text/css; charset=utf-8"))
	mux.HandleFunc("GET /crypto.js", s.assetHandler("crypto.js", "application/javascript; charset=utf-8"))
	mux.HandleFunc("GET /favicon.svg", s.assetHandler("favicon.svg", "image/svg+xml"))

	// 公开接口
	mux.HandleFunc("GET /api/info", s.apiInfo)
	mux.HandleFunc("POST /api/auth/challenge", s.apiChallenge)
	mux.HandleFunc("POST /api/auth/login", s.apiLogin)
	mux.HandleFunc("POST /api/auth/logout", s.apiLogout)
	mux.HandleFunc("GET /api/me", s.apiMe)
	mux.HandleFunc("POST /api/device/start", s.apiDeviceStart)
	mux.HandleFunc("POST /api/device/poll", s.apiDevicePoll)

	// 需要登录（会话或设备令牌）
	mux.HandleFunc("POST /api/device/info", s.apiDeviceInfo)
	mux.HandleFunc("POST /api/device/approve", s.apiDeviceApprove)
	mux.HandleFunc("GET /api/dashboard", s.apiDashboard)
	mux.HandleFunc("POST /api/ports/check", s.apiPortsCheck)
	mux.HandleFunc("POST /api/ports/auto", s.apiPortsAuto)
	mux.HandleFunc("POST /api/tunnels/close", s.apiTunnelClose)
	mux.HandleFunc("POST /api/account/password", s.apiAccountPassword)

	// 管理员
	mux.HandleFunc("GET /api/admin/users", s.apiAdminUsers)
	mux.HandleFunc("POST /api/admin/users", s.apiAdminCreateUser)
	mux.HandleFunc("POST /api/admin/users/password", s.apiAdminResetPassword)
	mux.HandleFunc("POST /api/admin/users/disabled", s.apiAdminSetDisabled)
	mux.HandleFunc("DELETE /api/admin/users/{name}", s.apiAdminDeleteUser)
	mux.HandleFunc("GET /api/admin/tokens", s.apiAdminTokens)
	mux.HandleFunc("POST /api/admin/tokens/revoke", s.apiAdminRevokeToken)

	return securityHeaders(mux)
}

func (s *Server) handleIndex(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, "/api/") {
		writeErr(w, http.StatusNotFound, "接口不存在")
		return
	}
	data, err := webFS.ReadFile("web/index.html")
	if err != nil {
		http.Error(w, "面板资源缺失", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(data)
}

func (s *Server) assetHandler(name, ctype string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		data, err := webFS.ReadFile("web/" + name)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", ctype)
		w.Header().Set("Cache-Control", "no-cache")
		_, _ = w.Write(data)
	}
}

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Content-Security-Policy",
			"default-src 'self'; img-src 'self' data:; style-src 'self'; script-src 'self'; connect-src 'self'; base-uri 'none'; frame-ancestors 'none'")
		next.ServeHTTP(w, r)
	})
}

package server

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"cyanlink/internal/auth"
)

// ===== 配置 =====

// Config 服务端配置，来自 JSON 配置文件。
type Config struct {
	// PanelPort 面板 HTTP 端口（浏览器访问）。
	PanelPort int `json:"panel_port"`
	// ControlPort 客户端控制/数据连接端口（TLS）。
	ControlPort int `json:"control_port"`
	// PortRange 允许分配的穿透端口范围 [起, 止]（闭区间）。
	PortRange [2]int `json:"port_range"`
	// DataDir 数据目录（用户、令牌、证书、cookie 密钥）。
	DataDir string `json:"data_dir"`
	// PublicHost 对外展示用的主机名/IP，用来拼公网地址。
	PublicHost string `json:"public_host"`
	// Name 服务名称，显示在面板上。
	Name string `json:"name"`
	// TokenTTL 客户端令牌有效期（天），默认 90。
	TokenTTL int `json:"token_ttl_days"`
	// BindPanel 面板监听地址，默认 0.0.0.0。
	BindPanel string `json:"bind_panel"`
	// BindControl 控制端口监听地址，默认 0.0.0.0。
	BindControl string `json:"bind_control"`
}

// DefaultConfig 返回一份可直接用的默认配置。
func DefaultConfig() Config {
	return Config{
		PanelPort:   80,
		ControlPort: 7000,
		PortRange:   [2]int{9000, 9999},
		DataDir:     "/var/lib/cyanlink",
		PublicHost:  "127.0.0.1",
		Name:        "CyanLink",
		TokenTTL:    90,
		BindPanel:   "0.0.0.0",
		BindControl: "0.0.0.0",
	}
}

// LoadConfig 从文件读取配置；字段缺失用默认值补齐。
func LoadConfig(path string) (Config, error) {
	cfg := DefaultConfig()
	data, err := os.ReadFile(path)
	if err != nil {
		return cfg, err
	}
	if err := json.Unmarshal(data, &cfg); err != nil {
		return cfg, fmt.Errorf("配置文件格式错误: %w", err)
	}
	return cfg.Normalize(), nil
}

// Normalize 修正非法/缺失值。
func (c Config) Normalize() Config {
	d := DefaultConfig()
	if c.PanelPort <= 0 || c.PanelPort > 65535 {
		c.PanelPort = d.PanelPort
	}
	if c.ControlPort <= 0 || c.ControlPort > 65535 {
		c.ControlPort = d.ControlPort
	}
	if c.PortRange[0] < 1 || c.PortRange[1] > 65535 || c.PortRange[0] > c.PortRange[1] {
		c.PortRange = d.PortRange
	}
	if c.DataDir == "" {
		c.DataDir = d.DataDir
	}
	if c.PublicHost == "" {
		c.PublicHost = d.PublicHost
	}
	if c.Name == "" {
		c.Name = d.Name
	}
	if c.TokenTTL <= 0 {
		c.TokenTTL = d.TokenTTL
	}
	if c.BindPanel == "" {
		c.BindPanel = d.BindPanel
	}
	if c.BindControl == "" {
		c.BindControl = d.BindControl
	}
	return c
}

// ===== 用户 =====

// User 一个账号。只保存 verifier，不保存密码。
type User struct {
	Username string `json:"username"`
	Role     string `json:"role"` // admin | user
	Salt     string `json:"salt"`
	Verifier string `json:"verifier"`
	Iter     int    `json:"iter"`
	Created  int64  `json:"created"`
	Disabled bool   `json:"disabled"`
}

// IsAdmin 是否为管理员。
func (u *User) IsAdmin() bool { return u.Role == "admin" }

// Public 返回可安全下发给前端的字段。
func (u *User) Public() map[string]any {
	return map[string]any{
		"username": u.Username,
		"role":     u.Role,
		"created":  u.Created,
		"disabled": u.Disabled,
	}
}

type usersFile struct {
	Users []*User `json:"users"`
}

// UserStore 用户存储，JSON 文件 + 全量原子写，规模很小（个人/小团队）。
type UserStore struct {
	mu    sync.RWMutex
	path  string
	users map[string]*User
}

// NewUserStore 从磁盘加载用户表。
func NewUserStore(path string) (*UserStore, error) {
	s := &UserStore{path: path, users: map[string]*User{}}
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return s, nil
		}
		return nil, err
	}
	var f usersFile
	if err := json.Unmarshal(data, &f); err != nil {
		return nil, fmt.Errorf("用户表格式错误: %w", err)
	}
	for _, u := range f.Users {
		if u == nil || u.Username == "" {
			continue
		}
		if u.Role == "" {
			u.Role = "user"
		}
		if u.Iter <= 0 {
			u.Iter = auth.DefaultIter
		}
		s.users[u.Username] = u
	}
	return s, nil
}

func (s *UserStore) saveLocked() error {
	f := usersFile{}
	for _, u := range s.users {
		f.Users = append(f.Users, u)
	}
	sort.Slice(f.Users, func(i, j int) bool { return f.Users[i].Created < f.Users[j].Created })
	data, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return err
	}
	return atomicWrite(s.path, data, 0o600)
}

// Get 按用户名取用户。
func (s *UserStore) Get(name string) *User {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.users[name]
}

// Count 用户数。
func (s *UserStore) Count() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.users)
}

// Empty 是否还没有任何账号。
func (s *UserStore) Empty() bool { return s.Count() == 0 }

// List 返回所有用户（只读快照）。
func (s *UserStore) List() []*User {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]*User, 0, len(s.users))
	for _, u := range s.users {
		cp := *u
		out = append(out, &cp)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Created < out[j].Created })
	return out
}

// Create 新建用户。verifierHex/saltHex 由客户端算好传上来。
func (s *UserStore) Create(username, role, saltHex, verifierHex string, iter int) (*User, error) {
	if !validUsername(username) {
		return nil, fmt.Errorf("用户名需为 2~32 位字母、数字或下划线")
	}
	if role != "admin" && role != "user" {
		return nil, fmt.Errorf("角色只能是 admin 或 user")
	}
	if iter <= 0 {
		iter = auth.DefaultIter
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.users[username]; ok {
		return nil, fmt.Errorf("用户名已存在")
	}
	u := &User{Username: username, Role: role, Salt: saltHex, Verifier: verifierHex, Iter: iter, Created: time.Now().Unix()}
	s.users[username] = u
	if err := s.saveLocked(); err != nil {
		delete(s.users, username)
		return nil, err
	}
	return u, nil
}

// SetPassword 更新 verifier。
func (s *UserStore) SetPassword(username, saltHex, verifierHex string, iter int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	u, ok := s.users[username]
	if !ok {
		return fmt.Errorf("用户不存在")
	}
	u.Salt = saltHex
	u.Verifier = verifierHex
	if iter > 0 {
		u.Iter = iter
	}
	return s.saveLocked()
}

// SetDisabled 启用/禁用。
func (s *UserStore) SetDisabled(username string, disabled bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	u, ok := s.users[username]
	if !ok {
		return fmt.Errorf("用户不存在")
	}
	u.Disabled = disabled
	return s.saveLocked()
}

// Delete 删除用户。
func (s *UserStore) Delete(username string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.users[username]; !ok {
		return fmt.Errorf("用户不存在")
	}
	delete(s.users, username)
	return s.saveLocked()
}

// AdminCount 管理员数量（防止把最后一个管理员删掉/降级）。
func (s *UserStore) AdminCount() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	n := 0
	for _, u := range s.users {
		if u.Role == "admin" && !u.Disabled {
			n++
		}
	}
	return n
}

func validUsername(s string) bool {
	if len(s) < 2 || len(s) > 32 {
		return false
	}
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-' {
			continue
		}
		return false
	}
	return true
}

// ===== 客户端令牌 =====

// Token 客户端登录凭证。磁盘上只存哈希。
type Token struct {
	ID       string `json:"id"`
	Hash     string `json:"hash"`
	User     string `json:"user"`
	Name     string `json:"name"`
	Created  int64  `json:"created"`
	LastUsed int64  `json:"last_used"`
	Expires  int64  `json:"expires"`
}

type tokensFile struct {
	Tokens []*Token `json:"tokens"`
}

// TokenStore 令牌存储。
type TokenStore struct {
	mu     sync.RWMutex
	path   string
	tokens map[string]*Token // key: ID
	ttl    int
}

// NewTokenStore 加载令牌表。
func NewTokenStore(path string, ttlDays int) (*TokenStore, error) {
	s := &TokenStore{path: path, tokens: map[string]*Token{}, ttl: ttlDays}
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return s, nil
		}
		return nil, err
	}
	var f tokensFile
	if err := json.Unmarshal(data, &f); err != nil {
		return nil, fmt.Errorf("令牌表格式错误: %w", err)
	}
	now := time.Now().Unix()
	for _, t := range f.Tokens {
		if t == nil || t.ID == "" {
			continue
		}
		if t.Expires > 0 && t.Expires < now {
			continue // 过期的不加载
		}
		s.tokens[t.ID] = t
	}
	return s, nil
}

func (s *TokenStore) saveLocked() error {
	f := tokensFile{}
	for _, t := range s.tokens {
		f.Tokens = append(f.Tokens, t)
	}
	sort.Slice(f.Tokens, func(i, j int) bool { return f.Tokens[i].Created < f.Tokens[j].Created })
	data, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return err
	}
	return atomicWrite(s.path, data, 0o600)
}

// Create 生成新令牌，返回明文（仅此一次）与记录。
func (s *TokenStore) Create(user, name string) (string, *Token, error) {
	plain := auth.RandToken(32)
	now := time.Now().Unix()
	t := &Token{
		ID:      auth.RandHex(8),
		Hash:    auth.HashToken(plain),
		User:    user,
		Name:    name,
		Created: now,
		LastUsed: now,
		Expires: now + int64(s.ttl)*86400,
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.tokens[t.ID] = t
	if err := s.saveLocked(); err != nil {
		delete(s.tokens, t.ID)
		return "", nil, err
	}
	cp := *t
	return plain, &cp, nil
}

// Lookup 用明文令牌换用户；同时刷新 last_used（只在内存，定期落盘）。
func (s *TokenStore) Lookup(plain string) (*Token, *User) {
	if plain == "" {
		return nil, nil
	}
	h := auth.HashToken(plain)
	now := time.Now().Unix()
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, t := range s.tokens {
		if auth.Equal(t.Hash, h) {
			if t.Expires > 0 && t.Expires < now {
				return nil, nil
			}
			t.LastUsed = now
			cp := *t
			return &cp, nil
		}
	}
	return nil, nil
}

// ListByUser 某用户的令牌。
func (s *TokenStore) ListByUser(user string) []*Token {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []*Token
	for _, t := range s.tokens {
		if t.User == user {
			cp := *t
			out = append(out, &cp)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Created > out[j].Created })
	return out
}

// ListAll 所有令牌（管理员）。
func (s *TokenStore) ListAll() []*Token {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []*Token
	for _, t := range s.tokens {
		cp := *t
		out = append(out, &cp)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Created > out[j].Created })
	return out
}

// Revoke 吊销。
func (s *TokenStore) Revoke(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.tokens[id]; !ok {
		return fmt.Errorf("令牌不存在")
	}
	delete(s.tokens, id)
	return s.saveLocked()
}

// RevokeByUser 吊销某用户全部令牌。
func (s *TokenStore) RevokeByUser(user string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, t := range s.tokens {
		if t.User == user {
			delete(s.tokens, id)
		}
	}
	_ = s.saveLocked()
}

// Flush 把内存里的 last_used 落盘（退出/定时调用）。
func (s *TokenStore) Flush() {
	s.mu.Lock()
	defer s.mu.Unlock()
	_ = s.saveLocked()
}

// Count 有效令牌数。
func (s *TokenStore) Count() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.tokens)
}

// ===== 通用 =====

// atomicWrite 先写临时文件再 rename，避免半截文件。
func atomicWrite(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name)
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(name, perm); err != nil {
		return err
	}
	return os.Rename(name, path)
}

package server

import (
	"fmt"
	"sync"
	"time"

	"cyanlink/internal/auth"
)

// deviceCode 一次"浏览器登录设备"的授权请求。
type deviceCode struct {
	DeviceCode string    // 客户端持有的秘密码
	UserCode   string    // 用户看到的 8 位码
	ClientName string    // 客户端名字（DESKTOP-XXX）
	ClientIP   string    // 客户端出口 IP
	Created    time.Time
	Expires    time.Time
	Status     string // pending | approved | denied
	User       string // 批准者
	Token      string // 批准后生成的明文令牌（内存里保留到过期，允许客户端轮询重取）
	TokenID    string
}

type deviceStore struct {
	mu       sync.Mutex
	byDevice map[string]*deviceCode
	byUser   map[string]*deviceCode
}

func newDeviceStore() *deviceStore {
	return &deviceStore{byDevice: map[string]*deviceCode{}, byUser: map[string]*deviceCode{}}
}

const deviceTTL = 5 * time.Minute

// start 创建一次授权请求。
func (d *deviceStore) start(name, ip string) *deviceCode {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.cleanupLocked()
	dc := &deviceCode{
		DeviceCode: auth.RandToken(32),
		UserCode:   auth.UserCode(),
		ClientName: name,
		ClientIP:   ip,
		Created:    time.Now(),
		Expires:    time.Now().Add(deviceTTL),
		Status:     "pending",
	}
	d.byDevice[dc.DeviceCode] = dc
	d.byUser[dc.UserCode] = dc
	cp := *dc
	return &cp
}

func (d *deviceStore) cleanupLocked() {
	now := time.Now()
	for k, dc := range d.byDevice {
		if now.After(dc.Expires) {
			delete(d.byDevice, k)
			delete(d.byUser, dc.UserCode)
		}
	}
}

func (d *deviceStore) byDeviceCode(code string) *deviceCode {
	d.mu.Lock()
	defer d.mu.Unlock()
	dc, ok := d.byDevice[code]
	if !ok || time.Now().After(dc.Expires) {
		return nil
	}
	cp := *dc
	return &cp
}

func (d *deviceStore) byUserCode(code string) *deviceCode {
	d.mu.Lock()
	defer d.mu.Unlock()
	dc, ok := d.byUser[code]
	if !ok || time.Now().After(dc.Expires) {
		return nil
	}
	cp := *dc
	return &cp
}

// approve 用户批准；token 由调用方生成后回填。
func (d *deviceStore) approve(userCode, user, token, tokenID string) (*deviceCode, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	dc, ok := d.byUser[userCode]
	if !ok || time.Now().After(dc.Expires) {
		return nil, fmt.Errorf("授权码不存在或已过期")
	}
	if dc.Status == "approved" {
		cp := *dc
		return &cp, nil
	}
	dc.Status = "approved"
	dc.User = user
	dc.Token = token
	dc.TokenID = tokenID
	cp := *dc
	return &cp, nil
}

// deny 用户拒绝。
func (d *deviceStore) deny(userCode, user string) (*deviceCode, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	dc, ok := d.byUser[userCode]
	if !ok {
		return nil, fmt.Errorf("授权码不存在或已过期")
	}
	dc.Status = "denied"
	dc.User = user
	cp := *dc
	return &cp, nil
}

// setTokenIfEmpty 在并发轮询下只生成一次令牌。
func (d *deviceStore) setTokenIfEmpty(deviceCode string, gen func() (string, string, error)) (string, string, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	dc, ok := d.byDevice[deviceCode]
	if !ok {
		return "", "", fmt.Errorf("device code 不存在")
	}
	if dc.Token != "" {
		return dc.Token, dc.TokenID, nil
	}
	tok, id, err := gen()
	if err != nil {
		return "", "", err
	}
	dc.Token = tok
	dc.TokenID = id
	return tok, id, nil
}

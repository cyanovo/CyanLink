// Package auth 提供 CyanLink 用到的密码学原语：
//   - PBKDF2-HMAC-SHA256（浏览器端与 Go 端必须完全一致，见 web/crypto.js）
//   - 基于 verifier 的挑战-应答登录证明
//   - 随机串 / 口令码 / 常量时间比较
//
// 设计要点：密码本身从不上传。浏览器用 PBKDF2 把密码变成 32 字节 verifier，
// 服务器只保存 verifier（等价于口令，泄露即失守，接受该折衷并见 docs/安全说明）。
package auth

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"fmt"
)

// DefaultIter PBKDF2 迭代次数。浏览器纯 JS 实现单次约 0.3~1s（依机器而定），
// 登录/改密各一次，可以接受；提高会明显拖慢低端机。
const DefaultIter = 60000

// PBKDF2 按 RFC 2898 实现，Hash=HMAC-SHA256。
func PBKDF2(password, salt []byte, iter, keyLen int) []byte {
	if iter < 1 {
		iter = 1
	}
	hLen := sha256.Size
	blocks := (keyLen + hLen - 1) / hLen
	out := make([]byte, 0, blocks*hLen)
	for block := 1; block <= blocks; block++ {
		mac := hmac.New(sha256.New, password)
		mac.Write(salt)
		mac.Write([]byte{byte(block >> 24), byte(block >> 16), byte(block >> 8), byte(block)})
		u := mac.Sum(nil)
		t := make([]byte, len(u))
		copy(t, u)
		for i := 1; i < iter; i++ {
			mac = hmac.New(sha256.New, password)
			mac.Write(u)
			u = mac.Sum(nil)
			for j := range t {
				t[j] ^= u[j]
			}
		}
		out = append(out, t...)
	}
	return out[:keyLen]
}

// Verifier 由密码 + 盐派生，输出 32 字节、hex 编码。
func Verifier(password, saltHex string, iter int) string {
	salt, err := hex.DecodeString(saltHex)
	if err != nil {
		return ""
	}
	return hex.EncodeToString(PBKDF2([]byte(password), salt, iter, 32))
}

// Proof 用 verifier 对 nonce 做 HMAC-SHA256，hex 输出。
// 服务端与浏览器端（web/crypto.js 的同名函数）必须逐字节一致。
func Proof(verifierHex, nonce string) string {
	v, err := hex.DecodeString(verifierHex)
	if err != nil {
		return ""
	}
	m := hmac.New(sha256.New, v)
	m.Write([]byte(nonce))
	return hex.EncodeToString(m.Sum(nil))
}

// RandHex 返回 n 字节随机数的 hex（长度 2n）。
func RandHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic("crypto/rand 不可用: " + err.Error())
	}
	return hex.EncodeToString(b)
}

// RandToken 返回 n 字节随机数的 base64url（无填充），用于 API token。
func RandToken(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic("crypto/rand 不可用: " + err.Error())
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

// UserCode 生成给用户看/输入的设备码：8 位，去掉易混淆的 0O1IL。
func UserCode() string {
	const alphabet = "ABCDEFGHJKMNPQRSTUVWXYZ23456789"
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		panic("crypto/rand 不可用: " + err.Error())
	}
	for i := range b {
		b[i] = alphabet[int(b[i])%len(alphabet)]
	}
	return string(b)
}

// HashToken 保存 token 时只存哈希，数据库泄露也无法直接复用到连接上。
func HashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// Equal 常量时间比较两个 hex 串。
func Equal(a, b string) bool {
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

// CheckPort 判断端口号是否合法。
func CheckPort(p int) error {
	if p < 1 || p > 65535 {
		return fmt.Errorf("端口号必须在 1~65535 之间")
	}
	return nil
}

// MaskToken 只保留 token 首尾，用于日志/展示。
func MaskToken(t string) string {
	if len(t) <= 10 {
		return "***"
	}
	return t[:6] + "…" + t[len(t)-4:]
}

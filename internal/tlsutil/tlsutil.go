// Package tlsutil 负责 CyanLink 传输层 TLS：
// 服务端首次启动生成自签 ECDSA 证书，客户端用证书指纹（pin）做校验，
// 避免依赖域名/CA，同时保证隧道流量是加密的。
package tlsutil

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net"
	"os"
	"time"
)

// Pin 返回证书 DER 的 sha256 hex，客户端拿它做证书固定。
func Pin(certDER []byte) string {
	sum := sha256.Sum256(certDER)
	return hex.EncodeToString(sum[:])
}

// LoadOrCreate 读取 cert/key PEM；不存在则生成自签证书并写盘。
// 返回服务端证书对象与指纹。
func LoadOrCreate(certPath, keyPath string) (tls.Certificate, string, error) {
	if certPath != "" && keyPath != "" {
		if _, err := os.Stat(certPath); err == nil {
			if _, err2 := os.Stat(keyPath); err2 == nil {
				cert, err := tls.LoadX509KeyPair(certPath, keyPath)
				if err == nil && len(cert.Certificate) > 0 {
					return cert, Pin(cert.Certificate[0]), nil
				}
			}
		}
	}
	certPEM, keyPEM, der, err := GenerateSelfSigned()
	if err != nil {
		return tls.Certificate{}, "", err
	}
	cert, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		return tls.Certificate{}, "", err
	}
	if certPath != "" && keyPath != "" {
		if err := os.WriteFile(certPath, certPEM, 0o600); err != nil {
			return tls.Certificate{}, "", err
		}
		if err := os.WriteFile(keyPath, keyPEM, 0o600); err != nil {
			return tls.Certificate{}, "", err
		}
	}
	return cert, Pin(der), nil
}

// GenerateSelfSigned 生成 ECDSA P-256 自签证书（含常用名字，10 年有效）。
// 注意：证书本身不校验主机名，真正起作用的是客户端 pin。
func GenerateSelfSigned() (certPEM, keyPEM, der []byte, err error) {
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, nil, err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return nil, nil, nil, err
	}
	now := time.Now()
	tmpl := &x509.Certificate{
		SerialNumber: serial,
		Subject: pkix.Name{
			Organization: []string{"CyanLink"},
			CommonName:   "cyanlink-server",
		},
		NotBefore:             now.Add(-1 * time.Hour),
		NotAfter:              now.AddDate(10, 0, 0),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment | x509.KeyUsageCertSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		IsCA:                  true,
		DNSNames:              []string{"cyanlink", "localhost"},
		IPAddresses:           []net.IP{net.ParseIP("127.0.0.1"), net.ParseIP("::1")},
	}
	derCert, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
	if err != nil {
		return nil, nil, nil, err
	}
	keyDER, err := x509.MarshalECPrivateKey(priv)
	if err != nil {
		return nil, nil, nil, err
	}
	certPEM = pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: derCert})
	keyPEM = pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
	return certPEM, keyPEM, derCert, nil
}

// Server 构造服务端 TLS 配置，要求 TLS1.2+。
func Server(cert tls.Certificate) *tls.Config {
	return &tls.Config{
		Certificates: []tls.Certificate{cert},
		MinVersion:   tls.VersionTLS12,
	}
}

// Client 构造客户端 TLS 配置：跳过 CA 校验，改为固定证书指纹。
// pin 为空则拒绝连接（不允许裸奔）。
func Client(pin string) (*tls.Config, error) {
	if pin == "" {
		return nil, errors.New("缺少服务器证书指纹（pin），请先登录")
	}
	return &tls.Config{
		MinVersion:         tls.VersionTLS12,
		InsecureSkipVerify: true, // 用下面的指纹校验替代 CA 链
		VerifyPeerCertificate: func(rawCerts [][]byte, _ [][]*x509.Certificate) error {
			if len(rawCerts) == 0 {
				return errors.New("服务器没有提供证书")
			}
			got := Pin(rawCerts[0])
			if got != pin {
				return fmt.Errorf("服务器证书指纹不匹配（期望 %s…，实际 %s…）", short(pin), short(got))
			}
			return nil
		},
	}, nil
}

func short(s string) string {
	if len(s) > 16 {
		return s[:16]
	}
	return s
}

package proto

import (
	"fmt"
	"net"
	"regexp"
	"strings"
)

var dnsLabel = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?$`)

type PublicAddress struct {
	HTTPS bool   `json:"https,omitempty"`
	Host  string `json:"public_name,omitempty"`
}

func (a PublicAddress) Valid() bool {
	if a.Host == "" {
		return true
	}
	if !a.HTTPS || len(a.Host) > 253 {
		return false
	}
	if net.ParseIP(a.Host) != nil {
		return true
	}
	for _, label := range strings.Split(a.Host, ".") {
		if !dnsLabel.MatchString(label) {
			return false
		}
	}
	return true
}

func (a PublicAddress) URL(fallback string, port int) string {
	scheme := "http"
	if a.HTTPS {
		scheme = "https"
	}
	if a.Host != "" {
		fallback = a.Host
	}
	return scheme + "://" + net.JoinHostPort(fallback, fmt.Sprint(port))
}

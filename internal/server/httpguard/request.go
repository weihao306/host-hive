// Package httpguard contains request checks shared by HTTP feature modules.
package httpguard

import (
	"net"
	"net/http"
	"net/url"
	"strings"

	"github.com/gin-gonic/gin"
)

// SameOrigin rejects missing origins and compares against the configured proxy host.
func SameOrigin(c *gin.Context) bool {
	origin := c.GetHeader("Origin")
	if origin == "" {
		return false
	}
	parsed, err := url.Parse(origin)
	if err != nil || parsed.Host == "" {
		return false
	}
	host := c.Request.Host
	if forwarded := c.GetHeader("X-Forwarded-Host"); forwarded != "" {
		host = strings.TrimSpace(strings.Split(forwarded, ",")[0])
	}
	return strings.EqualFold(parsed.Host, host)
}

// RequireSameOrigin 是写接口的同源检查：不通过时用 AbortWithStatusJSON 写出
// 403「request origin rejected」并返回 false，调用方直接返回。用 Abort 是为了让
// 同一个检查既能用于处理器，也能用于中间件（见 files/file_channel.go）。
// 检查逻辑仍由 SameOrigin 提供，这里只负责「检查失败就回答客户端」。
func RequireSameOrigin(c *gin.Context) bool {
	if SameOrigin(c) {
		return true
	}
	c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "request origin rejected"})
	return false
}

// Loopback checks the TCP peer rather than forwarded client headers.
func Loopback(remoteAddr string) bool {
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		return false
	}
	ip := net.ParseIP(strings.Trim(host, "[]"))
	return ip != nil && ip.IsLoopback()
}

// Secure accepts TLS termination headers only from a loopback reverse proxy.
func Secure(c *gin.Context) bool {
	return c.Request.TLS != nil || Loopback(c.Request.RemoteAddr) && strings.EqualFold(c.GetHeader("X-Forwarded-Proto"), "https")
}

func Bearer(c *gin.Context) string {
	parts := strings.Fields(c.GetHeader("Authorization"))
	if len(parts) == 2 && strings.EqualFold(parts[0], "Bearer") {
		return parts[1]
	}
	return ""
}

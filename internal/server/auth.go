package server

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
)

const authCookieName = "host_hive_session"
const authSessionLifetime = 12 * time.Hour

// API 未认证时返回 401；页面请求则重定向到登录页，见 requirePageAuth。
func (s *Server) requireAPIAuth() gin.HandlerFunc {
	return func(c *gin.Context) {
		if s.validRequestSession(c) {
			c.Next()
			return
		}
		c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "authentication required"})
	}
}

func (s *Server) requirePageAuth() gin.HandlerFunc {
	return func(c *gin.Context) {
		if s.validRequestSession(c) {
			c.Next()
			return
		}
		c.Redirect(http.StatusSeeOther, "/login")
		c.Abort()
	}
}

func (s *Server) validRequestSession(c *gin.Context) bool {
	cookie, err := c.Cookie(authCookieName)
	if err != nil {
		return false
	}
	username, ok := s.store.SessionUsername(c.Request.Context(), cookie)
	if ok {
		c.Set("username", username)
	}
	return ok
}

func (s *Server) login(c *gin.Context) {
	if !sameOriginRequest(c) {
		c.JSON(http.StatusForbidden, gin.H{"error": "request origin rejected"})
		return
	}
	var request struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if c.ShouldBindJSON(&request) != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request"})
		return
	}
	if s.store.Authenticate(c.Request.Context(), request.Username, request.Password) != nil {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "invalid username or password"})
		return
	}
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "could not create session"})
		return
	}
	id := hex.EncodeToString(raw)
	expires := time.Now().Add(authSessionLifetime)
	if err := s.store.CreateSession(c.Request.Context(), id, expires); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "could not create session"})
		return
	}
	http.SetCookie(c.Writer, &http.Cookie{Name: authCookieName, Value: id, Path: "/", HttpOnly: true, Secure: requestIsHTTPS(c), SameSite: http.SameSiteLaxMode, Expires: expires, MaxAge: int(authSessionLifetime.Seconds())})
	c.JSON(http.StatusOK, gin.H{"status": "ok"})
}

func (s *Server) authStatus(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{"username": c.GetString("username")})
}

// 反向代理终止 TLS 时依赖 X-Forwarded-Proto 判断是否设置 Secure Cookie。
func requestIsHTTPS(c *gin.Context) bool {
	return c.Request.TLS != nil || strings.EqualFold(c.GetHeader("X-Forwarded-Proto"), "https")
}

func (s *Server) logout(c *gin.Context) {
	if !sameOriginRequest(c) {
		c.JSON(http.StatusForbidden, gin.H{"error": "request origin rejected"})
		return
	}
	if cookie, err := c.Cookie(authCookieName); err == nil {
		_ = s.store.DeleteSession(c.Request.Context(), cookie)
	}
	http.SetCookie(c.Writer, &http.Cookie{Name: authCookieName, Value: "", Path: "/", HttpOnly: true, Secure: requestIsHTTPS(c), SameSite: http.SameSiteLaxMode, MaxAge: -1})
	c.JSON(http.StatusOK, gin.H{"status": "ok"})
}

func (s *Server) changeCredentials(c *gin.Context) {
	if !sameOriginRequest(c) {
		c.JSON(http.StatusForbidden, gin.H{"error": "request origin rejected"})
		return
	}
	var request struct {
		Username        string `json:"username"`
		CurrentPassword string `json:"current_password"`
		NewUsername     string `json:"new_username"`
		NewPassword     string `json:"new_password"`
	}
	if c.ShouldBindJSON(&request) != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request"})
		return
	}
	if request.Username != c.GetString("username") {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "current username is incorrect"})
		return
	}
	if err := s.store.Authenticate(c.Request.Context(), request.Username, request.CurrentPassword); err != nil {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "current password is incorrect"})
		return
	}
	if err := validateCredentials(request.NewUsername, request.NewPassword); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if err := s.store.ChangeAuth(context.Background(), request.NewUsername, request.NewPassword); err != nil {
		if strings.Contains(err.Error(), "UNIQUE constraint failed") {
			c.JSON(http.StatusConflict, gin.H{"error": "username already exists"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": "could not update credentials"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "ok"})
}

// sameOriginRequest 比对 Origin 与 Host（或代理转发的 X-Forwarded-Host）来拦截跨站写请求。
// 缺少 Origin 的请求一律拒绝，因此写操作需要走同源页面或带 Origin 的客户端。
func sameOriginRequest(c *gin.Context) bool {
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

func validateCredentials(username, password string) error {
	if len(username) != 8 || len(password) != 16 {
		return fmt.Errorf("username must be 8 and password 16 ASCII letters or digits")
	}
	for _, value := range []string{username, password} {
		for _, char := range value {
			if !(char >= 'a' && char <= 'z' || char >= 'A' && char <= 'Z' || char >= '0' && char <= '9') {
				return fmt.Errorf("credentials may contain only ASCII letters and digits")
			}
		}
	}
	return nil
}

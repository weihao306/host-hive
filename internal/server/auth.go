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

// requireDocsAuth 保护 /swagger 下的 API 文档：文档枚举了全部接口，与会话页面一样要求登录。
// 未认证时只有文档页入口跳转 /login，doc.json 和静态资源返回 401 JSON，
// 否则浏览器发起的 XHR 会跟随重定向拿到 HTML，Swagger UI 只会报出难以理解的解析错误。
func (s *Server) requireDocsAuth() gin.HandlerFunc {
	return func(c *gin.Context) {
		if s.validRequestSession(c) {
			c.Next()
			return
		}
		switch c.Request.URL.Path {
		case "/swagger", "/swagger/", "/swagger/index.html":
			c.Redirect(http.StatusSeeOther, "/login")
		default:
			c.JSON(http.StatusUnauthorized, gin.H{"error": "authentication required"})
		}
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

// login 管理员登录。
//
// @Summary 管理员登录
// @Description 使用管理员用户名和密码登录，成功后通过 Set-Cookie 下发 HttpOnly 会话 Cookie
// @Description host_hive_session（SameSite=Lax，有效期 12 小时；HTTPS 下带 Secure）。
// @Description 请求必须携带与 Host 一致的 Origin，缺少或不匹配时返回 403。
// @Description 首次启动时生成的用户名和密码只向 stdout 输出一次，遗失后可用 host-hive auth reset 重置。
// @Tags 认证
// @Accept json
// @Produce json
// @Param body body loginRequest true "管理员用户名和密码"
// @Success 200 {object} apiStatus "登录成功并下发会话 Cookie"
// @Failure 400 {object} apiError "请求体不是合法 JSON"
// @Failure 401 {object} apiError "用户名或密码错误"
// @Failure 403 {object} apiError "Origin 缺失或与 Host 不一致"
// @Failure 500 {object} apiError "无法创建会话"
// @Router /api/auth/login [post]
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

// authStatus 返回当前会话的管理员用户名。
//
// @Summary 获取当前登录用户名
// @Description 返回会话 Cookie 对应的管理员用户名，用于页面右上角和设置页展示。需要管理员会话。
// @Tags 认证
// @Produce json
// @Success 200 {object} authStatusResponse
// @Failure 401 {object} apiError "未登录或会话已过期"
// @Router /api/auth [get]
func (s *Server) authStatus(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{"username": c.GetString("username")})
}

// 反向代理终止 TLS 时依赖 X-Forwarded-Proto 判断是否设置 Secure Cookie。
func requestIsHTTPS(c *gin.Context) bool {
	return c.Request.TLS != nil || strings.EqualFold(c.GetHeader("X-Forwarded-Proto"), "https")
}

// logout 注销当前会话。
//
// @Summary 注销当前会话
// @Description 删除会话记录并清空会话 Cookie，之后页面请求会跳转 /login。需要管理员会话，
// @Description 并要求携带与 Host 一致的 Origin。
// @Tags 认证
// @Produce json
// @Success 200 {object} apiStatus
// @Failure 401 {object} apiError "未登录或会话已过期"
// @Failure 403 {object} apiError "Origin 缺失或与 Host 不一致"
// @Router /api/auth/logout [post]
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

// changeCredentials 验证当前身份后修改管理员用户名和密码。
//
// @Summary 修改管理员用户名和密码
// @Description 先用 username 和 current_password 验证当前身份，再写入新凭据；成功后注销全部已有会话，
// @Description 需要用新凭据重新登录。新用户名须为 8 位、新密码须为 16 位，且只能包含 ASCII 字母和数字。
// @Description PUT 与 POST 行为完全一致，保留 POST 是为兼容既有客户端。请求必须携带与 Host 一致的 Origin。
// @Tags 认证
// @Accept json
// @Produce json
// @Param body body changeCredentialsRequest true "当前凭据与新凭据"
// @Success 200 {object} apiStatus
// @Failure 400 {object} apiError "请求体格式错误，或新用户名/密码长度与字符集不符合要求"
// @Failure 401 {object} apiError "当前用户名或密码不正确"
// @Failure 403 {object} apiError "Origin 缺失或与 Host 不一致"
// @Failure 409 {object} apiError "新用户名已存在"
// @Failure 500 {object} apiError "无法更新凭证"
// @Router /api/auth/credentials [put]
// @Router /api/auth/credentials [post]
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

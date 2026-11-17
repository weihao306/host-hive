package websites

import (
	"strings"

	websiteops "host-hive/internal/system/website"
	"host-hive/pkg/types"
)

// normalizeWebsiteSettings 清理「代理配置」分区提交的设置：字符串字段去掉首尾空白，
// 列表字段去掉空白条目、统一大小写并去重，认证账号的明文密码替换为 $apr1$ 哈希，
// 明文密码与密码文件路径都不保存。其余非法取值由 websiteops.ValidateWebsite 统一报错。
// current 是站点已保存的设置，用于在账号未重新输入密码时沿用现有哈希，新建站点为 nil。
// 入参为 nil 时返回 nil，保留「不修改站点能力」的语义。
func normalizeWebsiteSettings(input, current *types.WebsiteSettings) (*types.WebsiteSettings, error) {
	if input == nil {
		return nil, nil
	}
	settings := &types.WebsiteSettings{
		Cache: types.WebsiteCacheSettings{
			Enabled:          input.Cache.Enabled,
			Key:              strings.TrimSpace(input.Cache.Key),
			ZoneSize:         strings.TrimSpace(input.Cache.ZoneSize),
			MaxSize:          strings.TrimSpace(input.Cache.MaxSize),
			Inactive:         strings.TrimSpace(input.Cache.Inactive),
			Valid:            strings.TrimSpace(input.Cache.Valid),
			Path:             strings.TrimSpace(input.Cache.Path),
			IgnoreHeaders:    normalizeWebsiteIgnoreHeaders(input.Cache.IgnoreHeaders),
			StaticExtensions: normalizeWebsiteTokens(input.Cache.StaticExtensions, strings.ToLower),
			StaticExpires:    strings.TrimSpace(input.Cache.StaticExpires),
		},
		Gzip: types.WebsiteGzipSettings{
			Enabled:   input.Gzip.Enabled,
			Level:     input.Gzip.Level,
			MinLength: strings.TrimSpace(input.Gzip.MinLength),
			Types:     normalizeWebsiteTokens(input.Gzip.Types, strings.ToLower),
		},
		Access: types.WebsiteAccessSettings{
			Deny:  normalizeWebsiteTokens(input.Access.Deny, strings.TrimSpace),
			Allow: normalizeWebsiteTokens(input.Access.Allow, strings.TrimSpace),
		},
		Auth: types.WebsiteAuthSettings{
			Enabled: input.Auth.Enabled,
			Realm:   strings.TrimSpace(input.Auth.Realm),
		},
		WebSocket: types.WebsiteWebSocketSettings{
			Enabled:     input.WebSocket.Enabled,
			ReadTimeout: input.WebSocket.ReadTimeout,
			SendTimeout: input.WebSocket.SendTimeout,
		},
	}
	users, err := normalizeWebsiteAuthUsers(input.Auth.Users, current)
	if err != nil {
		return nil, err
	}
	settings.Auth.Users = users
	return settings, nil
}

// normalizeWebsiteIgnoreHeaders 把待忽略的响应头规范化为 Nginx 接受的写法（set-cookie ->
// Set-Cookie）并去重；白名单外的取值原样保留，由校验环节报出明确错误。
func normalizeWebsiteIgnoreHeaders(values []string) []string {
	result := make([]string, 0, len(values))
	seen := map[string]bool{}
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		if canonical, ok := websiteops.CanonicalWebsiteIgnoreHeader(value); ok {
			value = canonical
		}
		if seen[strings.ToLower(value)] {
			continue
		}
		seen[strings.ToLower(value)] = true
		result = append(result, value)
	}
	return result
}

// normalizeWebsiteTokens 清理一个字符串列表：逐项去掉首尾空白并套用 normalize（如转小写），
// 丢弃空条目并按原顺序去重；先做规范化再去重，因此 " CSS " 与 "css" 只保留一项。
func normalizeWebsiteTokens(values []string, normalize func(string) string) []string {
	result := make([]string, 0, len(values))
	seen := map[string]bool{}
	for _, value := range values {
		value = strings.TrimSpace(normalize(strings.TrimSpace(value)))
		if value == "" || seen[value] {
			continue
		}
		seen[value] = true
		result = append(result, value)
	}
	return result
}

// normalizeWebsiteAuthUsers 清理认证账号：用户名去掉首尾空白，空用户名直接丢弃，
// 明文密码就地哈希为 $apr1$ 后清空。既没有明文密码也没有有效哈希时，按用户名从已保存的
// 设置中沿用现有哈希；仍然找不到时留空，由校验环节提示「尚未设置密码」。
func normalizeWebsiteAuthUsers(users []types.WebsiteAuthUser, current *types.WebsiteSettings) ([]types.WebsiteAuthUser, error) {
	result := make([]types.WebsiteAuthUser, 0, len(users))
	for _, user := range users {
		username := strings.TrimSpace(user.Username)
		if username == "" {
			continue
		}
		normalized := types.WebsiteAuthUser{Username: username}
		switch {
		case user.Password != "":
			hash, err := websiteops.GenerateAPR1(user.Password)
			if err != nil {
				return nil, err
			}
			normalized.Hash = hash
		case websiteops.ValidAPR1Hash(user.Hash):
			normalized.Hash = user.Hash
		default:
			normalized.Hash = existingWebsiteAuthHash(current, username)
		}
		result = append(result, normalized)
	}
	return result, nil
}

// existingWebsiteAuthHash 返回已保存设置中同名账号的密码哈希；current 为空或账号不存在时返回空串。
func existingWebsiteAuthHash(current *types.WebsiteSettings, username string) string {
	if current == nil {
		return ""
	}
	for _, user := range current.Auth.Users {
		if user.Username == username {
			return user.Hash
		}
	}
	return ""
}

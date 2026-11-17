package websites

import (
	"strings"
	"testing"

	websiteops "host-hive/internal/system/website"
	"host-hive/pkg/types"
)

func TestNormalizeWebsiteSettingsInput(t *testing.T) {
	settings, err := normalizeWebsiteSettings(nil, nil)
	if err != nil || settings != nil {
		t.Fatalf("nil input = %#v, %v", settings, err)
	}

	current := &types.WebsiteSettings{Auth: types.WebsiteAuthSettings{Enabled: true, Users: []types.WebsiteAuthUser{
		{Username: "ops", Hash: savedAPR1Hash},
		{Username: "gone", Hash: "$apr1$zzzzzzzz$9999999999999999999999"},
	}}}
	input := &types.WebsiteSettings{
		Cache: types.WebsiteCacheSettings{
			Enabled: true, Key: "  $scheme$request_uri  ", ZoneSize: " 20m ", MaxSize: "2g ",
			Inactive: "30m", Valid: " 1h ", Path: " /srv/cache/app ",
			IgnoreHeaders:    []string{" set-cookie ", "Set-Cookie", "CACHE-CONTROL", ""},
			StaticExtensions: []string{" CSS ", "css", "js", ""},
			StaticExpires:    "30d",
		},
		Gzip:   types.WebsiteGzipSettings{Enabled: true, Level: 6, MinLength: " 2k ", Types: []string{" TEXT/CSS ", "text/css", ""}},
		Access: types.WebsiteAccessSettings{Deny: []string{" 203.0.113.7 ", "203.0.113.7"}, Allow: []string{" 192.0.2.0/24 "}},
		Auth: types.WebsiteAuthSettings{
			Enabled: true, Realm: "  Ops  ", FilePath: "/etc/nginx/conf.d/evil.htpasswd",
			Users: []types.WebsiteAuthUser{
				{Username: " dev ", Password: "secret-1"},
				{Username: "ops"},
				{Username: "  ", Password: "ignored"},
			},
		},
		WebSocket: types.WebsiteWebSocketSettings{Enabled: true, ReadTimeout: 120, SendTimeout: 90},
	}
	got, err := normalizeWebsiteSettings(input, current)
	if err != nil {
		t.Fatalf("normalize: %v", err)
	}
	if got.Cache.Key != "$scheme$request_uri" || got.Cache.ZoneSize != "20m" || got.Cache.MaxSize != "2g" ||
		got.Cache.Valid != "1h" || got.Cache.Path != "/srv/cache/app" || got.Gzip.MinLength != "2k" || got.Auth.Realm != "Ops" {
		t.Fatalf("cache/gzip/auth strings = %#v", got)
	}
	if strings.Join(got.Cache.IgnoreHeaders, ",") != "Set-Cookie,Cache-Control" {
		t.Fatalf("ignore headers = %#v", got.Cache.IgnoreHeaders)
	}
	if strings.Join(got.Cache.StaticExtensions, ",") != "css,js" {
		t.Fatalf("static extensions = %#v", got.Cache.StaticExtensions)
	}
	if strings.Join(got.Gzip.Types, ",") != "text/css" {
		t.Fatalf("gzip types = %#v", got.Gzip.Types)
	}
	if strings.Join(got.Access.Deny, ",") != "203.0.113.7" || strings.Join(got.Access.Allow, ",") != "192.0.2.0/24" {
		t.Fatalf("access = %#v", got.Access)
	}
	// 密码文件路径由节点解析，调用方指定的值一律丢弃。
	if got.Auth.FilePath != "" {
		t.Fatalf("auth file path = %q", got.Auth.FilePath)
	}
	if len(got.Auth.Users) != 2 {
		t.Fatalf("auth users = %#v", got.Auth.Users)
	}
	dev, ops := got.Auth.Users[0], got.Auth.Users[1]
	if dev.Username != "dev" || dev.Password != "" || !strings.HasPrefix(dev.Hash, "$apr1$") || dev.Hash == savedAPR1Hash {
		t.Fatalf("dev user = %#v", dev)
	}
	// 未重新输入密码的账号沿用已保存的哈希。
	if ops.Username != "ops" || ops.Hash != savedAPR1Hash || ops.Password != "" {
		t.Fatalf("ops user = %#v", ops)
	}
	// 明文密码哈希后与原口令一致。
	if websiteops.HashAPR1("secret-1", dev.Hash[len("$apr1$"):len("$apr1$")+8]) != dev.Hash {
		t.Fatalf("dev hash does not verify: %q", dev.Hash)
	}

	// 提交对象表示整体替换：current 中不再出现的账号被丢弃。
	if len(got.Auth.Users) != 2 || got.Auth.Users[0].Username != "dev" {
		t.Fatalf("users after replace = %#v", got.Auth.Users)
	}

	// 新建站点没有 current，既无明文密码又无哈希时留空，由校验环节报错。
	fresh, err := normalizeWebsiteSettings(&types.WebsiteSettings{Auth: types.WebsiteAuthSettings{
		Enabled: true, Users: []types.WebsiteAuthUser{{Username: "ops"}},
	}}, nil)
	if err != nil {
		t.Fatalf("normalize fresh: %v", err)
	}
	if fresh.Auth.Users[0].Hash != "" {
		t.Fatalf("fresh hash = %q", fresh.Auth.Users[0].Hash)
	}
	// 外来的无效哈希不被接受，回落到沿用已保存的哈希（找不到则留空）。
	stale, err := normalizeWebsiteSettings(&types.WebsiteSettings{Auth: types.WebsiteAuthSettings{
		Enabled: true, Users: []types.WebsiteAuthUser{{Username: "ops", Hash: "not-a-hash"}},
	}}, current)
	if err != nil {
		t.Fatalf("normalize stale: %v", err)
	}
	if stale.Auth.Users[0].Hash != savedAPR1Hash {
		t.Fatalf("stale hash = %q", stale.Auth.Users[0].Hash)
	}
}

const savedAPR1Hash = "$apr1$abcdefgh$0123456789012345678901"

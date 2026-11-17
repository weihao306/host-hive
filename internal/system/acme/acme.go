//go:build linux

package acme

import (
	"context"
)

// AcmeManager 执行节点上的 acme.sh 操作。Runner 与 ShRunner 注入便于测试：
// Runner 执行外部命令，ShRunner 执行带环境变量的 shell 片段（在线安装使用）。
// Home 留空时自动检测（/root/.acme.sh、$HOME/.acme.sh 或 PATH 中的 acme.sh）。
type AcmeManager struct {
	Home     string
	Runner   func(ctx context.Context, name string, args ...string) ([]byte, error)
	ShRunner func(ctx context.Context, env []string, script string) ([]byte, error)
}

const (
	// acmeChallengeWebroot 是 http-auto 验证写入 challenge location 的默认根目录，
	// 由签发任务创建并由 Nginx 直接静态服务。
	acmeChallengeWebroot = "/var/www/acme-challenge"
	// acmeDefaultStandalonePort 是 standalone 模式临时监听的端口。
	acmeDefaultStandalonePort = 80
	// acmeCronMinute/acmeCronHour 是安装时写入的续期 cron 时间（每天 00:32）。
	acmeCronMinute = "32"
	acmeCronHour   = "0"
)

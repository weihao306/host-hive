package agent

import (
	"context"
	"fmt"
	"net/http"

	websiteops "host-hive/internal/system/website"
	"host-hive/pkg/types"
)

// probeAgentWebsites 读取控制中心下发的网站代理目标，在 Agent 本机探测连通性后上报结果。
// 探测只建立传输层连接（TCP 或 UNIX Socket），不发送应用层请求；节点没有网站时不发起上报。
func probeAgentWebsites(ctx context.Context, client *http.Client, base, credential string) error {
	var response struct {
		Websites []types.Website `json:"websites"`
	}
	if err := getAgentJSON(ctx, client, base+"/api/agent/websites", credential, &response); err != nil {
		return fmt.Errorf("fetch website targets: %w", err)
	}
	if len(response.Websites) == 0 {
		return nil
	}
	results := websiteops.ProbeWebsites(ctx, response.Websites)
	if err := postAgentJSON(ctx, client, base+"/api/agent/websites/reachability", credential, map[string]any{"results": results}, nil); err != nil {
		return fmt.Errorf("report website reachability: %w", err)
	}
	return nil
}

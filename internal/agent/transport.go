package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

// statusError 携带服务端返回的 HTTP 状态码，供调用方区分「接口尚不存在」（例如
// 旧版控制中心没有注册新的 pull channel，返回 404）与网络失败等其他错误。
type statusError struct {
	StatusCode int
	Message    string
}

func (e *statusError) Error() string { return e.Message }

func getAgentJSON(ctx context.Context, client *http.Client, endpoint, credential string, result any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+credential)
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		data, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return &statusError{StatusCode: resp.StatusCode, Message: fmt.Sprintf("server returned %s: %s", resp.Status, strings.TrimSpace(string(data)))}
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(result)
}

// postAgentJSON 在携带凭据时改用 PUT，因为心跳和任务上报接口都是 PUT。
func postAgentJSON(ctx context.Context, client *http.Client, endpoint, credential string, payload any, result any) error {
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if credential != "" {
		req.Header.Set("Authorization", "Bearer "+credential)
		req.Method = http.MethodPut
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		data, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return &statusError{StatusCode: resp.StatusCode, Message: fmt.Sprintf("server returned %s: %s", resp.Status, strings.TrimSpace(string(data)))}
	}
	if result != nil {
		if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(result); err != nil {
			return fmt.Errorf("decode server response: %w", err)
		}
	}
	return nil
}

func postTaskLog(ctx context.Context, client *http.Client, base, credential, taskID, chunk string) error {
	body, err := json.Marshal(map[string]string{"chunk": chunk})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, base+"/api/agent/tasks/"+url.PathEscape(taskID)+"/log", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+credential)
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		data, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("server returned %s: %s", resp.Status, strings.TrimSpace(string(data)))
	}
	return nil
}

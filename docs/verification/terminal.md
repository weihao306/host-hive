# Agent 终端验证

## 自动化

```bash
go test ./...
go test -race ./internal/server ./internal/storage ./cmd/command
make frontend
make frontend-check
git diff --check
```

`internal/server/terminal_test.go` 使用真实 WebSocket 验证默认拒绝 WS、管理员认证、跨源拒绝、固定用户会话建立、每节点 10 会话上限、输入输出转发、浏览器断开清理、最长时长、空闲超时和停用结束原因。存储测试验证仅元数据终态、重复结束不覆盖和重启恢复。Agent 测试验证拒绝任意用户名及连接关闭后退出。

## 一次性容器与浏览器

按 [verification.md](verification.md) 构建 Linux 二进制，仅挂载该二进制到 `almalinux:10`，使用独立临时数据库，端口发布绑定 `127.0.0.1`。隔离测试可显式开启 `--allow-insecure-agent-connections`；这不替代生产 HTTPS/WSS 配置。

1. 登录临时 Server，签发单次注册凭据。
2. 在容器内以 root 启动 Agent，使用容器回环 Server 地址和容器内临时凭据文件；不要在宿主启动 root shell。
3. 浏览器进入 Agent 终端，确认只有固定 root 下拉选项，未勾选风险确认时连接按钮不可用。
4. 确认后连接，运行 `printf TERMINAL_VERIFY_OK; id -u`，应看到标记和 UID `0`。使用 Ctrl+C、窗口 resize 和 `exit` 验证交互与退出。
5. 再次确认并连接，停用节点，断言会话结束；撤销凭据、浏览器关闭和 Agent 退出也应结束会话。
6. 检查浏览器控制台、数据库终态和容器进程。关闭浏览器并删除本次容器及临时二进制，不影响已有数据。

2026-10-29 已在 `almalinux:10`（linux/amd64）及 Chromium 完成 root 确认、真实 PTY 输入输出、UID 0、resize、shell exit、重新连接和停用断开验证；终端页面控制台无错误或警告。停用原因的并发覆盖问题由自动化回归测试覆盖。生产 TLS 反向代理部署及长时间压力测试未在本次容器流程验证。

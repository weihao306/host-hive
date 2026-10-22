# Agent 接入验证

本流程验证节点页面生成单次/批量注册凭据、Agent 首次注册、持续心跳、撤销注册凭据及 Docker Agent 接入。建议使用临时 Server 和独立数据库；不要在生产 Server 上创建测试节点或凭据。

## 凭据行为

- 页面“添加节点”可创建单次 token 或批量 token，有效期选 1 小时或 24 小时。
- 单次 token 成功注册一个节点后失效；批量 token 可注册多个节点，直至过期或管理员撤销。
- 注册 token 仅有注册权限；每个节点获得独立 agent credential。撤销注册 token 不会撤销已注册节点的心跳凭证；节点凭证需通过 `DELETE /api/agents/:id/credentials` 单独撤销。
- 明文 token 只在创建响应/弹窗中展示一次。关闭后不能重新取回。

## Docker Agent 验证

确保已经有可访问的 Server URL，以及从节点页生成的有效 token。若 Server 只监听宿主 `127.0.0.1`，容器无法访问；应把 Server 绑定在可供容器访问的专用网桥地址/端口，或用受限反向代理转发。不要使用 Docker host 网络，也不要将 token 或 Server 暴露到不可信网络。

在项目根目录构建当前 Linux 架构的同一个 `host-hive` 二进制，并启动一次性容器。将 `<server-url>`、`<token>` 替换为真实值；容器只读挂载程序，配置与根文件系统在容器删除时销毁：

```bash
mkdir -p /tmp/opencode/host-hive-agent
GOOS=linux GOARCH=amd64 CGO_ENABLED=1 go build -o /tmp/opencode/host-hive-agent/host-hive ./cmd
docker run --rm -d --name host-hive-agent-verify \
  -v /tmp/opencode/host-hive-agent/host-hive:/usr/local/bin/host-hive:ro \
  --entrypoint /usr/local/bin/host-hive \
  almalinux:10 agent --server <server-url> --token <token> --name docker-agent-verify --config /tmp/agent.json
```

该验证需要容器到 Server 的网络路由。若 AlmaLinux 镜像缺少二进制所需共享库，可使用一次性工具容器安装运行库；不要挂载 Docker socket 或宿主敏感目录。

查看日志和容器中配置权限：

```bash
docker logs host-hive-agent-verify
docker exec host-hive-agent-verify stat -c '%a %n' /tmp/agent.json
```

预期日志包含 `agent enrolled`；配置权限应为 `600`。Agent 首次采集后立即上报，之后每 30 秒上报。Server 节点列表应出现 `docker-agent-verify`，连接类型为 `agent`、状态为 `online`，详情中应有容器 Linux 发行版和 CPU/内存/磁盘指标。

停止容器：

```bash
docker rm -f host-hive-agent-verify
rm -rf /tmp/opencode/host-hive-agent
```

节点在最后一次心跳 90 秒后应显示离线。清理服务端测试数据时，只能对独立临时数据库进行清理；应用当前没有删除节点 API。若使用持久 Server，保留节点记录或在受控数据库维护流程中处理，不要直接删除生产数据。

## 页面凭据管理检查

## Agent Nginx 安装任务

仅在一次性 RedHat 系 Agent 环境验证。确认 Agent 以 root 运行，并使用已接纳节点；在节点详情点击安装并确认，页面应显示等待、执行及结果状态。Server 只允许固定的 `nginx.install`/`package_manager` 任务，安装后不启用或启动服务。验证重复任务返回冲突、停用或撤销凭证不能领取/回报任务、安装失败能显示错误；成功后节点 Nginx 状态应在下一次心跳刷新。不要对生产节点执行此验证。

在登录的节点管理页面点击“添加节点”：

1. 分别创建单次和批量凭据，确认弹窗显示一次性 token、有效期及可复制命令。
2. 刷新/关闭后，凭据列表只显示类型、到期时间和状态，不得显示 token 明文。
3. 撤销有效 token 后，状态变为“已撤销”；尝试用该 token 注册应返回 `401`。
4. 单次 token 注册一次成功后状态变为“已使用”，再次注册应返回 `401`；批量 token 可注册两台不同节点，撤销后新的注册应返回 `401`。
5. 检查浏览器控制台无 JavaScript 错误，窄屏下弹窗可滚动操作。

结束后清理浏览器会话及测试容器，确认没有遗留 agent 进程。

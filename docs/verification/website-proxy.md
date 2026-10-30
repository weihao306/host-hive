# 网站反向代理管理验证

本文件验证网站反向代理的创建、停用、删除，以及配置渲染、`nginx -t` 校验、`nginx -s reload` 和校验失败后的回滚。安装 Nginx 和回环来源限制见 [`nginx-install.md`](nginx-install.md)。

## 行为说明

网站配置由 Host Hive 进程渲染，每个网站写入独立文件 `host-hive-<域名>.conf`（域名中不适合文件名的字符替换为 `_`）。配置目录默认自动检测：解析 `nginx -V` 的 `--conf-path`/`--prefix` 找到主配置，再递归解析 `include` 指令，选择在 `http` 块内被通配符 include 的目录（优先 `conf.d`；`server` 等其它上下文中的 include 不算，无有效目录时报错）。AlmaLinux 上自动检测结果即 `/etc/nginx/conf.d`，也可用 `--nginx-config-dir` 显式覆盖。写入前执行 `nginx -t`，通过后执行 `nginx -s reload`；校验失败时恢复原有文件并返回错误，不保存网站。

Host Hive 安装 Nginx 后不会启动服务，但 `nginx -s reload` 需要运行中的 master 进程，因此验证前需要手动启动 Nginx（仅验证用）。与安装接口不同，网站接口没有回环限制，可从宿主经映射端口或 NAT 地址直接调用。

## 前置条件

- 已完成 [`nginx-install.md`](nginx-install.md)，确认 Nginx 已安装。
- Docker 容器 `host-hive-alma10` 正在运行且健康检查通过，或已取得虚拟机的 `$vm_ip` 且服务健康检查通过。
- Docker 流程中配置由容器内 root 创建，可直接读取；虚拟机流程中配置文件权限为 `0640`，读取、写入和校验都需要 `sudo`。

## Docker 验证

### 启动 Nginx

Host Hive 不会自动启动 Nginx，先在容器内手动启动：

```bash
docker exec host-hive-alma10 nginx
docker exec host-hive-alma10 pgrep -a nginx
```

### 创建网站并检查渲染

创建一个 URL 反向代理网站并记录返回的 ID：

```bash
site_id=$(curl --fail-with-body -s -X POST http://127.0.0.1:18080/api/nodes/local/websites \
  -H 'Content-Type: application/json' \
  -d '{"domain":"example.test","target_type":"url","target":"http://127.0.0.1:3000","proxy_host":"$host","rewrites":[{"from":"/old","to":"/new"}],"note":"verify"}' \
  | sed -n 's/.*"id":"\([^"]*\)".*/\1/p')
echo "$site_id"
```

预期返回 `201` 和 `site_` 前缀的 ID。检查渲染结果并确认 Nginx 校验通过：

```bash
docker exec host-hive-alma10 cat /etc/nginx/conf.d/host-hive-example.test.conf
docker exec host-hive-alma10 nginx -t
```

配置应包含 `server_name example.test;`、`rewrite /old /new last;` 和 `proxy_pass http://127.0.0.1:3000;`。在容器内用 `Host` 头请求 Nginx 80 端口验证 server 块已加载；上游未运行时应返回 `502`，而不是默认 server 的 `200`。`nginx -s reload` 是异步的，旧 worker 可能仍短暂沿用旧配置，因此断言前稍作等待：

```bash
sleep 2
docker exec host-hive-alma10 curl -s -o /dev/null -w '%{http_code}\n' -H 'Host: example.test' http://127.0.0.1/
```

### 输入校验和重复域名

验证输入校验和重复域名会返回错误且不写入配置：

```bash
curl -s -o /dev/null -w '%{http_code}\n' -X POST http://127.0.0.1:18080/api/nodes/local/websites \
  -H 'Content-Type: application/json' \
  -d '{"domain":"bad domain","target_type":"url","target":"http://127.0.0.1:3000"}'
curl -s -o /dev/null -w '%{http_code}\n' -X POST http://127.0.0.1:18080/api/nodes/local/websites \
  -H 'Content-Type: application/json' \
  -d '{"domain":"example.test","target_type":"url","target":"http://127.0.0.1:3001"}'
```

应分别返回 `400`（域名格式无效）和 `409`（域名已存在）。

### 停用网站

停用网站会从配置中移除对应 server 块但保留数据库记录：

```bash
curl --fail-with-body -s -o /dev/null -X PUT "http://127.0.0.1:18080/api/nodes/local/websites/$site_id" \
  -H 'Content-Type: application/json' \
  -d '{"domain":"example.test","target_type":"url","target":"http://127.0.0.1:3000","proxy_host":"$host","rewrites":[{"from":"/old","to":"/new"}],"note":"verify","enabled":false}'
docker exec host-hive-alma10 sh -lc 'test ! -e /etc/nginx/conf.d/host-hive-example.test.conf && echo "config file removed"'
sleep 2
docker exec host-hive-alma10 curl -s -o /dev/null -w '%{http_code}\n' -H 'Host: example.test' http://127.0.0.1/
```

停用后网站的配置文件被移除，请求不再匹配该 server 块而回到默认 server：停用前因上游未运行返回 `502`，停用后本镜像返回静态首页 `200`。

### 校验失败回滚

验证 `nginx -t` 失败时的回滚：先放入一个无效配置使校验失败，此时创建网站应返回 `500`，且已有的托管配置未被改动。对比写入前后 `host-hive-*.conf` 文件集合的哈希即可确认：

```bash
docker exec host-hive-alma10 sh -lc 'printf "this is not valid;\n" > /etc/nginx/conf.d/zz-broken.conf'
before=$(docker exec host-hive-alma10 sh -lc 'cd /etc/nginx/conf.d && sha256sum host-hive-*.conf 2>/dev/null; ls host-hive-*.conf 2>/dev/null')
curl -s -o /dev/null -w '%{http_code}\n' -X POST http://127.0.0.1:18080/api/nodes/local/websites \
  -H 'Content-Type: application/json' \
  -d '{"domain":"broken.test","target_type":"url","target":"http://127.0.0.1:3000"}'
after=$(docker exec host-hive-alma10 sh -lc 'cd /etc/nginx/conf.d && sha256sum host-hive-*.conf 2>/dev/null; ls host-hive-*.conf 2>/dev/null')
[ "$before" = "$after" ] && echo "config unchanged"
docker exec host-hive-alma10 rm -f /etc/nginx/conf.d/zz-broken.conf
```

预期返回 `500`、输出 `config unchanged`，说明校验失败后恢复了原配置且没有保存网站。

### 删除网站

最后删除网站，列表应回到空：

```bash
curl -s -o /dev/null -w '%{http_code}\n' -X DELETE "http://127.0.0.1:18080/api/nodes/local/websites/$site_id"
curl --fail -s http://127.0.0.1:18080/api/nodes/local/websites
docker exec host-hive-alma10 sh -lc 'ls /etc/nginx/conf.d/host-hive-*.conf 2>/dev/null || echo "no managed configs"'
```

删除预期返回 `204`，列表返回 `[]`，且不再有 `host-hive-*.conf` 托管配置。若网站接口返回 `422` 并提示“请先安装 Nginx”，说明 Nginx 状态检测未通过，先完成 [`nginx-install.md`](nginx-install.md) 的安装验证。

### Playwright 页面验证

用浏览器覆盖网站列表、创建、停用和删除路径，在网站接口验证之后运行（此时 Nginx 已安装并运行）：

```bash
playwright-cli open http://127.0.0.1:18080/nodes/local/websites
playwright-cli eval "JSON.stringify({nginx:document.querySelector('#nginx-state').textContent, dashboardHidden:document.querySelector('#website-dashboard').hidden, empty:!document.querySelector('#empty-state').hidden})"
playwright-cli click "#add-website"
playwright-cli fill "#domain" "ui.example.test"
playwright-cli fill "#target" "http://127.0.0.1:3000"
playwright-cli click "getByRole('button', { name: '确定' })"
playwright-cli reload
playwright-cli eval "JSON.stringify({rows:document.querySelectorAll('.website-row').length, hasSite:document.querySelector('#website-table').textContent.includes('ui.example.test')})"
```

预期 Nginx 状态为“Nginx 已安装”、网站区域可见；创建后列表包含 `ui.example.test`。切换停用、删除并确认回到空状态（用 `data-action` 定位，避免与“已停用”筛选按钮重名）：

```bash
playwright-cli click '#website-table [data-action="toggle"]'
playwright-cli reload
playwright-cli eval "document.querySelector('#website-table').textContent.includes('已停用')"
playwright-cli click '#website-table [data-action="delete"]'
playwright-cli dialog-accept
playwright-cli reload
playwright-cli eval "document.querySelector('#empty-state').hidden === false"
playwright-cli console
playwright-cli close
```

停用后应显示“已停用”，删除并确认对话框后回到空状态；`playwright-cli console` 不应有错误或资源加载失败。若没有 `playwright-cli` 或浏览器运行环境，执行上述 API 和容器断言即可，并在结果中注明跳过浏览器验证。

## 虚拟机验证

### 启动 Nginx

在虚拟机内手动启动 Nginx：

```bash
ssh "apps@$vm_ip" 'sudo systemctl start nginx'
ssh "apps@$vm_ip" 'systemctl is-active nginx; pgrep -a nginx'
```

这里用 `systemctl start` 而不是直接运行 `nginx`：虚拟机有真实的 systemd，可以验证 reload 在常规的 httpd 服务上下文下工作，并且 `start` 不会把服务设为 enabled。

### 创建网站并检查渲染

网站接口没有回环限制，可从宿主机经 NAT 地址直接调用。创建一个 URL 反向代理网站并记录返回的 ID：

```bash
site_id=$(curl --fail-with-body -sS -X POST "http://$vm_ip:18080/api/nodes/local/websites" \
  -H 'Content-Type: application/json' \
  -d '{"domain":"example.test","target_type":"url","target":"http://127.0.0.1:3000","proxy_host":"$host","rewrites":[{"from":"/old","to":"/new"}],"note":"verify"}' \
  | sed -n 's/.*"id":"\([^"]*\)".*/\1/p')
echo "$site_id"
```

预期返回 `201` 和 `site_` 前缀的 ID。检查渲染结果并确认 Nginx 校验通过。配置文件由以 root 运行的服务创建（权限 `0640`），因此虚拟机内的读取和校验也要用 `sudo`：

```bash
ssh "apps@$vm_ip" 'sudo cat /etc/nginx/conf.d/host-hive-example.test.conf'
ssh "apps@$vm_ip" 'sudo nginx -t'
```

配置应包含 `server_name example.test;`、`rewrite /old /new last;` 和 `proxy_pass http://127.0.0.1:3000;`。在虚拟机内用 `Host` 头请求 Nginx 80 端口验证 server 块已加载；上游未运行时应返回 `502`，而不是默认 server 的 `200`。`nginx -s reload` 是异步的，旧 worker 可能仍短暂沿用旧配置，因此断言前稍作等待：

```bash
sleep 2
ssh "apps@$vm_ip" 'curl -s -o /dev/null -w "%{http_code}\n" -H "Host: example.test" http://127.0.0.1/'
```

### 输入校验和重复域名

验证输入校验和重复域名会返回错误且不写入配置：

```bash
curl -s -o /dev/null -w '%{http_code}\n' -X POST "http://$vm_ip:18080/api/nodes/local/websites" \
  -H 'Content-Type: application/json' \
  -d '{"domain":"bad domain","target_type":"url","target":"http://127.0.0.1:3000"}'
curl -s -o /dev/null -w '%{http_code}\n' -X POST "http://$vm_ip:18080/api/nodes/local/websites" \
  -H 'Content-Type: application/json' \
  -d '{"domain":"example.test","target_type":"url","target":"http://127.0.0.1:3001"}'
```

应分别返回 `400`（域名格式无效）和 `409`（域名已存在）。

### 停用网站

停用网站会从配置中移除对应 server 块但保留数据库记录：

```bash
curl --fail-with-body -sS -o /dev/null -X PUT "http://$vm_ip:18080/api/nodes/local/websites/$site_id" \
  -H 'Content-Type: application/json' \
  -d '{"domain":"example.test","target_type":"url","target":"http://127.0.0.1:3000","proxy_host":"$host","rewrites":[{"from":"/old","to":"/new"}],"note":"verify","enabled":false}'
ssh "apps@$vm_ip" 'sudo sh -c "test ! -e /etc/nginx/conf.d/host-hive-example.test.conf && echo \"config file removed\""'
sleep 2
ssh "apps@$vm_ip" 'curl -s -o /dev/null -w "%{http_code}\n" -H "Host: example.test" http://127.0.0.1/'
```

停用后网站的配置文件被移除，请求不再匹配该 server 块而回到默认 server：停用前因上游未运行返回 `502`，停用后返回 Nginx 默认页 `200`。

### 校验失败回滚

验证 `nginx -t` 失败时的回滚：先放入一个无效配置使校验失败，此时创建网站应返回 `500`，且已有的托管配置未被改动。对比写入前后 `host-hive-*.conf` 文件集合的哈希即可确认：

```bash
ssh "apps@$vm_ip" 'sudo sh -c "printf \"this is not valid;\n\" > /etc/nginx/conf.d/zz-broken.conf"'
before=$(ssh "apps@$vm_ip" 'sudo sh -c "cd /etc/nginx/conf.d && sha256sum host-hive-*.conf 2>/dev/null; ls host-hive-*.conf 2>/dev/null"')
curl -s -o /dev/null -w '%{http_code}\n' -X POST "http://$vm_ip:18080/api/nodes/local/websites" \
  -H 'Content-Type: application/json' \
  -d '{"domain":"broken.test","target_type":"url","target":"http://127.0.0.1:3000"}'
after=$(ssh "apps@$vm_ip" 'sudo sh -c "cd /etc/nginx/conf.d && sha256sum host-hive-*.conf 2>/dev/null; ls host-hive-*.conf 2>/dev/null"')
[ "$before" = "$after" ] && echo "config unchanged"
ssh "apps@$vm_ip" 'sudo rm -f /etc/nginx/conf.d/zz-broken.conf'
```

预期返回 `500`、输出 `config unchanged`，说明校验失败后恢复了原配置且没有保存网站。

### 删除网站

最后删除网站，列表应回到空：

```bash
curl -s -o /dev/null -w '%{http_code}\n' -X DELETE "http://$vm_ip:18080/api/nodes/local/websites/$site_id"
curl --fail -sS "http://$vm_ip:18080/api/nodes/local/websites"
ssh "apps@$vm_ip" 'sudo sh -c "ls /etc/nginx/conf.d/host-hive-*.conf 2>/dev/null || echo \"no managed configs\""'
```

删除预期返回 `204`，列表返回 `[]`，且不再有 `host-hive-*.conf` 托管配置。若网站接口返回 `422` 并提示“请先安装 Nginx”，说明 Nginx 状态检测未通过，先完成 [`nginx-install.md`](nginx-install.md) 的安装步骤。

### Playwright 页面验证

用浏览器覆盖网站列表、创建、停用和删除路径，在网站接口验证之后运行（此时 Nginx 已安装并运行）：

```bash
playwright-cli open --browser=chromium "http://$vm_ip:18080/nodes/local/websites"
playwright-cli eval "JSON.stringify({nginx:document.querySelector('#nginx-state').textContent, dashboardHidden:document.querySelector('#website-dashboard').hidden, empty:!document.querySelector('#empty-state').hidden})"
playwright-cli click "#add-website"
playwright-cli fill "#domain" "ui.example.test"
playwright-cli fill "#target" "http://127.0.0.1:3000"
playwright-cli click "getByRole('button', { name: '确定' })"
playwright-cli reload
playwright-cli eval "JSON.stringify({rows:document.querySelectorAll('.website-row').length, hasSite:document.querySelector('#website-table').textContent.includes('ui.example.test')})"
```

预期 Nginx 状态为“Nginx 已安装”、网站区域可见；创建后列表包含 `ui.example.test`。切换停用、删除并确认回到空状态（用 `data-action` 定位，避免与“已停用”筛选按钮重名）：

```bash
playwright-cli click '#website-table [data-action="toggle"]'
playwright-cli reload
playwright-cli eval "document.querySelector('#website-table').textContent.includes('已停用')"
playwright-cli click '#website-table [data-action="delete"]'
playwright-cli dialog-accept
playwright-cli reload
playwright-cli eval "document.querySelector('#empty-state').hidden === false"
playwright-cli console
playwright-cli close
```

停用后应显示“已停用”，删除并确认对话框后回到空状态；`playwright-cli console` 不应有错误或资源加载失败。若没有 `playwright-cli` 或浏览器运行环境，执行上述 API 和虚拟机内断言即可，并在结果中注明跳过浏览器验证。

### SELinux 排查

若 `sudo nginx -t` 或 reload 报 SELinux 拒绝，检查文件上下文和审计日志：

```bash
ssh "apps@$vm_ip" 'sudo ls -Z /etc/nginx/conf.d/host-hive-example.test.conf'
ssh "apps@$vm_ip" 'sudo ausearch -m avc -ts recent'
```

配置文件上下文应为 `httpd_config_t`。不要用 `setenforce 0` 绕过策略。

## 网络与边界

网站管理接口不要求回环来源，会写入验证环境内的 Nginx 配置并 reload，因此不要把它暴露给不可信网络，也不要在共享或生产虚拟机上运行。Docker 和虚拟机的端口、网络及清理要求见 [`verification.md`](verification.md)。

## Agent 节点网站管理验证

Agent 节点的网站变更不在控制中心本地应用，而是先保存为待生效状态并排队 `website.apply` 任务，由 Agent 在本机自动检测配置目录（与本机节点相同的 `nginx -V` + include 解析）后校验并 reload。前置条件：Agent 已注册并通过审批、节点已安装并运行 Nginx（见 [`agent.md`](agent.md) 和 [`nginx-install.md`](nginx-install.md)），且 Agent 以 root 运行。

### 创建并观察任务下发

```bash
curl --fail-with-body -sS -X POST "http://$server/nodes/$agent_node_id/websites" \
  -H 'Content-Type: application/json' \
  -d '{"domain":"agent.test","target_type":"url","target":"http://127.0.0.1:3000","proxy_host":"$host"}'
```

预期返回 `202`，响应中 `state` 为 `pending` 并带 `task_id`。Agent 下一次领取任务后在远端应用配置；随后在控制台确认状态收敛：

```bash
curl --fail -sS "http://$server/nodes/$agent_node_id/websites"
curl --fail -sS "http://$server/nodes/$agent_node_id/tasks"
ssh "apps@$vm_ip" 'sudo cat /etc/nginx/conf.d/host-hive-agent.test.conf && sudo nginx -t'
```

网站状态应从 `pending` 转为 `applied`；任务记录中 `website.apply` 为 `succeeded`；远端配置文件 `host-hive-agent.test.conf` 包含 `server_name agent.test;`。同时只允许一个未完成的网站任务，任务执行期间再次保存返回 `409`。

### 失败回写

在 Agent 主机放入一个无效配置使 `nginx -t` 失败，再保存任意网站变更；任务应变为 `failed`，该节点全部网站状态转为 `error` 并显示任务错误信息，前端徽标显示“异常”。移除无效配置后再次保存可恢复。

```bash
ssh "apps@$vm_ip" 'sudo sh -c "printf \"this is not valid;\n\" > /etc/nginx/conf.d/zz-broken.conf"'
# 在控制台对该节点做一次网站变更，观察任务失败与 error 状态
ssh "apps@$vm_ip" 'sudo rm -f /etc/nginx/conf.d/zz-broken.conf'
```

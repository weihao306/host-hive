# Nginx 包安装验证

本文件验证 Nginx 检测、RedHat 系包管理器安装、回环来源限制，以及 Host Hive“只安装、不启动”的行为。安装后的网站配置验证见 [`website-proxy.md`](website-proxy.md)。

## 前置条件

- 已按 [`verification.md`](verification.md) 启动 Docker 容器（`host-hive-alma10`，健康检查通过）或部署 libvirt 虚拟机（已取得 `$vm_ip`，健康检查通过）。
- 验证环境中尚未安装 Nginx。若重复执行，Docker 流程应重新创建容器，虚拟机流程应先回滚快照或按主文件清理。
- 容器或虚拟机可以访问发行版仓库，或已按主文件切换到可信镜像。

## 接口约束

安装接口要求 `confirmed: true`，且 TCP 对端必须是回环地址：

```http
POST /api/nodes/local/nginx/install
Content-Type: application/json

{"method":"package_manager","confirmed":true}
```

Docker 端口转发会让容器看到来自网桥的连接，因此从宿主经映射端口调用会被拒绝；必须在容器内执行 curl。虚拟机流程同样必须从虚拟机内部的 `127.0.0.1` 发起。安装只安装软件包，不启动、也不启用 Nginx 服务。

## Docker 验证

在 Docker 测试服务通过健康检查后运行。需要项目环境已提供 `playwright-cli` 和可用的 Chromium；不要为了单次验证修改应用依赖。

### 安装前页面状态

浏览器流程验证真实页面、静态资源、对话框、错误提示和安装后的重新读取：

```bash
playwright-cli open http://127.0.0.1:18080/nodes/local/websites
playwright-cli snapshot
playwright-cli eval "JSON.stringify({nginx:document.querySelector('#nginx-state').textContent, installButtonDisabled:document.querySelector('#install-package').disabled})"
```

初始应显示“未检测到 Nginx”，且包管理器安装按钮可用。

### 回环保护

确认用户操作会触发回环保护：

```bash
playwright-cli click "getByRole('button', { name: '安装 Nginx' })"
playwright-cli dialog-accept
playwright-cli eval "document.querySelector('#installer-message').textContent"
```

由于浏览器通过 Docker 端口映射连接，安装 POST 应被服务端以 `403` 拒绝，页面显示“Nginx 安装仅允许通过本机回环地址访问控制台”。这是预期的安全断言，不是安装成功路径。关闭当前浏览器会话，避免这个预期的 403 出现在后续的资源错误检查中：

```bash
playwright-cli close
```

也可以直接用宿主 curl 断言同一限制，预期返回 `403`：

```bash
curl -s -o /dev/null -w '%{http_code}\n' -X POST http://127.0.0.1:18080/api/nodes/local/nginx/install \
  -H 'Content-Type: application/json' \
  -d '{"method":"package_manager","confirmed":true}'
```

### 安装

在容器内执行 curl，使请求来自容器回环地址：

```bash
docker exec host-hive-alma10 curl --fail-with-body -X POST http://127.0.0.1:18080/api/nodes/local/nginx/install \
  -H 'Content-Type: application/json' \
  -d '{"method":"package_manager","confirmed":true}'
```

预期返回 `installed: true` 和 Nginx 版本。

### 安装后检查

重新打开页面验证安装结果和页面资源：

```bash
playwright-cli open http://127.0.0.1:18080/nodes/local/websites
playwright-cli eval "JSON.stringify({nginx:document.querySelector('#nginx-state').textContent, installerHidden:document.querySelector('#nginx-installer').hidden})"
playwright-cli console
playwright-cli close
```

最后应显示“Nginx 已安装”、安装区域隐藏；重新打开的浏览器会话中 `playwright-cli console` 不应有 404/资源加载错误。若没有 `playwright-cli` 或浏览器运行环境，则执行 API 和容器断言，并在结果中注明跳过浏览器验证。

验证包和可执行文件均已安装，并检查服务没有被 Host Hive 自动启动：

```bash
docker exec host-hive-alma10 rpm -q nginx
docker exec host-hive-alma10 nginx -v
docker exec host-hive-alma10 systemctl is-active nginx || true
docker exec host-hive-alma10 sh -lc 'if pgrep -a nginx; then exit 1; else echo "nginx process not running"; fi'
```

`systemctl` 在普通容器中通常不可用，因此其失败本身不代表测试失败。进程检查应输出 `nginx process not running` 并返回成功，证明 Host Hive 没有启动 Nginx。

### 故障排查

若安装 API 返回错误，先查看服务日志和容器内 `dnf` 输出；再确认镜像仓库可访问、`dnf` 存在、`/etc/os-release` 可读、构建二进制架构和共享库兼容。安装后检查 Nginx 版本应由程序的节点接口报告（若该接口包含本机 Nginx 状态）。

## 虚拟机验证

在虚拟机尚未安装 Nginx 时运行。需要项目环境已提供 `playwright-cli` 和可用的 Chromium；如果默认浏览器通道不可用，加 `--browser=chromium` 使用捆绑的 Chromium，不要为了单次验证修改应用依赖。

### 安装前页面状态

```bash
playwright-cli open --browser=chromium "http://$vm_ip:18080/nodes/local/websites"
playwright-cli eval "JSON.stringify({nginx:document.querySelector('#nginx-state').textContent, installButtonDisabled:document.querySelector('#install-package').disabled})"
```

初始应显示“未检测到 Nginx”，且包管理器安装按钮可用。

### 回环保护

确认用户操作会触发回环保护：

```bash
playwright-cli click "getByRole('button', { name: '安装 Nginx' })"
playwright-cli dialog-accept
playwright-cli eval "document.querySelector('#installer-message').textContent"
```

浏览器经虚拟机 NAT 地址连接，安装 POST 应被服务端以 `403` 拒绝，页面显示“Nginx 安装仅允许通过本机回环地址访问控制台”。关闭当前浏览器会话，避免这个预期的 403 影响后续的资源错误检查：

```bash
playwright-cli close
```

宿主机经 `virbr0` 访问时服务看到的是 `192.168.122.1`，因此从宿主机直接调用安装接口也应被拒绝：

```bash
curl -s -o /dev/null -w '%{http_code}\n' -X POST "http://$vm_ip:18080/api/nodes/local/nginx/install" \
  -H 'Content-Type: application/json' -d '{"method":"package_manager","confirmed":true}'
```

预期返回 `403`，响应体为“Nginx 安装仅允许通过本机回环地址访问控制台”。这是预期的安全断言，不是安装成功路径。

### 安装

在虚拟机内通过 SSH 执行 curl，让请求来自虚拟机自身的 `127.0.0.1`：

```bash
ssh "apps@$vm_ip" 'curl --fail-with-body -sS -X POST http://127.0.0.1:18080/api/nodes/local/nginx/install \
  -H "Content-Type: application/json" -d "{\"method\":\"package_manager\",\"confirmed\":true}"'
```

预期返回 `installed: true` 和 Nginx 版本。安装会修改虚拟机内系统并访问发行版仓库，这与 Docker 流程一样不影响宿主机；国内网络可按主文件 Docker 一节的方式先把虚拟机内的仓库切换到可信镜像再安装。

### 安装后检查

与容器不同，虚拟机内 `systemd` 可用，因此可以直接断言服务的启用和运行状态：

```bash
ssh "apps@$vm_ip" 'rpm -q nginx; nginx -v'
ssh "apps@$vm_ip" 'systemctl is-active nginx || true'
ssh "apps@$vm_ip" 'systemctl is-enabled nginx || true'
ssh "apps@$vm_ip" 'pgrep -a nginx || echo "nginx process not running"'
```

`systemctl is-active nginx` 应输出 `inactive`，`is-enabled` 应输出 `disabled`（两者对未运行/未启用的服务返回非零，因此加 `|| true` 只是为了打印结果），进程检查应输出 `nginx process not running`，证明 Host Hive 只安装、不启动也不启用 Nginx。安装后的页面状态在 [`website-proxy.md`](website-proxy.md) 的 Playwright 步骤中确认。

### 故障排查

若安装 API 返回错误，用以下命令查看服务日志和 Nginx 包状态：

```bash
ssh "apps@$vm_ip" 'sudo journalctl -u host-hive-verify -n 50 --no-pager'
ssh "apps@$vm_ip" 'sudo dnf repolist; rpm -q nginx || true'
```

同时确认虚拟机可以访问发行版仓库、`/etc/os-release` 可读，且部署的二进制架构和共享库与虚拟机兼容。

## 后续步骤

安装和“不自动启动”检查通过后，继续执行 [`website-proxy.md`](website-proxy.md)。该文档会手动启动 Nginx，以验证网站配置的加载、reload 和失败回滚。

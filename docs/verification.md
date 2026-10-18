# Docker 验证流程

本流程用 Docker 提供一次性 Linux 验证服务器，不要求 Host Hive 增加 Docker 支持、Dockerfile 或运行时依赖。适用于验证依赖特定发行版、系统包或本机环境的行为；不涉及系统修改的检查优先在容器中运行。容器的文件系统和软件包变更在删除容器后丢弃。

## 验证原则

- 先运行 `go test ./...`，覆盖不需要真实系统环境的逻辑。
- 选择与目标相符的镜像和版本，例如 RedHat 系 Nginx 包安装使用 `almalinux:10`。记录镜像标签及 `cat /etc/os-release` 输出，避免只记录“在 Linux 测过”。
- 将待验证的 Host Hive Linux 可执行文件挂载进临时容器，在容器中启动服务。不要为此修改生产代码或把测试宿主功能加入应用。
- 仅使用临时容器；测试完成后删除容器。需要网络或包仓库时按环境提供，不挂载宿主机敏感目录或 Docker socket。
- 包安装会修改容器内系统并访问发行版仓库；这不修改宿主系统。仅在可信镜像和可访问的软件源上运行。

## RedHat 系 Nginx 包安装

以下示例在项目根目录执行。构建 Linux amd64 二进制到临时目录，通过 Docker 端口映射只在宿主回环接口发布服务端口：

```bash
mkdir -p /tmp/host-hive-verify
GOOS=linux GOARCH=amd64 CGO_ENABLED=1 go build -o /tmp/host-hive-verify/host-hive ./cmd
docker run --rm -d --name host-hive-alma10 \
  -p 127.0.0.1:18080:18080 \
  -v /tmp/host-hive-verify/host-hive:/usr/local/bin/host-hive:ro \
  -v /tmp/host-hive-verify:/var/lib/host-hive \
  almalinux:10 \
  /bin/sh -lc 'dnf -y install libstdc++ curl procps-ng && exec /usr/local/bin/host-hive server --address 0.0.0.0:18080 --database /var/lib/host-hive/test.db'
```

若该镜像缺少启动所需的共享库，检查 `ldd /tmp/host-hive-verify/host-hive` 并在容器内安装相应运行库。Host Hive 使用 SQLite CGO 构建，需启用 CGO 且构建环境应与容器架构兼容。不要把宿主的 `data/host-hive.db` 挂载到容器；上例使用单独的临时数据库目录。

检查宿主环境确认容器发行版，并等待服务完成首次启动。`docker run -d` 会立即返回，而容器还需要先安装运行库和包管理器工具；不要在容器刚启动时直接请求 API：

```bash
docker exec host-hive-alma10 cat /etc/os-release
until curl --fail --silent http://127.0.0.1:18080/healthz; do sleep 2; done
```

健康检查通过后，健康检查和只读接口可经映射端口从宿主访问：

```bash
curl --fail http://127.0.0.1:18080/healthz
curl --fail http://127.0.0.1:18080/api/nodes
```

## Playwright 浏览器验证

在 Docker 测试服务通过健康检查后运行。需要项目环境已提供 `playwright-cli` 和可用的 Chromium；不要为了单次验证修改应用依赖。浏览器流程验证真实页面、静态资源、对话框、错误提示和安装后的重新读取：

```bash
playwright-cli open http://127.0.0.1:18080/nodes/local/websites
playwright-cli snapshot
playwright-cli eval "JSON.stringify({nginx:document.querySelector('#nginx-state').textContent, installButtonDisabled:document.querySelector('#install-package').disabled})"
```

初始应显示“未检测到 Nginx”，且包管理器安装按钮可用。确认用户操作会触发回环保护：

```bash
playwright-cli click "getByRole('button', { name: '安装 Nginx' })"
playwright-cli dialog-accept
playwright-cli eval "document.querySelector('#installer-message').textContent"
```

由于浏览器通过 Docker 端口映射连接，安装 POST 应被服务端以 `403` 拒绝，页面显示“Nginx 安装仅允许通过本机回环地址访问控制台”。这是预期的安全断言，不是安装成功路径。关闭当前浏览器会话，避免这个预期的 403 出现在后续的资源错误检查中：

```bash
playwright-cli close
```

安装接口要求 `confirmed: true` 且 TCP 对端必须是回环地址。Docker 端口转发会让容器看到来自网桥的连接，因此从宿主经映射端口调用安装接口会被拒绝；在容器内执行 curl 可保持请求来自 `127.0.0.1`：

```bash
docker exec host-hive-alma10 curl --fail-with-body -X POST http://127.0.0.1:18080/api/nodes/local/nginx/install \
  -H 'Content-Type: application/json' \
  -d '{"method":"package_manager","confirmed":true}'
```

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

`systemctl` 在普通容器中通常不可用，因此其失败本身不代表测试失败。进程检查应输出 `nginx process not running` 并返回成功，证明 Host Hive 没有启动 Nginx。若安装 API 返回错误，先查看服务日志和容器内 `dnf` 输出；再确认镜像仓库可访问、`dnf` 存在、`/etc/os-release` 可读、构建二进制架构和共享库兼容。安装后检查 Nginx 版本应由程序的节点接口报告（若该接口包含本机 Nginx 状态）。

完成后清理容器和临时文件：

```bash
docker rm -f host-hive-alma10
rm -rf /tmp/host-hive-verify
```

如果容器意外退出，`--rm` 会自动删除容器。清理命令只针对本流程专用的临时路径；不要把该路径替换为含有其他数据的位置。

## 网络与边界

端口映射使用 `127.0.0.1:18080:18080`，只将服务发布到宿主回环接口，不占用宿主网络命名空间。容器内监听 `0.0.0.0` 是因为 Docker 端口转发通过容器网卡进入；宿主侧仍只绑定回环地址。端口 `18080` 若已被占用，可替换宿主侧端口，例如 `127.0.0.1:28080:18080`；容器内服务仍监听 `18080`，普通宿主请求改用新端口。安装 API 仍从容器内使用 `docker exec` 请求容器回环地址。不要为了测试把安装 API 暴露到不可信网络。

这一流程验证特定镜像上的包管理器探测、API 集成和软件包安装，不等同于对所有 RedHat 系发行版、生产权限配置或长期服务运行的兼容性认证。测试结果应附上镜像标签、架构、命令和关键输出。

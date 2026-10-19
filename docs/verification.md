# 验证流程

本文件提供两种互补的本机 Linux 验证环境：Docker 容器和 libvirt 虚拟机。两者都不要求 Host Hive 增加对应运行时支持或应用代码依赖。

- Docker 流程适合快速、一次性的验证：删除容器后文件系统和软件包变更全部丢弃，但容器内通常没有可用的 `systemd`，也不执行 SELinux 策略。
- 虚拟机流程适合验证真实发行版行为：可用的 `systemd` 启停状态、SELinux 强制模式和持久化磁盘。变更会保留在虚拟机磁盘上，因此应使用专用虚拟机，并在结束后清理或回滚快照。

两种流程的示例目标都是 RedHat 系的 AlmaLinux 10；按被验证的行为选择流程，不涉及系统修改的检查优先在容器中运行。

## Docker 验证流程

本流程用 Docker 提供一次性 Linux 验证服务器，不要求 Host Hive 增加 Docker 支持、Dockerfile 或运行时依赖。适用于验证依赖特定发行版、系统包或本机环境的行为；不涉及系统修改的检查优先在容器中运行。容器的文件系统和软件包变更在删除容器后丢弃。

### 验证原则

- 先运行 `go test ./...`，覆盖不需要真实系统环境的逻辑。
- 选择与目标相符的镜像和版本，例如 RedHat 系 Nginx 包安装使用 `almalinux:10`。记录镜像标签及 `cat /etc/os-release` 输出，避免只记录“在 Linux 测过”。
- 将待验证的 Host Hive Linux 可执行文件挂载进临时容器，在容器中启动服务。不要为此修改生产代码或把测试宿主功能加入应用。
- 仅使用临时容器；测试完成后删除容器。需要网络或包仓库时按环境提供，不挂载宿主机敏感目录或 Docker socket。
- 包安装会修改容器内系统并访问发行版仓库；这不修改宿主系统。仅在可信镜像和可访问的软件源上运行。国内网络可先在容器内切换到可信镜像（如 `https://mirror.nju.edu.cn/`）以加速，见下文示例。

### RedHat 系 Nginx 包安装

以下示例在项目根目录执行。构建 Linux amd64 二进制到临时目录，通过 Docker 端口映射只在宿主回环接口发布服务端口：

```bash
mkdir -p /tmp/host-hive-verify
GOOS=linux GOARCH=amd64 CGO_ENABLED=1 go build -o /tmp/host-hive-verify/host-hive ./cmd
docker run --rm -d --name host-hive-alma10 \
  -p 127.0.0.1:18080:18080 \
  -v /tmp/host-hive-verify/host-hive:/usr/local/bin/host-hive:ro \
  -v /tmp/host-hive-verify:/var/lib/host-hive \
  almalinux:10 \
  /bin/sh -lc 'sed -i -e "s|^mirrorlist=|#mirrorlist=|" -e "s|^# baseurl=https://repo.almalinux.org/almalinux/|baseurl=https://mirror.nju.edu.cn/almalinux/|" /etc/yum.repos.d/almalinux-*.repo && dnf -y install libstdc++ curl procps-ng && exec /usr/local/bin/host-hive server --address 0.0.0.0:18080 --database /var/lib/host-hive/test.db'
```

为便于国内网络，示例在安装运行库前先把容器内的 AlmaLinux 仓库从官方 mirrorlist 切换到南京大学镜像 `https://mirror.nju.edu.cn/`：`sed` 注释掉 `mirrorlist`，并把各仓库被注释的官方 `baseurl` 改写为 `baseurl=https://mirror.nju.edu.cn/almalinux/`，`$releasever` 和 `$basearch` 仍由 dnf 展开；切换后 `dnf repoinfo` 的 `Repo-baseurl` 应指向 `https://mirror.nju.edu.cn/almalinux/10/...`，其后的 Nginx 安装 API 也会复用该源。使用其他镜像或官方源时删除该 `sed` 片段即可，其余步骤不变。容器内的仓库改动随容器删除丢弃，不影响宿主。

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

### Playwright 浏览器验证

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

### 网站反向代理管理

网站配置由容器内的 Host Hive 进程渲染并写入 `/etc/nginx/conf.d/host-hive-websites.conf`，写入前执行 `nginx -t`、通过后 `nginx -s reload`，失败则恢复原配置。该目录已被 almalinux 的 `/etc/nginx/nginx.conf` include，无需额外参数。Host Hive 安装 Nginx 后不会启动服务，但 `nginx -s reload` 需要运行中的 master 进程，因此先在容器内手动启动（仅验证用，不影响宿主）：

```bash
docker exec host-hive-alma10 nginx
docker exec host-hive-alma10 pgrep -a nginx
```

与安装接口不同，网站接口没有回环限制，可从宿主经映射端口直接调用。创建一个 URL 反向代理网站并记录返回的 ID：

```bash
site_id=$(curl --fail-with-body -s -X POST http://127.0.0.1:18080/api/nodes/local/websites \
  -H 'Content-Type: application/json' \
  -d '{"domain":"example.test","target_type":"url","target":"http://127.0.0.1:3000","proxy_host":"$host","rewrites":[{"from":"/old","to":"/new"}],"note":"verify"}' \
  | sed -n 's/.*"id":"\([^"]*\)".*/\1/p')
echo "$site_id"
```

预期返回 `201` 和 `site_` 前缀的 ID。检查渲染结果并确认 Nginx 校验通过：

```bash
docker exec host-hive-alma10 cat /etc/nginx/conf.d/host-hive-websites.conf
docker exec host-hive-alma10 nginx -t
```

配置应包含 `server_name example.test;`、`rewrite /old /new last;` 和 `proxy_pass http://127.0.0.1:3000;`。在容器内用 `Host` 头请求 Nginx 80 端口验证 server 块已加载；上游未运行时应返回 `502`，而不是默认 server 的 `200`。`nginx -s reload` 是异步的，旧 worker 可能仍短暂沿用旧配置，因此断言前稍作等待：

```bash
sleep 2
docker exec host-hive-alma10 curl -s -o /dev/null -w '%{http_code}\n' -H 'Host: example.test' http://127.0.0.1/
```

验证输入校验和重复域名会返回错误且不写入配置：

```bash
curl -s -o /dev/null -w '%{http_code}\n' -X POST http://127.0.0.1:18080/api/nodes/local/websites \
  -H 'Content-Type: application/json' \
  -d '{"domain":"bad domain","target_type":"url","target":"http://127.0.0.1:3000"}'
curl -s -o /dev/null -w '%{http_code}\n' -X POST http://127.0.0.1:18080/api/nodes/local/websites \
  -H 'Content-Type: application/json' \
  -d '{"domain":"example.test","target_type":"url","target":"http://127.0.0.1:3001"}'
```

应分别返回 `400`（域名格式无效）和 `409`（域名已存在）。停用网站会从配置中移除对应 server 块但保留数据库记录：

```bash
curl --fail-with-body -s -o /dev/null -X PUT "http://127.0.0.1:18080/api/nodes/local/websites/$site_id" \
  -H 'Content-Type: application/json' \
  -d '{"domain":"example.test","target_type":"url","target":"http://127.0.0.1:3000","proxy_host":"$host","rewrites":[{"from":"/old","to":"/new"}],"note":"verify","enabled":false}'
docker exec host-hive-alma10 sh -lc 'grep -c example.test /etc/nginx/conf.d/host-hive-websites.conf || true'
sleep 2
docker exec host-hive-alma10 curl -s -o /dev/null -w '%{http_code}\n' -H 'Host: example.test' http://127.0.0.1/
```

停用后配置文件不再包含该域名（`grep -c` 输出 `0`），请求不再匹配该 server 块而回到默认 server：停用前因上游未运行返回 `502`，停用后本镜像返回静态首页 `200`。

验证 `nginx -t` 失败时的回滚：先放入一个无效配置使校验失败，此时创建网站应返回 `500`，且 `host-hive-websites.conf` 未被改动。对比写入前后的哈希即可确认：

```bash
docker exec host-hive-alma10 sh -lc 'printf "this is not valid;\n" > /etc/nginx/conf.d/zz-broken.conf'
before=$(docker exec host-hive-alma10 sha256sum /etc/nginx/conf.d/host-hive-websites.conf)
curl -s -o /dev/null -w '%{http_code}\n' -X POST http://127.0.0.1:18080/api/nodes/local/websites \
  -H 'Content-Type: application/json' \
  -d '{"domain":"broken.test","target_type":"url","target":"http://127.0.0.1:3000"}'
after=$(docker exec host-hive-alma10 sha256sum /etc/nginx/conf.d/host-hive-websites.conf)
[ "$before" = "$after" ] && echo "config unchanged"
docker exec host-hive-alma10 rm -f /etc/nginx/conf.d/zz-broken.conf
```

预期返回 `500`、输出 `config unchanged`，说明校验失败后恢复了原配置且没有保存网站。最后删除网站，列表应回到空：

```bash
curl -s -o /dev/null -w '%{http_code}\n' -X DELETE "http://127.0.0.1:18080/api/nodes/local/websites/$site_id"
curl --fail -s http://127.0.0.1:18080/api/nodes/local/websites
```

删除预期返回 `204`，列表返回 `[]`。若网站接口返回 `422` 并提示“请先安装 Nginx”，说明 Nginx 状态检测未通过，先完成上一节的安装验证。

#### Playwright 网站页面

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

完成后清理容器和临时文件：

```bash
docker rm -f host-hive-alma10
rm -rf /tmp/host-hive-verify
```

如果容器意外退出，`--rm` 会自动删除容器。清理命令只针对本流程专用的临时路径；不要把该路径替换为含有其他数据的位置。

### 网络与边界

端口映射使用 `127.0.0.1:18080:18080`，只将服务发布到宿主回环接口，不占用宿主网络命名空间。容器内监听 `0.0.0.0` 是因为 Docker 端口转发通过容器网卡进入；宿主侧仍只绑定回环地址。端口 `18080` 若已被占用，可替换宿主侧端口，例如 `127.0.0.1:28080:18080`；容器内服务仍监听 `18080`，普通宿主请求改用新端口。安装 API 仍从容器内使用 `docker exec` 请求容器回环地址。不要为了测试把安装 API 暴露到不可信网络。网站管理接口不要求回环来源，会写入本机 Nginx 配置并 reload；当前没有身份认证，同样不应暴露给不可信网络。

这一流程验证特定镜像上的包管理器探测、软件包安装，以及网站配置的渲染、`nginx -t` 校验、reload 与失败回滚，不等同于对所有 RedHat 系发行版、生产权限配置或长期服务运行的兼容性认证。测试结果应附上镜像标签、架构、命令和关键输出。

## 虚拟机（libvirt）验证流程

当被验证的行为依赖容器中不可靠或不可用的环境时使用本流程：`systemd` 单元与启用状态、SELinux 强制模式下的文件上下文、真实的包安装结果，以及跨重启保留的 SQLite 数据库。默认目标是 AlmaLinux 10 虚拟机。先运行 `go test ./...` 覆盖不需要真实系统环境的逻辑，再执行本流程。本流程假定虚拟机已经配置完成，只负责启动虚拟机、部署待验证二进制、执行断言、清理并关机；不负责创建虚拟机、云镜像或 libvirt 网络。

### 前置条件

- 宿主机已安装 libvirt，且 `virsh list --all` 能看到目标域。如果当前用户不在 libvirt 组，所有 `virsh` 命令前加 `sudo`（下文示例统一使用 `sudo virsh`）。
- 目标域是 AlmaLinux 10，使用 libvirt 默认 NAT 网络（`192.168.122.0/24`），虚拟机可以访问发行版仓库。
- 虚拟机内运行 `qemu-guest-agent`，可用 `virsh domifaddr --source agent` 直接取得地址；缺少 guest agent 时改用下文的 arp 或 DHCP 租约方式。
- 能从宿主机 SSH 登入虚拟机，且登入用户拥有免密 sudo。示例的 `apps` 用户来自 cloud-init `user-data`（`groups: [wheel]`、`sudo: "ALL=(ALL) NOPASSWD:ALL"`、注入宿主机 SSH 公钥）。
- 使用专用或可丢弃的虚拟机，先创建快照作为回滚点：

```bash
sudo virsh snapshot-create-as alma10-01 before-host-hive-verify --description "host-hive verification baseline"
```

需要时用 `sudo virsh snapshot-revert alma10-01 before-host-hive-verify` 回滚。回滚会丢弃验证期间的全部磁盘改动，不要在需要保留数据的虚拟机上执行；验证结束后用 `sudo virsh snapshot-delete alma10-01 before-host-hive-verify` 删除该快照。

### 启动虚拟机并取得地址

以下示例在项目根目录执行，虚拟机名以 `alma10-01` 为例。启动后轮询 guest agent 报告的地址，并跳过回环地址：

```bash
vm=alma10-01
sudo virsh start "$vm"
until vm_ip=$(sudo virsh domifaddr "$vm" --source agent 2>/dev/null \
  | awk '$3 == "ipv4" && $4 !~ /^127\./ {print $4}' | cut -d/ -f1 | head -1) && [ -n "$vm_ip" ]; do
  sleep 3
done
echo "$vm_ip"
```

`sudo virsh start "$vm"` 对已运行的域会报错，重复执行本流程时忽略即可。缺少 guest agent 时，可改用 `sudo virsh domifaddr "$vm" --source arp` 或 `sudo virsh net-dhcp-leases default` 取地址，但两者都依赖宿主机能看到虚拟机的 ARP 或 DHCP 记录，启动早期可能为空。随后等待 SSH 可用，并确认发行版、架构和 SELinux 模式：

```bash
until ssh -o BatchMode=yes -o StrictHostKeyChecking=accept-new -o ConnectTimeout=5 "apps@$vm_ip" true; do sleep 3; done
ssh "apps@$vm_ip" 'cat /etc/os-release; uname -m; getenforce; sudo -n true && echo "passwordless sudo ok"'
```

应输出 AlmaLinux 10 的 `VERSION`、`x86_64`、`Enforcing`（SELinux 强制模式）和 `passwordless sudo ok`。记录这些输出，避免只记录“在 Linux 测过”。

### 部署并启动 Host Hive

构建 Linux amd64 二进制到临时目录（与 Docker 流程一致，使用 SQLite CGO 构建）：

```bash
mkdir -p /tmp/host-hive-verify
GOOS=linux GOARCH=amd64 CGO_ENABLED=1 go build -o /tmp/host-hive-verify/host-hive ./cmd
```

用 `scp` 复制到虚拟机并安装到 `/usr/local/bin`：

```bash
scp /tmp/host-hive-verify/host-hive "apps@$vm_ip:/tmp/host-hive"
ssh "apps@$vm_ip" 'sudo install -m 0755 /tmp/host-hive /usr/local/bin/host-hive && rm -f /tmp/host-hive'
```

不要把二进制放在家目录再从 `systemd` 单元执行：AlmaLinux 的 targeted 策略不允许服务执行家目录下的文件，单元会以 `203/EXEC` 失败；`/usr/local/bin` 的 `bin_t` 上下文可以正常执行。

网站配置写入 `/etc/nginx/conf.d` 并对 Nginx 执行 `nginx -s reload`，安装接口也需要 root 或免密 sudo，因此在虚拟机内以 root 启动服务（仅验证用）。用 `systemd-run` 创建临时单元，便于查看状态、日志和停止：

```bash
ssh "apps@$vm_ip" 'sudo install -d -m 0755 /var/lib/host-hive'
ssh "apps@$vm_ip" 'sudo systemd-run --unit=host-hive-verify --working-directory=/var/lib/host-hive \
  /usr/local/bin/host-hive server --address 0.0.0.0:18080 --database /var/lib/host-hive/test.db'
ssh "apps@$vm_ip" 'systemctl is-active host-hive-verify'
```

服务监听 `0.0.0.0:18080`，使虚拟机内的回环地址和宿主机经 `virbr0` 的访问都能到达；与 Docker 不同，这里不需要端口映射。再次运行前先清理同名单元：`ssh "apps@$vm_ip" 'sudo systemctl reset-failed host-hive-verify'`。若单元启动失败，用 `ssh "apps@$vm_ip" 'sudo journalctl -u host-hive-verify -n 50 --no-pager'` 查看日志，常见原因是二进制架构不符、缺少共享库或 unit 名称冲突。

### 从宿主机访问 API

虚拟机启动完成后，宿主机直接通过 NAT 地址访问，不需要 `docker exec` 之类的间接方式：

```bash
until curl --fail --silent "http://$vm_ip:18080/healthz"; do sleep 2; done
curl --fail "http://$vm_ip:18080/api/nodes"
```

`/api/nodes` 中的 `os` 应报告虚拟机自身的 AlmaLinux 10 版本，证明采集发生在虚拟机内而不是宿主机。

### 回环限制

与 Docker 流程一样，安装接口只接受 TCP 对端为回环地址的请求。宿主机经 `virbr0` 访问时服务看到的是 `192.168.122.1`，因此从宿主机调用安装接口应被拒绝：

```bash
curl -s -o /dev/null -w '%{http_code}\n' -X POST "http://$vm_ip:18080/api/nodes/local/nginx/install" \
  -H 'Content-Type: application/json' -d '{"method":"package_manager","confirmed":true}'
```

预期返回 `403`，响应体为“Nginx 安装仅允许通过本机回环地址访问控制台”。这是预期的安全断言，不是安装成功路径。

### Playwright 浏览器验证（安装前）

在虚拟机上尚未安装 Nginx 时运行。需要项目环境已提供 `playwright-cli` 和可用的 Chromium；如果默认浏览器通道不可用，加 `--browser=chromium` 使用捆绑的 Chromium，不要为了单次验证修改应用依赖。浏览器流程验证真实页面、静态资源、对话框和错误提示：

```bash
playwright-cli open --browser=chromium "http://$vm_ip:18080/nodes/local/websites"
playwright-cli eval "JSON.stringify({nginx:document.querySelector('#nginx-state').textContent, installButtonDisabled:document.querySelector('#install-package').disabled})"
```

初始应显示“未检测到 Nginx”，且包管理器安装按钮可用。确认用户操作会触发回环保护：

```bash
playwright-cli click "getByRole('button', { name: '安装 Nginx' })"
playwright-cli dialog-accept
playwright-cli eval "document.querySelector('#installer-message').textContent"
```

浏览器经虚拟机 NAT 地址连接，安装 POST 应被服务端以 `403` 拒绝，页面显示“Nginx 安装仅允许通过本机回环地址访问控制台”。关闭当前浏览器会话，避免这个预期的 403 影响后续的资源错误检查：

```bash
playwright-cli close
```

### 在虚拟机内安装 Nginx

安装接口要求 `confirmed: true` 且 TCP 对端必须是回环地址。在虚拟机内通过 SSH 执行 curl，让请求来自虚拟机自身的 `127.0.0.1`：

```bash
ssh "apps@$vm_ip" 'curl --fail-with-body -sS -X POST http://127.0.0.1:18080/api/nodes/local/nginx/install \
  -H "Content-Type: application/json" -d "{\"method\":\"package_manager\",\"confirmed\":true}"'
```

预期返回 `installed: true` 和 Nginx 版本。安装会修改虚拟机内系统并访问发行版仓库，这与 Docker 流程一样不影响宿主机；国内网络可按 Docker 一节的方式先把虚拟机内的仓库切换到可信镜像再安装。

### 验证 Nginx 未被自动启动

与容器不同，虚拟机内 `systemd` 可用，因此可以直接断言服务的启用和运行状态：

```bash
ssh "apps@$vm_ip" 'rpm -q nginx; nginx -v'
ssh "apps@$vm_ip" 'systemctl is-active nginx || true'
ssh "apps@$vm_ip" 'systemctl is-enabled nginx || true'
ssh "apps@$vm_ip" 'pgrep -a nginx || echo "nginx process not running"'
```

`systemctl is-active nginx` 应输出 `inactive`，`is-enabled` 应输出 `disabled`（两者对未运行/未启用的服务返回非零，因此加 `|| true` 只是为了打印结果），进程检查应输出 `nginx process not running`，证明 Host Hive 只安装、不启动也不启用 Nginx。安装后检查 Nginx 版本应由程序的节点接口报告（若该接口包含本机 Nginx 状态）。

### 网站反向代理管理

与 Docker 流程一致，网站配置由 Host Hive 进程渲染并写入 `/etc/nginx/conf.d/host-hive-websites.conf`，写入前执行 `nginx -t`、通过后 `nginx -s reload`，失败则恢复原配置；该目录已被 AlmaLinux 的 `/etc/nginx/nginx.conf` 包含。Host Hive 安装 Nginx 后不会启动服务，但 `nginx -s reload` 需要运行中的 master 进程，因此在虚拟机内手动启动（仅验证用）：

```bash
ssh "apps@$vm_ip" 'sudo systemctl start nginx'
ssh "apps@$vm_ip" 'systemctl is-active nginx; pgrep -a nginx'
```

这里用 `systemctl start` 而不是直接运行 `nginx`：虚拟机有真实的 systemd，可以验证 reload 在常规的 httpd 服务上下文下工作，并且 `start` 不会把服务设为 enabled。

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
ssh "apps@$vm_ip" 'sudo cat /etc/nginx/conf.d/host-hive-websites.conf'
ssh "apps@$vm_ip" 'sudo nginx -t'
```

配置应包含 `server_name example.test;`、`rewrite /old /new last;` 和 `proxy_pass http://127.0.0.1:3000;`。在虚拟机内用 `Host` 头请求 Nginx 80 端口验证 server 块已加载；上游未运行时应返回 `502`，而不是默认 server 的 `200`。`nginx -s reload` 是异步的，旧 worker 可能仍短暂沿用旧配置，因此断言前稍作等待：

```bash
sleep 2
ssh "apps@$vm_ip" 'curl -s -o /dev/null -w "%{http_code}\n" -H "Host: example.test" http://127.0.0.1/'
```

验证输入校验和重复域名会返回错误且不写入配置：

```bash
curl -s -o /dev/null -w '%{http_code}\n' -X POST "http://$vm_ip:18080/api/nodes/local/websites" \
  -H 'Content-Type: application/json' \
  -d '{"domain":"bad domain","target_type":"url","target":"http://127.0.0.1:3000"}'
curl -s -o /dev/null -w '%{http_code}\n' -X POST "http://$vm_ip:18080/api/nodes/local/websites" \
  -H 'Content-Type: application/json' \
  -d '{"domain":"example.test","target_type":"url","target":"http://127.0.0.1:3001"}'
```

应分别返回 `400`（域名格式无效）和 `409`（域名已存在）。停用网站会从配置中移除对应 server 块但保留数据库记录：

```bash
curl --fail-with-body -sS -o /dev/null -X PUT "http://$vm_ip:18080/api/nodes/local/websites/$site_id" \
  -H 'Content-Type: application/json' \
  -d '{"domain":"example.test","target_type":"url","target":"http://127.0.0.1:3000","proxy_host":"$host","rewrites":[{"from":"/old","to":"/new"}],"note":"verify","enabled":false}'
ssh "apps@$vm_ip" 'sudo grep -c example.test /etc/nginx/conf.d/host-hive-websites.conf || true'
sleep 2
ssh "apps@$vm_ip" 'curl -s -o /dev/null -w "%{http_code}\n" -H "Host: example.test" http://127.0.0.1/'
```

停用后配置文件不再包含该域名（`grep -c` 输出 `0`），请求不再匹配该 server 块而回到默认 server：停用前因上游未运行返回 `502`，停用后返回 Nginx 默认页 `200`。

验证 `nginx -t` 失败时的回滚：先放入一个无效配置使校验失败，此时创建网站应返回 `500`，且 `host-hive-websites.conf` 未被改动。对比写入前后的哈希即可确认：

```bash
ssh "apps@$vm_ip" 'sudo sh -c "printf \"this is not valid;\n\" > /etc/nginx/conf.d/zz-broken.conf"'
before=$(ssh "apps@$vm_ip" 'sudo sha256sum /etc/nginx/conf.d/host-hive-websites.conf')
curl -s -o /dev/null -w '%{http_code}\n' -X POST "http://$vm_ip:18080/api/nodes/local/websites" \
  -H 'Content-Type: application/json' \
  -d '{"domain":"broken.test","target_type":"url","target":"http://127.0.0.1:3000"}'
after=$(ssh "apps@$vm_ip" 'sudo sha256sum /etc/nginx/conf.d/host-hive-websites.conf')
[ "$before" = "$after" ] && echo "config unchanged"
ssh "apps@$vm_ip" 'sudo rm -f /etc/nginx/conf.d/zz-broken.conf'
```

预期返回 `500`、输出 `config unchanged`，说明校验失败后恢复了原配置且没有保存网站。最后删除网站，列表应回到空：

```bash
curl -s -o /dev/null -w '%{http_code}\n' -X DELETE "http://$vm_ip:18080/api/nodes/local/websites/$site_id"
curl --fail -sS "http://$vm_ip:18080/api/nodes/local/websites"
```

删除预期返回 `204`，列表返回 `[]`。若网站接口返回 `422` 并提示“请先安装 Nginx”，说明 Nginx 状态检测未通过，先完成前面的安装步骤。若 `sudo nginx -t` 或 reload 报 SELinux 拒绝，检查 `sudo ls -Z /etc/nginx/conf.d/host-hive-websites.conf`（应为 `httpd_config_t`）和 `sudo ausearch -m avc -ts recent`，不要用 `setenforce 0` 绕过策略。

#### Playwright 网站页面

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

### 清理

虚拟机磁盘是持久的，容器式的“删除即丢弃”不适用，因此要显式停止服务和删除验证文件；如果 Nginx 是本次验证安装的，一并卸载以恢复初始状态：

```bash
ssh "apps@$vm_ip" 'sudo systemctl stop host-hive-verify; sudo systemctl reset-failed host-hive-verify 2>/dev/null; sudo systemctl stop nginx 2>/dev/null'
ssh "apps@$vm_ip" 'sudo rm -f /usr/local/bin/host-hive /etc/nginx/conf.d/host-hive-websites.conf; sudo rm -rf /var/lib/host-hive'
ssh "apps@$vm_ip" 'sudo dnf -y remove nginx nginx-core nginx-filesystem; sudo rm -rf /etc/nginx'
sudo virsh shutdown "$vm"
sudo virsh list --all
rm -rf /tmp/host-hive-verify
```

`systemctl stop host-hive-verify` 会移除 `systemd-run` 创建的临时单元。如果虚拟机本来就有 Nginx，跳过上面的 `dnf remove` 和 `rm -rf /etc/nginx`，只删除 `host-hive-websites.conf`。`virsh shutdown` 是 ACPI 优雅关机；几秒后 `virsh list --all` 中该域应变为 `shut off`。若在步骤 1 创建了快照，也可以改用 `sudo virsh snapshot-revert "$vm" before-host-hive-verify` 直接回到基线：回滚在关机状态下创建的快照会让虚拟机停机，因此此时 `virsh shutdown` 会报 “domain is not running”，可以忽略；回滚后同样用 `sudo virsh snapshot-delete "$vm" before-host-hive-verify` 删除快照。清理只针对本次验证安装的文件和本次专用的虚拟机，不要把命令中的路径替换为包含其他数据的位置，也不要对生产虚拟机执行卸载。

### 网络与边界

虚拟机使用 libvirt 默认 NAT 网络（`192.168.122.0/24`），宿主机经 `virbr0` 与虚拟机互通，不需要端口映射；不要把虚拟机网卡桥接到宿主外网、使用 host 网络直通或暴露到不可信网络。服务在虚拟机内监听 `0.0.0.0:18080`，虚拟机内的 `127.0.0.1` 和宿主机都能访问，因此安装 API 从宿主机调用会被回环保护拒绝，必须在虚拟机内发起。不要用 9p/virtiofs 共享、NFS 挂载或覆盖快照等方式把宿主机敏感目录暴露给虚拟机，只按需用 `scp` 复制二进制和临时数据。网站管理接口不要求回环来源、会写入虚拟机内的 Nginx 配置并 reload，且当前没有身份认证，不要把它暴露给不可信网络，也不要在共享或生产虚拟机上运行。

与 Docker 流程相比，本流程额外验证真实发行版的 `systemd` 启停语义、SELinux 强制模式下的文件上下文和持久化磁盘行为；它不覆盖宿主机自身的系统修改、生产权限配置或长期服务运行，也不等同于对所有 RedHat 系发行版或虚拟化平台的兼容性认证。测试结果应附上虚拟机名、`/etc/os-release`、架构、SELinux 模式以及命令和关键输出。

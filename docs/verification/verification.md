# 验证流程

本目录按“验证方法与环境”和“功能验证”拆分。主文件只说明验证环境的准备、通用方法、网络边界和清理；具体功能放到独立文件，按被修改的行为选择对应文档执行。

- Docker 流程适合快速、一次性的验证：删除容器后文件系统和软件包变更全部丢弃，但容器内通常没有可用的 `systemd`，也不执行 SELinux 策略。
- 虚拟机流程适合验证真实发行版行为：可用的 `systemd` 启停状态、SELinux 强制模式和持久化磁盘。变更会保留在虚拟机磁盘上，因此应使用专用虚拟机，并在结束后清理或回滚快照。

两种流程的示例目标都是 RedHat 系的 AlmaLinux 10；按被验证的行为选择流程，不涉及系统修改的检查优先在容器中运行。

## 文档索引

| 文件 | 内容 |
| --- | --- |
| `verification.md` | 本文件：验证环境、构建部署、通用方法、网络边界和清理 |
| [`nginx-install.md`](nginx-install.md) | Nginx 检测、包管理器安装、回环保护和“只安装不启动” |
| [`website-proxy.md`](website-proxy.md) | 网站反向代理的创建、停用、删除、配置校验、reload 和失败回滚 |
| [`agent.md`](agent.md) | Agent 注册凭据管理、单次/批量接入和 Docker Agent 实际运行验证 |
| [`terminal.md`](terminal.md) | Agent WebSocket 终端、PTY、会话限制和浏览器验证 |

功能验证顺序：

1. 按本文件准备 Docker 容器或 libvirt 虚拟机。
2. 执行 [`nginx-install.md`](nginx-install.md)，确认安装、回环保护和未自动启动。
3. 执行 [`website-proxy.md`](website-proxy.md)，确认网站配置的写入、校验、reload 和回滚。
4. 按本文件清理容器或虚拟机。

## 通用验证原则

- 先运行 `go test ./...`，覆盖不需要真实系统环境的逻辑。
- 选择与目标相符的镜像和版本，例如 RedHat 系 Nginx 包安装使用 `almalinux:10`。记录镜像标签及 `cat /etc/os-release` 输出，避免只记录“在 Linux 测过”。
- 将待验证的 Host Hive Linux 可执行文件挂载进临时容器，或在虚拟机内安装后启动服务。不要为此修改生产代码或把测试宿主功能加入应用。
- 仅使用临时容器或专用虚拟机；测试完成后清理。需要网络或包仓库时按环境提供，不挂载宿主机敏感目录、Docker socket 或 libvirt 共享目录。
- 包安装会修改验证环境并访问发行版仓库；这不修改宿主系统。仅在可信镜像和可访问的软件源上运行。
- 涉及用户可见页面或浏览器交互时，使用可用的 Playwright 工具覆盖关键路径；没有浏览器运行环境时执行 API 和系统断言，并在结果中注明跳过浏览器验证。
- 测试结果应附上镜像标签或虚拟机名、架构、关键命令和输出；修改了页面或交互时还要附上浏览器检查结果。

## 约定

- 以下命令除特别说明外，均在项目根目录执行。
- Docker 容器名使用 `host-hive-alma10`，宿主侧服务地址为 `http://127.0.0.1:18080`。
- 虚拟机名使用 `alma10-01`，登录用户为 `apps`，服务地址为 `http://$vm_ip:18080`。`$vm_ip` 按下文取得；在新的 shell 中执行功能验证时需重新设置该变量。
- 容器内服务和虚拟机内服务都监听 `0.0.0.0:18080`，便于端口映射或 NAT 访问；宿主侧 Docker 端口只绑定回环接口。

## Docker 验证流程

本流程用 Docker 提供一次性 Linux 验证服务器，不要求 Host Hive 增加 Docker 支持、Dockerfile 或运行时依赖。适用于验证依赖特定发行版、系统包或本机环境的行为；不涉及系统修改的检查优先在容器中运行。容器的文件系统和软件包变更在删除容器后丢弃。

### 构建并启动

构建 Linux amd64 二进制到临时目录，通过 Docker 端口映射只在宿主回环接口发布服务端口：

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

### 等待服务

检查容器发行版并等待服务完成首次启动。`docker run -d` 会立即返回，而容器还需要先安装运行库和包管理器工具；不要在容器刚启动时直接请求 API：

```bash
docker exec host-hive-alma10 cat /etc/os-release
until curl --fail --silent http://127.0.0.1:18080/healthz; do sleep 2; done
```

健康检查通过后，健康检查和只读接口可经映射端口从宿主访问：

```bash
curl --fail http://127.0.0.1:18080/healthz
curl --fail http://127.0.0.1:18080/api/nodes
```

### 清理

功能验证完成后清理容器和临时文件：

```bash
docker rm -f host-hive-alma10
rm -rf /tmp/host-hive-verify
```

如果容器意外退出，`--rm` 会自动删除容器。清理命令只针对本流程专用的临时路径；不要把该路径替换为含有其他数据的位置。

### 网络与边界

端口映射使用 `127.0.0.1:18080:18080`，只将服务发布到宿主回环接口，不占用宿主网络命名空间。容器内监听 `0.0.0.0` 是因为 Docker 端口转发通过容器网卡进入；宿主侧仍只绑定回环地址。端口 `18080` 若已被占用，可替换宿主侧端口，例如 `127.0.0.1:28080:18080`；容器内服务仍监听 `18080`，普通宿主请求改用新端口。Nginx 安装 API 仍从容器内使用 `docker exec` 请求容器回环地址。不要为了测试把安装 API 暴露到不可信网络。网站管理接口不要求回环来源，会写入本机 Nginx 配置并 reload；当前没有身份认证，同样不应暴露给不可信网络。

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

启动后轮询 guest agent 报告的地址，并跳过回环地址：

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

网站配置写入自动检测到的 Nginx 配置目录（本镜像为 `/etc/nginx/conf.d`）并对 Nginx 执行 `nginx -s reload`，安装接口也需要 root 或免密 sudo，因此在虚拟机内以 root 启动服务（仅验证用）。用 `systemd-run` 创建临时单元，便于查看状态、日志和停止：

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

### 清理

虚拟机磁盘是持久的，容器式的“删除即丢弃”不适用，因此要显式停止服务和删除验证文件；如果 Nginx 是本次验证安装的，一并卸载以恢复初始状态：

```bash
ssh "apps@$vm_ip" 'sudo systemctl stop host-hive-verify; sudo systemctl reset-failed host-hive-verify 2>/dev/null; sudo systemctl stop nginx 2>/dev/null'
ssh "apps@$vm_ip" 'sudo rm -f /usr/local/bin/host-hive /etc/nginx/conf.d/host-hive-*.conf; sudo rm -rf /var/lib/host-hive'
ssh "apps@$vm_ip" 'sudo dnf -y remove nginx nginx-core nginx-filesystem; sudo rm -rf /etc/nginx'
sudo virsh shutdown "$vm"
sudo virsh list --all
rm -rf /tmp/host-hive-verify
```

`systemctl stop host-hive-verify` 会移除 `systemd-run` 创建的临时单元。如果虚拟机本来就有 Nginx，跳过上面的 `dnf remove` 和 `rm -rf /etc/nginx`，只删除 `host-hive-*.conf`。`virsh shutdown` 是 ACPI 优雅关机；几秒后 `virsh list --all` 中该域应变为 `shut off`。若在步骤 1 创建了快照，也可以改用 `sudo virsh snapshot-revert "$vm" before-host-hive-verify` 直接回到基线：回滚在关机状态下创建的快照会让虚拟机停机，因此此时 `virsh shutdown` 会报 “domain is not running”，可以忽略；回滚后同样用 `sudo virsh snapshot-delete "$vm" before-host-hive-verify` 删除快照。清理只针对本次验证安装的文件和本次专用的虚拟机，不要把命令中的路径替换为包含其他数据的位置，也不要对生产虚拟机执行卸载。

### 网络与边界

虚拟机使用 libvirt 默认 NAT 网络（`192.168.122.0/24`），宿主机经 `virbr0` 与虚拟机互通，不需要端口映射；不要把虚拟机网卡桥接到宿主外网、使用 host 网络直通或暴露到不可信网络。服务在虚拟机内监听 `0.0.0.0:18080`，虚拟机内的 `127.0.0.1` 和宿主机都能访问，因此安装 API 从宿主机调用会被回环保护拒绝，必须在虚拟机内发起。不要用 9p/virtiofs 共享、NFS 挂载或覆盖快照等方式把宿主机敏感目录暴露给虚拟机，只按需用 `scp` 复制二进制和临时数据。网站管理接口不要求回环来源、会写入虚拟机内的 Nginx 配置并 reload，且当前没有身份认证，不要把它暴露给不可信网络，也不要在共享或生产虚拟机上运行。

与 Docker 流程相比，本流程额外验证真实发行版的 `systemd` 启停语义、SELinux 强制模式下的文件上下文和持久化磁盘行为；它不覆盖宿主机自身的系统修改、生产权限配置或长期服务运行，也不等同于对所有 RedHat 系发行版或虚拟化平台的兼容性认证。测试结果应附上虚拟机名、`/etc/os-release`、架构、SELinux 模式以及命令和关键输出。

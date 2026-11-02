# 测试机 HTTP 服务部署与使用指导

本文档说明如何在任意 Linux 测试机上快速启动一组简单 HTTP 服务，用于 Host Hive 的反向代理网站、Agent 任务和监控等功能测试。以 `apps@192.168.122.34`（alma10-01，AlmaLinux 10）为示例。

## 前提条件

- 目标机器可通过 SSH 免密登录：`ssh apps@<IP>`。
- 目标机器已安装 `python3`（验证：`command -v python3`）。
- `curl` 用于本地验证（可选）。

## 快速开始（单条命令）

```bash
ssh apps@192.168.122.34 'bash -s' < scripts/start-http-services.sh
```

脚本默认在 `8001-8003` 端口启动 3 个服务，绑定 `0.0.0.0`，每个服务返回不同的文本内容便于区分来源。

## 已部署的示例服务（alma10-01）

| 服务 | 地址 | 内容 |
|------|------|------|
| web1 | http://192.168.122.34:8001/ | `hello from web1 (alma10-01, port 8001)` |
| web2 | http://192.168.122.34:8002/ | `hello from web2 (alma10-01, port 8002)` |
| web3 | http://192.168.122.34:8003/ | `hello from web3 (alma10-01, port 8003)` |

文件布局（在目标机上）：

```text
~/http-services/
├── web1/  index.html  server.log  server.pid
├── web2/  index.html  server.log  server.pid
└── web3/  index.html  server.log  server.pid
```

## 脚本用法

脚本位于仓库 `scripts/start-http-services.sh`，在目标机上执行：

```bash
./start-http-services.sh            # 默认 8001 起 3 个服务
./start-http-services.sh 9001 5     # 9001 起 5 个服务
./start-http-services.sh stop       # 停止全部服务
```

脚本行为：

- 使用 `python3 -m http.server`，无需额外依赖或 root 权限。
- 每个服务输出独立日志 `server.log`，PID 写入 `server.pid`，重复执行会自动替换旧实例。
- 启动后自动用 `curl` 逐端口验证，任何端口失败则以非零码退出。

## 在其他机器上部署

1. 复制脚本到目标机（或直接通过 stdin 执行）：

   ```bash
   scp scripts/start-http-services.sh apps@<IP>:~/
   ssh apps@<IP> './start-http-services.sh'
   ```

2. 从控制机验证外部可达性：

   ```bash
   curl -s http://<IP>:8001/
   ```

   若不通，检查目标机防火墙（如 `systemctl is-active firewalld`）和端口监听（`ss -tlnp | grep 800`）。

## 常见操作

```bash
# 查看服务状态
ssh apps@192.168.122.34 'ss -tlnp | grep -E "800[123]"'

# 查看某服务日志
ssh apps@192.168.122.34 'tail -n 20 ~/http-services/web1/server.log'

# 停止全部服务
ssh apps@192.168.122.34 'bash -s' < scripts/start-http-services.sh stop
# 或在目标机上执行：./start-http-services.sh stop
```

## 与 Host Hive 测试的结合

这些服务可作为 Nginx 反向代理的 upstream 后端：在控制台创建网站时把代理目标指向 `http://127.0.0.1:8001/`（目标机本机）或 `http://<内网IP>:8001/`，通过返回文本中的 `webN` 和主机名确认请求实际到达的后端。测试完成后按需停止或保留服务。

## 注意事项

- `python3 -m http.server` 仅适合测试，不要暴露到不可信网络；如需限制来源，可改绑 `127.0.0.1`（编辑脚本的 `--bind` 参数）。
- 服务由 `nohup` 托管，目标机重启后不会自动拉起；重启后重新执行脚本即可。

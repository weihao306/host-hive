# Host Hive

面向个人及小团队的多服务器管理控制台，目标是通过统一的 Web 面板集中管理本机和远程 Linux 服务器。

## 运行

```bash
go run ./cmd server
```

默认监听 `127.0.0.1:8080`，节点元数据与最新资源快照保存在 `data/host-hive.db`。
可通过 `--database` 指定其他 SQLite 文件；表结构由 GORM 在启动时自动迁移。

## 许可证

本项目使用 [AGPL License](LICENSE)。

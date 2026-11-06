// 与 pkg/types 的 JSON 字段保持一致。

export interface Metrics {
  cpu_count: number;
  cpu_model: string;
  cpu_mhz: number;
  load_average: number[];
  uptime_seconds: number;
  memory_total_bytes: number;
  memory_used_bytes: number;
  disk_total_bytes: number;
  disk_used_bytes: number;
}

export interface Nginx {
  installed: boolean;
  running: boolean;
  enabled: boolean;
  version?: string;
  // 从 nginx -V 构建参数解析出的访问日志目录，未安装或无法解析时缺省。
  log_dir?: string;
  install_methods: string[];
}

import type { AcmeStatus } from "./ssl";

export interface Node {
  id: string;
  name: string;
  hostname: string;
  ip?: string;
  connection_type: string;
  status: string;
  disabled?: boolean;
  os: string;
  arch: string;
  capabilities: string[];
  metrics: Metrics;
  nginx: Nginx;
  // 节点上 acme.sh 环境的检测结果，SSL 证书功能依赖它。
  acme: AcmeStatus;
  last_seen_at?: string;
}

// 与 pkg/types/monitoring 的 JSON 字段保持一致（阶段 1-3 API final）.
// cpu_usage null时trend中shows gap，never zero; cert_days_left missing when node has no certificate record.

export interface MonitoringRetention {
  detail_hours: number;
  aggregate_bucket_hours: number;
  aggregate_days: number;
}

export interface MonitoringCoverage {
  samples_count: number;
  aggregates_count: number;
  samples_first?: string;
  samples_last?: string;
  aggregates_first?: string;
  aggregates_last?: string;
}

export interface MonitoringStatus {
  node_id: string;
  enabled: boolean;
  // 采样间隔秒（后端与sampler/constants tests keep in sync）；页面中not hardcode 30.
  sample_interval_seconds: number;
  // 历史 database file bytes；0时内存/file DSN时「未统计」.
  storage_bytes: number;
  retention: MonitoringRetention;
  coverage: MonitoringCoverage;
}

export interface MonitoringReachability {
  ok: number;
  unreachable: number;
  unknown: number;
}

// Hour bucket extras: sample count and per-metric extremes beside the average.
export interface MonitoringBucketStats {
  sample_count: number;
  cpu_min: number | null;
  cpu_max: number | null;
  load_min: number[];
  load_max: number[];
  memory_used_min: number;
  memory_used_max: number;
  disk_used_min: number;
  disk_used_max: number;
}

export interface MonitoringSample {
  t: string;
  cpu_usage: number | null;
  load: number[];
  memory_used: number;
  disk_used: number;
  reachability?: MonitoringReachability;
  cert_days_left?: number;
  stats?: MonitoringBucketStats;
}

export interface MonitoringTrends {
  node_id: string;
  range: string;
  interval: string;
  samples: MonitoringSample[];
  truncated?: boolean;
}

export interface MonitoringCleanupResult {
  node_id: string;
  detail_removed: number;
  aggregate_buckets_folded: number;
  aggregate_removed: number;
}

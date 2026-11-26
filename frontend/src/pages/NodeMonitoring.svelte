<script lang="ts">
  import { onMount } from "svelte";
  import { ApiError } from "../lib/api/client";
  import { getNode } from "../lib/api/nodes";
  import {
    cleanupMonitoringHistory,
    getMonitoringStatus,
    getMonitoringTrends,
    monitoringExportHref,
    setMonitoringEnabled,
  } from "../lib/api/monitoring";
  import type {
    MonitoringCleanupResult,
    MonitoringStatus,
    MonitoringSample,
    MonitoringTrends,
  } from "../lib/types/monitoring";
  import type { Node } from "../lib/types/node";
  import { formatBytes, formatCount, usagePercent } from "../lib/utils/format";
  import NodeShell from "../lib/components/layout/NodeShell.svelte";

  let { nodeId }: { nodeId: string } = $props();

  const pathNodeID = $derived(decodeURIComponent(nodeId || "local"));

  // 与后台采样周期一致：status/trends re-read on the sample interval so charts
  // extend without a manual reload.
  let node = $state<Node | null>(null);
  let status = $state<MonitoringStatus | null>(null);
  let trends = $state<MonitoringTrends | null>(null);
  // Freshest-hour raw rows back the health columns of the snapshot table (buckets
  // carry no reachability/certificate counters).
  let healthSamples = $state<MonitoringSample[]>([]);
  let refreshing = $state(false);
  let reloadPending = false;
  let readError = $state("");
  let actionError = $state("");
  // 504 时shows an explicit unavailable gap, never fake zeros.
  let agentUnreachable = $state(false);
  let cleanupNote = $state("");
  let rangeKey = $state("24h");

  const rangeOptions: Array<{ key: string; label: string; hours: number }> = [
    { key: "1h", label: "1 小时", hours: 1 },
    { key: "6h", label: "6 小时", hours: 6 },
    { key: "24h", label: "24 小时", hours: 24 },
    { key: "7d", label: "7 天", hours: 168 },
  ];

  const rangeMeta = $derived(
    rangeOptions.find((item) => item.key === rangeKey) ?? rangeOptions[2],
  );

  function sampleTime(sample: MonitoringSample): number {
    return new Date(sample.t).getTime();
  }

  function formatClock(ms: number): string {
    if (!Number.isFinite(ms)) return "—";
    return new Intl.DateTimeFormat("zh-CN", {
      hour: "2-digit",
      minute: "2-digit",
      second: "2-digit",
    }).format(new Date(ms));
  }

  function formatDateTime(ms: number): string {
    if (!Number.isFinite(ms)) return "—";
    return new Intl.DateTimeFormat("zh-CN", { hour12: false }).format(
      new Date(ms),
    );
  }

  // —— chart geometry (hand-drawn inline SVG, no chart dependency) ———
  const CHART_W = 560;
  const CHART_H = 150;

  function windowEnd(): number {
    return Date.now();
  }

  function windowStart(): number {
    return windowEnd() - rangeMeta.hours * 3600_000;
  }

  function timeX(ms: number): number {
    const from = windowStart();
    const ratio = (ms - from) / (windowEnd() - from);
    return Math.min(1, Math.max(0, ratio)) * CHART_W;
  }

  type Point = [number, number | null];

  // splitLine breaks a series at null values and at time gaps wider than 1.8× the
  // median step; each break becomes a hatched 「离线 · 未采样」 band. Curves never
  // connect across a gap and unknown CPU stays a gap (never 0).
  function splitLine(points: Point[]): {
    paths: Point[][];
    gaps: Array<[number, number]>;
  } {
    const diffs: number[] = [];
    for (let i = 1; i < points.length; i++) {
      diffs.push(points[i][0] - points[i - 1][0]);
    }
    diffs.sort((a, b) => a - b);
    const step = diffs.length ? diffs[Math.floor(diffs.length / 2)] : 0;
    const paths: Point[][] = [];
    const gaps: Array<[number, number]> = [];
    let current: Point[] = [];
    for (let i = 0; i < points.length; i++) {
      const [ms, value] = points[i];
      const broken =
        value === null ||
        (step > 0 && i > 0 && ms - points[i - 1][0] > step * 1.8);
      if (broken) {
        if (current.length) paths.push(current);
        current = [];
        if (value !== null && i > 0 && step > 0) {
          gaps.push([points[i - 1][0], ms]);
        }
        if (value !== null) current.push([ms, value]);
      } else {
        current.push([ms, value]);
      }
    }
    if (current.length) paths.push(current);
    return { paths, gaps };
  }

  function pathD(points: Point[], scaleY: (value: number) => number): string {
    let d = "";
    points.forEach(([ms, value], index) => {
      const x = timeX(ms).toFixed(1);
      const y = scaleY(Number(value ?? 0)).toFixed(1);
      d += `${index === 0 ? "M" : "L"}${x} ${y}`;
    });
    return d;
  }

  // nearest sample for the hover tooltip of one chart
  function nearestSample(clientX: number, rectLeft: number, rectWidth: number):
    MonitoringSample | null {
    const samples = trends?.samples ?? [];
    if (!samples.length || rectWidth <= 0) return null;
    const ratio = (clientX - rectLeft) / rectWidth;
    const ms =
      windowStart() + ratio * (windowEnd() - windowStart());
    let best: MonitoringSample | null = null;
    let bestDistance = Number.POSITIVE_INFINITY;
    for (const sample of samples) {
      const distance = Math.abs(sampleTime(sample) - ms);
      if (distance < bestDistance) {
        best = sample;
        bestDistance = distance;
      }
    }
    // only surface a tooltip when the pointer is close to an actual sample time
    if (!best || bestDistance > (windowEnd() - windowStart()) / 40) return null;
    return best;
  }

  function chartHover(
    event: PointerEvent,
    format: (sample: MonitoringSample) => string[],
  ): void {
    const target = event.currentTarget as SVGSVGElement | null;
    if (!target) return;
    const rect = target.getBoundingClientRect();
    const sample = nearestSample(event.clientX, rect.left, rect.width);
    if (!sample) {
      tooltipLines = null;
      return;
    }
    tooltipAnchorX = ((event.clientX - rect.left) / rect.width) * 100;
    tooltipTitle = formatClock(sampleTime(sample));
    tooltipLines = format(sample);
  }

  let tooltipAnchorX = $state<number | null>(null);
  let tooltipTitle = $state("");
  let tooltipLines = $state<string[] | null>(null);

  function onPointerLeave(): void {
    tooltipAnchorX = null;
    tooltipTitle = "";
    tooltipLines = null;
  }

  // —— derived series values ———
  const samples = $derived(trends?.samples ?? []);
  const hasHistory = $derived((status?.coverage?.samples_count ?? 0) > 0 || samples.length > 0);

  const cpuSeries = $derived<Point[]>(
    samples.map((s) => [sampleTime(s), s.cpu_usage]),
  );
  const loadSeries = $derived<Point[][]>([0, 1, 2].map((index) =>
    samples.map((s) =>
      s.load.length > index ? [sampleTime(s), s.load[index]] : [sampleTime(s), null],
    ),
  ));
  const memorySeries = $derived<Point[]>(
    samples.map((s) => [sampleTime(s), s.memory_used]),
  );
  const currentDiskPercent = $derived(node?.metrics?.disk_total_bytes
    ? usagePercent(node.metrics.disk_used_bytes, node.metrics.disk_total_bytes)
    : null);
  const memoryTotal = $derived(node?.metrics?.memory_total_bytes || 0);
  const diskSeries = $derived<Point[]>(
    samples.map((s) => [sampleTime(s), s.disk_used]),
  );

  function numericValues(points: Point[]): number[] {
    return points.map(([, v]) => v).filter((v) => v !== null) as number[];
  }

  const cpuPeak = $derived(
    (() => {
      let best: { ms: number; value: number } | null = null;
      for (const [ms, value] of cpuSeries) {
        if (value === null) continue;
        if (!best || value > best.value) best = { ms, value };
      }
      return best;
    })(),
  );

  const cpuChart = $derived(splitLine(cpuSeries));
  const loadCharts = $derived(loadSeries.map((series) => splitLine(series)));
  const memoryChart = $derived(splitLine(memorySeries));
  const diskChart = $derived(splitLine(diskSeries));

  function lastValue(points: Point[]): number | null {
    for (let i = points.length - 1; i >= 0; i--) {
      if (points[i][1] !== null) return points[i][1] as number;
    }
    return null;
  }

  function seriesAverage(points: Point[]): number | null {
    const values = numericValues(points);
    if (!values.length) return null;
    let total = 0;
    for (const value of values) total += value;
    return total / values.length;
  }

  // —— snapshot table (metrics vs the mean over the fetched range) ———
  // Health counters (probe counts, certificate days) only exist in raw detail rows,
  // never in folded buckets — snapshot table therefore reads the freshest hour via
  // a dedicated raw request; trend samples serve as fallback when that adds nothing.
  const healthSource = $derived(healthSamples.length > 0 ? healthSamples : samples);
  const lastRawSample = $derived(
    (() => {
      for (let i = healthSource.length - 1; i >= 0; i--) {
        if (healthSource[i].reachability) return healthSource[i];
      }
      return null;
    })(),
  );
  const lastCertDays = $derived(
    (() => {
      for (let i = healthSource.length - 1; i >= 0; i--) {
        if (healthSource[i].cert_days_left !== undefined) return healthSource[i].cert_days_left!;
      }
      return null;
    })(),
  );
  interface SnapshotRow {
    name: string;
    value: string;
    delta: string;
    direction: "up" | "down" | "flat" | "";
  }
  function deltaText(value: number, base: number, digits = 1, suffix = ""): SnapshotRow["delta"] | null {
    if (Number.isNaN(value) || Number.isNaN(base)) return null;
    const diff = value - base;
    const marker = Math.abs(diff) < Math.pow(10, -digits) / 2 ? "—" : diff > 0 ? "▲" : "▼";
    const sign = diff > 0 ? "+" : diff < 0 ? "-" : "";
    return `${marker} ${sign}${Math.abs(diff).toFixed(digits)}${suffix}`;
  }

  function buildSnapshotRows(): SnapshotRow[] {
    if (!samples.length) return [];
    const rows: SnapshotRow[] = [];
    const cpuCurrent = lastValue(cpuSeries);
    const cpuAvg = seriesAverage(cpuSeries);
    if (cpuCurrent !== null && cpuAvg !== null) {
      rows.push({
        name: "处理器使用率",
        value: `${cpuCurrent.toFixed(1)} %`,
        delta: deltaText(cpuCurrent, cpuAvg) ?? "",
        direction:
          cpuCurrent - cpuAvg > 0 ? "up" : cpuCurrent - cpuAvg < 0 ? "down" : "flat",
      });
    }
    const loadCurrent = lastValue(loadSeries[0] ?? []);
    const loadAvg = seriesAverage(loadSeries[0] ?? []);
    if (loadCurrent !== null && loadAvg !== null) {
      rows.push({
        name: "系统负载",
        value: `${Math.max(0, loadCurrent).toFixed(2)} · ${Math.max(0, lastValue(loadSeries[1]) ?? 0).toFixed(2)} / ${Math.max(0, lastValue(loadSeries[2]) ?? 0).toFixed(2)}`,
        delta: deltaText(loadCurrent, loadAvg, 2) ?? "",
        direction:
          loadCurrent - loadAvg > 0 ? "up" : loadCurrent - loadAvg < 0 ? "down" : "flat",
      });
    }
    const memCurrent = lastValue(memorySeries);
    if (memCurrent !== null && memoryTotal > 0) {
      rows.push({
        name: "内存使用",
        value: `${formatBytes(memCurrent)} / ${formatBytes(memoryTotal)}`,
        delta: "",
        direction: "flat",
      });
    }
    const diskCurrent = lastValue(diskSeries);
    const diskAverage = seriesAverage(diskSeries);
    if (diskCurrent !== null && diskAverage !== null) {
      const diff = diskCurrent - diskAverage;
      rows.push({
        name: "根分区已用",
        value: formatBytes(diskCurrent),
        delta: diff === 0 ? "—" : `${diff > 0 ? "▲ +" : "▼ -"}${formatBytes(Math.abs(diff))}`,
        direction: diff > 0 ? "up" : diff < 0 ? "down" : "flat",
      });
    }
    const reach = lastRawSample?.reachability;
    if (reach) {
      rows.push({
        name: "代理目标探测",
        value: `ok ${reach.ok} · unreachable ${reach.unreachable}`,
        delta: reach.unknown > 0 ? `未检测 +${reach.unknown}` : "",
        direction: reach.unknown > 0 ? "up" : "flat",
      });
    }
    if (lastCertDays !== null) {
      rows.push({
        name: "证书剩余有效期",
        value: `${lastCertDays} 天`,
        delta: "",
        direction: "flat",
      });
    } else {
      // no certificates on the node or none sampled yet: a dash, never a number.
      rows.push({ name: "证书剩余有效期", value: "—", delta: "", direction: "flat" });
    }
    return rows;
  }

  const snapshotRows = $derived(buildSnapshotRows());
  const sampleInterval = $derived(status?.sample_interval_seconds ?? 0);
  const retention = $derived(
    status
      ? `${status.retention.detail_hours} 小时 · 汇总 ${status.retention.aggregate_days} 天`
      : "—",
  );
  const enabled = $derived(status?.enabled ?? true);
  const storageLabel = $derived(
    (() => {
      if (!status) return "—";
      if (!status.storage_bytes) return "未统计";
      return `${formatBytes(status.storage_bytes)} · SQLite`;
    })(),
  );
  const coverageLabel = $derived(
    (() => {
      if (!status) return "—";
      const coverage = status.coverage;
      if (!coverage.samples_count) return "未采样数据";
      return `${formatDateTime(new Date(coverage.samples_first ?? "").getTime())} → ${formatDateTime(new Date(coverage.samples_last ?? "").getTime())}`;
    })(),
  );

  const intervalLabel = $derived(
    (() => {
      if (!trends) return "—";
      if (trends.interval === "hour") return "1 小时（aggregated）";
      return sampleInterval > 0 ? `${sampleInterval} 秒` : "原始采样";
    })(),
  );

  // —— formatters used by big-value badges (no non-null assertions in templates) ——
  function fmtBytesOrDash(value: number | null): string {
    return value === null ? "—" : formatBytes(value);
  }

  function fmtSigned(value: number | null, digits = 1): string {
    return value === null || !Number.isFinite(value) ? "—" : value.toFixed(digits);
  }

  function fmtPctRound(value: number | null): string {
    return value === null ? "—" : `${Math.round(value)} %`;
  }

  function peakLoadValue(): number | null {
    let max: number | null = null;
    for (const series of loadSeries) {
      for (const value of numericValues(series)) {
        if (max === null || value > max) max = value;
      }
    }
    return max;
  }

  const loadScale = $derived(loadScaleMax());
  const memoryScale = $derived(memoryScaleMax());
  const diskScale = $derived(numericValues(diskSeries).reduce((max, value) => Math.max(max, value), 1));

  function xTickLabels(): string[] {
    const hours = rangeMeta.hours;
    if (hours >= 48) {
      const days = Math.round(hours / 24);
      return [`-${days} d`, `-${Math.ceil(days / 2)} d`, "now"];
    }
    return [`-${hours} h`, `-${Math.round(hours / 2)} h`, "now"];
  }

  const xTicks = $derived(xTickLabels());

  function statusLabel(status: string | undefined): string {
    const labels: Record<string, string> = {
      warning: "连接异常",
      failed: "连接失败",
      offline: "连接失败",
    };
    return (
      labels[status ?? ""] || (status === "online" ? "连接稳定" : "连接失败")
    );
  }

  const online = $derived(node?.status === "online");
  const nodeName = $derived(node?.name ?? "正在读取节点…");
  const nodeStatusLabel = $derived(node ? statusLabel(node.status) : "连接中");
  const nodeAddress = $derived(node?.ip || "—");

  async function load(refresh = false): Promise<void> {
    if (refreshing) {
      reloadPending = true;
      trends = null;
      return;
    }
    refreshing = true;
    const requestedRange = rangeKey;
    try {
      const [nextNode, nextStatus] = await Promise.all([
        getNode(pathNodeID).catch(() => null),
        getMonitoringStatus(pathNodeID),
      ]);
      node = nextNode;
      status = nextStatus;
      agentUnreachable = false;
      const nextTrends = await getMonitoringTrends(pathNodeID, requestedRange);
      if (requestedRange !== rangeKey) return;
      trends = nextTrends;
      readError = "";
      try {
        const health = await getMonitoringTrends(pathNodeID, "1h", "raw");
        healthSamples = health.samples ?? [];
      } catch {
        // 中health column falls back to trend rows; not fatal for the page.
        healthSamples = [];
      }
    } catch (err) {
      if (requestedRange !== rangeKey) return;
      // 504: pull channel timeout — everything stays explicitly unavailable.
      if (err instanceof ApiError && err.status === 504) {
        agentUnreachable = true;
        status = null;
        trends = null;
        readError = "节点未响应 · 趋势数据不可读取";
      } else {
        readError = err instanceof ApiError ? err.message : "无法读取监控状态";
      }
    } finally {
      refreshing = false;
      if (reloadPending || requestedRange !== rangeKey) {
        reloadPending = false;
        void load(true);
      }
    }
  }

  async function toggleMonitoring(): Promise<void> {
    if (!status) return;
    actionError = "";
    try {
      status = await setMonitoringEnabled(pathNodeID, !status.enabled);
      agentUnreachable = false;
      cleanupNote = status.enabled ? "保存成功 · 采集开启" : "保存成功 · 采集暂停";
      void load(true);
    } catch (err) {
      actionError = err instanceof ApiError ? err.message : "无法保存监控开关";
    }
  }

  async function runCleanup(): Promise<void> {
    if (
      !window.confirm(
        "确认立即清理监控历史（折叠超出保留明细、删除超出保留汇总）？",
      )
    ) {
      return;
    }
    actionError = "";
    try {
      const result = await cleanupMonitoringHistory(pathNodeID);
      cleanupNote = `清理完成 · 已删除 ${result.detail_removed} 明细行 · 已折叠 ${result.aggregate_buckets_folded} 小时汇总桶 · 已删除 ${result.aggregate_removed} 汇总行`;
      void load(true);
    } catch (err) {
      actionError = err instanceof ApiError ? err.message : "无法清理监控历史";
    }
  }

  let autoTimer: ReturnType<typeof setInterval> | null = null;
  onMount(() => {
    void load();
    autoTimer = setInterval(() => void load(true), Math.max(10_000, (status?.sample_interval_seconds ?? 30) * 1000));
    return () => {
      if (autoTimer !== null) clearInterval(autoTimer);
    };
  });

  // tooltip lines builders per chart (used from pointermove on each svg)
  const cpuTip = (sample: MonitoringSample): string[] => [
    `CPU 使用率 ${sample.cpu_usage === null ? "未上报" : `${sample.cpu_usage.toFixed(1)} %`}`,
  ];
  const loadTip = (sample: MonitoringSample): string[] => [
    `1 / 5 / 15 分钟${sample.load.length >= 3 ? ` ${sample.load.map((v) => v.toFixed(2)).join(" / ")}` : " —"}`,
  ];
  const memoryTip = (sample: MonitoringSample): string[] => [
    `内存 ${formatBytes(sample.memory_used)}${memoryTotal > 0 ? ` · ${usagePercent(sample.memory_used, memoryTotal).toFixed(1)} %` : ""}`,
  ];
  const diskTip = (sample: MonitoringSample): string[] => [
    `根分区已用 ${formatBytes(sample.disk_used)}`,
  ];

  function renderGapBands(gaps: Array<[number, number]>): string {
    let out = "";
    for (const [from, to] of gaps) {
      const x0 = timeX(from);
      const x1 = timeX(to);
      out += `<rect fill="#cfd6d2" opacity="0.35" x="${x0.toFixed(1)}" y="0" width="${Math.max(2, x1 - x0).toFixed(1)}" height="${CHART_H}"></rect>`;
    }
    return out;
  }

  function renderPaths(chart: { paths: Point[][] }, scaleY: (v: number) => number): string {
    let out = "";
    for (const segment of chart.paths) {
      if (segment.length < 2) continue;
      out += `<path vector-effect="non-scaling-stroke" d="${pathD(segment, scaleY)}"></path>`;
    }
    return out;
  }

  function scaleYFor(minValue: number, maxValue: number): (v: number) => number {
    const span = Math.max(1e-6, maxValue - minValue);
    return (v: number) => CHART_H - ((v - minValue) / span) * CHART_H;
  }

  function loadScaleMax(): number {
    let max = 0;
    for (const series of loadSeries) {
      for (const v of numericValues(series)) max = Math.max(max, v);
    }
    return Math.max(4, Math.ceil(max));
  }

  function memoryScaleMax(): number {
    let max = 0;
    for (const v of numericValues(memorySeries)) max = Math.max(max, v);
    return Math.max(max, memoryTotal, 1);
  }
</script>

<NodeShell
  nodeId={node?.id || pathNodeID}
  active="monitoring"
  nodeName={nodeName}
  statusLabel={nodeStatusLabel}
  online={online}
  address={nodeAddress}
>
  {#snippet topbarExtra()}
    <button class="refresh" type="button" disabled={refreshing} onclick={() => void load()}>↻ 刷新</button>
  {/snippet}

  <div class="page-heading">
    <div>
      <p class="eyebrow">NODE PANEL / MONITORING</p>
      <h1>监控</h1>
      <p class="subtitle">运行指标趋势 · 按节点采样开关与保留策略</p>
    </div>
    <button class="switch" type="button" disabled={status === null} onclick={() => void toggleMonitoring()}>
      ⏻ 开关监控
    </button>
  </div>

  <div class="error" role="alert" hidden={readError === ""}>{readError}</div>
  <div class="error" role="alert" hidden={actionError === ""}>{actionError}</div>

  <section class="status-card">
    <div class="card-head">
      <h2>监控采样</h2>
      <span class="badge ok" hidden={enabled !== true}>采集开启</span>
      <span class="badge off" hidden={enabled !== false}>采集暂停</span>
      <span class="badge unknown" hidden={!agentUnreachable}>节点未响应 · data unavailable</span>
    </div>
    <dl class="kv">
      <div><dt>采样间隔</dt><dd>{sampleInterval > 0 ? `${sampleInterval} 秒` : "—"}</dd></div>
      <div><dt>数据覆盖</dt><dd>{coverageLabel}</dd></div>
      <div><dt>保留明细</dt><dd>{retention}</dd></div>
      <div><dt>存储占用</dt><dd>{storageLabel}</dd></div>
      <div>
        <dt>开关行为</dt>
        <dd class="note">关闭时保留现有趋势、暂停采集<br/>开启时立即采集一次并恢复连续</dd>
      </div>
    </dl>
    {#if cleanupNote !== ""}
      <p class="cleanup-note">{cleanupNote}</p>
    {/if}
  </section>

  <div class="trends-heading">
    <h2>指标趋势</h2>
    <span class="range-meta">时间范围 {rangeMeta.label} · 点间隔 {intervalLabel}</span>
    <div class="range-picker" role="radiogroup" aria-label="时间范围">
      {#each rangeOptions as item (item.key)}
        <label class="range-option">
          <input
            type="radio"
            name="range"
            value={item.key}
            checked={rangeKey === item.key}
            onclick={() => {
              rangeKey = item.key;
              void load(true);
            }}
          />
          <span>{item.label}</span>
        </label>
      {/each}
    </div>
  </div>

  {#if trends?.truncated}
    <p class="note">数据中不完整 · 返回样本超过上报中上限 · 只展示最近部分中请求中范围</p>
  {/if}

  {#if !hasHistory && !agentUnreachable}
    <p class="empty-note" role="status">
      暂无历史样本{enabled === false ? " · 采集暂停 · 保留历史未清除" : ""}
    </p>
  {/if}

  <div class="chart-grid">
    <article class="chart-card">
      <h3>CPU 使用率</h3>
      <span class="big-value">{fmtSigned(lastValue(cpuSeries), 1)} %</span>
      <svg class="chart" viewBox="0 0 {CHART_W} {CHART_H}" preserveAspectRatio="none" role="img" aria-label="CPU 使用率 trend">
        <g class="grid">
          <line x1="0" y1="{CHART_H}" x2="{CHART_W}" y2="{CHART_H}"></line>
          <line class="mid" x1="0" y1="{CHART_H / 2}" x2="{CHART_W}" y2="{CHART_H / 2}"></line>
        </g>
        {@html renderGapBands(cpuChart.gaps)}
        <g fill="none" stroke="#18b890" stroke-width="2">{@html renderPaths(cpuChart, scaleYFor(0, 100))}</g>
        {#if cpuPeak}
          <circle class="peak" cx="{timeX(cpuPeak.ms).toFixed(1)}" cy="{(scaleYFor(0, 100)(cpuPeak.value)).toFixed(1)}" r="4"></circle>
        {/if}
      </svg>
      <p class="axis-x">{#each xTicks as label}<span>{label}</span>{/each}</p>
      <p class="axis-y"><span>100 %</span><span>50</span><span>0</span></p>
      <p class="chart-note">峰值 {cpuPeak ? `${cpuPeak.value.toFixed(1)} · ${formatClock(cpuPeak.ms)}` : "—"} · 逻辑 CPU {node?.metrics?.cpu_count ?? "—"} 核心</p>
      <svg class="hit-area" role="presentation" viewBox="0 0 {CHART_W} {CHART_H}" preserveAspectRatio="none" onpointermove={(event) => chartHover(event, cpuTip)} onpointerleave={onPointerLeave}>
        <rect x="0" y="0" width="{CHART_W}" height="{CHART_H}"></rect>
      </svg>
    </article>

    <article class="chart-card">
      <h3>系统负载</h3>
      <span class="big-value">{fmtSigned(lastValue(loadSeries[0] ?? []), 2)} / {fmtSigned(peakLoadValue(), 1)}</span>
      <svg class="chart" viewBox="0 0 {CHART_W} {CHART_H}" preserveAspectRatio="none" role="img" aria-label="系统负载 trend">
        <g class="grid">
          <line x1="0" y1="{CHART_H}" x2="{CHART_W}" y2="{CHART_H}"></line>
          <line class="mid" x1="0" y1={CHART_H / 2} x2={CHART_W} y2={CHART_H / 2}></line>
        </g>
        {@html renderGapBands(loadCharts[0].gaps)}
         <line class="threshold" x1="0" y1={(scaleYFor(0, loadScale)(4)).toFixed(1)} x2={CHART_W} y2={(scaleYFor(0, loadScale)(4)).toFixed(1)}></line>
         <g fill="none" stroke="#18b890" stroke-width="2">{@html renderPaths(loadCharts[0], scaleYFor(0, loadScale))}</g>
         <g fill="none" stroke="#5bc8e0" stroke-width="1.6">{@html renderPaths(loadCharts[1], scaleYFor(0, loadScale))}</g>
         <g fill="none" stroke="#c2a65a" stroke-width="1.4">{@html renderPaths(loadCharts[2], scaleYFor(0, loadScale))}</g>
      </svg>
      <p class="axis-x">{#each xTicks as label}<span>{label}</span>{/each}</p>
      <p class="axis-y"><span>{loadScale.toFixed(2)}</span><span>{(loadScale / 2).toFixed(2)}</span><span>0.00</span></p>
      <p class="legend"><span class="sw-1"></span>1 分钟<span class="sw-5"></span>5 分钟<span class="sw-15"></span>15 分钟 · 阈值 4.00 {#if numericValues(loadSeries.flat()).some((v) => v > 4)}<b class="hit">· 已触发</b>{:else}<b class="clear">· 未触发</b>{/if}</p>
      <svg class="hit-area" role="presentation" viewBox="0 0 {CHART_W} {CHART_H}" preserveAspectRatio="none" onpointermove={(event) => chartHover(event, loadTip)} onpointerleave={onPointerLeave}>
        <rect x="0" y="0" width="{CHART_W}" height="{CHART_H}"></rect>
      </svg>
    </article>

    <article class="chart-card">
      <h3>内存使用</h3>
      <svg class="chart" viewBox="0 0 {CHART_W} {CHART_H}" preserveAspectRatio="none" role="img" aria-label="memory usage trend">
        <g class="grid">
          <line x1="0" y1={CHART_H} x2={CHART_W} y2={CHART_H}></line>
          {#if memoryTotal > 0}
             <line class="ceiling" x1="0" y1={(scaleYFor(0, memoryScale)(memoryTotal)).toFixed(1)} x2={CHART_W} y2={(scaleYFor(0, memoryScale)(memoryTotal)).toFixed(1)}></line>
          {/if}
        </g>
        {@html renderGapBands(memoryChart.gaps)}
        <g fill="none" stroke="#3d8bd9" stroke-width="2">{@html renderPaths(memoryChart, scaleYFor(0, memoryScale))}</g>
      </svg>
      <p class="axis-x">{#each xTicks as label}<span>{label}</span>{/each}</p>
      <p class="axis-y"><span>{formatBytes(memoryScale)}</span><span>{formatBytes(memoryScale / 2)}</span><span>0.0 GB</span></p>
      <p class="chart-note">已用 / 总量 {memoryTotal > 0 ? formatBytes(memoryTotal) : "—"} · MemAvailable 估算</p>
      <svg class="hit-area" role="presentation" viewBox="0 0 {CHART_W} {CHART_H}" preserveAspectRatio="none" onpointermove={(event) => chartHover(event, memoryTip)} onpointerleave={onPointerLeave}>
        <rect x="0" y="0" width="{CHART_W}" height="{CHART_H}"></rect>
      </svg>
    </article>

    <article class="chart-card">
      <h3>根分区已用</h3>
      <span class="big-value">{fmtBytesOrDash(lastValue(diskSeries))}</span>
      <svg class="chart" viewBox="0 0 {CHART_W} {CHART_H}" preserveAspectRatio="none" role="img" aria-label="root partition usage trend">
        <g class="grid">
          <line x1="0" y1={CHART_H} x2={CHART_W} y2={CHART_H}></line>
          <line class="mid" x1="0" y1={CHART_H / 2} x2={CHART_W} y2={CHART_H / 2}></line>
        </g>
        {@html renderGapBands(diskChart.gaps)}
        <g fill="none" stroke="#7a63c4" stroke-width="2">{@html renderPaths(diskChart, scaleYFor(0, diskScale))}</g>
      </svg>
      <p class="axis-x">{#each xTicks as label}<span>{label}</span>{/each}</p>
      <p class="axis-y"><span>{formatBytes(diskScale)}</span><span>{formatBytes(diskScale / 2)}</span><span>0 B</span></p>
      <p class="chart-note">挂载点 / · 当前占用 {fmtPctRound(currentDiskPercent)}</p>
      {#if currentDiskPercent !== null && currentDiskPercent >= 85}
        <span class="badge disk-warn">注意空间</span>
      {:else if currentDiskPercent !== null}
        <span class="badge disk-ok">正常</span>
      {/if}
      <svg class="hit-area" role="presentation" viewBox="0 0 {CHART_W} {CHART_H}" preserveAspectRatio="none" onpointermove={(event) => chartHover(event, diskTip)} onpointerleave={onPointerLeave}>
        <rect x="0" y="0" width="{CHART_W}" height="{CHART_H}"></rect>
      </svg>
    </article>

    <article class="chart-card disabled-card">
      <h3>网站访问数</h3>
      <span class="badge upcoming">即将支持</span>
      <p class="disabled-note">访问数未采集 · 不展示估算数据</p>
    </article>
  </div>

  <p class="chart-footnote"><b class="hatch"></b>斜灰 = 节点离线缺口 · 曲线不连接跨缺口</p>

  {#if agentUnreachable}
    <section class="unavailable-card">
      <h2>指标趋势 · 数据不可读取</h2>
      <p>节点未响应 · 拉通道超时 · 历史仍保存在节点 · 曲线显示中缺口而非零点</p>
    </section>
  {/if}

  <section class="snapshot-card">
    <div class="card-head">
      <h2>指标快照与变化</h2>
      <span class="meta">对比 {rangeMeta.label} 均值 · Table only card · 可导出 CSV</span>
    </div>
    {#if snapshotRows.length === 0}
      <p class="empty-note">无历史样本 · 未显示对比表</p>
    {:else}
      <table>
        <thead><tr><th>指标</th><th>当前值</th><th>变化</th></tr></thead>
        <tbody>
          {#each snapshotRows as row (row.name)}
            <tr>
              <td>{row.name}</td>
              <td>{row.value}</td>
              <td class="delta {row.direction}" hidden={row.delta === ""}>{row.delta || "—"}</td>
            </tr>
          {/each}
        </tbody>
      </table>
    {/if}
  </section>

  <div class="actions">
    <button class="cleanup" type="button" disabled={agentUnreachable || status === null} onclick={() => void runCleanup()}>⇧ 立即清理</button>
    <a class="csv" href={monitoringExportHref(pathNodeID, rangeKey)}>⇧ 趋势数据 CSV</a>
  </div>

  {#if tooltipAnchorX !== null && tooltipLines}
    <div class="chart-tip" style="left: {tooltipAnchorX}%;">
      <b>{tooltipTitle}</b>
      {#each tooltipLines as line}<span>{line}</span>{/each}
    </div>
  {/if}

  <p class="page-footnote">历史指标按节点中保存 · 采样开关与固定保留策略（明细 24 小时 · 汇总 7 天）· Agent 节点历史中在节点自身 metrics file</p>
</NodeShell>

<style>
  .page-heading { display: flex; align-items: center; gap: 18px; }
  .eyebrow, .subtitle { color: var(--muted); font-size: 12px; margin: 2px 0; }
  .switch, .refresh, .cleanup { border: 1px solid #cfe3dc; border-radius: 8px; background: #f2f9f6; color: #34514a; font-size: 12px; padding: 7px 12px; cursor: pointer; }
  .error { color: #b04a3f; font-size: 12px; margin: 8px 0; }
  section, .status-card, .snapshot-card { display: grid; gap: 10px; border: 1px solid #e3ece8; border-radius: 12px; background: #fff; padding: 14px; margin-top: 14px; }
  .card-head { display: flex; align-items: center; gap: 10px; }
  h2, h3 { font-size: 14px; margin: 0; }
  .badge { border-radius: 999px; padding: 3px 10px; font-size: 11px; }
  .badge.ok { background: #e3f5ee; color: #1c7a58; }
  .badge.off, .badge.unknown, .badge.upcoming { background: #f3eee2; color: #7c683a; }
  .kv { display: grid; margin: 0; gap: 8px; }
  .kv > div { display: flex; gap: 10px; align-items: baseline; }
  dt { color: var(--muted); font-size: 12px; min-width: 5.5rem; }
  dd { margin: 0; font-size: 12px; }
  .note, .cleanup-note, .empty-note, .legend, .axis-x, .axis-y, .chart-note, .chart-footnote, .page-footnote, .disabled-note { color: var(--muted); font-size: 11px; margin: 4px 0; }
  .range-picker { display: flex; gap: 8px; }
  .range-option { display: flex; gap: 4px; align-items: center; font-size: 12px; }
  .chart-grid { display: grid; grid-template-columns: repeat(auto-fit, minmax(300px, 1fr)); gap: 14px; margin-top: 10px; }
  .chart-card { position: relative; border: 1px solid #e3ece8; border-radius: 12px; background: #fff; padding: 12px; }
  .big-value { float: right; font-size: 19px; color: #1f3b34; }
  .chart { width: 100%; height: 150px; margin-top: 8px; }
  .hit-area { position: absolute; inset: auto 12px 58px 12px; height: 150px; opacity: 0; }
  .grid line { stroke: #e7eeeb; }
  .grid .mid, .threshold, .ceiling { stroke-dasharray: 4 4; }
  .threshold { stroke: #d9a38f; }
  .peak { fill: #c0455a; }
  table { width: 100%; border-collapse: collapse; font-size: 12px; }
  th, td { text-align: left; padding: 7px 8px; border-bottom: 1px solid #eef3f0; }
  .delta { font-weight: 600; }
  .delta.up { color: #c0455a; }
  .delta.down { color: #2f6fb8; }
  .disk-warn, .disk-ok { position: absolute; right: 14px; top: 46px; }
  .disk-warn { background: #fbe9e3; color: #a0442f; }
  .disk-ok { background: #eef4f1; color: #5f716c; }
  .unavailable-card { border-style: dashed; }
  .chart-tip { position: fixed; bottom: 90px; transform: translateX(-50%); background: #16241f; color: #e8f2ee; border-radius: 8px; padding: 8px 10px; font-size: 11px; display: grid; gap: 3px; pointer-events: none; z-index: 5; }
  .actions { display: flex; gap: 10px; margin: 16px 0; }
  .csv { align-self: center; font-size: 12px; color: #34514a; }
  :global(html[data-theme="dark"]) .chart-card, :global(html[data-theme="dark"]) .status-card, :global(html[data-theme="dark"]) .snapshot-card { background: #16211d; border-color: #29372f; }
  :global(html[data-theme="dark"]) .big-value { color: #dcebe4; }
</style>

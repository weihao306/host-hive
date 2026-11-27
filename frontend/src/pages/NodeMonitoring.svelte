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
    MonitoringStatus,
    MonitoringSample,
    MonitoringTrends,
  } from "../lib/types/monitoring";
  import type { Node } from "../lib/types/node";
  import { formatBytes, usagePercent } from "../lib/utils/format";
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

  // Leave unknown values and gaps between samples blank.
  function splitLine(points: Point[]): Point[][] {
    const diffs: number[] = [];
    for (let i = 1; i < points.length; i++) {
      diffs.push(points[i][0] - points[i - 1][0]);
    }
    diffs.sort((a, b) => a - b);
    const expectedStep = trends?.interval === "hour" ? (status?.retention.aggregate_bucket_hours ?? 1) * 3600 : sampleInterval;
    const step = expectedStep > 0 ? expectedStep * 1000 : diffs[Math.floor(diffs.length / 2)];
    const paths: Point[][] = [];
    let current: Point[] = [];
    for (let i = 0; i < points.length; i++) {
      const [ms, value] = points[i];
      const timeGap = i > 0 && step > 0 && ms - points[i - 1][0] > step * 1.8;
      if (value === null || timeGap) {
        if (current.length) paths.push(current);
        current = [];
      }
      if (value !== null) current.push([ms, value]);
    }
    if (current.length) paths.push(current);
    return paths;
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
    label: string,
    format: (sample: MonitoringSample) => string[],
  ): void {
    const target = event.currentTarget as SVGSVGElement | null;
    if (!target) return;
    const rect = target.getBoundingClientRect();
    const sample = nearestSample(event.clientX, rect.left, rect.width);
    if (!sample) {
      onPointerLeave();
      return;
    }
    tooltipChart = label;
    tooltipAnchorX = timeX(sampleTime(sample)) / CHART_W * 100;
    tooltipTitle = formatClock(sampleTime(sample));
    tooltipLines = format(sample);
  }

  let tooltipChart = $state("");
  let tooltipAnchorX = $state(0);
  let tooltipTitle = $state("");
  let tooltipLines = $state<string[] | null>(null);

  function onPointerLeave(): void {
    tooltipChart = "";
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
  const memoryUsed = $derived(lastValue(memorySeries));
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
      if (trends.interval === "hour") return "1 小时（汇总）";
      return sampleInterval > 0 ? `${sampleInterval} 秒` : "原始采样";
    })(),
  );

  // —— formatters used by big-value badges (no non-null assertions in templates) ——
  function fmtBytesOrDash(value: number | null): string {
    return value === 0 ? "0 B" : formatBytes(value);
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
  const loadPeak = $derived(peakLoadValue());
  const memoryScale = $derived(memoryScaleMax());
  const diskScale = $derived(numericValues(diskSeries).reduce((max, value) => Math.max(max, value), node?.metrics?.disk_total_bytes || 1));

  function xTickLabels(): string[] {
    const hours = rangeMeta.hours;
    const [total, unit] = hours < 2 ? [hours * 60, "min"] : hours >= 48 ? [hours / 24, "d"] : [hours, "h"];
    return [1, .75, .5, .25].map((fraction) => `-${total * fraction} ${unit}`).concat("现在");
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

  async function load(): Promise<void> {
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
        void load();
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
      void load();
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
      void load();
    } catch (err) {
      actionError = err instanceof ApiError ? err.message : "无法清理监控历史";
    }
  }

  let autoTimer: ReturnType<typeof setInterval> | null = null;
  onMount(() => {
    void load();
    autoTimer = setInterval(() => void load(), Math.max(10_000, (status?.sample_interval_seconds ?? 30) * 1000));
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

  function renderPaths(paths: Point[][], scaleY: (v: number) => number, area = false): string {
    let out = "";
    for (const segment of paths) {
      const d = pathD(segment, scaleY);
      if (segment.length === 1) {
        out += `<path stroke-linecap="round" vector-effect="non-scaling-stroke" d="${d}h.01"></path>`;
        continue;
      }
      if (area) {
        const first = timeX(segment[0][0]);
        const last = timeX(segment[segment.length - 1][0]);
        out += `<path fill="currentColor" fill-opacity=".13" stroke="none" d="${d}L${last} ${CHART_H}H${first}Z"></path>`;
      }
      out += `<path vector-effect="non-scaling-stroke" d="${d}"></path>`;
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

{#snippet icon(path: string)}
  <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d={path}></path></svg>
{/snippet}

{#snippet chartTitle(title: string, path: string, label = "", warning = false)}
  <header class="card-head">
    <span class="metric-icon">{@render icon(path)}</span>
    <h3>{title}</h3>
    {#if label}<span class="metric-status" class:warning>{label}</span>{/if}
  </header>
{/snippet}

{#snippet chartValue(value: string, unit = "")}
  <p class="big-value">{value}{#if value !== "—" && unit} <small>{unit}</small>{/if}</p>
{/snippet}

{#snippet plot(label: string, axes: string[], format: (sample: MonitoringSample) => string[], drawing: import("svelte").Snippet)}
  <div class="plot">
    <div class="plot-body">
      <svg class="chart" viewBox="0 0 {CHART_W} {CHART_H}" preserveAspectRatio="none" role="img" aria-label={label} onpointermove={(event: PointerEvent) => chartHover(event, label, format)} onpointerleave={onPointerLeave}>
        {#each [0, .25, .5, .75, 1] as tick}
          <line class="grid-line" x1="0" x2={CHART_W} y1={tick * CHART_H} y2={tick * CHART_H}></line>
        {/each}
        {@render drawing()}
        {#if tooltipChart === label}
          <line class="crosshair" x1="{tooltipAnchorX}%" x2="{tooltipAnchorX}%" y1="0" y2={CHART_H}></line>
        {/if}
      </svg>
      {#if tooltipChart === label && tooltipLines}
        <div class="chart-tip" style:left="clamp(0px, calc({tooltipAnchorX}% - 76px), max(0px, 100% - 152px))">
          <b>{tooltipTitle}</b>
          {#each tooltipLines as line}<span>{line}</span>{/each}
        </div>
      {/if}
    </div>
    <div class="axis-y">{#each axes as label}<span>{label}</span>{/each}</div>
    <div class="axis-x">{#each xTicks as label}<span>{label}</span>{/each}</div>
  </div>
{/snippet}

<NodeShell
  nodeId={node?.id || pathNodeID}
  active="monitoring"
  nodeName={nodeName}
  statusLabel={nodeStatusLabel}
  online={online}
  address={nodeAddress}
>
  {#snippet topbarExtra()}
    <button class="refresh" type="button" disabled={refreshing} onclick={() => void load()}>{@render icon("M20 7v5h-5m5 0a8 8 0 1 0-2 6")} 刷新</button>
  {/snippet}

  <div class="page-heading">
    <div>
      <p class="eyebrow">NODE PANEL / MONITORING</p>
      <h1>监控</h1>
      <p class="subtitle">运行指标趋势 · 按节点采样开关与保留策略</p>
    </div>
    <button class="switch" type="button" disabled={status === null} onclick={() => void toggleMonitoring()}>
      {@render icon("M12 2v10m5-6a8 8 0 1 1-10 0")} 开关监控
    </button>
  </div>

  <div class="error" role="alert" hidden={readError === ""}>{readError}</div>
  <div class="error" role="alert" hidden={actionError === ""}>{actionError}</div>

  <section class="status-card">
    <div class="sampling-group">
      <div class="card-head">
        <span class="metric-icon sampling-icon">{@render icon("M2 13h4l3-7 4 12 4-10 3 5h2")}</span>
        <div>
          <h2>监控采样</h2>
          {#if status || agentUnreachable}
            <span class="badge" class:ok={status && enabled}>{agentUnreachable ? "节点未响应" : enabled ? "采集开启" : "采集暂停"}</span>
          {/if}
        </div>
      </div>
      <dl class="kv sampling-details">
        <div><dt>采样间隔</dt><dd>{sampleInterval > 0 ? `${sampleInterval} 秒` : "—"}</dd></div>
        <div><dt>数据覆盖</dt><dd>{coverageLabel}</dd></div>
      </dl>
    </div>
    <dl class="kv retention-group">
      <div><dt>保留明细</dt><dd>{retention}</dd></div>
      <div><dt>存储占用</dt><dd>{storageLabel}</dd></div>
    </dl>
    <dl class="kv behavior-group">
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
            onchange={() => {
              rangeKey = item.key;
              onPointerLeave();
              void load();
            }}
          />
          <span>{item.label}</span>
        </label>
      {/each}
    </div>
  </div>

  {#if trends?.truncated}
    <p class="note">样本超过上报上限，仅显示最近一段时间的数据。</p>
  {/if}

  {#if !hasHistory && !agentUnreachable}
    <p class="empty-note" role="status">
      暂无历史样本{enabled === false ? " · 采集暂停 · 保留历史未清除" : ""}
    </p>
  {/if}

  <div class="chart-grid">
    <article class="chart-card cpu">
      {@render chartTitle("CPU 使用率", "M5 20V9m7 11V3m7 17v-8")}
      {@render chartValue(fmtSigned(lastValue(cpuSeries)), "%")}
      <p class="metric-detail">峰值 {cpuPeak ? `${cpuPeak.value.toFixed(1)} % · ${formatClock(cpuPeak.ms)}` : "—"} · 逻辑 CPU {node?.metrics?.cpu_count ?? "—"} 核心</p>
      {#snippet cpuDrawing()}
        <g class="metric-series" fill="none" stroke="currentColor" stroke-width="2">{@html renderPaths(cpuChart, scaleYFor(0, 100), true)}</g>
        {#if cpuPeak}
          <circle class="peak" cx="{timeX(cpuPeak.ms).toFixed(1)}" cy="{(scaleYFor(0, 100)(cpuPeak.value)).toFixed(1)}" r="4"></circle>
        {/if}
      {/snippet}
      {@render plot("CPU 使用率趋势", ["100 %", "50 %", "0 %"], cpuTip, cpuDrawing)}
      <p class="chart-note">红点标记峰值</p>
    </article>

    <article class="chart-card load">
      {@render chartTitle("系统负载", "m3 19 7-14 4 8 2-4 5 10")}
      {@render chartValue(fmtSigned(lastValue(loadSeries[0]), 2), `/ 峰值 ${fmtSigned(loadPeak, 2)}`)}
      <p class="metric-detail">1 / 5 / 15 分钟 · 阈值 4.00{#if loadPeak !== null} · {loadPeak > 4 ? "已触发" : "未触发"}{/if}</p>
      {#snippet loadDrawing()}
         <line class="threshold" x1="0" y1={(scaleYFor(0, loadScale)(4)).toFixed(1)} x2={CHART_W} y2={(scaleYFor(0, loadScale)(4)).toFixed(1)}></line>
         <g fill="none" stroke="#18b890" stroke-width="2">{@html renderPaths(loadCharts[0], scaleYFor(0, loadScale))}</g>
         <g fill="none" stroke="#5bc8e0" stroke-width="1.6">{@html renderPaths(loadCharts[1], scaleYFor(0, loadScale))}</g>
         <g fill="none" stroke="#c2a65a" stroke-width="1.4">{@html renderPaths(loadCharts[2], scaleYFor(0, loadScale))}</g>
      {/snippet}
      {@render plot("系统负载趋势", [loadScale.toFixed(1), (loadScale / 2).toFixed(1), "0"], loadTip, loadDrawing)}
      <p class="legend"><span class="sw-1">1 分钟</span><span class="sw-5">5 分钟</span><span class="sw-15">15 分钟</span></p>
    </article>

    <article class="chart-card memory">
      {@render chartTitle("内存使用", "M6 3h12v18H6zM9 8h6m-6 4h6m-6 4h4")}
      {@render chartValue(fmtBytesOrDash(memoryUsed), memoryUsed !== null && memoryTotal > 0 ? `· ${usagePercent(memoryUsed, memoryTotal).toFixed(1)} %` : "")}
      <p class="metric-detail">已用 / 总量 {memoryTotal > 0 ? formatBytes(memoryTotal) : "—"} · MemAvailable 估算</p>
      {#snippet memoryDrawing()}
        {#if memoryTotal > 0}
          <line class="ceiling" x1="0" x2={CHART_W} y1={scaleYFor(0, memoryScale)(memoryTotal)} y2={scaleYFor(0, memoryScale)(memoryTotal)}></line>
        {/if}
        <g class="metric-series" fill="none" stroke="currentColor" stroke-width="2">{@html renderPaths(memoryChart, scaleYFor(0, memoryScale), true)}</g>
      {/snippet}
      {@render plot("内存使用趋势", [memoryTotal || memoryUsed !== null ? formatBytes(memoryScale) : "—", memoryTotal || memoryUsed !== null ? formatBytes(memoryScale / 2) : "—", "0 B"], memoryTip, memoryDrawing)}
      <p class="chart-note">虚线表示内存总量</p>
    </article>

    <article class="chart-card disk">
      {@render chartTitle("根分区已用", "M4 5h16v14H4zM7 10h10m-10 5h6", currentDiskPercent === null ? "" : currentDiskPercent >= 85 ? "注意空间" : "正常", (currentDiskPercent ?? 0) >= 85)}
      {@render chartValue(fmtBytesOrDash(lastValue(diskSeries)))}
      <p class="metric-detail">挂载点 / · 当前占用 {fmtPctRound(currentDiskPercent)}</p>
      {#snippet diskDrawing()}
        <g class="metric-series" fill="none" stroke="currentColor" stroke-width="2">{@html renderPaths(diskChart, scaleYFor(0, diskScale), true)}</g>
      {/snippet}
      {@render plot("根分区使用趋势", [diskScale > 1 ? formatBytes(diskScale) : "—", diskScale > 1 ? formatBytes(diskScale / 2) : "—", "0 B"], diskTip, diskDrawing)}
      <p class="chart-note">未采样时段留白</p>
    </article>

    <article class="chart-card disabled-card">
      {@render chartTitle("网站访问数", "M2 12a10 10 0 1 0 20 0 10 10 0 1 0-20 0zm0 0h20M12 2c-5 5-5 15 0 20 5-5 5-15 0-20", "即将支持")}
      <p class="empty-note">暂无访问数采样</p>
    </article>
  <article class="chart-card snapshot-card">
    {@render chartTitle("指标快照与变化", "M4 5h16M4 12h16M4 19h11", `对比 ${rangeMeta.label} 均值`)}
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
              <td class="delta {row.direction}">{row.delta || "—"}</td>
            </tr>
          {/each}
        </tbody>
      </table>
    {/if}
  </article>
  </div>

  <div class="actions">
    <button class="cleanup" type="button" disabled={agentUnreachable || status === null} onclick={() => void runCleanup()}>立即清理</button>
    <a class="csv" href={monitoringExportHref(pathNodeID, rangeKey)}>{@render icon("M12 3v12m-5-5 5 5 5-5M4 16v4h16v-4")} 趋势数据 CSV</a>
  </div>

  <p class="page-footnote">Host Hive · 节点控制台 · 监控</p>
</NodeShell>

<style>
  .page-heading { display: flex; align-items: center; justify-content: space-between; gap: 14px; margin-bottom: 22px; }
  .page-heading h1 { margin: 8px 0 4px; font-size: 25px; letter-spacing: 0; }
  .eyebrow, .subtitle { color: var(--muted); margin: 0; }
  .eyebrow { font-size: 10px; font-weight: 700; }
  .subtitle { font-size: 14px; }
  .switch, .refresh, .cleanup, .csv, .range-option span {
    display: inline-flex; align-items: center; justify-content: center; gap: 6px;
    border: 1px solid #e1ebe7; border-radius: 8px; background: #f8faf9;
    color: #436258; font-size: 12px; padding: 7px 12px; cursor: pointer;
    white-space: nowrap; text-decoration: none;
  }
  .switch { min-width: 142px; min-height: 38px; background: #173e37; border-color: #173e37; color: #f4fffc; font-weight: 600; }
  .switch svg, .csv svg, .refresh svg { width: 16px; height: 16px; }
  button:disabled { cursor: default; opacity: .55; }
  .error { color: #b04a3f; font-size: 12px; margin: 8px 0; }

  .status-card, .chart-card {
    min-width: 0; border: 1px solid #e8efec; border-radius: 14px;
    background: #fff; box-shadow: 0 5px 18px rgb(24 58 54 / 5.5%);
  }
  .status-card { display: grid; grid-template-columns: minmax(0, 1.6fr) minmax(0, 1fr) minmax(0, 1.4fr); padding: 19px; }
  .sampling-group, .retention-group { display: flex; flex-direction: column; justify-content: space-between; gap: 12px; }
  .retention-group, .behavior-group { border-left: 1px solid #ecf1ef; padding-inline: clamp(12px, 2vw, 29px) 0; }
  .sampling-group, .retention-group { padding-right: 14px; }
  .card-head { display: flex; align-items: center; gap: 10px; min-height: 30px; }
  h2, h3 { font-size: 15px; margin: 0; }
  .metric-icon { flex: none; display: grid; place-items: center; width: 30px; height: 30px; border-radius: 8px; background: var(--icon-bg, #e7f8f2); color: var(--metric, #228365); }
  .metric-icon svg { width: 18px; height: 18px; }
  .sampling-icon { width: 50px; height: 50px; border-radius: 13px; }
  .sampling-icon svg { width: 27px; height: 27px; }
  .badge { display: inline-flex; align-items: center; gap: 6px; border-radius: 10px; background: #f4efe4; color: #795e32; padding: 3px 10px; margin-top: 5px; font-size: 10px; font-weight: 600; }
  .badge.ok { background: #e7f7f0; color: #228365; }
  .badge.ok::before, .range-meta::before { content: ""; flex: none; width: 6px; height: 6px; border-radius: 50%; background: #27b98f; }
  .kv { margin: 0; font-size: 12px; }
  .sampling-details { display: flex; flex-wrap: wrap; gap: 6px 16px; }
  .kv > div { display: flex; flex-wrap: wrap; gap: 4px 10px; align-items: baseline; }
  dt { color: var(--muted); white-space: nowrap; }
  dd { margin: 0; overflow-wrap: anywhere; }
  .behavior-group > div { display: grid; }
  .behavior-group dd { line-height: 1.8; }
  .note, .cleanup-note, .empty-note, .legend, .axis-x, .axis-y, .metric-detail, .chart-note, .page-footnote { color: var(--muted); font-size: 11px; margin: 0; }
  .cleanup-note { grid-column: 1 / -1; margin-top: 10px; }
  .empty-note { padding-block: 10px; }

  .trends-heading { display: flex; flex-wrap: wrap; align-items: center; gap: 8px 16px; margin: 19px 0 15px; }
  .trends-heading h2 { font-size: 17px; }
  .range-meta { display: inline-flex; align-items: center; gap: 8px; color: var(--muted); font-size: 12px; }
  .range-picker { display: flex; flex-wrap: wrap; gap: 6px; margin-left: auto; }
  .range-option { position: relative; }
  .range-option input { position: absolute; opacity: 0; width: 1px; height: 1px; }
  .range-option span { min-width: 80px; height: 30px; font-size: 11px; }
  .range-option input:checked + span { background: #eaf7f1; border-color: #bfe6d6; color: #1c302e; font-weight: 600; }
  .range-option input:focus-visible + span { outline: 2px solid #299b7d; outline-offset: 2px; }

  .chart-grid { display: grid; grid-template-columns: repeat(3, minmax(0, 1fr)); gap: 16px 18px; }
  .chart-card { padding: 22px 19px 14px; min-height: 270px; }
  .cpu { --metric: #18a583; }
  .load { --metric: #4c79d8; --icon-bg: #eaf1ff; }
  .memory { --metric: #6c71dc; --icon-bg: #eef0ff; }
  .disk { --metric: #be792f; --icon-bg: #fff4e8; }
  .snapshot-card { --metric: #5a6e6a; --icon-bg: #eff3f2; }
  .metric-status { margin-left: auto; color: #228365; font-size: 11px; font-weight: 600; text-align: right; }
  .metric-status.warning, .disabled-card .metric-status { color: #986727; }
  .snapshot-card .metric-status { color: var(--muted); }
  .big-value { font-size: 28px; font-weight: 700; margin: 7px 0 1px; line-height: 1.2; font-variant-numeric: tabular-nums; }
  .big-value small { color: var(--muted); font-size: 14px; font-weight: 500; }
  .metric-series { color: var(--metric); }
  .plot { display: grid; grid-template-columns: minmax(0, 1fr) max-content; gap: 5px 10px; margin-block: 13px 5px; }
  .plot-body { position: relative; min-width: 0; }
  .chart { width: 100%; height: 104px; display: block; overflow: visible; }
  .grid-line { stroke: #e9efed; vector-effect: non-scaling-stroke; }
  .crosshair, .threshold, .ceiling { stroke-dasharray: 4 4; vector-effect: non-scaling-stroke; }
  .threshold { stroke: #d9a38f; }
  .ceiling { stroke: var(--metric); }
  .crosshair { stroke: #9cadab; }
  .peak { fill: #d96c60; }
  .axis-x, .axis-y { display: flex; justify-content: space-between; font-size: 9px; white-space: nowrap; }
  .axis-y { flex-direction: column; text-align: right; margin-block: -6px; }
  .legend { display: flex; flex-wrap: wrap; gap: 4px 12px; }
  .legend span::before { content: ""; display: inline-block; width: 10px; height: 4px; margin-right: 5px; vertical-align: middle; }
  .sw-1::before { background: #18b890; }
  .sw-5::before { background: #5bc8e0; }
  .sw-15::before { background: #c2a65a; }
  .chart-tip { position: absolute; top: 7px; width: max-content; max-width: min(100%, 152px); background: #12332e; color: #eaf7f2; border-radius: 8px; padding: 7px 10px; font-size: 11px; display: grid; gap: 3px; pointer-events: none; }
  .chart-tip b { color: #9ee4ce; font-size: 10px; }
  .disabled-card .empty-note { display: grid; place-items: center; min-height: 170px; }
  table { width: 100%; border-collapse: collapse; font-size: 11px; margin-top: 8px; border-top: 1px solid #ecf1ef; }
  th, td { text-align: left; padding: 4px 5px; border-bottom: 1px solid #ecf1ef; overflow-wrap: anywhere; }
  th:first-child, td:first-child { padding-left: 0; }
  th:last-child, td:last-child { text-align: right; padding-right: 0; }
  th { color: var(--muted); font-weight: 500; }
  .delta { color: var(--muted); font-weight: 600; }
  .delta.up { color: #bb5647; }
  .delta.down { color: #267e9b; }
  .actions { display: flex; flex-wrap: wrap; justify-content: flex-end; gap: 8px; margin-top: 12px; }
  .page-footnote { margin-top: 12px; }

  :global(html[data-theme="dark"]) :is(.chart-card, .status-card) { background: #182522; border-color: #30403b; }
  :global(html[data-theme="dark"]) :is(.refresh, .cleanup, .csv, .range-option span) { background: #21332e; border-color: #3a5049; color: #c9e0d8; }
  :global(html[data-theme="dark"]) .range-option input:checked + span { background: #25483e; border-color: #487c6d; color: #ddfaf0; }
  :global(html[data-theme="dark"]) :is(.behavior-group, .retention-group, table, td, th) { border-color: #30403b; }
  :global(html[data-theme="dark"]) .grid-line { stroke: #30403b; }
  :global(html[data-theme="dark"]) .metric-status { color: #8ed7be; }
  :global(html[data-theme="dark"]) :is(.metric-status.warning, .disabled-card .metric-status) { color: #efbc82; }
  :global(html[data-theme="dark"]) .delta.up { color: #ec998a; }
  :global(html[data-theme="dark"]) .delta.down { color: #86c7e0; }

  @media (max-width: 1230px) {
    .chart-grid { grid-template-columns: repeat(2, minmax(0, 1fr)); }
  }
  @media (max-width: 720px) {
    .status-card { grid-template-columns: minmax(0, 1fr); gap: 12px; }
    .sampling-group, .retention-group, .behavior-group { padding-inline: 0; }
    .retention-group, .behavior-group { border-left: 0; border-top: 1px solid #ecf1ef; padding-top: 12px; }
    .chart-grid { grid-template-columns: minmax(0, 1fr); }
    .range-picker { margin-left: 0; }
    .range-option span { min-width: 0; }
    .switch { min-width: 0; }
  }
</style>

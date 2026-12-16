<script lang="ts">
  import { onMount } from "svelte";
  import { ApiError, getHealth } from "../lib/api/client";
  import { getNodeMetrics } from "../lib/api/nodes";
  import type { Node } from "../lib/types/node";
  import {
    cpuModelCaption,
    formatBytes,
    formatTime,
    formatUptime,
    usagePercent,
  } from "../lib/utils/format";
  import { startAutoRefresh } from "../lib/utils/refresh";
  import AppShell from "../lib/components/layout/AppShell.svelte";
  import PageHeading from "../lib/components/layout/PageHeading.svelte";
  import HostCard from "../lib/components/dashboard/HostCard.svelte";
  import MetricCard from "../lib/components/dashboard/MetricCard.svelte";
  import NodeInfoPanel from "../lib/components/dashboard/NodeInfoPanel.svelte";
  import ErrorBanner from "../lib/components/ui/ErrorBanner.svelte";
  import ServiceStatusPanel, {
    type ServiceState,
  } from "../lib/components/dashboard/ServiceStatusPanel.svelte";

  const REFRESH_INTERVAL = 30_000;

  let node = $state<Node | null>(null);
  let loading = $state(false);
  let errorMessage = $state("");
  let serviceState = $state<ServiceState>("connecting");
  let updatedAt = $state("—");

  async function loadDashboard() {
    // 手动刷新和定时刷新可能重叠，加载中直接跳过。
    if (loading) return;
    loading = true;
    errorMessage = "";
    serviceState = "connecting";
    try {
      const [health, nodes] = await Promise.all([
        getHealth(),
        getNodeMetrics(),
      ]);
      if (
        health.status !== "ok" ||
        !Array.isArray(nodes) ||
        nodes.length === 0
      ) {
        throw new Error("服务已响应，但没有可展示的本机节点。");
      }
      node = nodes[0];
      serviceState = "ok";
      updatedAt = formatTime(new Date());
    } catch (error) {
      serviceState = "failed";
      errorMessage =
        error instanceof ApiError
          ? error.status === 0
            ? "无法连接控制中心。请确认服务正在运行后重试。"
            : "控制中心暂时无法提供数据，请稍后重试。"
          : error instanceof Error
            ? error.message
            : "控制中心暂时无法提供数据，请稍后重试。";
    } finally {
      loading = false;
    }
  }

  onMount(() => {
    void loadDashboard();
    // 组件销毁时停止自动刷新，避免页面切换后继续请求。
    return startAutoRefresh({
      interval: REFRESH_INTERVAL,
      tick: loadDashboard,
    });
  });

  const metrics = $derived(node?.metrics);

  const loads = $derived(
    metrics && Array.isArray(metrics.load_average) ? metrics.load_average : [],
  );
  const cpuValue = $derived(
    metrics && Number.isFinite(metrics.cpu_count)
      ? String(metrics.cpu_count)
      : "—",
  );
  const cpuCaption = $derived(
    cpuModelCaption(metrics?.cpu_model, metrics?.cpu_mhz),
  );
  const cpuLoadRatio = $derived.by(() => {
    const count = metrics?.cpu_count ?? 0;
    const load = Number(loads[0]);
    if (count <= 0 || !Number.isFinite(load) || load < 0) {
      return 0;
    }
    return Math.min(100, (load / count) * 100);
  });
  const cpuFoot = $derived(
    loads.length >= 3
      ? `1 / 5 / 15 分钟：${loads
          .slice(0, 3)
          .map((value) => Number(value).toFixed(2))
          .join(" / ")}`
      : "平均负载暂不可用",
  );

  const memoryTotal = $derived(formatBytes(metrics?.memory_total_bytes));
  const memoryUsed = $derived(formatBytes(metrics?.memory_used_bytes));
  const memoryRatio = $derived(
    usagePercent(metrics?.memory_used_bytes, metrics?.memory_total_bytes),
  );

  const diskTotal = $derived(formatBytes(metrics?.disk_total_bytes));
  const diskUsed = $derived(formatBytes(metrics?.disk_used_bytes));
  const diskRatio = $derived(
    usagePercent(metrics?.disk_used_bytes, metrics?.disk_total_bytes),
  );

  const serviceStatusText = $derived(
    serviceState === "ok"
      ? "控制中心正常"
      : serviceState === "failed"
        ? "连接失败"
        : "正在连接",
  );

  const infoEntries = $derived([
    { label: "节点名称", value: node?.name || "—" },
    { label: "连接方式", value: node ? node.connection_type || "未知" : "—" },
    {
      label: "系统平台",
      value: node
        ? `${node.os || "未知系统"} · ${node.arch || "未知架构"}`
        : "—",
    },
    { label: "运行时间", value: formatUptime(metrics?.uptime_seconds) },
    {
      label: "可用能力",
      value: node
        ? Array.isArray(node.capabilities) && node.capabilities.length
          ? node.capabilities.join("、")
          : "未声明"
        : "—",
    },
  ]);
</script>

<AppShell
  active="overview"
  breadcrumb={[{ label: "工作台" }, { label: "本机总览" }]}
>
  {#snippet topbarExtra()}
    <div class="top-status"><i></i><span>{serviceStatusText}</span></div>
  {/snippet}

  <PageHeading
    eyebrow="HOST HIVE / OVERVIEW"
    title="本机总览"
    subtitle="控制中心所在主机的运行状态与资源概况"
  >
    {#snippet actions()}
      <button
        class="refresh"
        type="button"
        disabled={loading}
        onclick={() => void loadDashboard()}
      >
        <span>↻</span> 刷新数据
      </button>
    {/snippet}
  </PageHeading>

  <ErrorBanner message={errorMessage} />

  <HostCard {node} />

  <div class="section-title">
    <h2>资源使用</h2>
    <span class="live-label"><i></i>当前采集快照</span>
  </div>
  <section class="metrics">
    <MetricCard
      icon="⌁"
      iconClass="cpu-icon"
      title="处理器"
      stateText="采集范围有限"
      value={cpuValue}
      unit="核心"
      caption={cpuCaption}
      meterPercent={cpuLoadRatio}
      meterClass="cpu-meter"
      foot={cpuFoot}
    />
    <MetricCard
      icon="▤"
      iconClass="memory-icon"
      title="内存"
      stateText="已采集"
      stateOk
      value={memoryUsed === "—" ? "—" : memoryUsed.split(" ")[0]}
      unit={memoryUsed === "—" ? "GB" : memoryUsed.split(" ")[1]}
      caption="{memoryUsed} 已用 / {memoryTotal} 总量"
      meterPercent={memoryRatio}
      meterClass="memory-meter"
      foot="{memoryRatio.toFixed(1)}% 使用率 · MemAvailable 估算"
    />
    <MetricCard
      icon="▱"
      iconClass="disk-icon"
      title="系统磁盘"
      stateText="已采集"
      stateOk
      value={diskTotal === "—" ? "—" : diskRatio.toFixed(0)}
      unit="%"
      caption="{diskUsed} 已用 / {diskTotal} 总量"
      meterPercent={diskRatio}
      meterClass="disk-meter"
      foot="{diskRatio.toFixed(1)}% 使用率 · 根分区"
    />
  </section>

  <section class="lower-grid">
    <NodeInfoPanel entries={infoEntries} />
    <ServiceStatusPanel
      state={serviceState}
      {updatedAt}
      onRecheck={() => void loadDashboard()}
    />
  </section>

  <footer class="page-footer">
    Host Hive <span>·</span> 本机节点视图
    <span class="footer-note">数据来自当前控制中心，不执行任何系统操作</span>
  </footer>
</AppShell>

<style>
  .live-label {
    display: flex;
    align-items: center;
    gap: 6px;
    color: #84938f;
    font-size: 10px;
  }

  .live-label i {
    width: 6px;
    height: 6px;
    border-radius: 50%;
    background: #27b98f;
    display: inline-block;
  }

  .metrics {
    display: grid;
    grid-template-columns: repeat(3, minmax(0, 1fr));
    gap: 16px;
  }

  .lower-grid {
    display: grid;
    grid-template-columns: 1.55fr 1fr;
    gap: 16px;
    margin-top: 18px;
  }

  @media (max-width: 1050px) {
    .metrics {
      gap: 11px;
    }

    .lower-grid {
      grid-template-columns: 1.3fr 1fr;
    }
  }

  @media (max-width: 740px) {
    .metrics {
      grid-template-columns: 1fr;
    }

    .lower-grid {
      grid-template-columns: 1fr;
    }
  }
</style>

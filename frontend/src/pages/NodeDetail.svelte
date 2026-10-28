<script lang="ts">
  import { onMount } from "svelte";
  import { ApiError } from "../lib/api/client";
  import { getNode, getNginxInstall, installNginx } from "../lib/api/nodes";
  import { listTasks } from "../lib/api/tasks";
  import type { Node } from "../lib/types/node";
  import { formatBytes, formatTime } from "../lib/utils/format";
  import NodeShell from "../lib/components/layout/NodeShell.svelte";

  let { nodeId }: { nodeId: string } = $props();

  const REFRESH_INTERVAL = 30_000;
  const INSTALL_POLL_INTERVAL = 5_000;

  // 与旧前端一致：路径中的节点 ID 需要解码。
  const pathNodeID = $derived(decodeURIComponent(nodeId || "local"));

  let node = $state<Node | null>(null);
  let loading = $state(false);
  let errorMessage = $state("");
  let taskCount = $state("00");
  let sampledAt = $state("最近采集 · 等待数据");
  let hasSampled = $state(false);
  let operationTime = $state("");

  let installBusy = $state(false);
  let installMessage = $state("");
  let installTimer: ReturnType<typeof setTimeout> | null = null;

  function clampPercent(value: number): number {
    return Math.max(0, Math.min(100, Number.isFinite(value) ? value : 0));
  }

  function connectionLabel(type: string | undefined): string {
    const labels: Record<string, string> = {
      local: "本机直连",
      ssh: "SSH 连接",
    };
    return labels[type ?? ""] || type || "—";
  }

  // 运行时间拆成数值与单位片段，避免旧前端的 innerHTML 拼接。
  type UptimePart = { value: string; unit: string };

  function uptimeParts(seconds: number | undefined): UptimePart[] | null {
    if (seconds === undefined || !Number.isFinite(seconds) || seconds < 0)
      return null;
    const days = Math.floor(seconds / 86400);
    const hours = Math.floor((seconds % 86400) / 3600);
    const minutes = Math.floor((seconds % 3600) / 60);
    if (days > 0) {
      return [
        { value: String(days), unit: "天" },
        { value: String(hours).padStart(2, "0"), unit: "小时" },
      ];
    }
    if (hours > 0) {
      return [
        { value: String(hours), unit: "小时" },
        { value: String(minutes).padStart(2, "0"), unit: "分钟" },
      ];
    }
    return [{ value: String(minutes), unit: "分钟" }];
  }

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
  const nodeName = $derived(node ? node.name || "未命名节点" : "正在读取节点…");
  const nodeStatusLabel = $derived(node ? statusLabel(node.status) : "连接中");
  const nodeAddress = $derived(node?.ip || "—");

  const websitesURL = $derived(
    `/nodes/${encodeURIComponent(node?.id || pathNodeID)}/websites`,
  );

  $effect(() => {
    document.title = node
      ? `节点概览 · ${node.name || "未命名节点"} · Host Hive`
      : "节点概览 · Host Hive";
  });

  const metrics = $derived(node?.metrics);
  const loads = $derived(
    metrics && Array.isArray(metrics.load_average) ? metrics.load_average : [],
  );
  const cores = $derived(
    metrics && Number.isFinite(metrics.cpu_count) ? metrics.cpu_count : 0,
  );
  const load1 = $derived(Number.isFinite(loads[0]) ? loads[0] : null);

  const cpu = $derived.by(() => {
    if (node === null) {
      return {
        value: "—",
        unit: "负载",
        caption: "1 / 5 / 15 分钟平均负载",
        meter: 0,
        foot: "等待数据",
        footWarn: false,
        state: "读取中",
        stateWarn: false,
      };
    }
    if (load1 === null || cores <= 0) {
      return {
        value: "—",
        unit: "负载",
        caption: "系统平均负载暂不可用",
        meter: 0,
        foot: "等待数据",
        footWarn: false,
        state: "未知",
        stateWarn: false,
      };
    }
    const loadRatio = clampPercent((load1 / cores) * 100);
    const loadLabel = loads
      .slice(0, 3)
      .map((value) => Number(value).toFixed(2))
      .join(" / ");
    const busy = load1 >= cores * 0.9;
    return {
      value: load1.toFixed(2),
      unit: "负载",
      caption: `${cores} 核 · 1 / 5 / 15 分钟平均负载`,
      meter: loadRatio,
      foot:
        loads.length >= 3
          ? `1 / 5 / 15 分钟：${loadLabel}`
          : "平均负载暂不可用",
      footWarn: false,
      state: busyState(busy),
      stateWarn: busy,
    };
  });

  function busyState(busy: boolean): string {
    return busy ? "负载偏高" : "正常";
  }

  const memory = $derived.by(() => {
    if (node === null) {
      return {
        value: "—",
        unit: "GB",
        caption: "已用 / 总量",
        meter: 0,
        foot: "等待数据",
        footWarn: false,
        state: "读取中",
        stateWarn: false,
      };
    }
    const total = Number(metrics?.memory_total_bytes);
    const used = Number(metrics?.memory_used_bytes);
    const ratio = total > 0 ? clampPercent((used / total) * 100) : 0;
    const usedLabel = splitBytes(used);
    const totalLabel = splitBytes(total);
    const warn = ratio >= 85;
    return {
      value: usedLabel.amount,
      unit: usedLabel.unit || "GB",
      caption: `已用 / 总量 ${totalLabel.amount}${totalLabel.unit ? ` ${totalLabel.unit}` : ""}`,
      meter: ratio,
      foot:
        total > 0
          ? `${ratio.toFixed(1)}% 使用率 · MemAvailable 估算`
          : "内存数据暂不可用",
      footWarn: false,
      state: total > 0 ? (warn ? "注意" : "正常") : "未知",
      stateWarn: total > 0 && warn,
    };
  });

  const disk = $derived.by(() => {
    if (node === null) {
      return {
        value: "—",
        unit: "%",
        caption: "根分区已用 / 总量",
        meter: 0,
        foot: "等待数据",
        footWarn: false,
        state: "读取中",
        stateWarn: false,
      };
    }
    const total = Number(metrics?.disk_total_bytes);
    const used = Number(metrics?.disk_used_bytes);
    const ratio = total > 0 ? clampPercent((used / total) * 100) : 0;
    const usedLabel = splitBytes(used);
    const totalLabel = splitBytes(total);
    const warn = total > 0 && ratio >= 70;
    return {
      value: total > 0 ? ratio.toFixed(0) : "—",
      unit: "%",
      caption:
        total > 0
          ? `已用 ${usedLabel.amount} ${usedLabel.unit} / 总量 ${totalLabel.amount} ${totalLabel.unit}`
          : "根分区数据暂不可用",
      meter: ratio,
      foot:
        total > 0
          ? warn
            ? "建议检查大文件与日志占用"
            : `${ratio.toFixed(1)}% 使用率 · 根分区`
          : "等待数据",
      footWarn: warn,
      state: total > 0 ? (warn ? "注意空间" : "正常") : "未知",
      stateWarn: warn,
    };
  });

  // formatBytes 返回 "6.7 GB" 形式；详情页需要拆分数值和单位。
  function splitBytes(value: number): { amount: string; unit: string } {
    if (!Number.isFinite(value) || value <= 0) return { amount: "—", unit: "" };
    const text = formatBytes(value);
    const index = text.indexOf(" ");
    if (index === -1) return { amount: text, unit: "" };
    return { amount: text.slice(0, index), unit: text.slice(index + 1) };
  }

  const uptime = $derived(uptimeParts(metrics?.uptime_seconds));

  const nginx = $derived(node?.nginx);
  const agentInstall = $derived(
    node !== null &&
      node.connection_type === "agent" &&
      !node.disabled &&
      Array.isArray(nginx?.install_methods) &&
      (nginx?.install_methods ?? []).includes("package_manager"),
  );
  const installerVisible = $derived(agentInstall && !nginx?.installed);

  const nginxState = $derived(
    node === null
      ? "正在检测 Nginx"
      : nginx?.installed
        ? "Nginx 已安装"
        : "未检测到 Nginx",
  );
  const nginxDetail = $derived(
    node === null
      ? "读取当前节点的 Nginx 安装状态。"
      : nginx?.installed
        ? nginx.version
          ? `版本 ${nginx.version} · 网站管理功能尚未开放。`
          : "已找到 nginx 可执行文件，版本信息不可用。"
        : "当前节点未找到 nginx 可执行文件，可查看可用的安装方式。",
  );
  const websiteActionText = $derived(
    node === null ? "检测中" : nginx?.installed ? "查看状态" : "安装选项",
  );

  async function loadNode() {
    // 手动刷新和定时刷新可能重叠，加载中直接跳过。
    if (loading) return;
    loading = true;
    errorMessage = "";
    try {
      const data = await getNode(pathNodeID);
      if (!data || !data.id) throw new Error("节点接口返回了无效的数据。");
      node = data;
      try {
        const tasks = await listTasks(data.id);
        taskCount = String(Array.isArray(tasks) ? tasks.length : 0).padStart(
          2,
          "0",
        );
      } catch {
        // 任务历史是节点概览的补充信息，失败不影响主流程。
      }
      const now = formatTime(new Date());
      sampledAt = `最近采集 · 约 ${now}`;
      operationTime = now;
      hasSampled = true;
    } catch (error) {
      errorMessage =
        error instanceof ApiError
          ? error.status === 404
            ? "没有找到该节点，可能已被移除。"
            : error.status === 0
              ? "无法连接控制中心。请确认服务正在运行后重试。"
              : "节点接口暂时不可用，请稍后重试。"
          : error instanceof Error
            ? error.message
            : "节点接口暂时不可用，请稍后重试。";
    } finally {
      loading = false;
    }
  }

  function scheduleInstallPoll(delay: number) {
    clearInstallTimer();
    installTimer = setTimeout(() => {
      void pollInstall();
    }, delay);
  }

  function clearInstallTimer() {
    if (installTimer !== null) {
      clearTimeout(installTimer);
      installTimer = null;
    }
  }

  async function pollInstall() {
    try {
      const task = await getNginxInstall(pathNodeID);
      const labels: Record<string, string> = {
        queued: "等待 Agent 执行",
        running: "Agent 正在安装 Nginx",
        succeeded: "安装完成；Host Hive 未启动服务",
        failed: `安装失败：${task.error || "未知错误"}`,
        expired: "任务已超时",
      };
      installMessage = labels[task.status] || task.status;
      if (task.status === "queued" || task.status === "running") {
        scheduleInstallPoll(INSTALL_POLL_INTERVAL);
      } else {
        await loadNode();
        installBusy = false;
      }
    } catch {
      // 任务尚未创建或暂时不可读时稍后重试。
      scheduleInstallPoll(INSTALL_POLL_INTERVAL);
    }
  }

  async function queueAgentNginxInstall() {
    if (
      !window.confirm(
        "确认以 root 权限在此 Agent 节点上安装 Nginx？只安装软件包，不会启用或启动服务。",
      )
    ) {
      return;
    }
    installBusy = true;
    installMessage = "正在创建任务…";
    try {
      await installNginx(pathNodeID);
      installMessage =
        "等待 Agent 执行；此操作将以 root 安装软件包，不会启动 Nginx。";
      scheduleInstallPoll(1500);
    } catch (error) {
      installMessage =
        error instanceof Error ? error.message : "无法创建安装任务";
      installBusy = false;
    }
  }

  onMount(() => {
    void loadNode();
    const timer = setInterval(() => {
      void loadNode();
    }, REFRESH_INTERVAL);
    // 组件销毁时停止自动刷新和安装轮询，避免页面切换后继续请求。
    return () => {
      clearInterval(timer);
      clearInstallTimer();
    };
  });
</script>

<NodeShell
  nodeId={node?.id || pathNodeID}
  active="overview"
  {nodeName}
  statusLabel={nodeStatusLabel}
  online={node === null ? true : online}
  address={nodeAddress}
  {taskCount}
  websiteCount="00"
>
  {#snippet topbarExtra()}
    <button
      class="refresh"
      type="button"
      disabled={loading}
      onclick={() => void loadNode()}
    >
      <span class="refresh-icon" aria-hidden="true">↻</span><span
        class="refresh-label">刷新</span
      >
    </button>
  {/snippet}

  <div class="page-heading">
    <div>
      <p class="eyebrow">NODE PANEL <span>/</span> OVERVIEW</p>
      <h1>概览</h1>
      <p class="subtitle">当前节点运行状态与网站服务概况</p>
    </div>
    <a class="primary" href={websitesURL}>＋ 管理网站</a>
  </div>

  <div class="error" role="alert" hidden={errorMessage === ""}>
    {errorMessage}
  </div>

  <section class="node-summary card">
    <div class="summary-identity">
      <div class="summary-heading">
        <span class="summary-icon" aria-hidden="true">
          <svg
            viewBox="0 0 24 24"
            fill="none"
            stroke="currentColor"
            stroke-width="1.8"
            stroke-linecap="round"
            stroke-linejoin="round"
          >
            <rect x="3" y="4" width="18" height="15" rx="2"></rect>
            <path d="M7 8h10M7 12h10M7 16h5M12 19v2M8 21h8"></path>
          </svg>
        </span>
        <div>
          <div class="summary-name">
            <h2>{node ? nodeName : "正在读取节点…"}</h2>
            <span class="badge" class:offline={node !== null && !online}
              ><i></i><span>{nodeStatusLabel}</span></span
            >
          </div>
        </div>
      </div>
      <div class="summary-meta">
        <span>节点 ID <b>{node?.id || "—"}</b></span>
        <span>主机名 <b>{node?.hostname || "—"}</b></span>
        <span>IP 地址 <b>{nodeAddress}</b></span>
      </div>
    </div>
    <div class="summary-detail">
      <small>操作系统</small>
      <b>{node?.os || "—"}</b>
      <small>架构 · 连接方式</small>
      <span
        >{node
          ? `${node.arch || "未知架构"} · ${connectionLabel(node.connection_type)}`
          : "—"}</span
      >
    </div>
    <div class="summary-uptime">
      <small>运行时间</small>
      <b>
        {#if uptime === null}
          —
        {:else}
          {#each uptime as part, index (index)}
            {index > 0 ? " " : ""}{part.value}<small>{" "}{part.unit}</small>
          {/each}
        {/if}
      </b>
      <small>{sampledAt}</small>
    </div>
  </section>

  <div class="section-title">
    <h2>资源使用</h2>
    <span class="live"><i></i>实时采样 · 每 30 秒更新</span>
  </div>

  <section class="metrics">
    <article class="metric card">
      <div class="metric-heading">
        <span class="metric-icon cpu-icon" aria-hidden="true">
          <svg
            viewBox="0 0 24 24"
            fill="none"
            stroke="currentColor"
            stroke-width="2"
            stroke-linecap="round"
          >
            <path d="M5 8v8M10 4v16M15 10v6M20 7v10"></path>
          </svg>
        </span>
        <h3>处理器</h3>
        <span class="metric-state" class:warn={cpu.stateWarn}>{cpu.state}</span>
      </div>
      <div class="metric-value">{cpu.value}<small>{cpu.unit}</small></div>
      <p class="metric-caption">{cpu.caption}</p>
      <div class="meter">
        <i class="meter-cpu" style:width="{cpu.meter}%"></i>
      </div>
      <p class="metric-foot" class:warn={cpu.footWarn}>{cpu.foot}</p>
    </article>

    <article class="metric card">
      <div class="metric-heading">
        <span class="metric-icon memory-icon" aria-hidden="true">
          <svg
            viewBox="0 0 24 24"
            fill="none"
            stroke="currentColor"
            stroke-width="1.6"
            stroke-linecap="round"
            stroke-linejoin="round"
          >
            <rect x="5" y="5" width="14" height="16" rx="2"></rect>
            <path d="M9 9h8M9 13h8M9 17h5M12 2v3"></path>
          </svg>
        </span>
        <h3>内存</h3>
        <span class="metric-state" class:warn={memory.stateWarn}
          >{memory.state}</span
        >
      </div>
      <div class="metric-value">{memory.value}<small>{memory.unit}</small></div>
      <p class="metric-caption">{memory.caption}</p>
      <div class="meter">
        <i class="meter-memory" style:width="{memory.meter}%"></i>
      </div>
      <p class="metric-foot" class:warn={memory.footWarn}>{memory.foot}</p>
    </article>

    <article class="metric card">
      <div class="metric-heading">
        <span class="metric-icon disk-icon" aria-hidden="true">
          <svg
            viewBox="0 0 24 24"
            fill="none"
            stroke="currentColor"
            stroke-width="1.6"
            stroke-linecap="round"
            stroke-linejoin="round"
          >
            <rect x="3" y="4" width="18" height="16" rx="3"></rect>
            <path d="M7 9h10M7 13h10M7 17h5"></path>
          </svg>
        </span>
        <h3>系统磁盘</h3>
        <span class="metric-state" class:warn={disk.stateWarn}
          >{disk.state}</span
        >
      </div>
      <div class="metric-value">{disk.value}<small>{disk.unit}</small></div>
      <p class="metric-caption">{disk.caption}</p>
      <div class="meter">
        <i class="meter-disk" style:width="{disk.meter}%"></i>
      </div>
      <p class="metric-foot" class:warn={disk.footWarn}>{disk.foot}</p>
    </article>
  </section>

  <section class="lower-grid">
    <article class="website-panel card">
      <div class="panel-heading">
        <div>
          <h2>网站服务</h2>
          <p>当前节点的反向代理配置</p>
        </div>
        <a class="panel-action" href={node === null ? "#websites" : websitesURL}
          >{websiteActionText}</a
        >
      </div>
      <div class="empty-state">
        <span class="empty-icon" aria-hidden="true">
          <svg
            viewBox="0 0 24 24"
            fill="none"
            stroke="currentColor"
            stroke-width="1.5"
            stroke-linecap="round"
            stroke-linejoin="round"
          >
            <circle cx="12" cy="12" r="9"></circle>
            <path d="M3 12h18M12 3a15 15 0 0 1 0 18M12 3a15 15 0 0 0 0 18"
            ></path>
          </svg>
        </span>
        <div>
          <b>{nginxState}</b>
          <p>{nginxDetail}</p>
        </div>
      </div>
      {#if installerVisible}
        <div class="agent-installer">
          <button
            class="panel-action"
            type="button"
            disabled={installBusy}
            onclick={() => void queueAgentNginxInstall()}
            >通过包管理器安装 Nginx</button
          >
          <p role="status" aria-live="polite">{installMessage}</p>
        </div>
      {/if}
    </article>

    <article class="operation-panel card">
      <div class="panel-heading">
        <div>
          <h2>最近操作</h2>
          <p>本节点最近的数据采集记录</p>
        </div>
      </div>
      <div class="operation-list">
        {#if hasSampled}
          <div class="operation">
            <span class="operation-icon">✓</span>
            <div>
              <b>采集节点资源</b>
              <small>读取系统负载与根分区 · {operationTime}</small>
            </div>
            <span class="operation-state">成功</span>
          </div>
        {:else}
          <div class="operation empty-operation">
            <span class="operation-icon">…</span>
            <div>
              <b>等待采集</b>
              <small>读取节点信息后显示</small>
            </div>
          </div>
        {/if}
      </div>
    </article>
  </section>

  <footer class="page-footer">
    Host Hive <span>·</span> 节点控制台 <span>·</span> 概览
    <em class="footer-note">节点详情页默认打开概览。</em>
  </footer>
</NodeShell>

<style>
  /* 顶栏刷新按钮沿用旧节点详情页的浅色样式，覆盖全局 .refresh 深色按钮。 */
  .refresh {
    height: 32px;
    padding: 0 13px;
    display: inline-flex;
    align-items: center;
    gap: 7px;
    border: 1px solid #e1ebe7;
    border-radius: 8px;
    background: #f8faf9;
    color: #526662;
    font: inherit;
    font-size: 10px;
    cursor: pointer;
  }

  .refresh:hover {
    border-color: #c6ddd5;
  }

  .refresh:disabled {
    opacity: 0.6;
    cursor: progress;
  }

  .refresh .refresh-icon {
    color: #4c8878;
    font-size: 14px;
    margin-right: 0;
  }

  .refresh .refresh-label {
    color: #526662;
    font-size: 10px;
  }

  :global(html[data-theme="dark"]) .refresh {
    border-color: #364640;
    background: #202d29;
    color: #a3b4ae;
  }

  .page-heading {
    margin-bottom: 26px;
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 16px;
  }

  .eyebrow {
    margin: 0 0 9px;
    color: #7d9690;
    font-size: 9px;
    font-weight: 700;
    letter-spacing: 1.5px;
  }

  .eyebrow span {
    color: #b3c4c0;
  }

  .page-heading h1 {
    margin: 0;
    font-size: 26px;
    letter-spacing: -0.7px;
  }

  .subtitle {
    margin: 7px 0 0;
    color: #82928f;
    font-size: 12px;
  }

  .primary {
    padding: 11px 16px;
    border: 0;
    border-radius: 9px;
    background: #173e37;
    color: #f4fffc;
    font-size: 12px;
    font-weight: 600;
    text-decoration: none;
    white-space: nowrap;
  }

  .primary:hover {
    background: #1d4d44;
  }

  .error {
    margin: 0 0 18px;
    padding: 11px 14px;
    border: 1px solid #f0d2cc;
    border-radius: 8px;
    background: #fff1ef;
    color: #a54c3c;
    font-size: 11px;
  }

  .node-summary {
    min-height: 126px;
    display: grid;
    grid-template-columns: 1.45fr 0.85fr 1.2fr;
    align-items: stretch;
    overflow: hidden;
  }

  .summary-identity,
  .summary-detail,
  .summary-uptime {
    padding: 20px;
  }

  .summary-detail,
  .summary-uptime {
    border-left: 1px solid #ecf1ef;
  }

  .summary-heading {
    display: flex;
    align-items: center;
    gap: 15px;
  }

  .summary-icon {
    flex: none;
    width: 50px;
    height: 50px;
    display: grid;
    place-items: center;
    border-radius: 13px;
    background: #eaf7f2;
    color: #299b7d;
  }

  .summary-icon svg {
    width: 26px;
    height: 26px;
  }

  .summary-name {
    display: flex;
    align-items: center;
    flex-wrap: wrap;
    gap: 9px;
  }

  .summary-name h2 {
    margin: 0;
    font-size: 15px;
  }

  .badge {
    padding: 4px 10px;
    display: inline-flex;
    align-items: center;
    gap: 6px;
    border-radius: 10px;
    background: #e7f7f0;
    color: #228365;
    font-size: 10px;
    font-weight: 600;
  }

  .badge i {
    width: 6px;
    height: 6px;
    border-radius: 50%;
    background: #27b98f;
  }

  .badge.offline {
    background: #f0f2f1;
    color: #879691;
  }

  .badge.offline i {
    background: #9aa8a4;
  }

  .summary-meta {
    margin: 13px 0 0 65px;
    display: flex;
    flex-wrap: wrap;
    gap: 8px 24px;
    color: #82928f;
    font-size: 11px;
  }

  .summary-meta b {
    color: #1c302e;
    font-weight: 500;
  }

  .summary-detail,
  .summary-uptime {
    display: flex;
    flex-direction: column;
    justify-content: center;
  }

  .summary-detail small,
  .summary-uptime small {
    color: #82928f;
    font-size: 11px;
  }

  .summary-detail b {
    margin: 7px 0 15px;
    font-size: 14px;
  }

  .summary-detail span {
    margin-top: 7px;
    font-size: 13px;
  }

  .summary-uptime b {
    margin: 6px 0 10px;
    font-size: 20px;
    font-weight: 700;
  }

  .summary-uptime b small {
    margin: 0 7px 0 3px;
    color: #71837f;
    font-size: 12px;
    font-weight: 500;
  }

  .section-title {
    margin: 30px 0 16px;
    display: flex;
    align-items: baseline;
    gap: 16px;
  }

  .section-title h2 {
    margin: 0;
    font-size: 17px;
  }

  .section-title .live {
    display: inline-flex;
    align-items: center;
    gap: 7px;
    color: #82928f;
    font-size: 11px;
  }

  .section-title .live i {
    width: 6px;
    height: 6px;
    border-radius: 50%;
    background: #35bd96;
    box-shadow: 0 0 0 3px #35bd9618;
  }

  .metrics {
    display: grid;
    grid-template-columns: 1.05fr 1.05fr 1.2fr;
    gap: 16px;
  }

  .metric {
    min-height: 190px;
    padding: 20px;
  }

  .metric-heading {
    display: flex;
    align-items: center;
    gap: 11px;
  }

  .metric-icon {
    flex: none;
    width: 34px;
    height: 34px;
    display: grid;
    place-items: center;
    border-radius: 9px;
  }

  .metric-icon svg {
    width: 19px;
    height: 19px;
  }

  .cpu-icon {
    background: #e7f8f2;
    color: #22a883;
  }

  .memory-icon {
    background: #eef0ff;
    color: #6975d8;
  }

  .disk-icon {
    background: #fff4e8;
    color: #de984d;
  }

  .metric-heading h3 {
    margin: 0;
    font-size: 15px;
    font-weight: 600;
  }

  .metric-state {
    margin-left: auto;
    color: #20a882;
    font-size: 11px;
    font-weight: 600;
  }

  .metric-state.warn {
    color: #c68538;
  }

  .metric-value {
    margin-top: 20px;
    color: #1c302e;
    font-size: 34px;
    font-weight: 700;
    letter-spacing: -1px;
    line-height: 1;
  }

  .metric-value small {
    margin-left: 3px;
    color: #7e8f8b;
    font-size: 18px;
    font-weight: 500;
    letter-spacing: 0;
  }

  .metric-caption {
    margin: 13px 0 0;
    color: #82928f;
    font-size: 11px;
  }

  .meter {
    height: 5px;
    margin-top: 22px;
    overflow: hidden;
    border-radius: 3px;
    background: #edf2f0;
  }

  .meter i {
    display: block;
    height: 100%;
    width: 0;
    border-radius: 3px;
    transition: width 0.4s ease;
  }

  .meter-cpu {
    background: linear-gradient(135deg, #18b890, #62ddbb);
  }

  .meter-memory {
    background: #777ce3;
  }

  .meter-disk {
    background: #e7a34c;
  }

  .metric-foot {
    margin: 14px 0 0;
    color: #82928f;
    font-size: 10px;
    text-align: right;
  }

  .metric-foot.warn {
    color: #b77b34;
  }

  .lower-grid {
    margin-top: 26px;
    display: grid;
    grid-template-columns: 1.7fr 1fr;
    gap: 16px;
  }

  .website-panel,
  .operation-panel {
    min-height: 294px;
    padding: 22px 24px;
  }

  .panel-heading {
    display: flex;
    align-items: flex-start;
    justify-content: space-between;
    gap: 16px;
  }

  .panel-heading h2 {
    margin: 0;
    font-size: 16px;
  }

  .panel-heading p {
    margin: 7px 0 0;
    color: #82928f;
    font-size: 10px;
  }

  .panel-action {
    padding: 9px 13px;
    display: inline-flex;
    align-items: center;
    border: 0;
    border-radius: 7px;
    background: #eaf7f1;
    color: #228365;
    font: inherit;
    font-size: 10px;
    font-weight: 600;
    text-decoration: none;
    white-space: nowrap;
    cursor: pointer;
  }

  .panel-action:disabled {
    opacity: 0.55;
    cursor: wait;
  }

  .empty-state {
    min-height: 150px;
    margin-top: 20px;
    padding: 24px;
    display: flex;
    align-items: center;
    justify-content: center;
    gap: 15px;
    border: 1px dashed #dfe9e5;
    border-radius: 10px;
    background: #f8faf9;
    color: #82928f;
  }

  .empty-icon {
    flex: none;
    width: 38px;
    height: 38px;
    display: grid;
    place-items: center;
    border-radius: 11px;
    background: #eaf7f2;
    color: #35a98a;
  }

  .empty-icon svg {
    width: 21px;
    height: 21px;
  }

  .empty-state b {
    display: block;
    margin-bottom: 6px;
    color: #526662;
    font-size: 12px;
  }

  .empty-state p {
    margin: 0;
    max-width: 360px;
    font-size: 10px;
    line-height: 1.7;
  }

  .agent-installer {
    padding: 16px 0 0;
  }

  .agent-installer p {
    margin: 8px 0 0;
    color: #82928f;
    font-size: 10px;
  }

  .operation-list {
    margin-top: 20px;
    display: grid;
    gap: 10px;
  }

  .operation {
    min-height: 52px;
    padding: 10px 14px;
    display: flex;
    align-items: center;
    gap: 12px;
    border-radius: 8px;
    background: #f8faf9;
  }

  .operation-icon {
    flex: none;
    width: 26px;
    height: 26px;
    display: grid;
    place-items: center;
    border-radius: 50%;
    background: #e8f7f1;
    color: #2aaa84;
    font-size: 12px;
    font-weight: 700;
  }

  .operation b {
    display: block;
    color: #1c302e;
    font-size: 12px;
    font-weight: 600;
  }

  .operation small {
    display: block;
    margin-top: 4px;
    color: #82928f;
    font-size: 10px;
  }

  .operation .operation-state {
    margin-left: auto;
    color: #278d6e;
    font-size: 10px;
    font-weight: 600;
    white-space: nowrap;
  }

  .operation.empty-operation {
    min-height: 150px;
    justify-content: center;
    border: 1px dashed #dfe9e5;
    background: transparent;
    color: #82928f;
  }

  .operation.empty-operation .operation-icon {
    background: #f0f2f1;
    color: #94a29e;
  }

  .page-footer {
    margin-top: 22px;
    color: #9baaa6;
    font-size: 10px;
  }

  .page-footer span {
    padding: 0 4px;
  }

  .page-footer .footer-note {
    float: right;
    font-style: normal;
  }

  :global(html[data-theme="dark"]) .page-heading h1,
  :global(html[data-theme="dark"]) .panel-heading h2,
  :global(html[data-theme="dark"]) .metric-heading h3,
  :global(html[data-theme="dark"]) .summary-detail b,
  :global(html[data-theme="dark"]) .summary-meta b,
  :global(html[data-theme="dark"]) .metric-value,
  :global(html[data-theme="dark"]) .operation b {
    color: #e1ece8;
  }

  :global(html[data-theme="dark"]) .subtitle,
  :global(html[data-theme="dark"]) .summary-detail small,
  :global(html[data-theme="dark"]) .summary-uptime small,
  :global(html[data-theme="dark"]) .metric-caption,
  :global(html[data-theme="dark"]) .metric-foot,
  :global(html[data-theme="dark"]) .panel-heading p,
  :global(html[data-theme="dark"]) .empty-state,
  :global(html[data-theme="dark"]) .operation small {
    color: #9aaba5;
  }

  :global(html[data-theme="dark"]) .summary-detail,
  :global(html[data-theme="dark"]) .summary-uptime {
    border-color: #2c3a36;
  }

  :global(html[data-theme="dark"]) .badge.offline,
  :global(html[data-theme="dark"]) .operation.empty-operation .operation-icon {
    background: #303b37;
    color: #b1beb9;
  }

  :global(html[data-theme="dark"]) .meter {
    background: #2c3a36;
  }

  :global(html[data-theme="dark"]) .empty-state,
  :global(html[data-theme="dark"]) .operation.empty-operation {
    border-color: #33423d;
  }

  :global(html[data-theme="dark"]) .empty-state,
  :global(html[data-theme="dark"]) .operation,
  :global(html[data-theme="dark"]) .operation.empty-operation {
    background: #202d29;
  }

  :global(html[data-theme="dark"]) .empty-state b {
    color: #c7d5d0;
  }

  :global(html[data-theme="dark"]) .badge:not(.offline) {
    background: #234b3e;
    color: #8ee2c4;
  }

  :global(html[data-theme="dark"]) .summary-icon,
  :global(html[data-theme="dark"]) .empty-icon {
    background: #234b3e;
    color: #6de1be;
  }

  :global(html[data-theme="dark"]) .metric-value small,
  :global(html[data-theme="dark"]) .summary-uptime b small {
    color: #9aaba5;
  }

  :global(html[data-theme="dark"]) .error {
    border-color: #633b33;
    background: #382522;
    color: #f0aaa0;
  }

  @media (max-width: 1180px) {
    .node-summary {
      grid-template-columns: 1.3fr 0.9fr 1fr;
    }

    .summary-meta {
      margin-left: 0;
    }

    .metrics {
      grid-template-columns: 1fr 1fr;
    }

    .metrics .metric:last-child {
      grid-column: 1 / -1;
    }
  }

  @media (max-width: 900px) {
    .lower-grid {
      grid-template-columns: 1fr;
    }
  }

  @media (max-width: 680px) {
    .refresh {
      width: 32px;
      padding: 0;
      justify-content: center;
    }

    .refresh .refresh-label {
      display: none;
    }

    .page-heading {
      align-items: flex-start;
    }

    .node-summary {
      grid-template-columns: 1fr;
    }

    .summary-detail,
    .summary-uptime {
      border-top: 1px solid #ecf1ef;
      border-left: 0;
    }

    .metrics {
      grid-template-columns: 1fr;
    }

    .metrics .metric:last-child {
      grid-column: auto;
    }

    .metric-value {
      font-size: 30px;
    }

    .website-panel,
    .operation-panel {
      padding: 18px;
    }

    .empty-state {
      padding: 18px;
    }

    .page-footer .footer-note {
      display: block;
      float: none;
      margin-top: 6px;
    }
  }
</style>

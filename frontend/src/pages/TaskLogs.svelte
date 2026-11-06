<script lang="ts">
  import { onMount, tick } from "svelte";
  import { ApiError } from "../lib/api/client";
  import { getNode } from "../lib/api/nodes";
  import { listTasks, getTask, failStaleTask } from "../lib/api/tasks";
  import type { Node } from "../lib/types/node";
  import type { Task } from "../lib/types/task";
  import NodeShell from "../lib/components/layout/NodeShell.svelte";
  import { formatCount } from "../lib/utils/format";

  let { nodeId }: { nodeId: string } = $props();

  // 与旧前端一致：路径中的节点 ID 需要解码。
  const pathNodeID = $derived(decodeURIComponent(nodeId || "local"));

  const LOG_POLL_INTERVAL = 1_000;
  // 与服务端 fail-stale 的判定一致：运行超过 10 分钟才允许手动结束。
  const STALE_AFTER_MS = 10 * 60 * 1000;

  const statusLabels: Record<string, string> = {
    queued: "待执行",
    running: "正在执行",
    succeeded: "已完成",
    failed: "执行失败",
    expired: "已超时",
  };
  const resultLabels: Record<string, string> = {
    queued: "待完成",
    running: "进行中",
    succeeded: "成功",
    failed: "失败",
    expired: "超时",
  };
  const typeLabels: Record<string, string> = {
    "nginx.install": "安装 Nginx",
    "nginx.start": "启动并启用 Nginx",
    "nginx.stop": "停止 Nginx",
    "nginx.restart": "重启 Nginx",
    "nginx.reload": "重载 Nginx 配置",
    "nginx.uninstall": "卸载 Nginx",
    "website.apply": "应用网站配置",
    "website.cache_purge": "清除网站缓存",
    "acme.install": "安装 acme.sh",
    "acme.upgrade": "升级 acme.sh",
    "acme.renew_check": "acme.sh 续期检查",
    "acme.settings": "应用 ACME 设置",
    "ssl.issue": "签发证书",
    "ssl.renew": "续期证书",
    "ssl.revoke": "吊销证书",
    "ssl.delete": "删除证书",
    "ssl.deploy": "部署证书",
  };
  // 网站任务的 method 记录操作来源（"<操作>:<域名>"），用于展示中文任务名。
  const websiteOpLabels: Record<string, string> = {
    create: "添加网站",
    update: "更新网站",
    delete: "删除网站",
    config: "编辑配置文件",
    purge: "清除缓存",
  };
  // SSL 任务的 method 同样记录 "<操作>:<域名>"；acme.* 任务的域名占位为 acme.sh。
  const sslOpLabels: Record<string, string> = {
    issue: "签发证书",
    reissue: "重新签发证书",
    renew: "续期证书",
    revoke: "吊销证书",
    delete: "删除证书",
    deploy: "部署证书",
    undeploy: "取消部署证书",
  };

  const filters: Array<{ status: string; label: string }> = [
    { status: "", label: "全部" },
    { status: "running", label: "运行中" },
    { status: "succeeded", label: "成功" },
    { status: "failed", label: "失败" },
  ];

  let node = $state<Node | null>(null);
  let tasks = $state<Task[]>([]);
  // total 是当前筛选条件下的命中总数，stats 统计节点全部任务的状态分布，均由服务端返回。
  let total = $state(0);
  let stats = $state({ total: 0, succeeded: 0, failed: 0, running: 0 });
  let loaded = $state(false);
  let refreshing = $state(false);
  let exporting = $state(false);
  let errorMessage = $state("");
  let search = $state("");
  let statusFilter = $state("");
  let failingTaskId = $state("");
  // 表格由服务端分页：page 为 0 基页码，pageInput 是跳页输入框的 1 基页码。
  let page = $state(0);
  let pageInput = $state("1");
  const pageSize = 10;
  // loadSeq 丢弃过期的响应，searchTimer 为搜索输入做防抖。
  let loadSeq = 0;
  let searchTimer: ReturnType<typeof setTimeout> | null = null;

  // 日志弹窗状态；logOffset 记录已读取的日志长度，轮询时只取增量。
  let activeTask = $state<Task | null>(null);
  let logText = $state("");
  let logMeta = $state("");
  let logOffset = 0;
  let logTimer: ReturnType<typeof setTimeout> | null = null;
  // 长日志默认吸附到底部跟随最新输出；用户向上滚动后暂停跟随。
  let logEl = $state<HTMLElement | null>(null);
  let logFollow = $state(true);

  const nodeName = $derived(node ? node.name || "未命名节点" : "正在读取节点…");
  const nodeStatusLabel = $derived(
    node ? (node.status === "online" ? "在线" : "连接异常") : "连接中",
  );
  const online = $derived(node === null || node.status === "online");
  const nodeAddress = $derived(node?.hostname || "—");

  const pageCount = $derived(Math.max(1, Math.ceil(total / pageSize)));

  // 翻页、跳页和筛选变化都经由 goToPage，保证页码不越界且输入框同步。
  function goToPage(target: number) {
    page = Math.max(0, Math.min(pageCount - 1, target));
    pageInput = String(page + 1);
    void loadTasks();
  }

  function jumpToPage() {
    const requested = Number.parseInt(pageInput, 10);
    if (!Number.isInteger(requested)) {
      pageInput = String(page + 1);
      return;
    }
    goToPage(requested - 1);
  }

  // 搜索输入防抖后再请求，避免每次按键都查询服务端。
  function onSearchInput() {
    if (searchTimer !== null) clearTimeout(searchTimer);
    searchTimer = setTimeout(() => goToPage(0), 300);
  }

  $effect(() => {
    document.title = node
      ? `任务日志 · ${node.name || "未命名节点"} · Host Hive`
      : "任务日志 · Host Hive";
  });

  function formatDate(value: string | undefined): string {
    if (!value) return "—";
    const date = new Date(value);
    if (Number.isNaN(date.getTime())) return "—";
    return date.toLocaleString("zh-CN", { hour12: false });
  }

  function typeLabel(task: Task): string {
    // 网站类任务的 method 都记录 "<操作>:<域名>"，优先按操作展示中文任务名。
    if (
      (task.type === "website.apply" || task.type === "website.cache_purge") &&
      task.method
    ) {
      const sep = task.method.indexOf(":");
      const op = sep >= 0 ? task.method.slice(0, sep) : task.method;
      const domain = sep >= 0 ? task.method.slice(sep + 1) : "";
      const label = websiteOpLabels[op];
      if (label) return domain ? `${label} ${domain}` : label;
    }
    // SSL 任务的 method 记录 "<操作>:<域名>"，域名部分拼接到中文任务名后。
    if (task.type.startsWith("ssl.") && task.method) {
      const sep = task.method.indexOf(":");
      const op = sep >= 0 ? task.method.slice(0, sep) : task.method;
      const domain = sep >= 0 ? task.method.slice(sep + 1) : "";
      const label = sslOpLabels[op];
      if (label) return domain ? `${label} ${domain}` : label;
    }
    return typeLabels[task.type] || task.type;
  }

  // 仅允许结束运行超过 10 分钟的任务，与服务端约束保持一致。
  function isStale(task: Task): boolean {
    if (task.status !== "running" || !task.started_at) return false;
    const started = new Date(task.started_at).getTime();
    return Number.isFinite(started) && Date.now() - started >= STALE_AFTER_MS;
  }

  // 拉取当前筛选条件下的一页任务；过期的响应直接丢弃，避免快速操作时旧数据覆盖新数据。
  async function loadTasks() {
    const seq = ++loadSeq;
    refreshing = true;
    try {
      const result = await listTasks(pathNodeID, {
        page: page + 1,
        pageSize,
        status: statusFilter,
        query: search.trim(),
      });
      if (seq !== loadSeq) return;
      // 任务数减少导致当前页超出范围时，重新拉取最后一页。
      const lastPage = Math.max(0, Math.ceil(result.total / pageSize) - 1);
      if (result.total > 0 && page > lastPage) {
        goToPage(lastPage);
        return;
      }
      tasks = result.tasks ?? [];
      total = result.total;
      stats = result.stats ?? { total: 0, succeeded: 0, failed: 0, running: 0 };
      loaded = true;
    } catch (error) {
      if (seq !== loadSeq) return;
      errorMessage =
        error instanceof ApiError && error.status === 0
          ? "无法连接控制中心。请确认服务正在运行后重试。"
          : "无法读取任务记录。";
    } finally {
      if (seq === loadSeq) refreshing = false;
    }
  }

  // 初始加载和手动刷新：同时更新节点信息和当前页任务。
  async function load() {
    errorMessage = "";
    try {
      node = await getNode(pathNodeID);
    } catch (error) {
      errorMessage =
        error instanceof ApiError
          ? error.status === 404
            ? "节点不存在或暂时不可用。"
            : error.status === 0
              ? "无法连接控制中心。请确认服务正在运行后重试。"
              : error.message || "无法读取任务记录。"
          : "无法读取任务记录。";
      return;
    }
    await loadTasks();
  }

  function clearLogTimer() {
    if (logTimer !== null) {
      clearTimeout(logTimer);
      logTimer = null;
    }
  }

  function openLog(task: Task) {
    clearLogTimer();
    activeTask = task;
    logText = "";
    logOffset = 0;
    logFollow = true;
    logMeta = `#${task.id} · ${statusLabels[task.status] || task.status}`;
    void pollLog();
  }

  function closeLog() {
    activeTask = null;
    clearLogTimer();
  }

  // 用户接近底部时保持跟随新输出，向上翻看历史时暂停自动滚动。
  function onLogScroll() {
    const el = logEl;
    if (!el) return;
    logFollow = el.scrollHeight - el.scrollTop - el.clientHeight < 40;
  }

  function scrollLogToBottom() {
    logFollow = true;
    if (logEl) logEl.scrollTop = logEl.scrollHeight;
  }

  // 增量读取任务日志；轮询失败只提示错误，不改变任务状态。
  async function pollLog() {
    const task = activeTask;
    if (!task) return;
    try {
      const fresh = await getTask(pathNodeID, task.id, logOffset);
      if (activeTask?.id !== task.id) return;
      logOffset =
        typeof fresh.log_offset === "number" ? fresh.log_offset : logOffset;
      if (fresh.log) {
        const follow = logFollow;
        logText += fresh.log;
        // 等 DOM 更新后再滚动，确保滚到包含新内容的底部。
        void tick().then(() => {
          if (follow && logEl) logEl.scrollTop = logEl.scrollHeight;
        });
      }
      logMeta = `#${fresh.id} · ${statusLabels[fresh.status] || fresh.status}${
        fresh.error ? ` · ${fresh.error}` : ""
      }`;
      activeTask = fresh;
      if (fresh.status === "queued" || fresh.status === "running") {
        clearLogTimer();
        logTimer = setTimeout(() => void pollLog(), LOG_POLL_INTERVAL);
      }
    } catch (error) {
      logMeta = error instanceof Error ? error.message : "无法读取任务日志";
    }
  }

  async function failStale(task: Task) {
    if (
      !window.confirm(
        "确认 Agent 已停止该任务？此操作会将任务标记为失败，之后才能重新下发。",
      )
    ) {
      return;
    }
    failingTaskId = task.id;
    try {
      await failStaleTask(pathNodeID, task.id);
      await loadTasks();
    } catch (error) {
      window.alert(error instanceof Error ? error.message : "无法结束任务");
    } finally {
      failingTaskId = "";
    }
  }

  // 导出包含当前筛选条件下的全部任务，逐页拉取而不只导出当前页。
  async function exportLogs() {
    if (exporting) return;
    exporting = true;
    try {
      const all: Task[] = [];
      for (let pageNo = 1; ; pageNo++) {
        const result = await listTasks(pathNodeID, {
          page: pageNo,
          pageSize: 200,
          status: statusFilter,
          query: search.trim(),
        });
        all.push(...(result.tasks ?? []));
        if (all.length >= result.total || !result.tasks?.length) break;
      }
      const text = all
        .map((task) => `${task.id}\t${task.type}\t${task.status}`)
        .join("\n");
      const url = URL.createObjectURL(new Blob([text], { type: "text/plain" }));
      const anchor = document.createElement("a");
      anchor.href = url;
      anchor.download = `host-hive-${pathNodeID}-tasks.txt`;
      anchor.click();
      URL.revokeObjectURL(url);
    } catch (error) {
      window.alert(error instanceof Error ? error.message : "无法导出任务记录");
    } finally {
      exporting = false;
    }
  }

  onMount(() => {
    void load();
    // 组件销毁时停止日志轮询和待发的搜索请求，避免离开页面后继续请求。
    return () => {
      clearLogTimer();
      if (searchTimer !== null) clearTimeout(searchTimer);
    };
  });
</script>

<NodeShell
  nodeId={node?.id || pathNodeID}
  active="tasks"
  {nodeName}
  statusLabel={nodeStatusLabel}
  {online}
  address={nodeAddress}
>
  {#snippet topbarExtra()}
    <button
      class="refresh"
      type="button"
      disabled={refreshing}
      onclick={() => void load()}
    >
      ↻ 刷新
    </button>
  {/snippet}

  <div class="page-heading">
    <div>
      <p class="eyebrow">NODE PANEL / TASK LOGS</p>
      <h1>任务日志</h1>
      <p class="subtitle">查看当前节点下发任务的执行记录与输出</p>
    </div>
    <button
      class="export"
      type="button"
      disabled={total === 0 || exporting}
      onclick={() => void exportLogs()}
      >{exporting ? "导出中…" : "⇩ 导出日志"}</button
    >
  </div>

  <div class="error" role="alert" hidden={errorMessage === ""}>
    {errorMessage}
  </div>

  <section class="stats">
    <article>
      <span>全部任务</span><b class:empty={stats.total === 0}
        >{formatCount(stats.total)}</b
      ><small>近 7 天</small>
    </article>
    <article>
      <span>执行成功</span><b class:empty={stats.succeeded === 0}
        >{formatCount(stats.succeeded)}</b
      ><small>成功率 —</small>
    </article>
    <article>
      <span>执行失败</span><b class:empty={stats.failed === 0}
        >{formatCount(stats.failed)}</b
      ><small>需要查看日志</small>
    </article>
    <article>
      <span>正在执行</span><b class:empty={stats.running === 0}
        >{formatCount(stats.running)}</b
      ><small>Agent 任务</small>
    </article>
  </section>

  <section class="toolbar">
    <input
      type="search"
      placeholder="搜索任务名或任务 ID"
      aria-label="搜索任务名或任务 ID"
      bind:value={search}
      oninput={onSearchInput}
    />
    <div class="filters">
      {#each filters as filter (filter.status)}
        <button
          type="button"
          class:selected={statusFilter === filter.status}
          onclick={() => {
            statusFilter = filter.status;
            goToPage(0);
          }}>{filter.label}</button
        >
      {/each}
    </div>
  </section>

  <section class="table-card">
    <h2>任务记录</h2>
    <p class="hint">点击任务可查看完整执行日志，执行中的任务会自动刷新输出</p>
    <div class="table-wrap">
      <table>
        <thead>
          <tr
            ><th>任务名称 / ID</th><th>执行时间</th><th>结束时间</th><th
              >结果</th
            ><th>任务状态</th><th>任务日志</th></tr
          >
        </thead>
        <tbody>
          {#if !loaded && errorMessage === ""}
            <tr><td colspan="6" class="table-empty">正在读取任务记录…</td></tr>
          {:else if tasks.length === 0}
            <tr
              ><td colspan="6" class="table-empty">没有符合条件的任务记录。</td
              ></tr
            >
          {:else}
            {#each tasks as task (task.id)}
              <tr>
                <td>
                  <b>{typeLabel(task)}</b>
                  <small>{task.type} · #{task.id.slice(0, 8)}</small>
                </td>
                <td>
                  {formatDate(task.created_at)}
                  <small>由管理员下发</small>
                </td>
                <td>
                  {formatDate(task.finished_at)}
                  <small
                    >{task.finished_at && task.started_at
                      ? "已完成"
                      : statusLabels[task.status] || task.status}</small
                  >
                </td>
                <td
                  ><span class="pill {task.status}"
                    >{resultLabels[task.status] || task.status}</span
                  ></td
                >
                <td
                  ><span class="pill {task.status}"
                    >{statusLabels[task.status] || task.status}</span
                  ></td
                >
                <td class="log-cell">
                  <button
                    class="log-link"
                    type="button"
                    onclick={() => openLog(task)}>查看日志 ›</button
                  >
                  {#if isStale(task)}
                    <button
                      class="fail-stale"
                      type="button"
                      disabled={failingTaskId === task.id}
                      onclick={() => void failStale(task)}>结束卡住任务</button
                    >
                  {/if}
                  <small>{task.error || "点击查看实时输出"}</small>
                </td>
              </tr>
            {/each}
          {/if}
        </tbody>
      </table>
    </div>
    {#if total > pageSize}
      <nav class="pagination" aria-label="任务记录分页">
        <span>第 {page + 1}/{pageCount} 页 · 共 {total} 条</span>
        <button
          type="button"
          onclick={() => goToPage(page - 1)}
          disabled={page === 0}
          aria-label="上一页">‹</button
        >
        <form
          class="page-jump"
          onsubmit={(event) => {
            event.preventDefault();
            jumpToPage();
          }}
        >
          <label for="task-page-number">跳至</label>
          <input
            id="task-page-number"
            type="number"
            min="1"
            max={pageCount}
            bind:value={pageInput}
            aria-label="跳转到页码"
          />
          <button type="submit">跳转</button>
        </form>
        <button
          type="button"
          onclick={() => goToPage(page + 1)}
          disabled={page >= pageCount - 1}
          aria-label="下一页">›</button
        >
      </nav>
    {/if}
  </section>

  <footer>
    Host Hive · 节点控制台 · 任务日志
    <em>仅展示受支持的固定任务及其执行输出。</em>
  </footer>
</NodeShell>

{#if activeTask}
  <div
    class="log-modal"
    role="dialog"
    aria-modal="true"
    aria-labelledby="log-title"
  >
    <div class="log-dialog">
      <button
        class="log-close"
        type="button"
        aria-label="关闭"
        onclick={closeLog}>×</button
      >
      <h2 id="log-title">{typeLabel(activeTask)}</h2>
      <p>{logMeta}</p>
      <div class="log-body">
        <pre
          bind:this={logEl}
          onscroll={onLogScroll}
          aria-live="polite">{logText || "（暂无日志输出）"}</pre>
        <button
          class="log-bottom"
          type="button"
          hidden={logFollow}
          onclick={scrollLogToBottom}>↓ 回到底部</button
        >
      </div>
    </div>
  </div>
{/if}

<style>
  .refresh,
  .export {
    height: 32px;
    padding: 0 13px;
    border: 1px solid #e1ebe7;
    border-radius: 8px;
    background: #f8faf9;
    color: #526662;
    font-size: 10px;
    cursor: pointer;
  }

  .refresh:disabled,
  .export:disabled {
    opacity: 0.6;
    cursor: not-allowed;
  }

  .export {
    height: auto;
    padding: 10px 16px;
    border: 0;
    background: #173e37;
    color: #f4fffc;
    font-size: 12px;
    font-weight: 600;
  }

  .export:hover:not(:disabled) {
    background: #1d4d44;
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

  .page-heading h1 {
    margin: 0;
    font-size: 26px;
    letter-spacing: -0.7px;
  }

  .subtitle,
  .hint {
    color: #82928f;
    font-size: 12px;
  }

  .subtitle {
    margin: 7px 0 0;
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

  .stats {
    display: grid;
    grid-template-columns: repeat(4, 1fr);
    gap: 16px;
  }

  .stats article,
  .toolbar,
  .table-card {
    border: 1px solid #e8efec;
    border-radius: 13px;
    background: #fff;
    padding: 20px;
    box-shadow: 0 5px 18px rgba(24, 58, 54, 0.04);
  }

  .stats span,
  .stats b,
  .stats small {
    display: block;
  }

  .stats span,
  .stats small {
    color: #82928f;
    font-size: 11px;
  }

  .stats b {
    margin: 7px 0;
    font-size: 23px;
  }

  .stats b.empty {
    color: #82928f;
    font-size: 20px;
  }

  .toolbar {
    margin: 24px 0;
    display: flex;
    align-items: center;
    gap: 28px;
  }

  .toolbar input {
    width: 300px;
    padding: 10px 13px;
    border: 0;
    border-radius: 7px;
    background: #f5f8f6;
    color: inherit;
    font: inherit;
    font-size: 12px;
  }

  .filters {
    display: flex;
    gap: 4px;
  }

  .filters button {
    padding: 8px 13px;
    border: 0;
    border-radius: 7px;
    background: transparent;
    color: #82928f;
    cursor: pointer;
  }

  .filters button.selected {
    background: #eaf7f1;
    color: #228365;
    font-weight: 600;
  }

  .table-card h2 {
    margin: 0;
    font-size: 16px;
  }

  .hint {
    margin: 7px 0 18px;
  }

  .table-wrap {
    overflow: auto;
  }

  table {
    width: 100%;
    min-width: 920px;
    border-collapse: collapse;
    text-align: left;
    font-size: 11px;
  }

  th {
    padding: 12px 14px;
    border-top: 1px solid #ecf1ef;
    border-bottom: 1px solid #ecf1ef;
    color: #82928f;
    font-weight: 400;
  }

  td {
    padding: 14px;
    border-bottom: 1px solid #ecf1ef;
  }

  td b,
  td small {
    display: block;
  }

  td small {
    margin-top: 6px;
    color: #82928f;
    font-size: 10px;
  }

  /* 错误信息可能很长，限制列宽并截断为两行，避免撑破表格。 */
  .log-cell {
    max-width: 240px;
  }

  .log-cell small {
    display: -webkit-box;
    line-clamp: 2;
    -webkit-line-clamp: 2;
    -webkit-box-orient: vertical;
    overflow: hidden;
    overflow-wrap: anywhere;
  }

  .pill {
    display: inline-block;
    padding: 4px 9px;
    border-radius: 12px;
    background: #eaf7f0;
    color: #228365;
  }

  .pill.running,
  .pill.queued {
    background: #eaf4f8;
    color: #47879a;
  }

  .pill.failed,
  .pill.expired {
    background: #fff3e5;
    color: #b77b34;
  }

  .log-link,
  .fail-stale {
    padding: 0;
    border: 0;
    background: none;
    color: #278d6e;
    font-size: 11px;
    font-weight: 600;
    cursor: pointer;
  }

  .fail-stale {
    margin-left: 10px;
    color: #b45f58;
  }

  .fail-stale:disabled {
    opacity: 0.6;
    cursor: progress;
  }

  .table-empty {
    padding: 45px;
    text-align: center;
    color: #82928f;
  }

  .pagination {
    margin-top: 14px;
    padding-top: 12px;
    display: flex;
    align-items: center;
    justify-content: flex-end;
    gap: 6px;
    border-top: 1px solid #ecf1ef;
    color: #82928f;
    font-size: 10px;
  }

  .pagination > span {
    margin-right: 6px;
  }

  .pagination button {
    min-width: 28px;
    height: 28px;
    border: 1px solid #e1ebe7;
    border-radius: 5px;
    background: transparent;
    color: #526662;
    font-size: 14px;
    cursor: pointer;
  }

  .pagination button:disabled {
    opacity: 0.4;
    cursor: not-allowed;
  }

  .page-jump {
    display: flex;
    align-items: center;
    gap: 5px;
  }

  .page-jump input {
    width: 48px;
    height: 28px;
    padding: 0 5px;
    border: 1px solid #e1ebe7;
    border-radius: 5px;
    background: #f8faf9;
    color: inherit;
    font: inherit;
    text-align: center;
  }

  .page-jump button {
    padding: 0 8px;
    font-size: 11px;
  }

  footer {
    margin-top: 35px;
    color: #9baaa6;
    font-size: 10px;
  }

  footer em {
    float: right;
    font-style: normal;
  }

  .log-modal {
    position: fixed;
    inset: 0;
    z-index: 10;
    display: grid;
    place-items: center;
    padding: 24px;
    background: rgba(16, 42, 38, 0.53);
  }

  .log-dialog {
    position: relative;
    display: flex;
    flex-direction: column;
    width: min(900px, 100%);
    max-height: min(720px, 90vh);
    padding: 26px;
    border: 1px solid #dfeae5;
    border-radius: 14px;
    background: var(--log-panel, #fff);
    box-shadow: 0 18px 60px rgba(24, 58, 54, 0.2);
  }

  .log-dialog h2 {
    margin: 0 0 6px;
  }

  .log-dialog p {
    color: #82928f;
    font-size: 12px;
  }

  .log-body {
    position: relative;
    flex: 1;
    min-height: 0;
    margin: 18px 0 0;
    display: flex;
  }

  .log-dialog pre {
    flex: 1;
    min-height: min(260px, 40vh);
    margin: 0;
    padding: 16px;
    overflow: auto;
    border-radius: 8px;
    background: #142a29;
    color: #d8eee7;
    white-space: pre-wrap;
    word-break: break-word;
    font:
      12px/1.6 ui-monospace,
      SFMono-Regular,
      Consolas,
      monospace;
  }

  .log-bottom {
    position: absolute;
    right: 26px;
    bottom: 14px;
    padding: 6px 12px;
    border: 1px solid #3c5a52;
    border-radius: 14px;
    background: rgba(20, 42, 41, 0.92);
    color: #8ee2c4;
    font-size: 11px;
    cursor: pointer;
  }

  .log-bottom:hover {
    background: #1d4d44;
    color: #d8eee7;
  }

  .log-close {
    position: absolute;
    top: 12px;
    right: 16px;
    border: 0;
    background: transparent;
    color: #82928f;
    font-size: 25px;
    cursor: pointer;
  }

  :global(html[data-theme="dark"]) {
    --log-panel: #1a2522;
  }

  :global(html[data-theme="dark"]) .page-heading h1,
  :global(html[data-theme="dark"]) .table-card h2,
  :global(html[data-theme="dark"]) .stats b,
  :global(html[data-theme="dark"]) td b {
    color: #e1ece8;
  }

  :global(html[data-theme="dark"]) .stats article,
  :global(html[data-theme="dark"]) .toolbar,
  :global(html[data-theme="dark"]) .table-card {
    border-color: #2c3a36;
    background: #1a2522;
  }

  :global(html[data-theme="dark"]) .toolbar input {
    background: #14201d;
    color: #e1ece8;
  }

  :global(html[data-theme="dark"]) th,
  :global(html[data-theme="dark"]) td {
    border-color: #2c3a36;
  }

  :global(html[data-theme="dark"]) .filters button.selected {
    background: #234b3e;
    color: #8ee2c4;
  }

  :global(html[data-theme="dark"]) .refresh {
    border-color: #364640;
    background: #202d29;
    color: #a3b4ae;
  }

  :global(html[data-theme="dark"]) .error {
    border-color: #633b33;
    background: #382522;
    color: #f0aaa0;
  }

  :global(html[data-theme="dark"]) .log-dialog {
    border-color: #33423d;
  }

  :global(html[data-theme="dark"]) .pagination {
    border-top-color: #2c3a36;
  }

  :global(html[data-theme="dark"]) .pagination button,
  :global(html[data-theme="dark"]) .page-jump input {
    border-color: #364640;
    background: #202d29;
    color: #a3b4ae;
  }

  @media (max-width: 900px) {
    .stats {
      grid-template-columns: repeat(2, 1fr);
    }
  }

  @media (max-width: 560px) {
    .toolbar {
      display: block;
    }

    .toolbar input {
      width: 100%;
      margin-bottom: 10px;
    }

    .stats {
      gap: 8px;
    }

    .pagination {
      flex-wrap: wrap;
    }

    .pagination > span {
      flex: 1 0 100%;
      text-align: right;
    }

    .page-jump label {
      display: none;
    }

    footer em {
      float: none;
      display: block;
      margin-top: 8px;
    }
  }
</style>

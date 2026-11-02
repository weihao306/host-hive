<script lang="ts">
  import { onMount } from "svelte";
  import { ApiError } from "../lib/api/client";
  import {
    createEnrollment,
    listEnrollments,
    listPendingNodes,
    approvePendingNode,
    rejectPendingNode,
    revokeEnrollment,
  } from "../lib/api/agents";
  import { deleteNode, listNodes, setNodeStatus } from "../lib/api/nodes";
  import { formatCount } from "../lib/utils/format";
  import type { Node } from "../lib/types/node";
  import type {
    AgentEnrollment,
    EnrollmentCreateResult,
    PendingNode,
  } from "../lib/types/agent";
  import AppShell from "../lib/components/layout/AppShell.svelte";
  import PageHeading from "../lib/components/layout/PageHeading.svelte";

  const REFRESH_INTERVAL = 10_000;
  const ENROLLMENT_PREVIEW_LIMIT = 5;

  type Filter = "all" | "online" | "offline" | "local";

  const filterOptions: Array<[Filter, string]> = [
    ["all", "全部"],
    ["online", "在线"],
    ["offline", "离线"],
    ["local", "本机"],
  ];

  let nodes = $state<Node[]>([]);
  let nodesLoaded = $state(false);
  let loadingNodes = $state(false);
  let filter = $state<Filter>("all");
  let searchQuery = $state("");
  let errorMessage = $state("");

  let pending = $state<PendingNode[]>([]);
  // loading：尚未读取；ready：已读取（空则隐藏卡片）；error：读取失败（隐藏卡片）。
  let pendingState = $state<"loading" | "ready" | "error">("loading");
  let pendingBusyId = $state<string | null>(null);

  let modalOpen = $state(false);
  let enrollments = $state<AgentEnrollment[] | null>(null);
  let showAllEnrollments = $state(false);
  let enrollmentMode = $state<"single" | "batch">("single");
  let enrollmentTtl = $state("3600");
  let requireApproval = $state(true);
  let creatingEnrollment = $state(false);
  let enrollmentResult = $state<EnrollmentCreateResult | null>(null);
  let enrollmentError = $state("");
  let copied = $state(false);

  function statusLabel(node: Node): string {
    if (node.status === "disabled") return "已停用";
    const labels: Record<string, string> = {
      warning: "连接异常",
      failed: "连接失败",
      offline: "连接失败",
    };
    return (
      labels[node.status] ||
      (node.status === "online" ? "连接稳定" : "连接失败")
    );
  }

  function memoryPercent(node: Node): number {
    const used = node.metrics?.memory_used_bytes;
    const total = node.metrics?.memory_total_bytes;
    if (!Number.isFinite(used) || !Number.isFinite(total) || !total) return 0;
    return Math.round((used / total) * 100);
  }

  function loadLabel(node: Node): string {
    const loads = Array.isArray(node.metrics?.load_average)
      ? node.metrics.load_average
      : [];
    const load = Number.isFinite(loads[0]) ? Number(loads[0]).toFixed(2) : "—";
    const cores = Number.isFinite(node.metrics?.cpu_count)
      ? node.metrics.cpu_count
      : 0;
    return `负载 ${load}${cores ? ` · ${cores} 核` : ""}`;
  }

  const filteredNodes = $derived.by(() => {
    const query = searchQuery.trim().toLowerCase();
    return nodes.filter((node) => {
      const matchesFilter =
        filter === "all" ||
        (filter === "local" && node.id === "local") ||
        (filter === "online" && node.status === "online") ||
        (filter === "offline" && node.status !== "online");
      const searchable =
        `${node.name} ${node.hostname} ${node.ip || ""} ${node.id}`.toLowerCase();
      return matchesFilter && (!query || searchable.includes(query));
    });
  });

  const onlineCount = $derived(
    nodes.filter((node) => node.status === "online").length,
  );
  const localCount = $derived(
    nodes.filter((node) => node.id === "local").length,
  );

  const filterCounts = $derived<Record<Filter, string>>({
    all: formatCount(nodes.length),
    online: formatCount(onlineCount),
    offline: formatCount(nodes.length - onlineCount),
    local: formatCount(localCount),
  });

  const visibleEnrollments = $derived(
    enrollments?.slice(
      0,
      showAllEnrollments ? enrollments.length : ENROLLMENT_PREVIEW_LIMIT,
    ) ?? [],
  );

  async function loadNodes() {
    // 手动操作和定时刷新可能重叠，加载中直接跳过。
    if (loadingNodes) return;
    loadingNodes = true;
    try {
      nodes = await listNodes();
      nodesLoaded = true;
      await loadPending();
    } catch (error) {
      errorMessage =
        error instanceof ApiError && error.status !== 0
          ? "节点接口暂时不可用"
          : error instanceof Error
            ? error.message
            : "节点接口暂时不可用";
    } finally {
      loadingNodes = false;
    }
  }

  async function loadPending() {
    try {
      pending = await listPendingNodes();
      pendingState = "ready";
    } catch {
      // 待审批列表读取失败时隐藏整个卡片，与旧前端一致。
      pending = [];
      pendingState = "error";
    }
  }

  async function changeNode(
    id: string,
    action: "delete" | "disable" | "enable",
  ) {
    if (action === "delete") {
      if (
        !window.confirm(
          "删除此节点及其指标快照？此操作不可撤销，节点凭证也将失效。",
        )
      )
        return;
    }
    if (action === "disable") {
      if (!window.confirm("停用此节点？停用后服务端将拒绝该节点的后续信息。"))
        return;
    }
    try {
      if (action === "delete") {
        await deleteNode(id);
      } else {
        await setNodeStatus(id, action === "disable");
      }
      await loadNodes();
    } catch (error) {
      errorMessage = error instanceof Error ? error.message : "节点操作失败";
    }
  }

  async function updatePending(id: string, action: "approve" | "reject") {
    pendingBusyId = id;
    try {
      if (action === "approve") {
        await approvePendingNode(id);
      } else {
        await rejectPendingNode(id);
      }
      await loadNodes();
    } catch (error) {
      errorMessage = error instanceof Error ? error.message : "操作失败";
    } finally {
      pendingBusyId = null;
    }
  }

  function openEnrollmentModal() {
    enrollmentResult = null;
    enrollmentError = "";
    copied = false;
    showAllEnrollments = false;
    modalOpen = true;
    void loadEnrollments();
  }

  async function loadEnrollments() {
    try {
      enrollments = await listEnrollments();
    } catch (error) {
      enrollmentError =
        error instanceof Error ? error.message : "无法读取注册凭据";
    }
  }

  async function submitEnrollment() {
    creatingEnrollment = true;
    enrollmentError = "";
    try {
      enrollmentResult = await createEnrollment({
        mode: enrollmentMode,
        ttl_seconds: Number(enrollmentTtl),
        require_approval: requireApproval,
      });
      copied = false;
      await loadEnrollments();
    } catch (error) {
      enrollmentError =
        error instanceof Error ? error.message : "生成注册凭据失败";
    } finally {
      creatingEnrollment = false;
    }
  }

  async function revoke(id: string) {
    if (
      !window.confirm(
        "撤销此注册凭据？尚未使用的 token 和批量接入能力将立即失效。",
      )
    )
      return;
    try {
      await revokeEnrollment(id);
      await loadEnrollments();
    } catch (error) {
      enrollmentError = error instanceof Error ? error.message : "撤销失败";
    }
  }

  async function copyToken(token: string) {
    await navigator.clipboard.writeText(token);
    copied = true;
  }

  function enrollmentState(row: AgentEnrollment): string {
    if (row.revoked_at) return "已撤销";
    if (new Date(row.expires_at) <= new Date()) return "已过期";
    if (row.mode === "single" && row.used_at) return "已使用";
    return "有效";
  }

  function enrollmentRevocable(row: AgentEnrollment): boolean {
    return !row.revoked_at && new Date(row.expires_at) > new Date();
  }

  function formatDateTime(value: string | undefined): string {
    if (!value) return "—";
    return new Date(value).toLocaleString();
  }

  onMount(() => {
    void loadNodes();
    const timer = setInterval(() => {
      void loadNodes();
    }, REFRESH_INTERVAL);
    // 组件销毁时停止自动刷新，避免页面切换后继续请求。
    return () => clearInterval(timer);
  });
</script>

<AppShell
  active="nodes"
  breadcrumb={[{ label: "工作台" }, { label: "节点管理" }]}
>
  <PageHeading
    eyebrow="HOST HIVE　/　INFRASTRUCTURE"
    title="节点管理"
    subtitle="统一管理已接入 Host Hive 的服务器节点"
  >
    {#snippet actions()}
      <button class="add-node" type="button" onclick={openEnrollmentModal}
        >＋ 添加节点</button
      >
    {/snippet}
  </PageHeading>

  <section class="stats">
    <article class="card">
      <span class="stat-icon blue">⌘</span>
      <span class="stat-label"
        >全部节点<strong class:empty={!nodesLoaded || nodes.length === 0}
          >{nodesLoaded ? formatCount(nodes.length) : "—"}</strong
        ></span
      >
      <small>当前接入</small>
    </article>
    <article class="card">
      <span class="stat-icon green">✓</span>
      <span class="stat-label"
        >在线节点<strong class:empty={!nodesLoaded || onlineCount === 0}
          >{nodesLoaded ? formatCount(onlineCount) : "—"}</strong
        ></span
      >
      <small>运行正常</small>
    </article>
    <article class="card">
      <span class="stat-icon orange">!</span>
      <span class="stat-label"
        >需要关注<strong
          class:empty={!nodesLoaded || nodes.length === onlineCount}
          >{nodesLoaded ? formatCount(nodes.length - onlineCount) : "—"}</strong
        ></span
      >
      <small>资源偏高或离线</small>
    </article>
    <article class="card">
      <span class="stat-icon green">↻</span>
      <span class="stat-label"
        >最近同步<strong>{nodesLoaded ? "刚刚" : "—"}</strong></span
      >
      <small>自动同步 · 30 秒</small>
    </article>
  </section>

  {#if pendingState === "loading" || pending.length > 0}
    <section class="pending card">
      <div class="section-heading">
        <div>
          <h2>待审批 Agent</h2>
          <p>发现新主机后，请确认是否允许接入。审批通过前不会保存资源指标。</p>
        </div>
        <span class="approval-note">待审批信息仅用于识别</span>
      </div>
      <div class="pending-head">
        <span>主机</span><span>系统 / 架构</span><span>主机 ID</span><span
          >首次上线</span
        ><span></span>
      </div>
      <div class="pending-nodes">
        {#if pendingState === "loading"}
          <p class="loading">正在读取待审批节点…</p>
        {:else}
          {#each pending as node (node.id)}
            <article class="pending-row">
              <div>
                <strong>{node.name || "—"}</strong>
                <small>{node.hostname || "—"}</small>
              </div>
              <div>
                {node.os || "—"} · {node.arch || "—"}
                <small>Agent 节点</small>
              </div>
              <code>{node.id.slice(0, 12)}…</code>
              <span>{formatDateTime(node.first_seen_at)}</span>
              <div class="pending-actions">
                <button
                  type="button"
                  disabled={pendingBusyId === node.id}
                  onclick={() => void updatePending(node.id, "approve")}
                  >接纳</button
                >
                <button
                  type="button"
                  disabled={pendingBusyId === node.id}
                  onclick={() => void updatePending(node.id, "reject")}
                  >拒绝</button
                >
              </div>
            </article>
          {/each}
        {/if}
      </div>
      <p class="pending-foot">
        ⓘ 接纳后才开始接收并保存资源指标；拒绝的主机将被断开，后续相同主机 ID
        的连接也会被拒绝。
      </p>
    </section>
  {/if}

  <section class="toolbar card">
    <input
      type="search"
      placeholder="⌕  搜索节点名称、主机名、IP 或 ID"
      bind:value={searchQuery}
    />
    <div class="filters">
      {#each filterOptions as [key, label] (key)}
        <button
          type="button"
          class:selected={filter === key}
          onclick={() => (filter = key)}
          >{label} <b>{filterCounts[key]}</b></button
        >
      {/each}
    </div>
  </section>

  <section class="list card">
    <div class="list-head">
      <div>
        <h2>节点列表</h2>
        <p>
          {nodesLoaded
            ? `共 ${nodes.length} 个节点 · 按最近连接时间排序`
            : "正在加载节点…"}
        </p>
      </div>
      <select aria-label="排序">
        <option>最近连接</option>
      </select>
    </div>
    <div class="table-head">
      <span>节点</span><span>系统与连接</span><span>资源使用</span><span
        >最近连接</span
      ><span></span>
    </div>
    <div class="nodes-list">
      {#if !nodesLoaded}
        <p class="loading">正在读取节点数据…</p>
      {:else if filteredNodes.length === 0}
        <p class="loading">没有匹配的节点</p>
      {:else}
        {#each filteredNodes as node, index (node.id)}
          {@const online = node.status === "online"}
          {@const label = statusLabel(node)}
          {@const memory = memoryPercent(node)}
          <article class="node-row" class:first-row={index === 0}>
            <div class="node-name">
              <span class="node-icon" class:online
                >{node.id === "local" ? "⌂" : "⌘"}</span
              >
              <div>
                <strong>{node.name || "—"}</strong>
                <span class="badge" class:offline={!online}>● {label}</span>
                <small
                  >{node.hostname || "—"}{node.ip
                    ? `　·　${node.ip}`
                    : ""}　·　{node.id}</small
                >
              </div>
            </div>
            <div class="system">
              <span>{node.os || "—"} · {node.arch || "—"}</span>
              <b
                >{node.connection_type === "local"
                  ? "本机 · 直连"
                  : "Agent · 已认证"}</b
              >
            </div>
            <div class="resources">
              <span>{loadLabel(node)}　　内存 {memory}%</span>
              <i><b style:width="{memory}%"></b></i>
            </div>
            <div class="last">
              <span>{node.last_seen_at || "—"}</span>
              <b class:warn={!online}>{label}</b>
            </div>
            <div class="node-actions">
              <a
                class="detail-link"
                class:muted={!online}
                href="/nodes/{encodeURIComponent(node.id)}"
                aria-label="查看 {node.name} 详情">详情</a
              >
              {#if node.id !== "local"}
                <button
                  type="button"
                  disabled={loadingNodes}
                  onclick={() =>
                    void changeNode(
                      node.id,
                      node.status === "disabled" ? "enable" : "disable",
                    )}>{node.status === "disabled" ? "启用" : "停用"}</button
                >
                <button
                  type="button"
                  class="delete-node"
                  disabled={loadingNodes}
                  onclick={() => void changeNode(node.id, "delete")}
                  >删除</button
                >
              {/if}
            </div>
          </article>
        {/each}
      {/if}
    </div>
    <footer>
      <span>
        显示 {filteredNodes.length ? 1 : 0}–{filteredNodes.length} / 共 {filteredNodes.length}
        个节点
      </span>
    </footer>
  </section>

  <div class="error" role="alert" hidden={errorMessage === ""}>
    {errorMessage}
  </div>

  {#if modalOpen}
    <div class="node-modal-backdrop">
      <button
        class="backdrop-hit"
        type="button"
        tabindex="-1"
        aria-label="关闭"
        onclick={() => (modalOpen = false)}
      ></button>
      <div
        class="node-modal"
        role="dialog"
        aria-modal="true"
        aria-labelledby="node-modal-title"
      >
        <header>
          <h2 id="node-modal-title">接入节点</h2>
          <button
            type="button"
            aria-label="关闭"
            onclick={() => (modalOpen = false)}>×</button
          >
        </header>
        <div class="node-modal-body">
          {#if enrollmentResult}
            <div>
              <p class="form-hint">
                {enrollmentResult.mode === "batch"
                  ? `批量凭据有效至 ${formatDateTime(enrollmentResult.expires_at)}，可注册多个节点。`
                  : `单次凭据有效至 ${formatDateTime(enrollmentResult.expires_at)}，成功注册一个节点后立即失效。`}
              </p>
              <label for="enrollment-token">一次性显示的注册凭据</label>
              <textarea id="enrollment-token" readonly rows="3"
                >{enrollmentResult.token}</textarea
              >
              <button
                class="add-node"
                type="button"
                onclick={() => void copyToken(enrollmentResult?.token ?? "")}
                >{copied ? "已复制" : "复制凭据"}</button
              >
              <pre
                class="agent-command">host-hive agent --server https://&lt;server-address&gt; --token {enrollmentResult.token} --name &lt;node-name&gt;</pre>
            </div>
          {:else}
            <div>
              <label for="enrollment-mode">注册凭据类型</label>
              <select id="enrollment-mode" bind:value={enrollmentMode}>
                <option value="single">单次接入（仅注册一个节点）</option>
                <option value="batch">批量接入（可注册多个节点）</option>
              </select>
              <label class="check-label">
                <input type="checkbox" bind:checked={requireApproval} />
                新节点需要审批后接纳</label
              >
              <label for="enrollment-ttl">有效期</label>
              <select id="enrollment-ttl" bind:value={enrollmentTtl}>
                <option value="3600">1 小时</option>
                <option value="86400">24 小时</option>
              </select>
              <p class="form-hint">
                批量凭据只允许注册新节点。注册后每个节点会获得独立凭证；可在凭据列表撤销批量注册权限。
              </p>
              <button
                class="add-node"
                type="button"
                disabled={creatingEnrollment}
                onclick={() => void submitEnrollment()}>生成接入凭据</button
              >
            </div>
          {/if}
          <section class="enrollment-list">
            <div class="enrollment-list-header">
              <h3>
                注册凭据{#if enrollments !== null}
                  · {enrollments.length}{/if}
              </h3>
              {#if enrollments && enrollments.length > ENROLLMENT_PREVIEW_LIMIT}
                <button
                  class="show-enrollments"
                  type="button"
                  aria-expanded={showAllEnrollments}
                  aria-controls="enrollment-rows"
                  onclick={() => (showAllEnrollments = !showAllEnrollments)}
                  >{showAllEnrollments
                    ? "收起"
                    : `查看全部 ${enrollments.length} 条`}</button
                >
              {/if}
            </div>
            <div id="enrollment-rows">
              {#if enrollments === null}
                <p class="loading">加载中…</p>
              {:else if enrollments.length === 0}
                <p class="loading">暂无注册凭据</p>
              {:else}
                {#each visibleEnrollments as row (row.id)}
                  <article class="enrollment-row">
                    <span>
                      <b>{row.mode === "batch" ? "批量接入" : "单次接入"}</b>
                      <small
                        >{formatDateTime(row.expires_at)} · {enrollmentState(
                          row,
                        )}</small
                      >
                    </span>
                    {#if enrollmentRevocable(row)}
                      <button type="button" onclick={() => void revoke(row.id)}
                        >撤销</button
                      >
                    {/if}
                  </article>
                {/each}
              {/if}
            </div>
          </section>
          <p class="error" role="alert" hidden={enrollmentError === ""}>
            {enrollmentError}
          </p>
        </div>
      </div>
    </div>
  {/if}

  <small class="page-foot">
    Host Hive · 节点管理 <span>所有节点连接与操作均记录在操作审计中。</span>
  </small>
</AppShell>

<style>
  .add-node {
    border: 0;
    border-radius: 8px;
    padding: 10px 14px;
    background: #173e37;
    color: #bdf5e5;
    font-size: 12px;
    cursor: pointer;
  }

  .add-node:disabled {
    opacity: 1;
    cursor: wait;
  }

  .stats {
    display: grid;
    grid-template-columns: repeat(4, 1fr);
    gap: 16px;
  }

  .stats article {
    min-height: 92px;
    padding: 20px 16px;
    display: flex;
    align-items: center;
    gap: 13px;
  }

  .stat-icon {
    width: 36px;
    height: 36px;
    border-radius: 50%;
    display: grid;
    place-items: center;
    font-size: 18px;
  }

  .stat-icon.blue {
    background: #eaf0fb;
    color: #6975d8;
  }

  .stat-icon.green {
    background: #e7f7f0;
    color: #27b98f;
  }

  .stat-icon.orange {
    background: #fff3e5;
    color: #d59444;
  }

  .stat-label {
    font-size: 11px;
    color: #82928f;
    display: grid;
    gap: 5px;
  }

  .stats strong {
    font-size: 23px;
    color: #1c302e;
  }

  .stats strong.empty {
    font-size: 20px;
    color: #82928f;
  }

  .stats small {
    margin-left: auto;
    align-self: flex-end;
    color: #279b7d;
    font-size: 10px;
  }

  .pending {
    margin-top: 24px;
    padding: 22px 23px 12px;
  }

  .section-heading {
    display: flex;
    justify-content: space-between;
    align-items: flex-start;
    gap: 16px;
  }

  .section-heading h2 {
    margin: 0;
    font-size: 17px;
  }

  .section-heading p {
    margin: 7px 0 18px;
    color: #82928f;
    font-size: 11px;
  }

  .approval-note {
    padding: 8px 12px;
    border: 1px solid #f4e3c3;
    border-radius: 7px;
    background: #fff9ed;
    color: #a9782e;
    font-size: 10px;
    white-space: nowrap;
  }

  .pending-head,
  .pending-row {
    display: grid;
    grid-template-columns: 1.5fr 1fr 1fr 0.8fr 160px;
    gap: 20px;
    align-items: center;
  }

  .pending-head {
    padding: 12px 8px;
    border-top: 1px solid #ecf1ef;
    color: #82928f;
    font-size: 10px;
  }

  .pending-row {
    min-height: 68px;
    padding: 10px 8px;
    border-top: 1px solid #ecf1ef;
    font-size: 11px;
    color: #405551;
  }

  .pending-row strong,
  .pending-row small {
    display: block;
  }

  .pending-row strong {
    color: #243b37;
    font-size: 12px;
  }

  .pending-row small {
    margin-top: 6px;
    color: #8b9a96;
    font-size: 10px;
  }

  .pending-row code {
    color: #526762;
    font-size: 10px;
  }

  .pending-actions {
    display: flex;
    gap: 8px;
  }

  .pending-actions button {
    border: 0;
    border-radius: 7px;
    padding: 8px 13px;
    background: #e7f7f0;
    color: #228365;
    cursor: pointer;
    font: inherit;
  }

  .pending-actions button + button {
    border: 1px solid #eadede;
    background: #fff;
    color: #a85b55;
  }

  .pending-actions button:disabled {
    opacity: 0.55;
    cursor: wait;
  }

  .pending-foot {
    margin: 10px 0 0;
    padding: 7px 10px;
    border-radius: 6px;
    background: #f7faf8;
    color: #82928f;
    font-size: 10px;
  }

  .toolbar {
    height: 62px;
    margin-top: 24px;
    padding: 16px 23px;
    display: flex;
    align-items: center;
  }

  .toolbar input {
    border: 0;
    background: #f5f8f6;
    border-radius: 7px;
    padding: 8px 14px;
    width: 330px;
    color: #1c302e;
  }

  .toolbar input:focus {
    outline: 1px solid #b6ded2;
  }

  .filters {
    display: flex;
    gap: 10px;
    margin-left: 45px;
  }

  .filters button {
    border: 0;
    background: transparent;
    color: #82928f;
    padding: 9px 12px;
    border-radius: 7px;
    font-size: 11px;
    cursor: pointer;
  }

  .filters button.selected {
    background: #eaf7f1;
    color: #228365;
    font-weight: 600;
  }

  .list {
    margin-top: 24px;
    padding: 20px 23px;
  }

  .list-head {
    display: flex;
    justify-content: space-between;
  }

  .list-head h2 {
    font-size: 16px;
    margin: 0;
  }

  .list-head p {
    font-size: 10px;
    color: #82928f;
    margin: 6px 0 18px;
  }

  .list-head select {
    height: 28px;
    border: 0;
    background: #f5f8f6;
    border-radius: 7px;
    padding: 0 12px;
    color: #526662;
    font-size: 10px;
  }

  .table-head,
  .node-row {
    display: grid;
    grid-template-columns: 1.5fr 1fr 1fr 0.7fr 174px;
    gap: 20px;
    align-items: center;
  }

  .table-head {
    border-top: 1px solid #ecf1ef;
    padding: 20px 24px 12px;
    color: #82928f;
    font-size: 10px;
  }

  .node-row {
    min-height: 84px;
    padding: 14px 24px;
    border-top: 1px solid #ecf1ef;
    font-size: 11px;
  }

  .node-row.first-row {
    background: #f8faf9;
    border-radius: 9px;
  }

  .node-name {
    display: flex;
    gap: 16px;
    align-items: center;
  }

  .node-name > div {
    min-width: 0;
  }

  .node-icon {
    width: 42px;
    height: 42px;
    border-radius: 50%;
    display: grid;
    place-items: center;
    background: #eef0ff;
    color: #6975d8;
    font-size: 19px;
    flex: none;
  }

  .node-icon.online {
    background: #e7f7f0;
    color: #299b7d;
  }

  .node-name strong {
    font-size: 12px;
    margin-right: 8px;
  }

  .node-name small,
  .system span,
  .system b,
  .last span,
  .last b {
    display: block;
    color: #82928f;
    font-size: 10px;
    margin-top: 7px;
    font-weight: 400;
  }

  .badge {
    background: #e7f7f0;
    color: #228365;
    padding: 4px 7px;
    border-radius: 10px;
    font-size: 9px;
  }

  .badge.offline {
    background: #f0f2f1;
    color: #879691;
  }

  .system b {
    color: #1c302e;
  }

  .resources span {
    font-size: 10px;
    color: #82928f;
  }

  .resources i {
    height: 4px;
    background: #eaf0ed;
    display: block;
    border-radius: 3px;
    margin-top: 12px;
  }

  .resources i b {
    height: 100%;
    display: block;
    background: #35bd96;
    border-radius: 3px;
  }

  .last b {
    color: #279b7d;
  }

  .last b.warn {
    color: #b77b34;
  }

  .detail-link {
    justify-self: end;
    padding: 8px 12px;
    border-radius: 7px;
    background: #eaf7f1;
    color: #228365;
    font-size: 10px;
    font-weight: 600;
    text-decoration: none;
    white-space: nowrap;
  }

  .detail-link:hover {
    background: #dcf2e9;
  }

  .detail-link.muted {
    background: #f5f8f6;
    color: #71837f;
  }

  .node-actions {
    display: flex;
    justify-self: end;
    align-items: center;
    gap: 5px;
  }

  .node-actions button {
    border: 1px solid #f1e2c7;
    border-radius: 6px;
    padding: 7px 8px;
    background: #fff8ec;
    color: #a9782e;
    cursor: pointer;
    font: inherit;
    font-size: 10px;
    white-space: nowrap;
  }

  .node-actions button.delete-node {
    border-color: #eadada;
    background: #fff;
    color: #a85b55;
  }

  .node-actions button:disabled {
    opacity: 0.55;
    cursor: wait;
  }

  .list footer {
    border-top: 1px solid #ecf1ef;
    padding-top: 16px;
    margin-top: 0;
    color: #82928f;
    font-size: 10px;
  }

  .error {
    margin-top: 16px;
    color: #a54c3c;
    background: #fff1ef;
    border: 1px solid #f0d2cc;
    border-radius: 8px;
    padding: 11px;
    font-size: 11px;
  }

  .loading {
    color: #82928f;
    font-size: 12px;
    padding: 22px;
  }

  .page-foot {
    display: block;
    color: #9baaa6;
    font-size: 10px;
    margin-top: 20px;
  }

  .page-foot span {
    float: right;
  }

  .node-modal-backdrop {
    position: fixed;
    inset: 0;
    z-index: 20;
    display: grid;
    place-items: center;
    padding: 20px;
    background: rgba(12, 27, 24, 0.48);
  }

  .backdrop-hit {
    position: absolute;
    inset: 0;
    border: 0;
    background: transparent;
    cursor: default;
  }

  .node-modal {
    position: relative;
    z-index: 1;
    width: min(620px, 100%);
    max-height: 90vh;
    overflow: auto;
    border: 1px solid #dce7e2;
    border-radius: 14px;
    background: #fff;
    box-shadow: 0 20px 60px #102b2540;
    color: #1c302e;
  }

  .node-modal > header {
    display: flex;
    align-items: center;
    justify-content: space-between;
    padding: 18px 22px;
    border-bottom: 1px solid #e8efec;
  }

  .node-modal > header h2 {
    margin: 0;
    font-size: 17px;
  }

  .node-modal > header button {
    border: 0;
    background: transparent;
    font-size: 24px;
    cursor: pointer;
    color: #667873;
  }

  .node-modal-body {
    padding: 20px 22px;
  }

  .node-modal-body label {
    display: block;
    margin: 12px 0 6px;
    font-size: 12px;
    font-weight: 600;
  }

  .node-modal-body select,
  .node-modal-body textarea {
    width: 100%;
    padding: 10px;
    border: 1px solid #dbe5e0;
    border-radius: 7px;
    background: #f8faf9;
    color: inherit;
    font: inherit;
  }

  .node-modal-body .form-hint {
    margin: 12px 0;
    color: #748780;
    font-size: 11px;
    line-height: 1.6;
  }

  .node-modal-body .agent-command {
    overflow: auto;
    padding: 12px;
    border-radius: 7px;
    background: #f1f5f3;
    font-size: 11px;
    white-space: pre-wrap;
    overflow-wrap: anywhere;
  }

  .enrollment-list {
    margin-top: 22px;
    border-top: 1px solid #e8efec;
    padding-top: 16px;
  }

  .enrollment-list h3 {
    margin: 0;
    font-size: 14px;
  }

  .enrollment-list-header {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 12px;
    margin-bottom: 8px;
  }

  .show-enrollments {
    border: 0;
    padding: 4px 0;
    background: transparent;
    color: #228365;
    cursor: pointer;
    font: inherit;
    font-size: 11px;
    white-space: nowrap;
  }

  .enrollment-row {
    display: flex;
    justify-content: space-between;
    align-items: center;
    gap: 12px;
    padding: 10px 0;
    border-top: 1px solid #eef2f0;
    font-size: 12px;
  }

  .enrollment-row small {
    display: block;
    margin-top: 4px;
    color: #82928f;
    font-size: 10px;
  }

  .enrollment-row button {
    border: 1px solid #e3c7c1;
    border-radius: 6px;
    padding: 6px 9px;
    background: #fff8f6;
    color: #a54c3c;
    cursor: pointer;
    font: inherit;
    font-size: 11px;
  }

  .node-modal-body .error {
    display: block;
  }

  .node-modal-body .error[hidden] {
    display: none;
  }

  :global(html[data-theme="dark"]) .stats strong,
  :global(html[data-theme="dark"]) .system b,
  :global(html[data-theme="dark"]) .node-name strong,
  :global(html[data-theme="dark"]) .list-head h2,
  :global(html[data-theme="dark"]) .section-heading h2,
  :global(html[data-theme="dark"]) .pending-row strong {
    color: #e1ece8;
  }

  :global(html[data-theme="dark"]) .stats strong.empty {
    color: #9aaba5;
  }

  :global(html[data-theme="dark"]) .toolbar input,
  :global(html[data-theme="dark"]) .list-head select {
    background: #24312d;
    color: #e1ece8;
  }

  :global(html[data-theme="dark"]) .filters button.selected,
  :global(html[data-theme="dark"]) .detail-link,
  :global(html[data-theme="dark"]) .pending-actions button {
    background: #234b3e;
    color: #8ee2c4;
  }

  :global(html[data-theme="dark"]) .detail-link.muted {
    background: #24312d;
    color: #9aaba5;
  }

  :global(html[data-theme="dark"]) .node-row.first-row,
  :global(html[data-theme="dark"]) .pending-foot {
    background: #202d29;
  }

  :global(html[data-theme="dark"]) .table-head,
  :global(html[data-theme="dark"]) .node-row,
  :global(html[data-theme="dark"]) .list footer,
  :global(html[data-theme="dark"]) .pending-head,
  :global(html[data-theme="dark"]) .pending-row {
    border-color: #2c3a36;
  }

  :global(html[data-theme="dark"]) .badge.offline {
    background: #303b37;
    color: #b1beb9;
  }

  :global(html[data-theme="dark"]) .resources i {
    background: #2c3a36;
  }

  :global(html[data-theme="dark"]) .error {
    border-color: #633b33;
    background: #382522;
    color: #f0aaa0;
  }

  :global(html[data-theme="dark"]) .node-modal {
    background: #1a2522;
    border-color: #2c3a36;
    color: #e1ece8;
  }

  :global(html[data-theme="dark"]) .node-modal > header {
    border-color: #2c3a36;
  }

  :global(html[data-theme="dark"]) .node-modal-body select,
  :global(html[data-theme="dark"]) .node-modal-body textarea {
    background: #24312d;
    border-color: #364640;
    color: #e1ece8;
  }

  :global(html[data-theme="dark"]) .node-modal-body .agent-command {
    background: #202d29;
  }

  :global(html[data-theme="dark"]) .enrollment-list,
  :global(html[data-theme="dark"]) .enrollment-row {
    border-color: #2c3a36;
  }

  :global(html[data-theme="dark"]) .show-enrollments {
    color: #8ee2c4;
  }

  :global(html[data-theme="dark"]) .pending-actions button + button,
  :global(html[data-theme="dark"]) .enrollment-row button,
  :global(html[data-theme="dark"]) .node-actions button.delete-node {
    background: transparent;
    border-color: #633b33;
    color: #f0aaa0;
  }

  :global(html[data-theme="dark"]) .node-actions button {
    background: #2e2b20;
    border-color: #5c4d2e;
    color: #e0b56a;
  }

  @media (max-width: 900px) {
    .stats {
      grid-template-columns: repeat(2, 1fr);
    }

    .table-head {
      display: none;
    }

    .node-row {
      grid-template-columns: 1fr 1fr auto;
    }

    .resources,
    .last {
      display: none;
    }

    .node-actions {
      grid-column: 1 / -1;
      justify-self: start;
    }

    .filters {
      margin-left: 12px;
      gap: 0;
    }

    .toolbar input {
      width: 240px;
    }

    .pending-head {
      display: none;
    }

    .pending-row {
      grid-template-columns: 1fr auto;
      gap: 8px 12px;
    }

    .pending-row code,
    .pending-row > span {
      display: none;
    }

    .pending-actions {
      grid-column: 1 / -1;
    }
  }

  @media (max-width: 560px) {
    .stats {
      grid-template-columns: 1fr;
    }

    .toolbar {
      height: auto;
      display: block;
      padding: 12px;
    }

    .toolbar input {
      width: 100%;
    }

    .filters {
      margin: 8px 0 0;
    }

    .page-foot span {
      float: none;
      display: block;
      margin-top: 5px;
    }
  }
</style>

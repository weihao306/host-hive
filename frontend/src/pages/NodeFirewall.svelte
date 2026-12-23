<script lang="ts">
  import { onDestroy, onMount } from "svelte";
  import { getFirewallStatus, updateFirewallRule } from "../lib/api/firewall";
  import { ApiError } from "../lib/api/client";
  import { getNode } from "../lib/api/nodes";
  import type {
    FirewallAction,
    FirewallChange,
    FirewallProtocol,
    FirewallRule,
    FirewallRuleKind,
    FirewallRuleSpec,
    FirewallStatus,
  } from "../lib/types/firewall";
  import type { Node } from "../lib/types/node";
  import NodeShell from "../lib/components/layout/NodeShell.svelte";

  let { nodeId }: { nodeId: string } = $props();
  const pathNodeID = $derived(decodeURIComponent(nodeId || "local"));

  const tabs: Array<{ key: FirewallRuleKind; label: string; hint: string }> = [
    { key: "ports", label: "端口规则", hint: "按 TCP/UDP 开放单个端口或连续范围。" },
    { key: "sources", label: "IP 规则", hint: "允许、丢弃或拒绝指定来源的入站流量。" },
    { key: "forwards", label: "端口转发", hint: "将入口端口映射到本机或指定 IPv4 地址的端口。" },
  ];

  function initialTab(): FirewallRuleKind {
    const tab = new URLSearchParams(window.location.search).get("tab");
    return tab === "sources" || tab === "forwards" ? tab : "ports";
  }

  let activeTab = $state<FirewallRuleKind>(initialTab());
  let node = $state<Node | null>(null);
  let status = $state<FirewallStatus | null>(null);
  let selectedZone = $state("");
  let loadingNode = $state(true);
  let loadingStatus = $state(false);
  let applying = $state(false);
  let nodeError = $state("");
  let statusError = $state("");
  let actionError = $state("");
  let writeBlocked = $state("");
  let message = $state("");

  let portsDraft = $state({ port: "", protocol: "tcp" as FirewallProtocol });
  let sourcesDraft = $state({ source: "", action: "accept" as FirewallAction });
  let forwardsDraft = $state({ port: "", protocol: "tcp" as FirewallProtocol, to_port: "", to_address: "" });
  let formOpen = $state(false);

  interface Confirmation {
    kind: FirewallRuleKind;
    operation: "add" | "remove";
    title: string;
    zone: string;
    rule: FirewallRuleSpec;
    layers?: string;
  }
  let confirmation = $state<Confirmation | null>(null);
  let confirmationError = $state("");
  let confirmDialog = $state<HTMLDialogElement | undefined>();

  let statusRequest: AbortController | undefined;
  let applyRequest: AbortController | undefined;

  const defaultZone = $derived(status?.default_zone || status?.zones?.[0] || "");
  const currentZone = $derived(selectedZone || status?.zone || defaultZone);
  const zoneOptions = $derived(status?.zones ?? []);
  // 规则列表与写操作只在状态响应明确对应当前选中区域、且没有加载或读取错误时开放。
  // stopped/unavailable 终态不携带区域，不参与该匹配：模板在其之前单独展示终态空状态。
  const statusVisible = $derived(
    status !== null && !loadingStatus && !statusError && status.zone === currentZone,
  );
  const stateLabel = $derived(
    status?.state === "running" ? "运行中" : status?.state === "stopped" ? "已停止" : status?.state === "unavailable" ? "不可用" : "未知",
  );
  const canEdit = $derived(Boolean(node) && statusVisible && status?.state === "running" && currentZone !== "");
  const canWrite = $derived(canEdit && !writeBlocked);
  const activeRules = $derived(statusVisible ? (status?.rules ?? []).filter((rule) => rule.kind === activeTab) : []);
  const activeMeta = $derived(tabs.find((tab) => tab.key === activeTab)!);

  function displayError(cause: unknown): string {
    return cause instanceof ApiError && cause.message ? cause.message : "请求失败，请稍后核对节点状态。";
  }

  function resetDrafts() {
    portsDraft = { port: "", protocol: "tcp" };
    sourcesDraft = { source: "", action: "accept" };
    forwardsDraft = { port: "", protocol: "tcp", to_port: "", to_address: "" };
    formOpen = false;
    confirmation = null;
    confirmationError = "";
    actionError = "";
    writeBlocked = "";
  }

  // 按确认时捕获的规则类型清理草稿，避免请求期间切换 tab 影响其他草稿或表单。
  function clearDraft(kind: FirewallRuleKind) {
    if (kind === "ports") portsDraft = { port: "", protocol: "tcp" };
    else if (kind === "sources") sourcesDraft = { source: "", action: "accept" };
    else forwardsDraft = { port: "", protocol: "tcp", to_port: "", to_address: "" };
    if (activeTab === kind) {
      formOpen = false;
      actionError = "";
    }
  }

  function isZoneNotFound(cause: unknown): boolean {
    return cause instanceof ApiError && cause.status === 404 && /区域.*不存在/.test(cause.message);
  }

  async function loadStatus(allowZoneRecovery = true) {
    let allowRecovery = allowZoneRecovery;
    while (true) {
      statusRequest?.abort();
      const request = new AbortController();
      statusRequest = request;
      loadingStatus = true;
      statusError = "";
      try {
        const result = await getFirewallStatus(pathNodeID, selectedZone, request.signal);
        if (request.signal.aborted) return;
        status = result;
        writeBlocked = "";
        if (!selectedZone) selectedZone = result.zone || result.default_zone || result.zones?.[0] || "";
        return;
      } catch (cause) {
        if (request.signal.aborted) return;
        // 区域被外部删除时不再卡在旧区域的 404：清空选择并回落默认区域重读一次。
        if (allowRecovery && selectedZone && isZoneNotFound(cause)) {
          selectedZone = "";
          status = null;
          allowRecovery = false;
          continue;
        }
        statusError = displayError(cause);
        return;
      } finally {
        if (!request.signal.aborted) loadingStatus = false;
      }
    }
  }

  async function initialize() {
    loadingNode = true;
    nodeError = "";
    try {
      node = await getNode(pathNodeID);
      await loadStatus();
    } catch (cause) {
      nodeError = displayError(cause);
    } finally {
      loadingNode = false;
    }
  }

  function switchTab(key: FirewallRuleKind) {
    if (applying) return;
    activeTab = key;
    formOpen = false;
    confirmation = null;
    confirmationError = "";
    actionError = "";
    const url = new URL(window.location.href);
    url.searchParams.set("tab", key);
    window.history.replaceState({}, "", url);
  }

  async function selectZone(event: Event) {
    const value = (event.currentTarget as HTMLSelectElement).value;
    if (value === selectedZone || applying) return;
    selectedZone = value;
    resetDrafts();
    await loadStatus();
  }

  async function refresh() {
    if (applying) return;
    // 手动刷新只重新核对节点状态，不清空用户尚未提交的输入。
    await loadStatus();
  }

  function validatePort(value: string, allowRange: boolean): string {
    const trimmed = value.trim();
    if (!/^\d{1,5}(?:-\d{1,5})?$/.test(trimmed)) return "端口必须为 1–65535 或端口范围";
    const parts = trimmed.split("-").map(Number);
    if (parts[0] < 1 || parts[0] > 65535) return "端口必须为 1–65535";
    if (parts.length === 2) {
      if (!allowRange) return "转发端口不能使用范围";
      if (parts[1] < parts[0] || parts[1] > 65535) return "范围终点必须不小于起点且不大于 65535";
    }
    return "";
  }

  function validateIPv4(value: string): string {
    const trimmed = value.trim();
    if (!trimmed) return "";
    if (!/^(\d{1,3}\.){3}\d{1,3}$/.test(trimmed)) return "转发目标必须为有效的 IPv4 单播地址；本机转发请留空";
    const fields = trimmed.split(".");
    const parts = fields.map(Number);
    if (fields.some((field) => field.length > 1 && field.startsWith("0"))) return "转发目标必须为有效的 IPv4 单播地址；本机转发请留空";
    if (parts.some((part) => part > 255)) return "转发目标必须为有效的 IPv4 单播地址；本机转发请留空";
    if (parts.every((part) => part === 0)) return "转发目标不能为未指定地址";
    if (parts[0] >= 224 && parts[0] <= 239) return "转发目标不能为组播地址";
    return "";
  }

  function buildRule(): { rule?: FirewallRuleSpec; error?: string } {
    if (activeTab === "ports") {
      const error = validatePort(portsDraft.port, true);
      if (error) return { error };
      return { rule: { kind: "ports", port: portsDraft.port.trim(), protocol: portsDraft.protocol } };
    }
    if (activeTab === "sources") {
      if (!sourcesDraft.source.trim()) return { error: "请输入来源 IP、IPv6 地址或 CIDR" };
      return { rule: { kind: "sources", source: sourcesDraft.source.trim(), action: sourcesDraft.action } };
    }
    const portError = validatePort(forwardsDraft.port, false);
    if (portError) return { error: portError };
    const targetPortError = validatePort(forwardsDraft.to_port, false);
    if (targetPortError) return { error: targetPortError };
    const addressError = validateIPv4(forwardsDraft.to_address);
    if (addressError) return { error: addressError };
    return {
      rule: {
        kind: "forwards",
        port: forwardsDraft.port.trim(),
        protocol: forwardsDraft.protocol,
        to_port: forwardsDraft.to_port.trim(),
        to_address: forwardsDraft.to_address.trim(),
      },
    };
  }

  function prepareAdd() {
    if (!canWrite || applying) return;
    const result = buildRule();
    actionError = result.error ?? "";
    if (!result.rule) return;
    confirmationError = "";
    confirmation = {
      kind: activeTab,
      operation: "add",
      title: "添加防火墙规则",
      zone: currentZone,
      rule: result.rule,
    };
  }

  function prepareRemove(rule: FirewallRule) {
    if (!canWrite || applying) return;
    confirmationError = "";
    actionError = "";
    confirmation = {
      kind: rule.kind,
      operation: "remove",
      title: "移除防火墙规则",
      zone: currentZone,
      rule: {
        kind: rule.kind,
        port: rule.port,
        protocol: rule.protocol,
        source: rule.source,
        action: rule.action,
        to_port: rule.to_port,
        to_address: rule.to_address,
      },
      layers: ruleLayers(rule),
    };
  }

  function ruleLayers(rule: FirewallRule): string {
    if (rule.runtime && rule.permanent) return "运行时与永久配置";
    if (rule.runtime) return "仅运行时";
    if (rule.permanent) return "仅永久配置";
    return "未确认状态";
  }

  function protocolLabel(rule: FirewallRuleSpec): string {
    return rule.protocol ? rule.protocol.toUpperCase() : "—";
  }

  function actionLabel(action?: FirewallAction): string {
    return action === "accept" ? "允许" : action === "drop" ? "丢弃" : action === "reject" ? "拒绝" : "—";
  }

  function ruleSummary(rule: FirewallRuleSpec): string {
    if (rule.kind === "ports") return `${rule.port || "—"} / ${protocolLabel(rule)}`;
    if (rule.kind === "sources") return `${rule.source || "—"} · ${actionLabel(rule.action)}`;
    const target = `${rule.to_address || "本机"}:${rule.to_port || "—"}`;
    return `${rule.port || "—"} / ${protocolLabel(rule)} → ${target}`;
  }

  async function applyConfirmation() {
    const current = confirmation;
    if (!current || applying || !canWrite) return;
    // 执行前复核确认时捕获的区域仍然对应当前状态，避免加载、错误或区域切换后误提交。
    if (current.zone !== currentZone || status?.zone !== currentZone || loadingStatus || statusError) {
      confirmationError = "区域状态已变化，请刷新核对后再提交。";
      writeBlocked = "区域状态已变化，请刷新核对后再提交。";
      return;
    }
    applyRequest?.abort();
    const request = new AbortController();
    applyRequest = request;
    applying = true;
    actionError = "";
    confirmationError = "";
    message = "";
    const change: FirewallChange = {
      zone: current.zone,
      operation: current.operation,
      rule: current.rule,
    };
    try {
      const result = await updateFirewallRule(pathNodeID, change, request.signal);
      if (request.signal.aborted) return;
      status = result;
      if (result.zone) selectedZone = result.zone;
      writeBlocked = "";
      confirmation = null;
      if (current.operation === "add") clearDraft(current.kind);
      message = current.operation === "add" ? "规则已添加，运行时与永久配置已按节点结果更新。" : "规则已移除，运行时与永久配置已按节点结果更新。";
    } catch (cause) {
      if (request.signal.aborted) return;
      confirmationError = displayError(cause);
      writeBlocked = "上次规则变更失败，请先刷新核对节点状态后再提交。";
    } finally {
      if (!request.signal.aborted) applying = false;
    }
  }

  async function refreshAfterFailure() {
    const previousZone = selectedZone;
    const operation = confirmation?.operation;
    confirmation = null;
    await loadStatus();
    if (selectedZone !== previousZone) {
      resetDrafts();
      message = "原区域已不存在，已恢复默认区域；输入已清空，请重新填写。";
    } else if (operation && !statusError && !writeBlocked) {
      message = "已刷新节点状态。输入仍保留，请核对规则后再决定是否提交。";
    }
  }

  function closeConfirmation() {
    if (applying) return;
    confirmation = null;
    confirmationError = "";
  }

  // 原生 dialog.showModal 让背景 inert，确认期间键盘也无法切换底部 tab。
  $effect(() => {
    if (confirmation && confirmDialog && !confirmDialog.open) {
      confirmDialog.showModal();
    }
  });

  onMount(initialize);
  onDestroy(() => {
    statusRequest?.abort();
    applyRequest?.abort();
  });
</script>

<svelte:window
  onkeydown={(event) => {
    if (event.key === "Escape") closeConfirmation();
  }}
/>

{#if node}
  <NodeShell
    nodeId={pathNodeID}
    active="firewall"
    nodeName={node.name || node.hostname}
    statusLabel={node.status}
    online={node.status === "online"}
    address={node.ip || "—"}
  >
    <div class="page">
      <div class="heading">
        <div>
          <p class="eyebrow">安全 / 防火墙设置</p>
          <h1>防火墙设置</h1>
          <p>管理当前节点的入站访问和端口转发，规则按区域生效。</p>
        </div>
      </div>

      <section class="status-panel">
        <div class="status-main">
          <span class="shield" aria-hidden="true">
            <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round">
              <path d="M12 3 4.5 6v5c0 4.8 3 7.9 7.5 10 4.5-2.1 7.5-5.2 7.5-10V6L12 3z" />
            </svg>
          </span>
          <div>
            <h2>firewalld</h2>
            <p>规则同时写入运行时和永久配置</p>
          </div>
          <span class="state-pill" data-state={status?.state ?? "unknown"}>{status ? stateLabel : "读取中"}</span>
        </div>
        <div class="status-controls">
          <label>
            区域
            <select value={currentZone} disabled={applying || loadingStatus || zoneOptions.length === 0} onchange={selectZone}>
              {#if zoneOptions.length === 0}
                <option value="">无可用区域</option>
              {:else}
                {#each zoneOptions as zone (zone)}
                  <option value={zone}>{zone === defaultZone ? `${zone}（默认）` : zone}</option>
                {/each}
              {/if}
            </select>
          </label>
          <button type="button" class="secondary" disabled={applying || loadingStatus} onclick={() => void refresh()}>
            {loadingStatus ? "刷新中…" : "刷新规则"}
          </button>
        </div>
      </section>

      <aside class="warning">
        <b>变更会立即影响入站流量</b>
        <span>请先保留管理连接所需规则。服务、接口绑定及其他高级规则仍由系统管理。</span>
      </aside>

      {#if nodeError}
        <p class="feedback error" role="alert">{nodeError}</p>
      {/if}
      {#if statusError}
        <p class="feedback error" role="alert">{statusError} 规则列表已隐藏，请刷新核对。</p>
      {/if}
      {#if writeBlocked}
        <p class="feedback error" role="alert">{writeBlocked}</p>
      {/if}
      {#if message}
        <p class="feedback success" role="status">{message}</p>
      {/if}
      {#if status?.state === "unavailable"}
        <p class="feedback unavailable" role="status">该节点当前无法提供防火墙状态：firewalld 不可用，或 Agent 版本过旧、不支持防火墙管理。请升级节点 Agent 或检查 firewalld 后再试。</p>
      {:else if status?.state === "stopped"}
        <p class="feedback stopped" role="status">firewalld 已安装但未运行，当前无法读取或修改规则。</p>
      {/if}

      <section class="rules-panel">
        <nav class="tabs" aria-label="防火墙规则类型">
          {#each tabs as tab (tab.key)}
            <button type="button" class="tab" class:active={activeTab === tab.key} aria-current={activeTab === tab.key ? "page" : undefined} onclick={() => switchTab(tab.key)}>
              {tab.label}
            </button>
          {/each}
        </nav>

        <div class="section-head">
          <div>
            <h2>{activeMeta.label}</h2>
            <p>{activeMeta.hint}</p>
          </div>
          <button type="button" class="primary" disabled={!canWrite || applying} onclick={() => { formOpen = true; actionError = ""; }}>
            ＋ 添加规则
          </button>
        </div>

        {#if loadingStatus}
          <p class="empty">正在读取防火墙规则…</p>
        {:else if statusError}
          <p class="empty">规则状态读取失败，已隐藏列表，请刷新核对。</p>
        {:else if status?.state === "stopped"}
          <p class="empty">firewalld 未运行，无法读取规则。</p>
        {:else if status?.state === "unavailable"}
          <p class="empty">节点当前无法提供防火墙规则。</p>
        {:else if !statusVisible}
          <p class="empty">正在等待节点返回当前区域的状态…</p>
        {:else if activeRules.length === 0}
          <p class="empty">当前区域暂无{activeMeta.label}。</p>
        {:else}
          <div class="table-wrap">
            <table>
              <thead>
                <tr>
                  <th>{activeTab === "ports" ? "端口" : activeTab === "sources" ? "来源 IP / CIDR" : "入口"}</th>
                  <th>{activeTab === "sources" ? "动作" : activeTab === "forwards" ? "目标" : "协议"}</th>
                  <th>状态</th>
                  <th>操作</th>
                </tr>
              </thead>
              <tbody>
                {#each activeRules as rule (JSON.stringify(rule))}
                  <tr>
                    <td class="strong">{activeTab === "forwards" ? `${rule.port || "—"} / ${protocolLabel(rule)}` : rule.kind === "sources" ? rule.source || "—" : rule.port || "—"}</td>
                    <td>{activeTab === "sources" ? actionLabel(rule.action) : activeTab === "forwards" ? `${rule.to_address || "本机"}:${rule.to_port || "—"}` : protocolLabel(rule)}</td>
                    <td><span class="layer-pill">{ruleLayers(rule)}</span></td>
                    <td><button type="button" class="danger-link" disabled={!canWrite || applying} onclick={() => prepareRemove(rule)}>删除</button></td>
                  </tr>
                {/each}
              </tbody>
            </table>
          </div>
          <p class="count">共 {activeRules.length} 条 · 运行时与永久配置分别核对</p>
        {/if}

        {#if formOpen}
          <form class="add-form" onsubmit={(event) => { event.preventDefault(); prepareAdd(); }}>
            <h3>添加{activeMeta.label}</h3>
            <p>提交前核对区域 {currentZone || "—"} 和规则内容；执行失败时保留原输入。</p>
            {#if activeTab === "ports"}
              <div class="fields">
                <label>端口或范围<input bind:value={portsDraft.port} placeholder="8000 或 8000-8010" inputmode="numeric" maxlength="11" /></label>
                <label>协议<select bind:value={portsDraft.protocol}><option value="tcp">TCP</option><option value="udp">UDP</option></select></label>
              </div>
            {:else if activeTab === "sources"}
              <div class="fields">
                <label>来源 IP / CIDR<input bind:value={sourcesDraft.source} placeholder="192.0.2.0/24" /></label>
                <label>动作<select bind:value={sourcesDraft.action}><option value="accept">允许</option><option value="drop">丢弃</option><option value="reject">拒绝</option></select></label>
              </div>
            {:else}
              <div class="fields">
                <label>入口端口<input bind:value={forwardsDraft.port} placeholder="8443" inputmode="numeric" maxlength="5" /></label>
                <label>协议<select bind:value={forwardsDraft.protocol}><option value="tcp">TCP</option><option value="udp">UDP</option></select></label>
                <label>目标端口<input bind:value={forwardsDraft.to_port} placeholder="443" inputmode="numeric" maxlength="5" /></label>
                <label>目标 IPv4（本机留空）<input bind:value={forwardsDraft.to_address} placeholder="192.0.2.30" /></label>
              </div>
            {/if}
            {#if actionError}<p class="feedback error" role="alert">{actionError}</p>{/if}
            <div class="form-actions">
              <button type="button" class="secondary" disabled={applying} onclick={() => { formOpen = false; actionError = ""; }}>取消</button>
              <button type="submit" class="primary" disabled={!canWrite || applying}>下一步：核对并添加</button>
            </div>
          </form>
        {/if}
      </section>
    </div>

    {#if confirmation}
      <dialog bind:this={confirmDialog} class="confirm-modal" aria-labelledby="firewall-confirm-title" oncancel={(event) => { event.preventDefault(); closeConfirmation(); }}>
        <header>
          <h2 id="firewall-confirm-title">{confirmation.title}</h2>
          <button type="button" class="close" aria-label="关闭确认弹窗" disabled={applying} onclick={closeConfirmation}>×</button>
        </header>
        <dl>
          <div><dt>节点</dt><dd>{node.name || node.hostname}</dd></div>
          <div><dt>区域</dt><dd>{confirmation.zone || "—"}</dd></div>
          <div><dt>操作</dt><dd>{confirmation.operation === "add" ? "添加" : "移除"}</dd></div>
          <div><dt>规则</dt><dd>{ruleSummary(confirmation.rule)}</dd></div>
          {#if confirmation.layers}<div><dt>当前层</dt><dd>{confirmation.layers}</dd></div>{/if}
        </dl>
        {#if confirmationError}
          <p class="feedback error" role="alert">{confirmationError} 页面不会自动重试，请刷新核对后再操作。</p>
        {/if}
        <footer>
          <button type="button" class="secondary" disabled={applying} onclick={closeConfirmation}>取消</button>
          {#if confirmationError}
            <button type="button" class="primary" disabled={applying} onclick={() => void refreshAfterFailure()}>刷新并核对</button>
          {:else}
            <button type="button" class="primary" disabled={applying || !canWrite} onclick={() => void applyConfirmation()}>{applying ? "执行中…" : "确认执行"}</button>
          {/if}
        </footer>
      </dialog>
    {/if}
  </NodeShell>
{:else if loadingNode}
  <div class="loading">正在加载节点…</div>
{:else}
  <div class="loading">{nodeError || "节点不存在"}</div>
{/if}

<style>
  .page { max-width: 1180px; margin: 0 auto; padding: 10px 0 44px; }
  .heading { margin-bottom: 18px; }
  .eyebrow { margin: 0 0 10px; color: #637872; font-size: 12px; font-weight: 700; letter-spacing: 1px; }
  .heading h1 { margin: 0; font-size: 30px; }
  .heading p:not(.eyebrow) { margin: 8px 0 0; color: #637872; }
  .status-panel, .rules-panel { background: #fff; border: 1px solid #e8efec; border-radius: 12px; box-shadow: 0 5px 16px #183a3608; }
  .status-panel { margin-bottom: 16px; padding: 18px 20px; display: flex; align-items: center; justify-content: space-between; gap: 18px; }
  .status-main { display: flex; align-items: center; gap: 13px; }
  .shield { width: 38px; height: 38px; display: grid; place-items: center; border-radius: 10px; background: #eaf7f2; color: #258769; }
  .shield svg { width: 23px; height: 23px; }
  .status-main h2 { margin: 0; font-size: 17px; }
  .status-main p { margin: 5px 0 0; color: #82928f; font-size: 12px; }
  .state-pill { padding: 5px 10px; border-radius: 13px; background: #e6f3ee; color: #176d56; font-size: 11px; font-weight: 700; }
  .state-pill[data-state="stopped"] { background: #fff3e5; color: #a56b2d; }
  .state-pill[data-state="unavailable"] { background: #fff0ef; color: #aa3b39; }
  .status-controls { display: flex; align-items: end; gap: 10px; }
  .status-controls label { display: grid; gap: 6px; color: #637872; font-size: 12px; font-weight: 600; }
  .status-controls select, .fields input, .fields select { height: 38px; border: 1px solid #dfe9e5; border-radius: 7px; background: #f8faf9; padding: 0 11px; color: #1c302e; font: inherit; }
  .status-controls select { min-width: 210px; }
  .warning { margin-bottom: 16px; padding: 13px 16px; border: 1px solid #ecddad; border-radius: 10px; background: #fffaee; color: #795924; }
  .warning b, .warning span { display: block; }
  .warning b { margin-bottom: 5px; font-size: 13px; }
  .warning span { font-size: 12px; }
  .feedback { margin: 0 0 14px; padding: 11px 14px; border-radius: 8px; font-size: 13px; }
  .error { background: #fff0ef; color: #a63f3f; }
  .success { background: #eaf7f2; color: #176d56; }
  .unavailable { background: #fff0ef; color: #aa3b39; }
  .stopped { background: #fff7e8; color: #8a642d; }
  .rules-panel { padding: 0 22px 22px; }
  .tabs { display: flex; gap: 8px; padding: 16px 0; border-bottom: 1px solid #ecf1ef; }
  .tab { padding: 9px 15px; border: 0; border-radius: 8px; background: #f5f8f6; color: #637872; font: inherit; font-size: 13px; font-weight: 700; cursor: pointer; }
  .tab.active { background: #e6f3ee; color: #176d56; }
  .section-head { display: flex; align-items: center; justify-content: space-between; gap: 16px; padding: 20px 0 16px; }
  .section-head h2 { margin: 0; font-size: 17px; }
  .section-head p { margin: 7px 0 0; color: #82928f; font-size: 12px; }
  .primary, .secondary { border: 0; border-radius: 8px; padding: 10px 15px; font: inherit; font-weight: 700; cursor: pointer; }
  .primary { background: #18745b; color: #f4fffc; }
  .secondary { background: #edf4f1; color: #176d56; }
  .primary:disabled, .secondary:disabled { opacity: .55; cursor: not-allowed; }
  .table-wrap { overflow: auto; }
  table { width: 100%; min-width: 760px; border-collapse: collapse; text-align: left; font-size: 13px; }
  th { padding: 12px; border-radius: 7px; background: #f5f8f6; color: #637872; font-weight: 700; }
  td { padding: 15px 12px; border-bottom: 1px solid #ecf1ef; }
  .strong { font-weight: 700; }
  .layer-pill { display: inline-block; padding: 5px 10px; border-radius: 13px; background: #e6f3ee; color: #176d56; font-size: 11px; font-weight: 700; }
  .danger-link { border: 0; background: none; color: #aa3b39; font: inherit; font-weight: 700; cursor: pointer; }
  .danger-link:disabled { color: #b9c4c1; cursor: not-allowed; }
  .count { margin: 12px 0 0; color: #82928f; font-size: 12px; }
  .empty { margin: 0; padding: 24px 0; color: #82928f; font-size: 13px; }
  .add-form { margin-top: 20px; padding: 18px; border-radius: 10px; background: #f5f8f6; }
  .add-form h3 { margin: 0; font-size: 15px; }
  .add-form > p { margin: 7px 0 16px; color: #82928f; font-size: 12px; }
  .fields { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 14px; }
  .fields label { display: grid; gap: 7px; color: #344945; font-size: 12px; font-weight: 700; }
  .form-actions { display: flex; justify-content: flex-end; gap: 10px; margin-top: 16px; }
  .confirm-modal::backdrop { background: #102a2687; }
  .confirm-modal { width: min(520px, calc(100% - 32px)); max-height: calc(100vh - 48px); overflow: auto; padding: 22px; border: 1px solid #e8efec; border-radius: 13px; background: #fff; box-shadow: 0 18px 44px #10282540; }
  .confirm-modal header { display: flex; align-items: center; justify-content: space-between; margin-bottom: 14px; }
  .confirm-modal h2 { margin: 0; font-size: 18px; }
  .close { border: 0; background: none; color: #82928f; font-size: 22px; cursor: pointer; }
  dl { display: grid; gap: 10px; margin: 0 0 16px; }
  dl div { display: grid; grid-template-columns: 84px 1fr; gap: 12px; padding: 9px 0; border-bottom: 1px solid #f0f3f1; }
  dt { color: #82928f; font-size: 12px; }
  dd { margin: 0; font-size: 13px; overflow-wrap: anywhere; }
  .confirm-modal footer { display: flex; justify-content: flex-end; gap: 10px; }
  .loading { min-height: 60vh; display: grid; place-items: center; color: #82928f; font-size: 13px; }

  /* 窄屏：状态面板纵向排列并允许区域下拉收缩，规则表单单列，避免文档横向溢出；规则表格仍保持内部滚动。 */
  @media (max-width: 720px) {
    .status-panel { flex-direction: column; align-items: stretch; gap: 14px; }
    .status-controls { flex-wrap: wrap; }
    .status-controls label { flex: 1 1 160px; min-width: 0; }
    .status-controls select { min-width: 0; width: 100%; }
    .tabs { flex-wrap: wrap; }
    .fields { grid-template-columns: minmax(0, 1fr); }
    .fields label, .fields input, .fields select { min-width: 0; }
  }

  :global(html[data-theme="dark"]) .status-panel,
  :global(html[data-theme="dark"]) .rules-panel,
  :global(html[data-theme="dark"]) .confirm-modal { background: #1a2522; border-color: #2c3a36; box-shadow: none; }
  :global(html[data-theme="dark"]) .tabs,
  :global(html[data-theme="dark"]) td,
  :global(html[data-theme="dark"]) dl div { border-color: #2c3a36; }
  :global(html[data-theme="dark"]) .tab,
  :global(html[data-theme="dark"]) th,
  :global(html[data-theme="dark"]) .add-form { background: #20302b; }
  :global(html[data-theme="dark"]) .tab.active,
  :global(html[data-theme="dark"]) .layer-pill,
  :global(html[data-theme="dark"]) .state-pill { background: #234b3e; color: #8ee2c4; }
  :global(html[data-theme="dark"]) .status-controls select,
  :global(html[data-theme="dark"]) .fields input,
  :global(html[data-theme="dark"]) .fields select { background: #14201d; border-color: #364640; color: #e1ece8; }
  :global(html[data-theme="dark"]) .secondary { background: #20302b; color: #8ee2c4; }
</style>
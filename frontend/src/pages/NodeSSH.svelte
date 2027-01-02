<script lang="ts">
  import { onDestroy, onMount } from "svelte";
  import { ApiError } from "../lib/api/client";
  import { getNode } from "../lib/api/nodes";
  import {
    getSSHAccounts,
    getSSHAccountKeys,
    getSSHLogSummary,
    getSSHLogs,
    getSSHSettings,
    getSSHStatus,
    importSSHKey,
    removeSSHKey,
    startSSHService,
  } from "../lib/api/ssh";
  import type { Node } from "../lib/types/node";
  import type { SSHAccount, SSHKey, SSHLog, SSHLogSummary, SSHSettings, SSHStatus } from "../lib/types/ssh";
  import NodeShell from "../lib/components/layout/NodeShell.svelte";

  let { nodeId }: { nodeId: string } = $props();
  const pathNodeID = $derived(decodeURIComponent(nodeId || "local"));

  const tabs = [
    { key: "settings", label: "基本设置" },
    { key: "accounts", label: "账号与公钥" },
    { key: "logs", label: "登录日志" },
  ] as const;
  type TabKey = (typeof tabs)[number]["key"];

  function initialTab(): TabKey {
    const tab = new URLSearchParams(window.location.search).get("tab");
    return tab === "accounts" || tab === "logs" ? tab : "settings";
  }

  let activeTab = $state<TabKey>(initialTab());
  let node = $state<Node | null>(null);
  let status = $state<SSHStatus | null>(null);
  let settings = $state<SSHSettings | null>(null);
  let summary = $state<SSHLogSummary | null>(null);
  let accounts = $state<SSHAccount[]>([]);
  let selectedAccount = $state("");
  let keys = $state<SSHKey[]>([]);
  let logs = $state<SSHLog[]>([]);
  let loadingNode = $state(true);
  let loading = $state(false);
  let starting = $state(false);
  let nodeError = $state("");
  let error = $state("");
  let message = $state("");
  let importText = $state("");
  let importError = $state("");
  let importBusy = $state(false);
  let removingIndex = $state(-1);
  let logRange = $state("24h");
  let logResult = $state("all");
  let logUser = $state("");
  let logSource = $state("");
  let logOffset = $state(0);
  let keysRequestSeq = 0;

  function displayError(cause: unknown): string {
    return cause instanceof ApiError && cause.message ? cause.message : "请求失败，请稍后重试。";
  }

  function stateLabel(state?: string): string {
    return state === "running"
      ? "运行中"
      : state === "stopped"
        ? "已停止"
        : state === "not_installed"
          ? "未安装"
          : state === "failed"
            ? "失败"
            : "不可用";
  }

  async function loadStatus() {
    loading = true;
    error = "";
    try {
      status = await getSSHStatus(pathNodeID);
    } catch (cause) {
      error = displayError(cause);
    } finally {
      loading = false;
    }
  }

  async function loadSettings() {
    loading = true;
    error = "";
    try {
      settings = await getSSHSettings(pathNodeID);
    } catch (cause) {
      error = displayError(cause);
    } finally {
      loading = false;
    }
  }

  async function loadSummary() {
    try {
      summary = await getSSHLogSummary(pathNodeID);
    } catch {
      summary = null;
    }
  }

  async function loadAccounts() {
    loading = true;
    error = "";
    try {
      accounts = await getSSHAccounts(pathNodeID);
      if (!accounts.some((account) => account.name === selectedAccount)) {
        selectedAccount = accounts[0]?.name ?? "";
      }
      await loadKeys();
    } catch (cause) {
      error = displayError(cause);
    } finally {
      loading = false;
    }
  }

  async function loadKeys() {
    if (!selectedAccount) {
      keys = [];
      return;
    }
    const seq = ++keysRequestSeq;
    keys = [];
    try {
      const fetched = await getSSHAccountKeys(pathNodeID, selectedAccount);
      if (seq !== keysRequestSeq) return; // 账号已切换，丢弃过期响应。
      keys = fetched;
    } catch (cause) {
      if (seq !== keysRequestSeq) return;
      error = displayError(cause);
    }
  }

  async function loadLogs() {
    loading = true;
    error = "";
    try {
      logs = await getSSHLogs(pathNodeID, {
        range: logRange,
        result: logResult,
        user: logUser || undefined,
        source: logSource || undefined,
        limit: 100,
        offset: logOffset,
      });
    } catch (cause) {
      error = displayError(cause);
    } finally {
      loading = false;
    }
  }

  function reloadLogs() {
    logOffset = 0;
    void loadLogs();
  }

  async function loadActive() {
    if (activeTab === "settings") {
      await Promise.all([loadStatus(), loadSettings(), loadSummary()]);
    } else if (activeTab === "accounts") {
      await loadAccounts();
    } else {
      await loadLogs();
    }
  }

  async function handleStart() {
    starting = true;
    error = "";
    message = "";
    try {
      status = await startSSHService(pathNodeID);
      message = "SSH 服务已启动";
    } catch (cause) {
      error = displayError(cause);
    } finally {
      starting = false;
    }
  }

  async function handleImport() {
    if (!selectedAccount || !importText.trim()) return;
    importBusy = true;
    importError = "";
    try {
      await importSSHKey(pathNodeID, selectedAccount, importText.trim());
      importText = "";
      await loadAccounts();
    } catch (cause) {
      importError = displayError(cause);
    } finally {
      importBusy = false;
    }
  }

  async function handleRemove(index: number) {
    if (!selectedAccount) return;
    removingIndex = index;
    try {
      await removeSSHKey(pathNodeID, selectedAccount, index);
      await loadAccounts();
    } catch (cause) {
      error = displayError(cause);
    } finally {
      removingIndex = -1;
    }
  }

  onMount(async () => {
    try {
      node = await getNode(pathNodeID);
    } catch {
      node = null;
    } finally {
      loadingNode = false;
    }
    await loadActive();
  });

  onDestroy(() => {});
</script>

<NodeShell
  nodeId={pathNodeID}
  active="ssh"
  nodeName={node?.name ?? "节点"}
  statusLabel={node?.status ?? "未知"}
  online={node?.status === "online"}
  address={node?.ip || "—"}
  trail={[{ label: "安全" }, { label: "SSH 管理" }]}
>
  <div class="page-head">
    <div>
      <h1>SSH 管理</h1>
      <p class="subtitle">只读展示 sshd 的服务状态与生效配置；服务启动与账号公钥可直接操作。</p>
    </div>
    <button class="btn secondary" type="button" onclick={loadActive} disabled={loading}>刷新</button>
  </div>

  <nav class="tabs" aria-label="SSH 管理">
    {#each tabs as tab (tab.key)}
      <button
        class="tab"
        class:active={activeTab === tab.key}
        type="button"
        aria-current={activeTab === tab.key ? "page" : undefined}
        onclick={() => {
          activeTab = tab.key;
          loadActive();
        }}
      >
        {tab.label}
      </button>
    {/each}
  </nav>

  {#if loadingNode}
    <div class="card empty">正在加载节点信息…</div>
  {:else if nodeError}
    <div class="card empty error">{nodeError}</div>
  {:else if error}
    <div class="card empty error">{error}</div>
  {:else if activeTab === "settings"}
    <div class="status-grid">
      <section class="card">
        <h2>服务状态</h2>
        <p class="big">
          <span class="badge" class:ok={status?.state === "running"}>{stateLabel(status?.state)}</span>
          {#if status?.can_start}
            <button class="btn primary" type="button" onclick={handleStart} disabled={starting}>
              {starting ? "正在启动…" : "启动服务"}
            </button>
          {/if}
        </p>
        <dl>
          <div><dt>开机自启</dt><dd>{status?.autostart === undefined ? "未知" : status.autostart ? "已开启" : "已关闭"}</dd></div>
          <div><dt>实际监听地址</dt><dd>{status?.listen_addresses?.length ? status.listen_addresses.join("、") : "无法探测"}</dd></div>
          <div><dt>观测时间</dt><dd>{status?.observed_at || "—"}</dd></div>
        </dl>
        {#if message}<p class="note ok">{message}</p>{/if}
      </section>
      <section class="card">
        <h2>当前生效配置（只读）</h2>
        <dl>
          <div><dt>监听端口</dt><dd>{settings?.ports?.join("、") || "—"}</dd></div>
          <div><dt>密码登录</dt><dd>{settings?.password_authentication === undefined ? "未知" : settings.password_authentication ? "开启" : "关闭"}</dd></div>
          <div><dt>公钥登录</dt><dd>{settings?.pubkey_authentication === undefined ? "未知" : settings.pubkey_authentication ? "开启" : "关闭"}</dd></div>
          <div><dt>Root 登录</dt><dd>{settings?.permit_root_login || "—"}</dd></div>
          <div><dt>评估上下文</dt><dd>{settings?.context || "—"}</dd></div>
          <div><dt>配置来源</dt><dd>{settings?.source || "—"}</dd></div>
        </dl>
        <p class="note">基本设置只读：如需修改端口或认证策略，请在节点上编辑 sshd 配置后重新核对。</p>
      </section>
      <section class="card">
        <h2>最近 24 小时登录</h2>
        {#if summary?.available}
          <p class="big">{summary.success} 次成功 · {summary.failed} 次失败</p>
          <p class="note">共 {summary.total} 次登录尝试。</p>
        {:else}
          <p class="big">无法统计</p>
          <p class="note">该节点的登录日志暂不可用。</p>
        {/if}
      </section>
    </div>
  {:else if activeTab === "accounts"}
    <div class="card">
      <h2>账号与公钥</h2>
      {#if accounts.length === 0}
        <p class="empty">{loading ? "正在读取账号…" : "暂无账号"}</p>
      {:else}
        <label class="field">
          <span>账号</span>
          <select bind:value={selectedAccount} onchange={loadKeys}>
            {#each accounts as account (account.name)}
              <option value={account.name}>
                {account.name}（UID {account.uid}）{account.key_count !== undefined ? ` · ${account.key_count} 把公钥` : ""}{account.locked ? " · 已锁定" : ""}{account.last_login ? ` · 上次登录 ${account.last_login}` : ""}
              </option>
            {/each}
          </select>
        </label>
        {#if selectedAccount}
          <p class="note">
            公钥文件：<code>{accounts.find((account) => account.name === selectedAccount)?.key_file || "—"}</code>
            {#if !accounts.find((account) => account.name === selectedAccount)?.key_file_editable}（多文件配置，暂不可编辑）{/if}
          </p>
          <div class="import-row">
            <input bind:value={importText} placeholder="粘贴一行公钥（ssh-ed25519 …）" />
            <button class="btn primary" type="button" onclick={handleImport} disabled={importBusy || !importText.trim()}>导入公钥</button>
          </div>
          {#if importError}<p class="note error">{importError}</p>{/if}
          {#if keys.length === 0}
            <p class="empty">该账号还没有公钥。</p>
          {:else}
            <ul class="key-list">
              {#each keys as key, i (key.fingerprint + "-" + i)}
                <li>
                  <div>
                    <code>{key.fingerprint}</code>
                    <span>{key.type}</span>
                    {#if key.comment}<span>{key.comment}</span>{/if}
                  </div>
                  <button class="btn danger" type="button" onclick={() => handleRemove(i)} disabled={removingIndex === i}>
                    {removingIndex === i ? "移除中…" : "移除"}
                  </button>
                </li>
              {/each}
            </ul>
          {/if}
        {/if}
      {/if}
    </div>
  {:else}
    <div class="card">
      <h2>登录日志</h2>
      <div class="filters">
        <label>
          <span>时间</span>
          <select bind:value={logRange} onchange={reloadLogs}>
            <option value="24h">最近 24 小时</option>
            <option value="7d">最近 7 天</option>
            <option value="30d">最近 30 天</option>
          </select>
        </label>
        <label>
          <span>结果</span>
          <select bind:value={logResult} onchange={reloadLogs}>
            <option value="all">全部</option>
            <option value="success">成功</option>
            <option value="failed">失败</option>
          </select>
        </label>
        <label>
          <span>账号</span>
          <input bind:value={logUser} placeholder="精确匹配" oninput={reloadLogs} />
        </label>
        <label>
          <span>来源 IP</span>
          <input bind:value={logSource} placeholder="包含匹配" oninput={reloadLogs} />
        </label>
      </div>
      {#if logs.length === 0}
        <p class="empty">{loading ? "正在读取日志…" : "没有匹配的登录记录"}</p>
      {:else}
        <table>
          <thead><tr><th>时间</th><th>结果</th><th>账号</th><th>来源</th><th>认证方式</th><th>说明</th></tr></thead>
          <tbody>
            {#each logs as log, i (log.time + "-" + i)}
              <tr>
                <td>{log.time}</td>
                <td><span class="badge" class:ok={log.result === "success"}>{log.result === "success" ? "成功" : "失败"}</span></td>
                <td>{log.user || "—"}</td>
                <td>{log.source || "—"}</td>
                <td>{log.auth_method}</td>
                <td>{log.reason}</td>
              </tr>
            {/each}
          </tbody>
        </table>
        <div class="pager">
          <button class="btn secondary" type="button" disabled={logOffset === 0 || loading} onclick={() => { logOffset = Math.max(0, logOffset - 100); void loadLogs(); }}>上一页</button>
          <span>第 {logOffset / 100 + 1} 页</span>
          <button class="btn secondary" type="button" disabled={logs.length < 100 || loading} onclick={() => { logOffset += 100; void loadLogs(); }}>下一页</button>
        </div>
      {/if}
    </div>
  {/if}
</NodeShell>

<style>
  .page-head { display: flex; align-items: flex-start; justify-content: space-between; gap: 16px; margin-bottom: 18px; }
  .subtitle { color: #54716a; margin-top: 6px; }
  .tabs { display: flex; gap: 8px; margin-bottom: 18px; }
  .tab { padding: 9px 16px; border: 1px solid #d7e5df; border-radius: 9px; background: #fff; cursor: pointer; }
  .tab.active { background: #24413d; color: #f1fffa; border-color: #24413d; }
  .status-grid { display: grid; grid-template-columns: repeat(auto-fit, minmax(260px, 1fr)); gap: 16px; }
  .card { background: #fff; border: 1px solid #dbe7e2; border-radius: 14px; padding: 18px; }
  .card h2 { margin: 0 0 12px; font-size: 16px; }
  .card dl { display: grid; gap: 10px; margin: 0; }
  .card dl div { display: flex; justify-content: space-between; gap: 16px; }
  .card dt { color: #54716a; }
  .card dd { margin: 0; font-weight: 600; text-align: right; overflow-wrap: anywhere; }
  .big { font-size: 20px; font-weight: 700; display: flex; align-items: center; gap: 12px; }
  .badge { padding: 4px 10px; border-radius: 999px; background: #f4f7f5; color: #54716a; font-size: 13px; }
  .badge.ok { background: #eaf7f2; color: #1f7a5f; }
  .btn { padding: 8px 14px; border-radius: 9px; border: 1px solid #cfe0d9; background: #fff; cursor: pointer; }
  .btn.primary { background: #24413d; color: #f1fffa; border-color: #24413d; }
  .btn.danger { border-color: #e3b8b8; color: #9c3d3d; }
  .btn.secondary { background: #f4f7f5; }
  .btn:disabled { opacity: 0.55; cursor: default; }
  .note { color: #54716a; margin-top: 10px; }
  .note.ok { color: #1f7a5f; }
  .note.error, .empty.error { color: #9c3d3d; }
  .empty { color: #54716a; text-align: center; padding: 28px 12px; }
  .field { display: grid; gap: 6px; margin-bottom: 12px; }
  .import-row { display: flex; gap: 10px; margin-bottom: 12px; }
  .import-row input { flex: 1; padding: 9px 12px; border: 1px solid #cfe0d9; border-radius: 9px; }
  .key-list { list-style: none; margin: 0; padding: 0; display: grid; gap: 10px; }
  .key-list li { display: flex; align-items: center; justify-content: space-between; gap: 12px; padding: 10px 12px; border: 1px solid #e3ede9; border-radius: 10px; }
  .key-list li div { display: flex; flex-wrap: wrap; gap: 8px; align-items: center; }
  .filters { display: flex; flex-wrap: wrap; gap: 12px; margin-bottom: 14px; }
  .filters label { display: grid; gap: 6px; }
  .filters input, .filters select, .field select { padding: 8px 10px; border: 1px solid #cfe0d9; border-radius: 9px; background: #fff; }
  .pager { display: flex; align-items: center; gap: 12px; margin-top: 14px; }
  table { width: 100%; border-collapse: collapse; }
  th, td { padding: 9px 10px; border-bottom: 1px solid #e3ede9; text-align: left; }
  th { color: #54716a; font-size: 13px; }
  code { overflow-wrap: anywhere; }
</style>

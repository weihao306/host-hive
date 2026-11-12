<script lang="ts">
  import { onMount, tick } from "svelte";
  import { Terminal } from "@xterm/xterm";
  import { FitAddon } from "@xterm/addon-fit";
  import "@xterm/xterm/css/xterm.css";
  import NodeShell from "../lib/components/layout/NodeShell.svelte";
  import { getNode } from "../lib/api/nodes";
  import { listTerminalSessions } from "../lib/api/tasks";
  import { apiFetch } from "../lib/api/client";
  import type { Node } from "../lib/types/node";
  import type { TerminalSession } from "../lib/types/task";

  let { nodeId }: { nodeId: string } = $props();
  const id = $derived(decodeURIComponent(nodeId));
  let node = $state<Node | null>(null);
  const isLocal = $derived(node?.connection_type === "local");
  let users = $state<{ id: string; name: string }[]>([]);
  let userID = $state("");
  let confirmed = $state(false);
  let status = $state("未连接");
  let error = $state("");
  let connected = $state(false);
  let busy = $state(false);
  let startedAt = $state<number | null>(null);
  let elapsed = $state("00:00");
  let container: HTMLDivElement;
  let terminalPanel: HTMLElement;
  let terminal: Terminal;
  let fit: FitAddon;
  let observer: ResizeObserver;
  let socket: WebSocket | null = null;
  let sessions = $state<{ id: number; socket: WebSocket; terminal: Terminal; fit: FitAddon; label: string }[]>([]);
  let sessionHistory = $state<TerminalSession[]>([]);
  let historySearch = $state("");
  let historyTimeRange = $state("all");
  let historyPage = $state(0);
  let historyPageInput = $state("1");
  const historyPageSize = 10;
  const filteredHistory = $derived.by(() => {
    const query = historySearch.trim().toLocaleLowerCase();
    const rangeMs = historyTimeRange === "24h" ? 24 * 60 * 60 * 1000
      : historyTimeRange === "7d" ? 7 * 24 * 60 * 60 * 1000
      : historyTimeRange === "30d" ? 30 * 24 * 60 * 60 * 1000
      : 0;
    const cutoff = rangeMs ? Date.now() - rangeMs : 0;
    return sessionHistory.filter((record) => {
      if (cutoff && new Date(record.started_at).getTime() < cutoff) return false;
      return !query || `${record.owner} ${record.user_id} ${record.status} ${record.termination_reason ?? ""}`
        .toLocaleLowerCase()
        .includes(query);
    });
  });
  const historyPageCount = $derived(Math.max(1, Math.ceil(filteredHistory.length / historyPageSize)));
  const visibleHistory = $derived(filteredHistory.slice(historyPage * historyPageSize, (historyPage + 1) * historyPageSize));
  let selectedSession = $state(0);
  let nextSessionID = 1;

  function activateSession(session: (typeof sessions)[number]) {
    selectedSession = session.id;
    terminal = session.terminal;
    fit = session.fit;
    socket = session.socket;
    if (observer && container) observer.observe(container);
    requestAnimationFrame(() => { session.fit.fit(); session.terminal.focus(); });
  }

  function send(message: object) {
    if (socket?.readyState === WebSocket.OPEN) socket.send(JSON.stringify(message));
  }
  async function refreshUsers(signal?: AbortSignal) {
    try {
      node = await getNode(id, signal);
      const result = await apiFetch<{ users: { id: string; name: string }[] }>(`/api/nodes/${encodeURIComponent(id)}/terminal/users`, { signal });
      users = result.users;
      userID = users[0]?.id ?? "";
      error = users.length ? "" : isLocal ? "本机没有可用的交互账号，请检查控制中心运行用户的 shell。" : "Agent 未提供可用用户，请确认 Agent 以 root 运行。";
    } catch (e) {
      if (!signal?.aborted) error = e instanceof Error ? e.message : "无法获取终端用户";
    }
  }
  async function refreshSessionHistory() {
    try {
      sessionHistory = await listTerminalSessions(id);
      historyPage = Math.min(historyPage, historyPageCount - 1);
    } catch (e) {
      error = e instanceof Error ? e.message : "无法读取终端会话记录";
    }
  }
  function goToHistoryPage() {
    const requested = Number.parseInt(historyPageInput, 10);
    if (!Number.isInteger(requested)) {
      historyPageInput = String(historyPage + 1);
      return;
    }
    historyPage = Math.max(0, Math.min(historyPageCount - 1, requested - 1));
    historyPageInput = String(historyPage + 1);
  }
  onMount(() => {
    const controller = new AbortController();
    observer = new ResizeObserver(() => { for (const session of sessions) if (session.id === selectedSession) session.fit.fit(); });
    observer.observe(container);
    const heartbeat = setInterval(() => { for (const session of sessions) if (session.socket.readyState === WebSocket.OPEN) session.socket.send(JSON.stringify({ type: "ping" })); }, 20_000);
    const clock = setInterval(() => {
      if (startedAt !== null) {
        const seconds = Math.floor((Date.now() - startedAt) / 1000);
        elapsed = `${String(Math.floor(seconds / 60)).padStart(2, "0")}:${String(seconds % 60).padStart(2, "0")}`;
      }
    }, 1000);
    void refreshUsers(controller.signal);
    void refreshSessionHistory();
    return () => { controller.abort(); clearInterval(heartbeat); clearInterval(clock); observer.disconnect(); for (const session of sessions) { session.socket.close(); session.terminal.dispose(); } };
  });
  function connect() {
    if (!confirmed || !userID || busy || sessions.length >= 10) return;
    error = ""; busy = true; status = "正在连接";
    const ws = new WebSocket(`${location.protocol === "https:" ? "wss:" : "ws:"}//${location.host}/api/nodes/${encodeURIComponent(id)}/terminal/ws`);
    const term = new Terminal({ cursorBlink: true, scrollback: 2000, fontSize: 13, fontFamily: '"SFMono-Regular", Consolas, "Liberation Mono", monospace', theme: { background: "#172624", foreground: "#c9d9d4", cursor: "#7be0bd", green: "#7be0bd" } });
    const addon = new FitAddon(); term.loadAddon(addon);
    const session = { id: nextSessionID++, socket: ws, terminal: term, fit: addon, label: `会话 ${sessions.length + 1}` };
    sessions = [...sessions, session]; activateSession(session);
    void tick().then(() => {
      const host = document.querySelector<HTMLElement>(`[data-session-id="${session.id}"]`);
      if (host) { term.open(host); addon.fit(); }
    });
    term.onData((value) => { if (ws.readyState === WebSocket.OPEN) ws.send(JSON.stringify({ type: "input", data: value })); });
    term.onResize(({ cols, rows }) => { if (ws.readyState === WebSocket.OPEN) ws.send(JSON.stringify({ type: "resize", columns: cols, rows })); });
    ws.onopen = () => { addon.fit(); ws.send(JSON.stringify({ type: "open", user_id: userID, columns: term.cols, rows: term.rows })); };
    ws.onmessage = (event) => {
      try {
        const m = JSON.parse(event.data);
        if (m.type === "opened") { connected = true; busy = false; startedAt = Date.now(); status = "已连接"; term.focus(); }
        else if (m.type === "output") term.write(Uint8Array.from(atob(m.data), (value) => value.charCodeAt(0)));
        else if (m.type === "error") error = m.reason;
        else if (m.type === "exit") { status = `会话已结束：${m.reason}`; ws.close(); }
      } catch { error = "终端消息格式无效"; ws.close(); }
    };
    ws.onerror = () => { error = isLocal ? "终端连接失败，请检查登录状态、HTTPS 配置和本机运行用户权限。" : "终端连接失败，请检查登录状态、HTTPS 配置和 Agent 连接。"; };
    ws.onclose = () => {
      sessions = sessions.filter((item) => item.id !== session.id);
      session.terminal.dispose();
      if (socket === ws) {
        socket = null;
        const next = sessions.find((item) => item.id === selectedSession) ?? sessions.at(-1);
        if (next) {
          activateSession(next);
          connected = next.socket.readyState === WebSocket.OPEN;
          busy = false;
          status = connected ? "已连接" : "正在连接";
        } else {
          connected = false;
          busy = false;
          confirmed = false;
          startedAt = null;
          status = "连接已断开";
        }
      }
    };
  }
  function disconnect() { for (const session of sessions) { if (session.socket.readyState === WebSocket.OPEN) session.socket.send(JSON.stringify({ type: "close" })); session.socket.close(); } sessions = []; startedAt = null; }
  async function toggleFullscreen() {
    if (document.fullscreenElement) await document.exitFullscreen();
    else await terminalPanel.requestFullscreen();
    requestAnimationFrame(() => { if (fit) fit.fit(); });
  }
</script>

<NodeShell nodeId={id} active="terminal" nodeName={node?.name ?? "节点"} statusLabel={node?.status ?? "未知"} online={node?.status === "online"} address={node?.ip ?? "—"}>
  <section class="terminal-page">
    <div class="page-heading">
      <div><p class="eyebrow">NODE PANEL <span>/</span> {isLocal ? "LOCAL TERMINAL" : "AGENT TERMINAL"}</p><h1>终端</h1><p class="subtitle">通过安全 WebSocket 连接{isLocal ? "控制节点本机" : " Agent 节点"}并执行交互式命令</p></div>
    </div>
    <section class="session-bar" aria-label="终端会话控制">
      <div class="session-info"><i class:offline={!connected && !busy}></i><div><strong>{isLocal ? "本机" : "Agent"}终端会话 · {node?.name ?? "节点"}</strong><small>{status}　·　{#if connected}{users.find((user) => user.id === userID)?.name ?? userID}　·　已连接 {elapsed}{:else}未建立连接{/if}</small></div></div>
      <div class="controls">
        <label class="user-select"><span>运行用户</span><select bind:value={userID} disabled={busy || connected || users.length === 0}>{#each users as user}<option value={user.id}>{user.name}</option>{/each}</select></label>
        <button class="secondary" onclick={toggleFullscreen} title="切换全屏">⛶ <span>全屏</span></button>
        <button class="disconnect" onclick={disconnect} disabled={!connected && !busy}>× <span>断开连接</span></button>
        <span class="tooltip-anchor" data-tooltip={sessions.length >= 10 ? "已达到 10 个会话上限" : busy ? "正在建立终端连接" : !userID ? "暂无可用运行用户，无法连接" : !confirmed ? "请先勾选下方确认框，确认后才能连接终端" : undefined}>
          <button class="connect" onclick={connect} disabled={!confirmed || !userID || busy || sessions.length >= 10}>{busy ? "连接中…" : "新建会话"}</button>
        </span>
      </div>
    </section>
    {#if error}<p role="alert" class="error-message">{error}</p>{/if}
    <div class="session-tabs" role="tablist" aria-label="终端会话">
      {#each sessions as session (session.id)}
        <button role="tab" aria-selected={selectedSession === session.id} class:active={selectedSession === session.id} onclick={() => activateSession(session)}>{session.label}</button>
        <button class="close-session" aria-label={`关闭${session.label}`} onclick={() => { session.socket.send(JSON.stringify({ type: "close" })); session.socket.close(); }}>×</button>
      {/each}
      <small>{sessions.length}/10</small>
    </div>
    <section class="terminal-frame" bind:this={terminalPanel} aria-label="终端">
      <div class="terminal-toolbar"><span class="prompt-mark">›_</span><span class="traffic"><i></i><i></i><i></i></span><span class="terminal-label">{isLocal ? "LOCAL" : "AGENT"} · PTY · UTF-8</span><span class="live-state"><i class:offline={!connected}></i>{connected ? "实时连接" : "未连接"}</span></div>
      <div class="terminal" bind:this={container}>{#each sessions as session (session.id)}<div class="terminal-host" class:visible={selectedSession === session.id} data-session-id={session.id}></div>{/each}</div>
      {#if !sessions.length}<div class="terminal-overlay"><p>终端尚未连接</p><span>确认运行用户及操作权限后连接{isLocal ? "本机" : " Agent"}</span></div>{/if}
    </section>
    <div class="command-row">
      <span class="command-symbol">$</span>
      <label class="confirm" title="勾选后才能连接终端；root 用户拥有节点完整系统权限"><input type="checkbox" bind:checked={confirmed} disabled={busy || connected} /><span>我已了解并确认以 <b>{users.find((user) => user.id === userID)?.name ?? "所选用户"}</b> 权限执行命令</span></label>
      <button class="send" onclick={() => terminal.focus()} disabled={!connected} title="聚焦终端">聚焦终端 <kbd>↵</kbd></button>
    </div>
    <section class="security-row">
      <div><h2>会话安全</h2><p>{isLocal ? "本机终端权限受控制中心运行账号限制；" : "Agent 仅声明固定用户；"}终端内容不保存，也不构成命令审计。root 用户拥有节点完整系统权限。</p><button class="refresh-users" onclick={() => refreshUsers()} disabled={connected || busy}>↻ 刷新可用用户</button></div>
       <aside><b>连接与保留限制</b><span>每节点最多 10 个活动会话 · 最长 30 分钟 · 空闲 10 分钟自动结束</span><span>断开连接或刷新页面后，终端内容将清除</span></aside>
    </section>
    <section class="history-section" aria-labelledby="session-history-title">
      <div class="history-heading">
        <div class="history-title"><span class="history-mark" aria-hidden="true">↳</span><div><h2 id="session-history-title">会话记录</h2><p>仅保留连接元数据，不保存终端内容</p></div></div>
        <button class="history-refresh" onclick={() => refreshSessionHistory()} title="刷新会话记录" aria-label="刷新会话记录">↻</button>
      </div>
      <div class="history-filters">
        <label class="history-search-wrap"><span aria-hidden="true">⌕</span><input class="history-search" type="search" placeholder="搜索管理员、账号、状态或原因" aria-label="搜索终端会话记录" bind:value={historySearch} oninput={() => { historyPage = 0; historyPageInput = "1"; }} /></label>
        <label class="history-time-filter"><span>时间</span><select bind:value={historyTimeRange} onchange={() => { historyPage = 0; historyPageInput = "1"; }} aria-label="按时间筛选会话记录"><option value="all">全部时间</option><option value="24h">最近 24 小时</option><option value="7d">最近 7 天</option><option value="30d">最近 30 天</option></select></label>
        <span class="history-result-count">{filteredHistory.length} 条</span>
      </div>
      <div class="history-table-wrap">
        <table class="history-table">
          <thead><tr><th>管理员</th><th>节点账号</th><th>开始时间</th><th>结束时间</th><th>状态</th><th>结束原因</th></tr></thead>
          <tbody>
            {#if filteredHistory.length === 0}
              <tr><td colspan="6" class="history-empty">{sessionHistory.length ? "没有符合条件的会话记录" : "暂无终端会话记录"}</td></tr>
            {:else}
              {#each visibleHistory as record (record.id)}
                <tr>
                  <td><span class="history-user">{record.owner}</span></td><td><code>{record.user_id}</code></td>
                  <td>{new Date(record.started_at).toLocaleString("zh-CN", { hour12: false })}</td>
                  <td>{record.finished_at ? new Date(record.finished_at).toLocaleString("zh-CN", { hour12: false }) : "—"}</td>
                  <td><span class="history-status" class:running={record.status === "running"}><i></i>{record.status === "running" ? "进行中" : "已结束"}</span></td>
                  <td class="history-reason">{record.termination_reason || "—"}</td>
                </tr>
              {/each}
            {/if}
          </tbody>
        </table>
      </div>
      {#if filteredHistory.length > historyPageSize}
        <nav class="history-pagination" aria-label="终端会话记录分页">
          <span>第 {historyPage + 1}/{historyPageCount} 页 · 共 {filteredHistory.length} 条</span>
          <button onclick={() => historyPage--} disabled={historyPage === 0} aria-label="上一页">‹</button>
          <form class="history-page-jump" onsubmit={(event) => { event.preventDefault(); goToHistoryPage(); }}>
            <label for="history-page-number">跳至</label>
            <input id="history-page-number" type="number" min="1" max={historyPageCount} bind:value={historyPageInput} aria-label="跳转到页码" />
            <button type="submit">跳转</button>
          </form>
          <button onclick={() => historyPage++} disabled={historyPage >= historyPageCount - 1} aria-label="下一页">›</button>
        </nav>
      {/if}
    </section>
    <footer class="page-footer"><span>Host Hive · 节点控制台 · 终端</span><span class="footer-note">终端仅对已认证管理员开放</span></footer>
  </section>
</NodeShell>

<style>
  .terminal-page { max-width: 1200px; margin: 0 auto; }
  .page-heading { margin-bottom: 22px; }
  .page-heading h1 { margin: 0; font-size: 25px; }
  .page-heading .subtitle { margin-top: 7px; }
  .session-bar { min-height: 76px; padding: 14px 18px; display: flex; align-items: center; justify-content: space-between; gap: 18px; background: var(--panel, #fff); border: 1px solid var(--line); border-radius: 12px; box-shadow: 0 4px 16px #183a3608; }
  .session-tabs { min-height: 40px; margin-top: 14px; display: flex; align-items: stretch; gap: 4px; border-bottom: 1px solid var(--line); }
  .session-tabs button { display: flex; align-items: center; gap: 12px; padding: 0 13px; border: 0; border-bottom: 2px solid transparent; background: transparent; color: var(--muted); font: inherit; font-size: 11px; cursor: pointer; }
  .session-tabs button.active { border-bottom-color: #279879; color: var(--text); }
  .session-tabs .close-session { margin-left: -8px; padding: 0 5px; border: 0; background: transparent; color: #9a7771; font-size: 15px; cursor: pointer; }
  .session-tabs small { margin: auto 0 auto auto; color: var(--muted); font-size: 10px; }
  .session-info { min-width: 180px; display: flex; align-items: center; gap: 13px; }
  .session-info > i, .live-state i { width: 8px; height: 8px; flex: none; border-radius: 50%; background: #27b98f; }
  .session-info > i.offline, .live-state i.offline { background: #9aa8a4; }
  .session-info strong, .session-info small { display: block; }
  .session-info strong { font-size: 13px; }
  .session-info small { margin-top: 6px; color: var(--muted); font-size: 11px; }
  .controls { display: flex; align-items: center; justify-content: flex-end; gap: 8px; flex-wrap: wrap; }
  .user-select { display: flex; align-items: center; gap: 8px; color: var(--muted); font-size: 11px; }
  select, .controls button { height: 36px; padding: 0 12px; border: 1px solid #e1ebe7; border-radius: 8px; background: #f8faf9; color: #526662; font: inherit; font-size: 11px; }
  .controls button { cursor: pointer; }
  .tooltip-anchor { position: relative; display: inline-flex; }
  .tooltip-anchor[data-tooltip]::after { content: attr(data-tooltip); position: absolute; z-index: 4; right: 0; top: calc(100% + 8px); width: max-content; max-width: 260px; padding: 7px 9px; border: 1px solid #36504b; border-radius: 6px; background: #1c3531; color: #e9f4f1; box-shadow: 0 5px 14px #183a3626; font-size: 10px; line-height: 1.4; opacity: 0; pointer-events: none; transform: translateY(-3px); transition: opacity .15s ease, transform .15s ease; }
  .tooltip-anchor[data-tooltip]:hover::after, .tooltip-anchor[data-tooltip]:focus-within::after { opacity: 1; transform: translateY(0); }
  .controls .connect { background: #173e37; border-color: #173e37; color: #f4fffc; font-weight: 600; }
  .controls .disconnect { background: white; border-color: #eadada; color: #a85b55; }
  .controls button:disabled, .send:disabled { opacity: .45; cursor: not-allowed; }
  .error-message { margin: 12px 0 0; padding: 10px 13px; border: 1px solid #f0d2cc; border-radius: 8px; background: #fff1ef; color: #a54c3c; font-size: 12px; }
  .terminal-frame { position: relative; margin-top: 20px; height: clamp(360px, 52vh, 520px); overflow: hidden; border: 1px solid #253a36; border-radius: 12px; background: #172624; box-shadow: 0 5px 20px #183a360e; }
  .terminal-toolbar { height: 44px; display: flex; align-items: center; gap: 13px; padding: 0 17px; background: #203733; color: #b9ccc6; }
  .prompt-mark { color: #6de1be; font-family: monospace; font-size: 15px; }
  .traffic { display: flex; gap: 7px; }
  .traffic i { width: 9px; height: 9px; border-radius: 50%; background: #d59444; }
  .traffic i:nth-child(2) { background: #6b7cc4; }
  .traffic i:nth-child(3) { background: #6b9d82; }
  .terminal-label { font-size: 10px; }
  .live-state { margin-left: auto; display: flex; align-items: center; gap: 7px; color: #93aca3; font-size: 10px; }
  .live-state i { width: 6px; height: 6px; }
  .terminal { height: calc(100% - 44px); padding: 18px; overflow: hidden; background: #172624; }
  .terminal-host { display: none; height: 100%; }
  .terminal-host.visible { display: block; }
  .terminal :global(.xterm) { height: 100%; }
  .terminal-overlay { position: absolute; inset: 44px 0 0; display: grid; align-content: center; justify-items: center; gap: 5px; background: #172624e8; pointer-events: none; }
  .terminal-overlay p { margin: 0; color: #d4e4de; font-size: 14px; font-weight: 600; }
  .terminal-overlay span { color: #91aaa1; font-size: 11px; }
  .command-row { min-height: 54px; margin-top: 14px; padding: 8px 12px 8px 18px; display: flex; align-items: center; gap: 12px; border: 1px solid #dde9e4; border-radius: 9px; background: var(--panel, #fff); }
  .command-symbol { color: #3f6e63; font: 13px monospace; }
  .confirm { min-width: 0; display: flex; align-items: center; gap: 8px; color: #71817d; font-size: 11px; }
  .confirm input { accent-color: #239d7b; }
  .confirm b { color: #9d5e3c; }
  .send { margin-left: auto; flex: none; padding: 7px 10px; border: 0; border-radius: 7px; background: #eaf7f1; color: #228365; font: inherit; font-size: 10px; font-weight: 600; cursor: pointer; }
  .send kbd { margin-left: 7px; font: inherit; }
  .security-row { margin-top: 28px; display: flex; align-items: center; justify-content: space-between; gap: 20px; }
  .security-row h2 { margin: 0 0 7px; font-size: 15px; }
  .security-row p { margin: 0; color: var(--muted); font-size: 11px; line-height: 1.6; }
  .refresh-users { margin-top: 7px; padding: 0; border: 0; background: none; color: #27856c; font: inherit; font-size: 10px; cursor: pointer; }
  .refresh-users:disabled { opacity: .5; }
  .security-row aside { min-width: 260px; padding: 12px 15px; display: grid; gap: 6px; border: 1px solid #f1e2c7; border-radius: 9px; background: #fff8ec; color: #8e692f; font-size: 10px; }
  .security-row aside span { color: #a9782e; }
  .history-section { margin-top: 24px; padding: 17px 18px 12px; border: 1px solid var(--line); border-radius: 8px; background: var(--panel, #fff); }
  .history-heading { margin-bottom: 15px; display: flex; align-items: center; justify-content: space-between; gap: 16px; }
  .history-title { display: flex; align-items: center; gap: 11px; }
  .history-mark { width: 30px; height: 30px; display: grid; place-items: center; border: 1px solid #d8ebe4; border-radius: 7px; background: #eff8f4; color: #27856c; font: 18px monospace; }
  .history-heading h2 { margin: 0; font-size: 14px; }
  .history-heading p { margin: 4px 0 0; color: var(--muted); font-size: 10px; }
  .history-refresh { width: 30px; height: 30px; display: grid; place-items: center; border: 1px solid var(--line); border-radius: 6px; background: transparent; color: var(--muted); font-size: 16px; cursor: pointer; }
  .history-refresh:hover { border-color: #b9d8cc; color: #27856c; }
  .history-filters { min-height: 34px; margin-bottom: 8px; display: flex; align-items: center; gap: 9px; flex-wrap: wrap; }
  .history-search-wrap { width: min(100%, 340px); height: 34px; padding: 0 9px; display: flex; align-items: center; gap: 7px; border: 1px solid var(--line); border-radius: 6px; background: var(--surface, #f7f9f8); color: var(--muted); }
  .history-search-wrap:focus-within { border-color: #65ac91; box-shadow: 0 0 0 2px #3a9b761a; }
  .history-search-wrap > span { font-size: 16px; line-height: 1; }
  .history-search { width: 100%; min-width: 0; padding: 0; border: 0; outline: 0; background: transparent; color: var(--text); font: inherit; font-size: 11px; }
  .history-search::placeholder { color: var(--muted); }
  .history-time-filter { height: 34px; padding: 0 8px; display: flex; align-items: center; gap: 7px; border: 1px solid var(--line); border-radius: 6px; color: var(--muted); font-size: 10px; }
  .history-time-filter select { height: 30px; padding: 0 17px 0 0; border: 0; outline: 0; background: transparent; color: var(--text); font: inherit; font-size: 10px; }
  .history-result-count { margin-left: auto; color: var(--muted); font-size: 10px; }
  .history-table-wrap { overflow-x: auto; }
  .history-table { width: 100%; border-collapse: collapse; text-align: left; font-size: 10px; }
  .history-table th, .history-table td { height: 38px; padding: 8px 10px; border-bottom: 1px solid var(--line); white-space: nowrap; }
  .history-table th { height: 32px; color: var(--muted); font-size: 9px; font-weight: 600; }
  .history-table tbody tr:last-child td { border-bottom: 0; }
  .history-user { color: var(--text); font-weight: 600; }
  .history-table code { padding: 3px 6px; border-radius: 4px; background: var(--surface, #f2f6f4); color: #32735f; font: 10px monospace; }
  .history-status { display: inline-flex; align-items: center; gap: 6px; color: var(--muted); }
  .history-status i { width: 6px; height: 6px; border-radius: 50%; background: #98a6a1; }
  .history-status.running { color: #258061; }
  .history-status.running i { background: #2bac7c; }
  .history-reason { color: var(--muted); }
  .history-empty { height: 72px !important; color: var(--muted); text-align: center; }
  .history-pagination { margin-top: 8px; padding-top: 9px; display: flex; align-items: center; justify-content: flex-end; gap: 6px; border-top: 1px solid var(--line); color: var(--muted); font-size: 10px; }
  .history-pagination span { margin-right: 6px; }
  .history-pagination button { width: 28px; height: 28px; border: 1px solid var(--line); border-radius: 5px; background: transparent; color: var(--text); font-size: 17px; cursor: pointer; }
  .history-pagination button:disabled { opacity: .4; cursor: not-allowed; }
  .history-page-jump { display: flex; align-items: center; gap: 5px; }
  .history-page-jump input { width: 48px; height: 28px; padding: 0 5px; border: 1px solid var(--line); border-radius: 5px; background: var(--surface, #f7f9f8); color: var(--text); font: inherit; text-align: center; }
  .history-page-jump button { width: auto; padding: 0 8px; font-size: 11px; }
  .page-footer { margin-top: 30px; display: flex; justify-content: space-between; color: #9baaa6; font-size: 10px; }
  .terminal-frame:fullscreen { width: 100vw; height: 100vh; border-radius: 0; }
  :global(html[data-theme="dark"]) .session-bar, :global(html[data-theme="dark"]) .command-row { background: #1a2522; }
  :global(html[data-theme="dark"]) select, :global(html[data-theme="dark"]) .controls .disconnect, :global(html[data-theme="dark"]) .controls .secondary { background: #202d29; border-color: #364640; color: #d1ded9; }
  :global(html[data-theme="dark"]) .history-mark { background: #20342e; border-color: #355248; color: #80c6a7; }
  :global(html[data-theme="dark"]) .history-search-wrap, :global(html[data-theme="dark"]) .history-page-jump input, :global(html[data-theme="dark"]) .history-table code { background: #202d29; }
  :global(html[data-theme="dark"]) .history-time-filter select { background: transparent; color: #d1ded9; }
  :global(html[data-theme="dark"]) .history-time-filter option { background: #202d29; color: #d1ded9; }
  :global(html[data-theme="dark"]) .history-refresh:hover { border-color: #456b5b; color: #80c6a7; }
  :global(html[data-theme="dark"]) .security-row aside { background: #302a1e; border-color: #50432b; }
  @media (max-width: 900px) { .session-bar { align-items: flex-start; flex-direction: column; } .controls { width: 100%; justify-content: flex-start; } }
  @media (max-width: 620px) { .terminal-page { min-width: 0; } .controls { display: grid; grid-template-columns: 1fr 1fr; } .user-select { grid-column: 1 / -1; } .user-select select { flex: 1; } .terminal-frame { height: 52vh; min-height: 300px; } .security-row { align-items: stretch; flex-direction: column; } .security-row aside { min-width: 0; } .command-row { align-items: flex-start; flex-wrap: wrap; } .confirm { flex: 1; line-height: 1.5; } .send { margin-left: auto; } .history-section { padding: 14px 11px 10px; } .history-filters { align-items: stretch; } .history-search-wrap { width: 100%; } .history-result-count { margin-left: 0; align-self: center; } .history-pagination { flex-wrap: wrap; } .history-pagination > span { flex: 1 0 100%; text-align: right; } .history-page-jump label { display: none; } .page-footer { gap: 12px; } }
</style>

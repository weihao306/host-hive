<script lang="ts">
  import { onMount } from "svelte";
  import { Terminal } from "@xterm/xterm";
  import { FitAddon } from "@xterm/addon-fit";
  import "@xterm/xterm/css/xterm.css";
  import NodeShell from "../lib/components/layout/NodeShell.svelte";
  import { getNode } from "../lib/api/nodes";
  import { apiFetch } from "../lib/api/client";
  import type { Node } from "../lib/types/node";

  let { nodeId }: { nodeId: string } = $props();
  const id = $derived(decodeURIComponent(nodeId));
  let node = $state<Node | null>(null);
  let users = $state<{ id: string; name: string }[]>([]);
  let userID = $state("");
  let confirmed = $state(false);
  let status = $state("未连接");
  let error = $state("");
  let connected = $state(false);
  let busy = $state(false);
  let container: HTMLDivElement;
  let terminal: Terminal;
  let fit: FitAddon;
  let socket: WebSocket | null = null;

  function send(message: object) {
    if (socket?.readyState === WebSocket.OPEN) socket.send(JSON.stringify(message));
  }
  async function refreshUsers(signal?: AbortSignal) {
    try {
      node = await getNode(id, signal);
      if (node.connection_type !== "agent") throw new Error("当前仅支持 Agent 节点终端，本机终端尚未开放。");
      const result = await apiFetch<{ users: { id: string; name: string }[] }>(`/api/nodes/${encodeURIComponent(id)}/terminal/users`, { signal });
      users = result.users; userID = users[0]?.id ?? "";
      error = users.length ? "" : "Agent 未提供可用用户，请确认 Agent 以 root 运行。";
    } catch (e) { if (!signal?.aborted) error = e instanceof Error ? e.message : "无法获取终端用户"; }
  }
  onMount(() => {
    const controller = new AbortController();
    terminal = new Terminal({ cursorBlink: true, scrollback: 2000, fontSize: 14, theme: { background: "#111827" } });
    fit = new FitAddon(); terminal.loadAddon(fit); terminal.open(container); fit.fit();
    const data = terminal.onData((value) => { if (connected) send({ type: "input", data: value }); });
    const resize = terminal.onResize(({ cols, rows }) => { if (connected) send({ type: "resize", columns: cols, rows }); });
    const observer = new ResizeObserver(() => fit.fit()); observer.observe(container);
    const heartbeat = setInterval(() => send({ type: "ping" }), 20_000);
    void refreshUsers(controller.signal);
    return () => { controller.abort(); clearInterval(heartbeat); observer.disconnect(); data.dispose(); resize.dispose(); socket?.close(); terminal.dispose(); };
  });
  function connect() {
    if (!confirmed || !userID || busy || connected) return;
    error = ""; busy = true; status = "正在连接";
    terminal.reset();
    const ws = new WebSocket(`${location.protocol === "https:" ? "wss:" : "ws:"}//${location.host}/api/nodes/${encodeURIComponent(id)}/terminal/ws`);
    socket = ws;
    ws.onopen = () => { fit.fit(); send({ type: "open", user_id: userID, columns: terminal.cols, rows: terminal.rows }); };
    ws.onmessage = (event) => {
      try {
        const m = JSON.parse(event.data);
        if (m.type === "opened") { connected = true; busy = false; status = "已连接"; terminal.focus(); }
        else if (m.type === "output") terminal.write(Uint8Array.from(atob(m.data), (value) => value.charCodeAt(0)));
        else if (m.type === "error") error = m.reason;
        else if (m.type === "exit") { status = `会话已结束：${m.reason}`; ws.close(); }
      } catch { error = "终端消息格式无效"; ws.close(); }
    };
    ws.onerror = () => { error = "终端连接失败，请检查登录状态、HTTPS 配置和 Agent 连接。"; };
    ws.onclose = () => { connected = false; busy = false; confirmed = false; if (socket === ws) socket = null; if (status === "已连接" || status === "正在连接") status = "连接已断开"; };
  }
  function disconnect() { send({ type: "close" }); socket?.close(); }
</script>

<NodeShell nodeId={id} active="terminal" nodeName={node?.name ?? "节点"} statusLabel={node?.status ?? "未知"} online={node?.status === "online"} address={node?.ip ?? "—"}>
  <section class="terminal-page">
    <header><div><p>AGENT TERMINAL</p><h1>终端</h1></div><span role="status">{status}</span></header>
    <p class="warning">root 会话具有完整系统权限，可修改或删除节点上的所有数据。终端输入输出不持久化，仅记录会话元数据；这不是命令审计。</p>
    <div class="controls">
      <label>用户 <select bind:value={userID} disabled={busy || connected}>{#each users as user}<option value={user.id}>{user.name}</option>{/each}</select></label>
      <label><input type="checkbox" bind:checked={confirmed} disabled={busy || connected} />我确认以 root 权限操作此节点</label>
      <button onclick={connect} disabled={!confirmed || !userID || busy || connected}>连接</button>
      <button onclick={disconnect} disabled={!connected && !busy}>断开</button>
      <button onclick={() => refreshUsers()} disabled={connected || busy}>刷新用户</button>
    </div>
    {#if error}<p role="alert" class="warning">{error}</p>{/if}
    <div class="terminal" bind:this={container}></div>
    <p class="notice">每节点 1 个会话，每管理员 2 个会话；最长 30 分钟，10 分钟无输入自动结束。支持键盘输入、Ctrl+C、粘贴及窗口尺寸同步。</p>
  </section>
</NodeShell>

<style>
  .terminal-page { max-width: 1200px; margin: 0 auto; }
  header, .controls { display: flex; align-items: center; gap: 12px; flex-wrap: wrap; }
  header { justify-content: space-between; } h1 { margin: 0; }
  header p, .notice { color: var(--muted); font-size: 12px; }
  .warning { padding: 12px; border: 1px solid #b7791f; color: var(--text); }
  label { display: flex; align-items: center; gap: 6px; font-size: 13px; }
  button, select { padding: 8px 12px; background: var(--panel); color: var(--text); border: 1px solid var(--line); }
  button:disabled { opacity: .45; }
  .terminal { height: min(65vh, 700px); min-height: 320px; padding: 12px; background: #111827; margin-top: 16px; overflow: hidden; }
</style>

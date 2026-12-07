<script lang="ts">
  import { onDestroy, onMount } from "svelte";
  import {
    createAlertEmail,
    deleteAlertEmail,
    listAlertEmailTests,
    listAlertEmails,
    testAlertEmail,
    updateAlertEmail,
  } from "../lib/api/alertEmail";
  import { getAlertNotification, listAlertNotifications } from "../lib/api/alertNotification";
  import { ApiError } from "../lib/api/client";
  import { getNode } from "../lib/api/nodes";
  import type { AlertEmail, AlertEmailInput, AlertEmailTestLog } from "../lib/types/alertEmail";
  import type { AlertNotification, AlertNotificationOption } from "../lib/types/alertNotification";
  import type { Node } from "../lib/types/node";
  import NodeShell from "../lib/components/layout/NodeShell.svelte";

  let { nodeId }: { nodeId: string } = $props();
  const pathNodeID = $derived(decodeURIComponent(nodeId || "local"));

  // 分区选择同步到地址栏 ?tab=，刷新或分享链接后仍停留在当前分区。「通知事件」
  // 是自动告警的预留分区，没有实现前不可点击，避免页面假装它可用。
  const sections = [
    { key: "config", label: "邮件配置", available: true },
    { key: "events", label: "通知事件", available: false },
    { key: "logs", label: "通知日志", available: true },
  ];
  function initialSection(): string {
    const tab = new URLSearchParams(window.location.search).get("tab");
    return tab === "logs" ? "logs" : "config";
  }
  let activeSection = $state(initialSection());
  // 页面副标题按分区给出，与设计稿一致：配置分区说明 SMTP 与测试发送，日志分区
  // 说明检索与详情。
  const headingHint = $derived(
    activeSection === "logs"
      ? "为当前节点配置邮件告警，并查看发送结果。"
      : "配置当前节点的 SMTP 并测试发送。自动告警尚未接入。",
  );
  function switchSection(key: string) {
    if (key !== "config" && key !== "logs") return;
    if (activeSection === key) return;
    activeSection = key;
    const url = new URL(window.location.href);
    if (key === "config") url.searchParams.delete("tab");
    else url.searchParams.set("tab", key);
    window.history.replaceState({}, "", url);
    if (key === "logs") void loadLogs();
    else {
      logsRequest?.abort();
      closeLog();
    }
  }

  let node = $state<Node | null>(null);
  let configs = $state<AlertEmail[]>([]);
  let selectedId = $state("");
  let form = $state<AlertEmailInput>(blankInput());
  let loading = $state(true);
  let saving = $state(false);
  let testing = $state(false);
  let message = $state("");
  let error = $state("");

  let history = $state<AlertEmailTestLog[]>([]);
  let historyError = $state("");
  let historyRequest: AbortController | undefined;
  let logsRequest: AbortController | undefined;
  let detailRequest: AbortController | undefined;

  // 通知日志的筛选与分页，参数名与服务端一致；保留天数取自接口，页面不硬编码。
  let range = $state("7d");
  let eventFilter = $state("");
  let statusFilter = $state("");
  let searchDraft = $state("");
  let search = $state("");
  let page = $state(1);
  let pageSize = $state(10);
  let logs = $state<AlertNotification[]>([]);
  let events = $state<AlertNotificationOption[]>([]);
  let total = $state(0);
  let retentionDays = $state(0);
  let logsLoading = $state(false);
  let logsError = $state("");
  let detail = $state<AlertNotification | null>(null);
  let detailLoading = $state(false);

  const rangeOptions = [
    { value: "24h", label: "最近 24 小时" },
    { value: "7d", label: "最近 7 天" },
    { value: "30d", label: "最近 30 天" },
  ];
  const statusOptions = [
    { value: "", label: "全部状态" },
    { value: "sent", label: "已发送" },
    { value: "failed", label: "发送失败" },
  ];

  function blankInput(): AlertEmailInput {
    return { name: "", enabled: true, smtp_host: "", smtp_port: 0, security: "tls", username: "", password: "", from: "", to: "" };
  }
  function displayError(value: unknown): string {
    return value instanceof ApiError && value.message ? value.message : "请求失败，请稍后重试。";
  }
  function formatTime(value: string): string {
    const date = new Date(value);
    return Number.isNaN(date.getTime()) ? "—" : date.toLocaleString("zh-CN", { hour12: false });
  }
  function statusLabel(status: string): string {
    if (status === "sent") return "已发送";
    if (status === "failed") return "发送失败";
    return "未确认";
  }
  // 说明列：失败时是失败原因，成功时是通知内容摘要；都没有时不编造内容。
  function noteText(record: AlertNotification): string {
    const note = record.status === "failed" ? record.detail : record.summary || record.detail;
    return note.trim() || "—";
  }
  const pageCount = $derived(Math.max(1, Math.ceil(total / pageSize)));
  const windowStart = $derived(Math.min(Math.max(1, page - 2), Math.max(1, pageCount - 4)));
  const pageNumbers = $derived.by(() => {
    const numbers: number[] = [];
    for (let value = windowStart; value <= Math.min(pageCount, windowStart + 4); value += 1) numbers.push(value);
    return numbers;
  });

  function edit(config: AlertEmail) {
    if (selectedId !== config.id) history = [];
    selectedId = config.id;
    form = { name: config.name, enabled: config.enabled, smtp_host: config.smtp_host, smtp_port: config.smtp_port, security: config.security, username: config.username, password: "", from: config.from, to: config.to };
    void loadHistory(config.id);
  }
  async function loadHistory(id: string) {
    historyRequest?.abort();
    const request = new AbortController();
    historyRequest = request;
    historyError = "";
    try {
      const result = await listAlertEmailTests(pathNodeID, id, request.signal);
      if (!request.signal.aborted) history = result;
    } catch (value) {
      if (!request.signal.aborted) historyError = displayError(value);
    }
  }
  function newConfig() {
    historyRequest?.abort();
    selectedId = "";
    form = blankInput();
    history = [];
    historyError = "";
    message = "";
    error = "";
  }
  async function refresh() {
    loading = true;
    error = "";
    try {
      node = await getNode(pathNodeID);
      if (activeSection === "logs") void loadLogs();
      configs = (await listAlertEmails(pathNodeID)).configs;
      if (selectedId) {
        const current = configs.find((item) => item.id === selectedId);
        if (current) edit(current);
      }
    } catch (value) {
      error = displayError(value);
    } finally {
      loading = false;
    }
  }
  async function save() {
    saving = true;
    message = "";
    error = "";
    try {
      const saved = selectedId ? await updateAlertEmail(pathNodeID, selectedId, form) : await createAlertEmail(pathNodeID, form);
      configs = selectedId ? configs.map((item) => (item.id === saved.id ? saved : item)) : [...configs, saved];
      edit(saved);
      message = "邮件配置已保存。";
    } catch (value) {
      error = displayError(value);
    } finally {
      saving = false;
    }
  }
  async function remove(config: AlertEmail) {
    if (!window.confirm(`确定删除「${config.name}」？`)) return;
    try {
      await deleteAlertEmail(pathNodeID, config.id);
      configs = configs.filter((item) => item.id !== config.id);
      if (selectedId === config.id) newConfig();
      message = "配置已删除。";
    } catch (value) {
      error = displayError(value);
    }
  }
  async function sendTest() {
    testing = true;
    message = "";
    error = "";
    try {
      const result = await testAlertEmail(pathNodeID, { ...form, config_id: selectedId || undefined });
      message = result.message || "测试邮件已发送。";
    } catch (value) {
      error = displayError(value);
    } finally {
      testing = false;
      if (selectedId) void loadHistory(selectedId);
      if (activeSection === "logs") void loadLogs();
    }
  }

  // loadLogs 按当前筛选读取一页通知日志；页码超出范围时回到最后一页重读一次。
  async function loadLogs(retry = true) {
    logsRequest?.abort();
    const request = new AbortController();
    logsRequest = request;
    logsLoading = true;
    logsError = "";
    logs = [];
    try {
      const result = await listAlertNotifications(pathNodeID, {
        range,
        event: eventFilter,
        status: statusFilter,
        search,
        page,
        page_size: pageSize,
      }, request.signal);
      if (request.signal.aborted) return;
      logs = result.logs;
      events = result.events;
      total = result.total;
      retentionDays = result.retention_days;
      const pages = Math.max(1, Math.ceil(result.total / (result.page_size || pageSize)));
      if (result.page > pages && retry) {
        page = pages;
        await loadLogs(false);
      }
    } catch (value) {
      if (!request.signal.aborted) logsError = displayError(value);
    } finally {
      if (!request.signal.aborted) logsLoading = false;
    }
  }
  function applyFilter(apply: () => void) {
    page = 1;
    apply();
    void loadLogs();
  }
  function resetFilters() {
    range = "7d";
    eventFilter = "";
    statusFilter = "";
    searchDraft = "";
    search = "";
    page = 1;
    void loadLogs();
  }
  function goToPage(value: number) {
    if (value < 1 || value > pageCount || value === page) return;
    page = value;
    void loadLogs();
  }
  // openLog 先展示列表里已有的行，再补上服务端返回的完整发送详情。
  async function openLog(record: AlertNotification) {
    detailRequest?.abort();
    const request = new AbortController();
    detailRequest = request;
    detail = record;
    detailLoading = true;
    try {
      const result = await getAlertNotification(pathNodeID, record.id, request.signal);
      if (!request.signal.aborted) detail = result;
    } catch (value) {
      if (request.signal.aborted) return;
      detail = null;
      logsError = displayError(value);
    } finally {
      if (!request.signal.aborted) detailLoading = false;
    }
  }
  function closeLog() {
    detailRequest?.abort();
    detail = null;
    detailLoading = false;
  }
  function onKeydown(event: KeyboardEvent) {
    if (event.key === "Escape" && detail) closeLog();
  }
  onMount(refresh);
  onDestroy(() => {
    historyRequest?.abort();
    logsRequest?.abort();
    detailRequest?.abort();
  });
</script>

<svelte:window onkeydown={onKeydown} />

{#if node}
  <NodeShell nodeId={pathNodeID} active="alert-emails" nodeName={node.name || node.hostname} statusLabel={node.status} online={node.status === "online"} address={node.ip || "—"}>
    <div class="page">
      <div class="heading"><div><p class="eyebrow">安全 / 告警通知</p><h1>告警通知</h1><p>{headingHint}</p></div></div>
      <nav class="tabs" aria-label="告警通知分区">
        {#each sections as section (section.key)}
          {#if section.available}
            <button type="button" class="tab" class:active={activeSection === section.key} aria-current={activeSection === section.key ? "page" : undefined} onclick={() => switchSection(section.key)}>{section.label}</button>
          {:else}
            <span class="tab" aria-disabled="true" title="即将支持">{section.label}</span>
          {/if}
        {/each}
      </nav>
      {#if error}<p class="feedback error" role="alert">{error}</p>{/if}
      {#if message}<p class="feedback success" role="status">{message}</p>{/if}

      {#if activeSection === "config"}
        <section class="panel">
          <div class="panel-title"><div><h2>邮件配置</h2><p>密码留空表示更新时保留已保存的凭据。自动告警尚未接入，保存的配置只用于手动测试发送。</p></div><button class="primary" onclick={newConfig}>＋ 新增配置</button></div>
          {#if loading}<p class="empty">正在读取配置…</p>{:else if configs.length === 0}<p class="empty">尚未配置 SMTP，先新增一套配置。</p>{:else}<div class="config-list">{#each configs as config (config.id)}<div class="config-row" class:selected={selectedId === config.id}><b>{config.name}</b><span>{config.smtp_host}:{config.smtp_port}</span><span>{config.from} · {config.to.split(",").filter(Boolean).length} 人</span><div class="row-actions"><button onclick={() => edit(config)}>编辑</button><button class="danger" onclick={() => remove(config)}>删除</button></div></div>{/each}</div>{/if}
        </section>
        <section class="panel editor"><h2>{selectedId ? "编辑邮件配置" : "新增邮件配置"}</h2><form onsubmit={(event) => { event.preventDefault(); void save(); }}>
          <div class="grid"><label>配置名称<input required maxlength="64" bind:value={form.name} /></label><label>SMTP 服务器<input required bind:value={form.smtp_host} placeholder="smtp.example.com" /></label><label>端口<input type="number" min="0" max="65535" bind:value={form.smtp_port} placeholder="按加密方式默认" /></label><label>加密方式<select bind:value={form.security}><option value="tls">TLS</option><option value="starttls">STARTTLS</option><option value="none">无加密</option></select></label><label>SMTP 用户名<input bind:value={form.username} /></label><label>密码或授权码<input type="password" autocomplete="new-password" bind:value={form.password} placeholder={selectedId ? "留空保留已保存密码" : "可选"} /></label><label>发件人地址<input required type="email" bind:value={form.from} /></label><label>收件人地址<input required bind:value={form.to} placeholder="ops@example.com,admin@example.com" /></label></div>
          <div class="actions"><button type="button" class="secondary" disabled={testing} onclick={() => void sendTest()}>✉ 测试发送</button><span class="spacer"></span><button type="button" class="secondary" onclick={newConfig}>取消</button><button class="primary" disabled={saving}>{saving ? "保存中…" : "保存配置"}</button></div>
        </form>{#if selectedId}<div class="history"><h3>最近测试记录</h3>{#if historyError}<p class="feedback error" role="alert">{historyError}</p>{:else if history.length === 0}<p class="empty">暂无测试记录。</p>{:else}{#each history as item (item.id)}<div><span class:bad={!item.success}>{item.success ? "已发送" : "发送失败"}</span><b>{item.message.trim() || "—"}</b><time>{formatTime(item.created_at)}</time></div>{/each}{/if}</div>{/if}</section>
      {:else}
        <section class="panel logs">
          <div class="panel-title"><div><h2>通知日志</h2><p>按时间、事件和发送结果检索；打开记录查看发送详情。当前只有手动测试发送会写入日志，自动告警尚未接入。</p></div><span class="retention">{retentionDays ? `保留最近 ${retentionDays} 天` : "保留窗口由服务端给出"}</span></div>
          <div class="filters">
            <select aria-label="时间窗口" value={range} onchange={(event) => applyFilter(() => { range = event.currentTarget.value; })}>{#each rangeOptions as option (option.value)}<option value={option.value}>{option.label}</option>{/each}</select>
            <select aria-label="通知事件" value={eventFilter} onchange={(event) => applyFilter(() => { eventFilter = event.currentTarget.value; })}><option value="">全部事件</option>{#each events as option (option.event)}<option value={option.event}>{option.label}（{option.count}）</option>{/each}</select>
            <select aria-label="发送结果" value={statusFilter} onchange={(event) => applyFilter(() => { statusFilter = event.currentTarget.value; })}>{#each statusOptions as option (option.value)}<option value={option.value}>{option.label}</option>{/each}</select>
            <form class="search" onsubmit={(event) => { event.preventDefault(); applyFilter(() => { search = searchDraft.trim(); }); }}><input bind:value={searchDraft} placeholder="搜索事件、收件人或说明" aria-label="搜索通知日志" maxlength="200" /><button type="submit">搜索</button></form>
            <button type="button" class="reset" onclick={resetFilters}>重置筛选</button>
          </div>
          {#if logsError}<p class="feedback error" role="alert">{logsError}</p>{/if}
          {#if logsLoading && logs.length === 0}<p class="empty">正在读取通知日志…</p>
          {:else if logs.length === 0}{#if !logsError}<p class="empty">没有匹配的通知记录。</p>{/if}
          {:else}
            <div class="table-wrap"><table><thead><tr><th>发送时间</th><th>通知事件</th><th>收件人</th><th>发送状态</th><th>说明</th></tr></thead><tbody>
              {#each logs as record (record.id)}
                <tr>
                  <td>{formatTime(record.triggered_at || record.created_at)}</td>
                  <td><b>{record.event_label}</b>{#if record.object}<small>{record.object}</small>{/if}</td>
                  <td>{record.recipients || "—"}</td>
                  <td><span class="pill" class:failed={record.status === "failed"}>{statusLabel(record.status)}</span></td>
                  <td class="note-cell"><span>{noteText(record)}</span><button type="button" class="log-link" onclick={() => void openLog(record)}>查看详情 ›</button></td>
                </tr>
              {/each}
            </tbody></table></div>
            <div class="pagination">
              <span>共 {total} 条匹配记录 · 每页 {pageSize} 条 · 第 {(page - 1) * pageSize + 1}–{Math.min(total, page * pageSize)} 条，共 {pageCount} 页</span>
              <button type="button" disabled={page <= 1} onclick={() => goToPage(page - 1)} aria-label="上一页">‹</button>
              {#each pageNumbers as number (number)}
                <button type="button" class:current={number === page} disabled={number === page} onclick={() => goToPage(number)}>{number}</button>
              {/each}
              <button type="button" disabled={page >= pageCount} onclick={() => goToPage(page + 1)} aria-label="下一页">›</button>
            </div>
          {/if}
        </section>
      {/if}
    </div>

    {#if detail}
      <div class="log-modal" role="dialog" aria-modal="true" aria-label="通知发送详情">
        <div class="log-dialog">
          <button type="button" class="close" onclick={closeLog} aria-label="关闭">×</button>
          <h2>通知发送详情</h2>
          <p class="log-id">日志编号 · {detail.id}</p>
          <dl>
            <div><dt>发送状态</dt><dd><span class="pill" class:failed={detail.status === "failed"}>{statusLabel(detail.status)}</span></dd></div>
            <div><dt>通知事件</dt><dd><b>{detail.event_label}</b><small>{detail.event}</small></dd></div>
            <div><dt>触发对象</dt><dd>{detail.object || "—"}</dd></div>
            <div><dt>触发时间</dt><dd>{formatTime(detail.triggered_at)}</dd></div>
            <div><dt>邮件配置</dt><dd>{detail.config_name || "—"}{#if detail.config_id}<small>{detail.config_id}</small>{/if}</dd></div>
            <div><dt>收件人</dt><dd>{detail.recipients || "—"}</dd></div>
            <div><dt>尝试次数</dt><dd>{detail.attempts} 次</dd></div>
            {#if detail.status === "failed"}
              <div><dt>发送失败原因</dt><dd>{detail.detail || "该节点未返回失败原因。"}</dd></div>
            {:else if detail.detail}
              <div><dt>发送结果说明</dt><dd>{detail.detail}</dd></div>
            {/if}
            <div><dt>通知内容摘要</dt><dd>{detail.summary || "—"}</dd></div>
          </dl>
          {#if detailLoading}<p class="empty">正在读取发送详情…</p>{/if}
          <div class="log-actions"><button type="button" class="secondary" onclick={closeLog}>返回通知日志</button></div>
        </div>
      </div>
    {/if}
  </NodeShell>
{:else if loading}<div class="loading">正在加载节点…</div>{:else}<div class="loading">{error || "节点不存在"}</div>{/if}

<style>
  .page{max-width:1120px;margin:0 auto;padding:10px 0 40px}.heading{display:flex;justify-content:space-between;align-items:end;margin-bottom:18px}.eyebrow{margin:0 0 10px;color:#637872;font-size:12px;font-weight:700;letter-spacing:1px}.heading h1{margin:0;font-size:28px}.heading p:not(.eyebrow){margin:8px 0 0;color:#637872}.tabs{display:flex;gap:4px;margin:0 0 20px;border-bottom:1px solid #e6eeea}.tab{padding:11px 15px;border:0;border-bottom:2px solid transparent;background:transparent;color:#82928f;font:inherit;font-weight:600;cursor:pointer}.tab.active{color:#176d56;border-bottom-color:#176d56}.tab[aria-disabled="true"]{color:#b3bfbb;cursor:not-allowed}.panel{background:#fff;border:1px solid #e8efec;border-radius:10px;padding:24px;margin-bottom:18px;box-shadow:0 5px 16px #183a3608}.panel-title,.actions{display:flex;align-items:center;gap:12px}.panel h2{margin:0;font-size:18px}.panel-title p{margin:7px 0 20px;color:#82928f;font-size:13px}.panel-title .retention{margin-left:auto;color:#82928f;font-size:12px}.primary,.secondary,.row-actions button{border:0;border-radius:7px;padding:10px 15px;font-weight:600;cursor:pointer}.primary{background:#173e37;color:#fff}.panel-title .primary{margin-left:auto}.secondary,.row-actions button{background:#edf4f1;color:#176d56}.danger{color:#b14d4d!important;background:#fff0ef!important}.grid{display:grid;grid-template-columns:1fr 1fr;gap:16px}.grid label{display:grid;gap:7px;color:#344945;font-size:12px;font-weight:600}.grid input,.grid select{height:40px;border:1px solid #dfe9e5;border-radius:7px;background:#f8faf9;padding:0 11px;font:inherit;font-weight:400;color:#1c302e}.config-list{display:grid;gap:7px}.config-row{display:grid;grid-template-columns:1.1fr 1.2fr 1.5fr auto;align-items:center;gap:18px;padding:13px 14px;border-radius:7px;background:#f8faf9;font-size:13px}.config-row.selected{background:#e6f3ee}.row-actions{display:flex;gap:7px}.actions{margin-top:18px;border-top:1px solid #ecf1ef;padding-top:18px}.spacer{flex:1}.feedback{padding:11px 14px;border-radius:7px;font-size:13px}.error{background:#fff0ef;color:#a63f3f}.success{background:#eaf7f2;color:#176d56}.empty,.loading{color:#82928f;font-size:13px}.history{border-top:1px solid #ecf1ef;margin-top:22px;padding-top:18px}.history h3{font-size:14px;margin:0 0 10px}.history div{display:grid;grid-template-columns:50px 1fr auto;gap:10px;padding:8px 0;border-bottom:1px solid #f0f3f1;font-size:12px}.history span{color:#23876b;font-weight:700}.history span.bad{color:#b14d4d}.history time{color:#82928f}
  .filters{display:flex;flex-wrap:wrap;align-items:center;gap:8px;margin-bottom:16px}.filters select,.search input{height:38px;border:1px solid #dfe9e5;border-radius:7px;background:#f8faf9;padding:0 11px;font:inherit;font-size:12px;color:#1c302e}.search{display:flex;gap:6px}.search input{width:260px}.search button,.reset{height:38px;padding:0 13px;border:1px solid #e1ebe7;border-radius:7px;background:#fff;color:#526662;font:inherit;font-size:12px;cursor:pointer}.reset{color:#82928f}.table-wrap{overflow:auto}table{width:100%;min-width:820px;border-collapse:collapse;text-align:left;font-size:12px}th{padding:11px 12px;border-top:1px solid #ecf1ef;border-bottom:1px solid #ecf1ef;color:#82928f;font-weight:400}td{padding:13px 12px;border-bottom:1px solid #ecf1ef;vertical-align:top}td b{display:block}td small{display:block;margin-top:5px;color:#82928f;font-size:10px}.note-cell{max-width:280px}.note-cell span{display:-webkit-box;line-clamp:2;-webkit-line-clamp:2;-webkit-box-orient:vertical;overflow:hidden;overflow-wrap:anywhere}.pill{display:inline-block;padding:4px 9px;border-radius:12px;background:#eaf7f0;color:#228365;font-size:11px}.pill.failed{background:#fff3e5;color:#b77b34}.log-link{margin-top:6px;padding:0;border:0;background:none;color:#278d6e;font:inherit;font-size:11px;font-weight:600;cursor:pointer}.pagination{margin-top:14px;padding-top:12px;display:flex;align-items:center;justify-content:flex-end;gap:6px;border-top:1px solid #ecf1ef;color:#82928f;font-size:11px}.pagination>span{margin-right:6px}.pagination button{min-width:28px;height:28px;border:1px solid #e1ebe7;border-radius:5px;background:transparent;color:#526662;font-size:13px;cursor:pointer}.pagination button.current{background:#eaf7f1;border-color:#cbe7dc;color:#228365;font-weight:700}.pagination button:disabled{opacity:.45;cursor:not-allowed}
  .log-modal{position:fixed;inset:0;z-index:10;display:grid;place-items:center;padding:24px;background:#102a2687}.log-dialog{position:relative;width:min(720px,100%);max-height:min(760px,90vh);overflow:auto;padding:26px;border-radius:13px;background:#fff;box-shadow:0 18px 44px #10282540}.log-dialog h2{margin:0;font-size:19px}.log-id{margin:6px 0 18px;color:#82928f;font-size:12px}.close{position:absolute;top:16px;right:18px;border:0;background:none;color:#82928f;font-size:22px;line-height:1;cursor:pointer}dl{display:grid;gap:11px;margin:0}dl div{display:grid;grid-template-columns:120px 1fr;gap:14px;padding:10px 0;border-bottom:1px solid #f0f3f1}dt{color:#82928f;font-size:12px}dd{margin:0;font-size:13px;overflow-wrap:anywhere}dd small{display:block;margin-top:4px;color:#82928f;font-size:11px}.log-actions{margin-top:18px;display:flex;justify-content:flex-end}@media(max-width:760px){.heading{display:block}.grid,.config-row{grid-template-columns:1fr}.row-actions{justify-content:flex-start}.filters{flex-direction:column;align-items:stretch}.search input{width:100%}.pagination{justify-content:flex-start}.log-dialog dl div{grid-template-columns:1fr}}
  :global(html[data-theme="dark"]) .panel{background:#1a2522;border-color:#2c3a36}:global(html[data-theme="dark"]) .tab{color:#8fa39d}:global(html[data-theme="dark"]) .tab.active{color:#8ee2c4;border-bottom-color:#8ee2c4}:global(html[data-theme="dark"]) .tab[aria-disabled="true"]{color:#5c6d67}:global(html[data-theme="dark"]) .tabs{border-bottom-color:#2c3a36}:global(html[data-theme="dark"]) .filters select,:global(html[data-theme="dark"]) .search input{background:#14201d;border-color:#364640;color:#e1ece8}:global(html[data-theme="dark"]) .search button,:global(html[data-theme="dark"]) .reset{background:#20302b;border-color:#364640;color:#c6d5cf}:global(html[data-theme="dark"]) th,:global(html[data-theme="dark"]) td{border-color:#2c3a36}:global(html[data-theme="dark"]) .pagination{border-top-color:#2c3a36}:global(html[data-theme="dark"]) .pagination button{border-color:#364640;color:#c6d5cf}:global(html[data-theme="dark"]) .pagination button.current{background:#234b3e;border-color:#38604f;color:#8ee2c4}:global(html[data-theme="dark"]) .pill{background:#234b3e;color:#8ee2c4}:global(html[data-theme="dark"]) .pill.failed{background:#4a3124;color:#e9b07a}:global(html[data-theme="dark"]) .log-dialog{background:#1a2522;box-shadow:none}:global(html[data-theme="dark"]) .log-dialog dl div{border-color:#2c3a36}
</style>

<script lang="ts">
  import { onMount } from "svelte";
  import {
    createAlertEmail,
    deleteAlertEmail,
    getAlertEmailSettings,
    listAlertEmailTests,
    listAlertEmails,
    setAlertEmailSettings,
    testAlertEmail,
    updateAlertEmail,
  } from "../lib/api/alertEmail";
  import { ApiError } from "../lib/api/client";
  import { getNode } from "../lib/api/nodes";
  import type { AlertEmail, AlertEmailInput, AlertEmailTestLog, AlertEmailSettings } from "../lib/types/alertEmail";
  import type { Node } from "../lib/types/node";
  import NodeShell from "../lib/components/layout/NodeShell.svelte";

  let { nodeId }: { nodeId: string } = $props();
  const pathNodeID = $derived(decodeURIComponent(nodeId || "local"));
  let node = $state<Node | null>(null);
  let settings = $state<AlertEmailSettings>({ enabled: true, push_enabled: false });
  let configs = $state<AlertEmail[]>([]);
  let tests = $state<AlertEmailTestLog[]>([]);
  let selectedId = $state("");
  let form = $state<AlertEmailInput>(blankInput());
  let loading = $state(true);
  let saving = $state(false);
  let testing = $state(false);
  let message = $state("");
  let error = $state("");

  function blankInput(): AlertEmailInput {
    return { name: "", enabled: true, smtp_host: "", smtp_port: 0, security: "tls", username: "", password: "", from: "", to: "" };
  }
  function displayError(value: unknown): string {
    return value instanceof ApiError && value.message ? value.message : "请求失败，请稍后重试。";
  }
  function edit(config: AlertEmail) {
    selectedId = config.id;
    form = { name: config.name, enabled: config.enabled, smtp_host: config.smtp_host, smtp_port: config.smtp_port, security: config.security, username: config.username, password: "", from: config.from, to: config.to };
    void loadTests(config.id);
  }
  async function loadTests(id: string) {
    try { tests = await listAlertEmailTests(pathNodeID, id); } catch { tests = []; }
  }
  function newConfig() { selectedId = ""; form = blankInput(); tests = []; message = ""; error = ""; }
  async function refresh() {
    loading = true; error = "";
    try {
      const [nodeValue, settingValue, listValue] = await Promise.all([getNode(pathNodeID), getAlertEmailSettings(pathNodeID), listAlertEmails(pathNodeID)]);
      node = nodeValue; settings = settingValue; configs = listValue.configs;
      if (selectedId) { const current = configs.find((item) => item.id === selectedId); if (current) edit(current); }
    } catch (value) { error = displayError(value); }
    finally { loading = false; }
  }
  async function save() {
    saving = true; message = ""; error = "";
    try {
      const saved = selectedId ? await updateAlertEmail(pathNodeID, selectedId, form) : await createAlertEmail(pathNodeID, form);
      configs = selectedId ? configs.map((item) => item.id === saved.id ? saved : item) : [...configs, saved];
      edit(saved); message = "邮件配置已保存。";
    } catch (value) { error = displayError(value); }
    finally { saving = false; }
  }
  async function remove(config: AlertEmail) {
    if (!window.confirm(`确定删除「${config.name}」？`)) return;
    try { await deleteAlertEmail(pathNodeID, config.id); configs = configs.filter((item) => item.id !== config.id); if (selectedId === config.id) newConfig(); message = "配置已删除。"; }
    catch (value) { error = displayError(value); }
  }
  async function sendTest() {
    testing = true; message = ""; error = "";
    try { const result = await testAlertEmail(pathNodeID, { ...form, config_id: selectedId || undefined }); message = result.message || "测试邮件已发送。"; if (selectedId) await loadTests(selectedId); }
    catch (value) { error = displayError(value); }
    finally { testing = false; }
  }
  async function toggle(value: boolean) {
    try { settings = await setAlertEmailSettings(pathNodeID, { ...settings, enabled: value }); }
    catch (value) { error = displayError(value); }
  }
  onMount(refresh);
</script>

{#if node}
  <NodeShell nodeId={pathNodeID} active="alert-emails" nodeName={node.name || node.hostname} statusLabel={node.status} online={node.status === "online"} address={node.ip || "—"} trail={[{ label: "告警邮件" }]}>
    <div class="page">
      <div class="heading"><div><p class="eyebrow">安全 / 告警通知</p><h1>告警通知</h1><p>为当前节点配置邮件告警，并查看发送结果。</p></div><label class="switch"><input type="checkbox" checked={settings.enabled} onchange={(event) => toggle((event.currentTarget as HTMLInputElement).checked)} /><span></span>启用邮件告警</label></div>
      {#if error}<p class="feedback error" role="alert">{error}</p>{/if}
      {#if message}<p class="feedback success" role="status">{message}</p>{/if}
      <section class="panel">
        <div class="panel-title"><div><h2>邮件配置</h2><p>密码留空表示更新时保留已保存的凭据。</p></div><button class="primary" onclick={newConfig}>＋ 新增配置</button></div>
        {#if loading}<p class="empty">正在读取配置…</p>{:else if configs.length === 0}<p class="empty">尚未配置 SMTP，先新增一套配置。</p>{:else}<div class="config-list">{#each configs as config (config.id)}<div class="config-row" class:selected={selectedId === config.id}><div><b>{config.name}</b>{#if config.enabled}<small>启用</small>{/if}</div><span>{config.smtp_host}:{config.smtp_port}</span><span>{config.from} · {config.to.split(",").filter(Boolean).length} 人</span><div class="row-actions"><button onclick={() => edit(config)}>编辑</button><button class="danger" onclick={() => remove(config)}>删除</button></div></div>{/each}</div>{/if}
      </section>
      <section class="panel editor"><h2>{selectedId ? "编辑邮件配置" : "新增邮件配置"}</h2><form onsubmit={(event) => { event.preventDefault(); void save(); }}>
        <div class="grid"><label>配置名称<input required maxlength="64" bind:value={form.name} /></label><label>SMTP 服务器<input required bind:value={form.smtp_host} placeholder="smtp.example.com" /></label><label>端口<input type="number" min="0" max="65535" bind:value={form.smtp_port} placeholder="按加密方式默认" /></label><label>加密方式<select bind:value={form.security}><option value="tls">TLS</option><option value="starttls">STARTTLS</option><option value="none">无加密</option></select></label><label>SMTP 用户名<input bind:value={form.username} /></label><label>密码或授权码<input type="password" autocomplete="new-password" bind:value={form.password} placeholder={selectedId ? "留空保留已保存密码" : "可选"} /></label><label>发件人地址<input required type="email" bind:value={form.from} /></label><label>收件人地址<input required bind:value={form.to} placeholder="ops@example.com,admin@example.com" /></label></div>
        <label class="enabled"><input type="checkbox" bind:checked={form.enabled} />启用此配置</label>
        <div class="actions"><button type="button" class="secondary" disabled={testing} onclick={() => void sendTest()}>✉ 测试发送</button><span class="spacer"></span><button type="button" class="secondary" onclick={newConfig}>取消</button><button class="primary" disabled={saving}>{saving ? "保存中…" : "保存配置"}</button></div>
      </form>{#if selectedId}<div class="history"><h3>最近测试结果</h3>{#if tests.length === 0}<p class="empty">暂无测试记录。</p>{:else}{#each tests as item (item.id)}<div><span class:bad={!item.success}>{item.success ? "成功" : "失败"}</span><b>{item.message}</b><time>{new Date(item.created_at).toLocaleString("zh-CN")}</time></div>{/each}{/if}</div>{/if}</section>
    </div>
  </NodeShell>
{:else if loading}<div class="loading">正在加载节点…</div>{:else}<div class="loading">{error || "节点不存在"}</div>{/if}

<style>
  .page{max-width:1120px;margin:0 auto;padding:10px 0 40px}.heading{display:flex;justify-content:space-between;align-items:end;margin-bottom:24px}.eyebrow{margin:0 0 10px;color:#637872;font-size:12px;font-weight:700;letter-spacing:1px}.heading h1{margin:0;font-size:28px}.heading p:not(.eyebrow){margin:8px 0 0;color:#637872}.switch{display:flex;gap:9px;align-items:center;font-size:13px;font-weight:600}.switch input{position:absolute;opacity:0}.switch span{width:38px;height:22px;border-radius:12px;background:#b8c8c3;position:relative}.switch span:after{content:"";position:absolute;width:16px;height:16px;left:3px;top:3px;border-radius:50%;background:#fff;transition:.15s}.switch input:checked+span{background:#23876b}.switch input:checked+span:after{left:19px}.panel{background:#fff;border:1px solid #e8efec;border-radius:10px;padding:24px;margin-bottom:18px;box-shadow:0 5px 16px #183a3608}.panel-title,.actions{display:flex;align-items:center;gap:12px}.panel h2{margin:0;font-size:18px}.panel-title p{margin:7px 0 20px;color:#82928f;font-size:13px}.primary,.secondary,.row-actions button{border:0;border-radius:7px;padding:10px 15px;font-weight:600;cursor:pointer}.primary{background:#173e37;color:#fff}.panel-title .primary{margin-left:auto}.secondary,.row-actions button{background:#edf4f1;color:#176d56}.danger{color:#b14d4d!important;background:#fff0ef!important}.config-list{display:grid;gap:7px}.config-row{display:grid;grid-template-columns:1.1fr 1.2fr 1.5fr auto;align-items:center;gap:18px;padding:13px 14px;border-radius:7px;background:#f8faf9;font-size:13px}.config-row.selected{background:#e6f3ee}.config-row small{margin-left:8px;color:#23876b}.row-actions{display:flex;gap:7px}.grid{display:grid;grid-template-columns:1fr 1fr;gap:16px}.grid label{display:grid;gap:7px;color:#344945;font-size:12px;font-weight:600}.grid input,.grid select{height:40px;border:1px solid #dfe9e5;border-radius:7px;background:#f8faf9;padding:0 11px;font:inherit;font-weight:400;color:#1c302e}.enabled{display:flex;gap:8px;margin:18px 0;color:#344945;font-size:13px}.actions{border-top:1px solid #ecf1ef;padding-top:18px}.spacer{flex:1}.feedback{padding:11px 14px;border-radius:7px;font-size:13px}.error{background:#fff0ef;color:#a63f3f}.success{background:#eaf7f2;color:#176d56}.empty,.loading{color:#82928f;font-size:13px}.history{border-top:1px solid #ecf1ef;margin-top:22px;padding-top:18px}.history h3{font-size:14px;margin:0 0 10px}.history div{display:grid;grid-template-columns:50px 1fr auto;gap:10px;padding:8px 0;border-bottom:1px solid #f0f3f1;font-size:12px}.history span{color:#23876b;font-weight:700}.history span.bad{color:#b14d4d}.history time{color:#82928f}@media(max-width:760px){.heading{display:block}.switch{margin-top:18px}.grid,.config-row{grid-template-columns:1fr}.row-actions{justify-content:flex-start}}
</style>

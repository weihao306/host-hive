<script lang="ts">
  import { onMount } from "svelte";
  import { ApiError } from "../lib/api/client";
  import { getNode } from "../lib/api/nodes";
  import { getWebsite, updateWebsite } from "../lib/api/websites";
  import type { Node } from "../lib/types/node";
  import type { Website, WebsiteRewrite } from "../lib/types/website";
  import NodeShell from "../lib/components/layout/NodeShell.svelte";

  let { nodeId, websiteId }: { nodeId: string; websiteId: string } = $props();

  // 与网站列表页一致：路径中的节点 ID 和网站 ID 需要解码。
  const pathNodeID = $derived(decodeURIComponent(nodeId || "local"));
  const pathWebsiteID = $derived(decodeURIComponent(websiteId || ""));

  // 编辑器分区：当前仅实现基础配置，其余分区即将支持。
  const sections = [
    { key: "basic", label: "基础配置", available: true },
    { key: "domains", label: "域名管理", available: false },
    { key: "url-proxy", label: "URL 代理", available: false },
    { key: "proxy", label: "代理配置", available: false },
    { key: "config-file", label: "配置文件", available: false },
    { key: "redirect", label: "重定向", available: false },
  ];

  let node = $state<Node | null>(null);
  let website = $state<Website | null>(null);
  let loadError = $state("");

  // 表单字段从网站数据初始化；保存失败时保留已填写内容。
  let formTargetType = $state("url");
  let formTarget = $state("");
  let formProxyHost = $state("$host");
  let formRewrites = $state<WebsiteRewrite[]>([{ from: "", to: "" }]);
  let formNote = $state("");
  let formEnabled = $state(true);
  let formLogEnabled = $state(false);
  let formLogPath = $state("");
  // 用户手动编辑过日志路径后不再自动回填默认值。
  let formLogPathCustomized = $state(false);
  let formError = $state("");
  let saving = $state(false);

  const nodeName = $derived(node ? node.name || "未命名节点" : "正在读取节点…");
  const nodeStatusLabel = $derived(
    node ? (node.status === "online" ? "在线" : "离线") : "连接中",
  );
  const online = $derived(node === null || node.status === "online");
  const nodeAddress = $derived(node?.hostname || "—");
  const remoteAgent = $derived(
    node !== null && node.connection_type === "agent" && node.id !== "local",
  );
  const websitesURL = $derived(
    `/nodes/${encodeURIComponent(node?.id || pathNodeID)}/websites`,
  );
  const trail = $derived([
    { label: "网站", href: websitesURL },
    { label: "编辑网站" },
  ]);
  const targetPlaceholder = $derived(
    formTargetType === "unix" ? "/var/run/app.sock" : "http://127.0.0.1:3000",
  );

  // 站点访问日志的默认位置：节点上报的 nginx 日志目录 + 域名.log。
  const defaultLogPath = $derived.by(() => {
    const dir = node?.nginx?.log_dir?.replace(/\/+$/, "");
    const domain = website?.domain || "";
    return dir && domain ? `${dir}/${domain}.log` : "";
  });

  // 节点尚未上报日志目录时，用占位符说明留空的默认行为。
  const logPathPlaceholder = $derived(
    defaultLogPath || "留空默认使用 Nginx 日志目录下的「域名.log」",
  );

  // 勾选记录日志且未自定义路径时自动填入默认日志文件。
  $effect(() => {
    if (formLogEnabled && !formLogPathCustomized) formLogPath = defaultLogPath;
  });

  $effect(() => {
    document.title = website
      ? `编辑网站 · ${website.domain} · Host Hive`
      : "编辑网站 · Host Hive";
  });

  function fillForm(site: Website) {
    formTargetType = site.target_type || "url";
    formTarget = site.target;
    formProxyHost = site.proxy_host || "$host";
    formRewrites =
      Array.isArray(site.rewrites) && site.rewrites.length > 0
        ? site.rewrites.map((item) => ({ from: item.from, to: item.to }))
        : [{ from: "", to: "" }];
    formNote = site.note;
    formEnabled = site.enabled;
    formLogEnabled = site.log_enabled;
    // 已有自定义路径时视为用户输入，不再自动覆盖为默认值。
    formLogPath = site.log_path ?? "";
    formLogPathCustomized = formLogPath !== "";
  }

  async function load() {
    loadError = "";
    try {
      const [nodeData, site] = await Promise.all([
        getNode(pathNodeID),
        getWebsite(pathNodeID, pathWebsiteID),
      ]);
      if (!nodeData || !nodeData.id) throw new Error("节点接口返回了无效的数据。");
      node = nodeData;
      website = site;
      fillForm(site);
    } catch (error) {
      loadError =
        error instanceof ApiError
          ? error.status === 404
            ? "没有找到该网站或节点。"
            : error.status === 0
              ? "无法连接控制中心。请确认服务正在运行后重试。"
              : error.message
          : error instanceof Error
            ? error.message
            : "网站接口暂时不可用。";
    }
  }

  function addRewrite() {
    formRewrites = [...formRewrites, { from: "", to: "" }];
  }

  function removeRewrite(index: number) {
    if (formRewrites.length <= 1) return;
    formRewrites = formRewrites.filter((_, item) => item !== index);
  }

  async function submit(event: SubmitEvent) {
    event.preventDefault();
    if (!website || saving) return;
    formError = "";
    saving = true;
    try {
      await updateWebsite(pathNodeID, website.id, {
        domain: website.domain,
        target_type: formTargetType,
        target: formTarget,
        proxy_host: formProxyHost,
        rewrites: formRewrites
          .map((item) => ({ from: item.from.trim(), to: item.to.trim() }))
          .filter((item) => item.from || item.to),
        note: formNote,
        log_enabled: formLogEnabled,
        // 路径留空表示由节点在应用配置时解析「nginx 日志目录/域名.log」。
        log_path: formLogEnabled ? formLogPath.trim() : "",
        enabled: formEnabled,
      });
      window.location.assign(websitesURL);
    } catch (error) {
      formError = error instanceof Error ? error.message : "保存网站失败。";
    } finally {
      saving = false;
    }
  }

  onMount(() => {
    void load();
  });
</script>

<NodeShell
  nodeId={node?.id || pathNodeID}
  active="websites"
  {nodeName}
  statusLabel={nodeStatusLabel}
  {online}
  address={nodeAddress}
  {trail}
>
  <div class="page-heading">
    <div>
      <p class="eyebrow">NODE PANEL <span>/</span> WEBSITES <span>/</span> EDIT</p>
      <h1>编辑网站</h1>
      <p class="subtitle">修改反向代理配置 · 保存后应用到当前节点</p>
    </div>
    <a class="back-button" href={websitesURL}>
      <svg
        viewBox="0 0 24 24"
        fill="none"
        stroke="currentColor"
        stroke-width="1.5"
        stroke-linecap="round"
        stroke-linejoin="round"
        aria-hidden="true"
      >
        <path d="M20 12H4M10 6l-6 6 6 6"></path>
      </svg>
      返回网站列表</a
    >
  </div>

  <nav class="editor-sections" aria-label="网站编辑器分区">
    {#each sections as section (section.key)}
      {#if section.available}
        <span class="section-tab active" aria-current="page">{section.label}</span>
      {:else}
        <span class="section-tab" aria-disabled="true" title="即将支持"
          >{section.label}</span
        >
      {/if}
    {/each}
    <span class="current-site" hidden={website === null}
      >当前站点：{website?.domain}</span
    >
  </nav>

  <div class="error" role="alert" hidden={loadError === ""}>
    {loadError}
    <button type="button" class="retry-button" onclick={() => void load()}
      >重试</button
    >
  </div>

  {#if website === null && loadError === ""}
    <p class="loading">正在加载网站配置…</p>
  {/if}

  {#if website !== null}
    <form onsubmit={submit}>
      <section class="editor-card">
        <header class="card-heading">
          <h2>网站配置</h2>
          <p>网站 ID：{website.id}</p>
        </header>

        <div class="form-row">
          <span class="form-label" id="domain-label">域名</span>
          <div>
            <div class="domain-field" aria-labelledby="domain-label">
              <span class="domain-value">{website.domain}</span>
              <span class="domain-badge">固定标识</span>
            </div>
            <small>域名在创建时确定，编辑配置时不可更改。</small>
          </div>
        </div>

        <div class="form-row">
          <label for="target-type">代理目标</label>
          <div>
            <div class="target-fields">
              <select
                id="target-type"
                name="target_type"
                bind:value={formTargetType}
              >
                <option value="url">URL 地址</option>
                <option value="unix">UNIX Socket</option>
              </select>
              <input
                id="target"
                name="target"
                required
                placeholder={targetPlaceholder}
                bind:value={formTarget}
              />
            </div>
            <small>支持 HTTP/HTTPS URL 或 UNIX Socket；切换类型后填写对应目标。</small>
          </div>
        </div>

        <div class="form-row">
          <label for="proxy-host">发送主机</label>
          <div>
            <input
              id="proxy-host"
              name="proxy_host"
              class="mono"
              bind:value={formProxyHost}
            />
            <small>作为 Host 请求头发送给上游；默认值为 $host。</small>
          </div>
        </div>

        <div class="form-row">
          <span class="form-label">URL Rewrite</span>
          <div class="rewrite-editor">
            {#each formRewrites as rewrite, index (index)}
              <div class="rewrite-row">
                <input
                  placeholder="/aaa"
                  aria-label="Rewrite 来源"
                  bind:value={rewrite.from}
                />
                <span aria-hidden="true">→</span>
                <input
                  placeholder="/bbb"
                  aria-label="Rewrite 目标"
                  bind:value={rewrite.to}
                />
                <button
                  type="button"
                  class="remove-rewrite"
                  aria-label="删除 Rewrite"
                  disabled={formRewrites.length <= 1}
                  onclick={() => removeRewrite(index)}>−</button
                >
              </div>
            {/each}
            <button type="button" class="add-rewrite" onclick={addRewrite}
              >＋ 添加规则</button
            >
          </div>
        </div>

        <div class="form-row">
          <label for="note">备注</label>
          <input
            id="note"
            name="note"
            maxlength="1000"
            placeholder="请输入备注"
            bind:value={formNote}
          />
        </div>

        <div class="form-row">
          <span class="form-label">记录日志</span>
          <div>
            <label class="log-toggle">
              <input type="checkbox" bind:checked={formLogEnabled} />
              <span>为该站点单独记录访问日志</span>
            </label>
            {#if formLogEnabled}
              <input
                id="log-path"
                name="log_path"
                class="mono log-path"
                placeholder={logPathPlaceholder}
                value={formLogPath}
                oninput={(event) => {
                  formLogPath = event.currentTarget.value;
                  formLogPathCustomized = true;
                }}
              />
              <small>默认写入 nginx -V 日志目录下的「域名.log」，可自定义为其他绝对路径。</small>
            {/if}
          </div>
        </div>

        <div class="form-row">
          <span class="form-label" id="enabled-label">网站状态</span>
          <div class="enabled-field">
            <button
              type="button"
              class="switch"
              class:on={formEnabled}
              role="switch"
              aria-checked={formEnabled}
              aria-labelledby="enabled-label"
              onclick={() => (formEnabled = !formEnabled)}
            >
              <span class="knob"></span>
            </button>
            <span class="enabled-label">{formEnabled ? "已启用" : "已停用"}</span>
            <small>关闭后停止此域名的代理服务</small>
          </div>
        </div>

        <div class="form-row apply-note-row">
          <span class="form-label" aria-hidden="true"></span>
          <div class="apply-note" role="note">
            <span class="apply-note-icon" aria-hidden="true">i</span>
            <div>
              {#if remoteAgent}
                <p>Agent：保存后排队 website.apply，受理后状态显示为「生效中」。</p>
                <p class="apply-note-sub">
                  Agent 先执行 nginx -t，校验通过后 reload；失败时站点标记异常并保留原配置。
                </p>
              {:else}
                <p>本机：nginx -t 通过后 reload；失败时保留原配置并显示错误。</p>
                <p class="apply-note-sub">
                  保存成功前已有配置保持可用；校验失败不会中断现有代理服务。
                </p>
              {/if}
            </div>
          </div>
        </div>
      </section>

      <p class="form-error" role="alert" hidden={formError === ""}>
        {formError}
      </p>

      <div class="form-actions">
        <a class="cancel-button" href={websitesURL}>取消</a>
        <button type="submit" class="save-button" disabled={saving}>
          <svg
            viewBox="0 0 24 24"
            fill="none"
            stroke="currentColor"
            stroke-width="1.6"
            stroke-linecap="round"
            aria-hidden="true"
          >
            <path d="M12 5v12M6 12h12"></path>
          </svg>
          {saving ? "正在保存…" : "保存更改"}</button
        >
      </div>
    </form>
  {/if}

  <footer class="page-footer">
    <span>Host Hive <span>·</span> 节点控制台 <span>·</span> 网站 <span>·</span> 编辑网站</span>
    <span>加载或保存失败时显示错误并保留已填写内容；保存中禁用重复提交。</span>
  </footer>
</NodeShell>

<style>
  .page-heading {
    margin-bottom: 14px;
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

  .back-button {
    display: inline-flex;
    align-items: center;
    gap: 8px;
    padding: 9px 14px;
    border: 1px solid #dde7e2;
    border-radius: 8px;
    background: var(--surface, #fff);
    color: #3f6e63;
    font-size: 11px;
    font-weight: 600;
    text-decoration: none;
    white-space: nowrap;
  }

  .back-button svg {
    width: 15px;
    height: 15px;
  }

  .editor-sections {
    display: flex;
    align-items: center;
    gap: 4px;
    margin-bottom: 14px;
    padding: 3px 4px;
    border-radius: 7px;
    background: #eaf3ef;
  }

  .section-tab {
    padding: 5px 14px;
    border-radius: 5px;
    color: #527168;
    font-size: 10px;
    white-space: nowrap;
  }

  .section-tab.active {
    background: var(--surface, #fff);
    color: #228365;
    font-weight: 700;
  }

  .section-tab[aria-disabled="true"] {
    cursor: default;
  }

  .current-site {
    margin-left: auto;
    padding-right: 6px;
    color: #82928f;
    font-size: 10px;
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

  .retry-button {
    margin-left: 10px;
    padding: 3px 10px;
    border: 1px solid #e4bcb2;
    border-radius: 6px;
    background: transparent;
    color: #a54c3c;
    font: inherit;
    cursor: pointer;
  }

  .loading {
    padding: 42px 10px;
    text-align: center;
    color: var(--muted);
    font-size: 13px;
  }

  .editor-card {
    padding: 24px 32px 28px;
    border: 1px solid var(--line);
    border-radius: 12px;
    background: var(--surface, #fff);
    box-shadow: 0 5px 14px rgba(24, 58, 54, 0.04);
  }

  .card-heading {
    padding-bottom: 16px;
    border-bottom: 1px solid var(--line);
  }

  .card-heading h2 {
    margin: 0;
    font-size: 16px;
  }

  .card-heading p {
    margin: 5px 0 0;
    color: var(--muted);
    font-size: 11px;
  }

  .form-row {
    display: grid;
    grid-template-columns: 150px minmax(0, 604px);
    align-items: start;
    gap: 16px;
    margin-top: 22px;
  }

  .form-row > label,
  .form-row > .form-label {
    padding-top: 12px;
    color: #38534c;
    font-size: 13px;
    font-weight: 600;
  }

  .form-row input,
  .form-row select {
    width: 100%;
    padding: 10px 11px;
    border: 1px solid #d2ded8;
    border-radius: 7px;
    background: #fafcfa;
    color: inherit;
    font: inherit;
    font-size: 12px;
  }

  .form-row input.mono {
    font-family: ui-monospace, SFMono-Regular, Consolas, monospace;
  }

  .log-toggle {
    display: flex;
    align-items: center;
    gap: 8px;
    padding-top: 9px;
    color: #38534c;
    font-size: 12px;
    cursor: pointer;
  }

  .log-toggle input {
    width: 16px;
    height: 16px;
    flex: none;
    padding: 0;
    margin: 0;
    accent-color: #173e37;
    cursor: pointer;
  }

  .form-row input.log-path {
    margin-top: 10px;
  }

  .form-row input:focus,
  .form-row select:focus {
    outline: 1px solid #76a769;
    border-color: #76a769;
  }

  .form-row small {
    display: block;
    margin-top: 6px;
    color: #71817c;
    font-size: 10px;
  }

  .domain-field {
    display: flex;
    align-items: center;
    gap: 10px;
    padding: 10px 11px;
    border: 1px solid #e1e9e5;
    border-radius: 7px;
    background: var(--page, #f3f6f4);
  }

  .domain-value {
    font-size: 12px;
    overflow-wrap: anywhere;
  }

  .domain-badge {
    margin-left: auto;
    flex: none;
    padding: 3px 8px;
    border-radius: 6px;
    background: #e8efec;
    color: #82928f;
    font-size: 9px;
  }

  .target-fields {
    display: grid;
    grid-template-columns: 130px 1fr;
    gap: 8px;
  }

  .rewrite-row {
    display: grid;
    grid-template-columns: 1fr 18px 1fr 34px;
    align-items: center;
    gap: 8px;
    margin-bottom: 8px;
  }

  .rewrite-row > span {
    text-align: center;
    color: #999;
  }

  .remove-rewrite {
    height: 32px;
    border: 1px solid #d2ded8;
    border-radius: 7px;
    background: transparent;
    color: #71817c;
    cursor: pointer;
  }

  .remove-rewrite:disabled {
    opacity: 0.5;
    cursor: not-allowed;
  }

  .add-rewrite {
    padding: 4px 0;
    border: 0;
    background: transparent;
    color: #228365;
    font-size: 11px;
    cursor: pointer;
  }

  .enabled-field {
    display: flex;
    align-items: center;
    gap: 12px;
    padding-top: 8px;
  }

  .enabled-field small {
    margin-top: 0;
  }

  .switch {
    position: relative;
    width: 38px;
    height: 22px;
    flex: none;
    padding: 0;
    border: 0;
    border-radius: 11px;
    background: #cfdad6;
    cursor: pointer;
    transition: background 0.15s ease;
  }

  .switch.on {
    background: #27b98f;
  }

  .switch .knob {
    position: absolute;
    top: 3px;
    left: 3px;
    width: 16px;
    height: 16px;
    border-radius: 50%;
    background: #fff;
    transition: transform 0.15s ease;
  }

  .switch.on .knob {
    transform: translateX(16px);
  }

  .enabled-label {
    font-size: 12px;
  }

  .apply-note-row {
    margin-top: 24px;
  }

  .apply-note {
    display: flex;
    gap: 12px;
    padding: 13px 16px;
    border: 1px solid #dceee6;
    border-radius: 7px;
    background: #f1f8f5;
  }

  .apply-note-icon {
    display: grid;
    place-items: center;
    width: 16px;
    height: 16px;
    flex: none;
    border-radius: 50%;
    background: #dff3ea;
    color: #228365;
    font-size: 11px;
    font-weight: 700;
  }

  .apply-note p {
    margin: 0;
    color: #4c7065;
    font-size: 11px;
    line-height: 1.6;
  }

  .apply-note .apply-note-sub {
    color: #71817c;
    font-size: 10px;
  }

  .form-error {
    margin: 14px 0 0;
    color: #a54c3c;
    font-size: 12px;
  }

  .form-actions {
    display: flex;
    justify-content: flex-end;
    gap: 10px;
    margin-top: 16px;
    padding-top: 16px;
    border-top: 1px solid var(--line);
  }

  .cancel-button {
    padding: 9px 20px;
    border: 1px solid #d2ded8;
    border-radius: 7px;
    background: var(--surface, #fff);
    color: #526662;
    font-size: 12px;
    text-decoration: none;
  }

  .save-button {
    display: inline-flex;
    align-items: center;
    gap: 8px;
    padding: 9px 20px;
    border: 0;
    border-radius: 7px;
    background: #173e37;
    color: #f4fffc;
    font: inherit;
    font-size: 12px;
    font-weight: 600;
    cursor: pointer;
  }

  .save-button svg {
    width: 14px;
    height: 14px;
    color: #bdf5e5;
  }

  .save-button:hover:not(:disabled) {
    background: #1d4d44;
  }

  .save-button:disabled {
    opacity: 0.55;
    cursor: not-allowed;
  }

  .page-footer {
    margin-top: 22px;
    display: flex;
    justify-content: space-between;
    gap: 16px;
    color: #9baaa6;
    font-size: 10px;
  }

  .page-footer span span {
    padding: 0 4px;
  }

  :global(html[data-theme="dark"]) .page-heading h1,
  :global(html[data-theme="dark"]) .card-heading h2 {
    color: #e1ece8;
  }

  :global(html[data-theme="dark"]) .back-button {
    background: #1a2522;
    border-color: #33423d;
    color: #8ee2c4;
  }

  :global(html[data-theme="dark"]) .editor-sections {
    background: #1e2c28;
  }

  :global(html[data-theme="dark"]) .section-tab {
    color: #9aaba5;
  }

  :global(html[data-theme="dark"]) .section-tab.active {
    background: #234b3e;
    color: #8ee2c4;
  }

  :global(html[data-theme="dark"]) .editor-card {
    background: #1a2522;
    border-color: #2c3a36;
  }

  :global(html[data-theme="dark"]) .card-heading,
  :global(html[data-theme="dark"]) .form-actions {
    border-color: #2c3a36;
  }

  :global(html[data-theme="dark"]) .form-row > label,
  :global(html[data-theme="dark"]) .form-row > .form-label {
    color: #c7d5d0;
  }

  :global(html[data-theme="dark"]) .log-toggle {
    color: #c7d5d0;
  }

  :global(html[data-theme="dark"]) .form-row input,
  :global(html[data-theme="dark"]) .form-row select {
    background: #14201d;
    color: #e1ece8;
    border-color: #33423d;
  }

  :global(html[data-theme="dark"]) .form-row small,
  :global(html[data-theme="dark"]) .apply-note .apply-note-sub {
    color: #9aaba5;
  }

  :global(html[data-theme="dark"]) .domain-field {
    background: #14201d;
    border-color: #33423d;
  }

  :global(html[data-theme="dark"]) .domain-badge {
    background: #2c3a36;
    color: #9aaba5;
  }

  :global(html[data-theme="dark"]) .remove-rewrite {
    border-color: #33423d;
    color: #9aaba5;
  }

  :global(html[data-theme="dark"]) .switch {
    background: #3a4a45;
  }

  :global(html[data-theme="dark"]) .switch.on {
    background: #27b98f;
  }

  :global(html[data-theme="dark"]) .apply-note {
    background: #20352d;
    border-color: #315747;
  }

  :global(html[data-theme="dark"]) .apply-note-icon {
    background: #2c4a3d;
    color: #8ee2c4;
  }

  :global(html[data-theme="dark"]) .apply-note p {
    color: #9ce1c2;
  }

  :global(html[data-theme="dark"]) .error {
    border-color: #633b33;
    background: #382522;
    color: #f0aaa0;
  }

  :global(html[data-theme="dark"]) .retry-button {
    border-color: #633b33;
    color: #f0aaa0;
  }

  :global(html[data-theme="dark"]) .cancel-button {
    background: #1a2522;
    border-color: #33423d;
    color: #c7d5d0;
  }

  @media (max-width: 900px) {
    .page-heading {
      flex-wrap: wrap;
    }

    .form-row {
      grid-template-columns: 1fr;
      gap: 6px;
    }

    .form-row > label,
    .form-row > .form-label {
      padding-top: 0;
    }

    .target-fields {
      grid-template-columns: 1fr;
    }

    .rewrite-row {
      grid-template-columns: 1fr 18px 1fr 30px;
    }

    .page-footer {
      flex-direction: column;
      gap: 6px;
    }
  }
</style>

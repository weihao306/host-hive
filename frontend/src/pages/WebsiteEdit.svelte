<script lang="ts">
  import { onMount } from "svelte";
  import { ApiError } from "../lib/api/client";
  import { getNode } from "../lib/api/nodes";
  import { getWebsite, updateWebsite } from "../lib/api/websites";
  import type { Node } from "../lib/types/node";
  import type { Website, WebsiteConfig, WebsiteRewrite } from "../lib/types/website";
  import NodeShell from "../lib/components/layout/NodeShell.svelte";
  import ProxyRules from "../lib/components/websites/ProxyRules.svelte";
  import RedirectRules from "../lib/components/websites/RedirectRules.svelte";
  import ConfigEditor from "../lib/components/websites/ConfigEditor.svelte";
  import WebsiteSettings from "../lib/components/websites/WebsiteSettings.svelte";
  import { createSettingsStore } from "../lib/components/websites/settingsDraft";

  let { nodeId, websiteId }: { nodeId: string; websiteId: string } = $props();

  // 与网站列表页一致：路径中的节点 ID 和网站 ID 需要解码。
  const pathNodeID = $derived(decodeURIComponent(nodeId || "local"));
  const pathWebsiteID = $derived(decodeURIComponent(websiteId || ""));

  // 编辑器分区：当前实现基础配置、域名管理、URL 代理、代理配置、配置文件和重定向，
  // 其余分区即将支持。
  const sections = [
    { key: "basic", label: "基础配置", available: true },
    { key: "domains", label: "域名管理", available: true },
    { key: "url-proxy", label: "URL 代理", available: true },
    { key: "proxy", label: "代理配置", available: true },
    { key: "config", label: "配置文件", available: true },
    { key: "redirect", label: "重定向", available: true },
  ];
  type SectionKey =
    | "basic"
    | "domains"
    | "url-proxy"
    | "proxy"
    | "config"
    | "redirect";
  // 分区选择同步到地址栏 ?tab=，刷新或分享链接后仍停留在当前分区。
  function initialSection(): SectionKey {
    if (typeof window === "undefined") return "basic";
    const tab = new URLSearchParams(window.location.search).get("tab");
    return tab === "config" ||
      tab === "domains" ||
      tab === "url-proxy" ||
      tab === "proxy" ||
      tab === "redirect"
      ? tab
      : "basic";
  }
  let activeSection = $state<SectionKey>(initialSection());


  let node = $state<Node | null>(null);
  let website = $state<Website | null>(null);
  let loadError = $state("");

  // 表单字段从网站数据初始化；保存失败时保留已填写内容。
  let formTargetType = $state("url");
  let formAliases = $state<string[]>([]);
  let selectedAliases = $state<string[]>([]);
  let aliasInput = $state("");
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

  // URL 代理与重定向分区由 lib/components/websites 的规则组件渲染；
  // 递增的信号让页面右上角的「添加」按钮打开对应组件的编辑器。
  let proxyAddSignal = $state(0);
  let redirectAddSignal = $state(0);

  // 代理配置分区：草稿、校验与保存逻辑在 lib/components/websites 的组件与 settingsDraft 模块里；
  // 草稿保存在页面侧 store，跨分区切换保留。settingsMeta.busy 由组件回写，用于页头按钮的
  // 禁用与文案；递增 settingsSaveSignal 触发组件保存。
  let settingsStore = $state(createSettingsStore());
  let settingsMeta = $state({ busy: false });
  let settingsSaveSignal = $state(0);

  // 配置文件分区：内容、草稿与提示保存在页面侧共享 store，ConfigEditor 组件跨分区切换保留编辑状态；
  // configMeta.busy 由组件回写，用于页头保存按钮的禁用与文案；configSaveSignal 递增触发组件保存。
  let configStore = $state({
    view: null as WebsiteConfig | null,
    content: "",
    saved: "",
    loadError: "",
    error: "",
    errorLine: 0,
    notice: "",
  });
  let configMeta = $state({ busy: false });
  let configSaveSignal = $state(0);

  const nodeName = $derived(node ? node.name || "未命名节点" : "正在读取节点…");
  const nodeStatusLabel = $derived(
    node ? (node.status === "online" ? "在线" : "离线") : "连接中",
  );
  const online = $derived(node === null || node.status === "online");
  const nodeAddress = $derived(node?.hostname || "—");
  const remoteAgent = $derived(
    node !== null && node.connection_type === "agent" && node.id !== "local",
  );
  const pageTitle = $derived.by(() => {
    switch (activeSection) {
      case "config":
        return "编辑配置文件";
      case "domains":
        return "域名管理";
      case "url-proxy":
        return "URL 代理";
      case "proxy":
        return "代理配置";
      case "redirect":
        return "重定向";
      default:
        return "编辑网站";
    }
  });
  const pageEyebrow = $derived.by(() => {
    switch (activeSection) {
      case "config":
        return "NODE PANEL / WEBSITES / EDIT / CONFIG FILE";
      case "domains":
        return "NODE PANEL / WEBSITES / EDIT / DOMAINS";
      case "url-proxy":
        return "NODE PANEL / WEBSITES / EDIT / URL PROXY";
      case "proxy":
        return "NODE PANEL / WEBSITES / EDIT / CONFIGURATION";
      case "redirect":
        return "NODE PANEL / WEBSITES / EDIT / REDIRECT";
      default:
        return "NODE PANEL / WEBSITES / EDIT";
    }
  });
  const pageSubtitle = $derived.by(() => {
    switch (activeSection) {
      case "config":
        return website
          ? `直接编辑 ${website.domain} 的 Nginx 配置，保存前自动校验语法`
          : "正在读取网站配置…";
      case "url-proxy":
        return website
          ? `为 ${website.domain} 管理多个路径级反向代理规则`
          : "正在读取网站配置…";
      case "proxy":
        return website
          ? `为 ${website.domain} 设置缓存、压缩、访问控制与协议能力`
          : "正在读取网站配置…";
      case "redirect":
        return website
          ? `管理 ${website.domain} 的域名和路径跳转规则`
          : "正在读取网站配置…";
      default:
        return "修改反向代理配置 · 保存后应用到当前节点";
    }
  });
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


  // 使用自定义配置且配置里的 proxy_pass 与网站记录不同时，在代理目标下提示实际生效的地址，
  // 避免误以为修改此表单就能改变生效地址。
  const effectiveTargetNote = $derived.by(() => {
    const effective = website?.effective_target ?? "";
    if (!website?.custom_config || !effective || effective === website.target) {
      return "";
    }
    return `当前生效：${effective}（取自「配置文件」分区）`;
  });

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
    formAliases = [...(site.aliases || [])];
    selectedAliases = [];
    formTarget = site.target;
    formProxyHost = site.proxy_host || "$host";
    formRewrites =
      Array.isArray(site.rewrites) && site.rewrites.length > 0
        ? site.rewrites.map((item) => ({ from: item.from, to: item.to }))
        : [{ from: "", to: "" }];
    formNote = site.note;
    formEnabled = site.enabled;

  // URL 代理、重定向与代理配置组件在打开时会直接使用最新网站记录，无需页面预填。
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
      if (!nodeData || !nodeData.id)
        throw new Error("节点接口返回了无效的数据。");
      node = nodeData;
      website = site;
      // 递增 filledSignal，让「代理配置」组件按新记录重新填充草稿。
      settingsStore.filledSignal += 1;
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

  function addAlias() {
    const value = aliasInput.trim().toLowerCase();
    if (!value) return;
    if (value === website?.domain || formAliases.includes(value)) { formError = "域名已存在"; return; }
    formAliases = [...formAliases, value];
    aliasInput = "";
    formError = "";
  }

  function removeAlias(alias: string) {
    formAliases = formAliases.filter((item) => item !== alias);
    selectedAliases = selectedAliases.filter((item) => item !== alias);
  }

  function removeRewrite(index: number) {
    if (formRewrites.length <= 1) return;
    formRewrites = formRewrites.filter((_, item) => item !== index);
  }

  // 打开规则编辑器；index 为 -1 表示新增规则。
  // 规则保存成功后的统一处理：刷新页面的网站记录，
  // 自动生成的配置内容已变化，丢弃配置文件分区的缓存，下次进入时重新读取。
  function handleWebsiteUpdated(updated: Website) {
    website = updated;
    configStore.view = null;
    configStore.loadError = "";
  }



  async function submit(event: SubmitEvent) {
    event.preventDefault();
    if (!website || saving) return;
    formError = "";
    saving = true;
    try {
      await updateWebsite(pathNodeID, website.id, {
        domain: website.domain,
        aliases: formAliases,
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

  function switchSection(key: string) {
    if (
      key !== "basic" &&
      key !== "domains" &&
      key !== "url-proxy" &&
      key !== "proxy" &&
      key !== "config" &&
      key !== "redirect"
    ) {
      return;
    }
    if (activeSection === key) return;
    activeSection = key;
    // 同步到地址栏，刷新后停留在当前分区；不产生新的历史记录。
    const url = new URL(window.location.href);
    if (key === "basic") url.searchParams.delete("tab");
    else url.searchParams.set("tab", key);
    // 子面板只属于「代理配置」分区，离开时一并清掉。
    if (key !== "proxy") url.searchParams.delete("panel");
    window.history.replaceState({}, "", url);
  }


  // 配置保存成功后同步网站状态，顶栏与列表页保持一致；
  // 转发地址随配置内容变化，同步基础配置分区提示中的生效地址。
  function applyConfigResult(view: WebsiteConfig) {
    if (!website) return;
    website.state = view.state;
    website.error = view.error;
    website.custom_config = view.custom ? view.content : "";
    website.effective_target_type = view.effective_target_type;
    website.effective_target = view.effective_target;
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
      <p class="eyebrow">{pageEyebrow}</p>
      <h1>{pageTitle}</h1>
      <p class="subtitle">{pageSubtitle}</p>
    </div>
    {#if activeSection === "config" && website !== null}
      {#if configMeta.busy || configStore.view === null}
        <button type="button" class="save-button" disabled>
          {configMeta.busy ? "正在保存…" : "保存并应用"}
        </button>
      {:else}
        <button
          type="button"
          class="save-button"
          onclick={() => (configSaveSignal += 1)}
        >
          保存并应用
        </button>
      {/if}
    {:else if activeSection === "url-proxy" && website !== null}
      <button
        type="button"
        class="save-button"
        onclick={() => (proxyAddSignal += 1)}
      >
        ＋ 添加反向代理
      </button>
    {:else if activeSection === "redirect" && website !== null}
      <button
        type="button"
        class="save-button"
        onclick={() => (redirectAddSignal += 1)}
      >
        ＋ 添加重定向
      </button>
    {:else if activeSection === "proxy" && website !== null}
      <button
        type="button"
        class="save-button"
        disabled={settingsMeta.busy}
        onclick={() => (settingsSaveSignal += 1)}
      >
        {settingsMeta.busy ? "正在保存…" : "保存配置"}
      </button>
    {:else}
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
    {/if}
  </div>

  <nav class="editor-sections" aria-label="网站编辑器分区">
    {#each sections as section (section.key)}
      {#if section.available}
        <button
          type="button"
          class="section-tab"
          class:active={activeSection === section.key}
          aria-current={activeSection === section.key ? "page" : undefined}
          onclick={() => switchSection(section.key)}
        >
          {section.label}
        </button>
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
    {#if activeSection === "basic"}
      <form onsubmit={submit}>
        <section class="editor-card">
          <header class="card-heading">
            <h2>网站配置</h2>
            <p>网站 ID：{website.id}</p>
          </header>

          {#if website.custom_config}
            <p class="custom-config-note" role="note">
              该站点正在使用「配置文件」分区保存的自定义配置；此表单保存的修改会记录到网站，
              但在配置文件分区恢复自动生成前不会写入 Nginx。
              <button
                type="button"
                class="link-button"
                onclick={() => switchSection("config")}>前往配置文件</button
              >
            </p>
          {/if}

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
              <small
                >支持 HTTP/HTTPS URL 或 UNIX Socket；切换类型后填写对应目标。</small
              >
              {#if effectiveTargetNote}
                <small class="target-effective">{effectiveTargetNote}</small>
              {/if}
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
                <small
                  >默认写入 nginx -V
                  日志目录下的「域名.log」，可自定义为其他绝对路径。</small
                >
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
              <span class="enabled-label"
                >{formEnabled ? "已启用" : "已停用"}</span
              >
              <small>关闭后停止此域名的代理服务</small>
            </div>
          </div>

          <div class="form-row apply-note-row">
            <span class="form-label" aria-hidden="true"></span>
            <div class="apply-note" role="note">
              <span class="apply-note-icon" aria-hidden="true">i</span>
              <div>
                {#if remoteAgent}
                  <p>
                    Agent：保存后排队
                    website.apply，受理后状态显示为「生效中」。
                  </p>
                  <p class="apply-note-sub">
                    Agent 先执行 nginx -t，校验通过后
                    reload；失败时站点标记异常并保留原配置。
                  </p>
                {:else}
                  <p>
                    本机：nginx -t 通过后 reload；失败时保留原配置并显示错误。
                  </p>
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
    {:else if activeSection === "domains"}
      <section class="editor-card domains-card" aria-label="域名管理">
        <header class="card-heading"><h2>站点域名</h2><p>{website.domain} · 共 {formAliases.length + 1} 个绑定域名</p></header>
        <div class="domain-info"><strong>域名填写规则</strong><p>每行一个域名，默认端口为 80；支持通配符，例如 *.example.com。</p><p>需要添加其他端口时直接填写域名:端口，例如 www.example.com:88。</p></div>
        <div class="alias-add"><input aria-label="添加域名" placeholder="例如 www.example.com:88" bind:value={aliasInput} onkeydown={(event) => { if (event.key === "Enter") { event.preventDefault(); addAlias(); } }} /><button type="button" class="save-button" onclick={addAlias}>＋ 添加域名</button></div>
        <div class="alias-list"><div class="alias-row alias-head"><input type="checkbox" aria-label="选择全部别名" checked={selectedAliases.length === formAliases.length && formAliases.length > 0} onchange={(event) => selectedAliases = event.currentTarget.checked ? [...formAliases] : []} /><span>域名</span><span>端口</span><span>类型</span><span>操作</span></div>
          <div class="alias-row"><input type="checkbox" checked disabled aria-label="主域名" /><strong>{website.domain}</strong><span>80</span><span class="domain-badge">主域名</span><span>不可操作</span></div>
          {#each formAliases as alias (alias)}
            {@const port = alias.match(/:(\d+)$/)?.[1] || "80"}
            <div class="alias-row"><input type="checkbox" checked={selectedAliases.includes(alias)} onchange={(event) => selectedAliases = event.currentTarget.checked ? [...selectedAliases, alias] : selectedAliases.filter((item) => item !== alias)} /><strong>{alias}</strong><span>{port}</span><span class="domain-badge">{alias.startsWith("*.") ? "通配符" : "别名"}</span><span><button type="button" class="link-button" onclick={() => { aliasInput = alias; removeAlias(alias); }}>编辑</button> <button type="button" class="danger-link" onclick={() => removeAlias(alias)}>删除</button></span></div>
          {/each}
        </div>
        <button type="button" class="cancel-button" disabled={!selectedAliases.length} onclick={() => { formAliases = formAliases.filter((item) => !selectedAliases.includes(item)); selectedAliases = []; }}>请选择删除</button>
        <p class="domains-footnote">主域名是站点标识，不能删除；删除其他域名后会重新校验 server_name 配置。</p>
        <div class="form-actions"><a class="cancel-button" href={websitesURL}>取消</a><button type="button" class="save-button" disabled={saving} onclick={() => void submit(new Event("submit") as SubmitEvent)}>{saving ? "正在保存…" : "保存更改"}</button></div>
      </section>
    {:else if activeSection === "url-proxy"}
      <ProxyRules
        nodeID={pathNodeID}
        site={website}
        onUpdated={handleWebsiteUpdated}
        onNavigate={switchSection}
        addSignal={proxyAddSignal}
      />
    {:else if activeSection === "redirect"}
      <RedirectRules
        nodeID={pathNodeID}
        site={website}
        onUpdated={handleWebsiteUpdated}
        onNavigate={switchSection}
        addSignal={redirectAddSignal}
      />
    {:else if activeSection === "proxy"}
      <WebsiteSettings
        nodeID={pathNodeID}
        site={website}
        agentMode={remoteAgent}
        store={settingsStore}
        meta={settingsMeta}
        saveSignal={settingsSaveSignal}
        onUpdated={handleWebsiteUpdated}
        onNavigate={switchSection}
      />
    {:else}
      <ConfigEditor
        nodeID={pathNodeID}
        websiteID={pathWebsiteID}
        agentMode={remoteAgent}
        site={website}
        store={configStore}
        meta={configMeta}
        saveSignal={configSaveSignal}
        onApplied={applyConfigResult}
      />
    {/if}
  {/if}

  <footer class="page-footer">
    <span
      >Host Hive <span>·</span> 节点控制台 <span>·</span> 网站 <span>·</span>
      {pageTitle}</span
    >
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

  .domains-card { padding: 26px 32px; }
  .domain-info { margin: 20px 0; padding: 16px 20px; border: 1px solid #dceee6; border-radius: 8px; background: #f1f8f5; color: #527168; font-size: 12px; }
  .domain-info p { margin: 7px 0 0; color: #82928f; }
  .alias-add { display: flex; gap: 10px; margin: 22px 0 14px; }
  .alias-add input { flex: 1; }
  .alias-list { margin-bottom: 20px; }
  .alias-row { display: grid; grid-template-columns: 34px minmax(180px, 1fr) 110px 150px 140px; align-items: center; gap: 14px; min-height: 60px; border-bottom: 1px solid #ecf1ef; color: #526963; font-size: 12px; }
  .alias-row strong { color: #228365; font-weight: 500; overflow-wrap: anywhere; }
  .alias-head { min-height: 44px; background: #f4f8f6; color: #82928f; }
  .domain-badge { display: inline-block; width: fit-content; padding: 5px 10px; border-radius: 20px; background: #e8f5ef; color: #228365; font-size: 10px; }
  .danger-link { border: 0; background: none; color: #b36d64; cursor: pointer; font-size: 11px; }
  .domains-footnote { margin: 18px 0 0; color: #82928f; font-size: 12px; }
  @media (max-width: 760px) { .domains-card { padding: 18px; } .alias-row { grid-template-columns: 24px minmax(120px, 1fr) 44px 70px; gap: 6px; } .alias-row > :last-child { grid-column: 2 / -1; } }

  .link-button:disabled, .danger-link:disabled { opacity: 0.55; cursor: not-allowed; }



  .section-tab {
    padding: 5px 14px;
    border: 0;
    border-radius: 5px;
    background: transparent;
    color: #527168;
    font: inherit;
    font-size: 10px;
    white-space: nowrap;
    cursor: pointer;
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

  /* 实际生效的转发地址来自配置文件，用与信息提示一致的颜色区分于表单说明。 */
  .form-row small.target-effective {
    color: #47879a;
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

  .custom-config-note {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: 6px;
    margin: 16px 0 0;
    padding: 10px 12px;
    border: 1px solid #ecdcc2;
    border-radius: 7px;
    background: #fdf7ec;
    color: #806b4c;
    font-size: 11px;
    line-height: 1.6;
  }

  .link-button {
    padding: 0;
    border: 0;
    background: transparent;
    color: #228365;
    font: inherit;
    font-weight: 600;
    text-decoration: underline;
    cursor: pointer;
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

  :global(html[data-theme="dark"]) .form-row small.target-effective {
    color: #86c6da;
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

  :global(html[data-theme="dark"]) .custom-config-note {
    border-color: #633f24;
    background: #332619;
    color: #e0c79c;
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

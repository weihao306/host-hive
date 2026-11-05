<script lang="ts">
  import { onMount } from "svelte";
  import { ApiError } from "../lib/api/client";
  import { getNode } from "../lib/api/nodes";
  import {
    getWebsite,
    getWebsiteConfig,
    purgeWebsiteCache,
    saveWebsiteConfig,
    updateWebsite,
  } from "../lib/api/websites";
  import type { Node } from "../lib/types/node";
  import type {
    Website,
    WebsiteAuthUser,
    WebsiteConfig,
    WebsiteInput,
    WebsiteProxy,
    WebsiteRedirect,
    WebsiteRewrite,
    WebsiteSettings,
  } from "../lib/types/website";
  import NodeShell from "../lib/components/layout/NodeShell.svelte";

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

  // 代理配置分区的子面板：站点级能力各自一块，共用一份草稿和右上角的「保存配置」。
  type SettingsPanel = "cache" | "gzip" | "deny" | "allow" | "auth" | "websocket";
  const settingsPanels: Array<{
    key: SettingsPanel;
    label: string;
    title: string;
    desc: string;
  }> = [
    {
      key: "cache",
      label: "缓存",
      title: "缓存策略",
      desc: "缓存上游响应，减少回源；只缓存明确允许的响应，避免登录态和个性化内容被缓存。",
    },
    {
      key: "gzip",
      label: "内容压缩",
      title: "内容压缩",
      desc: "压缩文本类响应，减少传输体积；浏览器需要发送 Accept-Encoding: gzip。",
    },
    {
      key: "deny",
      label: "黑名单",
      title: "黑名单",
      desc: "拒绝指定 IP 或网段访问本站点，渲染为 deny 指令并排在白名单之前。",
    },
    {
      key: "allow",
      label: "白名单",
      title: "白名单",
      desc: "只允许指定 IP 或网段访问本站点，规则末尾自动追加 deny all。",
    },
    {
      key: "auth",
      label: "HTTP 认证",
      title: "HTTP 认证",
      desc: "为本站点开启 Basic 认证，密码以 $apr1$ 哈希保存在节点上的密码文件中。",
    },
    {
      key: "websocket",
      label: "WebSocket",
      title: "WebSocket",
      desc: "为代理请求附加升级头并延长读写超时，支持长连接与实时推送。",
    },
  ];
  const settingsPanelMeta = $derived(
    settingsPanels.find((panel) => panel.key === settingsPanel) ??
      settingsPanels[0],
  );
  // 子面板同步到地址栏 ?panel=，与 ?tab=proxy 一起定位到具体能力。
  function initialPanel(): SettingsPanel {
    if (typeof window === "undefined") return "cache";
    const panel = new URLSearchParams(window.location.search).get("panel");
    return settingsPanels.some((item) => item.key === panel)
      ? (panel as SettingsPanel)
      : "cache";
  }
  let settingsPanel = $state<SettingsPanel>(initialPanel());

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

  // URL 代理分区：站点的路径级代理规则，编辑中的规则先放入草稿字段，保存后立即应用。
  let formProxies = $state<WebsiteProxy[]>([]);
  let proxyEditorOpen = $state(false);
  // 编辑中的规则在原列表中的下标，-1 表示新增。
  let proxyEditorIndex = $state(-1);
  let proxyPath = $state("");
  let proxyTargetType = $state("url");
  let proxyTarget = $state("");
  let proxyNote = $state("");
  let proxyError = $state("");
  let proxyNotice = $state("");
  let proxySaving = $state(false);

  // 重定向分区：站点的路径级重定向规则，编辑中的规则先放入草稿字段，保存后立即应用。
  let formRedirects = $state<WebsiteRedirect[]>([]);
  let redirectEditorOpen = $state(false);
  // 编辑中的规则在原列表中的下标，-1 表示新增。
  let redirectEditorIndex = $state(-1);
  let redirectPath = $state("");
  let redirectTarget = $state("");
  let redirectCode = $state(301);
  let redirectPreserveQuery = $state(true);
  let redirectEnabled = $state(true);
  let redirectError = $state("");
  let redirectNotice = $state("");
  let redirectSaving = $state(false);

  // 「代理配置」分区草稿的默认取值，与服务端 pkg/types 的默认常量保持一致：
  // 页面展示的就是保存后会渲染进 Nginx 的取值。
  const gzipDefaultLevel = 5;
  const webSocketDefaultTimeout = 3600;

  // SettingsDraft 是「代理配置」分区的页面草稿：字段全部有定义值，输入框可以直接双向绑定；
  // 提交时由 settingsPayload 转换回服务端的 WebsiteSettings（字段留空表示使用默认值）。
  interface SettingsDraft {
    cacheEnabled: boolean;
    cacheKey: string;
    cacheZoneSize: string;
    cacheMaxSize: string;
    cacheInactive: string;
    cacheValid: string;
    cachePath: string;
    cacheStaticExpires: string;
    gzipEnabled: boolean;
    gzipLevel: number;
    gzipMinLength: string;
    authEnabled: boolean;
    authRealm: string;
    webSocketEnabled: boolean;
    webSocketReadTimeout: number;
    webSocketSendTimeout: number;
  }

  // AuthUserDraft 是页面编辑中的认证账号：密码框始终是字符串（空串表示沿用已保存的密码），
  // has_password 来自服务端响应，用于提示该账号是否已设置密码。
  interface AuthUserDraft {
    username: string;
    password: string;
    has_password: boolean;
  }

  // 代理配置分区：六个子面板共用一份设置草稿，页面右上角的「保存配置」一次提交全部能力。
  let settingsDraft = $state<SettingsDraft>(defaultSettingsDraft());
  let authUsers = $state<AuthUserDraft[]>([]);
  // 列表字段以文本形式编辑：缓存的短列表用 | 分隔，MIME 类型与访问控制列表每行一条。
  let cacheIgnoreHeaders = $state("");
  let cacheStaticExtensions = $state("");
  let gzipTypes = $state("");
  let accessDeny = $state("");
  let accessAllow = $state("");
  let settingsError = $state("");
  let settingsNotice = $state("");
  let savingSettings = $state(false);
  let purgingCache = $state(false);

  // 配置文件分区：编辑站点配置文件原文，保存前由节点执行 nginx -t 校验。
  let configView = $state<WebsiteConfig | null>(null);
  let configContent = $state("");
  let savedContent = $state("");
  let configLoadError = $state("");
  let configError = $state("");
  let configErrorLine = $state(0);
  let configNotice = $state("");
  let savingConfig = $state(false);
  let configInputEl = $state<HTMLTextAreaElement | null>(null);
  let configHighlightEl = $state<HTMLPreElement | null>(null);
  let configGutterEl = $state<HTMLDivElement | null>(null);

  const nodeName = $derived(node ? node.name || "未命名节点" : "正在读取节点…");
  const nodeStatusLabel = $derived(
    node ? (node.status === "online" ? "在线" : "离线") : "连接中",
  );
  const online = $derived(node === null || node.status === "online");
  const nodeAddress = $derived(node?.hostname || "—");
  const remoteAgent = $derived(
    node !== null && node.connection_type === "agent" && node.id !== "local",
  );
  const configDirty = $derived(configContent !== savedContent);
  const configLineCount = $derived(configContent.split("\n").length);
  const configLineNumbers = $derived(
    Array.from({ length: configLineCount }, (_, index) =>
      String(index + 1).padStart(
        Math.max(2, String(configLineCount).length),
        "0",
      ),
    ),
  );
  const highlightedConfig = $derived(highlightNginx(configContent));
  // 编辑区高度随内容行数自适应：内容不足 16 行时保持最小高度，超出后按行高整页展开，
  // 避免内容在固定高度的中途被截断、剩余区域留白。
  const configAreaPadding = 24;
  const configAreaHeight = $derived(
    Math.max(382, configLineCount * 22 + configAreaPadding),
  );
  const configSourceLabel = $derived.by(() => {
    switch (configView?.source) {
      case "file":
        return "已加载";
      case "saved":
        return "期望配置";
      case "preview":
        return "未生成";
      default:
        return "正在读取";
    }
  });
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
  const proxyTargetPlaceholder = $derived(
    proxyTargetType === "unix" ? "/var/run/app.sock" : "http://127.0.0.1:8081",
  );
  // 根路径规则来自基础配置的代理目标；使用自定义配置时展示实际生效地址。
  const rootProxyTarget = $derived(website?.effective_target || website?.target || "");
  const proxyEditorTitle = $derived(
    proxyEditorIndex >= 0 ? "编辑代理规则" : "添加代理规则",
  );
  const redirectEditorTitle = $derived(
    redirectEditorIndex >= 0 ? "编辑重定向规则" : "添加重定向规则",
  );

  // 「代理配置」分区的占位提示：展示字段留空时节点使用的默认值，与 pkg/types 的默认常量一致。
  const cacheKeyPlaceholder = "$scheme$proxy_host$request_uri";
  const cacheZonePlaceholder = "10m";
  const cacheMaxPlaceholder = "1g";
  const cacheInactivePlaceholder = "10m";
  const cacheValidPlaceholder = "留空表示只缓存上游允许缓存的响应";
  const cacheExpiresPlaceholder = "7d";
  const cacheIgnorePlaceholder = "Set-Cookie | Cache-Control | Expires";
  const cacheExtensionsPlaceholder = "css | js | jpg | png | webp | svg | ico";
  const gzipMinLengthPlaceholder = "1k";
  const gzipTypesPlaceholder = "text/css\napplication/javascript\napplication/json";
  const accessDenyPlaceholder = "203.0.113.7\n198.51.100.0/24";
  const webSocketTimeoutPlaceholder = "3600";
  const cachePathPlaceholder = $derived(
    website
      ? `留空默认使用 cache/host-hive/${website.domain}`
      : "留空使用 Nginx prefix 下的默认缓存目录",
  );
  const authFileName = $derived(
    website ? `host-hive-${website.domain}.htpasswd` : "host-hive-<域名>.htpasswd",
  );
  // 清除缓存作用于已保存的设置：草稿里刚打开、尚未保存的缓存开关不能作为清除依据。
  const savedCacheEnabled = $derived(website?.settings?.cache?.enabled ?? false);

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

  // 首次进入配置文件分区时读取配置内容，避免基础配置页多一次请求。
  $effect(() => {
    if (
      activeSection === "config" &&
      configView === null &&
      configLoadError === ""
    ) {
      void loadConfig();
    }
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
    formProxies = (site.proxies ?? []).map((rule) => ({ ...rule }));
    formRedirects = (site.redirects ?? []).map((rule) => ({ ...rule }));
    fillSettings(site);
    formLogEnabled = site.log_enabled;
    // 已有自定义路径时视为用户输入，不再自动覆盖为默认值。
    formLogPath = site.log_path ?? "";
    formLogPathCustomized = formLogPath !== "";
  }

  // defaultSettingsDraft 返回全部能力关闭、数值字段取默认值的草稿：
  // 此时渲染出的 Nginx 配置与未启用「代理配置」分区时完全一致。
  function defaultSettingsDraft(): SettingsDraft {
    return {
      cacheEnabled: false,
      cacheKey: "",
      cacheZoneSize: "",
      cacheMaxSize: "",
      cacheInactive: "",
      cacheValid: "",
      cachePath: "",
      cacheStaticExpires: "",
      gzipEnabled: false,
      gzipLevel: gzipDefaultLevel,
      gzipMinLength: "",
      authEnabled: false,
      authRealm: "",
      webSocketEnabled: false,
      webSocketReadTimeout: webSocketDefaultTimeout,
      webSocketSendTimeout: webSocketDefaultTimeout,
    };
  }

  // fillSettings 从网站记录填充设置草稿：留空的数值字段填入实际生效的默认值，
  // 列表字段展开为文本框内容；服务端不返回密码哈希，账号只保留用户名与
  // 「是否已设置密码」，密码框始终为空（留空表示沿用已保存的密码）。
  function fillSettings(site: Website) {
    const cache = site.settings?.cache;
    const gzip = site.settings?.gzip;
    const access = site.settings?.access;
    const auth = site.settings?.auth;
    const webSocket = site.settings?.websocket;
    settingsDraft = {
      cacheEnabled: cache?.enabled ?? false,
      cacheKey: cache?.key ?? "",
      cacheZoneSize: cache?.zone_size ?? "",
      cacheMaxSize: cache?.max_size ?? "",
      cacheInactive: cache?.inactive ?? "",
      cacheValid: cache?.valid ?? "",
      cachePath: cache?.path ?? "",
      cacheStaticExpires: cache?.static_expires ?? "",
      gzipEnabled: gzip?.enabled ?? false,
      gzipLevel: gzip?.level || gzipDefaultLevel,
      gzipMinLength: gzip?.min_length ?? "",
      authEnabled: auth?.enabled ?? false,
      authRealm: auth?.realm ?? "",
      webSocketEnabled: webSocket?.enabled ?? false,
      webSocketReadTimeout: webSocket?.read_timeout || webSocketDefaultTimeout,
      webSocketSendTimeout: webSocket?.send_timeout || webSocketDefaultTimeout,
    };
    authUsers = (auth?.users ?? []).map((user) => ({
      username: user.username,
      password: "",
      has_password: user.has_password ?? false,
    }));
    cacheIgnoreHeaders = (cache?.ignore_headers ?? []).join(" | ");
    cacheStaticExtensions = (cache?.static_extensions ?? []).join(" | ");
    gzipTypes = (gzip?.types ?? []).join("\n");
    accessDeny = (access?.deny ?? []).join("\n");
    accessAllow = (access?.allow ?? []).join("\n");
  }

  // splitList 把文本框内容拆成列表：支持 |、逗号和换行分隔，去空白并丢弃空条目。
  function splitList(value: string): string[] {
    return value
      .split(/[|\n,]/)
      .map((item) => item.trim())
      .filter((item) => item !== "");
  }

  // settingsPayload 把草稿转换为提交的设置对象：文本框拆回列表，认证账号只在新输入密码时
  // 携带明文（留空表示沿用该用户名已保存的密码）；密码哈希与密码文件路径都不提交。
  function settingsPayload(): WebsiteSettings {
    return {
      cache: {
        enabled: settingsDraft.cacheEnabled,
        key: settingsDraft.cacheKey.trim(),
        zone_size: settingsDraft.cacheZoneSize.trim(),
        max_size: settingsDraft.cacheMaxSize.trim(),
        inactive: settingsDraft.cacheInactive.trim(),
        valid: settingsDraft.cacheValid.trim(),
        path: settingsDraft.cachePath.trim(),
        static_expires: settingsDraft.cacheStaticExpires.trim(),
        ignore_headers: splitList(cacheIgnoreHeaders),
        static_extensions: splitList(cacheStaticExtensions),
      },
      gzip: {
        enabled: settingsDraft.gzipEnabled,
        level: settingsDraft.gzipLevel,
        min_length: settingsDraft.gzipMinLength.trim(),
        types: splitList(gzipTypes),
      },
      access: { deny: splitList(accessDeny), allow: splitList(accessAllow) },
      auth: {
        enabled: settingsDraft.authEnabled,
        realm: settingsDraft.authRealm.trim(),
        users: authUsers
          .filter((user) => user.username.trim() !== "")
          .map((user) =>
            user.password === ""
              ? { username: user.username.trim() }
              : { username: user.username.trim(), password: user.password },
          ),
      },
      websocket: {
        enabled: settingsDraft.webSocketEnabled,
        read_timeout: settingsDraft.webSocketReadTimeout,
        send_timeout: settingsDraft.webSocketSendTimeout,
      },
    };
  }

  function addAuthUser() {
    authUsers = [
      ...authUsers,
      { username: "", password: "", has_password: false },
    ];
  }

  function removeAuthUser(index: number) {
    authUsers = authUsers.filter((_, item) => item !== index);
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
  function openProxyEditor(index: number) {
    const rule = index >= 0 ? formProxies[index] : undefined;
    proxyEditorIndex = index;
    proxyPath = rule?.path ?? "";
    proxyTargetType = rule?.target_type || "url";
    proxyTarget = rule?.target ?? "";
    proxyNote = rule?.note ?? "";
    proxyError = "";
    proxyEditorOpen = true;
  }

  function closeProxyEditor() {
    proxyEditorOpen = false;
    proxyEditorIndex = -1;
    proxyError = "";
  }

  // 提交前做一次本地校验，减少无效请求；服务端仍会完整校验。
  function validateProxyDraft(): string {
    const path = proxyPath.trim();
    if (!path.startsWith("/")) return "代理路径必须以 / 开头。";
    if (path === "/") return "根路径 / 由「基础配置」的代理目标决定，不能作为规则路径。";
    if (proxyTarget.trim() === "") return "请填写代理目标。";
    const duplicated = formProxies.some(
      (rule, index) => index !== proxyEditorIndex && rule.path === path,
    );
    if (duplicated) return `代理路径 ${path} 已存在。`;
    return "";
  }

  async function submitProxyEditor() {
    if (!website || proxySaving) return;
    const message = validateProxyDraft();
    if (message !== "") {
      proxyError = message;
      return;
    }
    const rule: WebsiteProxy = {
      path: proxyPath.trim(),
      target_type: proxyTargetType,
      target: proxyTarget.trim(),
      note: proxyNote.trim(),
    };
    const next = [...formProxies];
    if (proxyEditorIndex >= 0) next[proxyEditorIndex] = rule;
    else next.push(rule);
    if (await saveProxies(next)) closeProxyEditor();
  }

  async function removeProxy(index: number) {
    const rule = formProxies[index];
    if (!rule || proxySaving) return;
    if (!window.confirm(`删除 ${rule.path} 的代理规则并重新应用配置？`)) return;
    await saveProxies(formProxies.filter((_, item) => item !== index));
  }

  // 打开重定向规则编辑器；index 为 -1 表示新增规则。
  function openRedirectEditor(index: number) {
    const rule = index >= 0 ? formRedirects[index] : undefined;
    redirectEditorIndex = index;
    redirectPath = rule?.path ?? "";
    redirectTarget = rule?.target ?? "";
    redirectCode = rule?.code ?? 301;
    redirectPreserveQuery = rule?.preserve_query ?? true;
    redirectEnabled = rule?.enabled ?? true;
    redirectError = "";
    redirectEditorOpen = true;
  }

  function closeRedirectEditor() {
    redirectEditorOpen = false;
    redirectEditorIndex = -1;
    redirectError = "";
  }

  // 提交前做一次本地校验，减少无效请求；服务端仍会完整校验。
  function validateRedirectDraft(): string {
    const path = redirectPath.trim();
    if (!path.startsWith("/")) return "源路径必须以 / 开头。";
    if (path === "/")
      return "根路径 / 由「基础配置」的代理目标决定，不能作为重定向源。";
    const target = redirectTarget.trim();
    if (target === "") return "请填写目标地址。";
    if (/[?#\s]/.test(target))
      return "目标地址不能携带查询字符串、锚点或空白；需要参数时勾选「保留 URI 参数」。";
    if (!target.startsWith("/") && !/^https?:\/\//i.test(target))
      return "目标地址应为 http/https 完整地址，或以 / 开头的站内路径。";
    if (formProxies.some((rule) => rule.path === path))
      return `源路径 ${path} 已配置代理规则，同一路径只能生效一种。`;
    const duplicated = formRedirects.some(
      (rule, index) => index !== redirectEditorIndex && rule.path === path,
    );
    if (duplicated) return `源路径 ${path} 已存在。`;
    return "";
  }

  async function submitRedirectEditor() {
    if (!website || redirectSaving) return;
    const message = validateRedirectDraft();
    if (message !== "") {
      redirectError = message;
      return;
    }
    const rule: WebsiteRedirect = {
      path: redirectPath.trim(),
      target: redirectTarget.trim(),
      code: redirectCode,
      preserve_query: redirectPreserveQuery,
      enabled: redirectEnabled,
    };
    const next = [...formRedirects];
    if (redirectEditorIndex >= 0) next[redirectEditorIndex] = rule;
    else next.push(rule);
    if (await saveRedirects(next)) closeRedirectEditor();
  }

  async function removeRedirect(index: number) {
    const rule = formRedirects[index];
    if (!rule || redirectSaving) return;
    if (!window.confirm(`删除 ${rule.path} 的重定向规则并重新应用配置？`)) return;
    await saveRedirects(formRedirects.filter((_, item) => item !== index));
  }

  // 规则单独保存：其余字段沿用已保存的网站记录，避免把其他分区未保存的编辑一起提交；
  // proxies 与 redirects 传 undefined 表示保留该字段的现有规则。
  function websiteInputFrom(
    site: Website,
    proxies?: WebsiteProxy[],
    redirects?: WebsiteRedirect[],
    settings?: WebsiteSettings,
  ): WebsiteInput {
    return {
      domain: site.domain,
      aliases: [...(site.aliases ?? [])],
      target_type: site.target_type,
      target: site.target,
      proxy_host: site.proxy_host,
      rewrites: (site.rewrites ?? []).map((item) => ({
        from: item.from,
        to: item.to,
      })),
      proxies,
      redirects,
      settings,
      note: site.note,
      log_enabled: site.log_enabled,
      log_path: site.log_path ?? "",
      enabled: site.enabled,
    };
  }

  // 保存规则列表：本机节点执行 nginx -t 并 reload，Agent 节点排队 website.apply。
  // 返回是否保存成功，失败时保留编辑器内容供修改。
  async function saveProxies(proxies: WebsiteProxy[]): Promise<boolean> {
    if (!website || proxySaving) return false;
    proxyError = "";
    proxyNotice = "";
    proxySaving = true;
    try {
      const updated = await updateWebsite(
        pathNodeID,
        website.id,
        websiteInputFrom(website, proxies),
      );
      website = updated;
      formProxies = (updated.proxies ?? []).map((rule) => ({ ...rule }));
      proxyNotice = updated.task_id
        ? "已排队配置下发任务，Agent 受理后应用。"
        : "规则已通过 nginx -t 校验并应用。";
      // 自动生成的配置内容已变化，丢弃配置文件分区的缓存，下次进入时重新读取。
      configView = null;
      configLoadError = "";
      return true;
    } catch (error) {
      proxyError =
        error instanceof Error ? error.message : "保存代理规则失败。";
      return false;
    } finally {
      proxySaving = false;
    }
  }

  // 保存重定向规则列表：本机节点执行 nginx -t 并 reload，Agent 节点排队 website.apply。
  // 返回是否保存成功，失败时保留编辑器内容供修改。
  async function saveRedirects(redirects: WebsiteRedirect[]): Promise<boolean> {
    if (!website || redirectSaving) return false;
    redirectError = "";
    redirectNotice = "";
    redirectSaving = true;
    try {
      const updated = await updateWebsite(
        pathNodeID,
        website.id,
        websiteInputFrom(website, undefined, redirects),
      );
      website = updated;
      formRedirects = (updated.redirects ?? []).map((rule) => ({ ...rule }));
      redirectNotice = updated.task_id
        ? "已排队配置下发任务，Agent 受理后应用。"
        : "规则已通过 nginx -t 校验并应用。";
      // 自动生成的配置内容已变化，丢弃配置文件分区的缓存，下次进入时重新读取。
      configView = null;
      configLoadError = "";
      return true;
    } catch (error) {
      redirectError =
        error instanceof Error ? error.message : "保存重定向规则失败。";
      return false;
    } finally {
      redirectSaving = false;
    }
  }

  // 「代理配置」分区的本地校验规则，与服务端 system.validateWebsiteSettings 保持一致；
  // 页面先拦下明显错误，服务端仍会完整校验后才写入 Nginx。
  const sizePattern = /^\d{1,8}[kKmMgG]?$/;
  const timePattern = /^\d{1,8}(?:ms|[smhdwyM])?$/;
  const mimePattern =
    /^[a-z0-9][a-z0-9!#$&^_.+-]*\/[a-z0-9][a-z0-9!#$&^_.+-]*$/;
  const extensionPattern = /^[a-z0-9]{1,16}$/;
  const usernamePattern = /^[A-Za-z0-9._@-]{1,64}$/;
  const ignoreHeaderOptions = [
    "X-Accel-Redirect",
    "X-Accel-Expires",
    "X-Accel-Limit-Rate",
    "X-Accel-Buffering",
    "X-Accel-Charset",
    "Expires",
    "Cache-Control",
    "Set-Cookie",
    "Vary",
  ];

  // validAccessEntry 轻量校验一条访问控制规则：IPv4 逐段检查，IPv6 只检查字符集，
  // 严格校验由服务端完成。
  function validAccessEntry(value: string): boolean {
    const parts = value.split("/");
    if (parts.length > 2) return false;
    if (parts.length === 2 && !/^\d{1,3}$/.test(parts[1])) return false;
    const address = parts[0];
    if (address.includes(":")) return /^[0-9a-fA-F:.]+$/.test(address);
    const segments = address.split(".");
    return (
      segments.length === 4 &&
      segments.every(
        (segment) => /^\d{1,3}$/.test(segment) && Number(segment) <= 255,
      )
    );
  }

  // validateSettingsDraft 返回第一条本地校验错误，全部通过时返回空串。
  function validateSettingsDraft(): string {
    const settings = settingsPayload();
    const cache = settings.cache;
    if (cache.enabled) {
      const sizes: Array<[string, string]> = [
        ["共享内存大小", cache.zone_size ?? ""],
        ["容量上限", cache.max_size ?? ""],
      ];
      for (const [label, value] of sizes) {
        if (value !== "" && !sizePattern.test(value))
          return `缓存：${label}「${value}」无效，应形如 10m 或 1g。`;
      }
      const times: Array<[string, string]> = [
        ["闲置过期时间", cache.inactive ?? ""],
        ["缓存时长", cache.valid ?? ""],
        ["浏览器缓存时长", cache.static_expires ?? ""],
      ];
      for (const [label, value] of times) {
        if (value !== "" && !timePattern.test(value))
          return `缓存：${label}「${value}」无效，应形如 10m、1h 或 7d。`;
      }
      if ((cache.path ?? "") !== "" && !cache.path!.startsWith("/"))
        return "缓存：缓存目录必须是绝对路径，留空表示使用默认目录。";
      const unknownHeader = (cache.ignore_headers ?? []).find(
        (header) =>
          !ignoreHeaderOptions.some(
            (option) => option.toLowerCase() === header.toLowerCase(),
          ),
      );
      if (unknownHeader) return `缓存：不支持忽略响应头「${unknownHeader}」。`;
      // 服务端会先把后缀与 MIME 类型转小写再校验，这里同样按小写比较，
      // 否则 CSS、Application/JSON 这类写法会在页面上被误拦。
      const badExtension = (cache.static_extensions ?? []).find(
        (item) => !extensionPattern.test(item.toLowerCase()),
      );
      if (badExtension)
        return `缓存：静态资源后缀「${badExtension}」无效，应为不含点的字母或数字。`;
    }
    const gzip = settings.gzip;
    if (gzip.enabled) {
      const level = gzip.level ?? 0;
      if (level < 0 || level > 9) return "压缩：压缩档位应在 1 到 9 之间。";
      if ((gzip.min_length ?? "") !== "" && !sizePattern.test(gzip.min_length!))
        return `压缩：最小压缩长度「${gzip.min_length}」无效，应形如 1k。`;
      const badType = (gzip.types ?? []).find(
        (item) => !mimePattern.test(item.toLowerCase()),
      );
      if (badType)
        return `压缩：MIME 类型「${badType}」无效，应形如 application/json。`;
    }
    const lists: Array<[string, string[]]> = [
      ["黑名单", settings.access.deny ?? []],
      ["白名单", settings.access.allow ?? []],
    ];
    for (const [label, entries] of lists) {
      const invalid = entries.find((entry) => !validAccessEntry(entry));
      if (invalid) return `${label}：「${invalid}」不是有效的 IP 地址或网段。`;
    }
    const auth = settings.auth;
    if (auth.enabled) {
      // 已保存账号的密码不在页面中，是否已设置密码取自 has_password。
      const users = authUsers
        .map((user) => ({
          username: user.username.trim(),
          password: user.password,
          has_password: user.has_password,
        }))
        .filter((user) => user.username !== "");
      if (users.length === 0)
        return "认证：启用 HTTP 认证时至少需要一个账号。";
      for (const user of users) {
        if (!usernamePattern.test(user.username))
          return `认证：用户名「${user.username}」无效，只能包含字母、数字和 . _ @ -。`;
        if (!user.password && !user.has_password)
          return `认证：请为账号「${user.username}」设置密码。`;
      }
      const duplicate = users.find(
        (user, index) =>
          users.findIndex((item) => item.username === user.username) !== index,
      );
      if (duplicate) return `认证：用户名「${duplicate.username}」重复。`;
      if ((auth.realm ?? "").includes('"'))
        return "认证：领域名不能包含引号。";
    }
    const webSocket = settings.websocket;
    if (webSocket.enabled) {
      const timeouts: Array<[string, number]> = [
        ["读取超时", webSocket.read_timeout ?? 0],
        ["发送超时", webSocket.send_timeout ?? 0],
      ];
      for (const [label, value] of timeouts) {
        if (value < 0 || value > 86400)
          return `WebSocket：${label}应为 1 到 86400 之间的秒数。`;
      }
    }
    return "";
  }

  // saveSettings 提交整个「代理配置」分区：本机节点执行 nginx -t 并 reload，
  // Agent 节点排队 website.apply；成功后用服务端返回的记录刷新草稿。
  async function saveSettings() {
    if (!website || savingSettings) return;
    const message = validateSettingsDraft();
    settingsNotice = "";
    if (message !== "") {
      settingsError = message;
      return;
    }
    settingsError = "";
    savingSettings = true;
    try {
      const updated = await updateWebsite(
        pathNodeID,
        website.id,
        websiteInputFrom(website, undefined, undefined, settingsPayload()),
      );
      website = updated;
      fillSettings(updated);
      settingsNotice = updated.task_id
        ? "已排队配置下发任务，Agent 受理后应用。"
        : "设置已通过 nginx -t 校验并应用。";
      // 自动生成的配置内容已变化，丢弃配置文件分区的缓存，下次进入时重新读取。
      configView = null;
      configLoadError = "";
    } catch (error) {
      settingsError =
        error instanceof Error ? error.message : "保存代理配置失败。";
    } finally {
      savingSettings = false;
    }
  }

  // purgeCache 清除已保存站点的代理缓存：本机节点立即执行，Agent 节点排队任务。
  async function purgeCache() {
    if (!website || purgingCache) return;
    if (
      !window.confirm(
        `清除 ${website.domain} 的代理缓存？缓存目录内的文件会全部删除。`,
      )
    ) {
      return;
    }
    settingsError = "";
    settingsNotice = "";
    purgingCache = true;
    try {
      const result = await purgeWebsiteCache(pathNodeID, website.id);
      settingsNotice = result.task_id
        ? "已排队清除缓存任务，Agent 受理后执行。"
        : `已删除 ${result.removed} 个缓存文件。`;
    } catch (error) {
      settingsError =
        error instanceof Error ? error.message : "清除缓存失败。";
    } finally {
      purgingCache = false;
    }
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

  // switchPanel 切换「代理配置」的子面板并同步到地址栏 ?panel=。
  function switchPanel(key: SettingsPanel) {
    if (settingsPanel === key) return;
    settingsPanel = key;
    const url = new URL(window.location.href);
    if (key === "cache") url.searchParams.delete("panel");
    else url.searchParams.set("panel", key);
    window.history.replaceState({}, "", url);
  }

  function applyConfigView(view: WebsiteConfig) {
    configView = view;
    configContent = view.content;
    savedContent = view.content;
    configError = "";
    configErrorLine = 0;
    configNotice = "";
  }

  async function loadConfig() {
    configLoadError = "";
    try {
      applyConfigView(await getWebsiteConfig(pathNodeID, pathWebsiteID));
    } catch (error) {
      configLoadError =
        error instanceof ApiError
          ? error.status === 404
            ? "没有找到该网站或节点。"
            : error.status === 0
              ? "无法连接控制中心。请确认服务正在运行后重试。"
              : error.message
          : error instanceof Error
            ? error.message
            : "配置文件接口暂时不可用。";
    }
  }

  async function submitConfig(event: SubmitEvent) {
    event.preventDefault();
    await saveConfig();
  }

  async function saveConfig() {
    if (configView === null || savingConfig) return;
    configError = "";
    configErrorLine = 0;
    configNotice = "";
    savingConfig = true;
    try {
      const view = await saveWebsiteConfig(
        pathNodeID,
        pathWebsiteID,
        configContent,
      );
      applyConfigView(view);
      configNotice = view.task_id
        ? "已排队配置下发任务，Agent 受理后应用。"
        : "配置已通过 nginx -t 校验并应用。";
      // 同步网站状态，顶栏与列表页保持一致。
      if (website) {
        website.state = view.state;
        website.error = view.error;
        website.custom_config = view.custom ? view.content : "";
        // 转发地址随配置内容变化，同步基础配置分区提示中的生效地址。
        website.effective_target_type = view.effective_target_type;
        website.effective_target = view.effective_target;
      }
    } catch (error) {
      configError =
        error instanceof Error ? error.message : "保存配置文件失败。";
      if (error instanceof ApiError) configErrorLine = error.line ?? 0;
    } finally {
      savingConfig = false;
      if (configErrorLine > 0) scrollToConfigError();
    }
  }

  // 恢复自动生成：提交空内容，节点按当前基础配置重新渲染 server 块。
  async function resetConfig() {
    if (configView === null || !configView.custom || savingConfig) return;
    if (
      !window.confirm(
        "恢复为按基础配置自动生成的内容？当前自定义配置将被覆盖。",
      )
    ) {
      return;
    }
    configContent = "";
    await saveConfig();
  }

  // 编辑器行高与样式保持一致，定位出错行时按行数计算滚动位置。
  const configLineHeight = 22;
  function scrollToConfigError() {
    if (configInputEl === null || configErrorLine <= 0) return;
    const line = Math.max(0, configErrorLine - 3);
    configInputEl.scrollTop = line * configLineHeight;
    syncConfigScroll();
  }

  // 着色层与行号列跟随输入框滚动，保证行对齐。
  function syncConfigScroll() {
    if (configInputEl === null) return;
    if (configHighlightEl !== null) {
      configHighlightEl.scrollTop = configInputEl.scrollTop;
      configHighlightEl.scrollLeft = configInputEl.scrollLeft;
    }
    if (configGutterEl !== null) {
      configGutterEl.scrollTop = configInputEl.scrollTop;
    }
  }

  // 转义 HTML，配置内容必须经过转义后才能进入着色层。
  function escapeHTML(value: string): string {
    return value
      .replace(/&/g, "&amp;")
      .replace(/</g, "&lt;")
      .replace(/>/g, "&gt;");
  }

  // 轻量 Nginx 语法着色：区分注释、字符串、变量、行首指令与分隔符，不解析完整语法。
  function highlightNginx(source: string): string {
    return source.split("\n").map(highlightNginxLine).join("\n");
  }

  function highlightNginxLine(line: string): string {
    const directive = /^(\s*)([A-Za-z_][A-Za-z0-9_-]*)/.exec(line);
    if (directive) {
      return (
        escapeHTML(directive[1]) +
        `<span class="tok-directive">${escapeHTML(directive[2])}</span>` +
        scanNginxTokens(line.slice(directive[0].length))
      );
    }
    return scanNginxTokens(line);
  }

  const nginxTokenBreaks = "\"'{};#$";

  function scanNginxTokens(line: string): string {
    let out = "";
    let index = 0;
    while (index < line.length) {
      const char = line[index];
      if (char === "#") {
        out += `<span class="tok-comment">${escapeHTML(line.slice(index))}</span>`;
        break;
      }
      if (char === '"' || char === "'") {
        const end = findStringEnd(line, index);
        out += `<span class="tok-string">${escapeHTML(line.slice(index, end))}</span>`;
        index = end;
        continue;
      }
      if (char === "$") {
        const match = /^\$[A-Za-z_][A-Za-z0-9_]*|^\$\{[^}]*\}/.exec(
          line.slice(index),
        );
        const text = match ? match[0] : "$";
        out += `<span class="tok-var">${escapeHTML(text)}</span>`;
        index += text.length;
        continue;
      }
      if (char === "{" || char === "}" || char === ";") {
        out += `<span class="tok-punct">${char}</span>`;
        index += 1;
        continue;
      }
      let end = index;
      while (end < line.length && !nginxTokenBreaks.includes(line[end])) {
        end += 1;
      }
      out += escapeHTML(line.slice(index, end));
      index = end;
    }
    return out;
  }

  // 返回字符串字面量的结束位置（含引号）；未闭合时到行尾。
  function findStringEnd(line: string, start: number): number {
    const quote = line[start];
    let index = start + 1;
    while (index < line.length) {
      if (line[index] === "\\") {
        index += 2;
        continue;
      }
      if (line[index] === quote) return index + 1;
      index += 1;
    }
    return line.length;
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
      {#if savingConfig || configView === null}
        <button type="button" class="save-button" disabled>
          {savingConfig ? "正在保存…" : "保存并应用"}
        </button>
      {:else}
        <button
          type="button"
          class="save-button"
          onclick={() => void saveConfig()}
        >
          保存并应用
        </button>
      {/if}
    {:else if activeSection === "url-proxy" && website !== null}
      <button
        type="button"
        class="save-button"
        disabled={proxySaving}
        onclick={() => openProxyEditor(-1)}
      >
        ＋ 添加反向代理
      </button>
    {:else if activeSection === "redirect" && website !== null}
      <button
        type="button"
        class="save-button"
        disabled={redirectSaving}
        onclick={() => openRedirectEditor(-1)}
      >
        ＋ 添加重定向
      </button>
    {:else if activeSection === "proxy" && website !== null}
      <button
        type="button"
        class="save-button"
        disabled={savingSettings}
        onclick={() => void saveSettings()}
      >
        {savingSettings ? "正在保存…" : "保存配置"}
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
      <section class="editor-card proxy-card" aria-label="URL 代理">
        <header class="card-heading">
          <h2>代理规则</h2>
          <p>规则按路径匹配，保存后与站点配置一起校验并应用</p>
        </header>

        {#if website.custom_config}
          <p class="custom-config-note" role="note">
            该站点正在使用「配置文件」分区保存的自定义配置；规则会保存到网站记录，
            但在配置文件分区恢复自动生成前不会写入 Nginx。
            <button
              type="button"
              class="link-button"
              onclick={() => switchSection("config")}>前往配置文件</button
            >
          </p>
        {/if}

        <div class="proxy-list">
          <div class="proxy-row proxy-head">
            <span>代理路径</span><span>目标</span><span>备注</span><span>操作</span>
          </div>
          <div class="proxy-row">
            <span class="mono">/</span>
            <span class="mono">{rootProxyTarget || "—"}</span>
            <span>{website.note || "基础配置中的代理目标"}</span>
            <span class="proxy-ops">
              <span class="proxy-badge">基础配置</span>
              <button
                type="button"
                class="link-button"
                onclick={() => switchSection("basic")}>设置</button
              >
            </span>
          </div>
          {#each formProxies as rule, index (index)}
            <div class="proxy-row">
              <span class="mono">{rule.path}</span>
              <span class="mono">{rule.target}</span>
              <span>{rule.note || "—"}</span>
              <span class="proxy-ops">
                <button
                  type="button"
                  class="link-button"
                  disabled={proxySaving}
                  onclick={() => openProxyEditor(index)}>设置</button
                >
                <button
                  type="button"
                  class="danger-link"
                  disabled={proxySaving}
                  onclick={() => void removeProxy(index)}>删除</button
                >
              </span>
            </div>
          {/each}
        </div>

        {#if proxyEditorOpen}
          <div class="proxy-editor">
            <p class="proxy-editor-title">{proxyEditorTitle}</p>
            <div class="proxy-field">
              <label for="proxy-path">代理路径</label>
              <input
                id="proxy-path"
                class="mono"
                placeholder="/api/"
                maxlength="200"
                bind:value={proxyPath}
              />
            </div>
            <div class="proxy-field">
              <label for="proxy-target">目标</label>
              <div class="proxy-target-fields">
                <select
                  id="proxy-target-type"
                  aria-label="代理目标类型"
                  bind:value={proxyTargetType}
                >
                  <option value="url">URL 地址</option>
                  <option value="unix">UNIX Socket</option>
                </select>
                <input
                  id="proxy-target"
                  class="mono"
                  placeholder={proxyTargetPlaceholder}
                  bind:value={proxyTarget}
                />
              </div>
            </div>
            <div class="proxy-field">
              <label for="proxy-note">备注</label>
              <input
                id="proxy-note"
                placeholder="例如 API 服务"
                maxlength="200"
                bind:value={proxyNote}
              />
            </div>
            <div class="proxy-editor-actions">
              <button
                type="button"
                class="cancel-button"
                disabled={proxySaving}
                onclick={closeProxyEditor}>取消</button
              >
              <button
                type="button"
                class="save-button"
                disabled={proxySaving}
                onclick={() => void submitProxyEditor()}
              >
                {proxySaving ? "正在保存…" : "保存规则"}
              </button>
            </div>
          </div>
        {/if}

        <div class="proxy-hint" role="note">
          <strong>路径匹配提示</strong>
          <p>
            路径应以 / 开头；更具体的路径优先匹配。目标支持 HTTP/HTTPS URL 或 UNIX
            Socket。
          </p>
          <p>本机将在 nginx -t 通过后 reload；Agent 节点将创建 website.apply 任务。</p>
        </div>

        {#if formProxies.length === 0}
          <div class="proxy-empty">
            <span>尚未配置其他代理路径</span>
            <button
              type="button"
              class="link-button"
              disabled={proxySaving}
              onclick={() => openProxyEditor(-1)}>＋ 添加规则</button
            >
          </div>
        {/if}

        <p class="proxy-status" role="status" hidden={proxyNotice === ""}>
          {proxyNotice}
        </p>
        <p class="form-error" role="alert" hidden={proxyError === ""}>
          {proxyError}
        </p>
      </section>
    {:else if activeSection === "redirect"}
      <section class="editor-card redirect-card" aria-label="重定向">
        <header class="card-heading">
          <h2>重定向规则</h2>
          <p>源路径精确匹配，保存后与站点配置一起校验并应用</p>
        </header>

        {#if website.custom_config}
          <p class="custom-config-note" role="note">
            该站点正在使用「配置文件」分区保存的自定义配置；规则会保存到网站记录，
            但在配置文件分区恢复自动生成前不会写入 Nginx。
            <button
              type="button"
              class="link-button"
              onclick={() => switchSection("config")}>前往配置文件</button
            >
          </p>
        {/if}

        <div class="redirect-list">
          <div class="redirect-row redirect-head">
            <span>状态</span><span>源</span><span>目标 URL</span><span>模式</span
            ><span>参数</span><span>操作</span>
          </div>
          {#each formRedirects as rule, index (index)}
            <div class="redirect-row">
              <span class="redirect-state">
                <i
                  class="state-dot"
                  class:on={rule.enabled}
                  aria-hidden="true"></i>
                {rule.enabled ? "启用" : "停用"}
              </span>
              <span class="mono">{rule.path}</span>
              <span class="mono">{rule.target}</span>
              <span>{rule.code}</span>
              <span>{rule.preserve_query ? "保留" : "丢弃"}</span>
              <span class="redirect-ops">
                <button
                  type="button"
                  class="link-button"
                  disabled={redirectSaving}
                  onclick={() => openRedirectEditor(index)}>设置</button
                >
                <button
                  type="button"
                  class="danger-link"
                  disabled={redirectSaving}
                  onclick={() => void removeRedirect(index)}>删除</button
                >
              </span>
            </div>
          {/each}
        </div>

        {#if redirectEditorOpen}
          <div class="proxy-editor">
            <p class="proxy-editor-title">{redirectEditorTitle}</p>
            <div class="proxy-field">
              <label for="redirect-path">源路径</label>
              <input
                id="redirect-path"
                class="mono"
                placeholder="/old"
                maxlength="200"
                bind:value={redirectPath}
              />
            </div>
            <div class="proxy-field">
              <label for="redirect-target">目标地址</label>
              <input
                id="redirect-target"
                class="mono"
                placeholder="https://app.example.com/new 或 /new"
                bind:value={redirectTarget}
              />
            </div>
            <div class="proxy-field">
              <label for="redirect-code">模式</label>
              <select id="redirect-code" class="redirect-code" bind:value={redirectCode}>
                <option value={301}>301 永久重定向</option>
                <option value={302}>302 临时重定向</option>
              </select>
            </div>
            <div class="proxy-field">
              <span class="redirect-options-label" id="redirect-options">选项</span>
              <div class="redirect-checks" role="group" aria-labelledby="redirect-options">
                <label class="log-toggle">
                  <input type="checkbox" bind:checked={redirectPreserveQuery} />
                  <span>保留 URI 参数</span>
                </label>
                <label class="log-toggle">
                  <input type="checkbox" bind:checked={redirectEnabled} />
                  <span>启用该规则</span>
                </label>
              </div>
            </div>
            <div class="proxy-editor-actions">
              <button
                type="button"
                class="cancel-button"
                disabled={redirectSaving}
                onclick={closeRedirectEditor}>取消</button
              >
              <button
                type="button"
                class="save-button"
                disabled={redirectSaving}
                onclick={() => void submitRedirectEditor()}
              >
                {redirectSaving ? "正在保存…" : "保存规则"}
              </button>
            </div>
          </div>
        {/if}

        <div class="proxy-hint" role="note">
          <strong>重定向说明</strong>
          <p>
            301 用于永久迁移，302 用于临时跳转；「保留 URI
            参数」会把原始查询字符串带到目标地址。
          </p>
          <p>
            源路径按精确匹配生效；目标支持 http/https
            完整地址或以 / 开头的站内路径。规则应用前执行 nginx
            -t；失败时保留原配置并显示错误。
          </p>
        </div>

        {#if formRedirects.length === 0}
          <div class="proxy-empty">
            <span>尚未配置重定向规则</span>
            <button
              type="button"
              class="link-button"
              disabled={redirectSaving}
              onclick={() => openRedirectEditor(-1)}>＋ 添加规则</button
            >
          </div>
        {/if}

        <p class="proxy-status" role="status" hidden={redirectNotice === ""}>
          {redirectNotice}
        </p>
        <p class="form-error" role="alert" hidden={redirectError === ""}>
          {redirectError}
        </p>
      </section>
    {:else if activeSection === "proxy"}
      <section class="editor-card settings-card" aria-label="代理配置">
        <header class="card-heading">
          <h2>{settingsPanelMeta.title}</h2>
          <p>{settingsPanelMeta.desc}</p>
        </header>

        {#if website.custom_config}
          <p class="custom-config-note" role="note">
            该站点正在使用「配置文件」分区保存的自定义配置；设置会保存到网站记录，
            但在配置文件分区恢复自动生成前不会写入 Nginx。
            <button
              type="button"
              class="link-button"
              onclick={() => switchSection("config")}>前往配置文件</button
            >
          </p>
        {/if}

        <div class="settings-tabs" role="tablist" aria-label="代理配置子面板">
          {#each settingsPanels as panel (panel.key)}
            <button
              type="button"
              role="tab"
              class="settings-tab"
              class:active={settingsPanel === panel.key}
              aria-selected={settingsPanel === panel.key}
              aria-controls="settings-panel-{panel.key}"
              onclick={() => switchPanel(panel.key)}>{panel.label}</button
            >
          {/each}
        </div>

        {#if settingsPanel === "cache"}
          <div
            class="settings-panel"
            id="settings-panel-cache"
            role="tabpanel"
            aria-label="缓存"
          >
            <div class="settings-field">
              <span class="settings-label" id="cache-enabled-label">缓存开关</span>
              <div class="settings-control">
                <div class="settings-switch">
                  <button
                    type="button"
                    class="switch"
                    class:on={settingsDraft.cacheEnabled}
                    role="switch"
                    aria-checked={settingsDraft.cacheEnabled}
                    aria-labelledby="cache-enabled-label"
                    onclick={() =>
                      (settingsDraft.cacheEnabled = !settingsDraft.cacheEnabled)}
                  >
                    <span class="knob"></span>
                  </button>
                  <span class="enabled-label"
                    >{settingsDraft.cacheEnabled ? "已开启" : "已关闭"}</span
                  >
                  <button
                    type="button"
                    class="ghost-button"
                    disabled={!savedCacheEnabled || purgingCache}
                    title={savedCacheEnabled
                      ? "删除缓存目录内的全部文件"
                      : "该站点尚未保存并启用代理缓存"}
                    onclick={() => void purgeCache()}
                  >
                    {purgingCache ? "正在清除…" : "清除缓存"}
                  </button>
                </div>
                <small
                  >关闭时不渲染任何缓存指令。清除缓存作用于已保存的缓存目录，保留目录本身。</small
                >
              </div>
            </div>

            <div class="settings-field">
              <label for="cache-key">缓存键</label>
              <div class="settings-control">
                <input
                  id="cache-key"
                  class="mono"
                  placeholder={cacheKeyPlaceholder}
                  disabled={!settingsDraft.cacheEnabled}
                  bind:value={settingsDraft.cacheKey}
                />
                <small>只能使用普通字符和 $变量；留空表示使用默认缓存键。</small>
              </div>
            </div>

            <div class="settings-field">
              <span class="settings-label">缓存容量</span>
              <div class="settings-control">
                <div class="settings-grid">
                  <div class="settings-cell">
                    <label for="cache-zone-size">共享内存</label>
                    <input
                      id="cache-zone-size"
                      class="mono"
                      placeholder={cacheZonePlaceholder}
                      disabled={!settingsDraft.cacheEnabled}
                      bind:value={settingsDraft.cacheZoneSize}
                    />
                  </div>
                  <div class="settings-cell">
                    <label for="cache-max-size">磁盘上限</label>
                    <input
                      id="cache-max-size"
                      class="mono"
                      placeholder={cacheMaxPlaceholder}
                      disabled={!settingsDraft.cacheEnabled}
                      bind:value={settingsDraft.cacheMaxSize}
                    />
                  </div>
                </div>
                <small>写法形如 10m、1g；超出磁盘上限后按 LRU 淘汰最久未使用的缓存。</small>
              </div>
            </div>

            <div class="settings-field">
              <span class="settings-label">过期策略</span>
              <div class="settings-control">
                <div class="settings-grid">
                  <div class="settings-cell">
                    <label for="cache-inactive">闲置过期</label>
                    <input
                      id="cache-inactive"
                      class="mono"
                      placeholder={cacheInactivePlaceholder}
                      disabled={!settingsDraft.cacheEnabled}
                      bind:value={settingsDraft.cacheInactive}
                    />
                  </div>
                  <div class="settings-cell">
                    <label for="cache-valid">缓存时长</label>
                    <input
                      id="cache-valid"
                      class="mono"
                      placeholder={cacheValidPlaceholder}
                      disabled={!settingsDraft.cacheEnabled}
                      bind:value={settingsDraft.cacheValid}
                    />
                  </div>
                </div>
                <small
                  >缓存时长留空表示只缓存上游明确允许缓存的响应（200、301、302）。</small
                >
              </div>
            </div>

            <div class="settings-field">
              <label for="cache-path">缓存目录</label>
              <div class="settings-control">
                <input
                  id="cache-path"
                  class="mono"
                  placeholder={cachePathPlaceholder}
                  disabled={!settingsDraft.cacheEnabled}
                  bind:value={settingsDraft.cachePath}
                />
                <small
                  >留空使用 Nginx prefix 下按域名派生的目录；填写时必须是节点上的绝对路径。</small
                >
              </div>
            </div>

            <div class="settings-field">
              <label for="cache-ignore-headers">忽略响应头</label>
              <div class="settings-control">
                <input
                  id="cache-ignore-headers"
                  class="mono"
                  placeholder={cacheIgnorePlaceholder}
                  disabled={!settingsDraft.cacheEnabled}
                  bind:value={cacheIgnoreHeaders}
                />
                <small
                  >用 | 分隔，最多 16 个。可选值：X-Accel-Redirect、X-Accel-Expires、X-Accel-Limit-Rate、X-Accel-Buffering、X-Accel-Charset、Expires、Cache-Control、Set-Cookie、Vary。</small
                >
              </div>
            </div>

            <div class="settings-field">
              <span class="settings-label">静态资源</span>
              <div class="settings-control">
                <input
                  id="cache-static-extensions"
                  class="mono"
                  placeholder={cacheExtensionsPlaceholder}
                  disabled={!settingsDraft.cacheEnabled}
                  aria-label="静态资源后缀"
                  bind:value={cacheStaticExtensions}
                />
                <div class="settings-grid settings-grid-tight">
                  <div class="settings-cell">
                    <label for="cache-static-expires">浏览器缓存</label>
                    <input
                      id="cache-static-expires"
                      class="mono"
                      placeholder={cacheExpiresPlaceholder}
                      disabled={!settingsDraft.cacheEnabled}
                      bind:value={settingsDraft.cacheStaticExpires}
                    />
                  </div>
                </div>
                <small
                  >后缀不含点，用 | 分隔；非空时生成一个按扩展名匹配的 location 并下发 expires。</small
                >
              </div>
            </div>

            <div class="settings-warning" role="note">
              <strong>安全提示</strong>
              <p>开启缓存前请确认上游不会返回用户私密数据；缓存内容对所有命中同一缓存键的请求可见。</p>
            </div>
          </div>
        {:else if settingsPanel === "gzip"}
          <div
            class="settings-panel"
            id="settings-panel-gzip"
            role="tabpanel"
            aria-label="内容压缩"
          >
            <div class="settings-field">
              <span class="settings-label" id="gzip-enabled-label">压缩开关</span>
              <div class="settings-control">
                <div class="settings-switch">
                  <button
                    type="button"
                    class="switch"
                    class:on={settingsDraft.gzipEnabled}
                    role="switch"
                    aria-checked={settingsDraft.gzipEnabled}
                    aria-labelledby="gzip-enabled-label"
                    onclick={() =>
                      (settingsDraft.gzipEnabled = !settingsDraft.gzipEnabled)}
                  >
                    <span class="knob"></span>
                  </button>
                  <span class="enabled-label"
                    >{settingsDraft.gzipEnabled ? "已开启" : "已关闭"}</span
                  >
                </div>
                <small>只压缩代理响应（gzip_proxied any）；text/html 由 Nginx 始终压缩。</small>
              </div>
            </div>

            <div class="settings-field">
              <span class="settings-label">压缩参数</span>
              <div class="settings-control">
                <div class="settings-grid">
                  <div class="settings-cell">
                    <label for="gzip-level">压缩档位</label>
                    <select
                      id="gzip-level"
                      disabled={!settingsDraft.gzipEnabled}
                      bind:value={settingsDraft.gzipLevel}
                    >
                      {#each [1, 2, 3, 4, 5, 6, 7, 8, 9] as level (level)}
                        <option value={level}>{level}</option>
                      {/each}
                    </select>
                  </div>
                  <div class="settings-cell">
                    <label for="gzip-min-length">最小长度</label>
                    <input
                      id="gzip-min-length"
                      class="mono"
                      placeholder={gzipMinLengthPlaceholder}
                      disabled={!settingsDraft.gzipEnabled}
                      bind:value={settingsDraft.gzipMinLength}
                    />
                  </div>
                </div>
                <small>档位 1 最快、9 压缩比最高；最小长度留空使用默认的 1k，短于该长度的响应不压缩。</small>
              </div>
            </div>

            <div class="settings-field">
              <label for="gzip-types">MIME 类型</label>
              <div class="settings-control">
                <textarea
                  id="gzip-types"
                  class="settings-textarea"
                  rows="6"
                  placeholder={gzipTypesPlaceholder}
                  disabled={!settingsDraft.gzipEnabled}
                  bind:value={gzipTypes}
                ></textarea>
                <small>每行一个，最多 64 个；留空使用默认列表：text/css、text/plain、text/xml、application/javascript、application/json、application/xml、image/svg+xml。</small>
              </div>
            </div>
          </div>
        {:else if settingsPanel === "deny" || settingsPanel === "allow"}
          <div
            class="settings-panel"
            id="settings-panel-{settingsPanel}"
            role="tabpanel"
            aria-label={settingsPanelMeta.title}
          >
            <div class="settings-field settings-field-top">
              <label for="access-deny">拒绝访问</label>
              <div class="settings-control">
                <textarea
                  id="access-deny"
                  class="settings-textarea"
                  rows="6"
                  placeholder={accessDenyPlaceholder}
                  bind:value={accessDeny}
                ></textarea>
                <small>每行一个 IP 地址或网段（如 203.0.113.7、198.51.100.0/24），最多 128 条。</small>
              </div>
            </div>

            <div class="settings-field settings-field-top">
              <label for="access-allow">允许访问</label>
              <div class="settings-control">
                <textarea
                  id="access-allow"
                  class="settings-textarea"
                  rows="6"
                  placeholder="192.0.2.0/24&#10;2001:db8::/32"
                  bind:value={accessAllow}
                ></textarea>
                <small>非空时在规则末尾追加 deny all，只有列出的地址可以访问。</small>
              </div>
            </div>

            <div class="settings-warning" role="note">
              <strong>匹配顺序</strong>
              <p>deny 规则先于 allow 规则渲染；Nginx 按书写顺序匹配，先命中先生效。</p>
            </div>
          </div>
        {:else if settingsPanel === "auth"}
          <div
            class="settings-panel"
            id="settings-panel-auth"
            role="tabpanel"
            aria-label="HTTP 认证"
          >
            <div class="settings-field">
              <span class="settings-label" id="auth-enabled-label">认证开关</span>
              <div class="settings-control">
                <div class="settings-switch">
                  <button
                    type="button"
                    class="switch"
                    class:on={settingsDraft.authEnabled}
                    role="switch"
                    aria-checked={settingsDraft.authEnabled}
                    aria-labelledby="auth-enabled-label"
                    onclick={() =>
                      (settingsDraft.authEnabled = !settingsDraft.authEnabled)}
                  >
                    <span class="knob"></span>
                  </button>
                  <span class="enabled-label"
                    >{settingsDraft.authEnabled ? "已开启" : "已关闭"}</span
                  >
                </div>
                <small
                  >密码文件由节点在应用配置时写入：<span class="mono">{authFileName}</span>。页面不保存明文密码，服务端哈希后丢弃。</small
                >
              </div>
            </div>

            <div class="settings-field">
              <label for="auth-realm">领域名</label>
              <div class="settings-control">
                <input
                  id="auth-realm"
                  placeholder="Restricted"
                  disabled={!settingsDraft.authEnabled}
                  bind:value={settingsDraft.authRealm}
                />
                <small>浏览器认证弹窗显示的提示文字；留空使用默认值，不能包含引号。</small>
              </div>
            </div>

            <div class="settings-field settings-field-top">
              <span class="settings-label">认证账号</span>
              <div class="settings-control">
                <div class="settings-users">
                  {#each authUsers as user, index (index)}
                    <div class="settings-user-row">
                      <div class="settings-user-head">
                        <span>账号 {index + 1}</span>
                        <button
                          type="button"
                          class="danger-link"
                          disabled={!settingsDraft.authEnabled}
                          onclick={() => removeAuthUser(index)}>移除</button
                        >
                      </div>
                      <div class="settings-grid">
                        <div class="settings-cell">
                          <label for="auth-username-{index}">用户名</label>
                          <input
                            id="auth-username-{index}"
                            placeholder="ops"
                            disabled={!settingsDraft.authEnabled}
                            bind:value={user.username}
                          />
                        </div>
                        <div class="settings-cell">
                          <label for="auth-password-{index}">密码</label>
                          <input
                            id="auth-password-{index}"
                            type="password"
                            autocomplete="new-password"
                            placeholder={user.has_password
                              ? "已设置密码，留空表示不修改"
                              : "输入新密码"}
                            disabled={!settingsDraft.authEnabled}
                            bind:value={user.password}
                          />
                        </div>
                      </div>
                    </div>
                  {/each}
                  {#if authUsers.length === 0}
                    <div class="settings-empty">尚未添加认证账号</div>
                  {/if}
                </div>
                <button
                  type="button"
                  class="link-button"
                  disabled={!settingsDraft.authEnabled || savingSettings}
                  onclick={addAuthUser}>＋ 添加账号</button
                >
                <small>用户名只能包含字母、数字和 . _ @ -，最多 32 个账号且不能重复。</small>
              </div>
            </div>
          </div>
        {:else}
          <div
            class="settings-panel"
            id="settings-panel-websocket"
            role="tabpanel"
            aria-label="WebSocket"
          >
            <div class="settings-field">
              <span class="settings-label" id="websocket-enabled-label"
                >WebSocket 支持</span
              >
              <div class="settings-control">
                <div class="settings-switch">
                  <button
                    type="button"
                    class="switch"
                    class:on={settingsDraft.webSocketEnabled}
                    role="switch"
                    aria-checked={settingsDraft.webSocketEnabled}
                    aria-labelledby="websocket-enabled-label"
                    onclick={() =>
                      (settingsDraft.webSocketEnabled =
                        !settingsDraft.webSocketEnabled)}
                  >
                    <span class="knob"></span>
                  </button>
                  <span class="enabled-label"
                    >{settingsDraft.webSocketEnabled ? "已开启" : "已关闭"}</span
                  >
                </div>
                <small
                  >开启后为每个代理 location 附加 Upgrade / Connection
                  头，并把 HTTP 版本提升到 1.1。</small
                >
              </div>
            </div>

            <div class="settings-field">
              <span class="settings-label">连接超时</span>
              <div class="settings-control">
                <div class="settings-grid">
                  <div class="settings-cell">
                    <label for="websocket-read-timeout">读取超时（秒）</label>
                    <input
                      id="websocket-read-timeout"
                      type="number"
                      min="0"
                      max="86400"
                      placeholder={webSocketTimeoutPlaceholder}
                      disabled={!settingsDraft.webSocketEnabled}
                      bind:value={settingsDraft.webSocketReadTimeout}
                    />
                  </div>
                  <div class="settings-cell">
                    <label for="websocket-send-timeout">发送超时（秒）</label>
                    <input
                      id="websocket-send-timeout"
                      type="number"
                      min="0"
                      max="86400"
                      placeholder={webSocketTimeoutPlaceholder}
                      disabled={!settingsDraft.webSocketEnabled}
                      bind:value={settingsDraft.webSocketSendTimeout}
                    />
                  </div>
                </div>
                <small
                  >填 0 表示使用默认值 {webSocketTimeoutPlaceholder}
                  秒；取值范围 0 到 86400，空闲超过该时长的连接会被断开。</small
                >
              </div>
            </div>
          </div>
        {/if}

        <div class="proxy-hint" role="note">
          <strong>应用方式</strong>
          <p>
            设置随站点配置一起校验并应用：字段留空时使用默认值，关闭的能力不产生任何指令。
          </p>
          <p>
            {#if remoteAgent}
              Agent 节点：保存后排队 website.apply，由 Agent 在本机执行 nginx -t 并
              reload；写入缓存目录与密码文件需要 Agent 以 root 运行。
            {:else}
              本机节点：nginx -t 通过后 reload；失败时保留原配置并显示错误位置。
            {/if}
            {#if website && !website.enabled}
              站点已停用：保存的设置暂不写入 Nginx，重新启用后才会应用与校验。
            {/if}
          </p>
        </div>

        <p class="proxy-status" role="status" hidden={settingsNotice === ""}>
          {settingsNotice}
        </p>
        <p class="form-error" role="alert" hidden={settingsError === ""}>
          {settingsError}
        </p>
      </section>
    {:else}
      <form onsubmit={submitConfig}>
        <section class="editor-card config-card" aria-label="站点配置文件">
          <header class="config-heading">
            <h2>Nginx 配置</h2>
            <p class="config-source">
              <span
                class="source-dot"
                class:ok={configView?.source === "file"}
                aria-hidden="true"
              ></span>
              <span>{configSourceLabel}</span>
              <span class="config-path">{configView?.path || "…"}</span>
            </p>
          </header>

          <div class="config-note" role="note">
            <p>
              可直接修改完整配置；保存时先执行 nginx -t，校验通过后
              reload，失败时保留当前内容。
            </p>
            <p class="config-note-sub">
              {#if remoteAgent}
                Agent 节点：保存后排队 website.apply，由 Agent
                在本机校验并应用，失败时站点标记异常并保留原配置。
              {:else}
                本机节点：nginx -t 通过后
                reload；失败时保留原配置并显示错误位置。
              {/if}
              {#if website && !website.enabled}
                站点已停用：保存的内容暂不写入 Nginx，重新启用后才会应用与校验。
              {/if}
            </p>
          </div>

          {#if configLoadError !== ""}
            <div class="error" role="alert">
              {configLoadError}
              <button
                type="button"
                class="retry-button"
                onclick={() => void loadConfig()}>重试</button
              >
            </div>
          {:else if configView === null}
            <p class="loading">正在读取配置文件…</p>
          {:else}
            <div class="code-editor">
              <div
                class="code-gutter"
                bind:this={configGutterEl}
                aria-hidden="true"
              >
                {#each configLineNumbers as number, index (index)}
                  <span
                    class="gutter-line"
                    class:has-error={configErrorLine === index + 1}
                    >{number}</span
                  >
                {/each}
              </div>
              <div
                class="code-area"
                style="--code-area-height: {configAreaHeight}px"
              >
                <pre
                  class="code-highlight"
                  bind:this={configHighlightEl}
                  aria-hidden="true">{@html highlightedConfig}</pre>
                <textarea
                  class="code-input"
                  bind:this={configInputEl}
                  bind:value={configContent}
                  spellcheck="false"
                  wrap="off"
                  aria-label="Nginx 配置内容"
                  onscroll={syncConfigScroll}></textarea>
              </div>
            </div>

            <div class="config-footer">
              <p class="config-status" role="status">
                {#if configError !== ""}
                  <span class="status-dot danger" aria-hidden="true"></span>
                  <span>
                    {#if configErrorLine > 0}第 {configErrorLine} 行：{/if}{configError}
                  </span>
                {:else if configDirty}
                  <span class="status-dot warn" aria-hidden="true"></span>
                  <span>修改未保存 · 保存前将校验配置并显示错误位置</span>
                {:else if configNotice !== ""}
                  <span class="status-dot ok" aria-hidden="true"></span>
                  <span>{configNotice}</span>
                {:else}
                  <span class="status-dot ok" aria-hidden="true"></span>
                  <span>内容与节点一致</span>
                {/if}
              </p>
              <div class="config-actions">
                {#if configView.custom}
                  <button
                    type="button"
                    class="reset-button"
                    disabled={savingConfig}
                    onclick={() => void resetConfig()}>恢复自动生成</button
                  >
                {/if}
                <button
                  type="submit"
                  class="save-button"
                  disabled={savingConfig}
                >
                  {savingConfig ? "正在保存…" : "保存并应用配置"}</button
                >
              </div>
            </div>
          {/if}
        </section>
      </form>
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

  .proxy-card { padding: 26px 32px; }
  .proxy-list { margin-top: 20px; }
  .proxy-row { display: grid; grid-template-columns: minmax(120px, 220px) minmax(180px, 1.2fr) minmax(120px, 1fr) 150px; align-items: center; gap: 14px; min-height: 56px; padding: 0 14px; border-bottom: 1px solid #ecf1ef; color: #526963; font-size: 12px; }
  .proxy-row .mono { color: #1c302e; font-family: ui-monospace, SFMono-Regular, Consolas, monospace; overflow-wrap: anywhere; }
  .proxy-head { min-height: 44px; border: 0; border-radius: 7px; background: #f4f8f6; color: #82928f; font-size: 11px; }
  .proxy-ops { display: flex; align-items: center; gap: 12px; }
  .proxy-badge { padding: 3px 8px; border-radius: 6px; background: #e8efec; color: #82928f; font-size: 9px; white-space: nowrap; }
  .link-button:disabled, .danger-link:disabled { opacity: 0.55; cursor: not-allowed; }
  .proxy-editor { margin-top: 20px; padding: 18px 20px; border: 1px solid #dceee6; border-radius: 8px; background: #f7fbf9; }
  .proxy-editor-title { margin: 0 0 14px; color: #385e52; font-size: 12px; font-weight: 600; }
  .proxy-field { display: grid; grid-template-columns: 110px minmax(0, 1fr); align-items: center; gap: 12px; margin-bottom: 12px; }
  .proxy-field label { color: #38534c; font-size: 12px; font-weight: 600; }
  .proxy-field input, .proxy-field select { width: 100%; padding: 10px 11px; border: 1px solid #d2ded8; border-radius: 7px; background: #fafcfa; color: inherit; font: inherit; font-size: 12px; }
  .proxy-field input.mono { font-family: ui-monospace, SFMono-Regular, Consolas, monospace; }
  .proxy-field input:focus, .proxy-field select:focus { outline: 1px solid #76a769; border-color: #76a769; }
  .proxy-target-fields { display: grid; grid-template-columns: 130px minmax(0, 1fr); gap: 8px; }
  .proxy-editor-actions { display: flex; justify-content: flex-end; gap: 10px; margin-top: 16px; }
  .proxy-hint { margin-top: 20px; padding: 14px 18px; border: 1px solid #dceee6; border-radius: 8px; background: #f1f8f5; }
  .proxy-hint strong { color: #385e52; font-size: 12px; }
  .proxy-hint p { margin: 8px 0 0; color: #82928f; font-size: 12px; line-height: 1.6; }
  .proxy-empty { display: flex; align-items: center; justify-content: space-between; gap: 12px; margin-top: 16px; padding: 16px 18px; border: 1px solid #e2ebe7; border-radius: 8px; background: #fafcfa; color: #82928f; font-size: 12px; }
  .proxy-status { margin: 16px 0 0; color: #228365; font-size: 12px; }
  @media (max-width: 760px) { .proxy-card { padding: 18px; } .proxy-row { grid-template-columns: minmax(90px, 1fr) 120px; gap: 6px; padding: 8px 10px; } .proxy-row > :nth-child(3) { display: none; } .proxy-head > :nth-child(3) { display: none; } .proxy-field { grid-template-columns: 1fr; gap: 6px; } }

  .redirect-card { padding: 26px 32px; }
  .redirect-list { margin-top: 20px; }
  .redirect-row { display: grid; grid-template-columns: 90px minmax(90px, 0.9fr) minmax(180px, 1.5fr) 56px 56px 110px; align-items: center; gap: 14px; min-height: 56px; padding: 0 14px; border-bottom: 1px solid #ecf1ef; color: #526963; font-size: 12px; }
  .redirect-row .mono { color: #1c302e; font-family: ui-monospace, SFMono-Regular, Consolas, monospace; overflow-wrap: anywhere; }
  .redirect-head { min-height: 44px; border: 0; border-radius: 7px; background: #f4f8f6; color: #82928f; font-size: 11px; }
  .redirect-state { display: inline-flex; align-items: center; gap: 7px; white-space: nowrap; }
  .state-dot { width: 8px; height: 8px; flex: none; border-radius: 50%; background: #c6d2ce; }
  .state-dot.on { background: #27b98f; }
  .redirect-ops { display: flex; align-items: center; gap: 12px; }
  .redirect-code { max-width: 240px; }
  .redirect-options-label { color: #38534c; font-size: 12px; font-weight: 600; }
  .redirect-checks { display: flex; flex-wrap: wrap; gap: 0 22px; }
  @media (max-width: 760px) { .redirect-card { padding: 18px; } .redirect-row { grid-template-columns: minmax(80px, 0.9fr) minmax(120px, 1.4fr) 110px; gap: 6px; padding: 8px 10px; } .redirect-row > :nth-child(1), .redirect-row > :nth-child(4), .redirect-row > :nth-child(5) { display: none; } }

  /* 「代理配置」分区：子面板标签 + 统一的字段行布局。 */
  .settings-card { padding: 26px 32px; }
  .settings-tabs { display: flex; flex-wrap: wrap; gap: 4px; margin-top: 20px; padding: 4px; border-radius: 8px; background: #f4f8f6; }
  .settings-tab { padding: 7px 15px; border: 0; border-radius: 6px; background: transparent; color: #527168; font: inherit; font-size: 11px; white-space: nowrap; cursor: pointer; }
  .settings-tab.active { background: #228365; color: #f2fbf8; font-weight: 600; box-shadow: inset 0 -2px 0 #27b98f; }
  .settings-panel { margin-top: 22px; }
  .settings-field { display: grid; grid-template-columns: 150px minmax(0, 1fr); align-items: start; gap: 16px; margin-top: 20px; }
  .settings-field:first-child { margin-top: 0; }
  .settings-field-top { align-items: start; }
  .settings-field > label, .settings-label { padding-top: 9px; color: #38534c; font-size: 13px; font-weight: 600; }
  .settings-control { min-width: 0; }
  .settings-control small { display: block; margin-top: 7px; color: #82928f; font-size: 11px; line-height: 1.6; }
  .settings-control input, .settings-control select, .settings-control textarea { width: 100%; padding: 10px 11px; border: 1px solid #d2ded8; border-radius: 7px; background: #fafcfa; color: inherit; font: inherit; font-size: 12px; }
  .settings-control input:disabled, .settings-control select:disabled, .settings-control textarea:disabled { opacity: 0.55; cursor: not-allowed; }
  .settings-control .mono, .settings-control input.mono { font-family: ui-monospace, SFMono-Regular, Consolas, monospace; }
  .settings-control input:focus, .settings-control select:focus, .settings-control textarea:focus { border-color: #54d6b0; outline: none; background: #fff; }
  .settings-textarea { resize: vertical; line-height: 1.7; font-family: ui-monospace, SFMono-Regular, Consolas, monospace; }
  .settings-switch { display: flex; align-items: center; gap: 12px; flex-wrap: wrap; }
  .settings-grid { display: grid; grid-template-columns: repeat(auto-fit, minmax(160px, 1fr)); gap: 12px; }
  .settings-grid-tight { max-width: 240px; margin-top: 12px; }
  .settings-cell label { display: block; margin-bottom: 6px; color: #82928f; font-size: 10px; font-weight: 500; }
  .settings-users { display: flex; flex-direction: column; gap: 12px; }
  .settings-user-row { padding: 14px 16px; border: 1px solid #e2ebe7; border-radius: 8px; background: #fafcfa; }
  .settings-user-head { display: flex; align-items: center; justify-content: space-between; gap: 12px; margin-bottom: 10px; color: #527168; font-size: 11px; font-weight: 600; }
  .settings-empty { padding: 16px 18px; border: 1px dashed #dce6e1; border-radius: 8px; background: #fafcfa; color: #82928f; font-size: 12px; }
  .settings-warning { margin-top: 22px; padding: 14px 18px; border: 1px solid #f2dfc0; border-radius: 8px; background: #fff8eb; }
  .settings-warning strong { color: #a36c1b; font-size: 12px; }
  .settings-warning p { margin: 8px 0 0; color: #8a6a33; font-size: 12px; line-height: 1.6; }
  .ghost-button { padding: 6px 14px; border: 1px solid #cfe0d8; border-radius: 7px; background: #fff; color: #38534c; font: inherit; font-size: 11px; cursor: pointer; }
  .ghost-button:disabled { opacity: 0.55; cursor: not-allowed; }
  @media (max-width: 760px) { .settings-card { padding: 18px; } .settings-field { grid-template-columns: minmax(0, 1fr); gap: 8px; } .settings-field > label, .settings-label { padding-top: 0; } }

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

  .config-heading {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 12px;
    padding: 12px 16px;
    border-bottom: 1px solid var(--line);
    border-radius: 11px 11px 0 0;
    background: #f4f8f6;
  }

  .config-heading h2 {
    margin: 0;
    color: #228365;
    font-size: 12px;
  }

  .config-source {
    display: flex;
    align-items: center;
    gap: 6px;
    margin: 0;
    color: #228365;
    font-size: 11px;
    min-width: 0;
  }

  .source-dot {
    width: 6px;
    height: 6px;
    flex: none;
    border-radius: 50%;
    background: #9fb2ac;
  }

  .source-dot.ok {
    background: #27b98f;
  }

  .config-path {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
    font-family: ui-monospace, SFMono-Regular, Consolas, monospace;
  }

  .config-note {
    margin: 16px 0 0;
    padding: 11px 13px;
    border: 1px solid #dceee6;
    border-radius: 8px;
    background: #f1f8f5;
  }

  .config-note p {
    margin: 0;
    color: #385e52;
    font-size: 11px;
    font-weight: 600;
    line-height: 1.6;
  }

  .config-note .config-note-sub {
    margin-top: 3px;
    color: #71817c;
    font-weight: 400;
    font-size: 10px;
  }

  /* 编辑器主体：深色代码区 + 行号列，行高与字体必须完全一致才能对齐。 */
  .code-editor {
    display: grid;
    grid-template-columns: 58px minmax(0, 1fr);
    margin: 16px 0 0;
    border: 1px solid #54d6b0;
    border-radius: 8px;
    background: #182b2a;
    overflow: hidden;
  }

  .code-gutter {
    padding: 12px 0 12px 14px;
    background: #203936;
    overflow: hidden;
    color: #66827a;
    font-family: ui-monospace, SFMono-Regular, Consolas, monospace;
    font-size: 12px;
    line-height: 22px;
    text-align: right;
    user-select: none;
  }

  .gutter-line {
    display: block;
    padding-right: 10px;
    font-variant-numeric: tabular-nums;
  }

  .gutter-line.has-error {
    color: #ff9c93;
    font-weight: 700;
  }

  .code-area {
    position: relative;
    min-width: 0;
    /* 高度由内容行数决定（组件内联设置 --code-area-height），窄屏回退到较小的最小值。 */
    height: max(var(--code-area-height, 382px), 320px);
  }

  .code-highlight,
  .code-input {
    position: absolute;
    inset: 0;
    margin: 0;
    padding: 12px 14px;
    border: 0;
    font-family: ui-monospace, SFMono-Regular, Consolas, monospace;
    font-size: 12px;
    line-height: 22px;
    white-space: pre;
    word-break: normal;
    overflow: auto;
    tab-size: 4;
  }

  .code-highlight {
    overflow: hidden;
    color: #d6e8e2;
    pointer-events: none;
  }

  .code-input {
    background: transparent;
    color: transparent;
    caret-color: #54d6b0;
    resize: none;
    outline: none;
  }

  .code-input::selection {
    background: rgba(84, 214, 176, 0.25);
  }

  :global(.code-highlight .tok-comment) {
    color: #66827a;
  }

  :global(.code-highlight .tok-string) {
    color: #e8c88a;
  }

  :global(.code-highlight .tok-var) {
    color: #b4e9d8;
  }

  :global(.code-highlight .tok-directive) {
    color: #b4e9d8;
    font-weight: 600;
  }

  :global(.code-highlight .tok-punct) {
    color: #8fb6ab;
  }

  .config-footer {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 14px;
    margin-top: 14px;
  }

  .config-status {
    display: flex;
    align-items: center;
    gap: 8px;
    margin: 0;
    padding: 11px 13px;
    border: 1px solid #dde8e3;
    border-radius: 7px;
    background: #fafcfa;
    color: #806b4c;
    font-size: 11px;
    min-width: 0;
  }

  .status-dot {
    width: 8px;
    height: 8px;
    flex: none;
    border-radius: 50%;
    background: #e6a63a;
  }

  .status-dot.ok {
    background: #27b98f;
  }

  .status-dot.danger {
    background: #d96c5c;
  }

  .config-status span:last-child {
    overflow-wrap: anywhere;
  }

  .config-actions {
    display: flex;
    gap: 10px;
    flex: none;
  }

  .reset-button {
    padding: 9px 16px;
    border: 1px solid #d2ded8;
    border-radius: 7px;
    background: var(--surface, #fff);
    color: #526662;
    font: inherit;
    font-size: 12px;
    cursor: pointer;
  }

  .reset-button:disabled {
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

  :global(html[data-theme="dark"]) .proxy-row {
    border-color: #2c3a36;
    color: #9aaba5;
  }

  :global(html[data-theme="dark"]) .proxy-row .mono {
    color: #e1ece8;
  }

  :global(html[data-theme="dark"]) .proxy-head {
    background: #20352d;
    color: #9aaba5;
  }

  :global(html[data-theme="dark"]) .proxy-badge {
    background: #2c3a36;
    color: #9aaba5;
  }

  :global(html[data-theme="dark"]) .proxy-editor {
    background: #16211e;
    border-color: #315747;
  }

  :global(html[data-theme="dark"]) .proxy-editor-title,
  :global(html[data-theme="dark"]) .proxy-field label {
    color: #c7d5d0;
  }

  :global(html[data-theme="dark"]) .proxy-field input,
  :global(html[data-theme="dark"]) .proxy-field select {
    background: #14201d;
    border-color: #33423d;
    color: #e1ece8;
  }

  :global(html[data-theme="dark"]) .proxy-hint {
    background: #20352d;
    border-color: #315747;
  }

  :global(html[data-theme="dark"]) .proxy-hint strong {
    color: #9ce1c2;
  }

  :global(html[data-theme="dark"]) .proxy-empty {
    background: #1a2522;
    border-color: #33423d;
    color: #9aaba5;
  }

  :global(html[data-theme="dark"]) .proxy-status {
    color: #8ee2c4;
  }

  :global(html[data-theme="dark"]) .redirect-row {
    border-color: #2c3a36;
    color: #9aaba5;
  }

  :global(html[data-theme="dark"]) .redirect-row .mono {
    color: #e1ece8;
  }

  :global(html[data-theme="dark"]) .redirect-head {
    background: #20352d;
    color: #9aaba5;
  }

  :global(html[data-theme="dark"]) .state-dot {
    background: #3a4a45;
  }

  :global(html[data-theme="dark"]) .state-dot.on {
    background: #27b98f;
  }

  :global(html[data-theme="dark"]) .redirect-options-label {
    color: #c7d5d0;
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

  :global(html[data-theme="dark"]) .config-heading {
    background: #20352d;
    border-color: #2c3a36;
  }

  :global(html[data-theme="dark"]) .config-heading h2,
  :global(html[data-theme="dark"]) .config-source {
    color: #8ee2c4;
  }

  :global(html[data-theme="dark"]) .config-note {
    background: #20352d;
    border-color: #315747;
  }

  :global(html[data-theme="dark"]) .config-note p {
    color: #9ce1c2;
  }

  :global(html[data-theme="dark"]) .config-note .config-note-sub {
    color: #9aaba5;
  }

  :global(html[data-theme="dark"]) .config-status {
    background: #1a2522;
    border-color: #33423d;
    color: #e0c79c;
  }

  :global(html[data-theme="dark"]) .settings-tabs {
    background: #16302c;
  }

  :global(html[data-theme="dark"]) .settings-tab {
    color: #9aaba5;
  }

  :global(html[data-theme="dark"]) .settings-tab.active {
    background: #1d6f57;
    color: #eafff7;
    box-shadow: inset 0 -2px 0 #2f9f7d;
  }

  :global(html[data-theme="dark"]) .settings-field > label,
  :global(html[data-theme="dark"]) .settings-label {
    color: #cfe0da;
  }

  :global(html[data-theme="dark"]) .settings-control small,
  :global(html[data-theme="dark"]) .settings-cell label {
    color: #7f928c;
  }

  :global(html[data-theme="dark"]) .settings-control input,
  :global(html[data-theme="dark"]) .settings-control select,
  :global(html[data-theme="dark"]) .settings-control textarea {
    border-color: #2c4a44;
    background: #10231f;
  }

  :global(html[data-theme="dark"]) .settings-control input:focus,
  :global(html[data-theme="dark"]) .settings-control select:focus,
  :global(html[data-theme="dark"]) .settings-control textarea:focus {
    border-color: #2f9f7d;
    background: #0d1c19;
  }

  :global(html[data-theme="dark"]) .settings-user-row,
  :global(html[data-theme="dark"]) .settings-empty {
    border-color: #26423c;
    background: #122723;
  }

  :global(html[data-theme="dark"]) .settings-empty {
    border-style: dashed;
  }

  :global(html[data-theme="dark"]) .settings-warning {
    border-color: #4a3c1f;
    background: #2a2113;
  }

  :global(html[data-theme="dark"]) .settings-warning strong {
    color: #f0c67a;
  }

  :global(html[data-theme="dark"]) .settings-warning p {
    color: #bda87f;
  }

  :global(html[data-theme="dark"]) .ghost-button {
    border-color: #2c4a44;
    background: #122723;
    color: #cfe0da;
  }

  :global(html[data-theme="dark"]) .reset-button {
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

    .config-heading {
      flex-direction: column;
      align-items: flex-start;
    }

    .config-source {
      max-width: 100%;
    }

    .code-editor {
      grid-template-columns: 44px minmax(0, 1fr);
    }

    .code-gutter {
      padding: 10px 0 10px 8px;
      font-size: 11px;
    }

    .code-area {
      min-height: 320px;
    }

    .code-highlight,
    .code-input {
      padding: 10px 12px;
    }

    .config-footer {
      flex-direction: column;
      align-items: stretch;
    }

    .config-actions {
      justify-content: flex-end;
    }
  }
</style>

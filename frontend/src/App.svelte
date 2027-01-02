<script lang="ts">
  import { onMount } from "svelte";
  import { initTheme } from "./lib/stores/theme";
  import Login from "./pages/Login.svelte";
  import Settings from "./pages/Settings.svelte";
  import Overview from "./pages/Overview.svelte";
  import Nodes from "./pages/Nodes.svelte";
  import NodeDetail from "./pages/NodeDetail.svelte";
  import Websites from "./pages/Websites.svelte";
  import WebsiteEdit from "./pages/WebsiteEdit.svelte";
  import SSLCertificates from "./pages/SSLCertificates.svelte";
  import SSLCertDetail from "./pages/SSLCertDetail.svelte";
  import TaskLogs from "./pages/TaskLogs.svelte";
  import NodeFiles from "./pages/NodeFiles.svelte";
  import NodeMonitoring from "./pages/NodeMonitoring.svelte";
  import NodeAlertEmails from "./pages/NodeAlertEmails.svelte";
  import NodeFirewall from "./pages/NodeFirewall.svelte";
  import NodeSSH from "./pages/NodeSSH.svelte";
  import NodeShell from "./lib/components/layout/NodeShell.svelte";

  // 第一阶段不使用路由库：根据 pathname 直接选择页面，Go 负责各页面 URL 的入口。
  type Route =
    | { name: "login" }
    | { name: "overview" }
    | { name: "nodes" }
    | { name: "settings" }
    | { name: "node"; nodeId: string }
    | { name: "websites"; nodeId: string }
    | { name: "website-edit"; nodeId: string; websiteId: string }
    | { name: "ssl"; nodeId: string }
    | { name: "ssl-detail"; nodeId: string; certId: string }
    | { name: "tasks"; nodeId: string }
    | { name: "files"; nodeId: string }
    | { name: "monitoring"; nodeId: string }
    | { name: "alert-emails"; nodeId: string }
    | { name: "firewall"; nodeId: string }
    | { name: "ssh"; nodeId: string }
    | { name: "terminal"; nodeId: string }
    | { name: "not-found" };

  function parseRoute(pathname: string): Route {
    if (pathname === "/login") return { name: "login" };
    if (pathname === "/") return { name: "overview" };
    if (pathname === "/nodes") return { name: "nodes" };
    if (pathname === "/settings") return { name: "settings" };
    const websiteEditMatch = pathname.match(
      /^\/nodes\/([^/]+)\/websites\/([^/]+)\/edit\/?$/,
    );
    if (websiteEditMatch) {
      return {
        name: "website-edit",
        nodeId: websiteEditMatch[1],
        websiteId: websiteEditMatch[2],
      };
    }
    const sslDetailMatch = pathname.match(
      /^\/nodes\/([^/]+)\/ssl\/([^/]+)\/?$/,
    );
    if (sslDetailMatch) {
      return {
        name: "ssl-detail",
        nodeId: sslDetailMatch[1],
        certId: sslDetailMatch[2],
      };
    }
    const nodeMatch = pathname.match(
      /^\/nodes\/([^/]+)(\/websites|\/ssl|\/tasks|\/terminal|\/files|\/monitoring|\/alert-emails|\/firewall|\/ssh)?\/?$/,
    );
    if (nodeMatch) {
      const [, nodeId, sub] = nodeMatch;
      if (sub === "/websites") return { name: "websites", nodeId };
      if (sub === "/ssl") return { name: "ssl", nodeId };
      if (sub === "/tasks") return { name: "tasks", nodeId };
      if (sub === "/files") return { name: "files", nodeId };
      if (sub === "/monitoring") return { name: "monitoring", nodeId };
      if (sub === "/alert-emails") return { name: "alert-emails", nodeId };
      if (sub === "/firewall") return { name: "firewall", nodeId };
      if (sub === "/ssh") return { name: "ssh", nodeId };
      if (sub === "/terminal") return { name: "terminal", nodeId };
      return { name: "node", nodeId };
    }
    return { name: "not-found" };
  }

  let route = $state<Route>(parseRoute(window.location.pathname));

  const titles: Record<Route["name"], string> = {
    login: "登录",
    overview: "本机总览",
    nodes: "节点管理",
    settings: "账号设置",
    node: "节点概览",
    websites: "网站",
    "website-edit": "编辑网站",
    ssl: "SSL 证书",
    "ssl-detail": "证书详情",
    tasks: "任务日志",
    files: "文件",
    monitoring: "监控",
    "alert-emails": "告警通知",
    firewall: "防火墙设置",
    ssh: "SSH 管理",
    terminal: "终端",
    "not-found": "页面不存在",
  };

  function updateRoute(pathname: string) {
    route = parseRoute(pathname);
    window.scrollTo(0, 0);
  }

  function handlePopState() {
    updateRoute(window.location.pathname);
  }

  function handleDocumentClick(event: MouseEvent) {
    if (
      event.defaultPrevented ||
      event.button !== 0 ||
      event.metaKey ||
      event.ctrlKey ||
      event.shiftKey ||
      event.altKey
    ) {
      return;
    }

    const target = event.target;
    if (!(target instanceof Element)) return;

    const link = target.closest<HTMLAnchorElement>("a[href]");
    if (!link || link.target === "_blank" || link.hasAttribute("download")) {
      return;
    }

    const url = new URL(link.href, window.location.href);
    if (url.origin !== window.location.origin) return;

    event.preventDefault();
    if (
      url.pathname === window.location.pathname &&
      url.search === window.location.search
    ) {
      return;
    }

    window.history.pushState({}, "", `${url.pathname}${url.search}${url.hash}`);
    updateRoute(url.pathname);
  }

  // 终端页依赖 @xterm，体积大：动态导入使其独立分包，仅进入终端页时加载。
  // 模块结果由浏览器缓存，重复调用只会得到同一模块，可用于预取。
  function loadTerminalPage() {
    return import("./pages/Terminal.svelte");
  }

  // 悬停或键盘聚焦终端入口时预取分包，点击进入后无需等待下载。
  function preloadTerminalOnIntent(event: Event) {
    const target = event.target;
    if (!(target instanceof Element)) return;

    const link = target.closest<HTMLAnchorElement>("a[href]");
    if (!link || link.target === "_blank") return;

    const url = new URL(link.href, window.location.href);
    if (url.origin !== window.location.origin) return;

    if (parseRoute(url.pathname).name === "terminal") {
      void loadTerminalPage();
    }
  }

  onMount(() => initTheme());

  onMount(() => {
    document.addEventListener("click", handleDocumentClick);
    document.addEventListener("mouseover", preloadTerminalOnIntent);
    document.addEventListener("focusin", preloadTerminalOnIntent);
    window.addEventListener("popstate", handlePopState);

    return () => {
      document.removeEventListener("click", handleDocumentClick);
      document.removeEventListener("mouseover", preloadTerminalOnIntent);
      document.removeEventListener("focusin", preloadTerminalOnIntent);
      window.removeEventListener("popstate", handlePopState);
    };
  });

  $effect(() => {
    document.title = `${titles[route.name]} · Host Hive`;
  });
</script>

{#if route.name === "login"}
  <Login />
{:else if route.name === "overview"}
  <Overview />
{:else if route.name === "nodes"}
  <Nodes />
{:else if route.name === "settings"}
  <Settings />
{:else if route.name === "node"}
  <NodeDetail nodeId={route.nodeId} />
{:else if route.name === "websites"}
  <Websites nodeId={route.nodeId} />
{:else if route.name === "website-edit"}
  <WebsiteEdit nodeId={route.nodeId} websiteId={route.websiteId} />
{:else if route.name === "ssl"}
  <SSLCertificates nodeId={route.nodeId} />
{:else if route.name === "ssl-detail"}
  <SSLCertDetail nodeId={route.nodeId} certId={route.certId} />
{:else if route.name === "tasks"}
  <TaskLogs nodeId={route.nodeId} />
{:else if route.name === "files"}
  <!-- 节点切换时按 nodeId 重新挂载文件页：丢弃旧节点的目录、历史、在途请求和弹窗状态，
       新实例只读取目标 URL 的 ?path=。 -->
  {#key route.nodeId}
    <NodeFiles nodeId={route.nodeId} />
  {/key}
{:else if route.name === "monitoring"}
  <NodeMonitoring nodeId={route.nodeId} />
{:else if route.name === "alert-emails"}
  <NodeAlertEmails nodeId={route.nodeId} />
{:else if route.name === "firewall"}
  <!-- 切换节点时重新挂载防火墙页，丢弃上一节点的草稿、区域和请求状态。 -->
  {#key route.nodeId}
    <NodeFirewall nodeId={route.nodeId} />
  {/key}
{:else if route.name === "ssh"}
  {#key route.nodeId}
    <NodeSSH nodeId={route.nodeId} />
  {/key}
{:else if route.name === "terminal"}
  <!-- 终端页依赖 @xterm，体积大：动态导入使其独立分包，仅进入终端页时加载。 -->
  {#await loadTerminalPage()}
    <NodeShell
      nodeId={decodeURIComponent(route.nodeId)}
      active="terminal"
      nodeName="节点"
      statusLabel="未知"
      online={false}
      address="—"
    >
      <div class="terminal-loading" role="status">正在加载终端…</div>
    </NodeShell>
  {:then terminalPage}
    <terminalPage.default nodeId={route.nodeId} />
  {:catch}
    <NodeShell
      nodeId={decodeURIComponent(route.nodeId)}
      active="terminal"
      nodeName="节点"
      statusLabel="未知"
      online={false}
      address="—"
    >
      <div class="terminal-load-failed" role="alert">
        <p>终端组件加载失败，请检查网络连接或刷新页面重试。</p>
        <button type="button" onclick={() => window.location.reload()}>
          刷新页面
        </button>
      </div>
    </NodeShell>
  {/await}
{:else}
  <main style="display: grid; min-height: 100vh; place-items: center;">
    <p style="color: var(--muted); font-size: 13px;">
      页面不存在，<a href="/">返回本机总览</a>
    </p>
  </main>
{/if}

<style>
  /* 终端分包加载期间保持节点控制台外壳可见，避免整页空白。 */
  .terminal-loading {
    min-height: 60vh;
    display: grid;
    place-items: center;
    color: var(--muted);
    font-size: 13px;
  }

  .terminal-load-failed {
    min-height: 60vh;
    display: grid;
    place-content: center;
    justify-items: center;
    gap: 14px;
    color: var(--muted);
    font-size: 13px;
    text-align: center;
  }

  .terminal-load-failed p {
    margin: 0;
  }

  .terminal-load-failed button {
    height: 34px;
    padding: 0 18px;
    border: 1px solid #e1ebe7;
    border-radius: 8px;
    background: #f8faf9;
    color: #526662;
    font: inherit;
    font-size: 12px;
    cursor: pointer;
  }

  :global(html[data-theme="dark"]) .terminal-load-failed button {
    background: #202d29;
    border-color: #364640;
    color: #d1ded9;
  }
</style>

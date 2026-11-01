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
  import TaskLogs from "./pages/TaskLogs.svelte";

  // 第一阶段不使用路由库：根据 pathname 直接选择页面，Go 负责各页面 URL 的入口。
  type Route =
    | { name: "login" }
    | { name: "overview" }
    | { name: "nodes" }
    | { name: "settings" }
    | { name: "node"; nodeId: string }
    | { name: "websites"; nodeId: string }
    | { name: "website-edit"; nodeId: string; websiteId: string }
    | { name: "tasks"; nodeId: string }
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
    const nodeMatch = pathname.match(
      /^\/nodes\/([^/]+)(\/websites|\/tasks|\/terminal)?\/?$/,
    );
    if (nodeMatch) {
      const [, nodeId, sub] = nodeMatch;
      if (sub === "/websites") return { name: "websites", nodeId };
      if (sub === "/tasks") return { name: "tasks", nodeId };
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
    tasks: "任务日志",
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

  onMount(() => initTheme());

  onMount(() => {
    document.addEventListener("click", handleDocumentClick);
    window.addEventListener("popstate", handlePopState);

    return () => {
      document.removeEventListener("click", handleDocumentClick);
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
  {:else if route.name === "tasks"}
  <TaskLogs nodeId={route.nodeId} />
  {:else if route.name === "terminal"}
  <!-- 终端页依赖 @xterm，体积大：动态导入使其独立分包，仅进入终端页时加载。 -->
  {#await import("./pages/Terminal.svelte")}
    <main style="display: grid; min-height: 100vh; place-items: center;">
      <p style="color: var(--muted); font-size: 13px;">正在加载终端…</p>
    </main>
  {:then terminalPage}
    <terminalPage.default nodeId={route.nodeId} />
  {/await}
{:else}
  <main style="display: grid; min-height: 100vh; place-items: center;">
    <p style="color: var(--muted); font-size: 13px;">
      页面不存在，<a href="/">返回本机总览</a>
    </p>
  </main>
{/if}

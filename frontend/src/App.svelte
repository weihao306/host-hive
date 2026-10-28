<script lang="ts">
  import { onMount } from "svelte";
  import { initTheme } from "./lib/stores/theme";
  import AppShell from "./lib/components/layout/AppShell.svelte";
  import PendingPage from "./pages/PendingPage.svelte";

  // 第一阶段不使用路由库：根据 pathname 直接选择页面，Go 负责各页面 URL 的入口。
  type Route =
    | { name: "login" }
    | { name: "overview" }
    | { name: "nodes" }
    | { name: "settings" }
    | { name: "node"; nodeId: string }
    | { name: "websites"; nodeId: string }
    | { name: "tasks"; nodeId: string }
    | { name: "not-found" };

  function parseRoute(pathname: string): Route {
    if (pathname === "/login") return { name: "login" };
    if (pathname === "/") return { name: "overview" };
    if (pathname === "/nodes") return { name: "nodes" };
    if (pathname === "/settings") return { name: "settings" };
    const nodeMatch = pathname.match(
      /^\/nodes\/([^/]+)(\/websites|\/tasks)?\/?$/,
    );
    if (nodeMatch) {
      const [, nodeId, sub] = nodeMatch;
      if (sub === "/websites") return { name: "websites", nodeId };
      if (sub === "/tasks") return { name: "tasks", nodeId };
      return { name: "node", nodeId };
    }
    return { name: "not-found" };
  }

  const route = parseRoute(window.location.pathname);

  const titles: Record<Route["name"], string> = {
    login: "登录",
    overview: "本机总览",
    nodes: "节点管理",
    settings: "账号设置",
    node: "节点概览",
    websites: "网站",
    tasks: "任务日志",
    "not-found": "页面不存在",
  };

  document.title = `${titles[route.name]} · Host Hive`;

  onMount(() => initTheme());
</script>

{#if route.name === "login"}
  <main style="display: grid; min-height: 100vh; place-items: center;">
    <p style="color: var(--muted); font-size: 13px;">
      登录页将在下一阶段迁移。
    </p>
  </main>
{:else if route.name === "overview"}
  <AppShell
    active="overview"
    breadcrumb={[{ label: "工作台" }, { label: "本机总览" }]}
  >
    <PendingPage title="本机总览" note="控制中心所在主机的运行状态与资源概况" />
  </AppShell>
{:else if route.name === "nodes"}
  <AppShell
    active="nodes"
    breadcrumb={[{ label: "工作台" }, { label: "节点管理" }]}
  >
    <PendingPage title="节点管理" />
  </AppShell>
{:else if route.name === "settings"}
  <AppShell
    active="settings"
    breadcrumb={[{ label: "系统" }, { label: "设置" }]}
  >
    <PendingPage title="设置" note="管理控制中心的管理员账号与安全选项" />
  </AppShell>
{:else if route.name === "node"}
  <AppShell
    active="nodes"
    breadcrumb={[
      { label: "节点列表", href: "/nodes" },
      { label: route.nodeId },
      { label: "概览" },
    ]}
  >
    <PendingPage title="节点概览" />
  </AppShell>
{:else if route.name === "websites"}
  <AppShell
    active="nodes"
    breadcrumb={[
      { label: "节点列表", href: "/nodes" },
      { label: route.nodeId },
      { label: "网站" },
    ]}
  >
    <PendingPage title="网站" />
  </AppShell>
{:else if route.name === "tasks"}
  <AppShell
    active="nodes"
    breadcrumb={[
      { label: "节点列表", href: "/nodes" },
      { label: route.nodeId },
      { label: "任务日志" },
    ]}
  >
    <PendingPage title="任务日志" />
  </AppShell>
{:else}
  <main style="display: grid; min-height: 100vh; place-items: center;">
    <p style="color: var(--muted); font-size: 13px;">
      页面不存在，<a href="/">返回本机总览</a>
    </p>
  </main>
{/if}

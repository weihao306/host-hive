<script lang="ts">
  import AccountMenu from "./AccountMenu.svelte";
  import type { MainNavKey } from "./types";

  let { active }: { active: MainNavKey } = $props();
</script>

<aside class="sidebar">
  <a class="brand" href="/" aria-label="Host Hive 首页">
    <span class="brand-mark">h</span>
    <span><b>Host Hive</b><small>SERVER CONTROL</small></span>
  </a>
  <p class="nav-label">工作台</p>
  <a class="nav-item" class:active={active === "overview"} href="/">
    <span class="nav-icon">▦</span>本机总览
  </a>
  <a class="nav-item" class:active={active === "nodes"} href="/nodes">
    <span class="nav-icon">▤</span>节点管理
  </a>
  <span class="nav-item disabled" aria-disabled="true">
    <span class="nav-icon">≡</span>任务记录
  </span>
  <span class="nav-item disabled" aria-disabled="true">
    <span class="nav-icon">⌁</span>监控
  </span>
  <span class="nav-item disabled" aria-disabled="true">
    <span class="nav-icon">▧</span>操作审计
  </span>
  <p class="nav-label system-label">系统</p>
  <!-- Swagger UI 是独立的单页应用，在新标签打开以保留控制台当前状态；
       target="_blank" 同时让 App.svelte 的站内点击拦截跳过该链接。 -->
  <a
    class="nav-item"
    href="/swagger/index.html"
    target="_blank"
    rel="noopener"
    title="在新标签打开 API 文档"
  >
    <span class="nav-icon">⌗</span>API 文档
  </a>
  <a
    class="nav-item"
    class:active={active === "settings"}
    href="/settings"
    aria-current={active === "settings" ? "page" : undefined}
  >
    <span class="nav-icon">⚙</span>设置
  </a>
  <div class="sidebar-bottom">
    <AccountMenu />
    <span><b>管理员</b><small>本地控制中心</small></span>
  </div>
</aside>

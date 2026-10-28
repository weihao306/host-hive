<script lang="ts">
  import AccountMenu from "./AccountMenu.svelte";
  import type { MainNavKey } from "./types";

  let { active, nodesCount }: { active: MainNavKey; nodesCount?: string } =
    $props();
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
    {#if nodesCount !== undefined}
      <em class="nav-count">{nodesCount}</em>
    {/if}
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

<script lang="ts">
  import type { Snippet } from "svelte";
  import AccountMenu from "./AccountMenu.svelte";
  import ThemeControl from "./ThemeControl.svelte";

  let {
    nodeId,
    active,
    nodeName,
    statusLabel,
    online,
    address,
    trail = [],
    topbarExtra,
    children,
  }: {
    nodeId: string;
    active: "overview" | "websites" | "ssl" | "tasks" | "terminal" | "files" | "monitoring" | "alert-emails" | "firewall" | "ssh";
    nodeName: string;
    statusLabel: string;
    online: boolean;
    address: string;
    // 顶栏面包屑在节点名之后追加的层级，如 网站 / 编辑网站。
    trail?: Array<{ label: string; href?: string }>;
    topbarExtra?: Snippet;
    children: Snippet;
  } = $props();

  interface NodeNavItem {
    key: "overview" | "websites" | "ssl" | "tasks" | "terminal" | "files" | "monitoring";
    label: string;
    href: string;
    icon: string;
  }

  // 分组行本身不是页面，只把同一主题下的页面缩进在一起。
  interface NodeNavGroup {
    label: string;
    icon: string;
    children: Array<{
      key: "alert-emails" | "firewall" | "ssh";
      label: string;
      href: string;
      icon: string;
    }>;
  }

  const nav = $derived<NodeNavItem[]>([
    {
      key: "overview",
      label: "概览",
      href: `/nodes/${encodeURIComponent(nodeId)}`,
      icon: '<rect x="3" y="4" width="18" height="15" rx="2"/><path d="M7 8h10M7 12h6M12 19v2M8 21h8"/>',
    },
    {
      key: "websites",
      label: "网站",
      href: `/nodes/${encodeURIComponent(nodeId)}/websites`,
      icon: '<rect x="3" y="4" width="18" height="14" rx="2"/><path d="M7 8h10M7 12h6M12 18v3M8 21h8"/>',
    },
    {
      key: "ssl",
      label: "SSL 证书",
      href: `/nodes/${encodeURIComponent(nodeId)}/ssl`,
      icon: '<rect x="5" y="11" width="14" height="10" rx="2"/><path d="M8 11V7a4 4 0 0 1 8 0v4M12 15v2"/>',
    },
    {
      key: "tasks",
      label: "任务日志",
      href: `/nodes/${encodeURIComponent(nodeId)}/tasks`,
      icon: '<rect x="5" y="3" width="14" height="18" rx="2"/><path d="M9 8h6M9 12h6M9 16h4"/>',
    },
    {
      key: "terminal",
      label: "终端",
      href: `/nodes/${encodeURIComponent(nodeId)}/terminal`,
      icon: '<path d="m5 7 4 5-4 5M11 17h8"/>',
    },
    {
      key: "files",
      label: "文件",
      href: `/nodes/${encodeURIComponent(nodeId)}/files`,
      icon: '<path d="M3 7.6A2 2 0 0 1 5 5.6h3.9l2.1 2.5H19a2 2 0 0 1 2 2v7.4a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2z"/>',
    },
    {
      key: "monitoring",
      label: "监控",
      href: `/nodes/${encodeURIComponent(nodeId)}/monitoring`,
      icon: '<path d="M3 6h18M3 12h18M3 18h18M7 3v18M15 3v18"/>',
    },
  ]);

  // 「安全」是节点控制台的分组，本身没有页面；当前分组内的页面是告警通知、防火墙设置与 SSH 管理。
  const securityGroup = $derived<NodeNavGroup>({
    label: "安全",
    icon: '<path d="M12 3 4.5 6v5c0 4.8 3 7.9 7.5 10 4.5-2.1 7.5-5.2 7.5-10V6L12 3z"/>',
    children: [
      {
        key: "alert-emails",
        label: "告警通知",
        href: `/nodes/${encodeURIComponent(nodeId)}/alert-emails`,
        icon: '<path d="M3 6h18v12H3z"/><path d="m3 7 9 7 9-7"/>',
      },
      {
        key: "firewall",
        label: "防火墙设置",
        href: `/nodes/${encodeURIComponent(nodeId)}/firewall`,
        icon: '<path d="M12 3 4.5 6v5c0 4.8 3 7.9 7.5 10 4.5-2.1 7.5-5.2 7.5-10V6L12 3z"/><path d="M9 12h6M9 15h6M9 9h6"/>',
      },
      {
        key: "ssh",
        label: "SSH 管理",
        href: `/nodes/${encodeURIComponent(nodeId)}/ssh`,
        icon: '<path d="m5 7 4 5-4 5M11 17h8"/>',
      },
    ],
  });

  const securityActive = $derived(
    securityGroup.children.some((item) => item.key === active),
  );

  let securityOpen = $state(true);

  const disabledNav: Array<{ label: string; icon: string }> = [
    {
      label: "数据库",
      icon: '<ellipse cx="12" cy="6" rx="9" ry="6"/><path d="M3 6v13c0 3.3 4 6 9 6s9-2.7 9-6V6M3 12.5c0 3.3 4 6 9 6s9-2.7 9-6"/>',
    },
    {
      label: "计划任务",
      icon: '<rect x="4" y="5" width="16" height="16" rx="3"/><path d="M8 2v6M16 2v6M8 13h8"/>',
    },
  ];
</script>

<aside class="sidebar node-console">
  <a class="brand" href="/" aria-label="Host Hive 首页">
    <span class="brand-mark">h</span>
    <span><b>Host Hive</b><small>NODE PANEL</small></span>
  </a>

  <a class="node-switch" href="/nodes" title="返回节点列表">
    <span class="node-mark" aria-hidden="true">
      <svg
        viewBox="0 0 24 24"
        fill="none"
        stroke="currentColor"
        stroke-width="1.7"
        stroke-linecap="round"
        stroke-linejoin="round"
      >
        <rect x="3" y="4" width="18" height="15" rx="2"></rect>
        <path d="M7 8h10M7 12h10M7 16h5M12 19v2M8 21h8"></path>
      </svg>
    </span>
    <span class="node-identity">
      <b>{nodeName}</b>
      <small>
        <i class="status-dot" class:offline={!online}></i><span
          >{statusLabel}</span
        >
        · <span>{address}</span>
      </small>
    </span>
    <span class="chevron" aria-hidden="true">›</span>
  </a>

  <p class="nav-label">节点控制台</p>
  <nav class="node-nav-list" aria-label="节点控制台">
    {#each nav as item (item.key)}
      <a
        class="node-nav"
        class:active={active === item.key}
        href={item.href}
        aria-current={active === item.key ? "page" : undefined}
      >
        <svg
          viewBox="0 0 24 24"
          fill="none"
          stroke="currentColor"
          stroke-width="1.6"
          stroke-linecap="round"
          stroke-linejoin="round"
          aria-hidden="true"
        >
          {@html item.icon}
        </svg>
        <span>{item.label}</span>
      </a>
    {/each}
    {#each disabledNav as item (item.label)}
      <span class="node-nav disabled" aria-disabled="true" title="即将支持">
        <svg
          viewBox="0 0 24 24"
          fill="none"
          stroke="currentColor"
          stroke-width="1.5"
          stroke-linecap="round"
          stroke-linejoin="round"
          aria-hidden="true"
        >
          {@html item.icon}
        </svg>
        <span>{item.label}</span>
        <small>即将支持</small>
      </span>
    {/each}
    <button
      class="node-nav nav-group"
      class:group-active={securityActive}
      type="button"
      aria-expanded={securityOpen}
      aria-controls="node-nav-security"
      onclick={() => (securityOpen = !securityOpen)}
    >
      <svg
        viewBox="0 0 24 24"
        fill="none"
        stroke="currentColor"
        stroke-width="1.6"
        stroke-linecap="round"
        stroke-linejoin="round"
        aria-hidden="true"
      >
        {@html securityGroup.icon}
      </svg>
      <span>{securityGroup.label}</span>
      <svg
        class="group-caret"
        viewBox="0 0 8 8"
        fill="none"
        stroke="currentColor"
        stroke-width="1.4"
        stroke-linecap="round"
        stroke-linejoin="round"
        aria-hidden="true"
      >
        <path d="m0 0 4 4 4-4"></path>
      </svg>
    </button>
    {#if securityOpen}
      <div class="nav-group-children" id="node-nav-security">
        {#each securityGroup.children as item (item.key)}
          <a
            class="node-nav child"
            class:active={active === item.key}
            href={item.href}
            aria-current={active === item.key ? "page" : undefined}
          >
            <svg
              viewBox="0 0 24 24"
              fill="none"
              stroke="currentColor"
              stroke-width="1.6"
              stroke-linecap="round"
              stroke-linejoin="round"
              aria-hidden="true"
            >
              {@html item.icon}
            </svg>
            <span>{item.label}</span>
          </a>
        {/each}
      </div>
    {/if}
  </nav>

  <div class="sidebar-bottom">
    <a class="back-link" href="/nodes"
      ><span aria-hidden="true">←</span>返回节点列表</a
    >
    <a class="node-nav settings-nav" href="/settings"
      ><span aria-hidden="true">⚙</span>设置</a
    >
    <div class="account">
      <AccountMenu />
      <span><b>管理员</b><small>本地控制中心</small></span>
    </div>
  </div>
</aside>

<main class="main node-main">
  <header class="topbar">
    <div class="breadcrumb">
      <a class="back-arrow" href="/nodes" aria-label="返回节点列表">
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
      </a>
      <a href="/nodes">节点列表</a>
      <span class="divider">/</span>
      <b class="topbar-node">{nodeName}</b>
      {#each trail as item (item.label)}
        <span class="divider">/</span>
        {#if item.href}
          <a href={item.href}>{item.label}</a>
        {:else}
          <b>{item.label}</b>
        {/if}
      {/each}
    </div>
    <span class="service"><i></i>控制中心正常</span>
    {@render topbarExtra?.()}
    <ThemeControl />
    <span class="user" aria-hidden="true">♙</span>
  </header>
  <section class="content">
    {@render children()}
  </section>
</main>

<style>
  .node-console {
    width: 250px;
    padding: 22px 12px 18px;
  }

  .node-main {
    margin-left: 250px;
  }

  .node-switch {
    min-height: 82px;
    margin: 27px 4px 0;
    padding: 14px 12px;
    display: flex;
    align-items: center;
    gap: 12px;
    border: 1px solid #2c4a45;
    border-radius: 11px;
    background: #1c3633;
    text-decoration: none;
    transition:
      border-color 0.15s ease,
      background 0.15s ease;
  }

  .node-switch:hover {
    border-color: #3a5f57;
    background: #203d39;
  }

  .node-mark {
    flex: none;
    width: 40px;
    height: 40px;
    border-radius: 11px;
    display: grid;
    place-items: center;
    background: #eaf7f2;
    color: #299b7d;
  }

  .node-mark svg {
    width: 22px;
    height: 22px;
  }

  .node-identity {
    min-width: 0;
  }

  .node-identity b {
    display: block;
    color: #f1fffa;
    font-size: 13px;
    white-space: nowrap;
    overflow: hidden;
    text-overflow: ellipsis;
  }

  .node-identity small {
    margin-top: 6px;
    display: flex;
    align-items: center;
    gap: 6px;
    color: #9ee4ce;
    font-size: 10px;
    white-space: nowrap;
    overflow: hidden;
  }

  .status-dot {
    flex: none;
    width: 6px;
    height: 6px;
    border-radius: 50%;
    background: #27b98f;
  }

  .status-dot.offline {
    background: #9aa8a4;
  }

  .chevron {
    margin-left: auto;
    color: #89aaa1;
    font-size: 20px;
  }

  .nav-label {
    margin: 36px 12px 12px;
    color: #6f8b84;
    font-size: 10px;
    font-weight: 700;
    letter-spacing: 1.5px;
  }

  .node-nav-list {
    display: grid;
    gap: 2px;
    /* 节点导航项较多，矮视口下允许导航区内部滚动，避免底部入口被裁剪。 */
    flex: 1 1 auto;
    min-height: 0;
    overflow-y: auto;
    overscroll-behavior: contain;
    scrollbar-width: thin;
    scrollbar-color: #3a5f57 transparent;
  }

  .node-nav {
    position: relative;
    min-height: 44px;
    padding: 0 14px 0 18px;
    display: flex;
    align-items: center;
    gap: 13px;
    border-radius: 9px;
    color: #b3c4c0;
    font-size: 13px;
    text-decoration: none;
  }

  .node-nav svg {
    width: 17px;
    height: 17px;
    flex: none;
    color: #91a8a2;
  }

  .node-nav.active {
    background: #24413d;
    color: #f1fffa;
    font-weight: 600;
  }

  .node-nav.active::before {
    content: "";
    position: absolute;
    inset: 0 auto 0 0;
    width: 3px;
    border-radius: 1.5px;
    background: #54d6b0;
  }

  .node-nav.active svg {
    color: #6de1be;
  }

  .node-nav small {
    margin-left: auto;
    color: #6f8b84;
    font-size: 10px;
  }

  .node-nav.disabled {
    cursor: default;
  }

  .nav-group {
    width: 100%;
    border: 0;
    background: none;
    color: #b3c4c0;
    font-family: inherit;
    font-size: 13px;
    text-align: left;
    cursor: pointer;
  }

  .nav-group .group-caret {
    width: 8px;
    height: 8px;
    margin-left: auto;
    color: #89aaa1;
  }

  .nav-group[aria-expanded="false"] .group-caret {
    transform: rotate(-90deg);
  }

  /* 分组内的页面当前激活时，分组行与其中的图标同色，与 docs/mockups/security/ 一致。 */
  .nav-group.group-active {
    color: #f1fffa;
    font-weight: 600;
  }

  .nav-group.group-active > svg:first-of-type {
    color: #6de1be;
  }

  /* 分组内的页面缩进，挂在分组图标下方的树线上。 */
  .nav-group-children {
    position: relative;
    margin-left: 42px;
    display: grid;
    gap: 2px;
  }

  .nav-group-children::before {
    content: "";
    position: absolute;
    left: -16px;
    top: -4px;
    bottom: 17px;
    width: 1.4px;
    border-radius: 1px;
    background: #78958e;
  }

  .node-nav.child {
    min-height: 34px;
    padding-left: 11px;
  }

  .node-nav.child > svg {
    display: none;
  }

  .node-nav.child::after {
    content: "";
    position: absolute;
    left: -17px;
    top: 50%;
    width: 17px;
    height: 1.4px;
    border-radius: 1px;
    background: #78958e;
  }

  .sidebar-bottom {
    margin-top: auto;
    display: block;
    padding: 0;
    border-top: 0;
  }

  .back-link {
    display: flex;
    align-items: center;
    gap: 14px;
    margin: 0 8px 22px;
    padding-top: 20px;
    border-top: 1px solid #2d4642;
    color: #b3c4c0;
    font-size: 12px;
    text-decoration: none;
  }

  .sidebar-bottom > .node-nav {
    margin: 0 0 16px;
  }

  .back-link span {
    color: #8ca9a1;
    font-size: 15px;
  }

  .account {
    position: relative;
    display: flex;
    align-items: center;
    gap: 11px;
    padding: 0 8px;
  }

  .account b {
    color: #e1eeea;
    font-size: 11px;
  }

  .account b,
  .account small {
    display: block;
  }

  .account small {
    margin-top: 3px;
    color: #79928c;
    font-size: 9px;
  }

  .breadcrumb {
    margin-right: auto;
    display: flex;
    align-items: center;
    gap: 10px;
  }

  .breadcrumb a {
    color: #3f6e63;
    text-decoration: none;
    font-weight: 600;
  }

  .breadcrumb .divider {
    color: #b3c0bd;
  }

  .breadcrumb b {
    color: #1c302e;
    font-weight: 600;
  }

  .back-arrow {
    width: 26px;
    height: 26px;
    display: grid;
    place-items: center;
    border-radius: 7px;
    color: #4a8072;
  }

  .back-arrow:hover {
    background: #f2f7f5;
  }

  .back-arrow svg {
    width: 17px;
    height: 17px;
  }

  .service {
    padding: 9px 12px;
    border-radius: 8px;
    background: #f4f7f5;
    color: #54716a;
    font-size: 10px;
    white-space: nowrap;
  }

  .service i {
    display: inline-block;
    width: 7px;
    height: 7px;
    margin-right: 8px;
    border-radius: 50%;
    background: #27b98f;
  }

  .user {
    color: #398e77;
    font-size: 17px;
  }

  :global(html[data-theme="dark"]) .back-arrow:hover {
    background: #24312d;
  }

  :global(html[data-theme="dark"]) .breadcrumb b {
    color: #e1ece8;
  }

  :global(html[data-theme="dark"]) .breadcrumb a {
    color: #8ee2c4;
  }

  @media (max-width: 900px) {
    .node-console {
      width: 64px;
      padding: 18px 8px;
    }

    .brand {
      justify-content: center;
      padding: 0;
    }

    .brand > span:last-child,
    .node-identity,
    .chevron,
    .nav-label,
    .node-nav span,
    .node-nav small,
    .back-link,
    .account > span:not(.avatar) {
      display: none;
    }

    .node-switch {
      margin: 27px 0 0;
      padding: 10px;
      justify-content: center;
    }

    .node-mark {
      width: 36px;
      height: 36px;
    }

    .node-nav {
      justify-content: center;
      padding: 0;
    }

    .node-nav svg {
      width: 19px;
      height: 19px;
    }

    .nav-group .group-caret,
    .nav-group-children::before,
    .node-nav.child::after {
      display: none;
    }

    /* 图标栏里没有缩进位置，分组内的页面按独立图标行显示。 */
    .nav-group-children {
      margin-left: 0;
    }

    .node-nav.child {
      min-height: 44px;
      padding-left: 0;
    }

    .node-nav.child > svg {
      display: block;
    }

    .sidebar-bottom {
      display: flex;
      justify-content: center;
    }

    .node-main {
      margin-left: 64px;
    }

    .topbar {
      padding: 0 20px;
    }
  }

  @media (max-width: 680px) {
    .topbar {
      gap: 8px;
      padding: 0 12px;
    }

    .service {
      display: none;
    }

    .breadcrumb {
      gap: 4px;
    }

    .breadcrumb .divider,
    .breadcrumb .topbar-node {
      display: none;
    }
  }
</style>

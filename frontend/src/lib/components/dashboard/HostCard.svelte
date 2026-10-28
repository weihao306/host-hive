<script lang="ts">
  import type { Node } from "../../types/node";

  let { node }: { node: Node | null } = $props();

  const name = $derived(node?.name || "本机节点");
  const statusText = $derived(
    node
      ? node.status === "online"
        ? "运行中"
        : node.status || "未知"
      : "连接中",
  );
  const connection = $derived(node?.connection_type || "未知");
  const capabilities = $derived(
    node && Array.isArray(node.capabilities) && node.capabilities.length
      ? node.capabilities.join("、")
      : "未声明",
  );
</script>

<section class="host-card card">
  <div class="host-icon">▤</div>
  <div class="host-main">
    <div class="host-name">
      <h2>{node ? name : "正在读取节点…"}</h2>
      <span class="badge"><i></i><span>{statusText}</span></span>
    </div>
    <div class="host-meta">
      <span>节点 ID <b>{node?.id || "—"}</b></span>
      <span>主机名 <b>{node?.hostname || "—"}</b></span>
    </div>
  </div>
  <div class="host-detail">
    <small>操作系统</small>
    <b>{node?.os || "—"}</b>
    <small class="kernel-label">系统架构</small>
    <span>{node?.arch || "—"}</span>
  </div>
  <div class="host-detail refresh-detail">
    <small>连接类型</small>
    <b>{node ? connection : "—"}</b>
    <small class="kernel-label">节点能力</small>
    <span>{node ? capabilities : "—"}</span>
  </div>
</section>

<style>
  .host-card {
    min-height: 126px;
    padding: 20px;
    display: grid;
    grid-template-columns:
      50px minmax(230px, 1.4fr) minmax(150px, 0.85fr)
      minmax(140px, 0.75fr);
    align-items: center;
    gap: 16px;
  }

  .host-icon {
    height: 48px;
    width: 48px;
    border-radius: 13px;
    background: #eaf7f2;
    color: #299b7d;
    display: grid;
    place-items: center;
    font-size: 23px;
  }

  .host-main {
    align-self: stretch;
    display: flex;
    flex-direction: column;
    justify-content: space-between;
    padding: 1px 0 2px;
  }

  .host-name {
    display: flex;
    align-items: center;
    gap: 10px;
    flex-wrap: wrap;
  }

  .host-name h2 {
    font:
      700 14px Manrope,
      "Noto Sans SC",
      sans-serif;
    margin: 0;
  }

  .badge {
    display: inline-flex;
    align-items: center;
    gap: 5px;
    padding: 4px 8px;
    border-radius: 20px;
    background: #e7f7f0;
    color: #228365;
    font-size: 9px;
  }

  .badge i {
    width: 6px;
    height: 6px;
    border-radius: 50%;
    background: #27b98f;
    display: inline-block;
  }

  .host-meta {
    display: flex;
    gap: 24px;
    color: var(--muted);
    font-size: 10px;
  }

  .host-meta b {
    font-weight: 500;
    color: #344944;
    margin-left: 5px;
  }

  .host-detail {
    height: 72px;
    border-left: 1px solid var(--line);
    padding: 2px 0 2px 24px;
    display: flex;
    flex-direction: column;
    justify-content: space-between;
    min-width: 0;
  }

  .host-detail small {
    font-size: 9px;
    color: var(--muted);
  }

  .host-detail b {
    font-size: 12px;
    font-weight: 600;
    white-space: nowrap;
    overflow: hidden;
    text-overflow: ellipsis;
  }

  .host-detail > span {
    font-size: 11px;
    color: #536762;
    white-space: nowrap;
    overflow: hidden;
    text-overflow: ellipsis;
  }

  .host-detail .kernel-label {
    margin-top: 5px;
  }

  :global(html[data-theme="dark"]) .host-meta b,
  :global(html[data-theme="dark"]) .host-detail b {
    color: #e1ece8;
  }

  :global(html[data-theme="dark"]) .host-detail > span {
    color: #9aaba5;
  }

  @media (min-width: 1500px) {
    .host-card {
      min-height: 136px;
    }
  }

  @media (max-width: 1050px) {
    .host-card {
      grid-template-columns: 46px minmax(200px, 1.4fr) minmax(125px, 0.8fr);
    }

    .refresh-detail {
      display: none;
    }
  }

  @media (max-width: 740px) {
    .host-card {
      grid-template-columns: 43px 1fr;
      gap: 12px;
      padding: 15px;
    }

    .host-icon {
      width: 42px;
      height: 42px;
    }

    .host-main {
      min-height: 64px;
    }

    .host-meta {
      gap: 12px;
      flex-wrap: wrap;
    }

    .host-detail {
      grid-column: 2;
      border-left: 0;
      border-top: 1px solid var(--line);
      height: auto;
      padding: 12px 0 0;
      display: grid;
      grid-template-columns: 85px 1fr;
      gap: 8px 10px;
    }

    .host-detail .kernel-label {
      margin: 0;
    }
  }
</style>

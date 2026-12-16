<script lang="ts">
  import type { Website } from "../../types/website";

  let {
    website,
    nodeId,
    target,
    reachLabel,
    reachDetail,
    reachTitle,
    reachStatus,
    busy,
    onToggle,
    onDelete,
  }: {
    website: Website;
    nodeId: string;
    target: string;
    reachLabel: string;
    reachDetail: string;
    reachTitle: string;
    reachStatus: "ok" | "unreachable" | "unknown";
    busy: boolean;
    onToggle: () => void;
    onDelete: () => void;
  } = $props();

  const statusLabel = $derived(
    website.state === "error"
      ? "异常"
      : website.state === "pending"
        ? "生效中"
        : website.enabled
          ? "已启用"
          : "已停用",
  );
</script>

<article class="website-row">
  <div class="website-main">
    <strong>{website.domain}</strong>
    <small>反向代理 · {website.id}</small>
    {#if website.state === "error" && website.error}
      <small class="website-error">{website.error}</small>
    {/if}
  </div>
  <div class="website-target">
    <span class="target-head">
      <strong>{target}</strong>
      {#if website.custom_config}
        <span
          class="target-source"
          title="该站点使用自定义配置文件，转发地址取自配置文件中的 proxy_pass"
          >配置文件</span
        >
      {/if}
      <span
        class="reach-badge"
        class:ok={reachStatus === "ok"}
        class:unreachable={reachStatus === "unreachable"}
        class:unknown={reachStatus === "unknown"}
        title={reachTitle}>{reachLabel}</span
      >
    </span>
    <small>{reachDetail}</small>
    {#if website.reachability?.error}
      <small class="website-reach-error">{website.reachability.error}</small>
    {/if}
  </div>
  <span
    class="website-badge"
    class:error={website.state === "error"}
    class:pending={website.state === "pending"}
    class:enabled={website.state !== "error" &&
      website.state !== "pending" &&
      website.enabled}
    class:disabled={website.state !== "error" &&
      website.state !== "pending" &&
      !website.enabled}>{statusLabel}</span
  >
  <div class="website-actions">
    <a
      class="edit-link"
      href={`/nodes/${encodeURIComponent(nodeId)}/websites/${encodeURIComponent(website.id)}/edit`}
      >编辑</a
    >
    <button
      type="button"
      disabled={busy || website.state === "pending"}
      onclick={onToggle}>{website.enabled ? "停用" : "启用"}</button
    >
    <button
      type="button"
      class="danger"
      disabled={busy || website.state === "pending"}
      onclick={onDelete}>删除</button
    >
  </div>
</article>

<style>
  .website-row {
    display: grid;
    grid-template-columns: 1.2fr 1.1fr 100px 190px;
    align-items: center;
    gap: 18px;
    padding: 18px 12px;
    border-top: 1px solid var(--line);
  }
  .website-row strong,
  .website-row small {
    display: block;
  }
  .website-row strong {
    font-size: 13px;
  }
  .website-row small {
    margin-top: 6px;
    color: var(--muted);
    font-size: 11px;
  }
  .website-main strong {
    font-weight: 700;
  }
  .website-target .target-head {
    display: flex;
    align-items: center;
    gap: 8px;
  }
  .website-target .target-head strong {
    min-width: 0;
    overflow-wrap: anywhere;
  }
  .reach-badge,
  .target-source {
    flex: none;
    padding: 3px 8px;
    border-radius: 9px;
    font-size: 10px;
    font-weight: 600;
  }
  .target-source {
    background: #eaf4f8;
    color: #47879a;
  }
  .reach-badge.ok {
    background: #e7f7f0;
    color: #228365;
  }
  .reach-badge.unreachable {
    background: #fdecea;
    color: #b4544a;
  }
  .reach-badge.unknown {
    background: #f0f2f1;
    color: #879691;
  }
  .website-badge {
    justify-self: start;
    padding: 5px 9px;
    border-radius: 10px;
    font-size: 11px;
  }
  .website-badge.enabled {
    background: #e7f7f0;
    color: #228365;
  }
  .website-badge.disabled {
    background: #f0f2f1;
    color: #879691;
  }
  .website-badge.error {
    background: #fff3e5;
    color: #b77b34;
  }
  .website-badge.pending {
    background: #e8f1fb;
    color: #3d6d9e;
  }
  .website-row small.website-error,
  .website-row small.website-reach-error {
    color: #a54c3c;
    overflow-wrap: anywhere;
  }
  .website-actions {
    display: flex;
    align-items: center;
    gap: 4px;
  }
  .website-actions .edit-link {
    padding: 8px 11px;
    border-radius: 7px;
    color: #228365;
    font-size: 12px;
    font-weight: 600;
    text-decoration: none;
    white-space: nowrap;
  }
  .website-actions button {
    padding: 8px 11px;
    border: 0;
    border-radius: 7px;
    background: transparent;
    font: inherit;
    font-size: 12px;
    cursor: pointer;
    color: #228365;
    font-weight: 600;
  }
  .website-actions .danger {
    color: #b45f58;
  }
  .website-actions button:disabled {
    opacity: 0.55;
    cursor: progress;
  }
  :global(html[data-theme="dark"]) .website-row strong {
    color: #e1ece8;
  }
  :global(html[data-theme="dark"]) .website-row {
    border-color: #2c3a36;
  }
  :global(html[data-theme="dark"]) .website-badge.enabled,
  :global(html[data-theme="dark"]) .reach-badge.ok {
    background: #234b3e;
    color: #8ee2c4;
  }
  :global(html[data-theme="dark"]) .website-badge.disabled,
  :global(html[data-theme="dark"]) .reach-badge.unknown {
    background: #303b37;
    color: #b1beb9;
  }
  :global(html[data-theme="dark"]) .website-badge.pending {
    background: #22333f;
    color: #9cc4e4;
  }
  :global(html[data-theme="dark"]) .reach-badge.unreachable {
    background: #382522;
    color: #f0aaa0;
  }
  :global(html[data-theme="dark"]) .website-row small.website-error,
  :global(html[data-theme="dark"]) .website-row small.website-reach-error {
    color: #f0aaa0;
  }
  @media (max-width: 900px) {
    .website-row {
      grid-template-columns: 1fr 1fr;
    }
    .website-actions {
      grid-column: 1 / -1;
    }
  }
  @media (max-width: 560px) {
    .website-row {
      grid-template-columns: 1fr;
    }
    .website-badge {
      justify-self: start;
    }
  }
</style>

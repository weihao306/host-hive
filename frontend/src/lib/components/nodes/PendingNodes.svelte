<script lang="ts">
  import type { PendingNode } from "../../types/agent";
  import { formatDateTime } from "../../utils/format";

  let {
    nodes,
    loading,
    busyId,
    onUpdate,
  }: {
    nodes: PendingNode[];
    loading: boolean;
    busyId: string | null;
    onUpdate: (id: string, action: "approve" | "reject") => void;
  } = $props();
</script>

{#if loading || nodes.length > 0}
  <section class="pending card">
    <div class="section-heading">
      <div>
        <h2>待审批 Agent</h2>
        <p>发现新主机后，请确认是否允许接入。审批通过前不会保存资源指标。</p>
      </div>
      <span class="approval-note">待审批信息仅用于识别</span>
    </div>
    <div class="pending-head">
      <span>主机</span><span>系统 / 架构</span><span>主机 ID</span><span
        >首次上线</span
      ><span></span>
    </div>
    <div class="pending-nodes">
      {#if loading}
        <p class="loading">正在读取待审批节点…</p>
      {:else}
        {#each nodes as node (node.id)}
          <article class="pending-row">
            <div>
              <strong>{node.name || "—"}</strong><small
                >{node.hostname || "—"}</small
              >
            </div>
            <div>
              {node.os || "—"} · {node.arch || "—"}<small>Agent 节点</small>
            </div>
            <code>{node.id.slice(0, 12)}…</code>
            <span>{formatDateTime(node.first_seen_at)}</span>
            <div class="pending-actions">
              <button
                type="button"
                disabled={busyId === node.id}
                onclick={() => onUpdate(node.id, "approve")}>接纳</button
              >
              <button
                type="button"
                disabled={busyId === node.id}
                onclick={() => onUpdate(node.id, "reject")}>拒绝</button
              >
            </div>
          </article>
        {/each}
      {/if}
    </div>
    <p class="pending-foot">
      ⓘ 接纳后才开始接收并保存资源指标；拒绝的主机将被断开，后续相同主机 ID
      的连接也会被拒绝。
    </p>
  </section>
{/if}

<style>
  .pending {
    margin-top: 24px;
    padding: 22px 23px 12px;
  }
  .section-heading {
    display: flex;
    justify-content: space-between;
    align-items: flex-start;
    gap: 16px;
  }
  .section-heading h2 {
    margin: 0;
    font-size: 17px;
  }
  .section-heading p {
    margin: 7px 0 18px;
    color: #82928f;
    font-size: 11px;
  }
  .approval-note {
    padding: 8px 12px;
    border: 1px solid #f4e3c3;
    border-radius: 7px;
    background: #fff9ed;
    color: #a9782e;
    font-size: 10px;
    white-space: nowrap;
  }
  .pending-head,
  .pending-row {
    display: grid;
    grid-template-columns: 1.5fr 1fr 1fr 0.8fr 160px;
    gap: 20px;
    align-items: center;
  }
  .pending-head {
    padding: 12px 8px;
    border-top: 1px solid #ecf1ef;
    color: #82928f;
    font-size: 10px;
  }
  .pending-row {
    min-height: 68px;
    padding: 10px 8px;
    border-top: 1px solid #ecf1ef;
    font-size: 11px;
    color: #405551;
  }
  .pending-row strong,
  .pending-row small {
    display: block;
  }
  .pending-row strong {
    color: #243b37;
    font-size: 12px;
  }
  .pending-row small {
    margin-top: 6px;
    color: #8b9a96;
    font-size: 10px;
  }
  .pending-row code {
    color: #526762;
    font-size: 10px;
  }
  .pending-actions {
    display: flex;
    gap: 8px;
  }
  .pending-actions button {
    border: 0;
    border-radius: 7px;
    padding: 8px 13px;
    background: #e7f7f0;
    color: #228365;
    cursor: pointer;
    font: inherit;
  }
  .pending-actions button + button {
    border: 1px solid #eadede;
    background: #fff;
    color: #a85b55;
  }
  .pending-actions button:disabled {
    opacity: 0.55;
    cursor: wait;
  }
  .pending-foot {
    margin: 10px 0 0;
    padding: 7px 10px;
    border-radius: 6px;
    background: #f7faf8;
    color: #82928f;
    font-size: 10px;
  }
  .loading {
    color: #82928f;
    font-size: 12px;
    padding: 22px;
  }
  :global(html[data-theme="dark"]) .section-heading h2,
  :global(html[data-theme="dark"]) .pending-row strong {
    color: #e1ece8;
  }
  :global(html[data-theme="dark"]) .pending-actions button {
    background: #234b3e;
    color: #8ee2c4;
  }
  :global(html[data-theme="dark"]) .pending-actions button + button {
    background: transparent;
    border-color: #633b33;
    color: #f0aaa0;
  }
  :global(html[data-theme="dark"]) .pending-foot {
    background: #202d29;
  }
  :global(html[data-theme="dark"]) .pending-head,
  :global(html[data-theme="dark"]) .pending-row {
    border-color: #2c3a36;
  }
  @media (max-width: 900px) {
    .pending-head {
      display: none;
    }
    .pending-row {
      grid-template-columns: 1fr auto;
      gap: 8px 12px;
    }
    .pending-row code,
    .pending-row > span {
      display: none;
    }
    .pending-actions {
      grid-column: 1 / -1;
    }
  }
</style>

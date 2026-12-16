<script lang="ts">
  import type { AlertEmail } from "../../types/alertEmail";

  let {
    configs,
    selectedId,
    onEdit,
    onDelete,
  }: {
    configs: AlertEmail[];
    selectedId: string;
    onEdit: (config: AlertEmail) => void;
    onDelete: (config: AlertEmail) => void;
  } = $props();
</script>

{#if configs.length === 0}
  <p class="empty">尚未配置 SMTP，先新增一套配置。</p>
{:else}
  <div class="config-list">
    {#each configs as config (config.id)}
      <div class="config-row" class:selected={selectedId === config.id}>
        <b>{config.name}</b>
        <span>{config.smtp_host}:{config.smtp_port}</span>
        <span
          >{config.from} · {config.to.split(",").filter(Boolean).length} 人</span
        >
        <div class="row-actions">
          <button onclick={() => onEdit(config)}>编辑</button>
          <button class="danger" onclick={() => onDelete(config)}>删除</button>
        </div>
      </div>
    {/each}
  </div>
{/if}

<style>
  .empty {
    color: #82928f;
    font-size: 13px;
  }
  .config-list {
    display: grid;
    gap: 7px;
  }
  .config-row {
    display: grid;
    grid-template-columns: 1.1fr 1.2fr 1.5fr auto;
    align-items: center;
    gap: 18px;
    padding: 13px 14px;
    border-radius: 7px;
    background: #f8faf9;
    font-size: 13px;
  }
  .config-row.selected {
    background: #e6f3ee;
  }
  .row-actions {
    display: flex;
    gap: 7px;
  }
  .row-actions button {
    border: 0;
    border-radius: 7px;
    padding: 10px 15px;
    background: #edf4f1;
    color: #176d56;
    font-weight: 600;
    cursor: pointer;
  }
  .row-actions button.danger {
    color: #b14d4d;
    background: #fff0ef;
  }
  @media (max-width: 760px) {
    .config-row {
      grid-template-columns: 1fr;
    }
    .row-actions {
      justify-content: flex-start;
    }
  }
</style>

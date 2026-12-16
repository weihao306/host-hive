<script lang="ts">
  import { getFileStat } from "../../api/files";
  import { ApiError } from "../../api/client";
  import { formatBytes } from "../../utils/format";
  import type { FileStat } from "../../types/files";

  let {
    nodeId,
    path,
    onclose,
  }: {
    nodeId: string;
    path: string;
    onclose: () => void;
  } = $props();

  let stat = $state<FileStat | null>(null);
  let loading = $state(true);
  let error = $state("");

  function errorText(value: unknown): string {
    if (value instanceof ApiError) return value.message;
    return "无法读取目录，请稍后重试";
  }

  function formatModified(value: string): string {
    if (!value) return "—";
    const date = new Date(value);
    if (Number.isNaN(date.getTime())) return "—";
    const pad = (input: number) => String(input).padStart(2, "0");
    return `${date.getFullYear()}-${pad(date.getMonth() + 1)}-${pad(date.getDate())} ${pad(date.getHours())}:${pad(date.getMinutes())}`;
  }

  $effect(() => {
    let active = true;
    loading = true;
    error = "";
    stat = null;
    void getFileStat(nodeId, path)
      .then((value) => {
        if (active) stat = value;
      })
      .catch((value) => {
        if (active) error = errorText(value);
      })
      .finally(() => {
        if (active) loading = false;
      });
    return () => {
      active = false;
    };
  });
</script>

<div
  class="modal-backdrop"
  role="presentation"
  onclick={(event) => event.target === event.currentTarget && onclose()}
>
  <div class="modal" role="dialog" aria-modal="true" aria-label="文件属性">
    <header>
      <h2>属性</h2>
      <button
        type="button"
        class="close-button"
        onclick={onclose}
        aria-label="关闭">×</button
      >
    </header>
    {#if loading}
      <p class="modal-state">正在读取属性…</p>
    {:else if error}
      <p class="modal-state error-text">{error}</p>
    {:else if stat}
      <dl>
        <div>
          <dt>名称</dt>
          <dd>{stat.name}</dd>
        </div>
        <div>
          <dt>路径</dt>
          <dd class="mono break">{stat.path}</dd>
        </div>
        <div>
          <dt>类型</dt>
          <dd>
            {stat.type === "dir"
              ? "目录"
              : stat.type === "file"
                ? "文件"
                : stat.type === "symlink"
                  ? "符号链接"
                  : "其他"}
          </dd>
        </div>
        <div>
          <dt>大小</dt>
          <dd>
            {stat.type === "dir"
              ? `${formatBytes(stat.total_size)}（${stat.dir_count} 个目录 · ${stat.file_count} 个文件${stat.truncated ? "，统计未完成" : ""}）`
              : formatBytes(stat.size)}
          </dd>
        </div>
        <div>
          <dt>权限</dt>
          <dd class="mono">{stat.mode || "—"}</dd>
        </div>
        <div>
          <dt>所有者</dt>
          <dd>{stat.owner}:{stat.group}</dd>
        </div>
        <div>
          <dt>修改时间</dt>
          <dd>{formatModified(stat.modified_at)}</dd>
        </div>
        {#if stat.symlink}<div>
            <dt>链接目标</dt>
            <dd class="mono break">{stat.symlink}</dd>
          </div>{/if}
      </dl>
    {/if}
  </div>
</div>

<style>
  .modal-backdrop {
    position: fixed;
    inset: 0;
    z-index: 20;
    display: grid;
    place-items: center;
    padding: 24px;
    background: #0b1f1c33;
  }
  .modal {
    width: min(520px, 100%);
    border: 1px solid #dce5e1;
    border-radius: 14px;
    background: #fff;
    box-shadow: 0 18px 48px #0b1f1c2b;
  }
  .modal header {
    display: flex;
    align-items: center;
    justify-content: space-between;
    padding: 18px 22px 12px;
    border-bottom: 1px solid #ecf1ef;
  }
  .modal h2 {
    margin: 0;
    font-size: 15px;
  }
  .close-button {
    width: 28px;
    height: 28px;
    border: 0;
    border-radius: 7px;
    background: #f5f8f6;
    color: #526662;
    font-size: 16px;
    cursor: pointer;
  }
  .modal dl {
    margin: 0;
    padding: 8px 22px 20px;
  }
  .modal dl div {
    display: grid;
    grid-template-columns: 92px 1fr;
    gap: 12px;
    padding: 9px 0;
    border-bottom: 1px solid #f2f6f4;
    font-size: 12px;
  }
  .modal dt {
    color: var(--muted);
  }
  .modal dd {
    margin: 0;
    color: #1c302e;
  }
  .modal .break {
    word-break: break-all;
    white-space: normal;
  }
  .modal-state {
    margin: 0;
    padding: 28px 22px;
    color: var(--muted);
    font-size: 12px;
  }
  .modal-state.error-text {
    color: #a54c3c;
  }
  :global(html[data-theme="dark"]) .modal {
    background: #1a2522;
    border-color: #2c3a36;
    color: #b9c9c3;
  }
  :global(html[data-theme="dark"]) .modal h2,
  :global(html[data-theme="dark"]) .modal dd {
    color: #e1ece8;
  }
  :global(html[data-theme="dark"]) .modal dl div {
    border-color: #26332f;
  }
</style>

<script lang="ts">
  import { onMount } from "svelte";
  import { ApiError } from "../../api/client";
  import { getFileContent, saveFileContent } from "../../api/files";
  import { formatBytes } from "../../utils/format";
  import type { FileContent } from "../../types/files";

  let {
    nodeId,
    path,
    onclose,
    onsaved,
  }: {
    nodeId: string;
    path: string;
    onclose: () => void;
    onsaved: () => void;
  } = $props();

  let file = $state<FileContent | null>(null);
  let content = $state("");
  let loading = $state(true);
  let saving = $state(false);
  let error = $state("");
  let conflict = $state(false);
  let cursor = $state(0);
  let lastSaved = $state("");
  const dirty = $derived(Boolean(file && content !== file.content));
  const lines = $derived(
    content === "" ? ([] as string[]) : content.split("\n"),
  );
  const lineCount = $derived(
    lines.length > 1 && lines.at(-1) === "" ? lines.length - 1 : lines.length,
  );
  const line = $derived(content.slice(0, cursor).split("\n").length);
  const column = $derived(
    (content.slice(0, cursor).split("\n").at(-1)?.length ?? 0) + 1,
  );

  async function load() {
    loading = true;
    error = "";
    conflict = false;
    try {
      file = await getFileContent(nodeId, path);
      content = file.content;
    } catch (cause) {
      error = cause instanceof Error ? cause.message : "无法读取文件";
    } finally {
      loading = false;
    }
  }

  async function save() {
    if (!file?.editable || !dirty || saving) return;
    saving = true;
    error = "";
    conflict = false;
    try {
      file = await saveFileContent(nodeId, {
        path,
        content,
        modified_ns: file.modified_ns,
      });
      content = file.content;
      lastSaved = new Date().toLocaleTimeString("zh-CN", { hour12: false });
      onsaved();
    } catch (cause) {
      error = cause instanceof Error ? cause.message : "保存失败";
      conflict = cause instanceof ApiError && cause.status === 409;
    } finally {
      saving = false;
    }
  }

  function close() {
    if (dirty && !window.confirm("文件有未保存的修改，确定关闭吗？")) return;
    onclose();
  }

  function onKeydown(event: KeyboardEvent) {
    if ((event.ctrlKey || event.metaKey) && event.key.toLowerCase() === "s") {
      event.preventDefault();
      void save();
    } else if (event.key === "Escape") {
      close();
    }
  }

  onMount(() => {
    void load();
  });
</script>

<svelte:window onkeydown={onKeydown} />

<div
  class="backdrop"
  role="presentation"
  onclick={(event) => {
    if (event.target === event.currentTarget) close();
  }}
>
  <div
    class="editor"
    role="dialog"
    aria-modal="true"
    aria-label="文件预览与编辑"
    tabindex="-1"
  >
    <header class="titlebar">
      <div class="file-title">
        <b>{path.split("/").at(-1)}</b><span class="path">{path}</span>
      </div>
      {#if file}<div class="meta">
          <span>UTF-8</span><span>LF</span><span
            >{file.mode} · {file.owner}:{file.group}</span
          ><span>{formatBytes(file.size)} · {file.line_count} 行</span>
        </div>{/if}
      <button
        class="icon"
        type="button"
        aria-label="关闭"
        title="关闭"
        onclick={close}>×</button
      >
    </header>
    {#if file?.reason !== "binary"}
      <div class="toolbar">
        <button
          class="primary"
          type="button"
          disabled={!file?.editable || !dirty || saving}
          onclick={() => void save()}>{saving ? "保存中…" : "保存"}</button
        >
        <button
          type="button"
          disabled={loading || saving}
          onclick={() => {
            if (!dirty || window.confirm("放弃未保存的修改并重新加载？"))
              void load();
          }}>重新加载</button
        >
        {#if file && !file.editable}<span class="readonly"
            >{file.reason === "too_large"
              ? "文件超过 5 MiB，仅支持只读查看"
              : "白名单设置为只读"}</span
          >{/if}
      </div>
    {/if}
    {#if conflict}
      <div class="notice conflict">
        <div>
          <b>磁盘上的文件已被其他进程修改</b><small
            >保存已停止，避免覆盖新内容。重新加载后可查看磁盘上的版本。</small
          >
        </div>
        <button
          type="button"
          onclick={() => {
            if (!dirty || window.confirm("放弃未保存的修改并重新加载？"))
              void load();
          }}>重新加载</button
        >
      </div>
    {:else if error}<div class="notice error" role="alert">{error}</div>{/if}
    {#if loading}<div class="state">
        正在读取文件…
      </div>{:else if file?.reason === "binary"}
      <div class="state unavailable" role="status">
        <b>无法预览</b><span
          >检测到二进制文件，请下载后使用对应的应用打开。</span
        >
      </div>
    {:else if file}
      <div class="code-area">
        <div class="gutter" aria-hidden="true">
          {#each Array.from({ length: Math.max(1, lineCount) }, (_, i) => i + 1) as number}<span
              >{number}</span
            >{/each}
        </div>
        <textarea
          aria-label="文件内容"
          spellcheck="false"
          autocapitalize="off"
          autocomplete="off"
          bind:value={content}
          readonly={!file.editable}
          onkeyup={(event) => {
            cursor = event.currentTarget.selectionStart;
          }}
          onclick={(event) => {
            cursor = event.currentTarget.selectionStart;
          }}
          onselect={(event) => {
            cursor = event.currentTarget.selectionStart;
          }}
          oninput={(event) => {
            cursor = event.currentTarget.selectionStart;
          }}></textarea>
      </div>
    {/if}
    {#if file?.reason !== "binary"}
      <footer class="status">
        <span>行 {line}, 列 {column}</span><span>UTF-8</span><span>LF</span
        ><span>{lineCount} 行</span><span class:changed={dirty}
          >{dirty
            ? "已修改 · 未保存"
            : lastSaved
              ? `上次保存 ${lastSaved}`
              : "未修改"}</span
        >
      </footer>
      <div class="footer">
        <span>Ctrl+S 保存 · 关闭时会确认未保存的修改</span>
        <div>
          <button type="button" onclick={close}>取消</button><button
            class="primary"
            type="button"
            disabled={!file?.editable || !dirty || saving}
            onclick={() => void save()}>保存</button
          >
        </div>
      </div>
    {:else}
      <div class="footer binary-footer">
        <span>二进制文件不支持预览</span>
        <div><button type="button" onclick={close}>关闭</button></div>
      </div>
    {/if}
  </div>
</div>

<style>
  .backdrop {
    position: fixed;
    inset: 0;
    z-index: 50;
    display: grid;
    place-items: center;
    padding: 24px;
    background: #0a1211a8;
  }
  .editor {
    display: flex;
    flex-direction: column;
    width: min(1100px, 100%);
    height: min(884px, calc(100vh - 48px));
    overflow: hidden;
    border: 1px solid #d7e2dd;
    border-radius: 10px;
    background: #fff;
    box-shadow: 0 18px 60px #0004;
    color: #1c302e;
  }
  .titlebar {
    display: flex;
    align-items: center;
    gap: 14px;
    padding: 16px 20px;
    border-bottom: 1px solid #e0e9e5;
  }
  .file-title {
    min-width: 0;
    display: grid;
    gap: 4px;
  }
  .file-title b {
    font-size: 14px;
  }
  .path {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
    color: #82928f;
    font:
      11px ui-monospace,
      monospace;
  }
  .meta {
    display: flex;
    gap: 7px;
    flex-wrap: wrap;
  }
  .meta span {
    padding: 4px 7px;
    border-radius: 10px;
    background: #f0f2f1;
    color: #758580;
    font-size: 10px;
    white-space: nowrap;
  }
  .icon {
    margin-left: auto;
    flex: none;
    width: 30px;
    height: 30px;
    border: 0;
    background: transparent;
    color: #71817c;
    font-size: 22px;
    cursor: pointer;
  }
  .toolbar,
  .footer {
    display: flex;
    align-items: center;
    gap: 8px;
    padding: 10px 20px;
    border-bottom: 1px solid #e0e9e5;
  }
  .toolbar button,
  .footer button,
  .notice button {
    height: 32px;
    padding: 0 13px;
    border: 1px solid #d2ded8;
    border-radius: 7px;
    background: #fff;
    color: #526662;
    font-size: 11px;
    cursor: pointer;
  }
  .toolbar button:disabled,
  .footer button:disabled {
    opacity: 0.5;
    cursor: default;
  }
  .toolbar .primary,
  .footer .primary {
    border-color: #173e37;
    background: #173e37;
    color: #f4fffc;
  }
  .readonly {
    margin-left: auto;
    color: #a36d2c;
    font-size: 11px;
  }
  .notice {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 16px;
    margin: 10px 20px;
    padding: 10px 14px;
    border: 1px solid #f1e2c7;
    border-radius: 8px;
    background: #fff8ec;
    color: #8e692f;
    font-size: 11px;
  }
  .notice div {
    display: grid;
    gap: 4px;
  }
  .notice small {
    color: #a07838;
  }
  .notice.error {
    border-color: #f0ceca;
    background: #fff5f3;
    color: #a54c3c;
  }
  .code-area {
    flex: 1;
    min-height: 0;
    display: flex;
    margin: 0 20px 10px;
    border: 1px solid #e4ebe8;
    border-radius: 8px;
    background: #fdfefd;
    overflow: auto;
  }
  .gutter {
    flex: none;
    display: flex;
    flex-direction: column;
    min-width: 48px;
    padding: 12px 10px;
    background: #f4f8f6;
    border-right: 1px solid #e4ebe8;
    color: #a8b5b1;
    text-align: right;
    font:
      12px/22px ui-monospace,
      monospace;
    user-select: none;
  }
  .code-area textarea {
    flex: 1;
    min-width: 0;
    min-height: 100%;
    resize: none;
    padding: 12px 14px;
    border: 0;
    outline: 0;
    background: transparent;
    color: #30413e;
    white-space: pre;
    overflow: auto;
    tab-size: 4;
    font:
      12px/22px ui-monospace,
      SFMono-Regular,
      Consolas,
      monospace;
  }
  .state {
    flex: 1;
    display: grid;
    place-items: center;
    color: #82928f;
    font-size: 12px;
  }
  .status {
    display: flex;
    gap: 0;
    padding: 9px 20px;
    background: #f4f8f6;
    color: #5d7370;
    font:
      10px ui-monospace,
      monospace;
  }
  .status span {
    padding: 0 12px;
    border-right: 1px solid #dde7e3;
  }
  .status span:first-child {
    padding-left: 0;
  }
  .status span:last-child {
    margin-left: auto;
    border: 0;
  }
  .status .changed {
    color: #b77b34;
  }
  .footer {
    justify-content: space-between;
    border-top: 1px solid #e0e9e5;
    border-bottom: 0;
    color: #82928f;
    font-size: 10px;
  }
  .footer div {
    display: flex;
    gap: 8px;
  }
  @media (max-width: 700px) {
    .backdrop {
      padding: 8px;
    }
    .editor {
      height: calc(100vh - 16px);
    }
    .titlebar {
      align-items: flex-start;
      flex-wrap: wrap;
      padding: 12px;
    }
    .meta {
      order: 3;
      width: 100%;
    }
    .toolbar,
    .footer {
      padding: 9px 12px;
    }
    .footer > span {
      max-width: 50%;
    }
    .status {
      overflow: auto;
      white-space: nowrap;
    }
    .status span {
      padding: 0 7px;
    }
  }
  :global(html[data-theme="dark"]) .editor {
    background: #1a2522;
    border-color: #2c3a36;
    color: #e1ece8;
  }
  :global(html[data-theme="dark"]) .titlebar,
  :global(html[data-theme="dark"]) .footer {
    border-color: #2c3a36;
  }
  :global(html[data-theme="dark"]) .toolbar button,
  :global(html[data-theme="dark"]) .footer button {
    background: #202d29;
    border-color: #364640;
    color: #d1ded9;
  }
  :global(html[data-theme="dark"]) .toolbar .primary,
  :global(html[data-theme="dark"]) .footer .primary {
    background: #173e37;
  }
  :global(html[data-theme="dark"]) .code-area {
    background: #19231f;
    border-color: #364640;
  }
  :global(html[data-theme="dark"]) .gutter,
  :global(html[data-theme="dark"]) .status {
    background: #202d29;
    border-color: #364640;
  }
  :global(html[data-theme="dark"]) .code-area textarea {
    color: #d1ded9;
  }
</style>

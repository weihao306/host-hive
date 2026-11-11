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
  let readOnlyMode = $state(false);
  let findOpen = $state(false);
  let findText = $state("");
  let replaceText = $state("");
  let matchCase = $state(false);
  let matchIndex = $state(0);
  let diskContent = $state("");
  let diffOpen = $state(false);
  let diffLoading = $state(false);
  let cursor = $state(0);
  let lastSaved = $state("");
  let textarea = $state<HTMLTextAreaElement>();
  const dirty = $derived(Boolean(file && content !== file.content));
  const canEdit = $derived(
    Boolean(file?.editable && !readOnlyMode && !conflict),
  );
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
      readOnlyMode = !file.editable;
      cursor = 0;
    } catch (cause) {
      error = cause instanceof Error ? cause.message : "无法读取文件";
    } finally {
      loading = false;
    }
  }

  async function save() {
    if (!file?.editable || !dirty || saving || conflict) return;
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
      if (findOpen) findOpen = false;
      else close();
    } else if (
      (event.ctrlKey || event.metaKey) &&
      event.key.toLowerCase() === "f"
    ) {
      event.preventDefault();
      findOpen = !findOpen;
    }
  }

  function findMatches(): number[] {
    if (!findText) return [];
    const haystack = matchCase ? content : content.toLocaleLowerCase();
    const needle = matchCase ? findText : findText.toLocaleLowerCase();
    const matches: number[] = [];
    let from = 0;
    while (from <= haystack.length - needle.length) {
      const index = haystack.indexOf(needle, from);
      if (index < 0) break;
      matches.push(index);
      from = index + needle.length;
    }
    return matches;
  }

  function findNext(direction = 1) {
    const matches = findMatches();
    if (!matches.length) return;
    const next =
      direction > 0
        ? (matches.find((index) => index >= cursor) ?? matches[0])
        : ([...matches].reverse().find((index) => index < cursor) ??
          matches.at(-1)!);
    matchIndex = matches.indexOf(next) + 1;
    cursor = next;
    requestAnimationFrame(() => {
      textarea?.focus();
      textarea?.setSelectionRange(next, next + findText.length);
    });
  }

  function replaceCurrent() {
    const match = findMatches().find((index) => index === cursor);
    if (match === undefined) return findNext();
    content =
      content.slice(0, match) +
      replaceText +
      content.slice(match + findText.length);
    cursor = match + replaceText.length;
    findNext();
  }

  function replaceAll() {
    if (!findText) return;
    const escaped = findText.replace(/[.*+?^${}()|[\\]\\]/g, "\\$&");
    content = content.replace(
      new RegExp(escaped, matchCase ? "g" : "gi"),
      () => replaceText,
    );
  }

  function formatText() {
    if (!file?.path.toLowerCase().endsWith(".conf")) return;
    const indent = " ".repeat(4);
    let depth = 0;
    let quote = "";
    content = content
      .split("\n")
      .map((raw) => {
        const text = raw.trim();
        if (!text) return raw;
        if (text.startsWith("#")) return indent.repeat(depth) + text;
        if (text.startsWith("}")) depth = Math.max(0, depth - 1);
        const result = indent.repeat(depth) + text;
        let opens = 0;
        let closes = 0;
        let escaped = false;
        for (const char of text) {
          if (escaped) {
            escaped = false;
            continue;
          }
          if (char === "\\") {
            escaped = true;
            continue;
          }
          if (quote) {
            if (char === quote) quote = "";
            continue;
          }
          if (char === "'" || char === '"') {
            quote = char;
            continue;
          }
          if (char === "#") break;
          if (char === "{") opens++;
          if (char === "}") closes++;
        }
        depth = Math.max(0, depth + opens - closes);
        return result;
      })
      .join("\n");
  }

  async function compareDisk() {
    diffLoading = true;
    try {
      const latest = await getFileContent(nodeId, path);
      diskContent = latest.content;
      diffOpen = true;
    } catch (cause) {
      error = cause instanceof Error ? cause.message : "无法读取磁盘版本";
    } finally {
      diffLoading = false;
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
          disabled={!canEdit || !dirty || saving}
          onclick={() => void save()}>{saving ? "保存中…" : "保存"}</button
        >
        <button
          type="button"
          onclick={() => (findOpen = !findOpen)}
          aria-expanded={findOpen}>查找替换</button
        >
        <button type="button" onclick={formatText} disabled={!canEdit}
          >格式化</button
        >
        <label class="readonly-toggle"
          ><input
            type="checkbox"
            bind:checked={readOnlyMode}
            disabled={!file?.editable}
          /> 只读模式</label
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
            >保存已停止，避免覆盖磁盘上的新内容。请重新加载磁盘版本后再继续编辑。</small
          >
        </div>
        <button
          type="button"
          onclick={() => void compareDisk()}
          disabled={diffLoading}>对比差异</button
        >
        <button
          type="button"
          onclick={() => {
            if (!dirty || window.confirm("放弃未保存的修改并重新加载？"))
              void load();
          }}>重新加载</button
        >
      </div>
    {:else if error}<div class="notice error" role="alert">{error}</div>{/if}
    {#if diffOpen}
      <dialog class="diff-view" open aria-label="文件差异">
        <header>
          <b>文件差异</b><button
            type="button"
            aria-label="关闭差异"
            onclick={() => (diffOpen = false)}>×</button
          >
        </header>
        <div class="diff-columns">
          <div>
            <h3>编辑内容</h3>
            <pre>{content}</pre>
          </div>
          <div>
            <h3>磁盘内容</h3>
            <pre>{diskContent}</pre>
          </div>
        </div>
      </dialog>
    {/if}
    {#if findOpen}
      <div class="find-panel" role="region" aria-label="查找替换">
        <div class="find-row">
          <input
            aria-label="查找"
            placeholder="查找"
            bind:value={findText}
            oninput={() => {
              matchIndex = 0;
              findNext();
            }}
          /><span
            >{findMatches().length
              ? `${matchIndex || 1} / ${findMatches().length}`
              : "无匹配"}</span
          ><button
            type="button"
            aria-label="上一个匹配"
            onclick={() => findNext(-1)}>↑</button
          ><button
            type="button"
            aria-label="下一个匹配"
            onclick={() => findNext()}>↓</button
          ><button
            type="button"
            class:active={matchCase}
            onclick={() => (matchCase = !matchCase)}>Aa</button
          >
        </div>
        <div class="find-row">
          <input
            aria-label="替换为"
            placeholder="替换为…"
            bind:value={replaceText}
          /><button
            type="button"
            onclick={replaceCurrent}
            disabled={!canEdit || !findText}>替换</button
          ><button
            type="button"
            onclick={replaceAll}
            disabled={!canEdit || !findText}>全部</button
          >
        </div>
      </div>
    {/if}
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
          bind:this={textarea}
          readonly={!canEdit}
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
          }}
          onkeydown={(event) => {
            if (event.key === "Tab" && canEdit) {
              event.preventDefault();
              const start = event.currentTarget.selectionStart;
              const end = event.currentTarget.selectionEnd;
              content = content.slice(0, start) + "    " + content.slice(end);
              cursor = start + 4;
              requestAnimationFrame(() =>
                textarea?.setSelectionRange(cursor, cursor),
              );
            }
          }}></textarea>
      </div>
    {/if}
    {#if file?.reason !== "binary"}
      <footer class="status">
        <span>行 {line}, 列 {column}</span><span>空格: 4</span><span>UTF-8</span
        ><span>LF</span><span
          >{path.toLowerCase().endsWith(".conf") ? "nginx" : "纯文本"}</span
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
            disabled={!canEdit || !dirty || saving}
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
  .readonly-toggle {
    display: flex;
    align-items: center;
    gap: 6px;
    margin-left: auto;
    color: #526662;
    font-size: 11px;
    white-space: nowrap;
  }
  .readonly-toggle input {
    accent-color: #228365;
  }
  .find-panel {
    position: absolute;
    z-index: 2;
    top: 166px;
    right: max(calc((100% - 1100px) / 2 + 36px), 36px);
    display: grid;
    gap: 8px;
    width: min(360px, calc(100vw - 40px));
    padding: 12px;
    border: 1px solid #dce5e1;
    border-radius: 9px;
    background: #fff;
    box-shadow: 0 10px 30px #0b1f1c29;
  }
  .find-row {
    display: flex;
    align-items: center;
    gap: 5px;
  }
  .find-row input {
    min-width: 0;
    flex: 1;
    height: 30px;
    padding: 0 9px;
    border: 1px solid #e1ebe7;
    border-radius: 6px;
    background: #f5f8f6;
    color: #1c302e;
    font:
      11px ui-monospace,
      monospace;
  }
  .find-row span {
    color: #82928f;
    font-size: 10px;
    white-space: nowrap;
  }
  .find-row button {
    height: 30px;
    min-width: 30px;
    padding: 0 7px;
    border: 1px solid #e1ebe7;
    border-radius: 6px;
    background: #f5f8f6;
    color: #526662;
    font-size: 10px;
    cursor: pointer;
  }
  .find-row button.active {
    background: #eaf7f1;
    color: #228365;
  }
  .diff-view {
    position: absolute;
    z-index: 4;
    inset: 20% max(calc((100% - 900px) / 2), 24px);
    display: flex;
    flex-direction: column;
    min-height: 240px;
    border: 1px solid #dce5e1;
    border-radius: 9px;
    background: #fff;
    box-shadow: 0 18px 50px #0b1f1c38;
  }
  .diff-view > header {
    display: flex;
    justify-content: space-between;
    align-items: center;
    padding: 12px 16px;
    border-bottom: 1px solid #e4ebe8;
  }
  .diff-view > header button {
    border: 0;
    background: transparent;
    color: #526662;
    font-size: 20px;
    cursor: pointer;
  }
  .diff-columns {
    display: grid;
    grid-template-columns: 1fr 1fr;
    min-height: 0;
    flex: 1;
  }
  .diff-columns > div {
    min-width: 0;
    overflow: auto;
    padding: 12px;
  }
  .diff-columns > div + div {
    border-left: 1px solid #e4ebe8;
  }
  .diff-columns h3 {
    margin: 0 0 8px;
    color: #82928f;
    font-size: 11px;
    font-weight: 600;
  }
  .diff-columns pre {
    margin: 0;
    white-space: pre-wrap;
    overflow-wrap: anywhere;
    font:
      12px/1.6 ui-monospace,
      monospace;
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
    .diff-view {
      inset: 18% 10px;
    }
    .diff-columns {
      grid-template-columns: 1fr;
      grid-template-rows: 1fr 1fr;
    }
    .diff-columns > div + div {
      border-left: 0;
      border-top: 1px solid #e4ebe8;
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
  :global(html[data-theme="dark"]) .find-panel {
    background: #202d29;
    border-color: #364640;
  }
  :global(html[data-theme="dark"]) .diff-view {
    background: #202d29;
    border-color: #364640;
    color: #e1ece8;
  }
  :global(html[data-theme="dark"]) .find-row input,
  :global(html[data-theme="dark"]) .find-row button {
    background: #1a2522;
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

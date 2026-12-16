<script lang="ts">
  // 站点配置文件分区：读取、编辑与保存配置原文，含轻量 Nginx 着色与行号对齐。
  // 内容与草稿保存在父页面的 store（跨分区切换保留），分区内瞬时状态由本组件持有。
  import { getWebsiteConfig, saveWebsiteConfig } from "../../api/websites";
  import { ApiError } from "../../api/client";
  import type { Website, WebsiteConfig } from "../../types/website";

  type ConfigStore = {
    view: WebsiteConfig | null;
    content: string;
    saved: string;
    loadError: string;
    error: string;
    errorLine: number;
    notice: string;
  };

  // busy 回传给父页面，用于页头「保存并应用」按钮的禁用与文案。
  type ConfigMeta = { busy: boolean };

  let {
    nodeID,
    websiteID,
    agentMode,
    site,
    store,
    meta,
    saveSignal,
    onApplied,
  }: {
    nodeID: string;
    websiteID: string;
    agentMode: boolean;
    site: Website | null;
    store: ConfigStore;
    meta: ConfigMeta;
    saveSignal: number;
    onApplied: (view: WebsiteConfig) => void;
  } = $props();

  let savingConfig = $state(false);
  let configInputEl = $state<HTMLTextAreaElement | null>(null);
  let configHighlightEl = $state<HTMLPreElement | null>(null);
  let configGutterEl = $state<HTMLDivElement | null>(null);

  const configView = $derived(store.view);
  const configDirty = $derived(store.content !== store.saved);
  const configLineCount = $derived(store.content.split("\n").length);
  const configLineNumbers = $derived(
    Array.from({ length: configLineCount }, (_, index) =>
      String(index + 1).padStart(
        Math.max(2, String(configLineCount).length),
        "0",
      ),
    ),
  );
  const highlightedConfig = $derived(highlightNginx(store.content));
  // 编辑区高度随内容行数自适应：内容不足 16 行时保持最小高度，超出后按行高整页展开，
  // 避免内容在固定高度的中途被截断、剩余区域留白。
  const configAreaPadding = 24;
  const configAreaHeight = $derived(
    Math.max(382, configLineCount * 22 + configAreaPadding),
  );
  const configSourceLabel = $derived.by(() => {
    switch (store.view?.source) {
      case "file":
        return "已加载";
      case "saved":
        return "期望配置";
      case "preview":
        return "未生成";
      default:
        return "正在读取";
    }
  });

  $effect(() => {
    meta.busy = savingConfig;
  });

  // 挂载或缓存被父页面失效时读取配置内容。
  $effect(() => {
    if (store.view === null && store.loadError === "") void loadConfig();
  });

  let handledSaveSignal = $state(0);
  $effect(() => {
    if (saveSignal > handledSaveSignal) {
      handledSaveSignal = saveSignal;
      void saveConfig();
    }
  });

  function clearMessages() {
    store.error = "";
    store.errorLine = 0;
    store.notice = "";
  }

  function applyConfigView(view: WebsiteConfig) {
    store.view = view;
    store.content = view.content;
    store.saved = view.content;
    clearMessages();
  }

  async function loadConfig() {
    store.loadError = "";
    try {
      applyConfigView(await getWebsiteConfig(nodeID, websiteID));
    } catch (error) {
      store.loadError =
        error instanceof ApiError
          ? error.status === 404
            ? "没有找到该网站或节点。"
            : error.status === 0
              ? "无法连接控制中心。请确认服务正在运行后重试。"
              : error.message
          : error instanceof Error
            ? error.message
            : "配置文件接口暂时不可用。";
    }
  }

  async function submitConfig(event: SubmitEvent) {
    event.preventDefault();
    await saveConfig();
  }

  async function saveConfig() {
    if (store.view === null || savingConfig) return;
    clearMessages();
    savingConfig = true;
    try {
      const view = await saveWebsiteConfig(nodeID, websiteID, store.content);
      applyConfigView(view);
      store.notice = view.task_id
        ? "已排队配置下发任务，Agent 受理后应用。"
        : "配置已通过 nginx -t 校验并应用。";
      // 同步网站状态，顶栏与列表页保持一致。
      onApplied(view);
    } catch (error) {
      store.error =
        error instanceof Error ? error.message : "保存配置文件失败。";
      if (error instanceof ApiError) store.errorLine = error.line ?? 0;
    } finally {
      savingConfig = false;
      if (store.errorLine > 0) scrollToConfigError();
    }
  }

  // 恢复自动生成：提交空内容，节点按当前基础配置重新渲染 server 块。
  async function resetConfig() {
    if (store.view === null || !store.view.custom || savingConfig) return;
    if (
      !window.confirm(
        "恢复为按基础配置自动生成的内容？当前自定义配置将被覆盖。",
      )
    ) {
      return;
    }
    store.content = "";
    await saveConfig();
  }

  // 编辑器行高与样式保持一致，定位出错行时按行数计算滚动位置。
  const configLineHeight = 22;
  function scrollToConfigError() {
    if (configInputEl === null || store.errorLine <= 0) return;
    const line = Math.max(0, store.errorLine - 3);
    configInputEl.scrollTop = line * configLineHeight;
    syncConfigScroll();
  }

  // 着色层与行号列跟随输入框滚动，保证行对齐。
  function syncConfigScroll() {
    if (configInputEl === null) return;
    if (configHighlightEl !== null) {
      configHighlightEl.scrollTop = configInputEl.scrollTop;
      configHighlightEl.scrollLeft = configInputEl.scrollLeft;
    }
    if (configGutterEl !== null) {
      configGutterEl.scrollTop = configInputEl.scrollTop;
    }
  }

  // 转义 HTML，配置内容必须经过转义后才能进入着色层。
  function escapeHTML(value: string): string {
    return value
      .replace(/&/g, "&amp;")
      .replace(/</g, "&lt;")
      .replace(/>/g, "&gt;");
  }

  // 轻量 Nginx 语法着色：区分注释、字符串、变量、行首指令与分隔符，不解析完整语法。
  function highlightNginx(source: string): string {
    return source.split("\n").map(highlightNginxLine).join("\n");
  }

  function highlightNginxLine(line: string): string {
    const directive = /^(\s*)([A-Za-z_][A-Za-z0-9_-]*)/.exec(line);
    if (directive) {
      return (
        escapeHTML(directive[1]) +
        `<span class="tok-directive">${escapeHTML(directive[2])}</span>` +
        scanNginxTokens(line.slice(directive[0].length))
      );
    }
    return scanNginxTokens(line);
  }

  const nginxTokenBreaks = "\"'{};#$";

  function scanNginxTokens(line: string): string {
    let out = "";
    let index = 0;
    while (index < line.length) {
      const char = line[index];
      if (char === "#") {
        out += `<span class="tok-comment">${escapeHTML(line.slice(index))}</span>`;
        break;
      }
      if (char === '"' || char === "'") {
        const end = findStringEnd(line, index);
        out += `<span class="tok-string">${escapeHTML(line.slice(index, end))}</span>`;
        index = end;
        continue;
      }
      if (char === "$") {
        const match = /^\$[A-Za-z_][A-Za-z0-9_]*|^\$\{[^}]*\}/.exec(
          line.slice(index),
        );
        const text = match ? match[0] : "$";
        out += `<span class="tok-var">${escapeHTML(text)}</span>`;
        index += text.length;
        continue;
      }
      if (char === "{" || char === "}" || char === ";") {
        out += `<span class="tok-punct">${char}</span>`;
        index += 1;
        continue;
      }
      let end = index;
      while (end < line.length && !nginxTokenBreaks.includes(line[end])) {
        end += 1;
      }
      out += escapeHTML(line.slice(index, end));
      index = end;
    }
    return out;
  }

  // 返回字符串字面量的结束位置（含引号）；未闭合时到行尾。
  function findStringEnd(line: string, start: number): number {
    const quote = line[start];
    let index = start + 1;
    while (index < line.length) {
      if (line[index] === "\\") {
        index += 2;
        continue;
      }
      if (line[index] === quote) return index + 1;
      index += 1;
    }
    return line.length;
  }
</script>

<form onsubmit={submitConfig}>
  <section class="editor-card config-card" aria-label="站点配置文件">
    <header class="config-heading">
      <h2>Nginx 配置</h2>
      <p class="config-source">
        <span
          class="source-dot"
          class:ok={configView?.source === "file"}
          aria-hidden="true"
        ></span>
        <span>{configSourceLabel}</span>
        <span class="config-path">{configView?.path || "…"}</span>
      </p>
    </header>

    <div class="config-note" role="note">
      <p>
        可直接修改完整配置；保存时先执行 nginx -t，校验通过后
        reload，失败时保留当前内容。
      </p>
      <p class="config-note-sub">
        {#if agentMode}
          Agent 节点：保存后排队 website.apply，由 Agent
          在本机校验并应用，失败时站点标记异常并保留原配置。
        {:else}
          本机节点：nginx -t 通过后 reload；失败时保留原配置并显示错误位置。
        {/if}
        {#if site && !site.enabled}
          站点已停用：保存的内容暂不写入 Nginx，重新启用后才会应用与校验。
        {/if}
      </p>
    </div>

    {#if store.loadError !== ""}
      <div class="error" role="alert">
        {store.loadError}
        <button
          type="button"
          class="retry-button"
          onclick={() => void loadConfig()}>重试</button
        >
      </div>
    {:else if configView === null}
      <p class="loading">正在读取配置文件…</p>
    {:else}
      <div class="code-editor">
        <div class="code-gutter" bind:this={configGutterEl} aria-hidden="true">
          {#each configLineNumbers as number, index (index)}
            <span
              class="gutter-line"
              class:has-error={store.errorLine === index + 1}>{number}</span
            >
          {/each}
        </div>
        <div class="code-area" style="--code-area-height: {configAreaHeight}px">
          <pre
            class="code-highlight"
            bind:this={configHighlightEl}
            aria-hidden="true">{@html highlightedConfig}</pre>
          <textarea
            class="code-input"
            bind:this={configInputEl}
            bind:value={store.content}
            spellcheck="false"
            wrap="off"
            aria-label="Nginx 配置内容"
            onscroll={syncConfigScroll}></textarea>
        </div>
      </div>

      <div class="config-footer">
        <p class="config-status" role="status">
          {#if store.error !== ""}
            <span class="status-dot danger" aria-hidden="true"></span>
            <span>
              {#if store.errorLine > 0}第 {store.errorLine} 行：{/if}{store.error}
            </span>
          {:else if configDirty}
            <span class="status-dot warn" aria-hidden="true"></span>
            <span>修改未保存 · 保存前将校验配置并显示错误位置</span>
          {:else if store.notice !== ""}
            <span class="status-dot ok" aria-hidden="true"></span>
            <span>{store.notice}</span>
          {:else}
            <span class="status-dot ok" aria-hidden="true"></span>
            <span>内容与节点一致</span>
          {/if}
        </p>
        <div class="config-actions">
          {#if configView.custom}
            <button
              type="button"
              class="reset-button"
              disabled={savingConfig}
              onclick={() => void resetConfig()}>恢复自动生成</button
            >
          {/if}
          <button type="submit" class="save-button" disabled={savingConfig}>
            {savingConfig ? "正在保存…" : "保存并应用配置"}</button
          >
        </div>
      </div>
    {/if}
  </section>
</form>

<style>
  .editor-card {
    padding: 24px 32px 28px;
    border: 1px solid var(--line);
    border-radius: 12px;
    background: var(--surface, #fff);
    box-shadow: 0 5px 14px rgba(24, 58, 54, 0.04);
  }

  .error {
    margin: 0 0 18px;
    padding: 11px 14px;
    border: 1px solid #f0d2cc;
    border-radius: 8px;
    background: #fff1ef;
    color: #a54c3c;
    font-size: 11px;
  }

  .retry-button {
    margin-left: 10px;
    padding: 3px 10px;
    border: 1px solid #e4bcb2;
    border-radius: 6px;
    background: transparent;
    color: #a54c3c;
    font: inherit;
    cursor: pointer;
  }

  .loading {
    padding: 42px 10px;
    text-align: center;
    color: var(--muted);
    font-size: 13px;
  }

  .config-heading {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 12px;
    padding: 12px 16px;
    border-bottom: 1px solid var(--line);
    border-radius: 11px 11px 0 0;
    background: #f4f8f6;
  }

  .config-heading h2 {
    margin: 0;
    color: #228365;
    font-size: 12px;
  }

  .config-source {
    display: flex;
    align-items: center;
    gap: 6px;
    margin: 0;
    color: #228365;
    font-size: 11px;
    min-width: 0;
  }

  .source-dot {
    width: 6px;
    height: 6px;
    flex: none;
    border-radius: 50%;
    background: #9fb2ac;
  }

  .source-dot.ok {
    background: #27b98f;
  }

  .config-path {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
    font-family: ui-monospace, SFMono-Regular, Consolas, monospace;
  }

  .config-note {
    margin: 16px 0 0;
    padding: 11px 13px;
    border: 1px solid #dceee6;
    border-radius: 8px;
    background: #f1f8f5;
  }

  .config-note p {
    margin: 0;
    color: #385e52;
    font-size: 11px;
    font-weight: 600;
    line-height: 1.6;
  }

  .config-note .config-note-sub {
    margin-top: 3px;
    color: #71817c;
    font-weight: 400;
    font-size: 10px;
  }

  /* 编辑器主体：深色代码区 + 行号列，行高与字体必须完全一致才能对齐。 */
  .code-editor {
    display: grid;
    grid-template-columns: 58px minmax(0, 1fr);
    margin: 16px 0 0;
    border: 1px solid #54d6b0;
    border-radius: 8px;
    background: #182b2a;
    overflow: hidden;
  }

  .code-gutter {
    padding: 12px 0 12px 14px;
    background: #203936;
    overflow: hidden;
    color: #66827a;
    font-family: ui-monospace, SFMono-Regular, Consolas, monospace;
    font-size: 12px;
    line-height: 22px;
    text-align: right;
    user-select: none;
  }

  .gutter-line {
    display: block;
    padding-right: 10px;
    font-variant-numeric: tabular-nums;
  }

  .gutter-line.has-error {
    color: #ff9c93;
    font-weight: 700;
  }

  .code-area {
    position: relative;
    min-width: 0;
    /* 高度由内容行数决定（组件内联设置 --code-area-height），窄屏回退到较小的最小值。 */
    height: max(var(--code-area-height, 382px), 320px);
  }

  .code-highlight,
  .code-input {
    position: absolute;
    inset: 0;
    margin: 0;
    padding: 12px 14px;
    border: 0;
    font-family: ui-monospace, SFMono-Regular, Consolas, monospace;
    font-size: 12px;
    line-height: 22px;
    white-space: pre;
    word-break: normal;
    overflow: auto;
    tab-size: 4;
  }

  .code-highlight {
    overflow: hidden;
    color: #d6e8e2;
    pointer-events: none;
  }

  .code-input {
    background: transparent;
    color: transparent;
    caret-color: #54d6b0;
    resize: none;
    outline: none;
  }

  .code-input::selection {
    background: rgba(84, 214, 176, 0.25);
  }

  :global(.code-highlight .tok-comment) {
    color: #66827a;
  }

  :global(.code-highlight .tok-string) {
    color: #e8c88a;
  }

  :global(.code-highlight .tok-var) {
    color: #b4e9d8;
  }

  :global(.code-highlight .tok-directive) {
    color: #b4e9d8;
    font-weight: 600;
  }

  :global(.code-highlight .tok-punct) {
    color: #8fb6ab;
  }

  .config-footer {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 14px;
    margin-top: 14px;
  }

  .config-status {
    display: flex;
    align-items: center;
    gap: 8px;
    margin: 0;
    padding: 11px 13px;
    border: 1px solid #dde8e3;
    border-radius: 7px;
    background: #fafcfa;
    color: #806b4c;
    font-size: 11px;
    min-width: 0;
  }

  .status-dot {
    width: 8px;
    height: 8px;
    flex: none;
    border-radius: 50%;
    background: #e6a63a;
  }

  .status-dot.ok {
    background: #27b98f;
  }

  .status-dot.danger {
    background: #d96c5c;
  }

  .config-status span:last-child {
    overflow-wrap: anywhere;
  }

  .config-actions {
    display: flex;
    gap: 10px;
    flex: none;
  }

  .reset-button {
    padding: 9px 16px;
    border: 1px solid #d2ded8;
    border-radius: 7px;
    background: var(--surface, #fff);
    color: #526662;
    font: inherit;
    font-size: 12px;
    cursor: pointer;
  }

  .reset-button:disabled {
    opacity: 0.55;
    cursor: not-allowed;
  }

  .save-button {
    padding: 9px 16px;
    border: 1px solid #228365;
    border-radius: 7px;
    background: #228365;
    color: #f6fffb;
    font: inherit;
    font-size: 12px;
    font-weight: 700;
    cursor: pointer;
  }

  .save-button:disabled {
    opacity: 0.55;
    cursor: not-allowed;
  }

  :global(html[data-theme="dark"]) .config-heading {
    background: #20352d;
    border-color: #2c3a36;
  }

  :global(html[data-theme="dark"]) .config-heading h2,
  :global(html[data-theme="dark"]) .config-source {
    color: #8ee2c4;
  }

  :global(html[data-theme="dark"]) .config-note {
    background: #20352d;
    border-color: #315747;
  }

  :global(html[data-theme="dark"]) .config-note p {
    color: #9ce1c2;
  }

  :global(html[data-theme="dark"]) .config-note .config-note-sub {
    color: #9aaba5;
  }

  :global(html[data-theme="dark"]) .config-status {
    background: #1a2522;
    border-color: #33423d;
    color: #e0c79c;
  }

  :global(html[data-theme="dark"]) .reset-button {
    background: #1a2522;
    border-color: #33423d;
    color: #c7d5d0;
  }

  @media (max-width: 900px) {
    .config-heading {
      flex-direction: column;
      align-items: flex-start;
    }

    .config-source {
      max-width: 100%;
    }

    .code-editor {
      grid-template-columns: 44px minmax(0, 1fr);
    }

    .code-gutter {
      padding: 10px 0 10px 8px;
      font-size: 11px;
    }

    .code-area {
      min-height: 320px;
    }

    .code-highlight,
    .code-input {
      padding: 10px 12px;
    }

    .config-footer {
      flex-direction: column;
      align-items: stretch;
    }

    .config-actions {
      justify-content: flex-end;
    }
  }
</style>

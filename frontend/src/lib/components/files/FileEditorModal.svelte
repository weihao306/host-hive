<script lang="ts">
  import { onMount } from "svelte";
  import { ApiError } from "../../api/client";
  import {
    getFileContent,
    saveFileContent,
    createFileContent,
  } from "../../api/files";
  import {
    decodeText,
    encodeText,
    detectLanguage,
    findMatches as matchesFor,
    replaceMatches,
    nextMatch,
    formatNginx,
    highlightLine,
    type Encoding,
    type Ending,
    type Language,
  } from "../../utils/fileEditor";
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
  let currentPath = $state("");
  let encoding = $state<Encoding>("UTF-8");
  let ending = $state<Ending>("LF");
  let language = $state<Language>("text");
  let baseline = $state("");
  let history = $state<
    { content: string; encoding: Encoding; ending: Ending }[]
  >([]);
  let historyIndex = $state(0);
  let fullscreen = $state(false);
  let saveAsOpen = $state(false);
  let saveAsPath = $state("");
  let scrollTop = $state(0);
  let scrollLeft = $state(0);
  let viewportHeight = $state(600);
  let findInput = $state<HTMLInputElement>();
  let diskChangedAt = $state("");
  let checkingDisk = false;
  let disposed = false;
  const diskLines = $derived(decodeText(diskContent).content.split("\n"));
  const serialized = $derived(encodeText(content, encoding, ending));
  const dirty = $derived(Boolean(file && serialized !== baseline));
  const canEdit = $derived(
    Boolean(
      file?.editable && !readOnlyMode && !conflict && !loading && !saving,
    ),
  );
  const lines = $derived(
    content === "" ? ([] as string[]) : content.split("\n"),
  );
  const lineCount = $derived(
    lines.length > 1 && lines.at(-1) === "" ? lines.length - 1 : lines.length,
  );
  const line = $derived(content.slice(0, cursor).split("\n").length);
  const firstVisibleLine = $derived(
    Math.max(0, Math.floor(scrollTop / 22) - 8),
  );
  const visibleLines = $derived(
    (content === "" ? [""] : lines).slice(
      firstVisibleLine,
      firstVisibleLine + Math.ceil(viewportHeight / 22) + 17,
    ),
  );
  const column = $derived(
    (content.slice(0, cursor).split("\n").at(-1)?.length ?? 0) + 1,
  );

  async function load() {
    loading = true;
    error = "";
    try {
      file = await getFileContent(nodeId, currentPath);
      conflict = false;
      const decoded = decodeText(file.content);
      content = decoded.content;
      encoding = decoded.encoding;
      ending = decoded.ending;
      baseline = encodeText(content, encoding, ending);
      history = [{ content, encoding, ending }];
      historyIndex = 0;
      diffOpen = false;
      matchIndex = 0;
      diskChangedAt = "";
      scrollTop = 0;
      scrollLeft = 0;
      readOnlyMode = !file.editable;
      cursor = 0;
      requestAnimationFrame(() => textarea?.focus());
    } catch (cause) {
      error = cause instanceof Error ? cause.message : "无法读取文件";
    } finally {
      loading = false;
    }
  }

  async function save() {
    if (!canEdit || !file || !dirty) return;
    saving = true;
    error = "";
    conflict = false;
    try {
      file = await saveFileContent(nodeId, {
        path: currentPath,
        content: serialized,
        modified_ns: file.modified_ns,
      });
      baseline = file.content;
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
    if (saving) return;
    if (dirty && !window.confirm("文件有未保存的修改，确定关闭吗？")) return;
    onclose();
  }

  function onKeydown(event: KeyboardEvent) {
    if (event.target instanceof Element && !event.target.closest(".editor"))
      return;
    if (event.key === "Tab" && event.target !== textarea) {
      const dialog = (event.target as Element)?.closest(".editor");
      const controls = dialog?.querySelectorAll<HTMLElement>(
        "button:not(:disabled), input:not(:disabled), select:not(:disabled), textarea",
      );
      if (controls?.length) {
        const first = controls[0];
        const last = controls[controls.length - 1];
        if (event.shiftKey && event.target === first) {
          event.preventDefault();
          last.focus();
        } else if (!event.shiftKey && event.target === last) {
          event.preventDefault();
          first.focus();
        }
      }
    }
    if ((event.ctrlKey || event.metaKey) && event.key.toLowerCase() === "s") {
      event.preventDefault();
      if (event.shiftKey) openSaveAs();
      else void save();
    } else if (
      (event.ctrlKey || event.metaKey) &&
      ["z", "y"].includes(event.key.toLowerCase()) &&
      event.target === textarea
    ) {
      event.preventDefault();
      travel(event.key.toLowerCase() === "y" || event.shiftKey ? 1 : -1);
    } else if (event.key === "Escape") {
      if (saveAsOpen) saveAsOpen = false;
      else if (diffOpen) diffOpen = false;
      else if (findOpen) findOpen = false;
      else close();
    } else if (
      (event.ctrlKey || event.metaKey) &&
      event.key.toLowerCase() === "f"
    ) {
      event.preventDefault();
      openFind();
    }
  }

  function record() {
    const previous = history[historyIndex];
    if (
      previous?.content === content &&
      previous.encoding === encoding &&
      previous.ending === ending
    )
      return;
    history = [
      ...history.slice(0, historyIndex + 1),
      { content, encoding, ending },
    ].slice(-100);
    let total = history.reduce(
      (sum, entry) => sum + entry.content.length * 2,
      0,
    );
    while (history.length > 2 && total > 20 * 1024 * 1024) {
      total -= history[0].content.length * 2;
      history.shift();
    }
    historyIndex = history.length - 1;
  }

  function travel(direction: number) {
    if (!canEdit) return;
    const next = historyIndex + direction;
    if (!history[next]) return;
    historyIndex = next;
    ({ content, encoding, ending } = history[next]);
    cursor = Math.min(cursor, content.length);
  }

  function openFind() {
    findOpen = !findOpen;
    if (findOpen) requestAnimationFrame(() => findInput?.focus());
  }

  function openSaveAs() {
    if (!canEdit) return;
    saveAsPath = currentPath + ".copy";
    saveAsOpen = true;
  }

  async function saveAs() {
    if (!canEdit || !saveAsPath.startsWith("/")) return;
    saving = true;
    error = "";
    try {
      file = await createFileContent(nodeId, {
        path: saveAsPath,
        content: serialized,
      });
      currentPath = file.path;
      baseline = file.content;
      saveAsOpen = false;
      lastSaved = new Date().toLocaleTimeString("zh-CN", { hour12: false });
      onsaved();
    } catch (cause) {
      error = cause instanceof Error ? cause.message : "另存为失败";
    } finally {
      saving = false;
    }
  }

  function reload() {
    if (
      !loading &&
      !saving &&
      (!dirty || window.confirm("放弃未保存的修改并重新加载？"))
    )
      void load();
  }

  function formatDocument() {
    if (!canEdit) return;
    try {
      if (language === "nginx") content = formatNginx(content);
      else if (language === "json")
        content = JSON.stringify(JSON.parse(content), null, 4) + "\n";
      record();
    } catch {
      error = "JSON 格式无效，无法格式化";
    }
  }

  function findMatches(): number[] {
    return matchesFor(content, findText, matchCase);
  }

  function findNext(direction = 1, includeCurrent = false, focus = true) {
    const matches = findMatches();
    if (!matches.length) return;
    const next = nextMatch(matches, cursor, direction, includeCurrent)!;
    matchIndex = matches.indexOf(next) + 1;
    cursor = next;
    requestAnimationFrame(() => {
      if (focus) textarea?.focus();
      textarea?.setSelectionRange(next, next + findText.length);
    });
  }

  function replaceCurrent() {
    if (!canEdit) return;
    const match = findMatches().find((index) => index === cursor);
    if (match === undefined) return findNext();
    content =
      content.slice(0, match) +
      replaceText +
      content.slice(match + findText.length);
    cursor = match + replaceText.length;
    record();
    findNext(1, true);
  }

  function replaceAll() {
    if (!canEdit || !findText) return;
    content = replaceMatches(content, findText, replaceText, matchCase);
    record();
    matchIndex = 0;
  }

  async function compareDisk() {
    diffLoading = true;
    try {
      const latest = await getFileContent(nodeId, currentPath);
      diskContent = latest.content;
      diskChangedAt = new Date(latest.modified_at).toLocaleString("zh-CN", {
        hour12: false,
      });
      diffOpen = true;
    } catch (cause) {
      error = cause instanceof Error ? cause.message : "无法读取磁盘版本";
    } finally {
      diffLoading = false;
    }
  }

  async function checkDisk() {
    if (
      disposed ||
      checkingDisk ||
      loading ||
      saving ||
      conflict ||
      !file?.editable ||
      document.hidden
    )
      return;
    checkingDisk = true;
    const expected = file;
    const expectedPath = currentPath;
    try {
      const latest = await getFileContent(nodeId, expectedPath);
      if (
        !disposed &&
        !loading &&
        !saving &&
        file === expected &&
        currentPath === expectedPath &&
        latest.modified_ns !== expected.modified_ns
      ) {
        conflict = true;
        diskContent = latest.content;
        diskChangedAt = new Date(latest.modified_at).toLocaleString("zh-CN", {
          hour12: false,
        });
      }
    } catch {
      // Keep local edits on transient read errors; saving still checks mtime.
    } finally {
      checkingDisk = false;
    }
  }

  onMount(() => {
    const previousFocus = document.activeElement;
    currentPath = path;
    language = detectLanguage(path);
    void load();
    const timer = window.setInterval(() => void checkDisk(), 10000);
    const onFocus = () => void checkDisk();
    const beforeUnload = (event: BeforeUnloadEvent) => {
      if (dirty) {
        event.preventDefault();
        event.returnValue = "";
      }
    };
    window.addEventListener("focus", onFocus);
    window.addEventListener("beforeunload", beforeUnload);
    return () => {
      disposed = true;
      window.clearInterval(timer);
      window.removeEventListener("focus", onFocus);
      window.removeEventListener("beforeunload", beforeUnload);
      if (previousFocus instanceof HTMLElement) previousFocus.focus();
    };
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
    class:fullscreen
    role="dialog"
    aria-modal="true"
    aria-label="文件预览与编辑"
    tabindex="-1"
  >
    <header class="titlebar">
      <div class="file-title">
        <b>{currentPath.split("/").at(-1)}</b><span class="path"
          >{currentPath}</span
        >
      </div>
      {#if file}<div class="meta">
          <span>{encoding}</span><span>{ending}</span><span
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
          onclick={() => void save()}
          ><svg class="tool-icon" aria-hidden="true" viewBox="0 0 24 24"
            ><path d="M5 4h11l3 3v13H5zM9 4v5h6V4M8 13h8" /></svg
          >{saving ? "保存中…" : "保存"}</button
        >
        <button type="button" disabled={!canEdit} onclick={openSaveAs}
          >另存为…</button
        >
        <span class="tool-separator" aria-hidden="true"></span>
        <button
          type="button"
          disabled={!canEdit || historyIndex === 0}
          onclick={() => travel(-1)}
          ><svg class="tool-icon" aria-hidden="true" viewBox="0 0 24 24"
            ><path d="m9 5-5 5 5 5M4 10h10a5 5 0 0 1 0 10h-3" /></svg
          >撤销</button
        >
        <button
          type="button"
          disabled={!canEdit || historyIndex === history.length - 1}
          onclick={() => travel(1)}
          ><svg class="tool-icon" aria-hidden="true" viewBox="0 0 24 24"
            ><path d="m15 5 5 5-5 5M20 10H10a5 5 0 0 0 0 10h3" /></svg
          >重做</button
        >
        <span class="tool-separator" aria-hidden="true"></span>
        <select aria-label="语言模式" bind:value={language}>
          <option value="nginx">nginx</option><option value="json">JSON</option
          ><option value="shell">Shell</option><option value="text"
            >纯文本</option
          >
        </select>
        <select
          aria-label="文件编码"
          value={encoding}
          disabled={!canEdit}
          onchange={(event) => {
            encoding = event.currentTarget.value as Encoding;
            record();
          }}
        >
          <option>UTF-8</option><option>UTF-8 BOM</option>
        </select>
        <select
          aria-label="换行符"
          value={ending}
          disabled={!canEdit}
          onchange={(event) => {
            ending = event.currentTarget.value as Ending;
            record();
          }}
        >
          <option>LF</option><option>CRLF</option><option>CR</option>
        </select>
        <button
          type="button"
          onclick={formatDocument}
          disabled={!canEdit || !["nginx", "json"].includes(language)}
          >格式化</button
        >
        <button
          type="button"
          class="find-toggle"
          onclick={openFind}
          aria-expanded={findOpen && !saveAsOpen}
          ><svg class="tool-icon" aria-hidden="true" viewBox="0 0 24 24"
            ><circle cx="11" cy="11" r="6" /><path d="m16 16 4 4" /></svg
          >查找替换</button
        >
        <label class="readonly-toggle"
          ><input
            type="checkbox"
            bind:checked={readOnlyMode}
            disabled={!file?.editable}
          /><span class="readonly-switch" aria-hidden="true"
          ></span>只读模式</label
        >
        <button type="button" disabled={loading || saving} onclick={reload}
          >重新加载</button
        >
        <button
          type="button"
          aria-label={fullscreen ? "退出全屏" : "全屏"}
          onclick={() => (fullscreen = !fullscreen)}>⧉</button
        >
        {#if file && !file.editable}<span class="readonly"
            >{file.reason === "too_large"
              ? "文件超过 5 MiB，仅预览前 512 KiB（只读）"
              : "白名单设置为只读"}</span
          >{/if}
      </div>
    {/if}
    {#if conflict}
      <div class="notice conflict">
        <div>
          <b
            >磁盘上的文件已被其他进程修改{diskChangedAt
              ? `（${diskChangedAt}）`
              : ""}</b
          ><small
            >保存已停止，避免覆盖磁盘上的新内容。请重新加载磁盘版本后再继续编辑。</small
          >
        </div>
        <button
          type="button"
          onclick={() => void compareDisk()}
          disabled={diffLoading}>对比差异</button
        >
        <button type="button" onclick={reload}>重新加载</button>
      </div>
    {/if}
    {#if error}<div class="notice error" role="alert">{error}</div>{/if}
    {#if saveAsOpen}
      <form
        class="save-as"
        onsubmit={(event) => {
          event.preventDefault();
          void saveAs();
        }}
      >
        <label
          >另存为绝对路径<input
            aria-label="另存为路径"
            bind:value={saveAsPath}
            required
            disabled={saving}
          /></label
        >
        <span>仅创建白名单内的新文件，不覆盖已有文件。</span>
        <button
          type="button"
          disabled={saving}
          onclick={() => (saveAsOpen = false)}>取消另存为</button
        >
        <button type="submit" disabled={!canEdit || !saveAsPath.startsWith("/")}
          >创建并保存</button
        >
      </form>
    {/if}
    {#if diffOpen}
      <dialog class="diff-view" open aria-label="文件差异">
        <header>
          <b>文件差异</b><button
            type="button"
            aria-label="关闭差异"
            onclick={() => (diffOpen = false)}>×</button
          >
        </header>
        <p class="diff-summary">
          按行标色显示不同内容；编辑版本：{encoding} / {ending}，磁盘版本：{decodeText(
            diskContent,
          ).encoding} / {decodeText(diskContent).ending}
        </p>
        <div class="diff-columns">
          <div>
            <h3>编辑内容</h3>
            <pre>{#each lines as text, i}<span
                  class:diff-changed={text !== diskLines[i]}
                  >{text || " "}{"\n"}</span
                >{/each}</pre>
          </div>
          <div>
            <h3>磁盘内容</h3>
            <pre>{#each diskLines as text, i}<span
                  class:diff-changed={text !== lines[i]}
                  >{text || " "}{"\n"}</span
                >{/each}</pre>
          </div>
        </div>
      </dialog>
    {/if}
    {#if findOpen && !saveAsOpen}
      <div class="find-panel" role="region" aria-label="查找替换">
        <div class="find-row">
          <input
            aria-label="查找"
            bind:this={findInput}
            placeholder="查找"
            value={findText}
            oninput={(event) => {
              findText = event.currentTarget.value;
              matchIndex = 0;
              findNext(1, true, false);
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
            aria-label="区分大小写"
            aria-pressed={matchCase}
            onclick={() => {
              matchCase = !matchCase;
              matchIndex = 0;
              findNext(1, true, false);
            }}>Aa</button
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
        <div
          class="gutter"
          aria-hidden="true"
          style:transform={`translateY(${firstVisibleLine * 22 - scrollTop}px)`}
        >
          {#each visibleLines.map((_, i) => firstVisibleLine + i + 1) as number}<span
              class:current={number === line}>{number}</span
            >{/each}
        </div>
        <div class="code-input" bind:clientHeight={viewportHeight}>
          <pre
            class="highlight"
            aria-hidden="true"
            style:transform={`translate(-${scrollLeft}px, ${firstVisibleLine * 22 - scrollTop}px)`}>{#each visibleLines as text, i}<span
                class="code-line"
                class:current={firstVisibleLine + i + 1 === line}
                >{@html highlightLine(text, language) || " "}</span
              >{/each}</pre>
          <textarea
            aria-label="文件内容"
            spellcheck="false"
            autocapitalize="off"
            autocomplete="off"
            value={content}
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
              content = event.currentTarget.value;
              cursor = event.currentTarget.selectionStart;
              record();
            }}
            onscroll={(event) => {
              scrollTop = event.currentTarget.scrollTop;
              scrollLeft = event.currentTarget.scrollLeft;
            }}
            onkeydown={(event) => {
              if (event.key === "Tab" && canEdit) {
                event.preventDefault();
                const start = event.currentTarget.selectionStart;
                const end = event.currentTarget.selectionEnd;
                content = content.slice(0, start) + "    " + content.slice(end);
                record();
                cursor = start + 4;
                requestAnimationFrame(() =>
                  textarea?.setSelectionRange(cursor, cursor),
                );
              }
            }}></textarea>
        </div>
      </div>
    {/if}
    {#if file?.reason !== "binary"}
      <footer class="status">
        <span>行 {line}, 列 {column}</span><span>空格: 4</span><span
          >{encoding}</span
        ><span>{ending}</span><span
          >{language === "text" ? "纯文本" : language}</span
        ><span>{lineCount} 行</span><span
          class="save-state"
          class:changed={dirty}>{dirty ? "已修改 · 未保存" : "未修改"}</span
        >
        {#if lastSaved}<span>上次保存 {lastSaved}</span>{/if}
      </footer>
      <div class="footer">
        <span>Ctrl+S 保存 · Ctrl+F 查找替换 · 关闭时确认未保存变更</span>
        <div>
          <button type="button" onclick={close}>取消</button><button
            type="button"
            disabled={loading || saving}
            onclick={reload}>重新加载</button
          ><button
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
    position: relative;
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
  .editor.fullscreen {
    width: 100vw;
    height: 100dvh;
    max-width: none;
    position: fixed;
    inset: 0;
    border-radius: 0;
    box-sizing: border-box;
  }
  .toolbar {
    flex-wrap: wrap;
    flex: none;
  }
  .toolbar select {
    height: 32px;
    max-width: 110px;
    border: 1px solid #d2ded8;
    border-radius: 7px;
    background: #fafcfa;
    color: #526662;
    font-size: 11px;
  }
  .toolbar button {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    gap: 5px;
  }
  .tool-icon {
    width: 14px;
    height: 14px;
    fill: none;
    stroke: currentColor;
    stroke-width: 1.8;
    stroke-linecap: round;
    stroke-linejoin: round;
    flex: none;
  }
  .tool-separator {
    height: 24px;
    border-left: 1px solid #e4ebe8;
    margin: 0 3px;
  }
  .toolbar .find-toggle {
    background: #eaf7f1;
    border-color: #cfebdd;
    color: #228365;
  }
  .save-as {
    display: flex;
    gap: 8px;
    align-items: center;
    flex-wrap: wrap;
    padding: 12px 20px;
    font-size: 11px;
  }
  .save-as label {
    flex: 1;
    min-width: 180px;
  }
  .save-as input {
    width: 100%;
    box-sizing: border-box;
    padding: 8px;
  }
  .save-as button {
    padding: 7px 10px;
    border: 1px solid #d2ded8;
    border-radius: 7px;
    background: #fff;
    color: #526662;
  }
  .diff-changed {
    background: #fbe8c5;
    color: #6b4013;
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
    position: relative;
    display: flex;
    align-items: center;
    gap: 6px;
    margin-left: auto;
    color: #526662;
    font-size: 11px;
    white-space: nowrap;
  }
  .readonly-toggle input {
    position: absolute;
    width: 1px;
    height: 1px;
    margin: -1px;
    padding: 0;
    border: 0;
    clip-path: inset(50%);
    overflow: hidden;
    white-space: nowrap;
  }
  .readonly-switch {
    position: relative;
    flex: none;
    width: 36px;
    height: 20px;
    border-radius: 10px;
    background: #d3deda;
    transition: background 0.15s ease;
  }
  .readonly-switch::after {
    content: "";
    position: absolute;
    top: 2.4px;
    left: 2.4px;
    width: 15.2px;
    height: 15.2px;
    border-radius: 50%;
    background: #fff;
    box-shadow: 0 1px 2px #1c302e33;
    transition: transform 0.15s ease;
  }
  .readonly-toggle input:checked + .readonly-switch {
    background: #228365;
  }
  .readonly-toggle input:checked + .readonly-switch::after {
    transform: translateX(16px);
  }
  .readonly-toggle input:focus-visible + .readonly-switch {
    outline: 2px solid #228365;
    outline-offset: 2px;
  }
  .readonly-toggle input:disabled + .readonly-switch {
    opacity: 0.5;
  }
  .find-panel {
    position: absolute;
    z-index: 2;
    top: 150px;
    right: 24px;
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
  .diff-summary {
    margin: 8px 16px;
    font-size: 11px;
    color: #82928f;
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
    overflow: hidden;
    position: relative;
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
    align-self: flex-start;
    z-index: 1;
  }
  .gutter .current {
    color: #228365;
    font-weight: bold;
  }
  .code-input {
    position: relative;
    flex: 1;
    min-width: 0;
    overflow: hidden;
  }
  .highlight {
    position: absolute;
    inset: 0 auto auto 0;
    min-width: 100%;
    margin: 0;
    padding: 12px 14px;
    box-sizing: border-box;
    pointer-events: none;
    white-space: pre;
    tab-size: 4;
    font:
      12px/22px ui-monospace,
      SFMono-Regular,
      Consolas,
      monospace;
  }
  .code-line {
    display: block;
    min-height: 22px;
  }
  .code-line.current {
    background: #eaf7f1;
  }
  :global(.highlight .tok-comment) {
    color: #879b92;
  }
  :global(.highlight .tok-string) {
    color: #b77b34;
  }
  :global(.highlight .tok-keyword) {
    color: #2f7d63;
  }
  :global(.highlight .tok-number) {
    color: #6965c5;
  }
  .code-area textarea {
    position: relative;
    display: block;
    width: 100%;
    height: 100%;
    box-sizing: border-box;
    flex: 1;
    min-width: 0;
    min-height: 100%;
    resize: none;
    padding: 12px 14px;
    border: 0;
    outline: 0;
    background: transparent;
    color: transparent;
    caret-color: #228365;
    white-space: pre;
    overflow: auto;
    tab-size: 4;
    font:
      12px/22px ui-monospace,
      SFMono-Regular,
      Consolas,
      monospace;
  }
  .code-area textarea::selection {
    background: #9adbc8a8;
    color: #1c302e;
  }
  .code-area textarea:read-only {
    cursor: text;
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
  .status .save-state {
    margin-left: auto;
  }
  .status span:last-child {
    border-right: 0;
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
    color: transparent;
    caret-color: #6de1be;
  }
  :global(html[data-theme="dark"]) .highlight {
    color: #d1ded9;
  }
  :global(html[data-theme="dark"]) .code-line.current {
    background: #24413d;
  }
  :global(html[data-theme="dark"]) .toolbar select,
  :global(html[data-theme="dark"]) .save-as input,
  :global(html[data-theme="dark"]) .save-as button {
    background: #202d29;
    color: #d1ded9;
    border-color: #364640;
  }
  :global(html[data-theme="dark"]) .readonly-toggle {
    color: #d1ded9;
  }
  :global(html[data-theme="dark"]) .readonly-switch {
    background: #364640;
  }
  :global(html[data-theme="dark"])
    .readonly-toggle
    input:checked
    + .readonly-switch {
    background: #228365;
  }
</style>

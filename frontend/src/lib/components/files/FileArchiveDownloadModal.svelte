<script lang="ts">
  import { onMount } from "svelte";
  import { ApiError } from "../../api/client";
  import {
    createFileArchive,
    deleteFileArchive,
    fileArchiveDownloadURL,
    getFileArchive,
  } from "../../api/files";
  import { formatBytes } from "../../utils/format";
  import type { FileArchive, FileArchiveFormat } from "../../types/files";

  let {
    nodeId,
    nodeName,
    path,
    onclose,
  }: {
    nodeId: string;
    nodeName: string;
    path: string;
    onclose: () => void;
  } = $props();

  type Status =
    "form" | "packing" | "canceling" | "canceled" | "failed" | "started";

  const labels: Record<Status, string> = {
    form: "等待开始",
    packing: "打包中",
    canceling: "取消中",
    canceled: "已取消",
    failed: "失败",
    started: "已发起",
  };

  let format = $state<FileArchiveFormat>("tgz");
  let keep = $state(false);
  let status = $state<Status>("form");
  let archive = $state<FileArchive | null>(null);
  let error = $state("");
  let askingClose = $state(false);
  let dialog: HTMLDialogElement;
  let previousFocus: HTMLElement | null = null;
  let closed = false;
  let pollTimer: ReturnType<typeof setTimeout> | undefined;
  let pollController: AbortController | undefined;
  let runID = 0;

  const baseName = $derived(
    path === "/"
      ? nodeName
      : (path.split("/").filter(Boolean).at(-1) ?? "archive"),
  );
  const displayName = $derived(archive?.name ?? `${baseName}.${format}`);
  const editable = $derived(status === "form" || status === "failed");
  const packing = $derived(status === "packing" || status === "canceling");
  const sizeLabel = $derived.by(() => {
    if (status === "packing") return "打包中…";
    if (archive && archive.size > 0) return formatBytes(archive.size);
    return "大小待定";
  });

  function message(cause: unknown): string {
    return cause instanceof Error && cause.message !== ""
      ? cause.message
      : "操作失败，请重试";
  }

  function stopPolling() {
    if (pollTimer !== undefined) {
      clearTimeout(pollTimer);
      pollTimer = undefined;
    }
    pollController?.abort();
    pollController = undefined;
  }

  function triggerDownload(name: string) {
    if (!archive) return;
    // 实际传输交给浏览器原生附件下载；页面只发起一次请求，不接管进度或结果。
    const link = document.createElement("a");
    link.href = fileArchiveDownloadURL(nodeId, archive.id);
    link.download = name;
    document.body.append(link);
    link.click();
    link.remove();
  }

  async function start() {
    if (closed) return;
    const run = ++runID;
    stopPolling();
    status = "packing";
    archive = null;
    error = "";
    askingClose = false;
    try {
      const created = await createFileArchive(nodeId, { path, format, keep });
      if (closed || run !== runID) {
        void deleteFileArchive(nodeId, created.id).catch(() => {});
        return;
      }
      archive = created;
      schedulePoll(run);
    } catch (cause) {
      if (closed || run !== runID) return;
      status = "failed";
      error = message(cause);
    }
  }

  function schedulePoll(run: number) {
    pollTimer = setTimeout(() => void poll(run), 700);
  }

  async function poll(run: number) {
    if (closed || run !== runID || !archive) return;
    const controller = new AbortController();
    pollController = controller;
    try {
      const next = await getFileArchive(nodeId, archive.id, controller.signal);
      if (closed || run !== runID) return;
      archive = next;
      if (next.status === "ready") {
        // 就绪后立即交给浏览器；不保留时由下载服务在完整传输后删除压缩包。
        askingClose = false;
        triggerDownload(next.name);
        status = "started";
        return;
      }
      if (next.status === "failed") {
        askingClose = false;
        status = "failed";
        error = next.error || "打包失败";
        return;
      }
      if (next.status === "canceled") {
        askingClose = false;
        status = "canceled";
        return;
      }
      status = next.status === "canceling" ? "canceling" : "packing";
      schedulePoll(run);
    } catch (cause) {
      if (closed || run !== runID || controller.signal.aborted) return;
      if (cause instanceof ApiError && cause.status === 404) {
        status = "failed";
        error = "打包任务已过期或被清理，请重试";
        return;
      }
      status = "failed";
      error = message(cause);
    } finally {
      if (pollController === controller) pollController = undefined;
    }
  }

  async function cancelPacking() {
    if (!archive || status !== "packing") return;
    status = "canceling";
    try {
      // 接口返回 canceling 状态，最终结果仍以轮询到的 canceled 为准。
      archive = (await deleteFileArchive(nodeId, archive.id)) ?? archive;
    } catch {
      // 取消请求失败时不虚构已取消，交给后台轮询给出最终状态。
    }
  }

  async function retry() {
    if (archive) {
      try {
        await deleteFileArchive(nodeId, archive.id);
      } catch {
        // 旧任务可能已过期或被清理，不影响重新打包。
      }
    }
    archive = null;
    void start();
  }

  function close() {
    if (closed) return;
    closed = true;
    runID++;
    stopPolling();
    const current = archive;
    // 保留且已就绪的压缩包留在节点临时区供再次下载，其余情况关闭即清理（打包中即取消）。
    const retained = keep && status === "started";
    if (current && !retained) {
      void deleteFileArchive(nodeId, current.id).catch(() => {});
    }
    if (dialog.isConnected) dialog.close();
    onclose();
  }

  function requestClose() {
    // 打包期间关闭会取消后台任务，先确认一次，避免误关中断。
    if (packing && !askingClose) {
      askingClose = true;
      return;
    }
    close();
  }

  onMount(() => {
    previousFocus =
      document.activeElement instanceof HTMLElement
        ? document.activeElement
        : null;
    dialog.showModal();
    return () => {
      // 组件被外部卸载时同样清理未保留的临时压缩包。
      if (!closed) {
        closed = true;
        runID++;
        stopPolling();
        const current = archive;
        const retained = keep && status === "started";
        if (current && !retained) {
          void deleteFileArchive(nodeId, current.id).catch(() => {});
        }
      }
      if (previousFocus?.isConnected) previousFocus.focus();
    };
  });
</script>

<dialog
  bind:this={dialog}
  class="archive-modal"
  aria-labelledby="archive-title"
  oncancel={(event) => {
    event.preventDefault();
    requestClose();
  }}
  onclick={(event) => {
    // 点击落在弹窗边框盒之外（遮罩）才触发关闭，避免内容区留白误触。
    if (event.target !== dialog) return;
    const rect = dialog.getBoundingClientRect();
    if (
      event.clientX < rect.left ||
      event.clientX > rect.right ||
      event.clientY < rect.top ||
      event.clientY > rect.bottom
    )
      requestClose();
  }}
>
  <header>
    <div>
      <h2 id="archive-title">下载到本地</h2>
      <span title={path}>文件夹 · {baseName}</span>
    </div>
    <button
      type="button"
      class="close"
      aria-label="关闭下载"
      onclick={requestClose}>×</button
    >
  </header>
  <div class="body">
    <div class="file-chip">
      <span class="file-icon" aria-hidden="true">▣</span>
      <div class="file-meta">
        <b title={displayName}>{displayName}</b>
        <small>{sizeLabel}</small>
      </div>
      <span class="badge" data-status={status}>{labels[status]}</span>
    </div>

    <dl class="rows">
      <div>
        <dt>来源节点</dt>
        <dd>{nodeName}</dd>
      </div>
      <div>
        <dt>源目录</dt>
        <dd class="mono" title={path}>{path}</dd>
      </div>
      <div>
        <dt>下载文件名</dt>
        <dd class="mono" title={displayName}>{displayName}</dd>
      </div>
    </dl>

    <div class="field">
      <span class="field-label">打包格式</span>
      <div class="formats">
        <button
          type="button"
          class="format"
          class:active={format === "tgz"}
          disabled={!editable}
          aria-pressed={format === "tgz"}
          onclick={() => (format = "tgz")}
        >
          <span class="radio" class:on={format === "tgz"} aria-hidden="true"
          ></span>
          <span class="format-head">
            <b>TGZ</b>
            <em>默认</em>
          </span>
          <span class="format-line">tar + gzip · .tgz</span>
          <span class="format-hint">适合 Linux 环境</span>
        </button>
        <button
          type="button"
          class="format"
          class:active={format === "zip"}
          disabled={!editable}
          aria-pressed={format === "zip"}
          onclick={() => (format = "zip")}
        >
          <span class="radio" class:on={format === "zip"} aria-hidden="true"
          ></span>
          <span class="format-head"><b>ZIP</b></span>
          <span class="format-line">ZIP 压缩包 · .zip</span>
          <span class="format-hint">便于在不同桌面系统中解压</span>
        </button>
      </div>
      <p class="hint">
        切换 ZIP 后使用 .zip 后缀；压缩包保留顶层目录、空目录与隐藏文件。
      </p>
    </div>

    <label class="keep" class:disabled={!editable}>
      <input type="checkbox" bind:checked={keep} disabled={!editable} />
      <span>
        <b>保留压缩后的文件</b>
        <small
          >勾选后在节点临时区保留 10
          分钟，可再次下载；不勾选则在本次下载完成后立即删除压缩包。</small
        >
      </span>
    </label>

    {#if askingClose}
      <div class="status warn" role="alert">
        <b>打包尚未完成，关闭弹窗会取消本次打包。</b>
        <p>已生成的临时内容会被清理，源目录不受影响。</p>
        <div class="confirm">
          <button type="button" onclick={() => (askingClose = false)}
            >继续打包</button
          >
          <button type="button" class="danger" onclick={close}>仍要取消</button>
        </div>
      </div>
    {:else if status === "form"}
      <div class="status" aria-live="polite">
        <b>等待开始</b>
        <p>点击「打包并下载」后检查目录并生成压缩包。</p>
        <p>准备完成后自动发起下载，进度及保存结果请查看浏览器下载列表。</p>
      </div>
    {:else if status === "packing"}
      <div class="status" aria-live="polite">
        <b>正在检查目录并打包…</b>
        <p>
          已处理 {archive?.files ?? 0} 个文件 · {archive?.dirs ?? 0} 个目录 · 已读取
          {formatBytes(archive?.read_bytes ?? 0)}
        </p>
        <p>总量未知；压缩包在节点临时目录生成，完成后自动发起下载。</p>
      </div>
    {:else if status === "canceling"}
      <div class="status" aria-live="polite">
        <b>正在取消打包…</b>
        <p>确认后会清理本次临时压缩包。</p>
      </div>
    {:else if status === "canceled"}
      <div class="status" aria-live="polite">
        <b>已取消</b>
        <p>本次临时压缩包已清理，源目录未改动。</p>
      </div>
    {:else if status === "failed"}
      <div class="status failed" role="alert">
        <b>打包失败</b>
        <p class="error-text">{error}</p>
        <p>已生成的临时内容已清理；可调整格式或保留选项后重试。</p>
      </div>
    {:else}
      <div class="status" aria-live="polite">
        <b>已发起下载，请在浏览器下载列表查看进度。</b>
        <p>保存位置与同名处理由浏览器管理。关闭此窗口不会中断下载。</p>
        {#if keep}
          <p>压缩包已保留 10 分钟，期间可以再次下载。</p>
        {:else}
          <p>按当前选择，压缩包将在下载完成后删除，不再保留。</p>
        {/if}
      </div>
    {/if}

    <p class="note">
      一次下载一个文件夹，打包期间关闭弹窗会提示取消本次打包；下载发起后可直接关闭弹窗，继续浏览当前目录。
    </p>
  </div>
  <footer>
    <small>所选节点 → 浏览器 → 本地设备</small>
    <div>
      {#if status === "form"}
        <button type="button" class="primary" onclick={() => void start()}
          >打包并下载</button
        >
      {:else if status === "failed"}
        <button type="button" class="primary" onclick={() => void retry()}
          >重试打包</button
        >
      {:else if status === "canceled"}
        <button type="button" class="primary" onclick={() => void retry()}
          >重新打包</button
        >
      {:else if status === "packing"}
        <button type="button" class="primary" disabled>打包中…</button>
      {:else if status === "canceling"}
        <button type="button" class="primary" disabled>正在取消…</button>
      {:else if keep}
        <button
          type="button"
          class="primary"
          onclick={() => archive && triggerDownload(archive.name)}
          >再次下载</button
        >
      {:else}
        <button type="button" class="primary" disabled>下载已发起</button>
      {/if}
      {#if status === "packing"}
        <button type="button" onclick={() => void cancelPacking()}
          >取消打包</button
        >
      {:else}
        <button type="button" onclick={requestClose}
          >{status === "form" ? "取消" : "关闭"}</button
        >
      {/if}
    </div>
  </footer>
</dialog>

<style>
  .archive-modal {
    width: min(760px, calc(100vw - 28px));
    max-height: calc(100dvh - 36px);
    margin: auto;
    padding: 0;
    border: 1px solid #d7e2dd;
    border-radius: 12px;
    background: #fff;
    color: #1c302e;
    box-shadow: 0 18px 50px #0004;
  }
  .archive-modal::backdrop {
    background: #0a12119e;
  }
  header,
  footer {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 12px;
    padding: 16px 24px;
  }
  header {
    border-bottom: 1px solid #e0e9e5;
  }
  header > div {
    display: flex;
    align-items: center;
    gap: 14px;
    min-width: 0;
  }
  h2 {
    margin: 0;
    font-size: 15px;
    white-space: nowrap;
  }
  header span {
    font-size: 11px;
    color: #82928f;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  button {
    font: inherit;
  }
  button.close {
    border: 0;
    background: transparent;
    font-size: 24px;
    color: #82928f;
    cursor: pointer;
    padding: 0 3px;
  }
  button:focus-visible,
  button.close:focus-visible {
    outline: 2px solid #27b98f;
    outline-offset: 2px;
  }
  .body {
    padding: 20px 24px;
    max-height: calc(100dvh - 188px);
    overflow-y: auto;
  }
  small {
    font-size: 10px;
    color: #82928f;
  }
  .file-chip {
    display: flex;
    align-items: center;
    gap: 10px;
    padding: 12px;
    border: 1px solid #e8efec;
    border-radius: 9px;
    background: #fbfdfc;
  }
  .file-icon {
    color: #829d93;
    font-size: 24px;
  }
  .file-meta {
    min-width: 0;
    flex: 1;
  }
  .file-meta b {
    display: block;
    font-size: 12px;
    overflow-wrap: anywhere;
  }
  .badge {
    margin-left: auto;
    padding: 3px 7px;
    border-radius: 10px;
    background: #f0f2f1;
    color: #879691;
    font-size: 10px;
    white-space: nowrap;
  }
  .badge[data-status="packing"],
  .badge[data-status="canceling"] {
    color: #47879a;
    background: #eaf4f8;
  }
  .badge[data-status="failed"],
  .badge[data-status="canceled"] {
    color: #b4544a;
    background: #fdecea;
  }
  .badge[data-status="started"] {
    color: #228365;
    background: #e7f7f0;
  }
  .rows {
    margin: 16px 0 0;
    border: 0;
    padding: 0;
    display: grid;
    gap: 8px;
    font-size: 12px;
  }
  .rows > div {
    display: grid;
    grid-template-columns: 76px minmax(0, 1fr);
    gap: 4px 10px;
  }
  .rows dt {
    color: #526662;
    font-weight: 600;
  }
  .rows dd {
    margin: 0;
    overflow-wrap: anywhere;
  }
  .mono {
    font-family: ui-monospace, monospace;
  }
  .field {
    margin-top: 18px;
  }
  .field-label {
    display: block;
    margin-bottom: 8px;
    font-size: 12px;
    font-weight: 600;
    color: #526662;
  }
  .formats {
    display: grid;
    grid-template-columns: repeat(2, minmax(0, 1fr));
    gap: 12px;
  }
  .format {
    position: relative;
    display: flex;
    flex-direction: column;
    align-items: flex-start;
    gap: 3px;
    padding: 12px 14px;
    border: 1px solid #d2ded8;
    border-radius: 10px;
    background: #fff;
    color: #1c302e;
    text-align: left;
    cursor: pointer;
  }
  .format.active {
    border-color: #27b98f;
    background: #f1f8f5;
    box-shadow: inset 0 0 0 1px #27b98f;
  }
  .format:disabled {
    cursor: default;
  }
  .format:disabled:not(.active) {
    opacity: 0.62;
  }
  .radio {
    width: 13px;
    height: 13px;
    border: 1.5px solid #b9c9c2;
    border-radius: 50%;
    margin-bottom: 3px;
    box-sizing: border-box;
  }
  .radio.on {
    border-color: #228365;
    box-shadow: inset 0 0 0 3px #fff;
    background: #228365;
  }
  .format-head {
    display: flex;
    align-items: center;
    gap: 8px;
    font-size: 13px;
  }
  .format.active .format-head b {
    color: #228365;
  }
  .format-head em {
    padding: 1px 8px;
    border-radius: 10px;
    background: #e1f1e9;
    color: #228365;
    font-size: 10px;
    font-style: normal;
  }
  .format-line {
    font-size: 12px;
    color: #526662;
  }
  .format-hint {
    font-size: 11px;
    color: #82928f;
  }
  .hint,
  .note {
    margin: 8px 0 0;
    font-size: 11px;
    color: #82928f;
    line-height: 1.6;
  }
  .note {
    margin-top: 14px;
  }
  .keep {
    display: flex;
    align-items: flex-start;
    gap: 10px;
    margin-top: 16px;
    padding: 12px 14px;
    border: 1px solid #e8efec;
    border-radius: 9px;
    background: #fbfdfc;
    cursor: pointer;
  }
  .keep.disabled {
    cursor: default;
  }
  .keep input {
    margin-top: 2px;
    accent-color: #228365;
  }
  .keep b {
    display: block;
    font-size: 12px;
  }
  .keep small {
    display: block;
    margin-top: 3px;
    font-size: 11px;
    line-height: 1.6;
  }
  .status {
    margin-top: 16px;
    padding: 13px 16px;
    border: 1px solid #dceee6;
    border-radius: 9px;
    background: #f1f8f5;
    color: #385e52;
    font-size: 11px;
  }
  .status b {
    font-size: 12px;
    color: #228365;
  }
  .status p {
    margin: 5px 0 0;
    line-height: 1.6;
  }
  .status.failed {
    background: #fdecea;
    border-color: #f0d0cc;
    color: #7a4a44;
  }
  .status.failed b {
    color: #b4544a;
  }
  .status.warn {
    background: #fff8e8;
    border-color: #f0e0bd;
    color: #7a6640;
  }
  .status.warn b {
    color: #a6791f;
  }
  .error-text {
    color: #b4544a;
    overflow-wrap: anywhere;
  }
  .confirm {
    display: flex;
    gap: 8px;
    margin-top: 10px;
  }
  .confirm button {
    padding: 7px 12px;
    border: 1px solid #e0d3ae;
    border-radius: 7px;
    background: #fff;
    color: #7a6640;
    cursor: pointer;
    font-size: 11px;
  }
  .confirm button.danger {
    border-color: #e4b9b2;
    color: #b4544a;
  }
  footer {
    border-top: 1px solid #e0e9e5;
  }
  footer > div {
    display: flex;
    gap: 10px;
    flex-shrink: 0;
  }
  footer button:not(.close) {
    padding: 10px 16px;
    border: 1px solid #d2ded8;
    border-radius: 8px;
    background: #fff;
    color: #526662;
    cursor: pointer;
    font-size: 12px;
  }
  footer button:not(.close):hover:enabled {
    background: #eaf7f1;
  }
  footer button.primary {
    background: #173e37;
    color: #f4fffc;
    border-color: #173e37;
  }
  footer button.primary:hover:enabled {
    background: #24574d;
  }
  footer button:disabled {
    opacity: 0.6;
    cursor: default;
  }
  :global(html[data-theme="dark"]) .archive-modal {
    background: #172b28;
    color: #deeee7;
    border-color: #36534a;
  }
  :global(html[data-theme="dark"])
    .archive-modal
    :is(footer button:not(.close):not(.primary), .format, .file-chip, .keep) {
    background: #203a33;
    color: #d3e5dc;
    border-color: #3e5e51;
  }
  :global(html[data-theme="dark"]) .archive-modal .format.active {
    background: #24493e;
    border-color: #27b98f;
  }
  :global(html[data-theme="dark"]) .archive-modal :is(header, footer) {
    border-color: #36534a;
  }
  :global(html[data-theme="dark"]) .archive-modal .status {
    background: #203e31;
    border-color: #365e47;
    color: #b5d8c1;
  }
  :global(html[data-theme="dark"]) .archive-modal .status b {
    color: #54d6b0;
  }
  :global(html[data-theme="dark"]) .archive-modal .status.failed {
    background: #3a2522;
    border-color: #5e3a34;
    color: #d8a49c;
  }
  :global(html[data-theme="dark"]) .archive-modal .status.failed b,
  :global(html[data-theme="dark"]) .archive-modal .status.failed .error-text {
    color: #e2a9a2;
  }
  :global(html[data-theme="dark"]) .archive-modal .status.warn {
    background: #3a3222;
    border-color: #5e4d2e;
    color: #d8c79c;
  }
  :global(html[data-theme="dark"]) .archive-modal .status.warn b {
    color: #e0b665;
  }
  :global(html[data-theme="dark"]) .archive-modal .confirm button {
    background: #203a33;
    border-color: #5e4d2e;
    color: #d8c79c;
  }
  :global(html[data-theme="dark"]) .archive-modal .rows dt,
  :global(html[data-theme="dark"]) .archive-modal .field-label {
    color: #b5d8c1;
  }
  :global(html[data-theme="dark"]) .archive-modal .primary {
    background: #28684f;
  }
  @media (max-width: 600px) {
    .body {
      padding: 16px;
    }
    header,
    footer {
      padding: 14px 16px;
    }
    header > div {
      flex-wrap: wrap;
      gap: 4px;
    }
    .formats {
      grid-template-columns: 1fr;
      gap: 8px;
    }
    .rows > div {
      grid-template-columns: 1fr;
    }
    footer {
      flex-wrap: wrap;
    }
    footer > div {
      margin-left: auto;
    }
    button {
      min-height: 30px;
    }
  }
</style>

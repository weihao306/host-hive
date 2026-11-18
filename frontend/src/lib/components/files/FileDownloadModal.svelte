<script lang="ts">
  import { onMount } from "svelte";
  import { checkFileDownload, fileDownloadURL } from "../../api/files";
  import { formatBytes } from "../../utils/format";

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

  type Status = "preparing" | "failed" | "started";

  let status = $state<Status>("preparing");
  let checked = $state<{ name: string; size: number } | null>(null);
  const name = $derived(
    checked?.name ?? (path.split("/").at(-1) || "download"),
  );
  let error = $state("");
  let closed = false;
  let controller: AbortController | undefined;
  let dialog: HTMLDialogElement;
  let previousFocus: HTMLElement | null = null;

  const labels: Record<Status, string> = {
    preparing: "准备中",
    failed: "失败",
    started: "已发起",
  };
  const sizeLabel = $derived(
    checked ? (checked.size === 0 ? "0 B" : formatBytes(checked.size)) : "—",
  );

  function triggerDownload(downloadName: string) {
    // 实际传输交给浏览器原生附件下载；页面只发起一次请求，不接管进度或结果。
    const link = document.createElement("a");
    link.href = fileDownloadURL(nodeId, path);
    link.download = downloadName;
    document.body.append(link);
    link.click();
    link.remove();
  }

  function start() {
    if (closed || controller) return;
    status = "preparing";
    checked = null;
    error = "";
    const current = new AbortController();
    controller = current;
    void checkFileDownload(nodeId, path, current.signal)
      .then((result) => {
        if (closed || current.signal.aborted) return;
        checked = result;
        triggerDownload(result.name);
        status = "started";
      })
      .catch((cause) => {
        if (closed || current.signal.aborted) return;
        status = "failed";
        error =
          cause instanceof Error && cause.message !== ""
            ? cause.message
            : "下载准备失败，请重试";
      })
      .finally(() => {
        controller = undefined;
      });
  }

  function close() {
    if (closed) return;
    closed = true;
    // 准备中关闭只取消检查；已交给浏览器的下载由浏览器管理，不在此取消。
    controller?.abort();
    if (dialog.isConnected) dialog.close();
    onclose();
  }

  onMount(() => {
    previousFocus =
      document.activeElement instanceof HTMLElement
        ? document.activeElement
        : null;
    dialog.showModal();
    start();
    return () => {
      closed = true;
      controller?.abort();
      if (previousFocus?.isConnected) previousFocus.focus();
    };
  });
</script>

<dialog
  bind:this={dialog}
  class="download-modal"
  aria-labelledby="download-title"
  oncancel={(event) => {
    event.preventDefault();
    close();
  }}
  onclick={(event) => {
    // 点击落在弹窗边框盒之外（遮罩）才关闭，避免内容区留白误触。
    if (event.target !== dialog) return;
    const rect = dialog.getBoundingClientRect();
    if (
      event.clientX < rect.left ||
      event.clientX > rect.right ||
      event.clientY < rect.top ||
      event.clientY > rect.bottom
    )
      close();
  }}
>
  <header>
    <div>
      <h2 id="download-title">下载到本地</h2>
      <span title={path}>文件 · {name}</span>
    </div>
    <button type="button" class="close" aria-label="关闭下载" onclick={close}
      >×</button
    >
  </header>
  <div class="body">
    <div class="file-chip">
      <span class="file-icon" aria-hidden="true">▤</span>
      <div class="file-meta">
        <b title={name}>{name}</b>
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
        <dt>源文件</dt>
        <dd class="mono" title={path}>{path}</dd>
      </div>
      <div>
        <dt>下载文件名</dt>
        <dd class="mono" title={name}>{name}</dd>
      </div>
    </dl>

    {#if status === "preparing"}
      <div class="status" aria-live="polite">
        <b>正在准备下载…</b>
        <p>正在检查文件此刻是否可下载，通过后自动发起浏览器下载。</p>
        <p>发起后保存位置与传输进度由浏览器下载列表管理。</p>
      </div>
    {:else if status === "failed"}
      <div class="status failed" role="alert">
        <b>下载准备失败</b>
        <p class="error-text">{error}</p>
        <p>
          准备检查只确认文件此刻是可读普通文件，不保证随后的下载成功；失败可重试。
        </p>
      </div>
    {:else}
      <div class="status" aria-live="polite">
        <b>已发起下载，请在浏览器下载列表查看进度。</b>
        <p>保存位置与同名处理由浏览器管理。关闭此窗口不会中断下载。</p>
      </div>
    {/if}

    <p class="note">
      准备检查通过后按原文件以附件下载，不重新压缩；传输中的错误由浏览器在下载列表中显示。
    </p>
  </div>
  <footer>
    <small>所选节点 → 浏览器 → 本地设备</small>
    <div>
      {#if status === "preparing"}<button type="button" class="primary" disabled
          >准备中…</button
        >{:else if status === "failed"}<button
          type="button"
          class="primary"
          onclick={start}>重试</button
        >{:else}<button type="button" class="primary" onclick={start}
          >再次下载</button
        >{/if}<button type="button" onclick={close}>关闭</button>
    </div>
  </footer>
</dialog>

<style>
  .download-modal {
    width: min(720px, calc(100vw - 28px));
    max-height: calc(100dvh - 36px);
    margin: auto;
    padding: 0;
    border: 1px solid #d7e2dd;
    border-radius: 12px;
    background: #fff;
    color: #1c302e;
    box-shadow: 0 18px 50px #0004;
  }
  .download-modal::backdrop {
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
  }
  .badge[data-status="preparing"] {
    color: #47879a;
    background: #eaf4f8;
  }
  .badge[data-status="failed"] {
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
  .error-text {
    color: #b4544a;
    overflow-wrap: anywhere;
  }
  .note {
    margin: 12px 0 0;
    font-size: 11px;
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
  :global(html[data-theme="dark"]) .download-modal {
    background: #172b28;
    color: #deeee7;
    border-color: #36534a;
  }
  :global(html[data-theme="dark"])
    .download-modal
    :is(button:not(.close), .file-chip) {
    background: #203a33;
    color: #d3e5dc;
    border-color: #3e5e51;
  }
  :global(html[data-theme="dark"]) .download-modal :is(header, footer) {
    border-color: #36534a;
  }
  :global(html[data-theme="dark"]) .download-modal .status {
    background: #203e31;
    border-color: #365e47;
    color: #b5d8c1;
  }
  :global(html[data-theme="dark"]) .download-modal .status b {
    color: #54d6b0;
  }
  :global(html[data-theme="dark"]) .download-modal .status.failed {
    background: #3a2522;
    border-color: #5e3a34;
    color: #d8a49c;
  }
  :global(html[data-theme="dark"]) .download-modal .status.failed b,
  :global(html[data-theme="dark"]) .download-modal .status.failed .error-text {
    color: #e2a9a2;
  }
  :global(html[data-theme="dark"]) .download-modal .rows dt {
    color: #b5d8c1;
  }
  :global(html[data-theme="dark"]) .download-modal .primary {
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
    .rows > div {
      grid-template-columns: 1fr;
    }
    .file-meta b {
      max-width: 100%;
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

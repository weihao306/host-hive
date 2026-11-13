<script lang="ts">
  import { onMount } from "svelte";
  import { ApiError } from "../../api/client";
  import {
    createUpload,
    getUpload,
    uploadChunk,
    completeUpload,
    cancelUpload,
    createDirectory,
    listFiles,
  } from "../../api/files";
  import { formatBytes } from "../../utils/format";
  import type { FileList } from "../../types/files";

  let {
    nodeId,
    path,
    onclose,
    onuploaded,
    onopen,
  }: {
    nodeId: string;
    path: string;
    onclose: () => void;
    onuploaded: () => void;
    onopen: (path: string) => void;
  } = $props();

  type Status =
    | "queued"
    | "uploading"
    | "paused"
    | "completed"
    | "skipped"
    | "failed"
    | "cancelled";
  type Item = {
    key: number;
    file: File;
    name: string;
    status: Status;
    id: string;
    offset: number;
    error: string;
    target: string;
    destination: string;
    sha256: string;
    speed: number;
    controller?: AbortController;
  };
  const labels: Record<Status, string> = {
    queued: "排队中",
    uploading: "上传中",
    paused: "已暂停",
    completed: "已完成",
    skipped: "已跳过",
    failed: "失败",
    cancelled: "已取消",
  };
  let target = $state("");
  let policy = $state("keep_both");
  let preserveTime = $state(true);
  let setMode = $state(false);
  let mode = $state("0644");
  let ownerWWW = $state(false);
  let queue = $state<Item[]>([]);
  let error = $state("");
  let running = $state(false);
  let reading = $state(false);
  let dragging = $state(false);
  let browsing = $state(false);
  let browserList = $state<FileList | null>(null);
  let browserLoading = $state(false);
  let browserError = $state("");
  let newFolder = $state("");
  let creating = $state(false);
  let folderOpen = $state(false);
  let fileInput: HTMLInputElement;
  let folderInput: HTMLInputElement;
  let dialog: HTMLDialogElement;
  let nextKey = 1;
  let disposed = false;
  let processing = false;
  const busy = $derived(queue.some((item) => item.status === "uploading"));
  const unfinished = $derived(
    queue.some((item) =>
      ["queued", "uploading", "paused", "failed"].includes(item.status),
    ),
  );
  const total = $derived(queue.reduce((sum, item) => sum + item.file.size, 0));
  const transferred = $derived(
    queue.reduce((sum, item) => sum + item.offset, 0),
  );
  const speed = $derived(
    queue.reduce(
      (sum, item) => sum + (item.status === "uploading" ? item.speed : 0),
      0,
    ),
  );

  function message(cause: unknown): string {
    return cause instanceof Error ? cause.message : "操作失败，请重试";
  }
  function addFiles(files: { file: File; name: string }[]) {
    error = "";
    if (queue.length + files.length > 50) {
      error = "单次最多 50 个文件，请清空已完成项后重试";
      return;
    }
    if (files.some((item) => item.file.size > 2 * 1024 ** 3)) {
      error = "单文件上限为 2 GiB";
      return;
    }
    queue = [
      ...queue,
      ...files.map(({ file, name }) => ({
        key: nextKey++,
        file,
        name,
        status: "queued" as Status,
        id: "",
        offset: 0,
        error: "",
        target: "",
        destination: "",
        sha256: "",
        speed: 0,
      })),
    ];
    if (running) void processQueue();
  }

  // Directory readers may return entries in batches; stop once the queue limit is exceeded.
  async function dropFiles(event: DragEvent) {
    event.preventDefault();
    dragging = false;
    if (reading) return;
    const items = Array.from(event.dataTransfer?.items ?? []);
    const entries = items
      .map((item) => item.webkitGetAsEntry?.())
      .filter((entry): entry is FileSystemEntry => !!entry);
    const fallback = Array.from(event.dataTransfer?.files ?? []);
    const files: { file: File; name: string }[] = [];
    async function walk(entry: FileSystemEntry, parent = "") {
      if (queue.length + files.length >= 50)
        throw new Error("单次最多 50 个文件");
      const name = parent + entry.name;
      if (entry.isFile) {
        const file = await new Promise<File>((resolve, reject) =>
          (entry as FileSystemFileEntry).file(resolve, reject),
        );
        files.push({ file, name });
      } else if (entry.isDirectory) {
        const reader = (entry as FileSystemDirectoryEntry).createReader();
        while (true) {
          const batch = await new Promise<FileSystemEntry[]>(
            (resolve, reject) => reader.readEntries(resolve, reject),
          );
          if (!batch.length) break;
          for (const child of batch) await walk(child, name + "/");
        }
      }
    }
    reading = true;
    try {
      if (entries.length) {
        for (const entry of entries) await walk(entry);
      } else files.push(...fallback.map((file) => ({ file, name: file.name })));
      if (!disposed) addFiles(files);
    } catch (cause) {
      error = message(cause);
    } finally {
      reading = false;
    }
  }

  async function processQueue() {
    if (processing || disposed) return;
    processing = true;
    try {
      while (running && !disposed) {
        const item = queue.find((entry) => entry.status === "queued");
        if (!item) break;
        item.status = "uploading";
        item.error = "";
        const controller = new AbortController();
        item.controller = controller;
        try {
          let session;
          if (item.id) {
            try {
              session = await getUpload(nodeId, item.id);
            } catch (cause) {
              if (!(cause instanceof ApiError) || cause.status !== 404)
                throw cause;
              item.id = "";
              item.offset = 0;
            }
          }
          if (!item.id) {
            item.target = target.trim();
            session = await createUpload(nodeId, {
              path: item.target,
              name: item.name,
              size: item.file.size,
              policy,
              modified_ms: preserveTime ? item.file.lastModified : 0,
              mode: setMode ? mode : "",
              owner_www: ownerWWW,
            });
            item.id = session.id;
          }
          if (disposed || (item.status as Status) === "cancelled") {
            await cancelUpload(nodeId, item.id);
            item.id = "";
            continue;
          }
          if (item.status !== "uploading") continue;
          item.offset = session!.offset;
          while (
            item.offset < item.file.size &&
            item.status === "uploading" &&
            !disposed
          ) {
            const start = performance.now();
            const previous = item.offset;
            const result = await uploadChunk(
              nodeId,
              item.id,
              previous,
              item.file.slice(previous, previous + 4 * 1024 ** 2),
              controller.signal,
            );
            item.offset = result.offset;
            item.speed =
              (item.offset - previous) /
              Math.max(0.001, (performance.now() - start) / 1000);
          }
          if (disposed || item.status !== "uploading") continue;
          const result = await completeUpload(nodeId, item.id);
          item.status = result.status || "completed";
          item.destination = result.path || "";
          item.sha256 = result.sha256 || "";
          item.id = "";
          onuploaded();
        } catch (cause) {
          if (item.status === "uploading") {
            item.status = "failed";
            item.error = message(cause);
          }
        } finally {
          item.controller = undefined;
          item.speed = 0;
        }
      }
    } finally {
      processing = false;
      if (!queue.some((item) => item.status === "queued")) running = false;
    }
  }

  function start() {
    error = "";
    if (!target.trim().startsWith("/")) {
      error = "目标目录必须是绝对路径";
      return;
    }
    if (setMode && !/^0?[0-7]{3}$/.test(mode)) {
      error = "权限必须为三或四位八进制数";
      return;
    }
    for (const item of queue)
      if (item.status === "paused") item.status = "queued";
    running = true;
    void processQueue();
  }

  function pause(item: Item) {
    item.status = "paused";
    item.controller?.abort();
  }
  function pauseAll() {
    running = false;
    for (const item of queue)
      if (["queued", "uploading"].includes(item.status)) pause(item);
  }
  function retry(item: Item) {
    item.status = "queued";
    item.error = "";
    running = true;
    void processQueue();
  }
  async function cancel(item: Item) {
    const id = item.id;
    item.status = "cancelled";
    item.controller?.abort();
    if (id) {
      try {
        await cancelUpload(nodeId, id);
        item.id = "";
      } catch (cause) {
        if (!(cause instanceof ApiError && cause.status === 404)) {
          item.error = "取消清理失败：" + message(cause);
          error = item.error;
        }
      }
    }
  }
  async function cancelAll() {
    running = false;
    await Promise.all(
      queue
        .filter(
          (item) =>
            !["completed", "skipped", "cancelled"].includes(item.status),
        )
        .map(cancel),
    );
  }
  async function close() {
    if (unfinished && !window.confirm("关闭将取消未完成的上传，确定关闭吗？"))
      return;
    await cancelAll();
    onclose();
  }

  async function openDirectory(directory: string) {
    if (
      unfinished &&
      !window.confirm("打开目录将取消未完成的上传，确定继续吗？")
    )
      return;
    await cancelAll();
    onopen(directory);
  }

  async function browse(path: string) {
    browsing = true;
    browserLoading = true;
    browserError = "";
    try {
      browserList = await listFiles(nodeId, path, false);
    } catch (cause) {
      browserError = message(cause);
    } finally {
      browserLoading = false;
    }
  }
  async function mkdir() {
    if (
      !newFolder.trim() ||
      /[/\\]/.test(newFolder) ||
      [".", ".."].includes(newFolder.trim())
    ) {
      error = "请输入不含路径分隔符的子目录名称";
      return;
    }
    creating = true;
    error = "";
    try {
      const result = await createDirectory(
        nodeId,
        target.replace(/\/$/, "") + "/" + newFolder.trim(),
      );
      target = result.path;
      newFolder = "";
      folderOpen = false;
      onuploaded();
    } catch (cause) {
      error = message(cause);
    } finally {
      creating = false;
    }
  }

  onMount(() => {
    target = path;
    dialog.showModal();
    const beforeUnload = (event: BeforeUnloadEvent) => {
      if (unfinished) {
        event.preventDefault();
        event.returnValue = "";
      }
    };
    window.addEventListener("beforeunload", beforeUnload);
    return () => {
      disposed = true;
      running = false;
      window.removeEventListener("beforeunload", beforeUnload);
      for (const item of queue) {
        item.controller?.abort();
        if (item.id) void cancelUpload(nodeId, item.id).catch(() => {});
      }
    };
  });
</script>

<dialog
  bind:this={dialog}
  class="upload-modal"
  aria-labelledby="upload-title"
  oncancel={(event) => {
    event.preventDefault();
    void close();
  }}
>
  <header>
    <div>
      <h2 id="upload-title">上传文件</h2>
      <span title={target}>到 {target}</span>
    </div>
    <button
      type="button"
      class="close"
      aria-label="关闭上传"
      onclick={() => void close()}>×</button
    >
  </header>
  <div class="body">
    <input
      class="file-input"
      type="file"
      multiple
      bind:this={fileInput}
      aria-label="选择上传文件"
      onchange={() => {
        addFiles(
          Array.from(fileInput.files ?? []).map((file) => ({
            file,
            name: file.name,
          })),
        );
        fileInput.value = "";
      }}
    />
    <input
      class="file-input"
      type="file"
      multiple
      webkitdirectory
      bind:this={folderInput}
      aria-label="选择上传文件夹"
      onchange={() => {
        addFiles(
          Array.from(folderInput.files ?? []).map((file) => ({
            file,
            name: file.webkitRelativePath || file.name,
          })),
        );
        folderInput.value = "";
      }}
    />
    <div
      class:dragging
      class="drop-zone"
      role="region"
      aria-label="拖拽上传区域"
      ondragover={(event) => {
        event.preventDefault();
        dragging = true;
      }}
      ondragleave={() => (dragging = false)}
      ondrop={(event) => void dropFiles(event)}
    >
      <span class="upload-icon" aria-hidden="true">↑</span>
      <b
        >拖拽文件或文件夹到此处，或<button
          type="button"
          class="link"
          onclick={() => fileInput.click()}>点击选择文件</button
        ></b
      >
      <div>
        <button type="button" class="link" onclick={() => folderInput.click()}
          >选择文件夹</button
        ><small
          >最多 50 个文件 · 单文件 2 GiB · 分块 4 MiB · 支持会话内续传</small
        >
      </div>
      {#if reading}<small>正在读取文件夹…</small>{/if}
    </div>

    <div class="target-row">
      <label for="upload-target">目标目录</label><input
        id="upload-target"
        class="mono"
        bind:value={target}
        disabled={busy}
      /><button
        type="button"
        disabled={busy}
        onclick={() => void browse(target)}>浏览…</button
      >
    </div>
    <div class="target-hint">
      <small
        >目标目录必须存在；文件夹上传会创建其内部子目录（不含空目录）。</small
      ><button
        type="button"
        disabled={busy}
        onclick={() => (folderOpen = !folderOpen)}>＋ 新建文件夹</button
      >
    </div>
    {#if folderOpen}<form
        class="new-folder"
        onsubmit={(event) => {
          event.preventDefault();
          void mkdir();
        }}
      >
        <input
          aria-label="新文件夹名称"
          placeholder="子目录名称"
          bind:value={newFolder}
          disabled={creating}
        /><button type="submit" disabled={creating || busy}
          >{creating ? "创建中…" : "创建并选择"}</button
        >
      </form>{/if}
    {#if browsing}
      <section class="browser" aria-label="选择目标目录">
        <div>
          <b class="mono">{browserList?.path || target}</b><button
            type="button"
            onclick={() => (browsing = false)}>收起</button
          >
        </div>
        {#if browserError}<p role="alert">{browserError}</p>{/if}
        {#if browserLoading}<p>正在读取目录…</p>{:else if browserList}
          <div class="directories">
            {#if browserList.parent}<button
                type="button"
                onclick={() => void browse(browserList!.parent)}
                >↑ 上级目录</button
              >{/if}{#each browserList.entries.filter((entry) => entry.type === "dir" || entry.directory) as entry}<button
                type="button"
                onclick={() => void browse(entry.path)}>▱ {entry.name}</button
              >{/each}
          </div>
          <button
            type="button"
            disabled={browserList.read_only}
            onclick={() => {
              target = browserList!.path;
              browsing = false;
            }}>选择此目录{browserList.read_only ? "（只读）" : ""}</button
          >
        {/if}
      </section>
    {/if}
    <fieldset disabled={busy}>
      <legend>同名文件</legend>
      <div class="policies">
        {#each [["overwrite", "覆盖"], ["keep_both", "保留两者"], ["skip", "跳过"]] as [value, label]}<label
            ><input
              type="radio"
              name="upload-policy"
              {value}
              bind:group={policy}
            />{label}</label
          >{/each}
      </div>
      <small
        >「保留两者」追加 -1、-2 后缀；覆盖不可恢复，拒绝只读文件和符号链接。</small
      >
    </fieldset>
    <div class="options">
      <label
        ><input
          type="checkbox"
          bind:checked={preserveTime}
          disabled={busy}
        />保留原始修改时间</label
      ><label
        ><input
          type="checkbox"
          bind:checked={setMode}
          disabled={busy}
        />上传后设置权限</label
      ><input
        class="mode mono"
        aria-label="上传文件权限"
        bind:value={mode}
        disabled={!setMode || busy}
        maxlength="4"
      /><label
        ><input type="checkbox" bind:checked={ownerWWW} disabled={busy} />所有者
        www:www</label
      >
    </div>
    {#if error}<p class="error" role="alert">{error}</p>{/if}
    <div class="queue-heading">
      <h3>传输队列 <small>{queue.length} 项 · {formatBytes(total)}</small></h3>
      <div>
        <button type="button" disabled={!unfinished} onclick={pauseAll}
          >全部暂停</button
        ><button
          type="button"
          onclick={() =>
            (queue = queue.filter(
              (item) =>
                !["completed", "skipped", "cancelled"].includes(item.status),
            ))}>清空已完成</button
        >
      </div>
    </div>
    <div class="queue" aria-live="polite">
      {#if !queue.length}<p class="empty">选择文件后点击「开始上传」</p>{/if}
      {#each queue as item (item.key)}
        <article class="queue-item">
          <div class="file-icon" aria-hidden="true">▤</div>
          <div class="item-content">
            <div class="item-title">
              <b title={item.name}>{item.name}</b><small
                >{formatBytes(item.file.size)}</small
              ><span class="badge" data-status={item.status}
                >{labels[item.status]}</span
              >
            </div>
            <div class="item-details">
              <small
                class:error-text={item.status === "failed"}
                title={item.sha256 ? `SHA-256: ${item.sha256}` : item.error}
                >{item.error ||
                  (item.status === "uploading"
                    ? `${formatBytes(item.speed)}/s · ${item.speed ? `剩余约 ${Math.ceil((item.file.size - item.offset) / item.speed)} 秒 · ` : ""}分块 ${Math.ceil(item.offset / (4 * 1024 ** 2))}/${Math.ceil(item.file.size / (4 * 1024 ** 2))}`
                    : item.status === "completed"
                      ? item.destination
                      : item.status === "skipped"
                        ? "同名文件已存在，已跳过"
                        : item.status === "paused"
                          ? "已暂停，可从已确认分块继续"
                          : item.status === "queued"
                            ? "等待上传"
                            : labels[item.status])}</small
              >
              <div class="item-actions">
                {#if item.status === "uploading"}<button
                    type="button"
                    onclick={() => pause(item)}>暂停</button
                  >{/if}
                {#if ["paused", "failed"].includes(item.status)}<button
                    type="button"
                    onclick={() => retry(item)}
                    >{item.status === "failed" ? "重试" : "继续"}</button
                  >{/if}
                {#if ["completed", "skipped"].includes(item.status)}<button
                    type="button"
                    onclick={() => {
                      const directory =
                        item.destination.slice(
                          0,
                          item.destination.lastIndexOf("/"),
                        ) || "/";
                      void openDirectory(directory);
                    }}>打开目录</button
                  >{:else if item.status !== "cancelled"}<button
                    type="button"
                    class="danger"
                    onclick={() => void cancel(item)}>取消</button
                  >{/if}
              </div>
            </div>
            <progress
              max={item.file.size || 1}
              value={item.status === "completed"
                ? item.file.size || 1
                : item.offset}
              aria-label={`${item.name} 上传进度`}
            ></progress>
          </div>
        </article>
      {/each}
    </div>
    <aside>
      <b>节点文件上传</b>
      <p>
        上传到白名单可写目录，完成后原子发布；未设置权限时为 0600。会话空闲 30
        分钟过期，关闭页面会取消未完成上传。服务重启后不支持恢复。
      </p>
      <p>Agent 文件通道断线后未完成上传会清理，需重新上传。文件操作记录尚未支持。</p>
    </aside>
  </div>
  <footer>
    <small
      >已传输 {formatBytes(transferred)} / {formatBytes(total)}（{total
        ? Math.floor((transferred / total) * 100)
        : 0}%）{speed ? ` · ${formatBytes(speed)}/s` : ""}</small
    >
    <div>
      <button
        type="button"
        onclick={() => void cancelAll()}
        disabled={!unfinished}>全部取消</button
      ><button
        type="button"
        class="primary"
        disabled={busy ||
          reading ||
          !queue.some((item) => ["queued", "paused"].includes(item.status))}
        onclick={start}>开始上传</button
      >
    </div>
  </footer>
</dialog>

<style>
  .upload-modal {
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
  .upload-modal::backdrop {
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
  button,
  input {
    font: inherit;
  }
  button {
    padding: 6px 11px;
    border: 1px solid #d2ded8;
    border-radius: 8px;
    background: #fff;
    color: #526662;
    cursor: pointer;
    font-size: 11px;
  }
  button:disabled {
    opacity: 0.5;
    cursor: not-allowed;
  }
  button:hover:enabled {
    background: #eaf7f1;
  }
  button:focus-visible,
  input:focus-visible {
    outline: 2px solid #27b98f;
    outline-offset: 2px;
  }
  button.close {
    border: 0;
    font-size: 24px;
    padding: 0 3px;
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
  .file-input {
    position: absolute;
    width: 1px;
    height: 1px;
    overflow: hidden;
    clip-path: inset(50%);
  }
  .drop-zone {
    display: flex;
    align-items: center;
    flex-direction: column;
    gap: 7px;
    background: #f7fbf9;
    border: 1.4px dashed #9fd8c4;
    border-radius: 10px;
    padding: 12px;
    text-align: center;
  }
  .drop-zone.dragging {
    background: #e7f7f0;
    border-color: #228365;
  }
  .upload-icon {
    width: 38px;
    height: 38px;
    border-radius: 50%;
    display: grid;
    place-items: center;
    background: #e7f7f0;
    color: #27b98f;
    font-size: 26px;
  }
  .drop-zone b {
    font-size: 12px;
  }
  .drop-zone > div {
    display: flex;
    flex-wrap: wrap;
    justify-content: center;
    align-items: center;
    gap: 8px;
  }
  .link {
    padding: 0;
    border: 0;
    background: transparent;
    color: #228365;
    font-weight: 600;
  }
  input:not([type="checkbox"]):not([type="radio"]):not([type="file"]) {
    min-width: 0;
    border: 1px solid #d2ded8;
    background: #fafcfa;
    color: inherit;
    border-radius: 8px;
    padding: 8px 12px;
    font-size: 12px;
  }
  input[type="checkbox"],
  input[type="radio"] {
    accent-color: #228365;
  }
  .mono {
    font-family: ui-monospace, monospace;
  }
  .target-row {
    display: grid;
    grid-template-columns: 65px minmax(0, 1fr) 85px;
    gap: 10px;
    align-items: center;
    margin-top: 16px;
    font-size: 12px;
  }
  .target-hint {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 12px;
    padding: 8px 0 0 75px;
  }
  .target-hint button {
    white-space: nowrap;
    font-size: 10px;
    background: #f5f8f6;
  }
  .new-folder {
    display: flex;
    gap: 8px;
    margin-top: 8px;
    padding-left: 75px;
  }
  .new-folder input {
    flex: 1;
  }
  fieldset {
    border: 0;
    margin: 16px 0 0;
    padding: 0;
    display: grid;
    grid-template-columns: 65px 1fr;
    gap: 8px 10px;
  }
  legend {
    float: left;
    font-size: 12px;
    padding: 0;
  }
  .policies {
    display: flex;
    gap: 24px;
    font-size: 12px;
  }
  label {
    display: inline-flex;
    align-items: center;
    gap: 6px;
  }
  fieldset small {
    grid-column: 2;
  }
  .options {
    display: flex;
    align-items: center;
    flex-wrap: wrap;
    gap: 12px;
    margin-top: 16px;
    font-size: 11px;
  }
  input.mode {
    width: 64px;
    padding: 5px 8px !important;
  }
  .queue-heading {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 10px;
    margin-top: 16px;
    border-top: 1px solid #ecf1ef;
    padding-top: 12px;
  }
  h3 {
    margin: 0;
    font-size: 13px;
  }
  h3 small {
    margin-left: 8px;
    font-weight: 400;
  }
  .queue-heading > div {
    display: flex;
    gap: 6px;
  }
  .queue-heading button {
    font-size: 10px;
    background: #f5f8f6;
  }
  .queue {
    display: flex;
    flex-direction: column;
    gap: 8px;
    padding: 10px 0;
    max-height: 330px;
    overflow-y: auto;
  }
  .queue-item {
    display: flex;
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
  .item-content {
    min-width: 0;
    flex: 1;
  }
  .item-title {
    display: flex;
    align-items: center;
    flex-wrap: wrap;
    gap: 10px;
  }
  .item-title b {
    max-width: 60%;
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
  .badge[data-status="completed"] {
    color: #228365;
    background: #e7f7f0;
  }
  .badge[data-status="uploading"] {
    color: #47879a;
    background: #eaf4f8;
  }
  .badge[data-status="failed"] {
    color: #b4544a;
    background: #fdecea;
  }
  .item-details {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 8px;
    margin: 6px 0;
  }
  .item-details small {
    overflow-wrap: anywhere;
    min-width: 0;
  }
  .item-actions {
    display: flex;
    gap: 5px;
    flex-shrink: 0;
  }
  .item-actions button {
    font-size: 10px;
    padding: 4px 8px;
  }
  .danger {
    color: #b45f58;
    border-color: #eadada;
  }
  .error,
  .error-text {
    color: #b4544a;
    font-size: 11px;
  }
  progress {
    width: 100%;
    height: 6px;
    display: block;
    border: 0;
    border-radius: 3px;
    overflow: hidden;
    background: #edf2ef;
    accent-color: #27b98f;
  }
  progress::-webkit-progress-bar {
    background: #edf2ef;
  }
  progress::-webkit-progress-value {
    background: #27b98f;
    border-radius: 3px;
  }
  progress::-moz-progress-bar {
    background: #27b98f;
  }
  .empty {
    color: #82928f;
    text-align: center;
    font-size: 12px;
    padding: 26px 0;
  }
  aside {
    margin-top: 12px;
    padding: 13px 16px;
    border: 1px solid #dceee6;
    border-radius: 9px;
    background: #f1f8f5;
    color: #385e52;
    font-size: 11px;
  }
  aside p {
    font-size: 10px;
    line-height: 1.6;
    margin: 5px 0 0;
  }
  footer {
    border-top: 1px solid #e0e9e5;
  }
  footer > div {
    display: flex;
    gap: 10px;
    flex-shrink: 0;
  }
  footer button {
    padding: 10px 16px;
    font-size: 12px;
  }
  button.primary {
    background: #173e37;
    color: #f4fffc;
    border-color: #173e37;
  }
  button.primary:hover:enabled {
    background: #24574d;
  }
  .browser {
    margin-top: 10px;
    padding: 12px;
    border: 1px solid #d2ded8;
    border-radius: 8px;
    font-size: 12px;
  }
  .browser > div:first-child {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 8px;
    overflow-wrap: anywhere;
  }
  .directories {
    display: flex;
    flex-direction: column;
    max-height: 160px;
    overflow-y: auto;
    margin: 8px 0;
    gap: 4px;
  }
  .directories button {
    text-align: left;
    overflow-wrap: anywhere;
  }
  :global(html[data-theme="dark"]) .upload-modal {
    background: #172b28;
    color: #deeee7;
    border-color: #36534a;
  }
  :global(html[data-theme="dark"])
    .upload-modal
    :is(
      button,
      input:not([type="checkbox"]):not([type="radio"]),
      .queue-item,
      .drop-zone
    ) {
    background: #203a33;
    color: #d3e5dc;
    border-color: #3e5e51;
  }
  :global(html[data-theme="dark"])
    .upload-modal
    :is(header, footer, .queue-heading, .browser) {
    border-color: #36534a;
  }
  :global(html[data-theme="dark"]) .upload-modal aside {
    background: #203e31;
    border-color: #365e47;
    color: #b5d8c1;
  }
  :global(html[data-theme="dark"]) .upload-modal .primary {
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
    .target-row {
      grid-template-columns: 1fr 75px;
    }
    .target-row label {
      grid-column: 1 / -1;
    }
    .target-hint,
    .new-folder {
      padding-left: 0;
    }
    .target-hint {
      align-items: flex-start;
    }
    fieldset {
      grid-template-columns: 1fr;
    }
    fieldset small {
      grid-column: 1;
    }
    .queue-heading {
      flex-wrap: wrap;
    }
    .item-details {
      align-items: flex-start;
      flex-direction: column;
    }
    .item-actions {
      align-self: flex-end;
    }
    footer {
      flex-wrap: wrap;
    }
    footer > div {
      margin-left: auto;
    }
    .item-title b {
      max-width: 100%;
    }
    button {
      min-height: 30px;
    }
  }
</style>

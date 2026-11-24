<script lang="ts">
  import { onMount } from "svelte";
  import { ApiError } from "../lib/api/client";
  import { getNode } from "../lib/api/nodes";
  import {
    getFileSettings,
    getFileStat,
    listFiles,
    renameFile,
  } from "../lib/api/files";
  import { formatBytes } from "../lib/utils/format";
  import type {
    FileEntry,
    FileDeleteResult,
    FileList,
    FileMutation,
    FilePermissionsResult,
    FileSettings,
    FileStat,
  } from "../lib/types/files";
  import type { Node } from "../lib/types/node";
  import NodeShell from "../lib/components/layout/NodeShell.svelte";
  import FileArchiveDownloadModal from "../lib/components/files/FileArchiveDownloadModal.svelte";
  import FileCreateModal from "../lib/components/files/FileCreateModal.svelte";
  import FileDeleteModal from "../lib/components/files/FileDeleteModal.svelte";
  import FileDownloadModal from "../lib/components/files/FileDownloadModal.svelte";
  import FileEditorModal from "../lib/components/files/FileEditorModal.svelte";
  import FilePermissionsModal from "../lib/components/files/FilePermissionsModal.svelte";
  import FileTransferModal from "../lib/components/files/FileTransferModal.svelte";
  import FileUploadModal from "../lib/components/files/FileUploadModal.svelte";

  let { nodeId }: { nodeId: string } = $props();

  const pathNodeID = $derived(decodeURIComponent(nodeId || "local"));

  type SortKey = "name" | "size" | "time";

  let node = $state<Node | null>(null);
  let settings = $state<FileSettings | null>(null);
  let list = $state<FileList | null>(null);
  let currentPath = $state("");
  let loading = $state(false);
  let errorMessage = $state("");
  let showHidden = $state(false);
  let query = $state("");
  let sortKey = $state<SortKey>("name");
  let sortAsc = $state(true);
  let pathEditing = $state(false);
  let pathDraft = $state("");
  let statEntry = $state<FileStat | null>(null);
  let statLoading = $state(false);
  let statError = $state("");
  // 属性请求序号：关闭弹窗或组件卸载时递增，使过期响应不再作用于弹窗。
  let statSeq = 0;
  let editingPath = $state("");
  let downloadPath = $state("");
  let archivePath = $state("");
  let uploadOpen = $state(false);
  let createOpen = $state(false);
  let permissionsEntry = $state<FileEntry | null>(null);
  let transferRequest = $state<{ paths: string[]; action: "copy" | "move" } | null>(null);
  let selectedPaths = $state<string[]>([]);
  let selectionError = $state("");
  let deletePaths = $state<string[]>([]);
  let deleteNotice = $state("");
  let highlightedPath = $state("");
  let renamingPath = $state("");
  let renameDraft = $state("");
  let renameError = $state("");
  let renameSaving = $state(false);
  let renameInput = $state<HTMLInputElement>();
  let selectAllInput = $state<HTMLInputElement>();
  let referenceWarning = $state<FileMutation | null>(null);
  let highlightTimer: ReturnType<typeof setTimeout> | undefined;

  // 浏览历史保存在内存中；地址栏同步当前路径，刷新页面后可恢复到同一目录。
  let history = $state<string[]>([]);
  let historyCursor = $state(-1);
  // 目录请求序号：新请求开始或组件卸载时递增，使过期响应不再作用于页面。
  let requestSeq = 0;

  const nodeName = $derived(node ? node.name || "未命名节点" : "正在读取节点…");
  const nodeStatusLabel = $derived(
    node ? (node.status === "online" ? "在线" : "离线") : "连接中",
  );
  const online = $derived(node === null || node.status === "online");
  const address = $derived(node?.ip || node?.hostname || "—");
  const isAgent = $derived(node?.connection_type === "agent");

  // 只有普通文件与指向普通文件的软链接可下载；目录、特殊文件和悬挂链接不显示入口。
  function isDownloadable(entry: FileEntry): boolean {
    return (
      entry.type === "file" ||
      (entry.type === "symlink" && entry.link_target_type === "file")
    );
  }

  const entries = $derived.by(() => {
    const items = list?.entries ?? [];
    const keyword = query.trim().toLowerCase();
    const filtered = keyword
      ? items.filter((item) => item.name.toLowerCase().includes(keyword))
      : items;
    return [...filtered].sort((left, right) => {
      const leftDir = left.type === "dir" || left.directory;
      const rightDir = right.type === "dir" || right.directory;
      if (leftDir !== rightDir) return leftDir ? -1 : 1;
      let order = 0;
      if (sortKey === "size") {
        order = left.size - right.size;
      } else if (sortKey === "time") {
        order = left.modified_at.localeCompare(right.modified_at);
      } else {
        order = left.name.localeCompare(right.name, "zh-CN");
      }
      return sortAsc ? order : -order;
    });
  });

  const selectedEntries = $derived(
    (list?.entries ?? []).filter((entry) => selectedPaths.includes(entry.path)),
  );
  const selectableEntries = $derived(
    entries.filter(
      (entry) =>
        !list?.read_only && !entry.read_only && renamingPath !== entry.path,
    ),
  );
  const allVisibleSelected = $derived(
    selectableEntries.length > 0 &&
      selectableEntries.every((entry) => selectedPaths.includes(entry.path)),
  );
  const someVisibleSelected = $derived(
    selectableEntries.some((entry) => selectedPaths.includes(entry.path)),
  );

  const breadcrumbs = $derived.by(() => {
    const path = currentPath || "/";
    if (path === "/") return [{ label: "根目录", path: "/" }];
    const segments = path.split("/").filter(Boolean);
    const crumbs = [{ label: "根目录", path: "/" }];
    let accumulated = "";
    for (const segment of segments) {
      accumulated += `/${segment}`;
      crumbs.push({ label: segment, path: accumulated });
    }
    return crumbs;
  });

  const canGoBack = $derived(historyCursor > 0);
  const canGoForward = $derived(
    historyCursor >= 0 && historyCursor < history.length - 1,
  );
  const canGoUp = $derived(Boolean(list?.parent));
  const usage = $derived(
    list?.mount && list.mount.total_bytes > 0
      ? Math.min(100, (list.mount.used_bytes / list.mount.total_bytes) * 100)
      : 0,
  );

  function errorText(error: unknown): string {
    if (error instanceof ApiError) return error.message;
    return "无法读取目录，请稍后重试";
  }

  function syncURL(path: string) {
    const suffix =
      path && path !== "/" ? `?path=${encodeURIComponent(path)}` : "";
    window.history.replaceState(
      null,
      "",
      `/nodes/${encodeURIComponent(pathNodeID)}/files${suffix}`,
    );
  }

  async function loadPath(path: string, remember = true) {
    const seq = ++requestSeq;
    loading = true;
    errorMessage = "";
    statEntry = null;
    try {
      const result = await listFiles(pathNodeID, path, showHidden);
      if (seq !== requestSeq) return;
      list = result;
      currentPath = result.path;
      pathDraft = result.path;
      selectedPaths = [];
      selectionError = "";
      syncURL(result.path);
      if (remember) {
        history = [...history.slice(0, historyCursor + 1), result.path];
        historyCursor = history.length - 1;
      }
    } catch (error) {
      if (seq !== requestSeq) return;
      list = null;
      selectedPaths = [];
      selectionError = "";
      errorMessage = errorText(error);
    } finally {
      if (seq === requestSeq) loading = false;
    }
  }

  function goBack() {
    if (!canGoBack) return;
    historyCursor -= 1;
    void loadPath(history[historyCursor], false);
  }

  function goForward() {
    if (!canGoForward) return;
    historyCursor += 1;
    void loadPath(history[historyCursor], false);
  }

  function goUp() {
    if (list?.parent) void loadPath(list.parent);
  }

  function openEntry(entry: FileEntry) {
    if (entry.type === "dir" || entry.directory) {
      void loadPath(entry.path);
    }
  }

  function toggleSelection(entry: FileEntry, checked: boolean) {
    selectionError = "";
    if (checked) {
      if (list?.read_only || entry.read_only) return;
      if (selectedPaths.includes(entry.path)) return;
      if (selectedPaths.length >= 64) {
        selectionError = "单次最多删除 64 项，请先处理当前选择";
        return;
      }
      selectedPaths = [...selectedPaths, entry.path];
    } else {
      selectedPaths = selectedPaths.filter((path) => path !== entry.path);
    }
  }

  function toggleVisibleSelection(checked: boolean) {
    selectionError = "";
    if (!checked) {
      const visible = new Set(selectableEntries.map((entry) => entry.path));
      selectedPaths = selectedPaths.filter((path) => !visible.has(path));
      return;
    }
    const additions = selectableEntries.filter(
      (entry) => !selectedPaths.includes(entry.path),
    );
    if (selectedPaths.length + additions.length > 64) {
      selectionError = "当前选择将超过 64 项，请缩小筛选范围或分批删除";
      return;
    }
    selectedPaths = [...selectedPaths, ...additions.map((entry) => entry.path)];
  }

  function requestDelete(paths: string[]) {
    deleteNotice = "";
    selectionError = "";
    deletePaths = [...paths];
  }

  function requestTransfer(paths: string[], action: "copy" | "move") {
    transferRequest = { paths: [...paths], action };
  }

  async function handleDeleteChanged(result?: FileDeleteResult) {
    await loadPath(currentPath, false);
    selectedPaths = [];
    if (result) {
      deleteNotice = result.error
        ? `删除已停止：永久删除 ${result.deleted.length} 项，剩余 ${result.remaining.length} 项；已删除项目不会回滚。`
        : `已永久删除 ${result.deleted.length} 项，目录已刷新。`;
    }
  }

  function parentPath(path: string): string {
    const index = path.lastIndexOf("/");
    return index <= 0 ? "/" : path.slice(0, index);
  }

  function highlightEntry(path: string) {
    if (highlightTimer) clearTimeout(highlightTimer);
    highlightedPath = path;
    highlightTimer = setTimeout(() => {
      highlightedPath = "";
    }, 2000);
  }

  async function handleCreated(mutation: FileMutation) {
    const directory = currentPath;
    await loadPath(directory, false);
    if (parentPath(mutation.entry.path) === directory) {
      highlightEntry(mutation.entry.path);
    }
  }

  // 权限与属主不改变路径：刷新当前列表并高亮该条目，与重命名成功后一致。
  async function handlePermissionsSaved(result: FilePermissionsResult) {
    await loadPath(currentPath, false);
    highlightEntry(result.entry.path);
  }

  function startRename(entry: FileEntry) {
    if (list?.read_only || entry.read_only || renameSaving) return;
    renamingPath = entry.path;
    renameDraft = entry.name;
    renameError = "";
    referenceWarning = null;
  }

  function cancelRename() {
    if (renameSaving) return;
    renamingPath = "";
    renameError = "";
  }

  async function submitRename(entry: FileEntry) {
    if (renameSaving) return;
    const nextName = renameDraft;
    if (nextName === entry.name) {
      cancelRename();
      return;
    }
    if (
      !nextName ||
      nextName.includes("/") ||
      nextName.includes("\0") ||
      nextName === "." ||
      nextName === ".." ||
      new TextEncoder().encode(nextName).length > 255
    ) {
      renameError = "名称不能为空、包含 / 或 NUL，且不能超过 255 字节";
      return;
    }
    renameSaving = true;
    renameError = "";
    try {
      const mutation = await renameFile(pathNodeID, {
        path: entry.path,
        name: nextName,
      });
      renamingPath = "";
      referenceWarning =
        mutation.affected_websites.length ||
        mutation.affected_certificates.length
          ? mutation
          : null;
      await loadPath(currentPath, false);
      highlightEntry(mutation.entry.path);
    } catch (error) {
      renameError =
        error instanceof ApiError ? error.message : "重命名失败，请稍后重试";
    } finally {
      renameSaving = false;
    }
  }

  function referenceField(field: string): string {
    const labels: Record<string, string> = {
      target: "代理目标",
      log_path: "访问日志",
      custom_config: "自定义配置",
      "ssl.cert_path": "证书文件",
      "ssl.key_path": "私钥文件",
      webroot: "Webroot",
      cert_dir: "证书目录",
      files: "证书文件",
    };
    return labels[field] || field;
  }

  $effect(() => {
    if (renamingPath && renameInput) {
      renameInput.focus();
      renameInput.select();
    }
  });

  $effect(() => {
    if (selectAllInput) {
      selectAllInput.indeterminate = someVisibleSelected && !allVisibleSelected;
    }
  });

  function toggleSort(key: SortKey) {
    if (sortKey === key) {
      sortAsc = !sortAsc;
      return;
    }
    sortKey = key;
    sortAsc = true;
  }

  function submitPath() {
    const target = pathDraft.trim();
    pathEditing = false;
    if (!target || target === currentPath) return;
    void loadPath(target);
  }

  async function showStat(entry: FileEntry) {
    const seq = ++statSeq;
    statEntry = null;
    statError = "";
    statLoading = true;
    try {
      const stat = await getFileStat(pathNodeID, entry.path);
      // 过期响应（弹窗已关闭或组件已卸载）直接丢弃，不重开弹窗。
      if (seq !== statSeq) return;
      statEntry = stat;
    } catch (error) {
      if (seq !== statSeq) return;
      statError = errorText(error);
    } finally {
      if (seq === statSeq) statLoading = false;
    }
  }

  function closeStat() {
    statSeq += 1;
    statEntry = null;
    statError = "";
    statLoading = false;
  }

  function formatModified(value: string): string {
    if (!value) return "—";
    const date = new Date(value);
    if (Number.isNaN(date.getTime())) return "—";
    const pad = (input: number) => String(input).padStart(2, "0");
    return `${date.getFullYear()}-${pad(date.getMonth() + 1)}-${pad(date.getDate())} ${pad(date.getHours())}:${pad(date.getMinutes())}`;
  }

  function kindForName(name: string): string {
    const lower = name.toLowerCase();
    if (/\.(png|jpe?g|gif|webp|svg|ico|bmp)$/.test(lower)) return "image";
    if (/\.(zip|tar|gz|tgz|bz2|xz|7z|rar)$/.test(lower)) return "archive";
    if (/\.(conf|ini|yaml|yml|json|toml|xml)$/.test(lower)) return "config";
    if (/\.(sh|bash|zsh|py|js|ts|go)$/.test(lower)) return "script";
    if (
      /\.(log|out)$/.test(lower) ||
      lower.startsWith("id_") ||
      lower.endsWith(".key") ||
      lower.endsWith(".pem")
    )
      return "log";
    return "file";
  }

  // 软链接图标按解析后的目标选择：目录链接用目录图标、文件链接按目标扩展名
  // 选择类型图标并叠加链接角标；悬挂链接只显示链接图标。
  function fileKind(entry: FileEntry): string {
    if (entry.type === "dir") return "dir";
    if (entry.type === "symlink") {
      if (entry.directory || entry.link_target_type === "dir") return "dir";
      if (entry.link_target_type === "file") {
        const target = (entry.symlink ?? "").replace(/\/+$/, "");
        const base = target.split("/").pop();
        return kindForName(base || entry.name);
      }
      return "link";
    }
    return kindForName(entry.name);
  }

  onMount(() => {
    // 节点切换会整体卸载并重新挂载本组件：卸载时标记 disposed 并递增请求序号，
    // 使旧的初始化与在途请求不再写入状态、触发目录加载或改写地址栏。
    let disposed = false;
    void (async () => {
      const initialPath =
        new URLSearchParams(window.location.search).get("path") || "";
      const [nodeResult, settingsResult] = await Promise.allSettled([
        getNode(pathNodeID),
        getFileSettings(pathNodeID),
      ]);
      if (disposed) return;
      if (nodeResult.status === "fulfilled") node = nodeResult.value;
      if (settingsResult.status === "fulfilled")
        settings = settingsResult.value;
      await loadPath(initialPath);
    })();
    return () => {
      disposed = true;
      requestSeq += 1;
      statSeq += 1;
      if (highlightTimer) clearTimeout(highlightTimer);
    };
  });
</script>

<NodeShell
  nodeId={pathNodeID}
  active="files"
  {nodeName}
  statusLabel={nodeStatusLabel}
  {online}
  {address}
  trail={[{ label: "文件" }]}
>
  <div class="page-heading">
    <div>
      <p class="eyebrow">NODE PANEL <span>/</span> FILES</p>
      <h1>文件</h1>
      <p class="subtitle">
        {isAgent ? "Agent 节点" : "本机节点"} · {node?.hostname || "—"} · {isAgent
          ? "通过 Agent 文件通道浏览、新建、重命名、上传、删除文件并修改权限"
          : "控制中心直接读写主机文件系统，支持修改权限"}
      </p>
    </div>
    <div class="heading-actions">
      <button
        class="refresh-button primary"
        type="button"
        disabled={!list || list.read_only || loading}
        onclick={() => (createOpen = true)}>＋ 新建</button
      >
      <button
        class="refresh-button"
        type="button"
        disabled={!list || list.read_only || loading}
        onclick={() => (uploadOpen = true)}>↑ 上传文件</button
      ><button
        class="refresh-button"
        type="button"
        onclick={() => void loadPath(currentPath, false)}
        disabled={loading}
      >
        <span aria-hidden="true">⟳</span> 刷新
      </button>
    </div>
  </div>

  <!-- 文件服务状态条：挂载点与容量来自目录所在文件系统。 -->
  <section class="service-bar card">
    <span class="service-mark" aria-hidden="true">
      <svg
        viewBox="0 0 24 24"
        fill="none"
        stroke="currentColor"
        stroke-width="1.7"
        stroke-linecap="round"
        stroke-linejoin="round"
      >
        <path
          d="M3 7.6A2 2 0 0 1 5 5.6h3.9l2.1 2.5H19a2 2 0 0 1 2 2v7.4a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2z"
        />
      </svg>
    </span>
    <div class="service-text">
      <b>{errorMessage ? "文件服务不可用" : "文件服务正常"}</b>
      <small>
        {#if errorMessage}
          {errorMessage}
        {:else if settings && !settings.enabled}
          文件功能已在节点设置中停用
        {:else}
          {isAgent
            ? "Agent 节点 · 文件通道已连接"
            : "本机节点 · 控制中心直接读写文件系统"}{list?.mount.path
            ? ` · 挂载点 ${list.mount.path}${list.mount.fs_type ? ` (${list.mount.fs_type})` : ""}`
            : ""}
        {/if}
      </small>
    </div>
    {#if list?.mount}
      <div class="usage">
        <span class="usage-label">挂载点 {list.mount.path || "—"}</span>
        <span class="usage-track" aria-hidden="true">
          <i style={`width:${usage.toFixed(1)}%`}></i>
        </span>
        <b
          >{formatBytes(list.mount.used_bytes)} / {formatBytes(
            list.mount.total_bytes,
          )}</b
        >
        <span class="usage-free"
          >可用 {formatBytes(list.mount.available_bytes)}</span
        >
      </div>
    {/if}
  </section>

  <!-- 路径栏：历史导航、可点击的面包屑、手输绝对路径。 -->
  <section class="path-bar card">
    <div class="path-controls">
      <button
        type="button"
        class="icon-button"
        onclick={goBack}
        disabled={!canGoBack}
        title="后退"
        aria-label="后退">‹</button
      >
      <button
        type="button"
        class="icon-button"
        onclick={goForward}
        disabled={!canGoForward}
        title="前进"
        aria-label="前进">›</button
      >
      <button
        type="button"
        class="icon-button"
        onclick={goUp}
        disabled={!canGoUp}
        title="上级目录"
        aria-label="上级目录">↑</button
      >
      <button
        type="button"
        class="icon-button"
        onclick={() => void loadPath(currentPath, false)}
        disabled={loading}
        title="刷新"
        aria-label="刷新">⟳</button
      >
    </div>
    {#if pathEditing}
      <form
        class="path-input"
        onsubmit={(event) => {
          event.preventDefault();
          submitPath();
        }}
      >
        <input
          bind:value={pathDraft}
          aria-label="输入绝对路径"
          spellcheck="false"
          onkeydown={(event) => {
            if (event.key === "Escape") {
              pathEditing = false;
              pathDraft = currentPath;
            }
          }}
        />
        <button type="submit">跳转</button>
      </form>
    {:else}
      <nav class="breadcrumb-path" aria-label="当前路径">
        {#each breadcrumbs as crumb, index (crumb.path)}
          {#if index > 0}<span class="crumb-sep">›</span>{/if}
          <button
            type="button"
            class="crumb"
            class:current={index === breadcrumbs.length - 1}
            onclick={() => void loadPath(crumb.path)}>{crumb.label}</button
          >
        {/each}
        <button
          type="button"
          class="edit-path"
          title="输入绝对路径"
          aria-label="输入绝对路径"
          onclick={() => {
            pathDraft = currentPath;
            pathEditing = true;
          }}
        >
          <svg
            viewBox="0 0 24 24"
            fill="none"
            stroke="currentColor"
            stroke-width="1.4"
            stroke-linecap="round"
            stroke-linejoin="round"
          >
            <path d="M4 20l1-5L16 4l3 3L8 18z" /><path d="M14.5 5.5l3 3" />
          </svg>
        </button>
      </nav>
    {/if}
    <span class="readonly-badge" class:hidden={!list?.read_only}>只读</span>
  </section>

  <!-- 工具栏：目录内搜索与显示选项。 -->
  <section class="toolbar card">
    <label class="search-box">
      <svg
        viewBox="0 0 24 24"
        fill="none"
        stroke="currentColor"
        stroke-width="1.5"
        stroke-linecap="round"
      >
        <circle cx="11" cy="11" r="6" /><path d="m16 16 4 4" />
      </svg>
      <input
        bind:value={query}
        placeholder="搜索当前目录中的名称"
        aria-label="搜索当前目录中的名称"
      />
    </label>
    <label class="check">
      <input
        type="checkbox"
        bind:checked={showHidden}
        onchange={() => void loadPath(currentPath, false)}
      />
      显示隐藏文件
    </label>
    <span class="toolbar-note"
      >{isAgent
        ? "支持目录浏览、属性、新建、重命名、上传、删除、权限与下载 · 编辑暂不可用"
        : "支持新建、重命名、上传、永久删除、权限、下载与文本编辑"}</span
    >
  </section>

  {#if errorMessage}
    <div class="error" role="alert">{errorMessage}</div>
  {/if}

  {#if referenceWarning}
    <section class="reference-warning" role="status" aria-live="polite">
      <div>
        <b>已重命名为「{referenceWarning.entry.name}」，旧路径引用未自动更新</b>
        <p>请手动检查以下网站和证书配置，避免代理、日志或证书路径失效。</p>
        {#if referenceWarning.affected_websites.length}
          <p>
            网站：{#each referenceWarning.affected_websites as reference, index}{index
                ? "；"
                : ""}<a
                href={`/nodes/${encodeURIComponent(pathNodeID)}/websites/${encodeURIComponent(reference.id)}/edit`}
                >{reference.name}</a
              >（{referenceField(reference.field)}{reference.path
                ? `：${reference.path}`
                : ""}）{/each}
          </p>
        {/if}
        {#if referenceWarning.affected_certificates.length}
          <p>
            证书：{#each referenceWarning.affected_certificates as reference, index}{index
                ? "；"
                : ""}<a
                href={`/nodes/${encodeURIComponent(pathNodeID)}/ssl/${encodeURIComponent(reference.id)}`}
                >{reference.name}</a
              >（{referenceField(reference.field)}{reference.path
                ? `：${reference.path}`
                : ""}）{/each}
          </p>
        {/if}
      </div>
      <button
        type="button"
        aria-label="关闭引用提示"
        onclick={() => (referenceWarning = null)}>×</button
      >
    </section>
  {/if}

  {#if selectedEntries.length}
    <section class="selection-bar" aria-live="polite">
      <span>已选择 <b>{selectedEntries.length}</b> 项</span>
        <small>目录将递归处理；单次最多 64 项</small>
        <div>
          <button type="button" disabled={list?.read_only || selectedEntries.some((entry) => entry.read_only)} onclick={() => requestTransfer(selectedEntries.map((entry) => entry.path), "copy")}>复制到…</button>
          <button type="button" disabled={list?.read_only || selectedEntries.some((entry) => entry.read_only) || (isAgent && !online)} onclick={() => requestTransfer(selectedEntries.map((entry) => entry.path), "move")}>移动到…</button>
        <button
          type="button"
          class="selection-delete"
          onclick={() =>
            requestDelete(selectedEntries.map((entry) => entry.path))}
          >删除所选</button
        >
        <button
          type="button"
          onclick={() => {
            selectedPaths = [];
            selectionError = "";
          }}>取消选择</button
        >
      </div>
    </section>
  {/if}
  {#if selectionError}<div class="selection-error" role="alert">
      {selectionError}
    </div>{/if}
  {#if deleteNotice}
    <section class="delete-notice" role="status">
      <span>{deleteNotice}</span>
      <button
        type="button"
        aria-label="关闭删除结果"
        onclick={() => (deleteNotice = "")}>×</button
      >
    </section>
  {/if}

  <section class="entry-card card">
    <header class="entry-head">
      <div>
        <b>共 {list?.entries.length ?? 0} 项</b>
        <small>
          {list?.dir_count ?? 0} 个目录 · {list?.file_count ?? 0} 个文件 · 文件合计
          {formatBytes(list?.file_size)}
          {#if list && list.hidden_count > 0}· 已隐藏 {list.hidden_count} 项{/if}
        </small>
      </div>
      <span class="head-hint">目录大小按需统计</span>
    </header>

    <div class="table-wrap">
      <table>
        <thead>
          <tr>
            <th class="col-select">
              <input
                bind:this={selectAllInput}
                type="checkbox"
                aria-label="选择当前显示的全部可删除条目"
                checked={allVisibleSelected}
                disabled={!selectableEntries.length || loading}
                onchange={(event) =>
                  toggleVisibleSelection(event.currentTarget.checked)}
              />
            </th>
            <th class="col-name">
              <button
                type="button"
                class="sort-head"
                onclick={() => toggleSort("name")}
              >
                文件名 {sortKey === "name" ? (sortAsc ? "↑" : "↓") : ""}
              </button>
            </th>
            <th class="col-size">
              <button
                type="button"
                class="sort-head"
                onclick={() => toggleSort("size")}
              >
                大小 {sortKey === "size" ? (sortAsc ? "↑" : "↓") : ""}
              </button>
            </th>
            <th class="col-mode">权限</th>
            <th class="col-owner">所有者</th>
            <th class="col-time">
              <button
                type="button"
                class="sort-head"
                onclick={() => toggleSort("time")}
              >
                修改时间 {sortKey === "time" ? (sortAsc ? "↑" : "↓") : ""}
              </button>
            </th>
            <th class="col-actions">操作</th>
          </tr>
        </thead>
        <tbody>
          {#if loading && !list}
            <tr><td colspan="7" class="state">正在读取目录…</td></tr>
          {:else if entries.length === 0}
            <tr
              ><td colspan="7" class="state"
                >{query ? "没有匹配的条目" : "目录为空"}</td
              ></tr
            >
          {:else}
            {#each entries as entry (entry.path)}
              {@const kind = fileKind(entry)}
              <tr
                class:highlighted={highlightedPath === entry.path}
                class:selected={selectedPaths.includes(entry.path)}
              >
                <td class="col-select">
                  <input
                    type="checkbox"
                    aria-label={`选择 ${entry.name}`}
                    checked={selectedPaths.includes(entry.path)}
                    disabled={list?.read_only ||
                      entry.read_only ||
                      renamingPath === entry.path ||
                      (!selectedPaths.includes(entry.path) &&
                        selectedPaths.length >= 64)}
                    title={list?.read_only || entry.read_only
                      ? "该路径为只读"
                      : "选择后可批量永久删除"}
                    onchange={(event) =>
                      toggleSelection(entry, event.currentTarget.checked)}
                  />
                </td>
                <td class="col-name">
                  <span class={`entry-icon kind-${kind}`} aria-hidden="true">
                    {#if kind === "dir"}
                      <svg
                        viewBox="0 0 24 24"
                        fill="none"
                        stroke="currentColor"
                        stroke-width="1.5"
                        stroke-linejoin="round"
                      >
                        <path
                          d="M3 7.6A2 2 0 0 1 5 5.6h3.9l2.1 2.5H19a2 2 0 0 1 2 2v7.4a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2z"
                        />
                      </svg>
                    {:else if kind === "link"}
                      <svg
                        viewBox="0 0 24 24"
                        fill="none"
                        stroke="currentColor"
                        stroke-width="1.5"
                        stroke-linecap="round"
                      >
                        <path
                          d="M10 14a4 4 0 0 1 0-6l2-2a4 4 0 0 1 6 6l-1 1"
                        /><path
                          d="M14 10a4 4 0 0 1 0 6l-2 2a4 4 0 0 1-6-6l1-1"
                        />
                      </svg>
                    {:else}
                      <svg
                        viewBox="0 0 24 24"
                        fill="none"
                        stroke="currentColor"
                        stroke-width="1.5"
                        stroke-linejoin="round"
                      >
                        <path d="M6.5 3.5h7l4 4v13h-11z" /><path
                          d="M13.5 3.5v4h4"
                        />
                      </svg>
                    {/if}
                    {#if entry.type === "symlink" && kind !== "link"}
                      <span class="link-badge">
                        <svg
                          viewBox="0 0 24 24"
                          fill="none"
                          stroke="currentColor"
                          stroke-width="2.4"
                          stroke-linecap="round"
                        >
                          <path
                            d="M10 14a4 4 0 0 1 0-6l2-2a4 4 0 0 1 6 6l-1 1"
                          /><path
                            d="M14 10a4 4 0 0 1 0 6l-2 2a4 4 0 0 1-6-6l1-1"
                          />
                        </svg>
                      </span>
                    {/if}
                  </span>
                  {#if renamingPath === entry.path}
                    <span class="rename-editor">
                      <input
                        bind:this={renameInput}
                        bind:value={renameDraft}
                        class:invalid={renameError}
                        aria-label={`重命名 ${entry.name}`}
                        disabled={renameSaving}
                        spellcheck="false"
                        onkeydown={(event) => {
                          if (event.key === "Enter") {
                            event.preventDefault();
                            void submitRename(entry);
                          } else if (event.key === "Escape") {
                            event.preventDefault();
                            cancelRename();
                          }
                        }}
                      />
                      <button
                        type="button"
                        class="confirm"
                        aria-label="确认重命名"
                        disabled={renameSaving}
                        onclick={() => void submitRename(entry)}>✓</button
                      >
                      <button
                        type="button"
                        aria-label="取消重命名"
                        disabled={renameSaving}
                        onclick={cancelRename}>×</button
                      >
                    </span>
                    {#if renameError}<small class="rename-error" role="alert"
                        >✗ {renameError}</small
                      >{/if}
                  {:else}
                    {#if entry.type === "dir" || entry.directory}
                      <button
                        type="button"
                        class="entry-name dir"
                        onclick={() => openEntry(entry)}>{entry.name}</button
                      >
                    {:else if entry.type === "file" && !isAgent}
                      <button
                        type="button"
                        class="entry-name file-name"
                        onclick={() => {
                          editingPath = entry.path;
                        }}>{entry.name}</button
                      >
                    {:else}
                      <span class="entry-name">{entry.name}</span>
                    {/if}
                    {#if entry.hidden}<span class="chip">隐藏</span>{/if}
                    {#if entry.symlink}<span class="chip"
                        >链接 → {entry.symlink}</span
                      >{/if}
                  {/if}
                </td>
                <td class="col-size mono"
                  >{entry.type === "dir" ? "—" : formatBytes(entry.size)}</td
                >
                <td class="col-mode mono">{entry.mode || "—"}</td>
                <td class="col-owner">{entry.owner}:{entry.group}</td>
                <td class="col-time">{formatModified(entry.modified_at)}</td>
                <td class="col-actions">
                  {#if entry.type === "dir" || entry.directory}
                    <button
                      type="button"
                      class="row-button"
                      onclick={() => openEntry(entry)}>打开</button
                    >
                    <button
                      type="button"
                      class="row-button"
                      disabled={isAgent && !online}
                      title={isAgent && !online
                        ? "Agent 节点离线，暂不可下载"
                        : "打包压缩后下载到本地"}
                      onclick={() => {
                        archivePath = entry.path;
                      }}>下载</button
                    >
                  {:else if isDownloadable(entry)}
                    <button
                      type="button"
                      class="row-button"
                      disabled={isAgent && !online}
                      title={isAgent && !online
                        ? "Agent 节点离线，暂不可下载"
                        : "将文件下载到本地"}
                      onclick={() => {
                        downloadPath = entry.path;
                      }}>下载</button
                    >
                    {#if entry.type === "file" && !isAgent}
                      <button
                        type="button"
                        class="row-button"
                        disabled={entry.read_only}
                        title={entry.read_only ? "该路径为只读" : "编辑文件"}
                        onclick={() => {
                          editingPath = entry.path;
                        }}>编辑</button
                      >
                    {/if}
                  {/if}
                  {#if renamingPath !== entry.path}
                    {#if entry.type === "file" || entry.type === "dir"}
                      <button type="button" class="row-button" disabled={isAgent && !online} title="复制到其他目录" onclick={() => requestTransfer([entry.path], "copy")}>复制到…</button>
                      <button type="button" class="row-button" disabled={entry.read_only || (isAgent && !online)} title="移动到其他目录" onclick={() => requestTransfer([entry.path], "move")}>移动到…</button>
                    {/if}
                    <button
                      type="button"
                      class="row-button"
                      disabled={list?.read_only ||
                        entry.read_only ||
                        renameSaving}
                      title={list?.read_only || entry.read_only
                        ? "该路径为只读"
                        : "同一父目录内重命名"}
                      onclick={() => startRename(entry)}>重命名</button
                    >
                    {#if entry.type === "file" || entry.type === "dir"}
                      <button
                        type="button"
                        class="row-button"
                        disabled={list?.read_only ||
                          entry.read_only ||
                          (isAgent && !online)}
                        title={list?.read_only || entry.read_only
                          ? "该路径为只读"
                          : isAgent && !online
                            ? "Agent 节点离线，权限暂不可用"
                            : "修改所有者、所属组与权限"}
                        onclick={() => {
                          permissionsEntry = entry;
                        }}>权限…</button
                      >
                    {/if}
                    <button
                      type="button"
                      class="row-button"
                      disabled={isAgent && !online}
                      title={isAgent
                        ? online
                          ? "通过文件通道读取属性"
                          : "Agent 节点离线，属性暂不可用"
                        : "查看属性"}
                      onclick={() => void showStat(entry)}>属性</button
                    >
                    <button
                      type="button"
                      class="row-button danger"
                      disabled={list?.read_only || entry.read_only}
                      title={list?.read_only || entry.read_only
                        ? "该路径为只读"
                        : "永久删除，不可恢复"}
                      onclick={() => requestDelete([entry.path])}>删除</button
                    >
                  {/if}
                </td>
              </tr>
            {/each}
          {/if}
        </tbody>
      </table>
    </div>

    <footer class="entry-foot">
      <span
        >已加载 {list?.entries.length ?? 0} / {list?.entries.length ?? 0} 项</span
      >
      <span>删除最多 64 项，目录递归删除且不可恢复；软链接只删除自身。</span>
    </footer>
  </section>
</NodeShell>

{#if statEntry || statLoading || statError}
  <div
    class="modal-backdrop"
    role="presentation"
    onclick={(event) => {
      if (event.target === event.currentTarget) closeStat();
    }}
  >
    <div class="modal" role="dialog" aria-modal="true" aria-label="文件属性">
      <header>
        <h2>属性</h2>
        <button
          type="button"
          class="close-button"
          onclick={closeStat}
          aria-label="关闭">×</button
        >
      </header>
      {#if statLoading}
        <p class="modal-state">正在读取属性…</p>
      {:else if statError}
        <p class="modal-state error-text">{statError}</p>
      {:else if statEntry}
        <dl>
          <div>
            <dt>名称</dt>
            <dd>{statEntry.name}</dd>
          </div>
          <div>
            <dt>路径</dt>
            <dd class="mono break">{statEntry.path}</dd>
          </div>
          <div>
            <dt>类型</dt>
            <dd>
              {statEntry.type === "dir"
                ? "目录"
                : statEntry.type === "file"
                  ? "文件"
                  : statEntry.type === "symlink"
                    ? "符号链接"
                    : "其他"}
            </dd>
          </div>
          <div>
            <dt>大小</dt>
            <dd>
              {statEntry.type === "dir"
                ? `${formatBytes(statEntry.total_size)}（${statEntry.dir_count} 个目录 · ${statEntry.file_count} 个文件${statEntry.truncated ? "，统计未完成" : ""}）`
                : formatBytes(statEntry.size)}
            </dd>
          </div>
          <div>
            <dt>权限</dt>
            <dd class="mono">{statEntry.mode || "—"}</dd>
          </div>
          <div>
            <dt>所有者</dt>
            <dd>{statEntry.owner}:{statEntry.group}</dd>
          </div>
          <div>
            <dt>修改时间</dt>
            <dd>{formatModified(statEntry.modified_at)}</dd>
          </div>
          {#if statEntry.symlink}
            <div>
              <dt>链接目标</dt>
              <dd class="mono break">{statEntry.symlink}</dd>
            </div>
          {/if}
        </dl>
      {/if}
    </div>
  </div>
{/if}

{#if downloadPath}
  <FileDownloadModal
    nodeId={pathNodeID}
    {nodeName}
    path={downloadPath}
    onclose={() => (downloadPath = "")}
  />
{/if}

{#if archivePath}
  <FileArchiveDownloadModal
    nodeId={pathNodeID}
    {nodeName}
    path={archivePath}
    onclose={() => (archivePath = "")}
  />
{/if}

{#if editingPath}
  <FileEditorModal
    nodeId={pathNodeID}
    path={editingPath}
    onclose={() => {
      editingPath = "";
    }}
    onsaved={() => void loadPath(currentPath, false)}
  />
{/if}

{#if uploadOpen}
  <FileUploadModal
    nodeId={pathNodeID}
    path={currentPath}
    onclose={() => (uploadOpen = false)}
    onuploaded={() => void loadPath(currentPath, false)}
    onopen={(path) => {
      uploadOpen = false;
      void loadPath(path);
    }}
  />
{/if}

{#if createOpen}
  <FileCreateModal
    nodeId={pathNodeID}
    path={currentPath}
    canEdit={!isAgent}
    onclose={() => (createOpen = false)}
    oncreated={(mutation) => void handleCreated(mutation)}
    onopen={(path) => void loadPath(path)}
    onedit={(path) => (editingPath = path)}
  />
{/if}

{#if deletePaths.length}
  <FileDeleteModal
    nodeId={pathNodeID}
    paths={deletePaths}
    onclose={() => (deletePaths = [])}
    onchanged={(result) => void handleDeleteChanged(result)}
  />
{/if}

{#if permissionsEntry}
  <FilePermissionsModal
    nodeId={pathNodeID}
    entry={permissionsEntry}
    onclose={() => (permissionsEntry = null)}
    onsaved={(result) => void handlePermissionsSaved(result)}
  />
{/if}

{#if transferRequest}
  <FileTransferModal
    nodeId={pathNodeID}
    paths={transferRequest.paths}
    action={transferRequest.action}
    initialDestination={currentPath}
    onclose={() => (transferRequest = null)}
    onchanged={() => {
      selectedPaths = [];
      void loadPath(currentPath, false);
    }}
  />
{/if}

<style>
  .heading-actions {
    display: flex;
    gap: 10px;
  }
  .page-heading {
    margin-bottom: 22px;
  }

  .refresh-button {
    height: 38px;
    padding: 0 18px;
    border: 1px solid #d2ded8;
    border-radius: 8px;
    background: #fff;
    color: #526662;
    font-size: 11px;
    cursor: pointer;
  }

  .refresh-button:disabled {
    opacity: 0.6;
    cursor: wait;
  }

  .refresh-button.primary {
    border-color: #173e37;
    background: #173e37;
    color: #f4fffc;
  }

  .refresh-button.primary:hover:enabled {
    background: #24574d;
  }

  .service-bar {
    display: flex;
    align-items: center;
    gap: 14px;
    padding: 14px 20px;
    margin-bottom: 14px;
  }

  .service-mark {
    flex: none;
    width: 24px;
    height: 24px;
    border-radius: 7px;
    display: grid;
    place-items: center;
    background: #e7f7f0;
    color: #27b98f;
  }

  .service-mark svg {
    width: 16px;
    height: 16px;
  }

  .service-text {
    min-width: 0;
  }

  .service-text b {
    display: block;
    font-size: 13px;
  }

  .service-text small {
    display: block;
    margin-top: 3px;
    color: var(--muted);
    font-size: 10px;
  }

  .usage {
    margin-left: auto;
    display: flex;
    align-items: center;
    gap: 10px;
    font-size: 10px;
    color: var(--muted);
    white-space: nowrap;
  }

  .usage b {
    color: #1c302e;
    font-size: 10px;
  }

  .usage-track {
    width: 150px;
    height: 9px;
    border-radius: 4.5px;
    background: #edf2ef;
    overflow: hidden;
  }

  .usage-track i {
    display: block;
    height: 100%;
    border-radius: 4.5px;
    background: #27b98f;
  }

  .usage-free {
    color: var(--muted);
  }

  .path-bar {
    display: flex;
    align-items: center;
    gap: 12px;
    padding: 12px 16px;
    margin-bottom: 14px;
  }

  .path-controls {
    display: flex;
    gap: 6px;
  }

  .icon-button {
    width: 32px;
    height: 32px;
    border: 1px solid #e1ebe7;
    border-radius: 8px;
    background: #fff;
    color: #4c8878;
    font-size: 16px;
    line-height: 1;
    cursor: pointer;
  }

  .icon-button:disabled {
    color: #c3cfca;
    background: #f5f8f6;
    cursor: default;
  }

  .breadcrumb-path {
    flex: 1;
    min-width: 0;
    display: flex;
    align-items: center;
    gap: 5px;
    padding: 6px 12px;
    border: 1px solid #d2ded8;
    border-radius: 8px;
    background: #fafcfa;
    overflow: hidden;
  }

  .crumb {
    border: 0;
    background: none;
    padding: 2px 3px;
    color: #4c8878;
    font-size: 12px;
    cursor: pointer;
    white-space: nowrap;
  }

  .crumb.current {
    color: #1c302e;
    font-weight: 600;
  }

  .crumb-sep {
    color: var(--muted);
    font-size: 12px;
  }

  .edit-path {
    margin-left: auto;
    flex: none;
    width: 24px;
    height: 24px;
    border: 0;
    background: none;
    color: #8fa39c;
    cursor: pointer;
  }

  .edit-path svg {
    width: 17px;
    height: 17px;
  }

  .path-input {
    flex: 1;
    display: flex;
    gap: 8px;
  }

  .path-input input {
    flex: 1;
    height: 34px;
    padding: 0 12px;
    border: 1px solid #d2ded8;
    border-radius: 8px;
    background: #fafcfa;
    font: inherit;
    font-size: 12px;
  }

  .path-input button {
    height: 34px;
    padding: 0 14px;
    border: 0;
    border-radius: 8px;
    background: #173e37;
    color: #f4fffc;
    font-size: 11px;
    cursor: pointer;
  }

  .readonly-badge {
    flex: none;
    padding: 4px 9px;
    border-radius: 999px;
    background: #fff3e5;
    color: #b77b34;
    font-size: 10px;
    font-weight: 600;
  }

  .readonly-badge.hidden {
    display: none;
  }

  .toolbar {
    display: flex;
    align-items: center;
    gap: 16px;
    padding: 11px 16px;
    margin-bottom: 14px;
  }

  .search-box {
    flex: 0 1 340px;
    display: flex;
    align-items: center;
    gap: 8px;
    height: 34px;
    padding: 0 12px;
    border-radius: 8px;
    background: #f5f8f6;
    color: #9aa9a5;
  }

  .search-box svg {
    width: 16px;
    height: 16px;
    flex: none;
  }

  .search-box input {
    width: 100%;
    border: 0;
    background: none;
    font: inherit;
    font-size: 11px;
    color: inherit;
    outline: none;
  }

  .check {
    display: flex;
    align-items: center;
    gap: 7px;
    font-size: 10px;
    color: #526662;
    cursor: pointer;
  }

  .check input {
    accent-color: #173e37;
  }

  .toolbar-note {
    margin-left: auto;
    color: var(--muted);
    font-size: 10px;
  }

  .entry-card {
    overflow: hidden;
  }

  .reference-warning {
    display: flex;
    align-items: flex-start;
    justify-content: space-between;
    gap: 16px;
    margin-bottom: 14px;
    padding: 14px 18px;
    border: 1px solid #ead9b7;
    border-radius: 10px;
    background: #fff9ed;
    color: #755522;
    font-size: 11px;
  }

  .reference-warning p {
    margin: 6px 0 0;
    line-height: 1.65;
    overflow-wrap: anywhere;
  }

  .reference-warning a {
    color: #80601f;
    font-weight: 600;
  }

  .reference-warning > button {
    flex: none;
    padding: 0 4px;
    border: 0;
    background: none;
    color: #9a7c48;
    cursor: pointer;
    font-size: 18px;
  }

  .selection-bar,
  .delete-notice {
    display: flex;
    align-items: center;
    gap: 14px;
    margin-bottom: 14px;
    padding: 11px 16px;
    border: 1px solid #cfebdd;
    border-radius: 10px;
    background: #eaf7f1;
    color: #385e52;
    font-size: 11px;
  }

  .selection-bar small {
    color: #5c8578;
    font-size: 10px;
  }

  .selection-bar > div {
    display: flex;
    gap: 8px;
    margin-left: auto;
  }

  .selection-bar button,
  .delete-notice button {
    padding: 6px 12px;
    border: 1px solid #c8ded4;
    border-radius: 7px;
    background: #fff;
    color: #526662;
    font-size: 10px;
    cursor: pointer;
  }

  .selection-bar button.selection-delete {
    border-color: #eadada;
    color: #b4544a;
  }

  .selection-error {
    margin: -4px 0 14px;
    color: #b4544a;
    font-size: 11px;
  }

  .delete-notice {
    justify-content: space-between;
    border-color: #dceee6;
    background: #f1f8f5;
  }

  .delete-notice button {
    padding: 0 4px;
    border: 0;
    background: none;
    font-size: 18px;
  }

  .entry-head {
    display: flex;
    align-items: baseline;
    justify-content: space-between;
    gap: 16px;
    padding: 20px 24px 14px;
  }

  .entry-head b {
    font-size: 15px;
  }

  .entry-head small {
    margin-left: 12px;
    color: var(--muted);
    font-size: 11px;
  }

  .head-hint {
    color: var(--muted);
    font-size: 10px;
  }

  .table-wrap {
    overflow-x: auto;
  }

  table {
    width: 100%;
    border-collapse: collapse;
  }

  th,
  td {
    padding: 12px 10px;
    border-top: 1px solid #ecf1ef;
    text-align: left;
    font-size: 11.5px;
    white-space: nowrap;
  }

  th {
    padding-top: 8px;
    padding-bottom: 8px;
    color: var(--muted);
    font-size: 11px;
    font-weight: 400;
  }

  th:first-child,
  td:first-child {
    padding-left: 18px;
  }

  th:last-child,
  td:last-child {
    padding-right: 24px;
  }

  .sort-head {
    border: 0;
    background: none;
    padding: 0;
    color: inherit;
    font: inherit;
    cursor: pointer;
  }

  .sort-head:hover {
    color: #228365;
  }

  .col-name {
    width: 37%;
    min-width: 260px;
  }

  .col-select {
    width: 34px;
    min-width: 34px;
    padding-right: 0;
    text-align: center;
  }

  .col-select input {
    width: 15px;
    height: 15px;
    margin: 0;
    accent-color: #173e37;
    cursor: pointer;
    vertical-align: middle;
  }

  .col-select input:disabled {
    cursor: not-allowed;
  }

  .col-size {
    width: 10%;
  }

  .col-mode {
    width: 8%;
  }

  .col-owner {
    width: 12%;
  }

  .col-time {
    width: 16%;
  }

  .col-actions {
    width: 14%;
    text-align: right;
  }

  td.col-actions {
    display: table-cell;
  }

  .entry-icon {
    position: relative;
    display: inline-flex;
    vertical-align: -4px;
    margin-right: 8px;
    width: 20px;
    height: 20px;
    color: #8b9a95;
  }

  .entry-icon svg {
    width: 20px;
    height: 20px;
  }

  /* 软链接在类型图标右下角叠加链接角标，一眼区分目录/文件链接与悬挂链接。 */
  .entry-icon .link-badge {
    position: absolute;
    right: -6px;
    bottom: -3px;
    display: inline-flex;
    width: 11px;
    height: 11px;
    align-items: center;
    justify-content: center;
    color: #228365;
    background: #fff;
    border-radius: 3px;
  }

  .entry-icon .link-badge svg {
    width: 10px;
    height: 10px;
  }

  .entry-icon.kind-dir {
    color: #e0a52c;
  }

  .entry-icon.kind-image {
    color: #8b7bc7;
  }

  .entry-icon.kind-archive {
    color: #c08f4e;
  }

  .entry-icon.kind-config {
    color: #5a63c9;
  }

  .entry-icon.kind-script,
  .entry-icon.kind-log {
    color: #4a8da3;
  }

  .entry-name {
    border: 0;
    background: none;
    padding: 0;
    color: #1c302e;
    font-size: 12.5px;
  }

  .entry-name.file-name {
    cursor: pointer;
    text-align: left;
  }

  .entry-name.file-name:hover {
    color: #228365;
  }

  .entry-name.dir {
    border: 0;
    background: none;
    padding: 0;
    color: #1c302e;
    font-weight: 700;
    font-size: 12.5px;
    cursor: pointer;
  }

  .entry-name.dir:hover {
    color: #228365;
  }

  .rename-editor {
    display: inline-flex;
    align-items: center;
    gap: 5px;
    vertical-align: middle;
  }

  .rename-editor input {
    width: min(300px, 24vw);
    height: 30px;
    padding: 4px 8px;
    border: 1.3px solid #27b98f;
    border-radius: 6px;
    background: #fff;
    color: #1c302e;
    font:
      11.5px ui-monospace,
      SFMono-Regular,
      Consolas,
      monospace;
    outline: none;
  }

  .rename-editor input.invalid {
    border-color: #b4544a;
    color: #b4544a;
  }

  .rename-editor button {
    width: 30px;
    height: 30px;
    padding: 0;
    border: 1px solid #e1ebe7;
    border-radius: 7px;
    background: #f5f8f6;
    color: #526662;
    cursor: pointer;
  }

  .rename-editor button.confirm {
    border-color: #cfebdd;
    background: #eaf7f1;
    color: #228365;
    font-weight: 700;
  }

  .rename-error {
    display: block;
    margin-top: 6px;
    color: #b4544a;
    font-size: 10px;
    white-space: normal;
  }

  tr.highlighted td {
    animation: entry-highlight 2s ease-out;
  }

  @keyframes entry-highlight {
    0%,
    35% {
      background: #dff6eb;
    }
    100% {
      background: transparent;
    }
  }

  .chip {
    margin-left: 8px;
    padding: 2px 8px;
    border-radius: 999px;
    background: #f0f2f1;
    color: #879691;
    font-size: 9.5px;
    font-weight: 600;
  }

  .mono {
    font-family: ui-monospace, SFMono-Regular, Consolas, monospace;
  }

  .col-mode,
  td.col-owner,
  td.col-time {
    color: #4c6a62;
  }

  .row-button {
    display: inline-block;
    margin-left: 6px;
    padding: 5px 12px;
    border: 1px solid #d2ded8;
    border-radius: 8px;
    background: #fff;
    color: #526662;
    font-size: 10px;
    text-decoration: none;
    cursor: pointer;
  }

  .row-button:hover {
    border-color: #27b98f;
    color: #228365;
  }

  .row-button.danger {
    border-color: #eadada;
    color: #b45f58;
  }

  .row-button.danger:hover:enabled {
    border-color: #d8aaa4;
    background: #fdf3f2;
    color: #a94f47;
  }

  .row-button:disabled {
    opacity: 0.5;
    cursor: not-allowed;
  }

  tr.selected td {
    background: #eff8f3;
  }

  tr.selected td:first-child {
    box-shadow: inset 3px 0 #54d6b0;
  }

  .state {
    padding: 34px 24px;
    color: var(--muted);
    text-align: center;
    font-size: 12px;
  }

  .entry-foot {
    display: flex;
    justify-content: space-between;
    gap: 16px;
    padding: 13px 24px;
    border-top: 1px solid #ecf1ef;
    color: var(--muted);
    font-size: 10px;
  }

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

  :global(html[data-theme="dark"]) .refresh-button,
  :global(html[data-theme="dark"]) .icon-button,
  :global(html[data-theme="dark"]) .row-button,
  :global(html[data-theme="dark"]) .modal {
    background: #1a2522;
    border-color: #2c3a36;
    color: #b9c9c3;
  }

  :global(html[data-theme="dark"]) .icon-button:disabled {
    background: #202d29;
    color: #5c6f68;
  }

  :global(html[data-theme="dark"]) .breadcrumb-path,
  :global(html[data-theme="dark"]) .search-box,
  :global(html[data-theme="dark"]) .path-input input,
  :global(html[data-theme="dark"]) .close-button {
    background: #202d29;
    border-color: #364640;
    color: #d1ded9;
  }

  :global(html[data-theme="dark"]) .usage b,
  :global(html[data-theme="dark"]) .entry-name,
  :global(html[data-theme="dark"]) .entry-name.dir,
  :global(html[data-theme="dark"]) .modal h2,
  :global(html[data-theme="dark"]) .modal dd {
    color: #e1ece8;
  }

  :global(html[data-theme="dark"]) th,
  :global(html[data-theme="dark"]) td {
    border-color: #26332f;
  }

  :global(html[data-theme="dark"]) .usage-track {
    background: #26332f;
  }

  :global(html[data-theme="dark"]) .chip {
    background: #26332f;
    color: #93a9a2;
  }

  :global(html[data-theme="dark"]) .crumb.current {
    color: #e1ece8;
  }

  :global(html[data-theme="dark"]) .entry-foot,
  :global(html[data-theme="dark"]) .modal dl div {
    border-color: #26332f;
  }

  :global(html[data-theme="dark"]) .refresh-button.primary {
    border-color: #28684f;
    background: #28684f;
    color: #f4fffc;
  }

  :global(html[data-theme="dark"]) .rename-editor input,
  :global(html[data-theme="dark"]) .rename-editor button {
    border-color: #36534a;
    background: #203a33;
    color: #d3e5dc;
  }

  :global(html[data-theme="dark"]) .reference-warning {
    border-color: #5d4d2d;
    background: #342f22;
    color: #e1c88f;
  }

  :global(html[data-theme="dark"]) .selection-bar,
  :global(html[data-theme="dark"]) .delete-notice {
    border-color: #365e47;
    background: #203e31;
    color: #b5d8c1;
  }

  :global(html[data-theme="dark"]) .selection-bar button {
    border-color: #3e5e51;
    background: #203a33;
    color: #d3e5dc;
  }

  :global(html[data-theme="dark"]) .delete-notice button {
    background: none;
  }

  :global(html[data-theme="dark"]) tr.selected td {
    background: #203e31;
  }

  :global(html[data-theme="dark"]) tr.highlighted td {
    animation-name: entry-highlight-dark;
  }

  @keyframes entry-highlight-dark {
    0%,
    35% {
      background: #214b3c;
    }
    100% {
      background: transparent;
    }
  }

  @media (max-width: 980px) {
    .usage,
    .toolbar-note {
      display: none;
    }

    .entry-head {
      flex-wrap: wrap;
    }
  }
</style>

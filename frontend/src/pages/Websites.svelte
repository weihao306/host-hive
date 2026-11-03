<script lang="ts">
  import { onMount } from "svelte";
  import { ApiError } from "../lib/api/client";
  import {
    getNode,
    getNginxInstall,
    installNginx,
    startNginx,
    operateNginx,
  } from "../lib/api/nodes";
  import type { NginxServiceOperation } from "../lib/api/nodes";
  import { listTasks } from "../lib/api/tasks";
  import { formatCount, formatTime } from "../lib/utils/format";
  import {
    listWebsites,
    createWebsite,
    updateWebsite,
    deleteWebsite,
  } from "../lib/api/websites";
  import type { Node } from "../lib/types/node";
  import type { Task } from "../lib/types/task";
  import type { Website, WebsiteRewrite } from "../lib/types/website";
  import NodeShell from "../lib/components/layout/NodeShell.svelte";

  let { nodeId }: { nodeId: string } = $props();

  // 与旧前端一致：路径中的节点 ID 需要解码。
  const pathNodeID = $derived(decodeURIComponent(nodeId || "local"));

  const INSTALL_POLL_INTERVAL = 4_000;
  const INSTALL_POLL_RETRY = 5_000;
  const SERVICE_POLL_INTERVAL = 3_500;
  const SERVICE_POLL_RETRY = 5_000;

  type NginxServiceOp = "start" | NginxServiceOperation;

  // Nginx 服务操作的确认文案与成功提示；taskType 对应 Agent 固定任务类型。
  const serviceOpMeta: Record<
    NginxServiceOp,
    { taskType: string; label: string; confirm: string; success: string }
  > = {
    start: {
      taskType: "nginx.start",
      label: "启动",
      confirm: "确认立即启动 Nginx 并设置为开机自启？",
      success: "Nginx 已启动并设置为开机自启。",
    },
    stop: {
      taskType: "nginx.stop",
      label: "停止",
      confirm:
        "确认停止 Nginx 服务？网站将暂时无法访问；开机自启设置保持不变。",
      success: "Nginx 已停止。",
    },
    restart: {
      taskType: "nginx.restart",
      label: "重启",
      confirm: "确认重启 Nginx 服务？",
      success: "Nginx 已重启。",
    },
    reload: {
      taskType: "nginx.reload",
      label: "重载",
      confirm: "确认重载 Nginx 配置？",
      success: "Nginx 配置已重载。",
    },
    uninstall: {
      taskType: "nginx.uninstall",
      label: "卸载",
      confirm:
        "确认通过包管理器卸载 Nginx？卸载后网站管理不可用，已有网站配置文件可能保留在系统中。",
      success: "Nginx 已卸载。",
    },
  };

  // 按任务类型反查服务操作，用于 Agent 任务轮询。
  const serviceTaskMeta: Record<string, { label: string; success: string }> =
    Object.fromEntries(
      Object.values(serviceOpMeta).map((meta) => [
        meta.taskType,
        { label: meta.label, success: meta.success },
      ]),
    );
  // 远程节点的网站配置通过 Agent 任务下发，pending 状态下定期刷新列表。
  const WEBSITE_SYNC_INTERVAL = 3_500;
  // 连通性由后台探测（本机节点）或 Agent 上报（远程节点）刷新，
  // 页面按采样周期静默拉取最新结果。
  const WEBSITE_REACH_INTERVAL = 30_000;

  type Filter = "all" | "enabled" | "disabled" | "error";

  const filterOptions: Array<{ key: Filter; label: string }> = [
    { key: "all", label: "全部" },
    { key: "enabled", label: "已启用" },
    { key: "disabled", label: "已停用" },
    { key: "error", label: "异常" },
  ];

  let node = $state<Node | null>(null);
  let websites = $state<Website[]>([]);
  let errorMessage = $state("");
  let search = $state("");
  let activeFilter = $state<Filter>("all");
  let loadingWebsites = $state(false);

  // 安装/服务操作任务状态。
  let remoteInstallActive = $state(false);
  let remoteServiceActive = $state(false);
  let installerMessage = $state("");
  let installerMessageError = $state(false);
  let installerTaskFailed = $state(false);
  let installerLog = $state("");
  let installBusy = $state(false);
  let installTimer: ReturnType<typeof setTimeout> | null = null;
  let serviceTimer: ReturnType<typeof setTimeout> | null = null;
  let websiteSyncTimer: ReturnType<typeof setTimeout> | null = null;
  let reachTimer: ReturnType<typeof setInterval> | null = null;

  // 添加网站弹窗表单。
  let modalOpen = $state(false);
  let formDomain = $state("");
  let formTargetType = $state("url");
  let formTarget = $state("");
  let formProxyHost = $state("$host");
  let formRewrites = $state<WebsiteRewrite[]>([{ from: "", to: "" }]);
  let formNote = $state("");
  let formLogEnabled = $state(false);
  let formLogPath = $state("");
  // 用户手动编辑过日志路径后不再跟随域名自动更新默认值。
  let formLogPathCustomized = $state(false);
  let formError = $state("");
  let formSubmitting = $state(false);
  let actingWebsiteId = $state("");

  const nginx = $derived(node?.nginx);
  const nodeName = $derived(node ? node.name || "未命名节点" : "正在读取节点…");
  const nodeStatusLabel = $derived(
    node ? (node.status === "online" ? "在线" : "离线") : "连接中",
  );
  const online = $derived(node === null || node.status === "online");
  const nodeAddress = $derived(node?.hostname || "—");
  const nodeLabel = $derived(
    node ? `${nodeName} · ${node.hostname || node.id}` : "正在读取节点…",
  );
  const remoteAgent = $derived(
    node !== null && node.connection_type === "agent" && node.id !== "local",
  );
  const packageMethodAvailable = $derived(
    Array.isArray(nginx?.install_methods) &&
      (nginx?.install_methods ?? []).includes("package_manager"),
  );
  const websiteSupported = $derived(
    Boolean(nginx?.installed) && (node?.id === "local" || remoteAgent),
  );

  // 站点访问日志的默认位置：节点上报的 nginx 日志目录 + 域名.log。
  const defaultLogPath = $derived.by(() => {
    const dir = node?.nginx?.log_dir?.replace(/\/+$/, "");
    const domain = formDomain.trim().toLowerCase();
    return dir && domain ? `${dir}/${domain}.log` : "";
  });

  // 勾选记录日志后自动填入默认日志文件；手动编辑后保留用户输入。
  $effect(() => {
    if (formLogEnabled && !formLogPathCustomized) formLogPath = defaultLogPath;
  });

  // 节点尚未上报日志目录时，用占位符说明留空的默认行为。
  const logPathPlaceholder = $derived(
    defaultLogPath || "留空默认使用 Nginx 日志目录下的「域名.log」",
  );

  const nginxState = $derived(
    node === null
      ? "正在检测 Nginx"
      : nginx?.installed
        ? "Nginx 已安装"
        : "未检测到 Nginx",
  );
  const nginxDetail = $derived(
    node === null
      ? "读取当前节点的 Nginx 安装状态。"
      : nginx?.installed
        ? `${nginx.version ? `版本 ${nginx.version} · ` : ""}${
            nginx.running ? "服务运行中" : "服务未运行"
          } · ${nginx.enabled ? "已设置开机自启" : "未设置开机自启"}`
        : "系统 PATH 与常见路径均未检测到 nginx 可执行文件。",
  );
  const nginxBadge = $derived(
    node === null
      ? "检测中"
      : !nginx?.installed
        ? "未安装"
        : nginx.running
          ? "运行中"
          : "未运行",
  );
  const nginxBadgeInstalled = $derived(
    Boolean(nginx?.installed) && Boolean(nginx?.running),
  );
  const nginxBadgeMissing = $derived(
    node !== null && (!nginx?.installed || !nginx?.running),
  );

  const startDisabled = $derived(
    remoteServiceActive ||
      !nginx?.installed ||
      Boolean(nginx?.running && nginx?.enabled),
  );

  // 停止、重启和重载需要服务正在运行；卸载只要求已安装且支持包管理器。
  const stopDisabled = $derived(
    remoteServiceActive || !nginx?.installed || !nginx?.running,
  );
  const restartDisabled = $derived(
    remoteServiceActive || !nginx?.installed || !nginx?.running,
  );
  const reloadDisabled = $derived(
    remoteServiceActive || !nginx?.installed || !nginx?.running,
  );
  const uninstallDisabled = $derived(
    remoteServiceActive || !nginx?.installed || !packageMethodAvailable,
  );

  const installDisabled = $derived(
    !packageMethodAvailable ||
      (!remoteAgent && node?.id !== "local") ||
      remoteInstallActive ||
      Boolean(nginx?.installed) ||
      installBusy,
  );
  const installLabel = $derived(
    remoteInstallActive ? "安装任务进行中…" : "包管理器安装（dnf/yum）",
  );
  const packageDetail = $derived(
    packageMethodAvailable
      ? remoteAgent
        ? "在远程 Agent 节点通过 dnf/yum 安装；Agent 以 root 运行，不会启动服务。"
        : "通过 dnf 或 yum 快速安装，支持 RedHat 系发行版。"
      : "当前系统暂不支持包管理器安装（目前仅支持 RedHat 系）。",
  );

  const tasksURL = $derived(
    `/nodes/${encodeURIComponent(node?.id || pathNodeID)}/tasks`,
  );

  const counts = $derived.by(() => ({
    all: websites.length,
    enabled: websites.filter((item) => item.enabled).length,
    disabled: websites.filter((item) => !item.enabled).length,
    error: websites.filter((item) => item.state === "error").length,
  }));

  const visibleWebsites = $derived.by(() => {
    const query = search.trim().toLowerCase();
    return websites.filter((item) => {
      const matchesFilter =
        activeFilter === "all" ||
        (activeFilter === "enabled" && item.enabled) ||
        (activeFilter === "disabled" && !item.enabled) ||
        (activeFilter === "error" && item.state === "error");
      return (
        matchesFilter &&
        (!query ||
          `${item.domain} ${targetOf(item)}`.toLowerCase().includes(query))
      );
    });
  });

  // 代理目标连通性展示。探测只建立传输层连接（TCP 或 UNIX Socket），
  // 结果表示 ip:port 是否可连接，不代表上游服务本身正常。
  type ReachStatus = "ok" | "unreachable" | "unknown";

  const reachLabels: Record<ReachStatus, string> = {
    ok: "可用",
    unreachable: "不可用",
    unknown: "未检测",
  };

  // 列表展示实际生效的转发地址：使用自定义配置的站点取自配置文件中的 proxy_pass，
  // 与连通性探测的目标保持一致；基础配置表单里的 target 此时不再写入 Nginx。
  function targetOf(website: Website): string {
    return website.effective_target || website.target;
  }

  function targetTypeOf(website: Website): string {
    return website.effective_target_type || website.target_type;
  }

  function reachStatus(website: Website): ReachStatus {
    const status = website.reachability?.status;
    return status === "ok" || status === "unreachable" ? status : "unknown";
  }

  // 探测时间缺失或无法解析时返回空字符串，页面只显示目标类型与探测结论。
  function reachCheckedAt(website: Website): string {
    const raw = website.reachability?.checked_at;
    if (!raw) return "";
    const date = new Date(raw);
    return Number.isNaN(date.getTime()) ? "" : formatTime(date);
  }

  function reachDetail(website: Website): string {
    const parts = [
      targetTypeOf(website) === "unix" ? "UNIX Socket" : "HTTP",
      "上游服务",
    ];
    if (reachStatus(website) === "ok") {
      const latency = website.reachability?.latency_ms;
      if (typeof latency === "number" && Number.isFinite(latency)) {
        parts.push(`${latency} ms`);
      }
    }
    const checked = reachCheckedAt(website);
    if (checked) parts.push(`${checked} 检测`);
    return parts.join(" · ");
  }

  function reachTitle(website: Website): string {
    const reason = website.reachability?.error?.trim() ?? "";
    const checked = reachCheckedAt(website);
    switch (reachStatus(website)) {
      case "ok":
        return `代理目标可建立传输层连接${checked ? `（${checked} 检测）` : ""}；探测不发送应用层请求，不代表上游服务本身正常。`;
      case "unreachable":
        return `代理目标连接失败${reason ? `：${reason}` : ""}`;
      default:
        return reason
          ? `暂时无法探测代理目标：${reason}`
          : "尚未探测代理目标；本机节点由控制中心每 30 秒探测，Agent 节点由 Agent 探测后上报。";
    }
  }

  $effect(() => {
    document.title = node
      ? `网站 · ${node.name || "未命名节点"} · Host Hive`
      : "网站 · Host Hive";
  });

  function setInstallerMessage(message: string, isError = false) {
    installerMessage = message;
    installerMessageError = isError;
  }

  function renderRemoteTask(task: Task) {
    const labels: Record<string, string> = {
      queued: "等待 Agent 执行",
      running: "Agent 正在安装 Nginx",
      succeeded: "安装完成；Host Hive 未启动服务",
      failed: task.log
        ? "安装失败，详见下方安装日志。"
        : "安装失败，暂无安装日志。",
      expired: "任务已超时",
    };
    setInstallerMessage(
      labels[task.status] || task.status,
      task.status === "failed",
    );
    installerTaskFailed = task.status === "failed" && !task.log;
    installerLog = task.log || "";
    remoteInstallActive = task.status === "queued" || task.status === "running";
    if (remoteInstallActive) scheduleInstallPoll(INSTALL_POLL_INTERVAL);
  }

  function scheduleInstallPoll(delay: number) {
    clearInstallTimer();
    installTimer = setTimeout(() => void pollRemoteInstall(), delay);
  }

  function clearInstallTimer() {
    if (installTimer !== null) {
      clearTimeout(installTimer);
      installTimer = null;
    }
  }

  async function pollRemoteInstall() {
    try {
      const task = await getNginxInstall(pathNodeID);
      renderRemoteTask(task);
      if (!remoteInstallActive) await loadNode();
    } catch (error) {
      if (error instanceof ApiError && error.status === 404) {
        remoteInstallActive = false;
        return;
      }
      setInstallerMessage(
        error instanceof Error ? error.message : "无法读取任务状态",
        true,
      );
      scheduleInstallPoll(INSTALL_POLL_RETRY);
    }
  }

  async function install() {
    if (!node) return;
    if (
      !window.confirm(
        remoteAgent
          ? "确认以 root 权限在此 Agent 节点安装 Nginx？不会启用或启动服务。"
          : "确认在控制中心本机安装 Nginx？需要 root 或免密 sudo；不会启用或启动服务。",
      )
    ) {
      return;
    }
    installBusy = true;
    setInstallerMessage(remoteAgent ? "正在创建任务…" : "正在安装…");
    try {
      const result = await installNginx(pathNodeID);
      if (remoteAgent || result.task) {
        setInstallerMessage("任务已创建，等待 Agent 执行。");
        remoteInstallActive = true;
        scheduleInstallPoll(INSTALL_POLL_INTERVAL);
        return;
      }
      setInstallerMessage(result.message || "Nginx 安装命令已完成。");
      await loadNode();
    } catch (error) {
      setInstallerMessage(
        error instanceof Error ? error.message : "Nginx 安装失败。",
        true,
      );
    } finally {
      installBusy = false;
    }
  }

  function scheduleServicePoll(delay: number) {
    clearServiceTimer();
    serviceTimer = setTimeout(() => void pollRemoteService(), delay);
  }

  function clearServiceTimer() {
    if (serviceTimer !== null) {
      clearTimeout(serviceTimer);
      serviceTimer = null;
    }
  }

  async function operateService(op: NginxServiceOp) {
    if (!node) return;
    const meta = serviceOpMeta[op];
    if (!window.confirm(meta.confirm)) return;
    remoteServiceActive = true;
    try {
      const result =
        op === "start"
          ? await startNginx(pathNodeID)
          : await operateNginx(pathNodeID, op);
      if (result.task) {
        setInstallerMessage(`Agent ${meta.label}任务已创建，正在等待执行…`);
        scheduleServicePoll(1500);
      } else {
        setInstallerMessage(result.message || meta.success);
        await loadNode();
        remoteServiceActive = false;
      }
    } catch (error) {
      setInstallerMessage(
        error instanceof Error ? error.message : `${meta.label} Nginx 失败。`,
        true,
      );
      remoteServiceActive = false;
    }
  }

  async function pollRemoteService() {
    try {
      const result = await listTasks(pathNodeID, { page: 1, pageSize: 50 });
      const task = result.tasks?.find((item) => serviceTaskMeta[item.type]);
      if (!task) throw new Error("未找到服务操作任务。");
      const meta = serviceTaskMeta[task.type];
      if (task.status === "queued" || task.status === "running") {
        setInstallerMessage(
          task.status === "queued"
            ? `${meta.label}任务等待 Agent 执行…`
            : `Agent 正在${meta.label} Nginx…`,
        );
        scheduleServicePoll(SERVICE_POLL_INTERVAL);
        return;
      }
      remoteServiceActive = false;
      if (task.status === "succeeded") {
        setInstallerMessage(meta.success);
        await loadNode();
      } else {
        setInstallerMessage(
          `${meta.label}失败：${task.error || "请查看任务日志。"}`,
          true,
        );
      }
    } catch (error) {
      setInstallerMessage(
        error instanceof Error ? error.message : "无法读取 Agent 任务状态。",
        true,
      );
      scheduleServicePoll(SERVICE_POLL_RETRY);
    }
  }

  function clearWebsiteSyncTimer() {
    if (websiteSyncTimer !== null) {
      clearTimeout(websiteSyncTimer);
      websiteSyncTimer = null;
    }
  }

  function scheduleWebsiteSync(delay = WEBSITE_SYNC_INTERVAL) {
    clearWebsiteSyncTimer();
    websiteSyncTimer = setTimeout(() => void loadWebsites(), delay);
  }

  // silent 为 true 时不切换加载状态，供后台定时刷新连通性结果使用。
  async function loadWebsites(silent = false) {
    if (!silent) loadingWebsites = true;
    try {
      const list = await listWebsites(pathNodeID);
      websites = Array.isArray(list) ? list : [];
      if (remoteAgent && websites.some((item) => item.state === "pending")) {
        scheduleWebsiteSync();
      } else {
        clearWebsiteSyncTimer();
      }
    } finally {
      if (!silent) loadingWebsites = false;
    }
  }

  async function loadNode() {
    errorMessage = "";
    try {
      const data = await getNode(pathNodeID);
      if (!data || !data.id) throw new Error("节点接口返回了无效的数据。");
      node = data;
      if (remoteAgent && !data.nginx?.installed && !remoteInstallActive) {
        try {
          const task = await getNginxInstall(pathNodeID);
          renderRemoteTask(task);
        } catch (error) {
          if (error instanceof ApiError && error.status === 404) {
            remoteInstallActive = false;
            setInstallerMessage("");
          }
        }
      }
      if (
        Boolean(data.nginx?.installed) &&
        (data.id === "local" || data.connection_type === "agent")
      ) {
        await loadWebsites();
      }
    } catch (error) {
      errorMessage =
        error instanceof ApiError
          ? error.status === 404
            ? "没有找到该节点。"
            : error.status === 0
              ? "无法连接控制中心。请确认服务正在运行后重试。"
              : "节点接口暂时不可用。"
          : error instanceof Error
            ? error.message
            : "节点接口暂时不可用。";
    }
  }

  function openModal() {
    formDomain = "";
    formTargetType = "url";
    formTarget = "";
    formProxyHost = "$host";
    formRewrites = [{ from: "", to: "" }];
    formNote = "";
    formLogEnabled = false;
    formLogPath = "";
    formLogPathCustomized = false;
    formError = "";
    modalOpen = true;
  }

  function closeModal() {
    modalOpen = false;
  }

  function addRewrite() {
    formRewrites = [...formRewrites, { from: "", to: "" }];
  }

  function removeRewrite(index: number) {
    if (formRewrites.length <= 1) return;
    formRewrites = formRewrites.filter((_, item) => item !== index);
  }

  async function submitWebsite(event: SubmitEvent) {
    event.preventDefault();
    formError = "";
    formSubmitting = true;
    try {
      await createWebsite(pathNodeID, {
        domain: formDomain,
        target_type: formTargetType,
        target: formTarget,
        proxy_host: formProxyHost,
        rewrites: formRewrites
          .map((item) => ({ from: item.from.trim(), to: item.to.trim() }))
          .filter((item) => item.from || item.to),
        note: formNote,
        log_enabled: formLogEnabled,
        // 路径留空表示由节点在应用配置时解析「nginx 日志目录/域名.log」。
        log_path: formLogEnabled ? formLogPath.trim() : "",
      });
      closeModal();
      await loadWebsites();
    } catch (error) {
      formError = error instanceof Error ? error.message : "创建网站失败。";
    } finally {
      formSubmitting = false;
    }
  }

  async function toggleWebsite(website: Website) {
    actingWebsiteId = website.id;
    try {
      await updateWebsite(pathNodeID, website.id, {
        domain: website.domain,
        target_type: website.target_type,
        target: website.target,
        proxy_host: website.proxy_host,
        rewrites: website.rewrites,
        note: website.note,
        log_enabled: website.log_enabled,
        log_path: website.log_path,
        enabled: !website.enabled,
      });
      await loadWebsites();
    } catch (error) {
      window.alert(error instanceof Error ? error.message : "网站操作失败。");
    } finally {
      actingWebsiteId = "";
    }
  }

  async function removeWebsite(website: Website) {
    if (!window.confirm(`确认删除 ${website.domain}？`)) return;
    actingWebsiteId = website.id;
    try {
      await deleteWebsite(pathNodeID, website.id);
      await loadWebsites();
    } catch (error) {
      window.alert(error instanceof Error ? error.message : "网站操作失败。");
    } finally {
      actingWebsiteId = "";
    }
  }

  onMount(() => {
    void loadNode();
    // 连通性结果在后台刷新，页面按采样周期静默拉取；节点不支持网站时不发起请求。
    reachTimer = setInterval(() => {
      if (!websiteSupported) return;
      void loadWebsites(true).catch(() => {});
    }, WEBSITE_REACH_INTERVAL);
    // 组件销毁时停止安装、服务操作、网站同步与连通性轮询，避免离开页面后继续请求。
    return () => {
      clearInstallTimer();
      clearServiceTimer();
      clearWebsiteSyncTimer();
      if (reachTimer !== null) {
        clearInterval(reachTimer);
        reachTimer = null;
      }
    };
  });
</script>

<NodeShell
  nodeId={node?.id || pathNodeID}
  active="websites"
  {nodeName}
  statusLabel={nodeStatusLabel}
  {online}
  address={nodeAddress}
>
  <div class="page-heading">
    <div>
      <p class="eyebrow">NODE PANEL <span>/</span> WEBSITES</p>
      <h1>网站</h1>
      <p class="subtitle">{nodeLabel}</p>
    </div>
    <div class="add-website-wrap">
      <button
        type="button"
        class="primary-action"
        disabled={!nginx?.installed}
        onclick={openModal}>＋ 添加网站</button
      >
      <span class="add-website-hint" hidden={Boolean(nginx?.installed)}
        >安装 Nginx 后可用</span
      >
    </div>
  </div>

  <div class="error" role="alert" hidden={errorMessage === ""}>
    {errorMessage}
  </div>

  <section class="website-status">
    <div class="status-lead">
      <span
        class="status-icon"
        class:missing={!nginx?.installed}
        aria-hidden="true"
      >
        <svg
          viewBox="0 0 24 24"
          fill="none"
          stroke="currentColor"
          stroke-width="1.6"
          stroke-linecap="round"
        >
          {#if nginx?.installed}
            <path d="M7 12h10M12 7v10"></path>
          {:else}
            <path d="M12 6v7m0 4v.2"></path>
          {/if}
        </svg>
      </span>
      <div>
        <h2>{nginxState}</h2>
        <p>{nginxDetail}</p>
      </div>
    </div>
    <div class="nginx-controls" aria-label="Nginx 服务操作">
      <span
        class="status-badge"
        class:installed={nginxBadgeInstalled}
        class:missing={nginxBadgeMissing}>{nginxBadge}</span
      >
      <button
        type="button"
        class="nginx-action"
        disabled={startDisabled}
        onclick={() => void operateService("start")}>启动</button
      >
      <button
        type="button"
        class="nginx-action"
        disabled={stopDisabled}
        onclick={() => void operateService("stop")}>停止</button
      >
      <button
        type="button"
        class="nginx-action"
        disabled={restartDisabled}
        onclick={() => void operateService("restart")}>重启</button
      >
      <button
        type="button"
        class="nginx-action"
        disabled={reloadDisabled}
        onclick={() => void operateService("reload")}>重载</button
      >
      <button
        type="button"
        class="nginx-action danger"
        disabled={uninstallDisabled}
        title={nginx?.installed && !packageMethodAvailable
          ? "当前系统不支持包管理器卸载"
          : undefined}
        onclick={() => void operateService("uninstall")}>卸载</button
      >
    </div>
  </section>

  <!-- 已安装 Nginx 时，服务操作结果展示在状态栏下方；未安装时由安装区块展示。 -->
  <p
    class="installer-message service-message"
    class:error-message={installerMessageError}
    role="status"
    hidden={installerMessage === "" || !nginx?.installed}
  >
    {installerMessage}
  </p>

  {#if node !== null && !nginx?.installed}
    <section class="nginx-installer">
      <div class="installer-heading">
        <h2>网站列表</h2>
        <p>当前节点尚未安装 Nginx，安装后可创建和管理反向代理网站</p>
      </div>
      <div class="installer-empty">
        <span class="installer-illustration" aria-hidden="true">
          <svg viewBox="0 0 120 120" fill="none">
            <circle cx="60" cy="60" r="52" fill="#eaf4f0"></circle>
            <g
              stroke="#398e77"
              stroke-width="2.4"
              stroke-linecap="round"
              stroke-linejoin="round"
            >
              <rect x="30" y="36" width="60" height="19" rx="5"></rect>
              <rect x="30" y="65" width="60" height="19" rx="5"></rect>
              <path d="M39 45.5h8m24 0h6M39 74.5h8m24 0h6"></path>
            </g>
            <path
              d="m86 88 16 16m0-16-16 16"
              stroke="#d59444"
              stroke-width="3"
              stroke-linecap="round"
            ></path>
          </svg>
        </span>
        <h3>当前节点未安装 Nginx</h3>
        <p class="installer-desc">
          网站功能依赖 Nginx
          提供反向代理。可通过包管理器安装，安装过程在后台执行。
        </p>
        <div class="installer-actions">
          <button
            type="button"
            class="install-button"
            aria-label="安装 Nginx"
            disabled={installDisabled}
            onclick={() => void install()}>{installLabel}</button
          >
          <div class="install-alt">
            <button type="button" class="install-button alt" disabled
              >其他安装方式</button
            >
            <small>编译安装、Docker 安装即将支持</small>
          </div>
        </div>
        <p
          class="installer-message"
          class:error-message={installerMessageError}
          role="status"
          hidden={installerMessage === ""}
        >
          {installerMessage}
        </p>
        <a
          class="installer-task-log-link"
          href={tasksURL}
          hidden={!installerTaskFailed}>查看任务日志</a
        >
        {#if installerLog !== ""}
          <details class="installer-log-panel" open>
            <summary>安装日志</summary>
            <pre aria-live="polite">{installerLog}</pre>
          </details>
        {/if}
        <ul class="installer-notes">
          <li>{packageDetail}</li>
          <li>安装需要 root 或免密 sudo 权限，安装后不会自动启动服务</li>
          <li>安装进度和结果可在「任务日志」中查看</li>
        </ul>
      </div>
      <div class="installer-footer">
        <span>共 {counts.all} 个网站</span>
        <span>安装完成后将自动检测 Nginx 版本与配置目录。</span>
      </div>
    </section>
  {/if}

  {#if websiteSupported}
    <section class="website-dashboard">
      <div class="website-stats">
        <article>
          <span>全部网站</span><b class:empty={counts.all === 0}
            >{formatCount(counts.all)}</b
          >
        </article>
        <article>
          <span>已启用</span><b class:empty={counts.enabled === 0}
            >{formatCount(counts.enabled)}</b
          >
        </article>
        <article>
          <span>已停用</span><b class:empty={counts.disabled === 0}
            >{formatCount(counts.disabled)}</b
          >
        </article>
        <article>
          <span>配置异常</span><b class:empty={counts.error === 0}
            >{formatCount(counts.error)}</b
          >
        </article>
      </div>
      <div class="website-toolbar">
        <input
          type="search"
          placeholder="搜索域名或代理目标"
          aria-label="搜索域名或代理目标"
          bind:value={search}
        />
        <div class="website-filters">
          {#each filterOptions as option (option.key)}
            <button
              type="button"
              class:selected={activeFilter === option.key}
              onclick={() => (activeFilter = option.key)}
              >{option.label} <b>{formatCount(counts[option.key])}</b></button
            >
          {/each}
        </div>
      </div>
      <section class="website-list">
        <div class="list-heading">
          <div>
            <h2>网站列表</h2>
            <p>共 {websites.length} 个网站</p>
          </div>
          <button
            type="button"
            class="refresh-button"
            disabled={loadingWebsites}
            onclick={() => void loadWebsites()}>↻ 刷新</button
          >
        </div>
        <div class="website-table">
          {#each visibleWebsites as website (website.id)}
            <article class="website-row">
              <div class="website-main">
                <strong>{website.domain}</strong>
                <small>反向代理 · {website.id}</small>
                {#if website.state === "error" && website.error}
                  <small class="website-error">{website.error}</small>
                {/if}
              </div>
              <div class="website-target">
                <span class="target-head">
                  <strong>{targetOf(website)}</strong>
                  {#if website.custom_config}
                    <span
                      class="target-source"
                      title="该站点使用自定义配置文件，转发地址取自配置文件中的 proxy_pass"
                      >配置文件</span
                    >
                  {/if}
                  <span
                    class="reach-badge"
                    class:ok={reachStatus(website) === "ok"}
                    class:unreachable={reachStatus(website) === "unreachable"}
                    class:unknown={reachStatus(website) === "unknown"}
                    title={reachTitle(website)}
                    >{reachLabels[reachStatus(website)]}</span
                  >
                </span>
                <small>{reachDetail(website)}</small>
                {#if website.reachability?.error}
                  <small class="website-reach-error"
                    >{website.reachability.error}</small
                  >
                {/if}
              </div>
              <span
                class="website-badge"
                class:error={website.state === "error"}
                class:pending={website.state === "pending"}
                class:enabled={website.state !== "error" &&
                  website.state !== "pending" &&
                  website.enabled}
                class:disabled={website.state !== "error" &&
                  website.state !== "pending" &&
                  !website.enabled}
                >{website.state === "error"
                  ? "异常"
                  : website.state === "pending"
                    ? "生效中"
                    : website.enabled
                      ? "已启用"
                      : "已停用"}</span
              >
              <div class="website-actions">
                <a
                  class="edit-link"
                  href={`/nodes/${encodeURIComponent(node?.id || pathNodeID)}/websites/${encodeURIComponent(website.id)}/edit`}
                  >编辑</a
                >
                <button
                  type="button"
                  disabled={actingWebsiteId === website.id ||
                    website.state === "pending"}
                  onclick={() => void toggleWebsite(website)}
                  >{website.enabled ? "停用" : "启用"}</button
                >
                <button
                  type="button"
                  class="danger"
                  disabled={actingWebsiteId === website.id ||
                    website.state === "pending"}
                  onclick={() => void removeWebsite(website)}>删除</button
                >
              </div>
            </article>
          {/each}
        </div>
        <div class="empty-state" hidden={visibleWebsites.length !== 0}>
          还没有网站，点击右上角“添加网站”开始配置。
        </div>
      </section>
    </section>
  {/if}

  <footer class="page-footer">
    Host Hive <span>·</span> 节点控制台 <span>·</span> 网站
  </footer>
</NodeShell>

{#if modalOpen}
  <div class="modal-backdrop">
    <div
      class="website-modal"
      role="dialog"
      aria-modal="true"
      aria-labelledby="modal-title"
    >
      <header>
        <h2 id="modal-title">添加网站</h2>
        <button
          type="button"
          class="modal-close"
          aria-label="关闭"
          onclick={closeModal}>×</button
        >
      </header>
      <form onsubmit={submitWebsite}>
        <div class="form-body">
          <div class="form-row">
            <label for="domain">域名</label>
            <div>
              <input
                id="domain"
                name="domain"
                required
                maxlength="253"
                placeholder="example.com"
                bind:value={formDomain}
              />
              <small>每行一个域名，默认监听 HTTP 80</small>
            </div>
          </div>
          <div class="form-row">
            <label for="target-type">目标</label>
            <div class="target-fields">
              <select
                id="target-type"
                name="target_type"
                bind:value={formTargetType}
              >
                <option value="url">URL 地址</option>
                <option value="unix">UNIX Socket</option>
              </select>
              <input
                id="target"
                name="target"
                required
                placeholder="http://127.0.0.1:3000"
                bind:value={formTarget}
              />
            </div>
          </div>
          <div class="form-row">
            <label for="proxy-host">发送主机</label>
            <input
              id="proxy-host"
              name="proxy_host"
              bind:value={formProxyHost}
            />
          </div>
          <div class="form-row">
            <span class="form-label">URL Rewrite</span>
            <div class="rewrite-editor">
              {#each formRewrites as rewrite, index}
                <div class="rewrite-row">
                  <input placeholder="/aaa" bind:value={rewrite.from} />
                  <span>→</span>
                  <input placeholder="/bbb" bind:value={rewrite.to} />
                  <button
                    type="button"
                    class="remove-rewrite"
                    aria-label="删除 Rewrite"
                    disabled={formRewrites.length <= 1}
                    onclick={() => removeRewrite(index)}>−</button
                  >
                </div>
              {/each}
              <button type="button" class="add-rewrite" onclick={addRewrite}
                >＋ 添加规则</button
              >
            </div>
          </div>
          <div class="form-row">
            <label for="note">备注</label>
            <input
              id="note"
              name="note"
              maxlength="1000"
              placeholder="请输入备注"
              bind:value={formNote}
            />
          </div>
          <div class="form-row">
            <span class="form-label">记录日志</span>
            <div>
              <label class="log-toggle">
                <input type="checkbox" bind:checked={formLogEnabled} />
                <span>为该站点单独记录访问日志</span>
              </label>
              {#if formLogEnabled}
                <input
                  id="log-path"
                  name="log_path"
                  class="log-path"
                  placeholder={logPathPlaceholder}
                  value={formLogPath}
                  oninput={(event) => {
                    formLogPath = event.currentTarget.value;
                    formLogPathCustomized = true;
                  }}
                />
                <small>默认写入 nginx -V 日志目录下的「域名.log」，可自定义为其他绝对路径</small>
              {/if}
            </div>
          </div>
          <p class="form-hint">
            {#if remoteAgent}
              保存后下发配置任务到 Agent，先执行 <code>nginx -t</code>，通过后
              reload 应用配置。新网站默认启用，生效前状态显示为「生效中」。
            {:else}
              保存前会先执行 <code>nginx -t</code>，通过后 reload
              应用配置。新网站默认启用。
            {/if}
          </p>
          <p class="form-error" role="alert" hidden={formError === ""}>
            {formError}
          </p>
        </div>
        <footer>
          <button type="button" class="secondary-button" onclick={closeModal}
            >取消</button
          >
          <button type="submit" class="primary-action" disabled={formSubmitting}
            >确定</button
          >
        </footer>
      </form>
    </div>
  </div>
{/if}

<style>
  .page-heading {
    margin-bottom: 26px;
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 16px;
  }

  .eyebrow {
    margin: 0 0 9px;
    color: #7d9690;
    font-size: 9px;
    font-weight: 700;
    letter-spacing: 1.5px;
  }

  .eyebrow span {
    color: #b3c4c0;
  }

  .page-heading h1 {
    margin: 0;
    font-size: 26px;
    letter-spacing: -0.7px;
  }

  .subtitle {
    margin: 7px 0 0;
    color: #82928f;
    font-size: 12px;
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

  .website-status {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 24px;
    padding: 16px 22px;
    border: 1px solid var(--line);
    border-radius: 11px;
    background: var(--surface, #fff);
    box-shadow: 0 5px 14px rgba(24, 58, 54, 0.04);
  }

  .status-lead {
    display: flex;
    align-items: center;
    gap: 14px;
  }

  .status-icon {
    display: grid;
    place-items: center;
    width: 38px;
    height: 38px;
    flex: none;
    border-radius: 9px;
    background: #e7f7f0;
    color: #27b98f;
  }

  .status-icon svg {
    width: 20px;
    height: 20px;
  }

  .status-icon.missing {
    background: #fbf1e8;
    color: #d59444;
  }

  .website-status h2 {
    margin: 0;
    font-size: 16px;
  }

  .website-status p {
    margin: 4px 0 0;
    color: var(--muted);
    font-size: 12px;
  }

  .status-badge {
    display: inline-flex;
    align-items: center;
    gap: 6px;
    padding: 5px 10px;
    border: 1px solid var(--line);
    border-radius: 10px;
    color: var(--muted);
    font-size: 12px;
    white-space: nowrap;
  }

  .status-badge::before {
    content: "";
    width: 6px;
    height: 6px;
    border-radius: 50%;
    background: currentColor;
  }

  .status-badge.installed {
    color: #16794a;
    border-color: #a9d8bd;
    background: #e7f7f0;
  }

  .status-badge.missing {
    color: #b77b34;
    border-color: #ecd9be;
    background: #fbf1e8;
  }

  .nginx-controls {
    display: flex;
    align-items: center;
    justify-content: flex-end;
    gap: 7px;
    flex-wrap: wrap;
  }

  .nginx-action {
    padding: 7px 10px;
    border: 1px solid var(--line);
    border-radius: 7px;
    background: var(--surface, #fff);
    color: #228365;
    font: inherit;
    font-size: 11px;
    font-weight: 600;
    white-space: nowrap;
  }

  .nginx-action.danger {
    color: #b45f58;
  }

  .nginx-action:disabled {
    color: var(--muted);
    opacity: 0.68;
    cursor: not-allowed;
  }

  .nginx-installer {
    margin-top: 22px;
    border: 1px solid var(--line);
    border-radius: 14px;
    background: var(--surface, #fff);
    box-shadow: 0 5px 14px rgba(24, 58, 54, 0.04);
  }

  .installer-heading {
    padding: 20px 24px;
    border-bottom: 1px solid var(--line);
  }

  .installer-heading h2 {
    margin: 0;
    font-size: 17px;
  }

  .installer-heading p {
    margin: 5px 0 0;
    color: var(--muted);
    font-size: 12px;
  }

  .installer-empty {
    display: flex;
    flex-direction: column;
    align-items: center;
    padding: 48px 24px 34px;
    text-align: center;
  }

  .installer-illustration svg {
    width: 110px;
    height: 110px;
  }

  .installer-empty h3 {
    margin: 18px 0 0;
    font-size: 18px;
  }

  .installer-desc {
    max-width: 460px;
    margin: 10px 0 0;
    color: var(--muted);
    font-size: 13px;
    line-height: 1.7;
  }

  .installer-actions {
    display: flex;
    align-items: center;
    justify-content: center;
    gap: 18px;
    margin-top: 24px;
    flex-wrap: wrap;
  }

  .install-alt {
    display: flex;
    flex-direction: column;
    align-items: center;
    gap: 5px;
  }

  .install-alt small {
    color: var(--muted);
    font-size: 10px;
  }

  .install-button {
    align-self: flex-start;
    padding: 11px 18px;
    border: 0;
    border-radius: 10px;
    background: #173e37;
    color: #f4fffc;
    font: inherit;
    font-size: 13px;
    font-weight: 600;
    cursor: pointer;
  }

  .install-button:hover:not(:disabled) {
    background: #1d4d44;
  }

  .install-button:disabled {
    background: #e8eeeb;
    color: #82928f;
    cursor: not-allowed;
  }

  .install-button.alt {
    border: 1px solid var(--line);
    background: var(--page, #f5f8f6);
  }

  .installer-notes {
    display: grid;
    gap: 9px;
    margin: 30px 0 0;
    padding: 18px 24px;
    border: 1px solid var(--line);
    border-radius: 10px;
    background: var(--page, #f8faf9);
    list-style: none;
    text-align: left;
  }

  .installer-notes li {
    position: relative;
    padding-left: 16px;
    color: var(--muted);
    font-size: 11px;
    line-height: 1.6;
  }

  .installer-notes li::before {
    content: "";
    position: absolute;
    left: 0;
    top: 6px;
    width: 6px;
    height: 6px;
    border-radius: 50%;
    background: #27b98f;
  }

  .installer-footer {
    display: flex;
    justify-content: space-between;
    gap: 16px;
    padding: 14px 24px;
    border-top: 1px solid var(--line);
    color: var(--muted);
    font-size: 11px;
  }

  .add-website-wrap {
    display: flex;
    flex-direction: column;
    align-items: center;
    gap: 6px;
  }

  .add-website-hint {
    padding: 2px 8px;
    border-radius: 6px;
    background: #fbf1e8;
    color: #b77b34;
    font-size: 10px;
  }

  .installer-message {
    margin: 16px 0 0;
    padding: 11px 14px;
    border: 1px solid #c6ddd5;
    border-radius: 8px;
    background: #f1f8f5;
    color: #356b5a;
    font-size: 12px;
    line-height: 1.6;
  }

  .installer-message.error-message {
    border-color: #f0d2cc;
    background: #fff1ef;
    color: #a54c3c;
  }

  .service-message {
    margin: 12px 0 0;
  }

  .installer-log-panel {
    margin-top: 14px;
    width: min(560px, 100%);
    padding: 10px 14px;
    border: 1px solid #c6ddd5;
    border-radius: 8px;
    text-align: left;
  }

  .installer-task-log-link {
    display: inline-block;
    margin-top: 8px;
    font-size: 12px;
    font-weight: 600;
  }

  .installer-log-panel summary {
    cursor: pointer;
    font-size: 12px;
    font-weight: 600;
  }

  .installer-log-panel pre {
    max-height: 360px;
    overflow: auto;
    white-space: pre-wrap;
    overflow-wrap: anywhere;
    font:
      11px/1.5 ui-monospace,
      SFMono-Regular,
      monospace;
  }

  .installer-empty .installer-message {
    width: min(460px, 100%);
    text-align: left;
  }

  .primary-action {
    padding: 10px 16px;
    border: 0;
    border-radius: 8px;
    background: #173e37;
    color: #f4fffc;
    font: inherit;
    font-size: 13px;
    font-weight: 600;
    cursor: pointer;
  }

  .primary-action:hover {
    background: #1d4d44;
  }

  .primary-action:disabled {
    background: #c3cec9;
    cursor: not-allowed;
  }

  .website-dashboard {
    padding-top: 24px;
  }

  .website-stats {
    display: grid;
    grid-template-columns: repeat(4, 1fr);
    gap: 14px;
  }

  .website-stats article {
    padding: 18px 20px;
    border: 1px solid var(--line);
    border-radius: 12px;
    background: var(--surface, #fff);
    box-shadow: 0 5px 14px rgba(24, 58, 54, 0.04);
  }

  .website-stats span {
    display: block;
    color: var(--muted);
    font-size: 12px;
  }

  .website-stats b {
    display: block;
    margin-top: 8px;
    font-size: 24px;
  }

  .website-stats b.empty {
    color: var(--muted);
    font-size: 20px;
  }

  .website-toolbar {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 20px;
    margin-top: 22px;
    padding: 14px 18px;
    border: 1px solid var(--line);
    border-radius: 11px;
    background: var(--surface, #fff);
  }

  .website-toolbar input {
    width: 330px;
    padding: 10px 12px;
    border: 0;
    border-radius: 7px;
    background: var(--page, #f5f8f6);
    color: inherit;
    font: inherit;
    font-size: 12px;
  }

  .website-filters {
    display: flex;
    gap: 8px;
  }

  .website-filters button,
  .refresh-button,
  .website-actions button,
  .secondary-button {
    padding: 8px 11px;
    border: 0;
    border-radius: 7px;
    background: transparent;
    color: var(--muted);
    font: inherit;
    font-size: 12px;
    cursor: pointer;
  }

  .website-filters button.selected {
    background: #eaf7f1;
    color: #228365;
    font-weight: 600;
  }

  .website-list {
    margin-top: 18px;
    padding: 20px;
    border: 1px solid var(--line);
    border-radius: 13px;
    background: var(--surface, #fff);
  }

  .list-heading {
    display: flex;
    justify-content: space-between;
    align-items: center;
  }

  .list-heading h2 {
    margin: 0;
    font-size: 17px;
  }

  .list-heading p {
    margin: 5px 0 0;
    color: var(--muted);
    font-size: 12px;
  }

  .website-table {
    margin-top: 18px;
  }

  .website-row {
    display: grid;
    grid-template-columns: 1.2fr 1.1fr 100px 190px;
    align-items: center;
    gap: 18px;
    padding: 18px 12px;
    border-top: 1px solid var(--line);
  }

  .website-row strong,
  .website-row small {
    display: block;
  }

  .website-row strong {
    font-size: 13px;
  }

  .website-row small {
    margin-top: 6px;
    color: var(--muted);
    font-size: 11px;
  }

  .website-main strong {
    font-weight: 700;
  }

  .website-target .target-head {
    display: flex;
    align-items: center;
    gap: 8px;
  }

  .website-target .target-head strong {
    min-width: 0;
    overflow-wrap: anywhere;
  }

  .reach-badge {
    flex: none;
    padding: 3px 8px;
    border-radius: 9px;
    font-size: 10px;
    font-weight: 600;
  }

  .target-source {
    flex: none;
    padding: 3px 8px;
    border-radius: 9px;
    background: #eaf4f8;
    color: #47879a;
    font-size: 10px;
    font-weight: 600;
  }

  .reach-badge.ok {
    background: #e7f7f0;
    color: #228365;
  }

  .reach-badge.unreachable {
    background: #fdecea;
    color: #b4544a;
  }

  .reach-badge.unknown {
    background: #f0f2f1;
    color: #879691;
  }

  .website-badge {
    justify-self: start;
    padding: 5px 9px;
    border-radius: 10px;
    font-size: 11px;
  }

  .website-badge.enabled {
    background: #e7f7f0;
    color: #228365;
  }

  .website-badge.disabled {
    background: #f0f2f1;
    color: #879691;
  }

  .website-badge.error {
    background: #fff3e5;
    color: #b77b34;
  }

  .website-badge.pending {
    background: #e8f1fb;
    color: #3d6d9e;
  }

  /* 选择器需要高于 .website-row small，否则错误文本显示为次要灰色。 */
  .website-row small.website-error,
  .website-row small.website-reach-error {
    color: #a54c3c;
    overflow-wrap: anywhere;
  }

  .website-actions {
    display: flex;
    align-items: center;
    gap: 4px;
  }

  .website-actions .edit-link {
    padding: 8px 11px;
    border-radius: 7px;
    color: #228365;
    font-size: 12px;
    font-weight: 600;
    text-decoration: none;
    white-space: nowrap;
  }

  .website-actions button {
    color: #228365;
    font-weight: 600;
  }

  .website-actions .danger {
    color: #b45f58;
  }

  .website-actions button:disabled {
    opacity: 0.55;
    cursor: progress;
  }

  .empty-state {
    padding: 42px 10px;
    text-align: center;
    color: var(--muted);
    font-size: 13px;
  }

  .modal-backdrop {
    position: fixed;
    inset: 0;
    z-index: 20;
    display: grid;
    place-items: center;
    padding: 20px;
    background: rgba(10, 18, 17, 0.64);
  }

  .website-modal {
    width: min(620px, 100%);
    max-height: calc(100vh - 40px);
    overflow: auto;
    border: 1px solid #d7e2dd;
    border-radius: 12px;
    background: #fff;
    color: #1c302e;
    box-shadow: 0 18px 50px rgba(0, 0, 0, 0.35);
  }

  .website-modal > header,
  .website-modal form > footer {
    display: flex;
    align-items: center;
    justify-content: space-between;
    padding: 16px 20px;
    border-bottom: 1px solid #e0e9e5;
  }

  .website-modal > header h2 {
    margin: 0;
    font-size: 15px;
    font-weight: 600;
  }

  .modal-close {
    border: 0;
    background: transparent;
    color: #82928f;
    font-size: 23px;
    cursor: pointer;
  }

  .form-body {
    padding: 20px;
  }

  .form-row {
    display: grid;
    grid-template-columns: 100px 1fr;
    align-items: start;
    gap: 14px;
    margin-bottom: 17px;
  }

  .form-row > label,
  .form-row > .form-label {
    padding-top: 10px;
    color: #38534c;
    font-size: 13px;
  }

  .form-row input,
  .form-row select {
    width: 100%;
    padding: 10px 11px;
    border: 1px solid #d2ded8;
    border-radius: 8px;
    background: #fafcfa;
    color: #1c302e;
    font: inherit;
    font-size: 12px;
  }

  .form-row input:focus,
  .form-row select:focus {
    outline: 1px solid #76a769;
    border-color: #76a769;
  }

  .form-row small {
    display: block;
    margin-top: 6px;
    color: #71817c;
    font-size: 10px;
  }

  .target-fields {
    display: grid;
    grid-template-columns: 130px 1fr;
    gap: 8px;
  }

  .rewrite-row {
    display: grid;
    grid-template-columns: 1fr 18px 1fr 34px;
    align-items: center;
    gap: 8px;
    margin-bottom: 8px;
  }

  .rewrite-row span {
    text-align: center;
    color: #999;
  }

  .rewrite-row button {
    height: 32px;
    border: 1px solid #d2ded8;
    border-radius: 7px;
    background: transparent;
    color: #71817c;
    cursor: pointer;
  }

  .add-rewrite {
    padding: 4px 0;
    border: 0;
    background: transparent;
    color: #228365;
    font-size: 11px;
    cursor: pointer;
  }

  .log-toggle {
    display: flex;
    align-items: center;
    gap: 8px;
    padding-top: 9px;
    color: #38534c;
    font-size: 12px;
    cursor: pointer;
  }

  .log-toggle input {
    width: 16px;
    height: 16px;
    flex: none;
    padding: 0;
    margin: 0;
    accent-color: #173e37;
    cursor: pointer;
  }

  .form-row input.log-path {
    margin-top: 10px;
    font-family: ui-monospace, SFMono-Regular, Consolas, monospace;
  }

  .form-hint {
    margin: 20px 0 0;
    color: #71817c;
    font-size: 11px;
    line-height: 1.7;
  }

  .form-hint code {
    color: #4c8878;
  }

  .form-error {
    margin: 12px 0 0;
    color: #a54c3c;
    font-size: 12px;
  }

  .website-modal form > footer {
    justify-content: flex-end;
    gap: 10px;
    border-top: 1px solid #e0e9e5;
    border-bottom: 0;
  }

  .secondary-button {
    border: 1px solid #d2ded8;
    color: #38534c;
  }

  .website-modal .primary-action:disabled {
    opacity: 0.55;
    cursor: not-allowed;
  }

  .page-footer {
    margin-top: 22px;
    color: #9baaa6;
    font-size: 10px;
  }

  .page-footer span {
    padding: 0 4px;
  }

  :global(html[data-theme="dark"]) .page-heading h1,
  :global(html[data-theme="dark"]) .installer-heading h2,
  :global(html[data-theme="dark"]) .installer-empty h3,
  :global(html[data-theme="dark"]) .website-status h2,
  :global(html[data-theme="dark"]) .list-heading h2,
  :global(html[data-theme="dark"]) .website-stats b,
  :global(html[data-theme="dark"]) .website-row strong {
    color: #e1ece8;
  }

  :global(html[data-theme="dark"]) .website-stats b.empty {
    color: #9aaba5;
  }

  :global(html[data-theme="dark"]) .status-icon {
    background: #1e352f;
  }

  :global(html[data-theme="dark"]) .status-icon.missing {
    background: #3a2e22;
  }

  :global(html[data-theme="dark"]) .status-badge.installed {
    background: #1e352f;
    border-color: #315747;
  }

  :global(html[data-theme="dark"]) .status-badge.missing,
  :global(html[data-theme="dark"]) .add-website-hint {
    background: #3a2e22;
  }

  :global(html[data-theme="dark"]) .add-website-hint {
    border-color: #5c472c;
  }

  :global(html[data-theme="dark"]) .status-badge.missing {
    border-color: #5c472c;
  }

  :global(html[data-theme="dark"]) .installer-notes {
    background: #1a2522;
    border-color: #2c3a36;
  }

  :global(html[data-theme="dark"]) .install-button:disabled {
    background: #303b37;
    color: #9aaba5;
  }

  :global(html[data-theme="dark"]) .primary-action:disabled {
    background: #4a5652;
  }

  :global(html[data-theme="dark"]) .installer-illustration svg circle {
    fill: #1e352f;
  }

  :global(html[data-theme="dark"]) .installer-message {
    border-color: #315747;
    background: #20352d;
    color: #9ce1c2;
  }

  :global(html[data-theme="dark"]) .installer-message.error-message,
  :global(html[data-theme="dark"]) .error {
    border-color: #633b33;
    background: #382522;
    color: #f0aaa0;
  }

  :global(html[data-theme="dark"]) .website-status,
  :global(html[data-theme="dark"]) .nginx-installer,
  :global(html[data-theme="dark"]) .website-stats article,
  :global(html[data-theme="dark"]) .website-toolbar,
  :global(html[data-theme="dark"]) .website-list {
    background: #1a2522;
    border-color: #2c3a36;
  }

  :global(html[data-theme="dark"]) .installer-heading,
  :global(html[data-theme="dark"]) .installer-footer,
  :global(html[data-theme="dark"]) .website-row {
    border-color: #2c3a36;
  }

  :global(html[data-theme="dark"]) .website-toolbar input {
    background: #14201d;
    color: #e1ece8;
  }

  :global(html[data-theme="dark"]) .website-filters button.selected {
    background: #234b3e;
    color: #8ee2c4;
  }

  :global(html[data-theme="dark"]) .website-badge.enabled {
    background: #234b3e;
    color: #8ee2c4;
  }

  :global(html[data-theme="dark"]) .website-badge.disabled {
    background: #303b37;
    color: #b1beb9;
  }

  :global(html[data-theme="dark"]) .website-badge.pending {
    background: #22333f;
    color: #9cc4e4;
  }

  :global(html[data-theme="dark"]) .reach-badge.ok {
    background: #234b3e;
    color: #8ee2c4;
  }

  :global(html[data-theme="dark"]) .reach-badge.unreachable {
    background: #382522;
    color: #f0aaa0;
  }

  :global(html[data-theme="dark"]) .reach-badge.unknown {
    background: #303b37;
    color: #b1beb9;
  }

  :global(html[data-theme="dark"]) .website-row small.website-error,
  :global(html[data-theme="dark"]) .website-row small.website-reach-error {
    color: #f0aaa0;
  }

  :global(html[data-theme="dark"]) .website-modal {
    background: #1a2522;
    color: #e1ece8;
    border-color: #33423d;
  }

  :global(html[data-theme="dark"]) .website-modal > header,
  :global(html[data-theme="dark"]) .website-modal form > footer {
    border-color: #2c3a36;
  }

  :global(html[data-theme="dark"]) .form-row > label,
  :global(html[data-theme="dark"]) .form-row > .form-label {
    color: #c7d5d0;
  }

  :global(html[data-theme="dark"]) .log-toggle {
    color: #c7d5d0;
  }

  :global(html[data-theme="dark"]) .form-row input,
  :global(html[data-theme="dark"]) .form-row select {
    background: #14201d;
    color: #e1ece8;
    border-color: #33423d;
  }

  :global(html[data-theme="dark"]) .form-row small,
  :global(html[data-theme="dark"]) .form-hint {
    color: #9aaba5;
  }

  :global(html[data-theme="dark"]) .form-hint code {
    color: #8ee2c4;
  }

  :global(html[data-theme="dark"]) .secondary-button {
    border-color: #33423d;
    color: #c7d5d0;
  }

  :global(html[data-theme="dark"]) .rewrite-row button {
    border-color: #33423d;
    color: #9aaba5;
  }

  :global(html[data-theme="dark"]) .installer-log-panel {
    border-color: #315747;
  }

  :global(html[data-theme="dark"]) .installer-log-panel pre {
    color: #d8eee7;
  }

  @media (max-width: 900px) {
    .website-status {
      align-items: flex-start;
      flex-direction: column;
    }

    .nginx-controls {
      justify-content: flex-start;
    }

    .website-stats {
      grid-template-columns: repeat(2, 1fr);
    }

    .website-toolbar {
      align-items: stretch;
      flex-direction: column;
    }

    .website-toolbar input {
      width: 100%;
    }

    .website-filters {
      overflow: auto;
    }

    .website-row {
      grid-template-columns: 1fr 1fr;
    }

    .website-actions {
      grid-column: 1 / -1;
    }

    .page-heading {
      flex-wrap: wrap;
    }
  }

  @media (max-width: 560px) {
    .website-stats {
      grid-template-columns: 1fr 1fr;
    }

    .website-row {
      grid-template-columns: 1fr;
    }

    .website-badge {
      justify-self: start;
    }

    .form-row {
      grid-template-columns: 1fr;
      gap: 6px;
    }

    .form-row > label,
    .form-row > .form-label {
      padding-top: 0;
    }

    .target-fields {
      grid-template-columns: 1fr;
    }

    .rewrite-row {
      grid-template-columns: 1fr 18px 1fr 30px;
    }
  }
</style>

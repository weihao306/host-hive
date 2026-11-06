<script lang="ts">
  import { onMount } from "svelte";
  import { ApiError } from "../lib/api/client";
  import { getNode } from "../lib/api/nodes";
  import { listTasks } from "../lib/api/tasks";
  import { listWebsites } from "../lib/api/websites";
  import {
    continueSSLCertificate,
    deleteSSLCertificate,
    deploySSLCertificate,
    getSSLCertFile,
    getSSLCertificate,
    renewSSLCertificate,
    reissueSSLCertificate,
    revokeSSLCertificate,
    sslCertFileHref,
    undeploySSLCertificate,
  } from "../lib/api/ssl";
  import type { SSLCertificate, SSLDeployment } from "../lib/types/ssl";
  import type { Node } from "../lib/types/node";
  import type { Task } from "../lib/types/task";
  import type { Website } from "../lib/types/website";
  import { formatBytes } from "../lib/utils/format";
  import NodeShell from "../lib/components/layout/NodeShell.svelte";

  let { nodeId, certId }: { nodeId: string; certId: string } = $props();

  const pathNodeID = $derived(decodeURIComponent(nodeId || "local"));
  const pathCertID = $derived(decodeURIComponent(certId || ""));

  // 签发中的证书需要轮询直到任务结束；与采样周期一致。
  const REFRESH_INTERVAL = 30_000;

  const stateLabels: Record<string, string> = {
    issuing: "签发中",
    active: "有效",
    failed: "签发失败",
    revoked: "已吊销",
  };

  function displayState(cert: SSLCertificate): string {
    if (cert.status === "active" && cert.expires_in_days < 0) return "expired";
    if (cert.status === "active" && cert.expires_in_days <= 30)
      return "expiring";
    return cert.status;
  }

  const stateText: Record<string, string> = {
    ...stateLabels,
    expiring: "即将到期",
    expired: "已过期",
  };

  function caLabel(ca: string | undefined): string {
    if (ca === "zerossl") return "ZeroSSL";
    if (ca === "letsencrypt") return "Let's Encrypt";
    return ca || "—";
  }

  function validationText(cert: SSLCertificate): string {
    if (cert.validation_mode !== "dns") {
      const labels: Record<string, string> = {
        "http-auto": "HTTP · 自动写入站点配置",
        webroot: `HTTP · webroot ${cert.webroot || ""}`,
        standalone: "HTTP · standalone",
      };
      return labels[cert.validation_mode] || cert.validation_mode;
    }
    const mode = cert.dns_mode === "manual" ? "手动 TXT" : "自动";
    const provider = cert.dns_provider || "DNS";
    return `DNS · ${provider} · ${mode}`;
  }

  function keyTypeText(cert: SSLCertificate): string {
    if (cert.key_type === "rsa") return "RSA 2048";
    return "ECDSA P-256";
  }

  function formatDate(value: string | undefined): string {
    if (!value) return "—";
    const date = new Date(value);
    if (Number.isNaN(date.getTime())) return "—";
    return date.toLocaleString("zh-CN", { hour12: false });
  }

  const taskStatusLabels: Record<string, string> = {
    queued: "排队中",
    running: "执行中",
    succeeded: "成功",
    failed: "失败",
    expired: "超时",
  };

  function taskStatusLabel(status: string): string {
    return taskStatusLabels[status] || status;
  }

  let node = $state<Node | null>(null);
  let cert = $state<SSLCertificate | null>(null);
  let websites = $state<Website[]>([]);
  let tasks = $state<Task[]>([]);
  let errorMessage = $state("");
  let busy = $state("");
  let refreshTimer: ReturnType<typeof setInterval> | null = null;

  const nodeName = $derived(node ? node.name || "未命名节点" : "正在读取节点…");
  const nodeStatusLabel = $derived(
    node ? (node.status === "online" ? "在线" : "连接异常") : "连接中",
  );
  const online = $derived(node === null || node.status === "online");
  const nodeAddress = $derived(node?.ip || node?.hostname || "—");
  const certState = $derived(cert ? displayState(cert) : "");
  const manualPending = $derived(
    cert !== null &&
      cert.status === "issuing" &&
      cert.validation_mode === "dns" &&
      cert.dns_mode === "manual" &&
      (cert.challenge_records?.length ?? 0) > 0,
  );

  $effect(() => {
    document.title = cert
      ? `${cert.domain} · SSL 证书 · Host Hive`
      : "SSL 证书详情 · Host Hive";
  });

  async function load() {
    errorMessage = "";
    try {
      node = await getNode(pathNodeID);
    } catch (error) {
      errorMessage =
        error instanceof ApiError
          ? error.status === 404
            ? "节点不存在或暂时不可用。"
            : error.message || "无法读取节点数据。"
          : "无法读取节点数据。";
      return;
    }
    await Promise.all([refreshCert(), loadWebsites(), loadTasks()]);
  }

  async function refreshCert() {
    try {
      cert = await getSSLCertificate(pathNodeID, pathCertID);
    } catch (error) {
      if (error instanceof ApiError && error.status === 404) {
        errorMessage = "证书不存在或已被删除。";
        return;
      }
      if (errorMessage === "") {
        errorMessage = "无法读取证书详情。";
      }
    }
  }

  async function loadWebsites() {
    try {
      websites = await listWebsites(pathNodeID);
    } catch {
      websites = [];
    }
  }

  // 证书相关任务：任务名形如「<操作> <域名>」，按域名过滤 ssl.*/acme.*。
  async function loadTasks() {
    try {
      const result = await listTasks(pathNodeID, {
        page: 1,
        pageSize: 20,
        query: cert?.domain || "",
      });
      tasks = (result.tasks ?? []).filter(
        (task) => task.type.startsWith("ssl.") || task.type.startsWith("acme."),
      );
    } catch {
      tasks = [];
    }
  }

  async function refreshSoon() {
    await new Promise((resolve) => setTimeout(resolve, 800));
    await Promise.all([refreshCert(), loadTasks()]);
  }

  onMount(() => {
    void load();
    refreshTimer = setInterval(() => {
      // 签发中的证书轮询刷新；其余状态按采样周期低频同步。
      if (cert === null || cert.status === "issuing") void refreshCert();
    }, REFRESH_INTERVAL);
    return () => {
      if (refreshTimer !== null) clearInterval(refreshTimer);
    };
  });

  /* ---------------- 证书操作 ---------------- */

  async function renewCert() {
    const current = cert;
    if (!current) return;
    if (
      !window.confirm(
        `确认立即续期 ${current.domain}？续期使用原有验证方式与凭据，成功后自动重新部署。`,
      )
    ) {
      return;
    }
    busy = "renew";
    try {
      await renewSSLCertificate(pathNodeID, current.id);
      await refreshSoon();
    } catch (error) {
      window.alert(error instanceof Error ? error.message : "无法发起续期");
    } finally {
      busy = "";
    }
  }

  async function reissueCert() {
    const current = cert;
    if (!current) return;
    if (
      !window.confirm(
        `确认重新签发 ${current.domain}？使用原有验证方式与凭据，受 CA 速率限制。`,
      )
    ) {
      return;
    }
    busy = "reissue";
    try {
      await reissueSSLCertificate(pathNodeID, current.id);
      await refreshSoon();
    } catch (error) {
      window.alert(error instanceof Error ? error.message : "无法重新签发");
    } finally {
      busy = "";
    }
  }

  async function continueIssue() {
    const current = cert;
    if (!current) return;
    busy = "continue";
    try {
      await continueSSLCertificate(pathNodeID, current.id);
      await refreshSoon();
    } catch (error) {
      window.alert(error instanceof Error ? error.message : "无法继续签发");
    } finally {
      busy = "";
    }
  }

  async function revokeCert() {
    const current = cert;
    if (!current) return;
    if (
      !window.confirm(
        `确认吊销 ${current.domain}？吊销不可撤销，已部署网站的配置不会被自动修改。`,
      )
    ) {
      return;
    }
    busy = "revoke";
    try {
      await revokeSSLCertificate(pathNodeID, current.id);
      await refreshSoon();
    } catch (error) {
      window.alert(error instanceof Error ? error.message : "无法吊销证书");
    } finally {
      busy = "";
    }
  }

  async function deleteCert() {
    const current = cert;
    if (!current) return;
    if (
      !window.confirm(
        `确认删除证书记录 ${current.domain}？删除会清理控制中心记录与节点上的证书文件，已部署网站的 HTTPS 配置同时被移除。删除不向 CA 吊销。`,
      )
    ) {
      return;
    }
    busy = "delete";
    try {
      await deleteSSLCertificate(pathNodeID, current.id);
      window.location.assign(`/nodes/${encodeURIComponent(pathNodeID)}/ssl`);
    } catch (error) {
      window.alert(error instanceof Error ? error.message : "无法删除证书");
      busy = "";
    }
  }

  /* ---------------- 部署 ---------------- */

  let selectedWebsiteIDs = $state<string[]>([]);
  let deploying = $state(false);

  // 与证书域名匹配的站点；已部署的排在前面，使用自定义配置文件的仅作参考。
  const matchingWebsites: Website[] = $derived.by(() => {
    if (!cert) return [];
    const current = cert;
    const bare = current.domain.replace(/^\*\./, "");
    return websites.filter((site) => {
      if (site.domain === current.domain || site.domain === bare) return true;
      return (
        (site.aliases ?? []).some(
          (alias) => alias === current.domain || alias === bare,
        ) ||
        (current.domain.startsWith("*.") && site.domain.endsWith(`.${bare}`))
      );
    });
  });

  function deploymentFor(websiteID: string): SSLDeployment | undefined {
    return cert?.deployments.find((entry) => entry.website_id === websiteID);
  }

  async function deploySelected() {
    if (!cert || selectedWebsiteIDs.length === 0 || deploying) return;
    deploying = true;
    try {
      await deploySSLCertificate(pathNodeID, cert.id, {
        website_ids: selectedWebsiteIDs,
      });
      selectedWebsiteIDs = [];
      await refreshSoon();
    } catch (error) {
      window.alert(error instanceof Error ? error.message : "无法部署证书");
    } finally {
      deploying = false;
    }
  }

  async function undeploySite(websiteID: string, domain: string) {
    if (!cert) return;
    if (
      !window.confirm(
        `确认取消部署到 ${domain}？站点的 443 监听与证书指令会被移除并重新应用配置。`,
      )
    ) {
      return;
    }
    deploying = true;
    try {
      await undeploySSLCertificate(pathNodeID, cert.id, {
        website_ids: [websiteID],
      });
      await refreshSoon();
    } catch (error) {
      window.alert(error instanceof Error ? error.message : "无法取消部署");
    } finally {
      deploying = false;
    }
  }

  // 未部署且可部署的站点：排除自定义配置（仅参考）与已部署。
  const candidateWebsites = $derived(
    matchingWebsites.filter(
      (site) => deploymentFor(site.id) === undefined && !site.custom_config,
    ),
  );

  /* ---------------- 证书文件查看与下载 ---------------- */

  let viewingFile = $state("");
  let fileContent = $state("");
  let fileLoading = $state(false);
  let fileError = $state("");
  let copied = $state(false);
  let fileAbort: AbortController | null = null;
  let copyTimer: ReturnType<typeof setTimeout> | null = null;

  function closeFile() {
    fileAbort?.abort();
    fileAbort = null;
    viewingFile = "";
    fileContent = "";
    fileError = "";
  }

  async function viewFile(name: string) {
    if (viewingFile === name) {
      closeFile();
      return;
    }
    fileAbort?.abort();
    fileAbort = new AbortController();
    viewingFile = name;
    fileContent = "";
    fileError = "";
    fileLoading = true;
    try {
      fileContent = await getSSLCertFile(
        pathNodeID,
        pathCertID,
        name,
        fileAbort.signal,
      );
    } catch (error) {
      if (error instanceof DOMException && error.name === "AbortError") return;
      fileError = error instanceof Error ? error.message : "无法读取文件内容";
    } finally {
      fileLoading = false;
    }
  }

  async function copyFileContent() {
    try {
      await navigator.clipboard.writeText(fileContent);
      copied = true;
      if (copyTimer !== null) clearTimeout(copyTimer);
      copyTimer = setTimeout(() => {
        copied = false;
      }, 1500);
    } catch {
      // 剪贴板不可用时静默失败，用户可手动选择文本复制。
    }
  }
</script>

<NodeShell
  nodeId={node?.id || pathNodeID}
  active="ssl"
  {nodeName}
  statusLabel={nodeStatusLabel}
  {online}
  address={nodeAddress}
  trail={[
    { label: "SSL 证书", href: `/nodes/${encodeURIComponent(pathNodeID)}/ssl` },
    { label: cert?.domain || "证书详情" },
  ]}
>
  {#snippet topbarExtra()}
    <button class="refresh" type="button" onclick={() => void load()}
      >↻ 刷新</button
    >
  {/snippet}

  <div class="page-heading">
    <div>
      <p class="eyebrow">NODE PANEL / SSL CERTIFICATES / DETAIL</p>
      <h1>{cert?.domain || "证书详情"}</h1>
      <p class="subtitle">
        SSL 证书 · {node?.name || "…"}
        {#if cert?.issued_at}· {formatDate(cert.issued_at).slice(0, 10)} 签发{/if}
      </p>
    </div>
    <div class="heading-actions">
      {#if cert && (cert.status === "active" || certState === "expired" || certState === "expiring")}
        <button
          class="primary"
          type="button"
          disabled={busy !== ""}
          onclick={() => void renewCert()}
          >{busy === "renew" ? "续期中…" : "立即续期"}</button
        >
        <button
          class="ghost"
          type="button"
          disabled={busy !== ""}
          onclick={() => void reissueCert()}>重新签发</button
        >
      {/if}
    </div>
  </div>

  <div class="error" role="alert" hidden={errorMessage === ""}>
    {errorMessage}
  </div>

  {#if cert}
    {#if manualPending}
      <!-- DNS 手动验证第一阶段：等待 TXT 记录添加 -->
      <section class="card challenge-card">
        <h2>等待添加 DNS TXT 记录</h2>
        <p class="hint">
          请在 DNS 服务商处添加以下 TXT 记录，添加并等待生效（取决于 TTL，通常
          30 秒到 5 分钟）后点击「继续签发」；30 分钟内未确认则本次签发作废。
        </p>
        <div class="challenge-list">
          {#each cert.challenge_records ?? [] as record (record.domain)}
            <div class="challenge-row">
              <small>记录名</small>
              <code>{record.domain}</code>
              <small>记录值</small>
              <code>{record.value}</code>
            </div>
          {/each}
        </div>
        <div class="challenge-actions">
          <button
            class="primary"
            type="button"
            disabled={busy !== ""}
            onclick={() => void continueIssue()}
            >{busy === "continue" ? "提交中…" : "继续签发"}</button
          >
        </div>
      </section>
    {/if}

    <section class="summary">
      <article>
        <span>状态</span>
        <b
          ><span class="pill {certState}"
            >{stateText[certState] || cert.status}</span
          ></b
        >
        {#if cert.error}<small class="issue-error">{cert.error}</small>{/if}
      </article>
      <article>
        <span>自动续期</span>
        <b>{cert.auto_renew ? "已启用" : "未启用"}</b>
        <small>
          {#if cert.auto_renew}
            每天 00:32 检查 · 到期前 {cert.renew_days || 30} 天续期
          {:else}
            到期前需要手工续期
          {/if}
        </small>
      </article>
      <article>
        <span>证书机构</span>
        <b>{caLabel(cert.ca)}</b>
        <small>{cert.issuer || "签发者未知"}</small>
      </article>
      <article>
        <span>验证方式</span>
        <b>{cert.validation_mode === "dns" ? "DNS" : "HTTP"}</b>
        <small>{cert.dns_provider || cert.validation_mode}</small>
      </article>
      <article>
        <span>密钥类型</span>
        <b>{keyTypeText(cert)}</b>
        <small>{cert.public_key_algo || ""}</small>
      </article>
      <article>
        <span>到期时间</span>
        <b
          >{certState === "issuing"
            ? "—"
            : `${Math.max(cert.expires_in_days, 0)} 天后到期`}</b
        >
        <small>
          {formatDate(cert.not_after)}
          {#if cert.auto_renew && cert.status === "active"}· 计划自动续期{/if}
        </small>
      </article>
      <article>
        <span>部署网站</span>
        <b>{cert.deployments.length} 个网站</b>
        {#each cert.deployments as deployment (deployment.website_id)}
          <small>{deployment.domain} · 443 已启用</small>
        {:else}
          <small>未部署</small>
        {/each}
      </article>
    </section>

    <section class="card">
      <h2>证书信息</h2>
      <p class="hint">解析节点上的证书文件得到，随每次采样刷新</p>
      <dl>
        <div>
          <dt>主域名</dt>
          <dd>{cert.domain}</dd>
        </div>
        <div>
          <dt>备用域名</dt>
          <dd>
            {#if cert.alt_domains.length === 0}—{:else}
              {cert.alt_domains.join("、")}（SAN 共 {cert.alt_domains.length +
                1} 个）
            {/if}
          </dd>
        </div>
        <div>
          <dt>证书机构</dt>
          <dd>{cert.issuer || caLabel(cert.ca)}</dd>
        </div>
        <div>
          <dt>序列号</dt>
          <dd><code>{cert.serial || "—"}</code></dd>
        </div>
        <div>
          <dt>公钥算法</dt>
          <dd>{cert.public_key_algo || "—"} · {keyTypeText(cert)}</dd>
        </div>
        <div>
          <dt>生效时间</dt>
          <dd>{formatDate(cert.not_before)}</dd>
        </div>
        <div>
          <dt>到期时间</dt>
          <dd>
            {formatDate(cert.not_after)}
            {#if cert.status === "active"}· 剩余 {cert.expires_in_days} 天{/if}
          </dd>
        </div>
        <div>
          <dt>SHA-256 指纹</dt>
          <dd><code>{cert.fingerprint || "—"}</code></dd>
        </div>
        <div>
          <dt>验证方式</dt>
          <dd>
            {validationText(cert)}
            {#if cert.challenge_alias}· 挑战别名 {cert.challenge_alias}{/if}
          </dd>
        </div>
        <div>
          <dt>自动续期</dt>
          <dd>
            {#if cert.auto_renew}已启用 · 每天 00:32 检查 · 到期前 {cert.renew_days ||
                30} 天续期{:else}未启用{/if}
          </dd>
        </div>
      </dl>
    </section>

    <section class="card">
      <h2>证书文件（节点路径 · 可查看与下载）</h2>
      {#if (cert.files?.length ?? 0) === 0}
        <p class="hint">
          {cert.status === "issuing"
            ? "签发完成后显示证书文件。"
            : "尚未解析到证书文件。"}
          证书目录：{cert.cert_dir || "—"}
        </p>
      {:else}
        <p class="hint">
          文件内容按需从节点读取并直接返回浏览器，控制中心不保存；私钥文件仅管理员会话可查看与下载，请妥善保管。
        </p>
        <ul class="file-list">
          {#each cert.files ?? [] as file (file.path)}
            <li>
              <b>{file.name}</b>
              <code>{file.path}</code>
              <span class="file-ops">
                <button
                  class="link"
                  type="button"
                  disabled={fileLoading && viewingFile !== file.name}
                  onclick={() => void viewFile(file.name)}
                  >{viewingFile === file.name ? "收起" : "查看"}</button
                >
                <a
                  class="link"
                  href={sslCertFileHref(pathNodeID, pathCertID, file.name)}
                  download={file.name}>下载</a
                >
              </span>
              <small
                >{formatBytes(file.size)}{file.name.endsWith(".key")
                  ? " · 0600"
                  : " · 0644"}</small
              >
            </li>
          {/each}
        </ul>
        {#if viewingFile !== ""}
          <div class="pem-box">
            <div class="pem-head">
              <b>{viewingFile} · 文件内容</b>
              {#if fileContent !== ""}
                <button class="link" type="button" onclick={() => void copyFileContent()}
                  >{copied ? "已复制" : "复制"}</button
                >
              {/if}
            </div>
            {#if fileLoading}
              <p class="hint">正在从节点读取…Agent 节点需要在线，可能需要数秒。</p>
            {:else if fileError !== ""}
              <p class="issue-error">{fileError}</p>
            {:else}
              <pre class="pem">{fileContent}</pre>
            {/if}
          </div>
        {/if}
      {/if}
    </section>

    {#if cert.status === "active"}
      <section class="card">
        <h2>部署目标</h2>
        <p class="hint">部署会写入站点配置并 reload Nginx</p>

        {#if cert.deployments.length > 0}
          <ul class="deploy-list">
            {#each cert.deployments as deployment (deployment.website_id)}
              <li>
                <div>
                  <b>{deployment.domain}</b>
                  <small>
                    443 已启用
                    {#if deployment.deployed_at}· {formatDate(
                        deployment.deployed_at,
                      ).slice(5, 16)} 部署{/if}
                    · {deployment.status === "applied"
                      ? "reload 成功"
                      : "部署中"}
                    {#if deployment.error}· {deployment.error}{/if}
                  </small>
                </div>
                <span class="pill valid">已部署</span>
                <button
                  class="ghost small"
                  type="button"
                  disabled={deploying}
                  onclick={() =>
                    void undeploySite(deployment.website_id, deployment.domain)}
                  >取消部署</button
                >
              </li>
            {/each}
          </ul>
        {/if}

        {#if candidateWebsites.length > 0}
          <h3>可部署到其他网站（勾选后部署，站点不能使用自定义配置文件）</h3>
          <ul class="deploy-list">
            {#each candidateWebsites as site (site.id)}
              <li>
                <label class="check">
                  <input
                    type="checkbox"
                    value={site.id}
                    bind:group={selectedWebsiteIDs}
                  />
                  <span>
                    {site.domain}
                    <small>
                      站点{site.enabled ? "已启用" : "已停用"}
                      {#if site.custom_config}使用自定义配置文件 ·
                        需要手工引用证书路径{/if}
                    </small>
                  </span>
                </label>
              </li>
            {/each}
          </ul>
          <div class="deploy-actions">
            <button
              class="primary"
              type="button"
              disabled={deploying || selectedWebsiteIDs.length === 0}
              onclick={() => void deploySelected()}
              >{deploying ? "部署中…" : "部署所选网站"}</button
            >
            <small>本机节点同步执行，Agent 节点排队 ssl.deploy</small>
          </div>
        {:else if matchingWebsites.some((site) => site.custom_config)}
          <h3>自定义配置站点（需手工引用证书路径）</h3>
          <ul class="deploy-list">
            {#each matchingWebsites.filter((site) => site.custom_config) as site (site.id)}
              <li>
                <div>
                  <b>{site.domain}</b>
                  <small>
                    使用自定义配置文件 · 需要手工引用：
                    <code>{cert.cert_dir || "证书目录"}/fullchain.cer</code>
                  </small>
                </div>
              </li>
            {/each}
          </ul>
        {/if}
      </section>
    {/if}

    <section class="card">
      <h2>最近任务</h2>
      <p class="hint">完整输出见「任务日志」</p>
      {#if tasks.length === 0}
        <p class="hint">暂无相关任务记录。</p>
      {:else}
        <ul class="task-list">
          {#each tasks.slice(0, 5) as task (task.id)}
            <li>
              <b>{task.method || task.type}</b>
              <small>
                {task.type} · {formatDate(task.created_at)} · {taskStatusLabel(
                  task.status,
                )}
              </small>
              {#if task.error}<small class="issue-error">{task.error}</small
                >{/if}
            </li>
          {/each}
        </ul>
      {/if}
    </section>

    <section class="card danger-card">
      <h2>危险操作</h2>
      <p class="hint">吊销不可撤销；删除只清理记录与文件</p>
      <div class="danger-actions">
        <button
          class="danger"
          type="button"
          disabled={busy !== "" || cert.status !== "active"}
          title={cert.status !== "active"
            ? "只有已签发的证书可以吊销"
            : undefined}
          onclick={() => void revokeCert()}>吊销证书</button
        >
        <button
          class="danger"
          type="button"
          disabled={busy !== ""}
          onclick={() => void deleteCert()}>删除记录</button
        >
      </div>
    </section>
  {:else if errorMessage === ""}
    <section class="card">
      <p class="hint">正在读取证书详情…</p>
    </section>
  {/if}

  <footer>
    Host Hive · 节点控制台 · SSL 证书 · 详情
    <em>重新签发使用原有验证方式与凭据，受 CA 速率限制。</em>
  </footer>
</NodeShell>

<style>
  .primary,
  .refresh,
  .ghost,
  .danger {
    height: 32px;
    padding: 0 13px;
    border: 1px solid #e1ebe7;
    border-radius: 8px;
    background: #f8faf9;
    color: #526662;
    font-size: 10px;
    cursor: pointer;
  }

  .primary:disabled,
  .ghost:disabled,
  .danger:disabled,
  .refresh:disabled {
    opacity: 0.6;
    cursor: not-allowed;
  }

  .primary {
    height: auto;
    padding: 10px 16px;
    border: 0;
    background: #173e37;
    color: #f4fffc;
    font-size: 12px;
    font-weight: 600;
  }

  .primary:hover:not(:disabled) {
    background: #1d4d44;
  }

  .ghost.small {
    height: 26px;
    font-size: 10px;
  }

  .danger {
    background: #fff1ef;
    border-color: #f0d2cc;
    color: #a54c3c;
  }

  .page-heading {
    margin-bottom: 26px;
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 16px;
  }

  .heading-actions {
    display: flex;
    gap: 10px;
    flex: none;
  }

  .eyebrow {
    margin: 0 0 9px;
    color: #7d9690;
    font-size: 9px;
    font-weight: 700;
    letter-spacing: 1.5px;
  }

  .page-heading h1 {
    margin: 0;
    font-size: 26px;
    letter-spacing: -0.7px;
  }

  .subtitle,
  .hint {
    color: #82928f;
    font-size: 12px;
  }

  .subtitle {
    margin: 7px 0 0;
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

  .card,
  .summary article {
    border: 1px solid #e8efec;
    border-radius: 13px;
    background: #fff;
    padding: 20px;
    box-shadow: 0 5px 18px rgba(24, 58, 54, 0.04);
  }

  .card {
    margin-bottom: 22px;
  }

  .card h2 {
    margin: 0;
    font-size: 16px;
  }

  .card h3 {
    margin: 18px 0 8px;
    font-size: 13px;
  }

  .card > .hint {
    margin: 7px 0 16px;
  }

  .summary {
    margin-bottom: 22px;
    display: grid;
    grid-template-columns: repeat(auto-fit, minmax(180px, 1fr));
    gap: 16px;
  }

  .summary span,
  .summary b,
  .summary small {
    display: block;
  }

  .summary span,
  .summary small {
    color: #82928f;
    font-size: 11px;
  }

  .summary b {
    margin: 7px 0 5px;
    font-size: 15px;
  }

  .issue-error {
    color: #a54c3c;
  }

  .pill {
    display: inline-block;
    padding: 4px 9px;
    border-radius: 12px;
    background: #eaf7f0;
    color: #228365;
  }

  .pill.expiring,
  .pill.expired {
    background: #fff3e5;
    color: #b77b34;
  }

  .pill.issuing {
    background: #eaf4f8;
    color: #47879a;
  }

  .pill.failed,
  .pill.revoked {
    background: #fff1ef;
    color: #a54c3c;
  }

  dl {
    margin: 0;
    display: grid;
    grid-template-columns: repeat(auto-fit, minmax(320px, 1fr));
    gap: 10px 28px;
  }

  dl div {
    display: grid;
    grid-template-columns: 110px 1fr;
    gap: 10px;
    align-items: baseline;
    padding: 8px 0;
    border-bottom: 1px solid #ecf1ef;
  }

  dt {
    color: #82928f;
    font-size: 11px;
  }

  dd {
    margin: 0;
    font-size: 12px;
  }

  code {
    font-family: ui-monospace, SFMono-Regular, Consolas, monospace;
    font-size: 11px;
    overflow-wrap: anywhere;
  }

  .file-list,
  .deploy-list,
  .task-list,
  .challenge-list {
    margin: 0 0 14px;
    padding: 0;
    list-style: none;
    display: grid;
    gap: 10px;
  }

  .file-list li,
  .deploy-list li,
  .task-list li {
    display: grid;
    gap: 4px;
    padding: 12px 14px;
    border: 1px solid #ecf1ef;
    border-radius: 10px;
    background: #fafcfb;
  }

  .file-list li {
    grid-template-columns: 170px 1fr auto;
    align-items: baseline;
    gap: 10px;
  }

  .file-list b {
    font-size: 12px;
  }

  .file-list small {
    grid-column: 2;
    color: #82928f;
    font-size: 10px;
  }

  .file-ops {
    display: flex;
    gap: 12px;
    flex: none;
  }

  .link {
    border: 0;
    background: none;
    padding: 0;
    color: #278d6e;
    font-size: 10px;
    font-weight: 600;
    cursor: pointer;
    text-decoration: none;
  }

  .link:disabled {
    opacity: 0.5;
    cursor: not-allowed;
  }

  .pem-box {
    margin-top: 4px;
    padding: 12px 14px;
    border: 1px solid #ecf1ef;
    border-radius: 10px;
    background: #f8faf9;
  }

  .pem-head {
    display: flex;
    justify-content: space-between;
    align-items: center;
    margin-bottom: 8px;
  }

  .pem-head b {
    font-size: 12px;
  }

  .pem {
    margin: 0;
    max-height: 260px;
    overflow: auto;
    font-family: ui-monospace, SFMono-Regular, Consolas, monospace;
    font-size: 11px;
    line-height: 1.6;
    color: #385e52;
    white-space: pre-wrap;
    overflow-wrap: anywhere;
  }

  .file-actions,
  .deploy-actions,
  .danger-actions,
  .challenge-actions {
    display: flex;
    align-items: center;
    gap: 10px;
    flex-wrap: wrap;
  }

  .deploy-actions small {
    color: #82928f;
    font-size: 10px;
  }

  .deploy-list li {
    grid-template-columns: 1fr auto auto;
    align-items: center;
    gap: 14px;
  }

  .deploy-list li > div,
  .deploy-list li .check {
    display: grid;
    gap: 4px;
  }

  .deploy-list b {
    font-size: 12px;
  }

  .deploy-list small {
    color: #82928f;
    font-size: 10px;
  }

  .check {
    display: flex;
    align-items: flex-start;
    gap: 10px;
    font-weight: 400;
    font-size: 12px;
  }

  .check input {
    margin-top: 3px;
    flex: none;
  }

  .task-list li {
    grid-template-columns: 1fr;
  }

  .task-list b {
    font-size: 12px;
  }

  .task-list small {
    color: #82928f;
    font-size: 10px;
  }

  .challenge-card {
    border-color: #f5e3c4;
    background: #fffcf5;
  }

  .challenge-row {
    display: grid;
    grid-template-columns: 60px 1fr;
    gap: 4px 12px;
    padding: 12px 14px;
    border: 1px solid #f0e4cd;
    border-radius: 10px;
  }

  .challenge-row small {
    color: #82928f;
    font-size: 10px;
  }

  .challenge-row code {
    font-size: 11px;
  }

  .danger-card {
    border-color: #f0d2cc;
  }

  .danger-card h2 {
    color: #a54c3c;
  }

  footer {
    margin: 30px 0 10px;
    color: #82928f;
    font-size: 11px;
  }

  footer em {
    display: block;
    margin-top: 5px;
    font-style: normal;
    font-size: 10px;
  }

  :global(html[data-theme="dark"]) .card,
  :global(html[data-theme="dark"]) .summary article {
    background: #16211e;
    border-color: #364640;
  }

  :global(html[data-theme="dark"]) .primary,
  :global(html[data-theme="dark"]) .refresh,
  :global(html[data-theme="dark"]) .ghost {
    background: #202d29;
    border-color: #364640;
    color: #d1ded9;
  }

  :global(html[data-theme="dark"]) .primary {
    background: #1d5c4d;
    border: 0;
    color: #f1fffa;
  }

  :global(html[data-theme="dark"]) .pem-box {
    background: #1b2724;
    border-color: #364640;
  }

  :global(html[data-theme="dark"]) .pem {
    color: #b7cdc5;
  }
</style>

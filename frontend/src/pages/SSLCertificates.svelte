<script lang="ts">
  import { onMount } from "svelte";
  import { ApiError } from "../lib/api/client";
  import { getNode } from "../lib/api/nodes";
  import { listTasks } from "../lib/api/tasks";
  import { listWebsites } from "../lib/api/websites";
  import {
    cancelSSLCertificateTask,
    deleteDNSCredential,
    deleteSSLCertificate,
    getSSLOverview,
    getSSLSettings,
    installAcme,
    issueSSLCertificate,
    listDNSCredentials,
    listDNSProviders,
    renewCheckAcme,
    renewSSLCertificate,
    reissueSSLCertificate,
    saveSSLSettings,
    sslPreflight,
    upgradeAcme,
  } from "../lib/api/ssl";
  import type {
    DNSProvider,
    SSLCertificate,
    SSLDNSCredential,
    SSLPreflightResult,
    SSLSetting,
    SSLOverview,
  } from "../lib/types/ssl";
  import type { Node } from "../lib/types/node";
  import type { Website } from "../lib/types/website";
  import { formatCount } from "../lib/utils/format";
  import NodeShell from "../lib/components/layout/NodeShell.svelte";

  let { nodeId }: { nodeId: string } = $props();

  const pathNodeID = $derived(decodeURIComponent(nodeId || "local"));

  // 与后台采样周期一致：证书状态由节点每 30 秒上报/解析刷新。
  const OVERVIEW_INTERVAL = 30_000;

  type Filter = "all" | "valid" | "expiring" | "issuing" | "failed";
  const filterOptions: Array<{ key: Filter; label: string }> = [
    { key: "all", label: "全部" },
    { key: "valid", label: "有效" },
    { key: "expiring", label: "即将到期" },
    { key: "issuing", label: "签发中" },
    { key: "failed", label: "失败" },
  ];

  // 证书展示状态：签发记录状态（issuing/failed/revoked）与
  // 已签发证书按到期时间推导（expiring ≤ 30 天）。
  function displayState(cert: SSLCertificate): Filter | "revoked" | "expired" {
    if (cert.status === "issuing") return "issuing";
    if (cert.status === "failed") return "failed";
    if (cert.status === "revoked") return "revoked";
    if (cert.expires_in_days < 0) return "expired";
    if (cert.expires_in_days <= 30) return "expiring";
    return "valid";
  }

  const stateLabels: Record<string, string> = {
    valid: "有效",
    expiring: "即将到期",
    expired: "已过期",
    issuing: "签发中",
    failed: "签发失败",
    revoked: "已吊销",
  };

  const keyTypeLabels: Record<string, string> = {
    ecc: "ECDSA",
    rsa: "RSA",
  };

  const validationLabels: Record<string, string> = {
    "http-auto": "自动 · 写入站点配置",
    webroot: "webroot",
    standalone: "standalone",
    dns: "DNS",
  };

  function caLabel(ca: string | undefined): string {
    if (ca === "zerossl") return "ZeroSSL";
    if (ca === "letsencrypt") return "Let's Encrypt";
    return ca || "—";
  }

  function formatDate(value: string | undefined): string {
    if (!value) return "—";
    const date = new Date(value);
    if (Number.isNaN(date.getTime())) return "—";
    return date.toLocaleString("zh-CN", { hour12: false });
  }

  function formatDateShort(value: string | undefined): string {
    if (!value) return "—";
    const date = new Date(value);
    if (Number.isNaN(date.getTime())) return "—";
    return date.toLocaleDateString("zh-CN");
  }

  let node = $state<Node | null>(null);
  let overview = $state<SSLOverview | null>(null);
  let loaded = $state(false);
  let refreshing = $state(false);
  let errorMessage = $state("");
  let search = $state("");
  let activeFilter = $state<Filter>("all");
  let busyCertId = $state("");
  let overviewTimer: ReturnType<typeof setInterval> | null = null;
  const acme = $derived(overview?.acme ?? node?.acme ?? null);
  const stats = $derived(
    overview?.stats ?? {
      total: 0,
      valid: 0,
      expiring: 0,
      expired: 0,
      issuing: 0,
      failed: 0,
    },
  );

  const filtered = $derived.by(() => {
    const query = search.trim().toLowerCase();
    const certs = overview?.certificates ?? [];
    return certs.filter((cert) => {
      const state = displayState(cert);
      if (activeFilter === "valid" && state !== "valid") return false;
      if (activeFilter === "expiring" && state !== "expiring") return false;
      if (activeFilter === "issuing" && state !== "issuing") return false;
      if (activeFilter === "failed" && state !== "failed") return false;
      if (!query) return true;
      return (
        cert.domain.toLowerCase().includes(query) ||
        cert.alt_domains.some((domain) => domain.toLowerCase().includes(query))
      );
    });
  });

  const nodeName = $derived(node ? node.name || "未命名节点" : "正在读取节点…");
  const nodeStatusLabel = $derived(
    node ? (node.status === "online" ? "在线" : "连接异常") : "连接中",
  );
  const online = $derived(node === null || node.status === "online");
  const nodeAddress = $derived(node?.ip || node?.hostname || "—");

  $effect(() => {
    document.title = node
      ? `SSL 证书 · ${node.name || "未命名节点"} · Host Hive`
      : "SSL 证书 · Host Hive";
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
            : error.status === 0
              ? "无法连接控制中心。请确认服务正在运行后重试。"
              : error.message || "无法读取证书数据。"
          : "无法读取证书数据。";
      return;
    }
    await refreshOverview();
  }

  async function refreshOverview() {
    refreshing = true;
    try {
      overview = await getSSLOverview(pathNodeID);
      loaded = true;
    } catch (error) {
      if (errorMessage === "") {
        errorMessage =
          error instanceof ApiError && error.status === 0
            ? "无法连接控制中心。请确认服务正在运行后重试。"
            : "无法读取证书数据。";
      }
    } finally {
      refreshing = false;
    }
  }

  // 领取签发/安装等异步操作后立即刷新一次，不用等 30 秒采样。
  async function refreshSoon() {
    await new Promise((resolve) => setTimeout(resolve, 800));
    await refreshOverview();
  }

  onMount(() => {
    void load();
    overviewTimer = setInterval(
      () => void refreshOverview(),
      OVERVIEW_INTERVAL,
    );
    return () => {
      if (overviewTimer !== null) clearInterval(overviewTimer);
    };
  });

  function gotoDetail(cert: SSLCertificate) {
    window.location.assign(
      `/nodes/${encodeURIComponent(pathNodeID)}/ssl/${encodeURIComponent(cert.id)}`,
    );
  }

  async function renewCert(cert: SSLCertificate) {
    if (
      !window.confirm(
        `确认立即续期 ${cert.domain}？续期使用原有验证方式与凭据，成功后自动重新部署。`,
      )
    ) {
      return;
    }
    busyCertId = cert.id;
    try {
      await renewSSLCertificate(pathNodeID, cert.id);
      await refreshSoon();
    } catch (error) {
      window.alert(error instanceof Error ? error.message : "无法发起续期");
    } finally {
      busyCertId = "";
    }
  }

  async function retryCert(cert: SSLCertificate) {
    if (
      !window.confirm(
        `确认重新签发 ${cert.domain}？使用原有验证方式与凭据，受 CA 速率限制。`,
      )
    ) {
      return;
    }
    busyCertId = cert.id;
    try {
      await reissueSSLCertificate(pathNodeID, cert.id);
      await refreshSoon();
    } catch (error) {
      window.alert(error instanceof Error ? error.message : "无法重新签发");
    } finally {
      busyCertId = "";
    }
  }

  async function cancelCert(cert: SSLCertificate) {
    if (!window.confirm(`确认取消 ${cert.domain} 正在执行的签发任务？`)) {
      return;
    }
    busyCertId = cert.id;
    try {
      await cancelSSLCertificateTask(pathNodeID, cert.id);
      await refreshSoon();
    } catch (error) {
      window.alert(error instanceof Error ? error.message : "无法取消任务");
    } finally {
      busyCertId = "";
    }
  }

  async function deleteCert(cert: SSLCertificate) {
    if (
      !window.confirm(
        `确认删除证书 ${cert.domain}？删除会清理控制中心记录并排队任务清理节点上的证书文件；已部署网站的 HTTPS 配置同时被移除。删除不向 CA 吊销证书。`,
      )
    ) {
      return;
    }
    busyCertId = cert.id;
    try {
      await deleteSSLCertificate(pathNodeID, cert.id);
      await refreshSoon();
    } catch (error) {
      window.alert(error instanceof Error ? error.message : "无法删除证书");
    } finally {
      busyCertId = "";
    }
  }

  /* ---------------- 申请证书弹窗 ---------------- */

  let issueOpen = $state(false);
  let issueBusy = $state(false);
  let issueError = $state("");
  let websites = $state<Website[]>([]);
  let providers = $state<DNSProvider[]>([]);
  let credentials = $state<SSLDNSCredential[]>([]);
  let setting = $state<SSLSetting | null>(null);
  let preflight = $state<SSLPreflightResult | null>(null);
  let preflightBusy = $state(false);

  let formDomain = $state("");
  let formAltDomains = $state("");
  // 验证大类：http / dns；HTTP 下细分 http-auto / webroot / standalone。
  let formValidation = $state("http");
  let formHTTPMode = $state("http-auto");
  let formWebsiteID = $state("");
  let formWebroot = $state("");
  let formDNSProvider = $state("");
  let formDNSMode = $state("auto");
  let formCredentialID = $state("");
  // 直接输入凭据（不保存）时按字段填写的值。
  let formCredentialValues = $state<Record<string, string>>({});
  let formUseDirectValues = $state(false);
  let formChallengeAlias = $state("");
  let formCA = $state("letsencrypt");
  let formKeyType = $state("ecc");
  let formAutoRenew = $state(true);
  let formRenewDays = $state(30);
  let formDeployWebsiteIDs = $state<string[]>([]);

  // 解析 HTTP 验证模式到签发输入：http-auto/webroot/standalone/dns。
  const httpModeValue = $derived(
    formValidation === "dns" ? "dns" : formHTTPMode,
  );

  // 主域名为泛域名时只能使用 DNS 验证。
  const domainIsWildcard = $derived(formDomain.trim().startsWith("*."));

  function resetIssueForm() {
    formDomain = "";
    formAltDomains = "";
    formValidation = setting?.default_validation === "dns" ? "dns" : "http";
    formHTTPMode = setting?.default_http_mode || "http-auto";
    formWebsiteID = "";
    formWebroot = "";
    formDNSProvider = setting?.dns_provider_id || "";
    formDNSMode = "auto";
    formCredentialID = setting?.dns_credential_id || "";
    formCredentialValues = {};
    formUseDirectValues = false;
    formChallengeAlias = "";
    formCA = setting?.default_ca || "letsencrypt";
    formKeyType = setting?.default_key_type || "ecc";
    formAutoRenew = setting?.auto_renew ?? true;
    formRenewDays = setting?.renew_days || 30;
    formDeployWebsiteIDs = [];
    preflight = null;
    issueError = "";
  }

  const selectedProvider = $derived(
    providers.find((provider) => provider.id === formDNSProvider),
  );

  // 与证书域名匹配且未使用自定义配置文件的站点，可自动部署。
  const deployableWebsites = $derived.by(() => {
    const domain = formDomain.trim().toLowerCase();
    if (!domain) return websites;
    return websites.filter(
      (site) =>
        !site.custom_config &&
        (site.domain === domain ||
          site.aliases?.some((alias) => alias === domain)),
    );
  });

  const httpAutoWebsites = $derived(
    websites.filter((site) => !site.custom_config && site.enabled),
  );

  async function openIssueModal() {
    resetIssueForm();
    issueOpen = true;
    try {
      // 表单默认值、可部署站点、DNS 服务商与凭据并行加载。
      const [websiteList, providerList, credentialList, savedSetting] =
        await Promise.all([
          listWebsites(pathNodeID),
          listDNSProviders(),
          listDNSCredentials(pathNodeID),
          getSSLSettingsSafe(),
        ]);
      websites = websiteList;
      providers = providerList;
      credentials = credentialList;
      if (setting === null) {
        setting = savedSetting;
        formValidation = savedSetting.default_validation || "http";
        formHTTPMode = savedSetting.default_http_mode || "http-auto";
        formCA = savedSetting.default_ca || "letsencrypt";
        formKeyType = savedSetting.default_key_type || "ecc";
        formAutoRenew = savedSetting.auto_renew;
        formRenewDays = savedSetting.renew_days || 30;
        if (savedSetting.dns_provider_id)
          formDNSProvider = savedSetting.dns_provider_id;
        if (savedSetting.dns_credential_id)
          formCredentialID = savedSetting.dns_credential_id;
      }
    } catch (error) {
      issueError =
        error instanceof Error ? error.message : "无法读取签发表单数据";
    }
  }

  async function getSSLSettingsSafe(): Promise<SSLSetting> {
    try {
      const saved = await getSSLSettings(pathNodeID);
      setting = saved;
      return saved;
    } catch {
      return {
        node_id: pathNodeID,
        default_ca: "letsencrypt",
        default_key_type: "ecc",
        default_validation: "http",
        default_http_mode: "http-auto",
        auto_renew: true,
        renew_days: 30,
        updated_at: "",
      };
    }
  }

  // 泛域名只能 DNS 验证：选择泛域名后自动切换并锁定 HTTP 选项。
  $effect(() => {
    if (domainIsWildcard && formValidation === "http") {
      formValidation = "dns";
    }
  });

  async function runPreflight() {
    if (!formDomain.trim() || formValidation === "dns") return;
    preflightBusy = true;
    try {
      preflight = await sslPreflight(pathNodeID, {
        domain: formDomain.trim(),
        validation_mode: httpModeValue,
        website_id: formWebsiteID,
      });
    } catch (error) {
      preflight = null;
      issueError = error instanceof Error ? error.message : "签发预检失败";
    } finally {
      preflightBusy = false;
    }
  }

  // 预检存在 fail 项时禁止开始签发（warn 不阻断）。
  const preflightBlocking = $derived(preflight !== null && !preflight.passed);

  const issueInvalidReason = $derived.by(() => {
    if (!formDomain.trim()) return "请填写主域名";
    if (domainIsWildcard && formValidation !== "dns")
      return "泛域名只能使用 DNS 验证";
    if (formValidation === "dns") {
      if (formDNSMode === "auto") {
        if (!formDNSProvider) return "请选择 DNS 服务商";
        if (!formCredentialID && !formUseDirectValues)
          return "请选择或填写 API 凭据";
        if (formUseDirectValues && selectedProvider) {
          for (const field of selectedProvider.fields) {
            if (!(formCredentialValues[field.id] || "").trim()) {
              return `请填写 ${field.label}`;
            }
          }
        }
      }
    } else if (formHTTPMode === "http-auto" && !formWebsiteID) {
      return "请选择写入 challenge 的站点";
    } else if (
      formHTTPMode === "webroot" &&
      !formWebroot.trim().startsWith("/")
    ) {
      return "请填写 webroot 绝对路径";
    }
    if (preflightBlocking) return "签发预检未通过";
    return "";
  });

  async function submitIssue() {
    if (issueBusy || issueInvalidReason !== "") return;
    issueBusy = true;
    issueError = "";
    try {
      const altDomains = formAltDomains
        .split(/\r?\n/)
        .map((line) => line.trim().toLowerCase())
        .filter((line) => line !== "");
      await issueSSLCertificate(pathNodeID, {
        domain: formDomain.trim().toLowerCase(),
        alt_domains: altDomains,
        key_type: formKeyType,
        ca: formCA,
        validation_mode: httpModeValue,
        website_id: formHTTPMode === "http-auto" ? formWebsiteID : "",
        webroot: formHTTPMode === "webroot" ? formWebroot.trim() : "",
        dns_provider: formValidation === "dns" ? formDNSProvider : "",
        dns_mode: formValidation === "dns" ? formDNSMode : "",
        credential_id:
          formValidation === "dns" &&
          formDNSMode === "auto" &&
          !formUseDirectValues
            ? formCredentialID
            : "",
        credential_values:
          formValidation === "dns" &&
          formDNSMode === "auto" &&
          formUseDirectValues &&
          selectedProvider
            ? selectedProvider.fields.reduce<Record<string, string>>(
                (acc, field) => {
                  acc[field.id] = (formCredentialValues[field.id] || "").trim();
                  return acc;
                },
                {},
              )
            : undefined,
        challenge_alias:
          formValidation === "dns" ? formChallengeAlias.trim() : "",
        auto_renew: formAutoRenew,
        renew_days: formRenewDays,
        deploy_website_ids: formDeployWebsiteIDs,
        reissue: false,
      });
      issueOpen = false;
      await refreshSoon();
    } catch (error) {
      issueError =
        error instanceof ApiError
          ? error.message
          : "无法发起签发，请检查参数后重试";
    } finally {
      issueBusy = false;
    }
  }

  /* ---------------- ACME 安装（未安装状态） ---------------- */

  let installBusy = $state(false);
  let installError = $state("");
  let installEmail = $state("");
  let installCA = $state("letsencrypt");
  let installEABKid = $state("");
  let installEABHmac = $state("");

  async function submitInstall() {
    if (installBusy) return;
    installBusy = true;
    installError = "";
    try {
      await installAcme(pathNodeID, {
        install_path: "online",
        email: installEmail.trim(),
        ca: installCA,
        eab_kid: installCA === "zerossl" ? installEABKid.trim() : "",
        eab_hmac: installCA === "zerossl" ? installEABHmac.trim() : "",
      });
      installEmail = "";
      await refreshSoon();
    } catch (error) {
      installError = error instanceof Error ? error.message : "无法发起安装";
    } finally {
      installBusy = false;
    }
  }

  /* ---------------- ACME 维护操作 ---------------- */

  let acmeBusy = $state("");

  async function runAcmeAction(action: "upgrade" | "renew-check") {
    const confirmText =
      action === "upgrade"
        ? "确认升级节点上的 acme.sh？升级过程在后台执行，进度见任务日志。"
        : "确认立即检查并续期即将到期的证书？检查过程在后台执行。";
    if (!window.confirm(confirmText)) return;
    acmeBusy = action;
    try {
      if (action === "upgrade") await upgradeAcme(pathNodeID);
      else await renewCheckAcme(pathNodeID);
      await refreshSoon();
    } catch (error) {
      window.alert(error instanceof Error ? error.message : "操作失败");
    } finally {
      acmeBusy = "";
    }
  }

  /* ---------------- ACME 设置弹窗 ---------------- */

  let settingsOpen = $state(false);
  let settingsBusy = $state(false);
  let settingsError = $state("");

  let settingsEmail = $state("");
  let settingsCA = $state("letsencrypt");
  let settingsKeyType = $state("ecc");
  let settingsEABKid = $state("");
  let settingsEABHmac = $state("");
  let settingsValidation = $state("http");
  let settingsHTTPMode = $state("http-auto");
  let settingsAutoRenew = $state(true);
  let settingsRenewDays = $state(30);

  async function openSettingsModal() {
    settingsError = "";
    try {
      const saved = await getSSLSettingsSafe();
      settingsEmail = saved.email || acme?.email || "";
      settingsCA = saved.default_ca || "letsencrypt";
      settingsKeyType = saved.default_key_type || "ecc";
      settingsEABKid = saved.eab_kid || "";
      settingsEABHmac = "";
      settingsValidation = saved.default_validation || "http";
      settingsHTTPMode = saved.default_http_mode || "http-auto";
      settingsAutoRenew = saved.auto_renew;
      settingsRenewDays = saved.renew_days || 30;
      settingsOpen = true;
    } catch (error) {
      window.alert(
        error instanceof Error ? error.message : "无法读取 ACME 设置",
      );
    }
  }

  async function submitSettings() {
    if (settingsBusy) return;
    settingsBusy = true;
    settingsError = "";
    try {
      await saveSSLSettings(pathNodeID, {
        email: settingsEmail.trim(),
        default_ca: settingsCA,
        default_key_type: settingsKeyType,
        eab_kid: settingsEABKid.trim(),
        eab_hmac: settingsEABHmac.trim(),
        default_validation: settingsValidation,
        default_http_mode: settingsHTTPMode,
        dns_provider_id: setting?.dns_provider_id || "",
        dns_credential_id: setting?.dns_credential_id || "",
        auto_renew: settingsAutoRenew,
        renew_days: settingsRenewDays,
      });
      settingsOpen = false;
      setting = await getSSLSettingsSafe();
    } catch (error) {
      settingsError = error instanceof Error ? error.message : "无法保存设置";
    } finally {
      settingsBusy = false;
    }
  }

  /* ---------------- DNS 凭据 ---------------- */

  async function deleteCredential(credential: SSLDNSCredential) {
    if (
      !window.confirm(
        `确认删除凭据「${credential.name || credential.provider_name}」？删除不影响已签发的证书，但续期时将无法使用自动 DNS 验证。`,
      )
    ) {
      return;
    }
    try {
      await deleteDNSCredential(pathNodeID, credential.id);
      credentials = credentials.filter((entry) => entry.id !== credential.id);
    } catch (error) {
      window.alert(error instanceof Error ? error.message : "无法删除凭据");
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
  trail={[{ label: "SSL 证书" }]}
>
  {#snippet topbarExtra()}
    <button
      class="refresh"
      type="button"
      disabled={refreshing}
      onclick={() => void load()}
    >
      ↻ 刷新
    </button>
  {/snippet}

  <div class="page-heading">
    <div>
      <p class="eyebrow">NODE PANEL / SSL CERTIFICATES</p>
      <h1>SSL 证书</h1>
      <p class="subtitle">
        {node ? node.name || "未命名节点" : "…"} · 通过 acme.sh 向 ACME CA 申请免费证书
      </p>
    </div>
    <button
      class="primary"
      type="button"
      disabled={!acme?.installed}
      title={acme?.installed ? undefined : "安装 acme.sh 后可用"}
      onclick={() => void openIssueModal()}>申请证书</button
    >
  </div>

  <div class="error" role="alert" hidden={errorMessage === ""}>
    {errorMessage}
  </div>

  {#if acme !== null && !acme.installed}
    <!-- 未安装 acme.sh：安装引导与不可用的证书管理 -->
    <section class="card acme-missing">
      <div class="acme-status">
        <b>未检测到 acme.sh</b>
        <p class="hint">
          已在 PATH、/root/.acme.sh 与 /usr/local/bin 中查找 acme.sh
          可执行文件。
        </p>
        <span class="pill failed">未安装</span>
      </div>
      <div class="install-form">
        <h2>在线安装（curl get.acme.sh）</h2>
        <p class="hint">
          SSL 证书功能依赖开源 ACME 客户端 acme.sh，向 Let's Encrypt 等免费 CA
          申请证书。可在线安装，安装过程在后台执行。
        </p>
        <label>
          <span>注册账户邮箱</span>
          <input
            type="email"
            placeholder="admin@example.com"
            bind:value={installEmail}
          />
          <small>用于注册 ACME 账户并接收到期通知</small>
        </label>
        <div class="option-row">
          <label class="radio">
            <input
              type="radio"
              name="install-ca"
              value="letsencrypt"
              bind:group={installCA}
            />
            <span>Let's Encrypt</span>
          </label>
          <label class="radio">
            <input
              type="radio"
              name="install-ca"
              value="zerossl"
              bind:group={installCA}
            />
            <span>ZeroSSL（需要 EAB）</span>
          </label>
        </div>
        {#if installCA === "zerossl"}
          <label>
            <span>EAB Key ID</span>
            <input bind:value={installEABKid} />
          </label>
          <label>
            <span>EAB HMAC Key</span>
            <input type="password" bind:value={installEABHmac} />
            <small>在 ZeroSSL 控制台生成后填入</small>
          </label>
        {/if}
        <div class="install-actions">
          <button
            class="primary"
            type="button"
            disabled={installBusy || !installEmail.trim()}
            onclick={() => void submitInstall()}
            >{installBusy ? "安装中…（进度见任务日志）" : "在线安装"}</button
          >
          <button
            class="ghost"
            type="button"
            disabled
            title="手动上传 tar.gz 离线安装即将支持"
          >
            离线安装（即将支持）
          </button>
        </div>
        {#if installError !== ""}
          <p class="inline-error" role="alert">{installError}</p>
        {/if}
        <ul class="notes">
          <li>
            依赖 curl、openssl 与 crontab，需要 root 或免密 sudo；安装目录
            /root/.acme.sh
          </li>
          <li>
            安装时注册 ACME 账户并写入每天 00:32 的续期 cron（acme.sh --cron）
          </li>
          <li>
            Agent 节点通过 acme.install 任务安装，进度与输出可在「任务日志」查看
          </li>
          <li>安装完成后自动检测 acme.sh 版本、账户与证书目录。</li>
        </ul>
      </div>
    </section>
    <section class="card">
      <h2>证书列表</h2>
      <p class="hint">
        当前节点尚未安装 acme.sh，安装后可申请和管理免费 SSL 证书
      </p>
    </section>
  {:else if acme !== null}
    <!-- acme.sh 环境状态条 -->
    <section class="card acme-bar">
      <div class="acme-info">
        <b>acme.sh 已安装</b>
        <span class="pill valid">环境正常</span>
        <p class="hint">
          {acme.version || "未知版本"}
          · CA {acme.ca_name || "—"}
          {#if acme.email}· 账户 {acme.email}{/if}
          {#if acme.home}· 证书目录 {acme.home}{/if}
          {#if acme.cron}· 自动续期 每天 00:32{/if}
        </p>
      </div>
      <div class="acme-actions">
        <button
          class="ghost"
          type="button"
          disabled={acmeBusy !== ""}
          onclick={() => void runAcmeAction("upgrade")}
          >{acmeBusy === "upgrade" ? "升级中…" : "升级"}</button
        >
        <button
          class="ghost"
          type="button"
          disabled={acmeBusy !== ""}
          onclick={() => void runAcmeAction("renew-check")}
          >{acmeBusy === "renew-check" ? "检查中…" : "续期检查"}</button
        >
        <button
          class="ghost"
          type="button"
          onclick={() => void openSettingsModal()}>ACME 设置</button
        >
      </div>
    </section>

    <section class="stats">
      <article>
        <span>全部证书</span>
        <b class:empty={stats.total === 0}>{formatCount(stats.total)}</b>
        <small>ACME 证书有效期 90 天</small>
      </article>
      <article>
        <span>有效</span>
        <b class:empty={stats.valid === 0}>{formatCount(stats.valid)}</b>
        <small>运行中网站可用</small>
      </article>
      <article>
        <span>30 天内到期</span>
        <b class:empty={stats.expiring === 0}>{formatCount(stats.expiring)}</b>
        <small>自动续期兜底</small>
      </article>
      <article>
        <span>签发中 / 失败</span>
        <b class:empty={stats.issuing + stats.failed === 0}>
          {formatCount(stats.issuing + stats.failed)}
        </b>
        <small>失败需要查看任务日志</small>
      </article>
    </section>

    <section class="toolbar">
      <input
        type="search"
        placeholder="搜索域名"
        aria-label="搜索域名"
        bind:value={search}
      />
      <div class="filters">
        {#each filterOptions as filter (filter.key)}
          <button
            type="button"
            class:selected={activeFilter === filter.key}
            onclick={() => {
              activeFilter = filter.key;
            }}>{filter.label}</button
          >
        {/each}
      </div>
    </section>

    <section class="card table-card">
      <h2>证书列表</h2>
      <p class="hint">
        共 {stats.total} 张证书 · 证书状态与到期时间由节点每 30 秒上报
      </p>
      <div class="table-wrap">
        <table>
          <thead>
            <tr>
              <th>域名</th><th>状态</th><th>验证方式</th><th>到期时间</th><th
                >部署网站</th
              ><th>操作</th>
            </tr>
          </thead>
          <tbody>
            {#if !loaded && errorMessage === ""}
              <tr><td colspan="6" class="table-empty">正在读取证书数据…</td></tr
              >
            {:else if filtered.length === 0}
              <tr
                ><td colspan="6" class="table-empty">没有符合条件的证书。</td
                ></tr
              >
            {:else}
              {#each filtered as cert (cert.id)}
                {@const state = displayState(cert)}
                <tr>
                  <td>
                    <b>{cert.domain}</b>
                    <small>
                      {#if cert.alt_domains.length > 0}SAN +{cert.alt_domains
                          .length} ·
                      {/if}
                      {keyTypeLabels[cert.key_type] || cert.key_type}
                      · {cert.auto_renew ? "自动续期" : "手动续期"}
                      {#if cert.error}· {cert.error}{/if}
                    </small>
                  </td>
                  <td
                    ><span class="pill {state}"
                      >{stateLabels[state] || cert.status}</span
                    ></td
                  >
                  <td>
                    <b>{cert.validation_mode === "dns" ? "DNS" : "HTTP"}</b>
                    <small>
                      {#if cert.validation_mode === "dns"}
                        {cert.dns_provider || "DNS"}
                        · {cert.dns_mode === "manual" ? "手动 TXT" : "自动"}
                      {:else}
                        {validationLabels[cert.validation_mode] ||
                          cert.validation_mode}
                      {/if}
                    </small>
                  </td>
                  <td>
                    {#if state === "issuing"}
                      <b>#tsk_{cert.task_id?.slice(5, 13) || "…"}</b>
                      <small>任务执行中，完成后自动更新</small>
                    {:else if state === "failed"}
                      <b>{formatDate(cert.updated_at)}</b>
                      <small
                        >失败原因见任务日志{cert.task_id
                          ? ` #${cert.task_id.slice(0, 12)}`
                          : ""}</small
                      >
                    {:else}
                      <b>{formatDateShort(cert.not_after)}</b>
                      <small>
                        剩余 {cert.expires_in_days} 天 · {formatDateShort(
                          cert.issued_at,
                        )} 签发
                      </small>
                    {/if}
                  </td>
                  <td>
                    {#if cert.deployments.length === 0}
                      <b>未部署</b>
                      <small>
                        {#if cert.deploy_website_ids?.length}签发成功后自动部署{:else}可在详情页部署{/if}
                      </small>
                    {:else}
                      {#each cert.deployments as deployment (deployment.website_id)}
                        <b>{deployment.domain}</b>
                        <small>
                          {deployment.status === "applied"
                            ? `已部署 · ${formatDateShort(deployment.deployed_at)}`
                            : "部署中"}
                        </small>
                      {/each}
                    {/if}
                  </td>
                  <td class="actions">
                    <button
                      class="link"
                      type="button"
                      onclick={() => gotoDetail(cert)}>详情 ›</button
                    >
                    {#if state === "issuing"}
                      <button
                        class="link"
                        type="button"
                        disabled={busyCertId === cert.id}
                        onclick={() => void cancelCert(cert)}>取消</button
                      >
                    {:else if state === "failed"}
                      <button
                        class="link"
                        type="button"
                        disabled={busyCertId === cert.id}
                        onclick={() => void retryCert(cert)}>重试</button
                      >
                    {:else if cert.status === "active"}
                      <button
                        class="link"
                        type="button"
                        disabled={busyCertId === cert.id}
                        onclick={() => void renewCert(cert)}>续期</button
                      >
                    {/if}
                    <button
                      class="link danger"
                      type="button"
                      disabled={busyCertId === cert.id}
                      onclick={() => void deleteCert(cert)}>删除</button
                    >
                  </td>
                </tr>
              {/each}
            {/if}
          </tbody>
        </table>
      </div>
    </section>
  {/if}

  <footer>
    Host Hive · 节点控制台 · SSL 证书
    <em
      >证书文件保存在节点 {acme?.home || "~/.acme.sh"}/&lt;域名&gt;[_ecc]/
      目录，控制面板不保存私钥明文。</em
    >
  </footer>
</NodeShell>

{#if issueOpen}
  <div
    class="modal"
    role="dialog"
    aria-modal="true"
    aria-labelledby="issue-title"
  >
    <div class="dialog">
      <button
        class="modal-close"
        type="button"
        aria-label="关闭"
        onclick={() => (issueOpen = false)}>×</button
      >
      <h2 id="issue-title">申请证书</h2>
      <div class="modal-body">
        <label>
          <span>主域名</span>
          <input placeholder="app.example.com" bind:value={formDomain} />
          <small>
            证书的主域名，需要已解析到本节点；同一主域名不能重复申请。泛域名只能使用
            DNS 验证。
          </small>
        </label>
        <label>
          <span>附加域名（SAN）</span>
          <textarea
            rows="2"
            placeholder="www.app.example.com"
            bind:value={formAltDomains}></textarea>
          <small
            >每行一个，最多 100 个；泛域名通常与其根域名放在同一张证书中</small
          >
        </label>

        <fieldset>
          <legend>验证方式</legend>
          <div class="option-row">
            <label class="radio">
              <input
                type="radio"
                name="validation"
                value="http"
                bind:group={formValidation}
                disabled={domainIsWildcard}
              />
              <span>
                <b>HTTP 验证</b>
                <small
                  >通过 /.well-known/acme-challenge/ 校验，需要域名指向本节点且
                  80 端口公网可达</small
                >
              </span>
            </label>
            <label class="radio">
              <input
                type="radio"
                name="validation"
                value="dns"
                bind:group={formValidation}
              />
              <span>
                <b>DNS 验证</b>
                <small
                  >自动写入 TXT 记录，支持泛域名；无需开放 80 端口，需要 DNS API
                  凭据</small
                >
              </span>
            </label>
          </div>
        </fieldset>

        {#if formValidation === "http"}
          <fieldset>
            <legend>校验方式</legend>
            <div class="option-col">
              <label class="radio">
                <input
                  type="radio"
                  name="http-mode"
                  value="http-auto"
                  bind:group={formHTTPMode}
                />
                <span>
                  <b>自动 · 写入站点配置（推荐）</b>
                  <small
                    >在匹配域名的站点 server 块临时写入 challenge
                    location，签发完成后自动移除</small
                  >
                </span>
              </label>
              <label class="radio">
                <input
                  type="radio"
                  name="http-mode"
                  value="webroot"
                  bind:group={formHTTPMode}
                />
                <span>
                  <b>Webroot 目录</b>
                  <small
                    >自定义绝对路径，要求站点已把该路径映射到
                    /.well-known/acme-challenge/</small
                  >
                </span>
              </label>
              <label class="radio">
                <input
                  type="radio"
                  name="http-mode"
                  value="standalone"
                  bind:group={formHTTPMode}
                />
                <span>
                  <b>standalone</b>
                  <small
                    >临时监听 80 端口，Nginx 运行时可能冲突，建议先停止</small
                  >
                </span>
              </label>
            </div>
          </fieldset>

          {#if formHTTPMode === "http-auto"}
            <label>
              <span>写入 challenge 的站点</span>
              <select bind:value={formWebsiteID}>
                <option value="">请选择站点</option>
                {#each httpAutoWebsites as site (site.id)}
                  <option value={site.id}>{site.domain}</option>
                {/each}
              </select>
              <small>只列出已启用且未使用自定义配置文件的站点</small>
            </label>
          {:else if formHTTPMode === "webroot"}
            <label>
              <span>Webroot 目录</span>
              <input
                placeholder="/var/www/acme-challenge"
                bind:value={formWebroot}
              />
              <small>节点上的绝对路径，目录会在签发时自动创建</small>
            </label>
          {/if}

          <div class="preflight">
            <div class="preflight-head">
              <b>签发预检</b>
              <button
                class="ghost small"
                type="button"
                disabled={preflightBusy || !formDomain.trim()}
                onclick={() => void runPreflight()}
                >{preflightBusy ? "检查中…" : "运行预检"}</button
              >
            </div>
            {#if preflight === null}
              <p class="hint">填写域名后运行预检，确认 DNS 解析与 Nginx 状态</p>
            {:else}
              <ul>
                {#each preflight.checks as check (check.name)}
                  <li>
                    <span class="dot {check.status}"></span>
                    <b>{check.name}</b>
                    <small>{check.detail}</small>
                  </li>
                {/each}
              </ul>
            {/if}
          </div>
        {:else}
          <label>
            <span>DNS 服务商</span>
            <select bind:value={formDNSProvider}>
              <option value="">请选择服务商</option>
              {#each providers as provider (provider.id)}
                <option value={provider.id}
                  >{provider.id} · {provider.name}</option
                >
              {/each}
            </select>
            <small>
              常用 dns_ali、dns_dp、dns_cf、dns_he；插件由节点上的 acme.sh
              版本决定，未列出时可选手动 TXT
            </small>
          </label>

          <fieldset>
            <legend>TXT 记录</legend>
            <div class="option-col">
              <label class="radio">
                <input
                  type="radio"
                  name="dns-mode"
                  value="auto"
                  bind:group={formDNSMode}
                />
                <span>
                  <b>自动添加（推荐）</b>
                  <small>用服务商 API 写入 TXT 记录，校验完成后自动删除</small>
                </span>
              </label>
              <label class="radio">
                <input
                  type="radio"
                  name="dns-mode"
                  value="manual"
                  bind:group={formDNSMode}
                />
                <span>
                  <b>手动添加 TXT</b>
                  <small
                    >签发后展示 TXT
                    值，添加并等待生效后在详情页点击「继续签发」，30
                    分钟内未确认则本次签发作废</small
                  >
                </span>
              </label>
            </div>
          </fieldset>

          {#if formDNSMode === "auto" && selectedProvider}
            <div class="credential-box">
              <div class="preflight-head">
                <b>API 凭据</b>
                <label class="check">
                  <input type="checkbox" bind:checked={formUseDirectValues} />
                  <span>直接输入（不保存）</span>
                </label>
              </div>
              {#if formUseDirectValues}
                {#each selectedProvider.fields as field (field.id)}
                  <label>
                    <span>{field.label}</span>
                    <input
                      type={field.secret ? "password" : "text"}
                      bind:value={formCredentialValues[field.id]}
                    />
                  </label>
                {/each}
                <p class="hint">
                  直接输入的凭据只用于本次签发；为了到期自动续期，凭据会写入节点
                  ~/.acme.sh/account.conf
                </p>
              {:else}
                <select bind:value={formCredentialID}>
                  <option value="">请选择已保存的凭据</option>
                  {#each credentials as credential (credential.id)}
                    {#if credential.provider_id === formDNSProvider}
                      <option value={credential.id}>
                        {credential.name || credential.provider_name}
                      </option>
                    {/if}
                  {/each}
                </select>
                <p class="hint">
                  凭据加密保存在控制中心，签发时随任务下发；建议创建只含 DNS
                  解析编辑权限的最小权限密钥。可在「ACME 设置」中管理。
                </p>
              {/if}
            </div>
          {/if}

          <label>
            <span>挑战别名</span>
            <input
              placeholder="_acme-challenge.example.net"
              bind:value={formChallengeAlias}
            />
            <small>主域名区域禁止写 TXT 时使用，留空则与主域名一致</small>
          </label>
        {/if}

        <div class="option-row">
          <label class="radio">
            <span>证书机构</span>
            <select bind:value={formCA}>
              <option value="letsencrypt">Let's Encrypt</option>
              <option value="zerossl">ZeroSSL</option>
            </select>
            <small>选择 ZeroSSL 需要先在「ACME 设置」中配置 EAB</small>
          </label>
          <label class="radio">
            <span>密钥类型</span>
            <select bind:value={formKeyType}>
              <option value="ecc">ECDSA P-256（推荐）</option>
              <option value="rsa">RSA 2048</option>
            </select>
            <small>证书有效期 90 天</small>
          </label>
        </div>

        {#if deployableWebsites.length > 0}
          <fieldset>
            <legend>部署（签发成功后自动部署并启用 HTTPS）</legend>
            {#each deployableWebsites as site (site.id)}
              <label class="check">
                <input
                  type="checkbox"
                  value={site.id}
                  bind:group={formDeployWebsiteIDs}
                  disabled={Boolean(site.custom_config)}
                />
                <span>
                  {site.domain}
                  <small>
                    {site.custom_config
                      ? "使用自定义配置文件 · 需要手工引用证书路径"
                      : "部署写入 ssl_certificate 并监听 443，先 nginx -t，通过后 reload"}
                  </small>
                </span>
              </label>
            {/each}
          </fieldset>
        {/if}

        <label class="check renew-check">
          <input type="checkbox" bind:checked={formAutoRenew} />
          <span>
            启用自动续期（到期前 {formRenewDays} 天，续期成功后自动重新部署）
            <small
              >由节点上的 acme.sh --cron 每天 00:32
              检查执行；关闭后需要在到期前手工续期</small
            >
          </span>
        </label>

        {#if issueError !== ""}
          <p class="inline-error" role="alert">{issueError}</p>
        {/if}
        <p class="hint">
          重复签发受 CA 速率限制：Let's Encrypt 每个注册域名每周 50
          张，同域名重复证书每周 5 张。Agent 节点通过 ssl.issue 任务签发，要求
          Agent 以 root 运行，进度和输出见「任务日志」。
        </p>
      </div>
      <div class="modal-actions">
        <button class="ghost" type="button" onclick={() => (issueOpen = false)}
          >取消</button
        >
        <button
          class="primary"
          type="button"
          disabled={issueBusy || issueInvalidReason !== ""}
          title={issueInvalidReason || undefined}
          onclick={() => void submitIssue()}
          >{issueBusy ? "提交中…" : "开始签发"}</button
        >
      </div>
    </div>
  </div>
{/if}

{#if settingsOpen}
  <div
    class="modal"
    role="dialog"
    aria-modal="true"
    aria-labelledby="settings-title"
  >
    <div class="dialog">
      <button
        class="modal-close"
        type="button"
        aria-label="关闭"
        onclick={() => (settingsOpen = false)}>×</button
      >
      <h2 id="settings-title">ACME 设置</h2>
      <div class="modal-body">
        <label>
          <span>账户邮箱</span>
          <input
            type="email"
            placeholder="admin@example.com"
            bind:value={settingsEmail}
          />
          <small>用于注册 ACME 账户并接收到期通知</small>
        </label>
        <div class="option-row">
          <label>
            <span>证书机构</span>
            <select bind:value={settingsCA}>
              <option value="letsencrypt">Let's Encrypt</option>
              <option value="zerossl">ZeroSSL</option>
            </select>
          </label>
          <label>
            <span>密钥类型</span>
            <select bind:value={settingsKeyType}>
              <option value="ecc">ECDSA P-256</option>
              <option value="rsa">RSA 2048</option>
            </select>
          </label>
        </div>
        <small class="hint"
          >新证书默认使用的 CA 与密钥长度；已有证书不受影响</small
        >
        {#if settingsCA === "zerossl"}
          <label>
            <span>EAB Key ID（选择 ZeroSSL 时必填）</span>
            <input bind:value={settingsEABKid} />
          </label>
          <label>
            <span
              >EAB HMAC Key{setting?.has_eab
                ? "（已保存，留空沿用）"
                : ""}</span
            >
            <input type="password" bind:value={settingsEABHmac} />
            <small>仅 ZeroSSL 需要，在其控制台生成后填入</small>
          </label>
        {/if}
        <fieldset>
          <legend>验证方式（「申请证书」表单的默认值）</legend>
          <div class="option-row">
            <label class="radio">
              <input
                type="radio"
                name="settings-validation"
                value="http"
                bind:group={settingsValidation}
              />
              <span>HTTP 验证</span>
            </label>
            <label class="radio">
              <input
                type="radio"
                name="settings-validation"
                value="dns"
                bind:group={settingsValidation}
              />
              <span>DNS 验证</span>
            </label>
          </div>
          {#if settingsValidation === "http"}
            <label>
              <span>HTTP 校验默认方式</span>
              <select bind:value={settingsHTTPMode}>
                <option value="http-auto">自动 · 写入站点配置</option>
                <option value="webroot">Webroot 目录</option>
                <option value="standalone">standalone</option>
              </select>
            </label>
          {/if}
        </fieldset>
        <label class="check renew-check">
          <input type="checkbox" bind:checked={settingsAutoRenew} />
          <span>
            自动续期
            <small
              >阈值与开关会同步为 acme.sh 的 --days
              参数；关闭自动续期需要删除节点上的 cron 条目</small
            >
          </span>
        </label>
        <label>
          <span>续期阈值（天）</span>
          <input
            type="number"
            min="1"
            max="89"
            bind:value={settingsRenewDays}
          />
          <small>到期前 N 天触发续期，检查由节点上的 cron 每天 00:32 执行</small
          >
        </label>

        <fieldset>
          <legend>DNS 凭据（加密保存在控制中心）</legend>
          {#if credentials.length === 0}
            <p class="hint">
              尚未保存 DNS API 凭据，可在申请证书时直接输入或在此添加
            </p>
          {:else}
            {#each credentials as credential (credential.id)}
              <div class="credential-row">
                <div>
                  <b>{credential.provider_id} · {credential.provider_name}</b>
                  {#each credential.entries as entry (entry.field_id)}
                    <small>{entry.value}</small>
                  {/each}
                  <small class="usage">
                    {credential.used_by > 0
                      ? `${credential.used_by} 张证书`
                      : "未使用"}
                  </small>
                </div>
                <button
                  class="link"
                  type="button"
                  disabled
                  title="凭据编辑即将支持，当前可删除后重新添加">编辑</button
                >
                <button
                  class="link danger"
                  type="button"
                  disabled={credential.used_by > 0}
                  onclick={() => void deleteCredential(credential)}>删除</button
                >
              </div>
            {/each}
          {/if}
          <p class="hint">
            删除前先处理使用中的证书；凭据编辑暂不可用，可删除后重新添加
          </p>
        </fieldset>

        <div class="env-info">
          <b>证书目录</b>
          <code>{acme?.home || "—"}</code>
          <b>acme.sh 版本</b>
          <code>{acme?.version || "—"}</code>
        </div>

        {#if settingsError !== ""}
          <p class="inline-error" role="alert">{settingsError}</p>
        {/if}
        <p class="hint">
          每个节点独立保存一份 ACME 环境；Agent 节点的修改会排队为设置任务下发。
        </p>
      </div>
      <div class="modal-actions">
        <button
          class="ghost"
          type="button"
          onclick={() => (settingsOpen = false)}>取消</button
        >
        <button
          class="primary"
          type="button"
          disabled={settingsBusy}
          onclick={() => void submitSettings()}
          >{settingsBusy ? "保存中…" : "保存设置"}</button
        >
      </div>
    </div>
  </div>
{/if}

<style>
  .primary,
  .refresh,
  .ghost {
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

  .page-heading h1 {
    margin: 0;
    font-size: 26px;
    letter-spacing: -0.7px;
  }

  .subtitle,
  .hint,
  .table-empty {
    color: #82928f;
    font-size: 12px;
  }

  .subtitle {
    margin: 7px 0 0;
  }

  .error,
  .inline-error {
    margin: 0 0 18px;
    padding: 11px 14px;
    border: 1px solid #f0d2cc;
    border-radius: 8px;
    background: #fff1ef;
    color: #a54c3c;
    font-size: 11px;
  }

  .inline-error {
    margin: 12px 0 0;
  }

  .card,
  .stats article {
    border: 1px solid #e8efec;
    border-radius: 13px;
    background: #fff;
    padding: 20px;
    box-shadow: 0 5px 18px rgba(24, 58, 54, 0.04);
  }

  .card h2 {
    margin: 0;
    font-size: 16px;
  }

  .card .hint {
    margin: 7px 0 0;
  }

  .acme-bar {
    margin-bottom: 24px;
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 16px;
  }

  .acme-info > b {
    display: inline-block;
    margin-right: 10px;
    font-size: 14px;
  }

  .acme-info .hint {
    margin: 7px 0 0;
  }

  .acme-actions {
    display: flex;
    gap: 8px;
    flex: none;
  }

  .acme-missing {
    margin-bottom: 24px;
    display: grid;
    grid-template-columns: 280px 1fr;
    gap: 28px;
  }

  .acme-missing .acme-status {
    border-right: 1px solid #ecf1ef;
    padding-right: 24px;
  }

  .install-form {
    display: grid;
    gap: 14px;
    align-content: start;
  }

  .install-actions {
    display: flex;
    gap: 10px;
  }

  .notes {
    margin: 6px 0 0;
    padding-left: 18px;
    color: #82928f;
    font-size: 11px;
    display: grid;
    gap: 6px;
  }

  .stats {
    display: grid;
    grid-template-columns: repeat(4, 1fr);
    gap: 16px;
  }

  .stats span,
  .stats b,
  .stats small {
    display: block;
  }

  .stats span,
  .stats small {
    color: #82928f;
    font-size: 11px;
  }

  .stats b {
    margin: 7px 0;
    font-size: 23px;
  }

  .stats b.empty {
    color: #82928f;
    font-size: 20px;
  }

  .toolbar {
    margin: 24px 0;
    display: flex;
    align-items: center;
    gap: 28px;
  }

  .toolbar input {
    width: 300px;
    padding: 10px 13px;
    border: 0;
    border-radius: 7px;
    background: #f5f8f6;
    color: inherit;
    font: inherit;
    font-size: 12px;
  }

  .filters {
    display: flex;
    gap: 4px;
  }

  .filters button {
    padding: 8px 13px;
    border: 0;
    border-radius: 7px;
    background: transparent;
    color: #82928f;
    cursor: pointer;
  }

  .filters button.selected {
    background: #eaf7f1;
    color: #228365;
    font-weight: 600;
  }

  .table-card {
    margin-bottom: 26px;
  }

  .table-wrap {
    overflow: auto;
  }

  table {
    width: 100%;
    min-width: 920px;
    border-collapse: collapse;
    text-align: left;
    font-size: 11px;
  }

  th {
    padding: 12px 14px;
    border-top: 1px solid #ecf1ef;
    border-bottom: 1px solid #ecf1ef;
    color: #82928f;
    font-weight: 400;
  }

  td {
    padding: 14px;
    border-bottom: 1px solid #ecf1ef;
    vertical-align: top;
  }

  td b,
  td small {
    display: block;
  }

  td small {
    margin-top: 6px;
    color: #82928f;
    font-size: 10px;
  }

  td.actions .link {
    margin-right: 10px;
  }

  .table-empty {
    padding: 28px 14px;
    text-align: center;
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

  .link {
    padding: 0;
    border: 0;
    background: none;
    color: #2f8168;
    font: inherit;
    font-size: 11px;
    cursor: pointer;
  }

  .link:disabled {
    color: #a7b3af;
    cursor: not-allowed;
  }

  .link.danger {
    color: #b4573f;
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

  /* 弹窗 */
  .modal {
    position: fixed;
    inset: 0;
    z-index: 60;
    display: grid;
    place-items: center;
    background: rgba(18, 34, 32, 0.45);
    padding: 20px;
  }

  .dialog {
    position: relative;
    width: min(680px, 100%);
    max-height: 86vh;
    display: flex;
    flex-direction: column;
    border: 1px solid #e1ebe7;
    border-radius: 15px;
    background: #fff;
    box-shadow: 0 24px 70px rgba(12, 40, 36, 0.22);
    overflow: hidden;
  }

  .dialog h2 {
    margin: 0;
    padding: 22px 24px 12px;
    font-size: 18px;
  }

  .modal-close {
    position: absolute;
    top: 14px;
    right: 14px;
    width: 30px;
    height: 30px;
    border: 0;
    border-radius: 8px;
    background: #f1f6f4;
    color: #526662;
    font-size: 16px;
    cursor: pointer;
  }

  .modal-body {
    padding: 4px 24px 18px;
    overflow: auto;
    display: grid;
    gap: 16px;
  }

  .modal-actions {
    display: flex;
    justify-content: flex-end;
    gap: 10px;
    padding: 14px 24px 20px;
    border-top: 1px solid #ecf1ef;
  }

  label {
    display: grid;
    gap: 6px;
    font-size: 12px;
  }

  label > span {
    color: #526662;
    font-weight: 600;
  }

  label small {
    color: #82928f;
    font-weight: 400;
    font-size: 11px;
  }

  label input,
  label select,
  label textarea,
  .credential-box select {
    padding: 10px 12px;
    border: 1px solid #e1ebe7;
    border-radius: 8px;
    background: #f8faf9;
    color: inherit;
    font: inherit;
    font-size: 12px;
  }

  fieldset {
    margin: 0;
    padding: 14px 16px;
    border: 1px solid #e8efec;
    border-radius: 11px;
    display: grid;
    gap: 12px;
  }

  legend {
    padding: 0 6px;
    color: #526662;
    font-size: 12px;
    font-weight: 600;
  }

  .option-row {
    display: grid;
    grid-template-columns: 1fr 1fr;
    gap: 12px;
  }

  .option-col {
    display: grid;
    gap: 10px;
  }

  .radio {
    display: flex;
    align-items: flex-start;
    gap: 10px;
  }

  .radio input {
    margin-top: 3px;
    flex: none;
  }

  .check {
    display: flex;
    align-items: flex-start;
    gap: 10px;
    font-weight: 400;
  }

  .check input {
    margin-top: 3px;
    flex: none;
  }

  .check small {
    display: block;
  }

  .renew-check span {
    font-size: 12px;
  }

  .preflight {
    border: 1px solid #e8efec;
    border-radius: 11px;
    padding: 14px 16px;
    display: grid;
    gap: 10px;
  }

  .preflight-head {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 10px;
  }

  .preflight-head b {
    font-size: 13px;
  }

  .preflight ul {
    margin: 0;
    padding: 0;
    list-style: none;
    display: grid;
    gap: 8px;
  }

  .preflight li {
    display: flex;
    align-items: baseline;
    gap: 8px;
    font-size: 12px;
  }

  .preflight li small {
    color: #82928f;
    font-size: 11px;
  }

  .dot {
    flex: none;
    width: 8px;
    height: 8px;
    border-radius: 50%;
    background: #27b98f;
  }

  .dot.warn {
    background: #e0a54a;
  }

  .dot.fail {
    background: #c96248;
  }

  .credential-box {
    border: 1px solid #e8efec;
    border-radius: 11px;
    padding: 14px 16px;
    display: grid;
    gap: 12px;
  }

  .credential-row {
    display: flex;
    align-items: center;
    gap: 12px;
    padding: 10px 0;
    border-bottom: 1px solid #ecf1ef;
  }

  .credential-row:last-of-type {
    border-bottom: 0;
  }

  .credential-row > div {
    display: grid;
    gap: 4px;
    flex: 1;
  }

  .credential-row small {
    color: #82928f;
    font-size: 11px;
  }

  .credential-row .usage {
    color: #47879a;
  }

  .credential-row .link {
    margin-left: auto;
  }

  .env-info {
    display: grid;
    grid-template-columns: auto 1fr;
    gap: 8px 14px;
    align-items: center;
    padding: 12px 14px;
    border-radius: 11px;
    background: #f5f8f6;
  }

  .env-info b {
    color: #526662;
    font-size: 12px;
  }

  .env-info code {
    font-family: ui-monospace, SFMono-Regular, Consolas, monospace;
    font-size: 11px;
    color: #1c302e;
  }

  :global(html[data-theme="dark"]) .card,
  :global(html[data-theme="dark"]) .stats article,
  :global(html[data-theme="dark"]) .dialog {
    background: #16211e;
    border-color: #364640;
  }

  :global(html[data-theme="dark"]) .modal {
    background: rgba(0, 0, 0, 0.5);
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

  @media (max-width: 900px) {
    .stats {
      grid-template-columns: repeat(2, 1fr);
    }

    .acme-missing {
      grid-template-columns: 1fr;
    }

    .acme-missing .acme-status {
      border-right: 0;
      padding-right: 0;
    }

    .option-row {
      grid-template-columns: 1fr;
    }
  }
</style>

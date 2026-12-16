<script lang="ts">
  import type { SSLCertificate } from "../../types/ssl";

  let {
    cert,
    state,
    stateLabel,
    keyTypeLabel,
    validationLabel,
    busy,
    formatDateShort,
    formatDateTime,
    onDetail,
    onCancel,
    onRetry,
    onRenew,
    onDelete,
  }: {
    cert: SSLCertificate;
    state: string;
    stateLabel: string;
    keyTypeLabel: string;
    validationLabel: string;
    busy: boolean;
    formatDateShort: (value: string | undefined) => string;
    formatDateTime: (value: string | undefined) => string;
    onDetail: (cert: SSLCertificate) => void;
    onCancel: (cert: SSLCertificate) => void;
    onRetry: (cert: SSLCertificate) => void;
    onRenew: (cert: SSLCertificate) => void;
    onDelete: (cert: SSLCertificate) => void;
  } = $props();
</script>

<tr>
  <td>
    <b>{cert.domain}</b>
    <small
      >{#if cert.alt_domains.length > 0}SAN +{cert.alt_domains.length} ·
      {/if}{keyTypeLabel} · {cert.auto_renew
        ? "自动续期"
        : "手动续期"}{#if cert.error}· {cert.error}{/if}</small
    >
  </td>
  <td><span class="pill {state}">{stateLabel || cert.status}</span></td>
  <td>
    <b>{cert.validation_mode === "dns" ? "DNS" : "HTTP"}</b>
    <small
      >{#if cert.validation_mode === "dns"}{cert.dns_provider || "DNS"} · {cert.dns_mode ===
        "manual"
          ? "手动 TXT"
          : "自动"}{:else}{validationLabel}{/if}</small
    >
  </td>
  <td>
    {#if state === "issuing"}
      <b>#tsk_{cert.task_id?.slice(5, 13) || "…"}</b><small
        >任务执行中，完成后自动更新</small
      >
    {:else if state === "failed"}
      <b>{formatDateTime(cert.updated_at)}</b><small
        >失败原因见任务日志{cert.task_id
          ? ` #${cert.task_id.slice(0, 12)}`
          : ""}</small
      >
    {:else}
      <b>{formatDateShort(cert.not_after)}</b><small
        >剩余 {cert.expires_in_days} 天 · {formatDateShort(cert.issued_at)} 签发</small
      >
    {/if}
  </td>
  <td>
    {#if cert.deployments.length === 0}
      <b>未部署</b><small
        >{#if cert.deploy_website_ids?.length}签发成功后自动部署{:else}可在详情页部署{/if}</small
      >
    {:else}
      {#each cert.deployments as deployment (deployment.website_id)}
        <b>{deployment.domain}</b><small
          >{deployment.status === "applied"
            ? `已部署 · ${formatDateShort(deployment.deployed_at)}`
            : "部署中"}</small
        >
      {/each}
    {/if}
  </td>
  <td class="actions">
    <button class="link" type="button" onclick={() => onDetail(cert)}
      >详情 ›</button
    >
    {#if state === "issuing"}
      <button
        class="link"
        type="button"
        disabled={busy}
        onclick={() => onCancel(cert)}>取消</button
      >
    {:else if state === "failed"}
      <button
        class="link"
        type="button"
        disabled={busy}
        onclick={() => onRetry(cert)}>重试</button
      >
    {:else if cert.status === "active"}
      <button
        class="link"
        type="button"
        disabled={busy}
        onclick={() => onRenew(cert)}>续期</button
      >
    {/if}
    <button
      class="link danger"
      type="button"
      disabled={busy}
      onclick={() => onDelete(cert)}>删除</button
    >
  </td>
</tr>

<style>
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
</style>

<script lang="ts">
  import type { AcmeStatus } from "../../types/ssl";

  let {
    acme,
    busy,
    onUpgrade,
    onRenewCheck,
    onSettings,
  }: {
    acme: AcmeStatus;
    busy: string;
    onUpgrade: () => void;
    onRenewCheck: () => void;
    onSettings: () => void;
  } = $props();
</script>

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
      disabled={busy !== ""}
      onclick={onUpgrade}>{busy === "upgrade" ? "升级中…" : "升级"}</button
    >
    <button
      class="ghost"
      type="button"
      disabled={busy !== ""}
      onclick={onRenewCheck}
      >{busy === "renew-check" ? "检查中…" : "续期检查"}</button
    >
    <button class="ghost" type="button" onclick={onSettings}>ACME 设置</button>
  </div>
</section>

<style>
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

  :global(html[data-theme="dark"]) .acme-bar {
    background: #1a2522;
    border-color: #2c3a36;
  }
</style>

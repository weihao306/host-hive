<script lang="ts">
  let {
    error,
    subtitle,
    mountPath = "",
    mountType = "",
    showMountDescription = true,
    used,
    total,
    available,
    usage,
  }: {
    error: string;
    subtitle: string;
    mountPath?: string;
    mountType?: string;
    showMountDescription?: boolean;
    used: string;
    total: string;
    available: string;
    usage: number;
  } = $props();
</script>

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
    <b>{error ? "文件服务不可用" : "文件服务正常"}</b>
    <small
      >{error || subtitle}{showMountDescription && mountPath
        ? ` · 挂载点 ${mountPath}${mountType ? ` (${mountType})` : ""}`
        : ""}</small
    >
  </div>
  {#if total}
    <div class="usage">
      <span class="usage-label">挂载点 {mountPath || "—"}</span>
      <span class="usage-track" aria-hidden="true"
        ><i style={`width:${usage.toFixed(1)}%`}></i></span
      >
      <b>{used} / {total}</b>
      <span class="usage-free">可用 {available}</span>
    </div>
  {/if}
</section>

<style>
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
  :global(html[data-theme="dark"]) .usage-track {
    background: #26332f;
  }
  @media (max-width: 980px) {
    .usage {
      display: none;
    }
  }
</style>

<script lang="ts">
  import { onMount } from "svelte";
  import { getFileTransfer, listFiles, previewFileTransfer, startFileTransfer } from "../../api/files";
  import { ApiError } from "../../api/client";
  import type { FileList, FileTransfer, FileTransferAction, FileTransferConflict, FileTransferInput, FileTransferPreview } from "../../types/files";
  import { formatBytes } from "../../utils/format";
  import PhraseConfirmation from "../ui/PhraseConfirmation.svelte";

  let { nodeId, paths, action, initialDestination = "/", onclose, onchanged }: {
    nodeId: string; paths: string[]; action: FileTransferAction; initialDestination?: string; onclose: () => void; onchanged: (job?: FileTransfer) => void;
  } = $props();
  let destination = $state("");
  let conflict = $state<FileTransferConflict>("keep_both");
  let preview = $state<FileTransferPreview | null>(null);
  let job = $state<FileTransfer | null>(null);
  let error = $state("");
  let busy = $state(false);
  let confirmation = $state("");
  let crossMountConfirmed = $state(false);
  let uncertain = $state(false);
  let listing = $state<FileList | null>(null);
  let browsing = $state(false);
  let alive = true;
  let timer: ReturnType<typeof setTimeout> | undefined;
  const title = $derived(action === "copy" ? "复制到…" : "移动到…");

  function resetPreview() {
    preview = null;
    confirmation = "";
    crossMountConfirmed = false;
    error = "";
  }

  async function browse(path: string) {
    browsing = true;
    listing = null;
    resetPreview();
    destination = path;
    try {
      const result = await listFiles(nodeId, path, true);
      if (!alive) return;
      listing = result;
      destination = result.path;
    } catch (cause) {
      error = cause instanceof Error ? cause.message : "读取目录失败";
    } finally {
      browsing = false;
    }
  }

  async function runPreview() {
    resetPreview();
    busy = true;
    try { preview = await previewFileTransfer(nodeId, { action, paths, destination, conflict }); }
    catch (cause) { error = cause instanceof Error ? cause.message : "预检失败"; }
    finally { busy = false; }
  }
  async function poll() {
    if (!job) return;
    try {
      const result = await getFileTransfer(nodeId, job.id);
      if (!alive) return;
      job = result;
      if (job.status === "running") timer = setTimeout(() => void poll(), 700);
      else { onchanged(job); }
    } catch (cause) {
      if (!alive) return;
      error = `${cause instanceof Error ? cause.message : "状态读取失败"}。操作结果未知，请刷新目录核对，勿自动重试。`;
      uncertain = true; onchanged();
    }
  }
  async function execute() {
    if (!preview || busy || uncertain) return;
    busy = true; error = "";
    const input: FileTransferInput = { action, paths, destination, conflict,
      confirm: preview.requires_confirmation ? confirmation : "",
      cross_mount_confirmed: preview.cross_mount && crossMountConfirmed };
    try {
      const result = await startFileTransfer(nodeId, input);
      if (!alive) return;
      job = result;
      if (result.status === "running") void poll();
      else onchanged(result);
    } catch (cause) {
      if (!alive) return;
      uncertain = !(cause instanceof ApiError) || cause.status === 0 || cause.status >= 500;
      resetPreview();
      error = cause instanceof Error ? cause.message : "操作失败";
      if (uncertain) {
        error += "。操作结果未知，请刷新目录核对。";
        onchanged();
      }
    }
    finally { busy = false; }
  }
  onMount(() => {
    void browse(initialDestination);
    return () => { alive = false; if (timer) clearTimeout(timer); };
  });
</script>

<div class="backdrop" role="presentation" onclick={(e) => { if (e.target === e.currentTarget && !job && !busy) onclose(); }}>
  <div class="modal" role="dialog" aria-modal="true" aria-labelledby="transfer-title" tabindex="-1">
    <header><div><h2 id="transfer-title">{title}</h2><p>{paths.length} 项 · {paths[0]}</p></div><button aria-label="关闭" disabled={busy || (!!job && job.status === "running" && !uncertain)} onclick={onclose}>×</button></header>
    {#if !job}
      <label>目标目录<input bind:value={destination} oninput={() => { listing = null; resetPreview(); }} disabled={busy || browsing || uncertain} spellcheck="false" placeholder="绝对路径" /></label>
      <button class="secondary" disabled={busy || browsing || uncertain || !destination.startsWith("/")} onclick={() => void browse(destination)}>浏览目录</button>
      {#if browsing}<p role="status">正在读取目录…</p>{/if}
      {#if listing}
        <div class="preview" aria-label="可选目录">
          <p>{listing.path}{listing.read_only ? " · 只读" : ""}</p>
          <button disabled={busy || uncertain || !listing.parent || listing.parent === listing.path} onclick={() => void browse(listing?.parent ?? "/")}>上级目录</button>
          {#each listing.entries.filter((entry) => entry.directory) as entry (entry.path)}
            <button disabled={busy || uncertain} onclick={() => void browse(entry.path)}>{entry.name} ›</button>
          {/each}
        </div>
      {/if}
      <fieldset disabled={busy || uncertain} onchange={resetPreview}><legend>同名处理</legend>
        <label><input type="radio" bind:group={conflict} value="keep_both" />保留两者，自动重命名</label>
        <label><input type="radio" bind:group={conflict} value="skip" />跳过</label>
        <label><input type="radio" bind:group={conflict} value="overwrite" />覆盖普通文件，不合并目录</label>
      </fieldset>
      <button class="secondary" disabled={busy || browsing || uncertain || !!listing?.read_only || !destination.startsWith("/")} onclick={() => void runPreview()}>{preview ? "重新预检" : "预检"}</button>
      {#if preview}
        <div class="preview"><b>预检：{preview.items.length} 项 · {preview.items.reduce((n, i) => n + i.entry_count, 0)} 个目录项 · {formatBytes(preview.items.reduce((n, i) => n + i.total_size, 0))}</b>
          {#each preview.items as item}<p>{item.path}{item.target_exists ? " · 目标已存在" : ""}{item.cross_mount ? " · 跨挂载点" : ""}</p>{/each}
          {#if preview.affected_websites?.length || preview.affected_certificates?.length}
            <p class="warning">以下引用仍指向旧路径，移动后需手动更新。</p>
            {#each [...(preview.affected_websites ?? []), ...(preview.affected_certificates ?? [])] as reference}
              <p>{reference.name} · {reference.path}</p>
            {/each}
          {/if}
          {#if preview.cross_mount}<label class="warning"><input type="checkbox" bind:checked={crossMountConfirmed} />跨挂载点将复制后删除来源</label>{/if}
          {#if preview.requires_confirmation}<div class="phrase-confirmation warning"><PhraseConfirmation id="transfer-confirmation" phrase={action === "copy" ? "COPY" : "MOVE"} bind:value={confirmation} label={`敏感路径确认（输入 ${action === "copy" ? "COPY" : "MOVE"}）`} inputClass="transfer-confirmation-input" /></div>{/if}
        </div>
      {/if}
      {#if error}<p class="error" role="alert">{error}</p>{/if}
      <footer><button class="secondary" disabled={busy} onclick={onclose}>{uncertain ? "关闭" : "取消"}</button><button class="primary" disabled={!preview || busy || uncertain || (preview.cross_mount && !crossMountConfirmed) || (preview.requires_confirmation && confirmation !== (action === "copy" ? "COPY" : "MOVE"))} onclick={() => void execute()}>{busy ? "处理中…" : action === "copy" ? "开始复制" : "开始移动"}</button></footer>
    {:else}
      <div class="progress" role="status"><b>{uncertain ? "结果待核对" : job.status === "running" ? "正在处理" : job.status === "done" ? "已完成" : job.completed.length ? "部分失败" : "操作失败"}</b><p>已完成 {job.completed.length} / {job.total} 项 · 已处理 {job.entries_done} / {job.entries_total} 个条目 · {formatBytes(job.bytes)}</p>
        {#if job.skipped.length}<p>跳过 {job.skipped.length} 项</p>{/if}{#if job.failed_path}<p class="error">{job.failed_path}：{job.error}</p>{/if}{#if job.warning}<p class="warning">{job.warning}</p>{/if}
        {#if job.status === "failed" && job.remaining.length}<p>未处理 {job.remaining.length} 项</p>{/if}
      </div>
      {#if error}<p class="error" role="alert">{error}</p>{/if}
      {#if job.status !== "running" || uncertain}<footer><button class="primary" onclick={onclose}>关闭</button></footer>{/if}
    {/if}
  </div>
</div>

<style>
  .backdrop{position:fixed;inset:0;z-index:1000;background:#101a18aa;display:grid;place-items:center;padding:20px}.modal{width:min(720px,100%);max-height:90vh;overflow:auto;background:var(--surface,#fff);color:var(--text,#1c302e);border:1px solid var(--border,#dce5e1);border-radius:10px;padding:22px;box-shadow:0 18px 55px #0003}header,footer{display:flex;align-items:center;justify-content:space-between;gap:12px}header{border-bottom:1px solid var(--border,#dce5e1);padding-bottom:14px;margin-bottom:18px}h2{font-size:20px;margin:0}header p{margin:5px 0 0;color:#667872;font-size:13px;overflow-wrap:anywhere}button{cursor:pointer;border:1px solid #cbd7d2;border-radius:7px;background:white;padding:8px 12px;color:inherit}button:disabled{opacity:.5;cursor:not-allowed}label{display:grid;gap:7px;margin:12px 0;font-size:14px}input:not([type=radio]):not([type=checkbox]){width:100%;box-sizing:border-box;border:1px solid #cbd7d2;border-radius:6px;padding:9px;background:var(--surface,#fff);color:inherit}fieldset{border:1px solid #dce5e1;border-radius:7px;margin:16px 0;padding:8px 12px}fieldset label,.warning input{display:inline-flex;align-items:center;margin:7px 14px 7px 0}.preview,.progress{background:#f4f8f6;border:1px solid #dce5e1;border-radius:7px;padding:12px;margin:14px 0;max-height:250px;overflow:auto}.preview p,.progress p{overflow-wrap:anywhere;font-size:13px;margin:7px 0}.warning{color:#885413}.phrase-confirmation :global(label){display:grid;gap:7px;margin:12px 0;font-size:14px;color:#885413}.phrase-confirmation :global(.transfer-confirmation-input){display:inline-flex;width:100%;align-items:center;margin:7px 14px 7px 0;color:inherit}.error{color:#a12b27}footer{justify-content:flex-end;margin-top:18px}.primary{background:#173e37;color:white;border-color:#173e37}.secondary{background:white}
</style>

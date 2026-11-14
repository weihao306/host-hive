<script lang="ts">
  import { onMount, tick } from "svelte";
  import { deleteFiles, previewFileDelete } from "../../api/files";
  import { ApiError } from "../../api/client";
  import type { FileDeletePreview, FileDeleteResult } from "../../types/files";
  import { formatBytes } from "../../utils/format";

  let {
    nodeId,
    paths,
    onclose,
    onchanged,
  }: {
    nodeId: string;
    paths: string[];
    onclose: () => void;
    onchanged: (result?: FileDeleteResult) => void;
  } = $props();

  let dialog: HTMLDialogElement;
  let confirmationInput = $state<HTMLInputElement>();
  let preview = $state<FileDeletePreview | null>(null);
  let stage = $state<"preview" | "confirm" | "result">("preview");
  let loading = $state(true);
  let deleting = $state(false);
  let error = $state("");
  let confirmation = $state("");
  let acknowledged = $state(false);
  let result = $state<FileDeleteResult | null>(null);

  const directoryCount = $derived(
    preview?.items.filter((item) => item.type === "dir").length ?? 0,
  );
  const fileCount = $derived(
    preview?.items.filter((item) => item.type === "file").length ?? 0,
  );
  const linkCount = $derived(
    preview?.items.filter((item) => item.type === "symlink").length ?? 0,
  );
  const sensitiveCount = $derived(
    preview?.items.filter((item) => item.sensitive).length ?? 0,
  );
  const knownSize = $derived(
    preview?.items.reduce(
      (total, item) => total + (item.type === "dir" ? 0 : item.size),
      0,
    ) ?? 0,
  );
  const canConfirm = $derived(
    acknowledged && confirmation === "DELETE" && !deleting,
  );

  function message(cause: unknown): string {
    return cause instanceof Error ? cause.message : "删除失败，请稍后重试";
  }

  async function loadPreview() {
    loading = true;
    error = "";
    preview = null;
    stage = "preview";
    try {
      preview = await previewFileDelete(nodeId, paths);
    } catch (cause) {
      error = message(cause);
    } finally {
      loading = false;
    }
  }

  async function execute() {
    if (!preview || deleting) return;
    deleting = true;
    error = "";
    try {
      const deleted = await deleteFiles(nodeId, {
        paths,
        confirm: preview.requires_confirmation ? "DELETE" : "",
      });
      onchanged(deleted);
      if (deleted.error || deleted.remaining.length > 0) {
        result = deleted;
        stage = "result";
      } else {
        onclose();
      }
    } catch (cause) {
      const unknownOutcome =
        !(cause instanceof ApiError) ||
        cause.status === 0 ||
        cause.status >= 500;
      error = `${message(cause)}${unknownOutcome ? "。请求结果未知，请刷新目录核对实际状态" : ""}`;
      if (unknownOutcome) onchanged();
    } finally {
      deleting = false;
    }
  }

  async function submit() {
    if (!preview || loading || deleting) return;
    if (stage === "preview" && preview.requires_confirmation) {
      stage = "confirm";
      confirmation = "";
      acknowledged = false;
      error = "";
      await tick();
      confirmationInput?.focus();
      return;
    }
    if (stage === "confirm" && !canConfirm) return;
    await execute();
  }

  function referenceField(field: string): string {
    const labels: Record<string, string> = {
      target: "网站代理目标",
      log_path: "网站访问日志",
      custom_config: "网站自定义配置",
      "ssl.cert_path": "网站 SSL 证书",
      "ssl.key_path": "网站 SSL 私钥",
      webroot: "证书 Webroot",
      cert_dir: "证书目录",
      files: "证书文件",
    };
    return labels[field] || field;
  }

  onMount(() => {
    dialog.showModal();
    void loadPreview();
  });
</script>

<dialog
  bind:this={dialog}
  class="delete-modal"
  aria-labelledby="delete-title"
  oncancel={(event) => {
    event.preventDefault();
    if (!deleting) onclose();
  }}
>
  <header>
    <div>
      <h2 id="delete-title">
        {stage === "result"
          ? "删除未完成"
          : stage === "confirm"
            ? "永久删除"
            : "删除"}
      </h2>
      <span>{paths.length} 项 · 不可恢复</span>
    </div>
    <button
      type="button"
      class="close"
      aria-label="关闭删除弹窗"
      disabled={deleting}
      onclick={onclose}>×</button
    >
  </header>

  {#if stage === "result" && result}
    <div class="body result-body" aria-live="polite">
      <aside class="danger-note">
        <b>✕ 删除在中途停止，已删除的项目不会回滚</b>
        <p>{result.error || "部分路径未能删除。"}</p>
      </aside>
      <section class="result-summary">
        <strong>已永久删除 {result.deleted.length} 项</strong>
        <span>剩余 {result.remaining.length} 项未处理或处理失败</span>
      </section>
      {#if result.deleted.length}
        <section>
          <h3>已删除</h3>
          <ul class="result-list deleted-list">
            {#each result.deleted as path (path)}
              <li class="mono">✓ {path}</li>
            {/each}
          </ul>
        </section>
      {/if}
      {#if result.remaining.length}
        <section>
          <h3>未删除</h3>
          <ul class="result-list remaining-list">
            {#each result.remaining as path (path)}
              <li class:failed={path === result.failed_path} class="mono">
                {path === result.failed_path ? "✕" : "·"}
                {path}{path === result.failed_path ? "（失败项）" : ""}
              </li>
            {/each}
          </ul>
        </section>
      {/if}
      <p class="hint">
        目录已刷新。请检查剩余路径后，再单独重试需要删除的项目。
      </p>
    </div>
    <footer>
      <small>没有事务回滚，也没有生成文件操作记录。</small>
      <button type="button" class="primary" onclick={onclose}>关闭</button>
    </footer>
  {:else}
    <form
      onsubmit={(event) => {
        event.preventDefault();
        void submit();
      }}
    >
      <div class="body">
        {#if loading}
          <p class="state">正在预检路径与关联配置…</p>
        {:else if !preview}
          <div class="error-box" role="alert">
            <b>无法完成删除预检</b>
            <p>{error || "请稍后重试"}</p>
            <button type="button" onclick={() => void loadPreview()}
              >重新预检</button
            >
          </div>
        {:else}
          <aside class="danger-note">
            <b>! 删除为永久删除，不可恢复</b>
            <p>控制中心不保存任何副本，目录内容将被递归删除。</p>
          </aside>

          {#if stage === "confirm"}
            <section class="confirm-section">
              <h3>包含 {sensitiveCount} 项敏感路径</h3>
              <p class="confirm-warning">
                这些路径属于系统关键目录，或被网站、证书配置引用。删除后相关功能可能立即失效。
              </p>
              <label for="delete-confirmation">输入 DELETE 确认</label>
              <input
                id="delete-confirmation"
                class="mono confirmation-input"
                bind:this={confirmationInput}
                bind:value={confirmation}
                disabled={deleting}
                autocomplete="off"
                autocapitalize="characters"
                spellcheck="false"
                placeholder="DELETE"
              />
              <small>必须精确输入大写 DELETE；执行时服务端会再次校验。</small>
              <label class="acknowledge">
                <input
                  type="checkbox"
                  bind:checked={acknowledged}
                  disabled={deleting}
                />
                我已确认这些路径不再需要，且了解删除不可恢复
              </label>
            </section>
          {/if}

          <section class="items-section">
            <div class="section-heading">
              <h3>{stage === "confirm" ? "将执行" : "将删除"}</h3>
              {#if stage === "preview" && sensitiveCount}
                <span>{sensitiveCount} 项命中敏感路径</span>
              {/if}
            </div>
            <p class="item-summary">
              {directoryCount} 个目录 · {fileCount} 个文件{#if linkCount}
                · {linkCount} 个软链接{/if} · 非目录项合计 {formatBytes(
                knownSize,
              )}
            </p>
            <ul class="item-list">
              {#each preview.items as item (item.path)}
                <li class:sensitive={item.sensitive}>
                  <span class="item-icon" aria-hidden="true"
                    >{item.type === "dir"
                      ? "▱"
                      : item.type === "symlink"
                        ? "↗"
                        : "▤"}</span
                  >
                  <div>
                    <b>{item.name}</b>
                    <code>{item.path}</code>
                    {#if item.sensitive_reasons.length}
                      <small>{item.sensitive_reasons.join("；")}</small>
                    {/if}
                  </div>
                  <span class="item-size"
                    >{item.type === "dir"
                      ? "目录"
                      : formatBytes(item.size)}</span
                  >
                </li>
              {/each}
            </ul>
            <small class="hint"
              >目录大小未递归统计；软链接只删除自身，不删除链接目标。</small
            >
          </section>

          {#if preview.affected_websites.length || preview.affected_certificates.length}
            <aside class="reference-note">
              <b>关联影响：配置记录不会自动修改</b>
              {#if preview.affected_websites.length}
                <p>以下网站仍引用待删除路径，代理、日志或证书文件可能失效：</p>
                <ul>
                  {#each preview.affected_websites as reference (`${reference.id}-${reference.field}-${reference.path}`)}
                    <li>
                      <a
                        href={`/nodes/${encodeURIComponent(nodeId)}/websites/${encodeURIComponent(reference.id)}/edit`}
                        >{reference.name}</a
                      >
                      · {referenceField(reference.field)}{reference.path
                        ? ` · ${reference.path}`
                        : ""}
                    </li>
                  {/each}
                </ul>
              {/if}
              {#if preview.affected_certificates.length}
                <p>以下证书仍引用待删除路径：</p>
                <ul>
                  {#each preview.affected_certificates as reference (`${reference.id}-${reference.field}-${reference.path}`)}
                    <li>
                      <a
                        href={`/nodes/${encodeURIComponent(nodeId)}/ssl/${encodeURIComponent(reference.id)}`}
                        >{reference.name}</a
                      >
                      · {referenceField(reference.field)}{reference.path
                        ? ` · ${reference.path}`
                        : ""}
                    </li>
                  {/each}
                </ul>
              {/if}
            </aside>
          {/if}

          <aside class="execution-note">
            <b>逐项执行 · 失败即停止 · 已删除项目不回滚</b>
            <p>最多 64 项，不删除空的上层目录，不生成文件操作记录。</p>
          </aside>
          {#if error}<p class="error" role="alert">{error}</p>{/if}
        {/if}
      </div>

      <footer>
        <small>
          {#if deleting}
            删除进行中，请保持连接；若连接中断，请刷新目录核对结果。
          {:else if stage === "confirm"}
            输入 DELETE 并勾选确认后才能执行。
          {:else if preview?.requires_confirmation}
            下一步需要输入 DELETE 完成二次确认。
          {:else}
            删除成功后自动刷新当前目录。
          {/if}
        </small>
        <div>
          {#if stage === "confirm"}
            <button
              type="button"
              disabled={deleting}
              onclick={() => {
                stage = "preview";
                error = "";
              }}>返回上一步</button
            >
          {:else}
            <button type="button" disabled={deleting} onclick={onclose}
              >取消</button
            >
          {/if}
          <button
            type="submit"
            class="danger"
            disabled={loading ||
              !preview ||
              deleting ||
              (stage === "confirm" && !canConfirm)}
          >
            {deleting
              ? "删除中…"
              : stage === "preview" && preview?.requires_confirmation
                ? "继续确认"
                : "永久删除"}
          </button>
        </div>
      </footer>
    </form>
  {/if}
</dialog>

<style>
  .delete-modal {
    width: min(640px, calc(100vw - 28px));
    max-height: calc(100dvh - 36px);
    margin: auto;
    padding: 0;
    border: 1px solid #d7e2dd;
    border-radius: 12px;
    background: #fff;
    color: #1c302e;
    box-shadow: 0 18px 50px #0004;
  }
  .delete-modal::backdrop {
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
  }
  h2,
  h3,
  p {
    margin: 0;
  }
  h2 {
    font-size: 15px;
  }
  h3 {
    color: #38534c;
    font-size: 12px;
  }
  header span {
    color: #82928f;
    font-size: 11px;
  }
  button,
  input {
    font: inherit;
  }
  button {
    padding: 7px 12px;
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
  button.close {
    padding: 0 3px;
    border: 0;
    font-size: 24px;
  }
  button:focus-visible,
  input:focus-visible {
    outline: 2px solid #27b98f;
    outline-offset: 2px;
  }
  .body {
    max-height: calc(100dvh - 190px);
    padding: 20px 24px;
    overflow-y: auto;
  }
  aside {
    margin-bottom: 18px;
    padding: 12px 16px;
    border-radius: 9px;
    font-size: 11px;
    line-height: 1.6;
  }
  aside p {
    margin-top: 5px;
    font-size: 10px;
  }
  .danger-note {
    border: 1px solid #f0dad7;
    background: #fdf3f2;
    color: #8e4a44;
  }
  .danger-note p {
    color: #b4544a;
  }
  .execution-note {
    border: 1px solid #dceee6;
    background: #f1f8f5;
    color: #385e52;
  }
  .execution-note p {
    color: #228365;
  }
  .reference-note {
    border: 1px solid #ead9b7;
    background: #fff9ed;
    color: #755522;
  }
  .reference-note ul {
    margin: 7px 0;
    padding-left: 18px;
  }
  .reference-note li {
    margin-top: 4px;
    overflow-wrap: anywhere;
  }
  .reference-note a {
    color: #80601f;
    font-weight: 700;
  }
  .section-heading {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 12px;
  }
  .section-heading > span {
    color: #b4544a;
    font-size: 10px;
    font-weight: 600;
  }
  .item-summary,
  .hint,
  small {
    color: #71817c;
    font-size: 10px;
    line-height: 1.5;
  }
  .item-summary {
    margin-top: 5px;
  }
  .item-list,
  .result-list {
    margin: 10px 0;
    padding: 0;
    list-style: none;
  }
  .item-list {
    max-height: 230px;
    overflow-y: auto;
  }
  .item-list > li {
    display: grid;
    grid-template-columns: 22px minmax(0, 1fr) auto;
    align-items: center;
    gap: 8px;
    margin-top: 5px;
    padding: 8px 10px;
    border: 1px solid #e8efec;
    border-radius: 7px;
    background: #fbfdfc;
  }
  .item-list > li.sensitive {
    border-color: #f0dad7;
    background: #fdf3f2;
  }
  .item-list b {
    display: block;
    font-size: 11.5px;
  }
  .item-list code {
    display: block;
    margin-top: 2px;
    color: #71817c;
    font-size: 10px;
    overflow-wrap: anywhere;
  }
  .item-list small {
    display: block;
    margin-top: 4px;
    color: #b4544a;
  }
  .item-icon {
    color: #d89c22;
    font-size: 19px;
  }
  .item-size {
    color: #82928f;
    font-size: 10px;
    white-space: nowrap;
  }
  .hint {
    display: block;
    margin-top: 8px;
  }
  .confirm-section {
    margin-bottom: 20px;
  }
  .confirm-warning {
    margin: 6px 0 16px;
    color: #b4544a;
    font-size: 11px;
    line-height: 1.6;
  }
  .confirm-section > label:not(.acknowledge) {
    display: block;
    margin-bottom: 7px;
    color: #38534c;
    font-size: 12px;
  }
  .confirmation-input {
    width: 100%;
    box-sizing: border-box;
    padding: 9px 12px;
    border: 1px solid #d2ded8;
    border-radius: 8px;
    background: #fafcfa;
    color: inherit;
    font-size: 12px;
    letter-spacing: 1px;
  }
  .confirm-section > small {
    display: block;
    margin-top: 6px;
  }
  .acknowledge {
    display: flex;
    align-items: flex-start;
    gap: 8px;
    margin-top: 16px;
    color: #38534c;
    font-size: 11.5px;
    line-height: 1.5;
  }
  .acknowledge input {
    margin-top: 2px;
    accent-color: #173e37;
  }
  .mono {
    font-family: ui-monospace, SFMono-Regular, Consolas, monospace;
  }
  .state {
    padding: 28px 0;
    color: #71817c;
    text-align: center;
    font-size: 12px;
  }
  .error-box,
  .error {
    color: #b4544a;
    font-size: 11px;
  }
  .error-box p,
  .error {
    margin: 8px 0 12px;
  }
  .result-summary {
    display: flex;
    justify-content: space-between;
    gap: 12px;
    margin-bottom: 18px;
    font-size: 11px;
  }
  .result-summary span {
    color: #82928f;
  }
  .result-list {
    max-height: 150px;
    overflow-y: auto;
    font-size: 10px;
  }
  .result-list li {
    padding: 5px 0;
    overflow-wrap: anywhere;
  }
  .deleted-list li {
    color: #228365;
  }
  .remaining-list li {
    color: #71817c;
  }
  .remaining-list li.failed {
    color: #b4544a;
  }
  footer {
    border-top: 1px solid #e0e9e5;
  }
  footer > small {
    max-width: 330px;
  }
  footer > div {
    display: flex;
    flex-shrink: 0;
    gap: 10px;
  }
  footer button {
    padding: 10px 20px;
    font-size: 12px;
  }
  button.danger {
    border-color: #a94f47;
    background: #a94f47;
    color: #fff6f4;
  }
  button.danger:hover:enabled {
    background: #8e403a;
  }
  button.primary {
    border-color: #173e37;
    background: #173e37;
    color: #f4fffc;
  }
  :global(html[data-theme="dark"]) .delete-modal {
    border-color: #36534a;
    background: #172b28;
    color: #deeee7;
  }
  :global(html[data-theme="dark"])
    .delete-modal
    :is(button, input:not([type="checkbox"])) {
    border-color: #3e5e51;
    background: #203a33;
    color: #d3e5dc;
  }
  :global(html[data-theme="dark"]) .delete-modal :is(header, footer) {
    border-color: #36534a;
  }
  :global(html[data-theme="dark"]) .delete-modal h3,
  :global(html[data-theme="dark"]) .delete-modal .acknowledge,
  :global(html[data-theme="dark"])
    .delete-modal
    .confirm-section
    > label:not(.acknowledge) {
    color: #b5d8c1;
  }
  :global(html[data-theme="dark"]) .delete-modal .item-list > li {
    border-color: #36534a;
    background: #203a33;
  }
  :global(html[data-theme="dark"]) .delete-modal .item-list > li.sensitive,
  :global(html[data-theme="dark"]) .delete-modal .danger-note {
    border-color: #704c48;
    background: #3c2928;
    color: #e4b0aa;
  }
  :global(html[data-theme="dark"]) .delete-modal .execution-note {
    border-color: #365e47;
    background: #203e31;
    color: #b5d8c1;
  }
  :global(html[data-theme="dark"]) .delete-modal .reference-note {
    border-color: #5d4d2d;
    background: #342f22;
    color: #e1c88f;
  }
  :global(html[data-theme="dark"]) .delete-modal button.danger {
    border-color: #a94f47;
    background: #a94f47;
  }
  @media (max-width: 600px) {
    header,
    footer,
    .body {
      padding-right: 16px;
      padding-left: 16px;
    }
    .item-list > li {
      grid-template-columns: 22px minmax(0, 1fr);
    }
    .item-size {
      display: none;
    }
    footer {
      align-items: flex-start;
      flex-direction: column;
    }
    footer > div {
      align-self: flex-end;
    }
  }
</style>

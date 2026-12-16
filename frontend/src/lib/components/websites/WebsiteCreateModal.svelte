<script lang="ts">
  import { createWebsite } from "../../api/websites";
  import type { WebsiteRewrite } from "../../types/website";

  let {
    nodeId,
    nginxLogDir,
    remoteAgent,
    onClose,
    onCreated,
  }: {
    nodeId: string;
    nginxLogDir?: string;
    remoteAgent: boolean;
    onClose: () => void;
    onCreated: () => void | Promise<void>;
  } = $props();

  let formDomain = $state("");
  let formTargetType = $state("url");
  let formTarget = $state("");
  let formProxyHost = $state("$host");
  let formRewrites = $state<WebsiteRewrite[]>([{ from: "", to: "" }]);
  let formNote = $state("");
  let formLogEnabled = $state(false);
  let formLogPath = $state("");
  let formLogPathCustomized = $state(false);
  let formError = $state("");
  let formSubmitting = $state(false);

  const defaultLogPath = $derived.by(() => {
    const dir = nginxLogDir?.replace(/\/+$/, "");
    const domain = formDomain.trim().toLowerCase();
    return dir && domain ? `${dir}/${domain}.log` : "";
  });

  $effect(() => {
    if (formLogEnabled && !formLogPathCustomized) formLogPath = defaultLogPath;
  });

  const logPathPlaceholder = $derived(
    defaultLogPath || "留空默认使用 Nginx 日志目录下的「域名.log」",
  );

  function addRewrite() {
    formRewrites = [...formRewrites, { from: "", to: "" }];
  }

  function removeRewrite(index: number) {
    if (formRewrites.length <= 1) return;
    formRewrites = formRewrites.filter((_, item) => item !== index);
  }

  async function submit(event: SubmitEvent) {
    event.preventDefault();
    formError = "";
    formSubmitting = true;
    try {
      await createWebsite(nodeId, {
        domain: formDomain,
        target_type: formTargetType,
        target: formTarget,
        proxy_host: formProxyHost,
        rewrites: formRewrites
          .map((item) => ({ from: item.from.trim(), to: item.to.trim() }))
          .filter((item) => item.from || item.to),
        note: formNote,
        log_enabled: formLogEnabled,
        log_path: formLogEnabled ? formLogPath.trim() : "",
      });
      onClose();
      await onCreated();
    } catch (error) {
      formError = error instanceof Error ? error.message : "创建网站失败。";
    } finally {
      formSubmitting = false;
    }
  }
</script>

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
        onclick={onClose}>×</button
      >
    </header>
    <form onsubmit={submit}>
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
          <input id="proxy-host" name="proxy_host" bind:value={formProxyHost} />
        </div>
        <div class="form-row">
          <span class="form-label">URL Rewrite</span>
          <div class="rewrite-editor">
            {#each formRewrites as rewrite, index}
              <div class="rewrite-row">
                <input placeholder="/aaa" bind:value={rewrite.from} /><span
                  >→</span
                ><input placeholder="/bbb" bind:value={rewrite.to} />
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
            <label class="log-toggle"
              ><input type="checkbox" bind:checked={formLogEnabled} /><span
                >为该站点单独记录访问日志</span
              ></label
            >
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
              <small
                >默认写入 nginx -V
                日志目录下的「域名.log」，可自定义为其他绝对路径</small
              >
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
        <button type="button" class="secondary-button" onclick={onClose}
          >取消</button
        >
        <button type="submit" class="primary-action" disabled={formSubmitting}
          >确定</button
        >
      </footer>
    </form>
  </div>
</div>

<style>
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
    padding: 8px 11px;
    border: 1px solid #d2ded8;
    border-radius: 7px;
    background: transparent;
    color: #38534c;
    font: inherit;
    font-size: 12px;
    cursor: pointer;
  }
  .primary-action {
    padding: 10px 16px;
    border: 0;
    border-radius: 8px;
    background: #173e37;
    color: #f4fffc;
    font: inherit;
    font-size: 12px;
    font-weight: 600;
    cursor: pointer;
  }
  .primary-action:disabled {
    background: #c3cec9;
    opacity: 0.55;
    cursor: not-allowed;
  }
  .primary-action:hover {
    background: #1d4d44;
  }
  :global(html[data-theme="dark"]) .primary-action:disabled {
    background: #364640;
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
  :global(html[data-theme="dark"]) .form-row > .form-label,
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
  @media (max-width: 560px) {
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

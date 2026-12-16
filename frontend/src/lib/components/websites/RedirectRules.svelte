<script lang="ts">
  import { updateWebsite, websiteInputFrom } from "../../api/websites";
  import type { Website, WebsiteRedirect } from "../../types/website";

  // 重定向分区：路径级重定向规则保存在网站记录里，每次保存都会重新提交整份站点配置。
  // 规则列表始终来自已保存的 site；编辑器草稿是本组件的临时状态。
  let {
    nodeID,
    site,
    onUpdated,
    onNavigate,
    addSignal = 0,
  }: {
    nodeID: string;
    site: Website;
    onUpdated: (site: Website) => void;
    onNavigate: (section: string) => void;
    addSignal?: number;
  } = $props();

  const rules = $derived(site.redirects ?? []);

  // 编辑中的规则先放入草稿字段，保存后立即应用；index 为 -1 表示新增。
  let editorOpen = $state(false);
  let editorIndex = $state(-1);
  let pathDraft = $state("");
  let targetDraft = $state("");
  let code = $state(301);
  let preserveQuery = $state(true);
  let enabled = $state(true);
  let errorMessage = $state("");
  let notice = $state("");
  let saving = $state(false);

  const editorTitle = $derived(
    editorIndex >= 0 ? "编辑重定向规则" : "添加重定向规则",
  );

  // 页面右上角的「添加重定向」按钮通过递增的 addSignal 打开编辑器。
  let handledSignal = 0;
  $effect(() => {
    if (addSignal !== handledSignal) {
      handledSignal = addSignal;
      if (!saving) openEditor(-1);
    }
  });

  function openEditor(index: number) {
    const rule = index >= 0 ? (site.redirects ?? [])[index] : undefined;
    editorIndex = index;
    pathDraft = rule?.path ?? "";
    targetDraft = rule?.target ?? "";
    code = rule?.code ?? 301;
    preserveQuery = rule?.preserve_query ?? true;
    enabled = rule?.enabled ?? true;
    errorMessage = "";
    editorOpen = true;
  }

  function closeEditor() {
    editorOpen = false;
    editorIndex = -1;
    errorMessage = "";
  }

  // 提交前做一次本地校验，减少无效请求；服务端仍会完整校验。
  function validateDraft(): string {
    const path = pathDraft.trim();
    if (!path.startsWith("/")) return "源路径必须以 / 开头。";
    if (path === "/")
      return "根路径 / 由「基础配置」的代理目标决定，不能作为重定向源。";
    const target = targetDraft.trim();
    if (target === "") return "请填写目标地址。";
    if (/[?#\s]/.test(target))
      return "目标地址不能携带查询字符串、锚点或空白；需要参数时勾选「保留 URI 参数」。";
    if (!target.startsWith("/") && !/^https?:\/\//i.test(target))
      return "目标地址应为 http/https 完整地址，或以 / 开头的站内路径。";
    if ((site.proxies ?? []).some((rule) => rule.path === path))
      return `源路径 ${path} 已配置代理规则，同一路径只能生效一种。`;
    const duplicated = rules.some(
      (rule, index) => index !== editorIndex && rule.path === path,
    );
    if (duplicated) return `源路径 ${path} 已存在。`;
    return "";
  }

  async function submitEditor() {
    if (saving) return;
    const message = validateDraft();
    if (message !== "") {
      errorMessage = message;
      return;
    }
    const rule: WebsiteRedirect = {
      path: pathDraft.trim(),
      target: targetDraft.trim(),
      code,
      preserve_query: preserveQuery,
      enabled,
    };
    const next = [...rules];
    if (editorIndex >= 0) next[editorIndex] = rule;
    else next.push(rule);
    if (await saveRedirects(next)) closeEditor();
  }

  async function removeRedirect(index: number) {
    const rule = rules[index];
    if (!rule || saving) return;
    if (!window.confirm(`删除 ${rule.path} 的重定向规则并重新应用配置？`))
      return;
    await saveRedirects(rules.filter((_, item) => item !== index));
  }

  // 保存规则列表：本机节点执行 nginx -t 并 reload，Agent 节点排队 website.apply。
  // 其余字段沿用已保存的网站记录，避免把其他分区未保存的编辑一起提交。
  async function saveRedirects(redirects: WebsiteRedirect[]): Promise<boolean> {
    if (saving) return false;
    errorMessage = "";
    notice = "";
    saving = true;
    try {
      const updated = await updateWebsite(
        nodeID,
        site.id,
        websiteInputFrom(site, undefined, redirects),
      );
      onUpdated(updated);
      notice = updated.task_id
        ? "已排队配置下发任务，Agent 受理后应用。"
        : "规则已通过 nginx -t 校验并应用。";
      return true;
    } catch (error) {
      errorMessage =
        error instanceof Error ? error.message : "保存重定向规则失败。";
      return false;
    } finally {
      saving = false;
    }
  }
</script>

<section class="editor-card redirect-card" aria-label="重定向">
  <header class="card-heading">
    <h2>重定向规则</h2>
    <p>源路径精确匹配，保存后与站点配置一起校验并应用</p>
  </header>

  {#if site.custom_config}
    <p class="custom-config-note" role="note">
      该站点正在使用「配置文件」分区保存的自定义配置；规则会保存到网站记录，
      但在配置文件分区恢复自动生成前不会写入 Nginx。
      <button
        type="button"
        class="link-button"
        onclick={() => onNavigate("config")}>前往配置文件</button
      >
    </p>
  {/if}

  <div class="redirect-list">
    <div class="redirect-row redirect-head">
      <span>状态</span><span>源</span><span>目标 URL</span><span>模式</span
      ><span>参数</span><span>操作</span>
    </div>
    {#each rules as rule, index (index)}
      <div class="redirect-row">
        <span class="redirect-state">
          <i class="state-dot" class:on={rule.enabled} aria-hidden="true"></i>
          {rule.enabled ? "启用" : "停用"}
        </span>
        <span class="mono">{rule.path}</span>
        <span class="mono">{rule.target}</span>
        <span>{rule.code}</span>
        <span>{rule.preserve_query ? "保留" : "丢弃"}</span>
        <span class="redirect-ops">
          <button
            type="button"
            class="link-button"
            disabled={saving}
            onclick={() => openEditor(index)}>设置</button
          >
          <button
            type="button"
            class="danger-link"
            disabled={saving}
            onclick={() => void removeRedirect(index)}>删除</button
          >
        </span>
      </div>
    {/each}
  </div>

  {#if editorOpen}
    <div class="proxy-editor">
      <p class="proxy-editor-title">{editorTitle}</p>
      <div class="proxy-field">
        <label for="redirect-path">源路径</label>
        <input
          id="redirect-path"
          class="mono"
          placeholder="/old"
          maxlength="200"
          bind:value={pathDraft}
        />
      </div>
      <div class="proxy-field">
        <label for="redirect-target">目标地址</label>
        <input
          id="redirect-target"
          class="mono"
          placeholder="https://app.example.com/new 或 /new"
          bind:value={targetDraft}
        />
      </div>
      <div class="proxy-field">
        <label for="redirect-code">模式</label>
        <select id="redirect-code" class="redirect-code" bind:value={code}>
          <option value={301}>301 永久重定向</option>
          <option value={302}>302 临时重定向</option>
        </select>
      </div>
      <div class="proxy-field">
        <span class="redirect-options-label" id="redirect-options">选项</span>
        <div
          class="redirect-checks"
          role="group"
          aria-labelledby="redirect-options"
        >
          <label class="log-toggle">
            <input type="checkbox" bind:checked={preserveQuery} />
            <span>保留 URI 参数</span>
          </label>
          <label class="log-toggle">
            <input type="checkbox" bind:checked={enabled} />
            <span>启用该规则</span>
          </label>
        </div>
      </div>
      <div class="proxy-editor-actions">
        <button
          type="button"
          class="cancel-button"
          disabled={saving}
          onclick={closeEditor}>取消</button
        >
        <button
          type="button"
          class="save-button"
          disabled={saving}
          onclick={() => void submitEditor()}
        >
          {saving ? "正在保存…" : "保存规则"}
        </button>
      </div>
    </div>
  {/if}

  <div class="proxy-hint" role="note">
    <strong>重定向说明</strong>
    <p>
      301 用于永久迁移，302 用于临时跳转；「保留 URI
      参数」会把原始查询字符串带到目标地址。
    </p>
    <p>
      源路径按精确匹配生效；目标支持 http/https 完整地址或以 /
      开头的站内路径。规则应用前执行 nginx -t；失败时保留原配置并显示错误。
    </p>
  </div>

  {#if rules.length === 0}
    <div class="proxy-empty">
      <span>尚未配置重定向规则</span>
      <button
        type="button"
        class="link-button"
        disabled={saving}
        onclick={() => openEditor(-1)}>＋ 添加规则</button
      >
    </div>
  {/if}

  <p class="proxy-status" role="status" hidden={notice === ""}>{notice}</p>
  <p class="form-error" role="alert" hidden={errorMessage === ""}>
    {errorMessage}
  </p>
</section>

<style>
  .editor-card {
    padding: 24px 32px 28px;
    border: 1px solid var(--line);
    border-radius: 12px;
    background: var(--surface, #fff);
    box-shadow: 0 5px 14px rgba(24, 58, 54, 0.04);
  }

  .card-heading {
    padding-bottom: 16px;
    border-bottom: 1px solid var(--line);
  }

  .card-heading h2 {
    margin: 0;
    font-size: 16px;
  }

  .card-heading p {
    margin: 5px 0 0;
    color: var(--muted);
    font-size: 11px;
  }

  .custom-config-note {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: 6px;
    margin: 16px 0 0;
    padding: 10px 12px;
    border: 1px solid #ecdcc2;
    border-radius: 7px;
    background: #fdf7ec;
    color: #806b4c;
    font-size: 11px;
    line-height: 1.6;
  }

  .link-button {
    padding: 0;
    border: 0;
    background: transparent;
    color: #228365;
    font: inherit;
    font-weight: 600;
    text-decoration: underline;
    cursor: pointer;
  }

  .link-button:disabled,
  .danger-link:disabled {
    opacity: 0.55;
    cursor: not-allowed;
  }

  .danger-link {
    border: 0;
    background: none;
    color: #b36d64;
    cursor: pointer;
    font-size: 11px;
  }

  .cancel-button {
    padding: 9px 20px;
    border: 1px solid #d2ded8;
    border-radius: 7px;
    background: var(--surface, #fff);
    color: #526662;
    font-size: 12px;
    text-decoration: none;
  }

  .save-button {
    display: inline-flex;
    align-items: center;
    gap: 8px;
    padding: 9px 20px;
    border: 0;
    border-radius: 7px;
    background: #173e37;
    color: #f4fffc;
    font: inherit;
    font-size: 12px;
    font-weight: 600;
    cursor: pointer;
  }

  .save-button:hover:not(:disabled) {
    background: #1d4d44;
  }

  .save-button:disabled {
    opacity: 0.55;
    cursor: not-allowed;
  }

  .form-error {
    margin: 14px 0 0;
    color: #a54c3c;
    font-size: 12px;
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

  .redirect-card {
    padding: 26px 32px;
  }
  .redirect-list {
    margin-top: 20px;
  }
  .redirect-row {
    display: grid;
    grid-template-columns:
      90px minmax(90px, 0.9fr) minmax(180px, 1.5fr) 56px
      56px 110px;
    align-items: center;
    gap: 14px;
    min-height: 56px;
    padding: 0 14px;
    border-bottom: 1px solid #ecf1ef;
    color: #526963;
    font-size: 12px;
  }
  .redirect-row .mono {
    color: #1c302e;
    font-family: ui-monospace, SFMono-Regular, Consolas, monospace;
    overflow-wrap: anywhere;
  }
  .redirect-head {
    min-height: 44px;
    border: 0;
    border-radius: 7px;
    background: #f4f8f6;
    color: #82928f;
    font-size: 11px;
  }
  .redirect-state {
    display: inline-flex;
    align-items: center;
    gap: 7px;
    white-space: nowrap;
  }
  .state-dot {
    width: 8px;
    height: 8px;
    flex: none;
    border-radius: 50%;
    background: #c6d2ce;
  }
  .state-dot.on {
    background: #27b98f;
  }
  .redirect-ops {
    display: flex;
    align-items: center;
    gap: 12px;
  }
  .redirect-code {
    max-width: 240px;
  }
  .redirect-options-label {
    color: #38534c;
    font-size: 12px;
    font-weight: 600;
  }
  .redirect-checks {
    display: flex;
    flex-wrap: wrap;
    gap: 0 22px;
  }

  /* 规则编辑器与提示块沿用 URL 代理分区的视觉规格；深色外观由页面的 :global 主题覆盖提供。 */
  .proxy-editor {
    margin-top: 20px;
    padding: 18px 20px;
    border: 1px solid #dceee6;
    border-radius: 8px;
    background: #f7fbf9;
  }
  .proxy-editor-title {
    margin: 0 0 14px;
    color: #385e52;
    font-size: 12px;
    font-weight: 600;
  }
  .proxy-field {
    display: grid;
    grid-template-columns: 110px minmax(0, 1fr);
    align-items: center;
    gap: 12px;
    margin-bottom: 12px;
  }
  .proxy-field label {
    color: #38534c;
    font-size: 12px;
    font-weight: 600;
  }
  .proxy-field input,
  .proxy-field select {
    width: 100%;
    padding: 10px 11px;
    border: 1px solid #d2ded8;
    border-radius: 7px;
    background: #fafcfa;
    color: inherit;
    font: inherit;
    font-size: 12px;
  }
  .proxy-field input.mono {
    font-family: ui-monospace, SFMono-Regular, Consolas, monospace;
  }
  .proxy-field input:focus,
  .proxy-field select:focus {
    outline: 1px solid #76a769;
    border-color: #76a769;
  }
  .proxy-editor-actions {
    display: flex;
    justify-content: flex-end;
    gap: 10px;
    margin-top: 16px;
  }
  .proxy-hint {
    margin-top: 20px;
    padding: 14px 18px;
    border: 1px solid #dceee6;
    border-radius: 8px;
    background: #f1f8f5;
  }
  .proxy-hint strong {
    color: #385e52;
    font-size: 12px;
  }
  .proxy-hint p {
    margin: 8px 0 0;
    color: #82928f;
    font-size: 12px;
    line-height: 1.6;
  }
  .proxy-empty {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 12px;
    margin-top: 16px;
    padding: 16px 18px;
    border: 1px solid #e2ebe7;
    border-radius: 8px;
    background: #fafcfa;
    color: #82928f;
    font-size: 12px;
  }
  .proxy-status {
    margin: 16px 0 0;
    color: #228365;
    font-size: 12px;
  }
  @media (max-width: 760px) {
    .redirect-card {
      padding: 18px;
    }
    .redirect-row {
      grid-template-columns: minmax(80px, 0.9fr) minmax(120px, 1.4fr) 110px;
      gap: 6px;
      padding: 8px 10px;
    }
    .redirect-row > :nth-child(1),
    .redirect-row > :nth-child(4),
    .redirect-row > :nth-child(5) {
      display: none;
    }
  }

  :global(html[data-theme="dark"]) .redirect-row {
    border-color: #2c3a36;
    color: #9aaba5;
  }

  :global(html[data-theme="dark"]) .redirect-row .mono {
    color: #e1ece8;
  }

  :global(html[data-theme="dark"]) .redirect-head {
    background: #20352d;
    color: #9aaba5;
  }

  :global(html[data-theme="dark"]) .state-dot {
    background: #3a4a45;
  }

  :global(html[data-theme="dark"]) .state-dot.on {
    background: #27b98f;
  }

  :global(html[data-theme="dark"]) .redirect-options-label {
    color: #c7d5d0;
  }

  :global(html[data-theme="dark"]) .proxy-editor {
    background: #16211e;
    border-color: #315747;
  }

  :global(html[data-theme="dark"]) .proxy-editor-title,
  :global(html[data-theme="dark"]) .proxy-field label {
    color: #c7d5d0;
  }

  :global(html[data-theme="dark"]) .proxy-field input,
  :global(html[data-theme="dark"]) .proxy-field select {
    background: #14201d;
    border-color: #33423d;
    color: #e1ece8;
  }

  :global(html[data-theme="dark"]) .proxy-hint {
    background: #20352d;
    border-color: #315747;
  }

  :global(html[data-theme="dark"]) .proxy-hint strong {
    color: #9ce1c2;
  }

  :global(html[data-theme="dark"]) .proxy-empty {
    background: #1a2522;
    border-color: #33423d;
    color: #9aaba5;
  }

  :global(html[data-theme="dark"]) .proxy-status {
    color: #8ee2c4;
  }
</style>

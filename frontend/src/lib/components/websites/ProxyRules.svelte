<script lang="ts">
  import { updateWebsite, websiteInputFrom } from "../../api/websites";
  import type { Website, WebsiteProxy } from "../../types/website";

  // URL 代理分区：路径级代理规则保存在网站记录里，每次保存都会重新提交整份站点配置。
  // 规则列表始终来自已保存的 site；编辑器草稿是本组件的临时状态。
  // 保存成功后通过 onUpdated 把最新网站记录交还页面（用于失效其他分区的缓存）。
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

  const rules = $derived(site.proxies ?? []);
  // 根路径规则来自基础配置的代理目标；使用自定义配置时展示实际生效地址。
  const rootProxyTarget = $derived(site.effective_target || site.target || "");

  // 编辑中的规则先放入草稿字段，保存后立即应用；index 为 -1 表示新增。
  let editorOpen = $state(false);
  let editorIndex = $state(-1);
  let pathDraft = $state("");
  let targetKind = $state("url");
  let targetDraft = $state("");
  let noteDraft = $state("");
  let errorMessage = $state("");
  let notice = $state("");
  let saving = $state(false);

  const editorTitle = $derived(
    editorIndex >= 0 ? "编辑代理规则" : "添加代理规则",
  );
  const targetPlaceholder = $derived(
    targetKind === "unix" ? "/var/run/app.sock" : "http://127.0.0.1:8081",
  );

  // 页面右上角的「添加反向代理」按钮通过递增的 addSignal 打开编辑器。
  let handledSignal = 0;
  $effect(() => {
    if (addSignal !== handledSignal) {
      handledSignal = addSignal;
      if (!saving) openEditor(-1);
    }
  });

  function openEditor(index: number) {
    const rule = index >= 0 ? (site.proxies ?? [])[index] : undefined;
    editorIndex = index;
    pathDraft = rule?.path ?? "";
    targetKind = rule?.target_type || "url";
    targetDraft = rule?.target ?? "";
    noteDraft = rule?.note ?? "";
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
    if (!path.startsWith("/")) return "代理路径必须以 / 开头。";
    if (path === "/")
      return "根路径 / 由「基础配置」的代理目标决定，不能作为规则路径。";
    if (targetDraft.trim() === "") return "请填写代理目标。";
    const duplicated = rules.some(
      (rule, index) => index !== editorIndex && rule.path === path,
    );
    if (duplicated) return `代理路径 ${path} 已存在。`;
    return "";
  }

  async function submitEditor() {
    if (saving) return;
    const message = validateDraft();
    if (message !== "") {
      errorMessage = message;
      return;
    }
    const rule: WebsiteProxy = {
      path: pathDraft.trim(),
      target_type: targetKind,
      target: targetDraft.trim(),
      note: noteDraft.trim(),
    };
    const next = [...rules];
    if (editorIndex >= 0) next[editorIndex] = rule;
    else next.push(rule);
    if (await saveProxies(next)) closeEditor();
  }

  async function removeProxy(index: number) {
    const rule = rules[index];
    if (!rule || saving) return;
    if (!window.confirm(`删除 ${rule.path} 的代理规则并重新应用配置？`)) return;
    await saveProxies(rules.filter((_, item) => item !== index));
  }

  // 保存规则列表：本机节点执行 nginx -t 并 reload，Agent 节点排队 website.apply。
  // 其余字段沿用已保存的网站记录，避免把其他分区未保存的编辑一起提交。
  async function saveProxies(proxies: WebsiteProxy[]): Promise<boolean> {
    if (saving) return false;
    errorMessage = "";
    notice = "";
    saving = true;
    try {
      const updated = await updateWebsite(
        nodeID,
        site.id,
        websiteInputFrom(site, proxies),
      );
      onUpdated(updated);
      notice = updated.task_id
        ? "已排队配置下发任务，Agent 受理后应用。"
        : "规则已通过 nginx -t 校验并应用。";
      return true;
    } catch (error) {
      errorMessage =
        error instanceof Error ? error.message : "保存代理规则失败。";
      return false;
    } finally {
      saving = false;
    }
  }
</script>

<section class="editor-card proxy-card" aria-label="URL 代理">
  <header class="card-heading">
    <h2>代理规则</h2>
    <p>规则按路径匹配，保存后与站点配置一起校验并应用</p>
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

  <div class="proxy-list">
    <div class="proxy-row proxy-head">
      <span>代理路径</span><span>目标</span><span>备注</span><span>操作</span>
    </div>
    <div class="proxy-row">
      <span class="mono">/</span>
      <span class="mono">{rootProxyTarget || "—"}</span>
      <span>{site.note || "基础配置中的代理目标"}</span>
      <span class="proxy-ops">
        <span class="proxy-badge">基础配置</span>
        <button
          type="button"
          class="link-button"
          onclick={() => onNavigate("basic")}>设置</button
        >
      </span>
    </div>
    {#each rules as rule, index (index)}
      <div class="proxy-row">
        <span class="mono">{rule.path}</span>
        <span class="mono">{rule.target}</span>
        <span>{rule.note || "—"}</span>
        <span class="proxy-ops">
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
            onclick={() => void removeProxy(index)}>删除</button
          >
        </span>
      </div>
    {/each}
  </div>

  {#if editorOpen}
    <div class="proxy-editor">
      <p class="proxy-editor-title">{editorTitle}</p>
      <div class="proxy-field">
        <label for="proxy-path">代理路径</label>
        <input
          id="proxy-path"
          class="mono"
          placeholder="/api/"
          maxlength="200"
          bind:value={pathDraft}
        />
      </div>
      <div class="proxy-field">
        <label for="proxy-target">目标</label>
        <div class="proxy-target-fields">
          <select
            id="proxy-target-type"
            aria-label="代理目标类型"
            bind:value={targetKind}
          >
            <option value="url">URL 地址</option>
            <option value="unix">UNIX Socket</option>
          </select>
          <input
            id="proxy-target"
            class="mono"
            placeholder={targetPlaceholder}
            bind:value={targetDraft}
          />
        </div>
      </div>
      <div class="proxy-field">
        <label for="proxy-note">备注</label>
        <input
          id="proxy-note"
          placeholder="例如 API 服务"
          maxlength="200"
          bind:value={noteDraft}
        />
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
    <strong>路径匹配提示</strong>
    <p>
      路径应以 / 开头；更具体的路径优先匹配。目标支持 HTTP/HTTPS URL 或 UNIX
      Socket。
    </p>
    <p>
      本机将在 nginx -t 通过后 reload；Agent 节点将创建 website.apply 任务。
    </p>
  </div>

  {#if rules.length === 0}
    <div class="proxy-empty">
      <span>尚未配置其他代理路径</span>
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

  .proxy-card {
    padding: 26px 32px;
  }
  .proxy-list {
    margin-top: 20px;
  }
  .proxy-row {
    display: grid;
    grid-template-columns:
      minmax(120px, 220px) minmax(180px, 1.2fr) minmax(120px, 1fr)
      150px;
    align-items: center;
    gap: 14px;
    min-height: 56px;
    padding: 0 14px;
    border-bottom: 1px solid #ecf1ef;
    color: #526963;
    font-size: 12px;
  }
  .proxy-row .mono {
    color: #1c302e;
    font-family: ui-monospace, SFMono-Regular, Consolas, monospace;
    overflow-wrap: anywhere;
  }
  .proxy-head {
    min-height: 44px;
    border: 0;
    border-radius: 7px;
    background: #f4f8f6;
    color: #82928f;
    font-size: 11px;
  }
  .proxy-ops {
    display: flex;
    align-items: center;
    gap: 12px;
  }
  .proxy-badge {
    padding: 3px 8px;
    border-radius: 6px;
    background: #e8efec;
    color: #82928f;
    font-size: 9px;
    white-space: nowrap;
  }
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
  .proxy-target-fields {
    display: grid;
    grid-template-columns: 130px minmax(0, 1fr);
    gap: 8px;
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
    .proxy-card {
      padding: 18px;
    }
    .proxy-row {
      grid-template-columns: minmax(90px, 1fr) 120px;
      gap: 6px;
      padding: 8px 10px;
    }
    .proxy-row > :nth-child(3) {
      display: none;
    }
    .proxy-head > :nth-child(3) {
      display: none;
    }
    .proxy-field {
      grid-template-columns: 1fr;
      gap: 6px;
    }
  }

  :global(html[data-theme="dark"]) .proxy-row {
    border-color: #2c3a36;
    color: #9aaba5;
  }

  :global(html[data-theme="dark"]) .proxy-row .mono {
    color: #e1ece8;
  }

  :global(html[data-theme="dark"]) .proxy-head {
    background: #20352d;
    color: #9aaba5;
  }

  :global(html[data-theme="dark"]) .proxy-badge {
    background: #2c3a36;
    color: #9aaba5;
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

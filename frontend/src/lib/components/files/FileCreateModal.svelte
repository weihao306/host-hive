<script lang="ts">
  import { onMount } from "svelte";
  import { ApiError } from "../../api/client";
  import { createFile, listFiles } from "../../api/files";
  import type {
    FileCreateType,
    FileList,
    FileMutation,
  } from "../../types/files";

  let {
    nodeId,
    path,
    canEdit,
    onclose,
    oncreated,
    onopen,
    onedit,
  }: {
    nodeId: string;
    path: string;
    canEdit: boolean;
    onclose: () => void;
    oncreated: (mutation: FileMutation) => void;
    onopen: (path: string) => void;
    onedit: (path: string) => void;
  } = $props();

  let dialog: HTMLDialogElement;
  let nameInput: HTMLInputElement;
  let kind = $state<FileCreateType>("dir");
  let name = $state("");
  let location = $state("");
  let mode = $state("0755");
  let owner = $state("");
  let parents = $state(true);
  let openAfter = $state(false);
  let target = $state("");
  let relative = $state(true);
  let allowDangling = $state(false);
  let creating = $state(false);
  let error = $state("");
  let nameError = $state("");
  let browsing = $state(false);
  let browserList = $state<FileList | null>(null);
  let browserLoading = $state(false);
  let browserError = $state("");
  let browserSeq = 0;

  const kindLabel = $derived(
    kind === "dir" ? "文件夹" : kind === "file" ? "文件" : "软链接",
  );
  const nameHint = $derived(
    kind === "dir" && parents
      ? "可输入多级相对路径；每段不能为 . 或 ..，且不能超过 255 字节。"
      : "不能包含 / 和 NUL，长度 ≤ 255 字节；以 . 开头的名称视为隐藏文件。",
  );

  function message(cause: unknown): string {
    return cause instanceof Error ? cause.message : "创建失败，请重试";
  }

  function selectKind(next: FileCreateType) {
    if (creating || kind === next) return;
    kind = next;
    mode = next === "dir" ? "0755" : "0644";
    nameError = "";
    error = "";
    if (next === "symlink" || (next === "file" && !canEdit)) openAfter = false;
  }

  function validateName(): string {
    if (!name || name.includes("\0") || name.startsWith("/")) {
      return "名称不能为空、为绝对路径或包含 NUL 字节";
    }
    const nested = kind === "dir" && parents;
    if (!nested && name.includes("/")) return "普通名称不能包含 /";
    const encoder = new TextEncoder();
    for (const part of name.split("/")) {
      if (!part || part === "." || part === "..") {
        return "名称中的路径段不能为空、. 或 ..";
      }
      if (encoder.encode(part).length > 255) {
        return "名称的每个路径段不能超过 255 字节";
      }
    }
    return "";
  }

  async function browse(path: string) {
    const seq = ++browserSeq;
    browsing = true;
    browserLoading = true;
    browserError = "";
    browserList = null;
    try {
      const result = await listFiles(nodeId, path, false);
      if (seq === browserSeq) browserList = result;
    } catch (cause) {
      if (seq === browserSeq) browserError = message(cause);
    } finally {
      if (seq === browserSeq) browserLoading = false;
    }
  }

  async function submit() {
    error = "";
    nameError = validateName();
    if (nameError) return;
    if (!location.trim().startsWith("/")) {
      error = "位置必须是绝对路径";
      return;
    }
    if (kind !== "symlink" && !/^0?[0-7]{3}$/.test(mode)) {
      error = "权限必须为 0000–0777 的三或四位八进制数";
      return;
    }
    if (owner.trim() && !/^[^:]+:[^:]+$/.test(owner.trim())) {
      error = "所有者必须使用 user:group 格式，留空则沿用运行身份";
      return;
    }
    if (kind === "symlink" && (!target || target.includes("\0"))) {
      error = "链接目标不能为空或包含 NUL 字节";
      return;
    }
    creating = true;
    try {
      const mutation = await createFile(nodeId, {
        type: kind,
        path: location.trim(),
        name,
        mode: kind === "symlink" ? "" : mode,
        owner: owner.trim(),
        parents: kind === "dir" && parents,
        target: kind === "symlink" ? target : "",
        relative: kind === "symlink" && relative,
        allow_dangling: kind === "symlink" && allowDangling,
      });
      oncreated(mutation);
      const shouldOpen = openAfter;
      const createdPath = mutation.entry.path;
      onclose();
      if (shouldOpen && kind === "dir") onopen(createdPath);
      if (shouldOpen && kind === "file" && canEdit) onedit(createdPath);
    } catch (cause) {
      if (cause instanceof ApiError && cause.status === 409) {
        nameError = `同目录下已存在「${name}」`;
      } else {
        error = message(cause);
      }
    } finally {
      creating = false;
    }
  }

  onMount(() => {
    location = path;
    dialog.showModal();
    nameInput.focus();
  });
</script>

<dialog
  bind:this={dialog}
  class="create-modal"
  aria-labelledby="create-title"
  oncancel={(event) => {
    event.preventDefault();
    if (!creating) onclose();
  }}
>
  <header>
    <div>
      <h2 id="create-title">新建{kindLabel}</h2>
      <span title={location}>在 {location}</span>
    </div>
    <button
      type="button"
      class="close"
      aria-label="关闭新建"
      disabled={creating}
      onclick={onclose}>×</button
    >
  </header>

  <form
    onsubmit={(event) => {
      event.preventDefault();
      void submit();
    }}
  >
    <div class="tabs" role="tablist" aria-label="新建类型">
      {#each [["dir", "文件夹"], ["file", "文件"], ["symlink", "软链接"]] as [value, label]}
        <button
          type="button"
          role="tab"
          aria-selected={kind === value}
          class:active={kind === value}
          disabled={creating}
          onclick={() => selectKind(value as FileCreateType)}>{label}</button
        >
      {/each}
    </div>

    <div class="body">
      <div class="field name-field">
        <label for="create-name"
          >{kind === "symlink" ? "链接名称" : "名称"}</label
        >
        <div>
          <input
            id="create-name"
            class="mono"
            class:invalid={nameError}
            bind:this={nameInput}
            bind:value={name}
            disabled={creating}
            autocomplete="off"
            spellcheck="false"
            oninput={() => (nameError = "")}
          />
          {#if nameError}<small class="field-error" role="alert"
              >✗ {nameError}</small
            >{:else}<small>{nameHint}</small>{/if}
        </div>
      </div>

      <div class="field">
        <label for="create-location">位置</label>
        <div class="location-input">
          <input
            id="create-location"
            class="mono"
            bind:value={location}
            disabled={creating}
            spellcheck="false"
          />
          <button
            type="button"
            disabled={creating}
            onclick={() => void browse(location.trim())}>浏览…</button
          >
        </div>
      </div>

      {#if browsing}
        <section class="browser" aria-label="选择新建位置">
          <div class="browser-head">
            <b class="mono">{browserList?.path || location}</b>
            <button type="button" onclick={() => (browsing = false)}
              >收起</button
            >
          </div>
          {#if browserError}<p class="field-error" role="alert">
              {browserError}
            </p>{/if}
          {#if browserLoading}
            <p>正在读取目录…</p>
          {:else if browserList}
            <div class="directories">
              {#if browserList.parent}
                <button
                  type="button"
                  onclick={() => void browse(browserList!.parent)}
                  >↑ 上级目录</button
                >
              {/if}
              {#each browserList.entries.filter((entry) => entry.type === "dir" || entry.directory) as entry}
                <button type="button" onclick={() => void browse(entry.path)}
                  >▱ {entry.name}</button
                >
              {:else}
                <small>当前目录没有可进入的子目录</small>
              {/each}
            </div>
            <button
              type="button"
              class="choose"
              disabled={browserList.read_only}
              onclick={() => {
                location = browserList!.path;
                browsing = false;
              }}>选择此目录{browserList.read_only ? "（只读）" : ""}</button
            >
          {/if}
        </section>
      {/if}

      {#if kind === "symlink"}
        <div class="field">
          <label for="create-target">目标</label>
          <div>
            <input
              id="create-target"
              class="mono"
              bind:value={target}
              disabled={creating}
              placeholder="/www/releases/v12"
              spellcheck="false"
            />
            <small>目标及解析后的路径必须位于白名单内。</small>
          </div>
        </div>
        <div class="options indent">
          <label
            ><input
              type="checkbox"
              bind:checked={relative}
              disabled={creating}
            />使用相对路径</label
          >
          <label
            ><input
              type="checkbox"
              bind:checked={allowDangling}
              disabled={creating}
            />目标不存在时仍创建（悬挂链接）</label
          >
        </div>
      {/if}

      <div class="meta-row">
        {#if kind !== "symlink"}
          <div class="field compact">
            <label for="create-mode">权限</label>
            <input
              id="create-mode"
              class="mono"
              bind:value={mode}
              disabled={creating}
              maxlength="4"
              inputmode="numeric"
            />
          </div>
        {/if}
        <div class="field compact">
          <label for="create-owner">所有者</label>
          <div>
            <input
              id="create-owner"
              class="mono"
              bind:value={owner}
              disabled={creating}
              placeholder="root:root（可选）"
              spellcheck="false"
            />
            <small>留空沿用节点运行身份；填写 user:group。</small>
          </div>
        </div>
      </div>

      <div class="options indent">
        {#if kind === "dir"}
          <label
            ><input
              type="checkbox"
              bind:checked={parents}
              disabled={creating}
            />自动创建多级目录（相当于 mkdir -p）</label
          >
        {/if}
        {#if kind !== "symlink"}
          <label
            ><input
              type="checkbox"
              bind:checked={openAfter}
              disabled={creating || (kind === "file" && !canEdit)}
            />创建后立即打开（文件进编辑器，文件夹进入该目录）</label
          >
          {#if kind === "file" && !canEdit}<small
              >Agent 节点的文本编辑尚未支持。</small
            >{/if}
        {/if}
      </div>

      {#if error}<p class="error" role="alert">{error}</p>{/if}

      <aside>
        <b>!&nbsp; 校验与执行</b>
        <p>
          同名项已存在时返回 409，并在名称下方标红提示；父目录不可写返回 403。
        </p>
        <p>
          本机节点由控制中心直接创建；Agent
          节点通过文件通道同步执行，失败原因直接显示在弹窗中。
        </p>
        {#if kind === "symlink"}<p>
            列表保留链接目标；目标不存在时须显式允许悬挂链接。
          </p>{/if}
      </aside>
    </div>

    <footer>
      <small>创建成功后刷新列表，当前目录中的新项高亮 2 秒。</small>
      <div>
        <button type="button" disabled={creating} onclick={onclose}>取消</button
        >
        <button type="submit" class="primary" disabled={creating}
          >{creating ? "创建中…" : "创建"}</button
        >
      </div>
    </footer>
  </form>
</dialog>

<style>
  .create-modal {
    width: min(600px, calc(100vw - 28px));
    max-height: calc(100dvh - 36px);
    margin: auto;
    padding: 0;
    border: 1px solid #d7e2dd;
    border-radius: 12px;
    background: #fff;
    color: #1c302e;
    box-shadow: 0 18px 50px #0004;
  }
  .create-modal::backdrop {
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
    min-width: 0;
  }
  h2 {
    margin: 0;
    font-size: 15px;
    white-space: nowrap;
  }
  header span {
    overflow: hidden;
    color: #82928f;
    font-size: 11px;
    text-overflow: ellipsis;
    white-space: nowrap;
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
  button:hover:enabled {
    background: #eaf7f1;
  }
  button:focus-visible,
  input:focus-visible {
    outline: 2px solid #27b98f;
    outline-offset: 2px;
  }
  button.close {
    padding: 0 3px;
    border: 0;
    font-size: 24px;
  }
  .tabs {
    display: grid;
    grid-template-columns: repeat(3, 1fr);
    gap: 3px;
    margin: 16px 24px 0;
    padding: 3px;
    border-radius: 9px;
    background: #edf2ef;
  }
  .tabs button {
    border: 0;
    background: transparent;
    font-size: 11.5px;
  }
  .tabs button.active {
    background: #fff;
    color: #176d56;
    font-weight: 700;
    box-shadow: 0 1px 3px #173e3712;
  }
  .body {
    max-height: calc(100dvh - 240px);
    padding: 20px 24px;
    overflow-y: auto;
  }
  .field {
    display: grid;
    grid-template-columns: 80px minmax(0, 1fr);
    align-items: start;
    gap: 10px;
    margin-bottom: 18px;
    font-size: 12px;
  }
  .field > label {
    padding-top: 10px;
    color: #38534c;
  }
  .field > div {
    min-width: 0;
  }
  input:not([type="checkbox"]) {
    width: 100%;
    min-width: 0;
    box-sizing: border-box;
    padding: 9px 12px;
    border: 1px solid #d2ded8;
    border-radius: 8px;
    background: #fafcfa;
    color: inherit;
    font-size: 12px;
  }
  input.invalid {
    border-color: #b4544a;
    color: #b4544a;
  }
  input[type="checkbox"] {
    accent-color: #228365;
  }
  .mono {
    font-family: ui-monospace, SFMono-Regular, Consolas, monospace;
  }
  small {
    display: block;
    margin-top: 6px;
    color: #71817c;
    font-size: 10px;
    line-height: 1.5;
  }
  .field-error,
  .error {
    color: #b4544a;
  }
  .location-input {
    display: grid;
    grid-template-columns: minmax(0, 1fr) 100px;
    gap: 8px;
  }
  .browser {
    margin: -6px 0 18px 90px;
    padding: 12px;
    border: 1px solid #d2ded8;
    border-radius: 8px;
    font-size: 12px;
  }
  .browser-head {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 8px;
  }
  .browser-head b {
    overflow-wrap: anywhere;
  }
  .directories {
    display: flex;
    flex-direction: column;
    gap: 4px;
    max-height: 160px;
    margin: 8px 0;
    overflow-y: auto;
  }
  .directories button {
    overflow-wrap: anywhere;
    text-align: left;
  }
  .choose {
    width: 100%;
  }
  .meta-row {
    display: grid;
    grid-template-columns: repeat(2, minmax(0, 1fr));
    gap: 16px;
  }
  .field.compact {
    grid-template-columns: 52px minmax(0, 1fr);
    margin-bottom: 12px;
  }
  .options {
    display: flex;
    flex-direction: column;
    gap: 10px;
    margin-bottom: 16px;
    color: #38534c;
    font-size: 11.5px;
  }
  .options label {
    display: flex;
    align-items: center;
    gap: 7px;
  }
  .options small {
    margin: -4px 0 0 22px;
  }
  .indent {
    padding-left: 90px;
  }
  aside {
    padding: 12px 16px;
    border: 1px solid #dceee6;
    border-radius: 9px;
    background: #f1f8f5;
    color: #385e52;
    font-size: 11px;
  }
  aside p {
    margin: 5px 0 0;
    color: #228365;
    font-size: 10px;
    line-height: 1.6;
  }
  .error {
    margin: 0 0 14px;
    font-size: 11px;
  }
  footer {
    border-top: 1px solid #e0e9e5;
  }
  footer > small {
    max-width: 330px;
    margin: 0;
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
  button.primary {
    border-color: #173e37;
    background: #173e37;
    color: #f4fffc;
  }
  button.primary:hover:enabled {
    background: #24574d;
  }
  :global(html[data-theme="dark"]) .create-modal {
    border-color: #36534a;
    background: #172b28;
    color: #deeee7;
  }
  :global(html[data-theme="dark"])
    .create-modal
    :is(button, input:not([type="checkbox"]), .browser) {
    border-color: #3e5e51;
    background: #203a33;
    color: #d3e5dc;
  }
  :global(html[data-theme="dark"]) .create-modal .tabs {
    background: #203a33;
  }
  :global(html[data-theme="dark"]) .create-modal .tabs button.active {
    background: #2b4b40;
    color: #9be4ca;
  }
  :global(html[data-theme="dark"]) .create-modal :is(header, footer) {
    border-color: #36534a;
  }
  :global(html[data-theme="dark"]) .create-modal aside {
    border-color: #365e47;
    background: #203e31;
    color: #b5d8c1;
  }
  :global(html[data-theme="dark"]) .create-modal .primary {
    background: #28684f;
  }
  @media (max-width: 600px) {
    header,
    footer,
    .body {
      padding-right: 16px;
      padding-left: 16px;
    }
    .tabs {
      margin-right: 16px;
      margin-left: 16px;
    }
    .field,
    .field.compact {
      grid-template-columns: 1fr;
      gap: 6px;
    }
    .field > label {
      padding-top: 0;
    }
    .meta-row {
      grid-template-columns: 1fr;
      gap: 0;
    }
    .browser,
    .indent {
      margin-left: 0;
      padding-left: 0;
    }
    .browser {
      padding: 12px;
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

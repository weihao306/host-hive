<script lang="ts">
  import { onMount } from "svelte";
  import { updateFilePermissions } from "../../api/files";
  import type { FileEntry, FilePermissionsResult } from "../../types/files";

  let {
    nodeId,
    entry,
    onclose,
    onsaved,
  }: {
    nodeId: string;
    entry: FileEntry;
    onclose: () => void;
    onsaved: (result: FilePermissionsResult) => void;
  } = $props();

  let dialog: HTMLDialogElement;
  let ownerInput: HTMLInputElement;
  let owner = $state("");
  let group = $state("");
  let mode = $state("");
  let recursive = $state(false);
  let saving = $state(false);
  let error = $state("");
  let modeError = $state("");

  const isDir = $derived(entry.type === "dir");

  function modeToRwx(value: string): string {
    if (!/^0?[0-7]{3}$/.test(value)) return "—";
    const letters = (bits: number) =>
      (bits & 4 ? "r" : "-") + (bits & 2 ? "w" : "-") + (bits & 1 ? "x" : "-");
    return value
      .slice(-3)
      .split("")
      .map((digit) => letters(parseInt(digit, 8)))
      .join("");
  }

  const modePreview = $derived(mode.trim() ? modeToRwx(mode.trim()) : "—");

  function message(cause: unknown): string {
    return cause instanceof Error
      ? cause.message
      : "权限与属主修改失败，请重试";
  }

  async function submit() {
    if (saving) return;
    error = "";
    // 与当前值相同的字段视为未修改，提交空字符串。
    const nextMode = mode.trim() === entry.mode ? "" : mode.trim();
    const nextOwner = owner.trim() === entry.owner ? "" : owner.trim();
    const nextGroup = group.trim() === entry.group ? "" : group.trim();
    modeError =
      nextMode && !/^0?[0-7]{3}$/.test(nextMode)
        ? "权限必须为 0000–0777 的三或四位八进制数"
        : "";
    if (modeError) return;
    if (!nextMode && !nextOwner && !nextGroup) {
      error = "没有需要修改的项";
      return;
    }
    saving = true;
    try {
      const result = await updateFilePermissions(nodeId, {
        path: entry.path,
        mode: nextMode,
        owner: nextOwner,
        group: nextGroup,
        recursive: isDir && recursive,
      });
      onsaved(result);
      onclose();
    } catch (cause) {
      error = message(cause);
    } finally {
      saving = false;
    }
  }

  onMount(() => {
    // 与 FileCreateModal 一致：挂载时从行条目预填当前值，留空提交即不修改。
    owner = entry.owner;
    group = entry.group;
    mode = entry.mode;
    dialog.showModal();
    ownerInput.focus();
  });
</script>

<dialog
  bind:this={dialog}
  class="permissions-modal"
  aria-labelledby="permissions-title"
  oncancel={(event) => {
    event.preventDefault();
    if (!saving) onclose();
  }}
>
  <header>
    <div>
      <h2 id="permissions-title">权限与属主</h2>
      <span title={entry.path}>{entry.path}</span>
    </div>
    <button
      type="button"
      class="close"
      aria-label="关闭权限与属主"
      disabled={saving}
      onclick={onclose}>×</button
    >
  </header>

  <form
    onsubmit={(event) => {
      event.preventDefault();
      void submit();
    }}
  >
    <div class="body">
      {#if error}<p class="error" role="alert">{error}</p>{/if}

      <div class="meta-row">
        <div class="field">
          <label for="perm-owner">所有者</label>
          <div>
            <input
              id="perm-owner"
              class="mono"
              bind:this={ownerInput}
              bind:value={owner}
              disabled={saving}
              placeholder="用户名或数字 ID"
              autocomplete="off"
              spellcheck="false"
              oninput={() => (error = "")}
            />
            <small>留空则不修改。</small>
          </div>
        </div>
        <div class="field">
          <label for="perm-group">所属组</label>
          <div>
            <input
              id="perm-group"
              class="mono"
              bind:value={group}
              disabled={saving}
              placeholder="组名或数字 ID"
              autocomplete="off"
              spellcheck="false"
              oninput={() => (error = "")}
            />
            <small>留空则不修改。</small>
          </div>
        </div>
      </div>

      <div class="field">
        <label for="perm-mode">权限（八进制）</label>
        <div class="mode-input">
          <input
            id="perm-mode"
            class="mono"
            class:invalid={modeError}
            bind:value={mode}
            disabled={saving}
            maxlength="4"
            inputmode="numeric"
            spellcheck="false"
            oninput={() => (modeError = "")}
          />
          <span class="mode-preview mono" aria-hidden="true">{modePreview}</span>
        </div>
        {#if modeError}<small class="field-error" role="alert"
            >✗ {modeError}</small
          >{:else}<small
            >0000–0777 的三或四位八进制数；留空则不修改。</small
          >{/if}
      </div>

      {#if isDir}
        <label class="recursive">
          <input
            type="checkbox"
            bind:checked={recursive}
            disabled={saving}
          />
          <span>
            <b>递归应用到子目录</b>
            <small
              >默认仅修改所选目录；勾选后也修改各级子目录，不修改其中的文件，不跟随软链接。</small
            >
          </span>
        </label>
      {/if}
    </div>

    <footer>
      <small>应用后刷新列表，该条目高亮 2 秒。</small>
      <div>
        <button type="button" disabled={saving} onclick={onclose}>取消</button>
        <button type="submit" class="primary" disabled={saving}
          >{saving ? "应用中…" : "应用更改"}</button
        >
      </div>
    </footer>
  </form>
</dialog>

<style>
  .permissions-modal {
    width: min(500px, calc(100vw - 28px));
    max-height: calc(100dvh - 36px);
    margin: auto;
    padding: 0;
    border: 1px solid #d7e2dd;
    border-radius: 12px;
    background: #fff;
    color: #1c302e;
    box-shadow: 0 18px 50px #0004;
  }
  .permissions-modal::backdrop {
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
    flex-direction: column;
    gap: 4px;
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
  .body {
    max-height: calc(100dvh - 220px);
    padding: 20px 24px;
    overflow-y: auto;
  }
  .meta-row {
    display: grid;
    grid-template-columns: repeat(2, minmax(0, 1fr));
    gap: 16px;
  }
  .field {
    display: grid;
    grid-template-columns: 64px minmax(0, 1fr);
    align-items: start;
    gap: 8px;
    margin-bottom: 16px;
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
  .mode-input {
    display: grid;
    grid-template-columns: minmax(0, 1fr) auto;
    gap: 10px;
    align-items: center;
  }
  .mode-preview {
    min-width: 92px;
    padding-right: 4px;
    color: #71817c;
    font-size: 12px;
    text-align: right;
  }
  .recursive {
    display: flex;
    align-items: flex-start;
    gap: 10px;
    margin-bottom: 16px;
    padding: 12px 14px;
    border: 1px solid #dceee6;
    border-radius: 8px;
    background: #f1f8f5;
    color: #38534c;
    font-size: 11.5px;
    cursor: pointer;
  }
  .recursive input {
    flex: none;
    margin-top: 2px;
  }
  .recursive b {
    font-weight: 600;
  }
  .recursive small {
    margin-top: 3px;
  }
  .field-error,
  .error {
    color: #b4544a;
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
  :global(html[data-theme="dark"]) .permissions-modal {
    border-color: #36534a;
    background: #172b28;
    color: #deeee7;
  }
  :global(html[data-theme="dark"])
    .permissions-modal
    :is(button, input:not([type="checkbox"])) {
    border-color: #3e5e51;
    background: #203a33;
    color: #d3e5dc;
  }
  :global(html[data-theme="dark"]) .permissions-modal :is(header, footer) {
    border-color: #36534a;
  }
  :global(html[data-theme="dark"]) .permissions-modal .recursive {
    border-color: #365e47;
    background: #203e31;
    color: #b5d8c1;
  }
  :global(html[data-theme="dark"]) .permissions-modal .primary {
    background: #28684f;
  }
  @media (max-width: 600px) {
    header,
    footer,
    .body {
      padding-right: 16px;
      padding-left: 16px;
    }
    .field {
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
    footer {
      align-items: flex-start;
      flex-direction: column;
    }
    footer > div {
      align-self: flex-end;
    }
  }
</style>

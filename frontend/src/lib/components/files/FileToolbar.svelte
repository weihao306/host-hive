<script lang="ts">
  let {
    query = $bindable(),
    showHidden = $bindable(),
    note,
    onHiddenChange,
  }: {
    query: string;
    showHidden: boolean;
    note: string;
    onHiddenChange: () => void;
  } = $props();
</script>

<section class="toolbar card">
  <label class="search-box">
    <svg
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      stroke-width="1.5"
      stroke-linecap="round"
    >
      <circle cx="11" cy="11" r="6" /><path d="m16 16 4 4" />
    </svg>
    <input
      bind:value={query}
      placeholder="搜索当前目录中的名称"
      aria-label="搜索当前目录中的名称"
    />
  </label>
  <label class="check">
    <input
      type="checkbox"
      bind:checked={showHidden}
      onchange={onHiddenChange}
    />
    显示隐藏文件
  </label>
  <span class="toolbar-note">{note}</span>
</section>

<style>
  .toolbar {
    display: flex;
    align-items: center;
    gap: 16px;
    padding: 11px 16px;
    margin-bottom: 14px;
  }
  .search-box {
    flex: 0 1 340px;
    display: flex;
    align-items: center;
    gap: 8px;
    height: 34px;
    padding: 0 12px;
    border-radius: 8px;
    background: #f5f8f6;
    color: #9aa9a5;
  }
  .search-box svg {
    width: 16px;
    height: 16px;
    flex: none;
  }
  .search-box input {
    width: 100%;
    border: 0;
    background: none;
    font: inherit;
    font-size: 11px;
    color: inherit;
    outline: none;
  }
  .check {
    display: flex;
    align-items: center;
    gap: 7px;
    font-size: 10px;
    color: #526662;
    cursor: pointer;
  }
  .check input {
    accent-color: #173e37;
  }
  .toolbar-note {
    margin-left: auto;
    color: var(--muted);
    font-size: 10px;
  }
  :global(html[data-theme="dark"]) .search-box {
    background: #202d29;
    border-color: #364640;
    color: #d1ded9;
  }
  @media (max-width: 980px) {
    .toolbar-note {
      display: none;
    }
  }
</style>

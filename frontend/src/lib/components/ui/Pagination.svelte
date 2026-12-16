<script lang="ts">
  let {
    page,
    pageCount,
    total,
    pageSize,
    onPage,
    showJump = false,
    start = (page - 1) * pageSize + 1,
    end = Math.min(total, page * pageSize),
    numbered = false,
    pageNumbers = [],
  }: {
    page: number;
    pageCount: number;
    total: number;
    pageSize: number;
    onPage: (page: number) => void;
    showJump?: boolean;
    start?: number;
    end?: number;
    numbered?: boolean;
    pageNumbers?: number[];
  } = $props();

  let pageInput = $state("1");
  $effect(() => {
    pageInput = String(page + 1);
  });

  function jump() {
    const value = Number.parseInt(pageInput, 10);
    if (Number.isFinite(value))
      onPage(Math.min(pageCount - 1, Math.max(0, value - 1)));
    else pageInput = String(page + 1);
  }
</script>

{#if numbered || total > pageSize}
  <nav class="pagination" class:numbered aria-label="分页">
    {#if numbered}<span
        >共 {total} 条匹配记录 · 每页 {pageSize} 条 · 第 {start}–{end} 条，共 {pageCount}
        页</span
      >{:else}<span>第 {page + 1}/{pageCount} 页 · 共 {total} 条</span>{/if}
    <button
      type="button"
      onclick={() => onPage(page - 1)}
      disabled={numbered ? page <= 1 : page === 0}
      aria-label="上一页">‹</button
    >
    {#if numbered}
      {#each pageNumbers as number (number)}<button
          type="button"
          class:current={number === page}
          disabled={number === page}
          onclick={() => onPage(number)}>{number}</button
        >{/each}
    {:else if showJump}
      <form
        class="page-jump"
        onsubmit={(event) => {
          event.preventDefault();
          jump();
        }}
      >
        <label for="page-number">跳至</label>
        <input
          id="page-number"
          type="number"
          min="1"
          max={pageCount}
          bind:value={pageInput}
          aria-label="跳转到页码"
        />
        <button type="submit">跳转</button>
      </form>
    {/if}
    <button
      type="button"
      onclick={() => onPage(page + 1)}
      disabled={numbered ? page >= pageCount : page >= pageCount - 1}
      aria-label="下一页">›</button
    >
  </nav>
{/if}

<style>
  .pagination {
    display: flex;
    align-items: center;
    justify-content: flex-end;
    gap: 6px;
    margin-top: 14px;
    padding-top: 12px;
    border-top: 1px solid #ecf1ef;
    color: #82928f;
  }
  .pagination:not(.numbered) {
    margin-top: 14px;
    padding-top: 12px;
    border-top: 1px solid #ecf1ef;
    font-size: 10px;
  }
  .pagination.numbered {
    margin-top: 14px;
    padding-top: 12px;
    border-top: 1px solid #ecf1ef;
    font-size: 11px;
  }
  .pagination > button,
  .page-jump button {
    min-width: 28px;
    height: 28px;
    border: 1px solid #e1ebe7;
    border-radius: 5px;
    background: transparent;
    color: #526662;
    font-size: 14px;
    cursor: pointer;
  }
  .page-jump button {
    padding: 0 8px;
    font-size: 11px;
  }
  .pagination button:disabled {
    opacity: 0.4;
    cursor: not-allowed;
  }
  .page-jump {
    display: flex;
    align-items: center;
    gap: 5px;
  }
  .page-jump input {
    width: 48px;
    height: 28px;
    border: 1px solid #e1ebe7;
    border-radius: 5px;
    padding: 0 5px;
    background: #f8faf9;
    color: inherit;
    font: inherit;
    text-align: center;
  }
  .pagination.numbered > span {
    margin-right: 6px;
  }
  .pagination:not(.numbered) > span {
    margin-right: 6px;
  }
  .pagination.numbered button {
    font-size: 13px;
  }
  .pagination.numbered button.current {
    background: #eaf7f1;
    border-color: #cbe7dc;
    color: #228365;
    font-weight: 700;
  }
  :global(html[data-theme="dark"]) .pagination {
    border-top-color: #2c3a36;
  }
  :global(html[data-theme="dark"]) .pagination button,
  :global(html[data-theme="dark"]) .page-jump input {
    border-color: #364640;
    background: #202d29;
    color: #a3b4ae;
  }
  :global(html[data-theme="dark"]) .pagination.numbered button:not(.current) {
    background: transparent;
    color: #c6d5cf;
  }
  :global(html[data-theme="dark"]) .pagination.numbered button.current {
    background: #234b3e;
    border-color: #38604f;
    color: #8ee2c4;
  }
  @media (max-width: 560px) {
    .pagination {
      flex-wrap: wrap;
    }
    .pagination > span {
      flex-basis: 100%;
      text-align: right;
    }
    .page-jump label {
      display: none;
    }
  }
</style>

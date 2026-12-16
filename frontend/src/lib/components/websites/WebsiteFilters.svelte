<script lang="ts">
  import { formatCount } from "../../utils/format";
  type Filter = "all" | "enabled" | "disabled" | "error";

  let {
    search = $bindable(),
    activeFilter = $bindable(),
    filterOptions,
    counts,
  }: {
    search: string;
    activeFilter: Filter;
    filterOptions: Array<{ key: Filter; label: string }>;
    counts: Record<Filter, number>;
  } = $props();
</script>

<div class="website-toolbar">
  <input
    type="search"
    placeholder="搜索域名或代理目标"
    aria-label="搜索域名或代理目标"
    bind:value={search}
  />
  <div class="website-filters">
    {#each filterOptions as option (option.key)}
      <button
        type="button"
        class:selected={activeFilter === option.key}
        onclick={() => (activeFilter = option.key)}
      >
        {option.label} <b>{formatCount(counts[option.key])}</b>
      </button>
    {/each}
  </div>
</div>

<style>
  .website-toolbar {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 20px;
    margin-top: 22px;
    padding: 14px 18px;
    border: 1px solid var(--line);
    border-radius: 11px;
    background: var(--surface, #fff);
  }

  .website-toolbar input {
    width: 330px;
    padding: 10px 12px;
    border: 0;
    border-radius: 7px;
    background: var(--page, #f5f8f6);
    color: inherit;
    font: inherit;
    font-size: 12px;
  }

  .website-filters {
    display: flex;
    gap: 8px;
  }

  .website-filters button {
    padding: 8px 11px;
    border: 0;
    border-radius: 7px;
    background: transparent;
    color: var(--muted);
    font: inherit;
    font-size: 12px;
    cursor: pointer;
  }

  .website-filters button.selected {
    background: #eaf7f1;
    color: #228365;
    font-weight: 600;
  }

  :global(html[data-theme="dark"]) .website-toolbar {
    background: #1a2522;
    border-color: #2c3a36;
  }

  :global(html[data-theme="dark"]) .website-toolbar input {
    background: #14201d;
    color: #e1ece8;
  }

  :global(html[data-theme="dark"]) .website-filters button.selected {
    background: #234b3e;
    color: #8ee2c4;
  }

  @media (max-width: 760px) {
    .website-toolbar {
      align-items: stretch;
      flex-direction: column;
    }

    .website-toolbar input {
      width: 100%;
    }

    .website-filters {
      overflow: auto;
    }
  }
</style>

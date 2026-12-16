<script lang="ts">
  type Filter = "all" | "valid" | "expiring" | "issuing" | "failed";

  let {
    search = $bindable(),
    activeFilter = $bindable(),
    filterOptions,
  }: {
    search: string;
    activeFilter: Filter;
    filterOptions: Array<{ key: Filter; label: string }>;
  } = $props();
</script>

<section class="certificate-toolbar">
  <input
    type="search"
    placeholder="搜索域名"
    aria-label="搜索域名"
    bind:value={search}
  />
  <div class="certificate-filters">
    {#each filterOptions as filter (filter.key)}
      <button
        type="button"
        class:selected={activeFilter === filter.key}
        onclick={() => (activeFilter = filter.key)}
      >
        {filter.label}
      </button>
    {/each}
  </div>
</section>

<style>
  .certificate-toolbar {
    margin: 24px 0;
    display: flex;
    align-items: center;
    gap: 28px;
  }
  .certificate-toolbar input {
    width: 300px;
    padding: 10px 13px;
    border: 0;
    border-radius: 7px;
    background: #f5f8f6;
    color: inherit;
    font: inherit;
    font-size: 12px;
  }
  .certificate-filters {
    display: flex;
    gap: 4px;
  }
  .certificate-filters button {
    padding: 8px 13px;
    border: 0;
    border-radius: 7px;
    background: transparent;
    color: #82928f;
    cursor: pointer;
  }
  .certificate-filters button.selected {
    background: #eaf7f1;
    color: #228365;
    font-weight: 600;
  }
</style>

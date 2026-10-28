<script lang="ts">
  import type { BreadcrumbItem } from "./types";

  let { items }: { items: BreadcrumbItem[] } = $props();
</script>

<div class="breadcrumb">
  {#each items as item, index (index)}
    {#if index > 0}
      <span class="separator">›</span>
    {/if}
    {#if index === items.length - 1}
      <b>{item.label}</b>
    {:else if item.href}
      <a href={item.href}>{item.label}</a>
    {:else}
      {item.label}
    {/if}
  {/each}
</div>

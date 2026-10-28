<script lang="ts">
  import type { Snippet } from "svelte";
  import Breadcrumb from "./Breadcrumb.svelte";
  import ThemeControl from "./ThemeControl.svelte";
  import type { BreadcrumbItem } from "./types";

  let { items, extra }: { items: BreadcrumbItem[]; extra?: Snippet } = $props();
</script>

<header class="topbar">
  <Breadcrumb {items} />
  {@render extra?.()}
  <ThemeControl />
</header>

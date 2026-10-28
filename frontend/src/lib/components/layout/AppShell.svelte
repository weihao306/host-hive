<script lang="ts">
  import type { Snippet } from "svelte";
  import Sidebar from "./Sidebar.svelte";
  import Topbar from "./Topbar.svelte";
  import type { BreadcrumbItem, MainNavKey } from "./types";

  let {
    active,
    breadcrumb,
    nodesCount,
    topbarExtra,
    children,
  }: {
    active: MainNavKey;
    breadcrumb: BreadcrumbItem[];
    nodesCount?: string;
    topbarExtra?: Snippet;
    children: Snippet;
  } = $props();
</script>

<Sidebar {active} {nodesCount} />
<main class="main">
  <Topbar items={breadcrumb} extra={topbarExtra} />
  <section class="content">
    {@render children()}
  </section>
</main>

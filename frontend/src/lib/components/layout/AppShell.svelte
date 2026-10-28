<script lang="ts">
  import type { Snippet } from "svelte";
  import Sidebar from "./Sidebar.svelte";
  import Topbar from "./Topbar.svelte";
  import type { BreadcrumbItem, MainNavKey } from "./types";

  let {
    active,
    breadcrumb,
    topbarExtra,
    children,
  }: {
    active: MainNavKey;
    breadcrumb: BreadcrumbItem[];
    topbarExtra?: Snippet;
    children: Snippet;
  } = $props();
</script>

<Sidebar {active} />
<main class="main">
  <Topbar items={breadcrumb} extra={topbarExtra} />
  <section class="content">
    {@render children()}
  </section>
</main>

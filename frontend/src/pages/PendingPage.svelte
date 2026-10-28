<script lang="ts">
  import PageHeading from "../lib/components/layout/PageHeading.svelte";

  let { title, note }: { title: string; note?: string } = $props();
</script>

<PageHeading
  {title}
  subtitle={note ?? "该页面的 Svelte 版本将在后续迁移阶段实现"}
/>
<div
  class="card"
  style="padding: 19px 21px; font-size: 12px; color: var(--muted);"
>
  页面内容迁移中，当前仅提供公共布局。
</div>

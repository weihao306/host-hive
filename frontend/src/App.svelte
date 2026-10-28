<script lang="ts">
  // 阶段 0 占位页面：仅验证构建与嵌入流程，页面迁移在后续阶段完成。
  const path = window.location.pathname;
</script>

<main class="placeholder">
  <h1>Host Hive</h1>
  <p>Svelte 前端脚手架（阶段 0），当前路径：<code>{path}</code></p>
</main>

<style>
  .placeholder {
    max-width: 40rem;
    margin: 4rem auto;
    padding: 0 1rem;
    font-family: system-ui, sans-serif;
  }
</style>

<script lang="ts">
  let {
    message,
    compact = false,
    nodeList = false,
  }: { message: string; compact?: boolean; nodeList?: boolean } = $props();
</script>

<div
  class="error"
  class:compact
  class:node-list={nodeList}
  role="alert"
  hidden={message === ""}
>
  {message}
</div>

<style>
  .error {
    margin: 0 0 18px;
    padding: 11px 14px;
    border: 1px solid #f0d2cc;
    border-radius: 8px;
    background: #fff1ef;
    color: #a54c3c;
    font-size: 11px;
  }

  .error.compact {
    margin: 8px 0;
    padding: 0;
    border: 0;
    border-radius: 0;
    background: none;
    color: #b04a3f;
    font-size: 12px;
  }

  .error.node-list {
    margin: 16px 0 0;
    padding: 11px;
  }

  :global(html[data-theme="dark"]) .error {
    border-color: #633b33;
    background: #382522;
    color: #f0aaa0;
  }

  :global(html[data-theme="dark"]) .error.compact {
    background: none;
    color: #b04a3f;
  }
</style>

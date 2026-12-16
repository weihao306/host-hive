<script lang="ts">
  let {
    title,
    meta,
    text,
    follow,
    bindElement = $bindable<HTMLElement | null>(null),
    onScroll,
    onReturnToBottom,
    onClose,
  }: {
    title: string;
    meta: string;
    text: string;
    follow: boolean;
    bindElement?: HTMLElement | null;
    onScroll: () => void;
    onReturnToBottom: () => void;
    onClose: () => void;
  } = $props();
</script>

<div
  class="log-modal"
  role="dialog"
  aria-modal="true"
  aria-labelledby="log-title"
>
  <div class="log-dialog">
    <button class="log-close" type="button" aria-label="关闭" onclick={onClose}
      >×</button
    >
    <h2 id="log-title">{title}</h2>
    <p>{meta}</p>
    <div class="log-body">
      <pre
        bind:this={bindElement}
        onscroll={onScroll}
        aria-live="polite">{text || "（暂无日志输出）"}</pre>
      <button
        class="log-bottom"
        type="button"
        hidden={follow}
        onclick={onReturnToBottom}>↓ 回到底部</button
      >
    </div>
  </div>
</div>

<style>
  .log-modal {
    position: fixed;
    inset: 0;
    z-index: 10;
    display: grid;
    place-items: center;
    padding: 24px;
    background: rgba(16, 42, 38, 0.53);
  }
  .log-dialog {
    position: relative;
    width: min(900px, 100%);
    max-height: min(720px, 90vh);
    display: flex;
    flex-direction: column;
    padding: 26px;
    border: 1px solid #dfeae5;
    border-radius: 14px;
    background: var(--log-panel, #fff);
    box-shadow: 0 18px 60px rgba(24, 58, 54, 0.2);
  }
  .log-dialog h2 {
    margin: 0 0 6px;
  }
  .log-dialog > p {
    color: #82928f;
    font-size: 12px;
  }
  .log-close {
    position: absolute;
    top: 12px;
    right: 16px;
    border: 0;
    background: transparent;
    color: #82928f;
    font-size: 25px;
    cursor: pointer;
  }
  .log-body {
    position: relative;
    flex: 1;
    min-height: 0;
    margin: 18px 0 0;
    display: flex;
  }
  .log-body pre {
    flex: 1;
    min-height: min(260px, 40vh);
    overflow: auto;
    margin: 0;
    padding: 16px;
    border-radius: 8px;
    background: #142a29;
    color: #d8eee7;
    font:
      12px/1.6 ui-monospace,
      SFMono-Regular,
      Consolas,
      monospace;
    white-space: pre-wrap;
    word-break: break-word;
  }
  .log-bottom {
    position: absolute;
    right: 26px;
    bottom: 14px;
    padding: 6px 12px;
    border: 1px solid #3c5a52;
    border-radius: 14px;
    background: rgba(20, 42, 41, 0.92);
    color: #8ee2c4;
    font-size: 11px;
    cursor: pointer;
  }
  .log-bottom[hidden] {
    display: none;
  }
  .log-bottom:hover {
    background: #1d4d44;
    color: #d8eee7;
  }
  :global(html[data-theme="dark"]) {
    --log-panel: #1a2522;
  }
  :global(html[data-theme="dark"]) .log-dialog {
    border-color: #33423d;
  }
</style>

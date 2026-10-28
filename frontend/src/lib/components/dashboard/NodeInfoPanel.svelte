<script lang="ts">
  let { entries }: { entries: Array<{ label: string; value: string }> } =
    $props();
</script>

<article class="info-panel card">
  <div class="panel-heading">
    <div>
      <h2>节点信息</h2>
      <p>由本机只读 API 提供</p>
    </div>
    <span class="panel-tag">LOCAL NODE</span>
  </div>
  <div class="info-list">
    {#each entries as entry (entry.label)}
      <div><span>{entry.label}</span><b>{entry.value}</b></div>
    {/each}
  </div>
  <div class="notice">
    <span>i</span>
    <p>此版本仅展示本机只读信息。任务执行、远程节点和历史监控尚未开放。</p>
  </div>
</article>

<style>
  .info-panel {
    padding: 19px 21px;
    min-height: 232px;
  }

  .panel-heading {
    display: flex;
    align-items: flex-start;
    justify-content: space-between;
  }

  .panel-heading h2 {
    font-size: 15px;
    letter-spacing: -0.2px;
    margin: 0;
    font-weight: 700;
  }

  .panel-heading p {
    margin: 5px 0 0;
    font-size: 10px;
    color: #8a9995;
  }

  .panel-tag {
    font-size: 8px;
    letter-spacing: 1.1px;
    color: #8c9e99;
    background: #f4f7f5;
    padding: 6px 8px;
    border-radius: 5px;
  }

  .info-list {
    display: grid;
    grid-template-columns: 1fr 1fr;
    column-gap: 26px;
    margin-top: 15px;
  }

  .info-list > div {
    display: flex;
    justify-content: space-between;
    gap: 10px;
    border-bottom: 1px solid #f0f3f2;
    padding: 9px 0;
    font-size: 10px;
  }

  .info-list span {
    color: #81908c;
  }

  .info-list b {
    font-weight: 600;
    text-align: right;
  }

  .notice {
    display: flex;
    gap: 9px;
    align-items: flex-start;
    margin-top: 13px;
    padding: 10px;
    background: #f5f8f6;
    border-radius: 7px;
    color: #74847f;
  }

  .notice > span {
    height: 15px;
    min-width: 15px;
    display: grid;
    place-items: center;
    border: 1px solid #a4b6b0;
    border-radius: 50%;
    font-size: 9px;
  }

  .notice p {
    font-size: 9px;
    line-height: 1.5;
    margin: 0;
  }

  :global(html[data-theme="dark"]) .panel-tag,
  :global(html[data-theme="dark"]) .notice {
    background: #202d29;
  }

  :global(html[data-theme="dark"]) .info-list > div {
    border-color: #2c3a36;
  }

  :global(html[data-theme="dark"]) .info-list span {
    color: #9aaba5;
  }

  @media (max-width: 740px) {
    .info-panel {
      min-height: unset;
    }
  }
</style>

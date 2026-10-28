<script lang="ts">
  export type ServiceState = "connecting" | "ok" | "failed";

  let {
    state,
    updatedAt,
    onRecheck,
  }: {
    state: ServiceState;
    updatedAt: string;
    onRecheck: () => void;
  } = $props();

  const title = $derived(
    state === "ok"
      ? "服务运行正常"
      : state === "failed"
        ? "暂时无法连接"
        : "检查中",
  );
  const healthResult = $derived(
    state === "ok" ? "正常" : state === "failed" ? "检查失败" : "等待响应",
  );
</script>

<article class="status-panel card">
  <div class="panel-heading">
    <div>
      <h2>服务状态</h2>
      <p>控制中心连接情况</p>
    </div>
    <span class="service-pulse"><i></i></span>
  </div>
  <div class="service-state">
    <span class="service-check">✓</span>
    <div><b>{title}</b><small>Host Hive API</small></div>
  </div>
  <div class="service-row"><span>健康检查</span><b>{healthResult}</b></div>
  <div class="service-row"><span>节点数据</span><b>{updatedAt}</b></div>
  <div class="service-row"><span>自动刷新</span><b>每 30 秒</b></div>
  <button class="text-button" type="button" onclick={onRecheck}
    >重新检查 <span>↗</span></button
  >
</article>

<style>
  .status-panel {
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

  .service-pulse {
    height: 24px;
    width: 24px;
    display: grid;
    place-items: center;
    border-radius: 50%;
    background: #eaf7f1;
  }

  .service-pulse i {
    width: 7px;
    height: 7px;
    border-radius: 50%;
    background: #27b98f;
    display: inline-block;
  }

  .service-state {
    display: flex;
    gap: 10px;
    align-items: center;
    margin: 19px 0 12px;
  }

  .service-check {
    width: 30px;
    height: 30px;
    border-radius: 9px;
    background: #e8f7f1;
    color: #2aaa84;
    display: grid;
    place-items: center;
  }

  .service-state b,
  .service-state small {
    display: block;
  }

  .service-state b {
    font-size: 11px;
  }

  .service-state small {
    font-size: 9px;
    color: #879691;
    margin-top: 3px;
  }

  .service-row {
    display: flex;
    justify-content: space-between;
    border-top: 1px solid #f0f3f2;
    padding: 8px 0;
    color: #81908c;
    font-size: 9px;
  }

  .service-row b {
    font-weight: 500;
    color: #40534e;
  }

  :global(html[data-theme="dark"]) .service-row {
    border-color: #2c3a36;
    color: #9aaba5;
  }

  :global(html[data-theme="dark"]) .service-row b {
    color: #e1ece8;
  }

  @media (max-width: 740px) {
    .status-panel {
      min-height: unset;
    }
  }
</style>

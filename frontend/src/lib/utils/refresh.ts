// 统一的自动刷新循环：按间隔重复执行 tick，返回停止函数供调用方在组件销毁时清理。
// interval 可以是 getter，便于在首次加载后改用服务端上报的采样间隔；
// shouldRun 返回 false 时仅跳过本轮回调（例如节点不支持该功能），下一轮继续。
export function startAutoRefresh(options: {
  interval: number | (() => number);
  tick: () => unknown;
  shouldRun?: () => boolean;
}): () => void {
  let stopped = false;
  let timer: ReturnType<typeof setTimeout> | null = null;
  const intervalMs = (): number => {
    const raw =
      typeof options.interval === "function"
        ? options.interval()
        : options.interval;
    return Number.isFinite(raw) ? Math.max(1000, raw) : 30_000;
  };
  const schedule = (): void => {
    timer = setTimeout(step, intervalMs());
  };
  function step(): void {
    if (stopped) return;
    if (!options.shouldRun || options.shouldRun()) void options.tick();
    schedule();
  }
  schedule();
  return () => {
    stopped = true;
    if (timer !== null) clearTimeout(timer);
  };
}

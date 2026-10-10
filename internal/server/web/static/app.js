const byId = (id) => document.getElementById(id);
const refreshInterval = 30_000;
let loading = false;

const formatBytes = (value) => {
  if (!Number.isFinite(value) || value <= 0) return '—';
  const units = ['B', 'KB', 'MB', 'GB', 'TB'];
  let amount = value;
  let unit = 0;
  while (amount >= 1024 && unit < units.length - 1) { amount /= 1024; unit += 1; }
  return `${amount >= 10 || unit === 0 ? amount.toFixed(0) : amount.toFixed(1)} ${units[unit]}`;
};
const formatUptime = (seconds) => {
  if (!Number.isFinite(seconds) || seconds < 0) return '—';
  const days = Math.floor(seconds / 86400);
  const hours = Math.floor((seconds % 86400) / 3600);
  const minutes = Math.floor((seconds % 3600) / 60);
  return `${days ? `${days} 天 ` : ''}${hours} 小时 ${minutes} 分钟`;
};

async function loadDashboard() {
  if (loading) return;
  loading = true;
  const button = byId('refresh');
  const error = byId('error');
  button.disabled = true;
  error.hidden = true;
  byId('service-status').textContent = '正在连接';
  byId('service-title').textContent = '检查中';
  byId('health-result').textContent = '等待响应';
  try {
    const [healthResponse, nodesResponse] = await Promise.all([
      fetch('/healthz', { headers: { Accept: 'application/json' } }),
      fetch('/api/node/metrics', { headers: { Accept: 'application/json' } }),
    ]);
    if (!healthResponse.ok || !nodesResponse.ok) throw new Error('控制中心暂时无法提供数据，请稍后重试。');
    const health = await healthResponse.json();
    const nodes = await nodesResponse.json();
    if (health.status !== 'ok' || !Array.isArray(nodes) || !nodes.length) throw new Error('服务已响应，但没有可展示的本机节点。');
    const node = nodes[0];
    const metrics = node.metrics || {};
    const loads = Array.isArray(metrics.load_average) ? metrics.load_average : [];
    const memoryRatio = metrics.memory_total_bytes ? Math.min(100, metrics.memory_used_bytes / metrics.memory_total_bytes * 100) : 0;
    const diskRatio = metrics.disk_total_bytes ? Math.min(100, metrics.disk_used_bytes / metrics.disk_total_bytes * 100) : 0;
    const memoryTotal = formatBytes(metrics.memory_total_bytes);
    const memoryUsed = formatBytes(metrics.memory_used_bytes);
    const diskTotal = formatBytes(metrics.disk_total_bytes);
    const diskUsed = formatBytes(metrics.disk_used_bytes);
    const capabilities = Array.isArray(node.capabilities) && node.capabilities.length ? node.capabilities.join('、') : '未声明';
    const connection = node.connection_type || '未知';
    const platform = `${node.os || '未知系统'} · ${node.arch || '未知架构'}`;
    byId('node-name').textContent = node.name || '本机节点';
    byId('node-id').textContent = node.id || '—';
    byId('hostname').textContent = node.hostname || '—';
    byId('node-status').textContent = node.status === 'online' ? '运行中' : (node.status || '未知');
    byId('os').textContent = node.os || '—';
    byId('arch').textContent = node.arch || '—';
    byId('connection').textContent = connection;
    byId('capabilities').textContent = capabilities;
    byId('cpu-value').innerHTML = `${Number.isFinite(metrics.cpu_count) ? metrics.cpu_count : '—'}<small>核心</small>`;
    byId('cpu-caption').textContent = '逻辑 CPU 数量 · 系统平均负载';
    byId('cpu-foot').textContent = loads.length >= 3 ? `1 / 5 / 15 分钟：${loads.slice(0, 3).map((value) => Number(value).toFixed(2)).join(' / ')}` : '平均负载暂不可用';
    byId('memory-value').innerHTML = `${memoryUsed === '—' ? '—' : memoryUsed.split(' ')[0]}<small>${memoryUsed === '—' ? 'GB' : memoryUsed.split(' ')[1]}</small>`;
    byId('memory-caption').textContent = `${memoryUsed} 已用 / ${memoryTotal} 总量`;
    byId('memory-meter').style.width = `${memoryRatio}%`;
    byId('memory-foot').textContent = `${memoryRatio.toFixed(1)}% 使用率 · MemAvailable 估算`;
    byId('disk-value').innerHTML = `${diskTotal === '—' ? '—' : diskRatio.toFixed(0)}<small>%</small>`;
    byId('disk-caption').textContent = `${diskUsed} 已用 / ${diskTotal} 总量`;
    byId('disk-meter').style.width = `${diskRatio}%`;
    byId('disk-foot').textContent = `${diskRatio.toFixed(1)}% 使用率 · 根分区`;
    byId('info-name').textContent = node.name || '—';
    byId('info-connection').textContent = connection;
    byId('info-platform').textContent = platform;
    byId('info-uptime').textContent = formatUptime(metrics.uptime_seconds);
    byId('info-capabilities').textContent = capabilities;
    byId('service-status').textContent = '控制中心正常';
    byId('service-title').textContent = '服务运行正常';
    byId('health-result').textContent = '正常';
    byId('updated-at').textContent = new Intl.DateTimeFormat('zh-CN', { hour: '2-digit', minute: '2-digit', second: '2-digit' }).format(new Date());
  } catch (cause) {
    byId('service-status').textContent = '连接失败';
    byId('service-title').textContent = '暂时无法连接';
    byId('health-result').textContent = '检查失败';
    error.textContent = cause instanceof TypeError ? '无法连接控制中心。请确认服务正在运行后重试。' : cause.message;
    error.hidden = false;
  } finally {
    button.disabled = false;
    loading = false;
  }
}

byId('refresh').addEventListener('click', loadDashboard);
byId('check-again').addEventListener('click', loadDashboard);
loadDashboard();
setInterval(loadDashboard, refreshInterval);

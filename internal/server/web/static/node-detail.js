const $ = (id) => document.getElementById(id);
const refreshInterval = 30_000;
const pathNodeID = decodeURIComponent(location.pathname.split('/').filter(Boolean)[1] || 'local');
let loading = false;

const clampPercent = (value) => Math.max(0, Math.min(100, Number.isFinite(value) ? value : 0));

const formatBytes = (value) => {
  if (!Number.isFinite(value) || value <= 0) return { amount: '—', unit: '' };
  const units = ['B', 'KB', 'MB', 'GB', 'TB'];
  let amount = value;
  let unit = 0;
  while (amount >= 1024 && unit < units.length - 1) { amount /= 1024; unit += 1; }
  return { amount: amount >= 10 || unit === 0 ? amount.toFixed(0) : amount.toFixed(1), unit: units[unit] };
};

const formatUptime = (seconds) => {
  if (!Number.isFinite(seconds) || seconds < 0) return '—';
  const days = Math.floor(seconds / 86400);
  const hours = Math.floor((seconds % 86400) / 3600);
  const minutes = Math.floor((seconds % 3600) / 60);
  if (days > 0) return `${days}<small> 天</small> ${String(hours).padStart(2, '0')}<small> 小时</small>`;
  if (hours > 0) return `${hours}<small> 小时</small> ${String(minutes).padStart(2, '0')}<small> 分钟</small>`;
  return `${minutes}<small> 分钟</small>`;
};

const connectionLabel = (type) => ({ local: '本机直连', ssh: 'SSH 连接' }[type] || type || '—');
const clock = () => new Intl.DateTimeFormat('zh-CN', { hour: '2-digit', minute: '2-digit', second: '2-digit', hour12: false }).format(new Date());

function setState(element, text, warn = false) {
  element.textContent = text;
  element.classList.toggle('warn', warn);
}

function paintNode(node) {
  const metrics = node.metrics || {};
  const online = node.status === 'online';
  const name = node.name || '未命名节点';
  const hostname = node.hostname || '—';
  const websitesURL = `/nodes/${encodeURIComponent(node.id || pathNodeID)}/websites`;
  const tasksURL = `/nodes/${encodeURIComponent(node.id || pathNodeID)}/tasks`;
  $('websites-nav').href = websitesURL;
  $('websites-link').href = websitesURL;
  $('website-action').href = websitesURL;
  $('tasks-nav').href = tasksURL;
  const loads = Array.isArray(metrics.load_average) ? metrics.load_average : [];
  const cores = Number.isFinite(metrics.cpu_count) ? metrics.cpu_count : 0;
  const load1 = Number.isFinite(loads[0]) ? loads[0] : null;

  document.title = `节点概览 · ${name} · Host Hive`;
  $('topbar-node').textContent = name;
  $('sidebar-name').textContent = name;
  const statusLabel = ({ warning: '连接异常', failed: '连接失败', offline: '连接失败' })[node.status] || (online ? '连接稳定' : '连接失败');
  $('sidebar-status').textContent = statusLabel;
  $('sidebar-ip').textContent = node.ip || '—';
  $('sidebar-dot').classList.toggle('offline', !online);
  $('node-name').textContent = name;
  $('node-status').textContent = statusLabel;
  $('node-badge').classList.toggle('offline', !online);
  $('node-id').textContent = node.id || '—';
  $('hostname').textContent = hostname;
  $('node-ip').textContent = node.ip || '—';
  $('node-os').textContent = node.os || '—';
  $('node-platform').textContent = `${node.arch || '未知架构'} · ${connectionLabel(node.connection_type)}`;
  $('uptime').innerHTML = formatUptime(metrics.uptime_seconds);

  const nginx = node.nginx || {};
  const agentInstall = node.connection_type === 'agent' && !node.disabled && Array.isArray(nginx.install_methods) && nginx.install_methods.includes('package_manager');
  $('nginx-agent-installer').hidden = !agentInstall || Boolean(nginx.installed);
  if (nginx.installed) {
    $('nginx-state').textContent = 'Nginx 已安装';
    $('nginx-detail').textContent = nginx.version ? `版本 ${nginx.version} · 网站管理功能尚未开放。` : '已找到 nginx 可执行文件，版本信息不可用。';
    $('website-action').textContent = '查看状态';
  } else {
    $('nginx-state').textContent = '未检测到 Nginx';
    $('nginx-detail').textContent = '当前节点未找到 nginx 可执行文件，可查看可用的安装方式。';
    $('website-action').textContent = '安装选项';
  }

  const memoryTotal = Number(metrics.memory_total_bytes);
  const memoryUsed = Number(metrics.memory_used_bytes);
  const memoryRatio = memoryTotal > 0 ? clampPercent((memoryUsed / memoryTotal) * 100) : 0;
  const memoryUsedLabel = formatBytes(memoryUsed);
  const memoryTotalLabel = formatBytes(memoryTotal);
  $('memory-value').innerHTML = `${memoryUsedLabel.amount}<small>${memoryUsedLabel.unit || 'GB'}</small>`;
  $('memory-caption').textContent = `已用 / 总量 ${memoryTotalLabel.amount}${memoryTotalLabel.unit ? ` ${memoryTotalLabel.unit}` : ''}`;
  $('memory-meter').style.width = `${memoryRatio}%`;
  $('memory-foot').textContent = memoryTotal > 0 ? `${memoryRatio.toFixed(1)}% 使用率 · MemAvailable 估算` : '内存数据暂不可用';
  setState($('memory-state'), memoryTotal > 0 ? (memoryRatio >= 85 ? '注意' : '正常') : '未知', memoryRatio >= 85);

  const diskTotal = Number(metrics.disk_total_bytes);
  const diskUsed = Number(metrics.disk_used_bytes);
  const diskRatio = diskTotal > 0 ? clampPercent((diskUsed / diskTotal) * 100) : 0;
  const diskUsedLabel = formatBytes(diskUsed);
  const diskTotalLabel = formatBytes(diskTotal);
  $('disk-value').innerHTML = `${diskTotal > 0 ? diskRatio.toFixed(0) : '—'}<small>%</small>`;
  $('disk-caption').textContent = diskTotal > 0 ? `已用 ${diskUsedLabel.amount} ${diskUsedLabel.unit} / 总量 ${diskTotalLabel.amount} ${diskTotalLabel.unit}` : '根分区数据暂不可用';
  $('disk-meter').style.width = `${diskRatio}%`;
  $('disk-foot').textContent = diskTotal > 0 ? (diskRatio >= 70 ? '建议检查大文件与日志占用' : `${diskRatio.toFixed(1)}% 使用率 · 根分区`) : '等待数据';
  $('disk-foot').classList.toggle('warn', diskTotal > 0 && diskRatio >= 70);
  setState($('disk-state'), diskTotal > 0 ? (diskRatio >= 70 ? '注意空间' : '正常') : '未知', diskRatio >= 70);

  if (load1 === null || cores <= 0) {
    $('cpu-value').innerHTML = '—<small>负载</small>';
    $('cpu-caption').textContent = '系统平均负载暂不可用';
    $('cpu-meter').style.width = '0%';
    $('cpu-foot').textContent = '等待数据';
    setState($('cpu-state'), '未知');
    return;
  }

  const loadRatio = clampPercent((load1 / cores) * 100);
  const loadLabel = loads.slice(0, 3).map((value) => Number(value).toFixed(2)).join(' / ');
  $('cpu-value').innerHTML = `${load1.toFixed(2)}<small>负载</small>`;
  $('cpu-caption').textContent = `${cores} 核 · 1 / 5 / 15 分钟平均负载`;
  $('cpu-meter').style.width = `${loadRatio}%`;
  $('cpu-foot').textContent = loads.length >= 3 ? `1 / 5 / 15 分钟：${loadLabel}` : '平均负载暂不可用';
  const cpuBusy = load1 >= cores * 0.9;
  setState($('cpu-state'), cpuBusy ? '负载偏高' : '正常', cpuBusy);
}

async function queueAgentNginxInstall() {
  if (!window.confirm('确认以 root 权限在此 Agent 节点上安装 Nginx？只安装软件包，不会启用或启动服务。')) return;
  const button = $('install-agent-nginx'); button.disabled = true;
  $('agent-install-state').textContent = '正在创建任务…';
  try {
    const response = await fetch(`/api/nodes/${encodeURIComponent(pathNodeID)}/nginx/install`, { method: 'POST', headers: { 'Content-Type': 'application/json', Accept: 'application/json' }, body: JSON.stringify({ method: 'package_manager', confirmed: true }) });
    const result = await response.json(); if (!response.ok) throw new Error(result.error || '无法创建安装任务');
    $('agent-install-state').textContent = '等待 Agent 执行；此操作将以 root 安装软件包，不会启动 Nginx。';
    const poll = async () => { const status = await fetch(`/api/nodes/${encodeURIComponent(pathNodeID)}/nginx/install`, { headers: { Accept: 'application/json' } }); if (!status.ok) return; const task = await status.json(); const labels = { queued: '等待 Agent 执行', running: 'Agent 正在安装 Nginx', succeeded: '安装完成；Host Hive 未启动服务', failed: `安装失败：${task.error || '未知错误'}`, expired: '任务已超时' }; $('agent-install-state').textContent = labels[task.status] || task.status; if (task.status === 'queued' || task.status === 'running') setTimeout(poll, 5000); else { await loadNode(); button.disabled = false; } };
    setTimeout(poll, 1500);
  } catch (error) { $('agent-install-state').textContent = error.message; button.disabled = false; }
}

function paintOperation() {
  $('operations').innerHTML = `<div class="operation"><span class="operation-icon">✓</span><div><b>采集节点资源</b><small>读取系统负载与根分区 · ${clock()}</small></div><span class="operation-state">成功</span></div>`;
}

async function loadNode() {
  if (loading) return;
  loading = true;
  const button = $('refresh');
  const error = $('error');
  button.disabled = true;
  error.hidden = true;
  try {
    const response = await fetch(`/api/nodes/${encodeURIComponent(pathNodeID)}`, { headers: { Accept: 'application/json' } });
    if (!response.ok) {
      if (response.status === 404) throw new Error('没有找到该节点，可能已被移除。');
      throw new Error('节点接口暂时不可用，请稍后重试。');
    }
    const node = await response.json();
    if (!node || !node.id) throw new Error('节点接口返回了无效的数据。');
    paintNode(node);
    try {
      const tasksResponse = await fetch(`/api/nodes/${encodeURIComponent(node.id)}/tasks`, { headers: { Accept: 'application/json' } });
      if (tasksResponse.ok) {
        const tasks = await tasksResponse.json();
        $('task-count').textContent = String(Array.isArray(tasks) ? tasks.length : 0).padStart(2, '0');
      }
    } catch (_) {
      // Task history is supplementary to the node overview.
    }
    $('sampled-at').textContent = `最近采集 · 约 ${clock()}`;
    paintOperation();
  } catch (cause) {
    error.textContent = cause instanceof TypeError ? '无法连接控制中心。请确认服务正在运行后重试。' : cause.message;
    error.hidden = false;
  } finally {
    button.disabled = false;
    loading = false;
  }
}

$('refresh').addEventListener('click', loadNode);
$('install-agent-nginx').addEventListener('click', queueAgentNginxInstall);
loadNode();
setInterval(loadNode, refreshInterval);

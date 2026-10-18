const state = { nodes: [], filter: 'all' };
const $ = (id) => document.getElementById(id);
const escapeHTML = (value) => String(value ?? '—').replace(/[&<>"']/g, (char) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[char]));
const percent = (used, total) => total ? Math.round((used / total) * 100) : 0;

function filteredNodes() {
  const query = $('search').value.trim().toLowerCase();
  return state.nodes.filter((node) => {
    const matchesFilter = state.filter === 'all' || (state.filter === 'local' && node.id === 'local') || node.status === state.filter;
    const searchable = `${node.name} ${node.hostname} ${node.id}`.toLowerCase();
    return matchesFilter && (!query || searchable.includes(query));
  });
}

function renderRow(node) {
  const online = node.status === 'online';
  const memory = percent(node.metrics?.memory_used_bytes, node.metrics?.memory_total_bytes);
  const loads = Array.isArray(node.metrics?.load_average) ? node.metrics.load_average : [];
  const load = Number.isFinite(loads[0]) ? Number(loads[0]).toFixed(2) : '—';
  const cores = Number.isFinite(node.metrics?.cpu_count) ? node.metrics.cpu_count : 0;
  return `<article class="node-row"><div class="node-name"><span class="node-icon ${online ? 'online' : ''}">${node.id === 'local' ? '⌂' : '⌘'}</span><div><strong>${escapeHTML(node.name)}</strong><span class="badge ${online ? '' : 'offline'}">● ${online ? '运行中' : '离线'}</span><small>${escapeHTML(node.hostname)}　·　${escapeHTML(node.id)}</small></div></div><div class="system"><span>${escapeHTML(node.os)} · ${escapeHTML(node.arch)}</span><b>${node.connection_type === 'local' ? '本机 · 直连' : 'SSH · 已认证'}</b></div><div class="resources"><span>负载 ${load}${cores ? ` · ${cores} 核` : ''}　　内存 ${memory}%</span><i><b style="width:${memory}%"></b></i></div><div class="last"><span>${online ? '刚刚' : '—'}</span><b class="${online ? '' : 'warn'}">${online ? '连接稳定' : '连接超时'}</b></div><a class="detail-link ${online ? '' : 'muted'}" href="/nodes/${encodeURIComponent(node.id)}" aria-label="查看 ${escapeHTML(node.name)} 详情">详情　›</a></article>`;
}

function render() {
  const nodes = filteredNodes();
  $('nodes').innerHTML = nodes.length ? nodes.map(renderRow).join('') : '<p class="loading">没有匹配的节点</p>';
  $('summary').textContent = `共 ${state.nodes.length} 个节点 · 按最近连接时间排序`;
  $('pagination').textContent = `显示 ${nodes.length ? 1 : 0}–${nodes.length} / 共 ${nodes.length} 个节点`;
}

function updateCounts() {
  const online = state.nodes.filter((node) => node.status === 'online').length;
  const local = state.nodes.filter((node) => node.id === 'local').length;
  $('total').textContent = String(state.nodes.length).padStart(2, '0');
  $('online').textContent = String(online).padStart(2, '0');
  $('attention').textContent = String(state.nodes.length - online).padStart(2, '0');
  $('synced').textContent = '刚刚';
  document.querySelector('[data-filter="all"] b').textContent = String(state.nodes.length).padStart(2, '0');
  document.querySelector('[data-filter="online"] b').textContent = String(online).padStart(2, '0');
  document.querySelector('[data-filter="offline"] b').textContent = String(state.nodes.length - online).padStart(2, '0');
  document.querySelector('[data-filter="local"] b').textContent = String(local).padStart(2, '0');
  $('nav-count').textContent = String(state.nodes.length).padStart(2, '0');
}

async function loadNodes() {
  try {
    const response = await fetch('/api/nodes', { headers: { Accept: 'application/json' } });
    if (!response.ok) throw new Error('节点接口暂时不可用');
    state.nodes = await response.json();
    updateCounts();
    render();
  } catch (error) {
    $('error').textContent = error.message;
    $('error').hidden = false;
    $('nodes').innerHTML = '<p class="loading">节点数据加载失败</p>';
  }
}

document.querySelectorAll('[data-filter]').forEach((button) => button.addEventListener('click', () => {
  document.querySelector('.selected').classList.remove('selected');
  button.classList.add('selected');
  state.filter = button.dataset.filter;
  render();
}));
$('search').addEventListener('input', render);
loadNodes();

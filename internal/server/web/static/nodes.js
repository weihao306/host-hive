const state = { nodes: [], pending: [], filter: 'all' };
const refreshInterval = 10_000;
let loadingNodes = false;
const $ = (id) => document.getElementById(id);
const escapeHTML = (value) => String(value ?? '—').replace(/[&<>"']/g, (char) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[char]));
const percent = (used, total) => total ? Math.round((used / total) * 100) : 0;

function filteredNodes() {
  const query = $('search').value.trim().toLowerCase();
  return state.nodes.filter((node) => {
    const matchesFilter = state.filter === 'all' || (state.filter === 'local' && node.id === 'local') || (state.filter === 'online' && node.status === 'online') || (state.filter === 'offline' && node.status !== 'online');
    const searchable = `${node.name} ${node.hostname} ${node.ip || ''} ${node.id}`.toLowerCase();
    return matchesFilter && (!query || searchable.includes(query));
  });
}

function renderRow(node) {
  const online = node.status === 'online';
  const disabled = node.status === 'disabled';
  const statusLabel = disabled ? '已停用' : (({ warning: '连接异常', failed: '连接失败', offline: '连接失败' })[node.status] || (online ? '连接稳定' : '连接失败'));
  const memory = percent(node.metrics?.memory_used_bytes, node.metrics?.memory_total_bytes);
  const loads = Array.isArray(node.metrics?.load_average) ? node.metrics.load_average : [];
  const load = Number.isFinite(loads[0]) ? Number(loads[0]).toFixed(2) : '—';
  const cores = Number.isFinite(node.metrics?.cpu_count) ? node.metrics.cpu_count : 0;
  return `<article class="node-row"><div class="node-name"><span class="node-icon ${online ? 'online' : ''}">${node.id === 'local' ? '⌂' : '⌘'}</span><div><strong>${escapeHTML(node.name)}</strong><span class="badge ${online ? '' : 'offline'}">● ${statusLabel}</span><small>${escapeHTML(node.hostname)}${node.ip ? `　·　${escapeHTML(node.ip)}` : ''}　·　${escapeHTML(node.id)}</small></div></div><div class="system"><span>${escapeHTML(node.os)} · ${escapeHTML(node.arch)}</span><b>${node.connection_type === 'local' ? '本机 · 直连' : 'Agent · 已认证'}</b></div><div class="resources"><span>负载 ${load}${cores ? ` · ${cores} 核` : ''}　　内存 ${memory}%</span><i><b style="width:${memory}%"></b></i></div><div class="last"><span>${escapeHTML(node.last_seen_at || '—')}</span><b class="${online ? '' : 'warn'}">${statusLabel}</b></div><div class="node-actions"><a class="detail-link ${online ? '' : 'muted'}" href="/nodes/${encodeURIComponent(node.id)}" aria-label="查看 ${escapeHTML(node.name)} 详情">详情</a>${node.id !== 'local' ? `<button type="button" data-toggle-node="${escapeHTML(node.id)}" data-disabled="${!disabled}">${disabled ? '启用' : '停用'}</button><button type="button" class="delete-node" data-delete-node="${escapeHTML(node.id)}">删除</button>` : ''}</div></article>`;
}

async function changeNode(id, action, disabled) {
  if (action === 'delete' && !confirm('删除此节点及其指标快照？此操作不可撤销，节点凭证也将失效。')) return;
  if (action === 'disable' && !confirm('停用此节点？停用后服务端将拒绝该节点的后续信息。')) return;
  const response = await fetch(`/api/nodes/${encodeURIComponent(id)}${action === 'delete' ? '' : '/status'}`, action === 'delete' ? { method: 'DELETE' } : { method: 'PUT', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ disabled }) });
  const data = await response.json();
  if (!response.ok) throw new Error(data.error || '节点操作失败');
  await loadNodes();
}

function render() {
  const nodes = filteredNodes();
  $('nodes').innerHTML = nodes.length ? nodes.map(renderRow).join('') : '<p class="loading">没有匹配的节点</p>';
  $('summary').textContent = `共 ${state.nodes.length} 个节点 · 按最近连接时间排序`;
  $('pagination').textContent = `显示 ${nodes.length ? 1 : 0}–${nodes.length} / 共 ${nodes.length} 个节点`;
}

function renderPending() {
  const container = $('pending-nodes');
  if (!state.pending.length) { container.innerHTML = '<p class="loading">暂无待审批节点</p>'; return; }
  container.innerHTML = state.pending.map((node) => `<article class="pending-row"><div><strong>${escapeHTML(node.name)}</strong><small>${escapeHTML(node.hostname)}</small></div><div>${escapeHTML(node.os)} · ${escapeHTML(node.arch)}<small>Agent 节点</small></div><code>${escapeHTML(node.id.slice(0, 12))}…</code><span>${new Date(node.first_seen_at).toLocaleString()}</span><div class="pending-actions"><button type="button" data-approve="${escapeHTML(node.id)}">接纳</button><button type="button" data-reject="${escapeHTML(node.id)}">拒绝</button></div></article>`).join('');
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
  if (loadingNodes) return;
  loadingNodes = true;
  try {
    const response = await fetch('/api/nodes', { headers: { Accept: 'application/json' } });
    if (!response.ok) throw new Error('节点接口暂时不可用');
    state.nodes = await response.json();
    updateCounts();
    render();
    await loadPending();
  } catch (error) {
    $('error').textContent = error.message;
    $('error').hidden = false;
  } finally {
    loadingNodes = false;
  }
}

async function loadPending() {
  try { const response = await fetch('/api/agents/pending', { headers: { Accept: 'application/json' } }); if (!response.ok) throw new Error('无法读取待审批节点'); state.pending = await response.json(); renderPending(); $('pending-card').hidden = state.pending.length === 0; } catch (error) { $('pending-card').hidden = true; }
}

async function updatePending(id, action) {
  const options = action === 'approve' ? { method: 'POST' } : { method: 'DELETE' };
  const response = await fetch(`/api/agents/pending/${encodeURIComponent(id)}${action === 'approve' ? '/approve' : ''}`, options);
  const data = await response.json(); if (!response.ok) throw new Error(data.error || '操作失败');
  await loadNodes();
}

document.querySelectorAll('[data-filter]').forEach((button) => button.addEventListener('click', () => {
  document.querySelector('.selected').classList.remove('selected');
  button.classList.add('selected');
  state.filter = button.dataset.filter;
  render();
}));
$('search').addEventListener('input', render);

function showEnrollmentModal() { $('node-modal').hidden = false; $('enrollment-result').hidden = true; $('enrollment-create').hidden = false; $('enrollment-error').hidden = true; loadEnrollments(); }
function hideEnrollmentModal() { $('node-modal').hidden = true; }
async function createEnrollment() {
  const button = $('create-enrollment'); button.disabled = true; $('enrollment-error').hidden = true;
  try {
    const response = await fetch('/api/agents/enrollment', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ mode: $('enrollment-mode').value, ttl_seconds: Number($('enrollment-ttl').value), require_approval: $('require-approval').checked }) });
    const data = await response.json(); if (!response.ok) throw new Error(data.error || '生成注册凭据失败');
    $('enrollment-create').hidden = true; $('enrollment-result').hidden = false;
    $('enrollment-message').textContent = data.mode === 'batch' ? `批量凭据有效至 ${new Date(data.expires_at).toLocaleString()}，可注册多个节点。` : `单次凭据有效至 ${new Date(data.expires_at).toLocaleString()}，成功注册一个节点后立即失效。`;
    $('enrollment-token').value = data.token;
    $('agent-command').textContent = `host-hive agent --server https://<server-address> --token ${data.token} --name <node-name>`;
    await loadEnrollments();
  } catch (error) { $('enrollment-error').textContent = error.message; $('enrollment-error').hidden = false; }
  finally { button.disabled = false; }
}
async function loadEnrollments() {
  try {
    const response = await fetch('/api/agents/enrollment', { headers: { Accept: 'application/json' } });
    if (!response.ok) throw new Error('无法读取注册凭据');
    const rows = await response.json();
    $('enrollments').innerHTML = rows.length ? rows.map((row) => {
      const state = row.revoked_at ? '已撤销' : (new Date(row.expires_at) <= new Date() ? '已过期' : (row.mode === 'single' && row.used_at ? '已使用' : '有效'));
      return `<article class="enrollment-row"><span><b>${row.mode === 'batch' ? '批量接入' : '单次接入'}</b><small>${escapeHTML(new Date(row.expires_at).toLocaleString())} · ${state}</small></span>${!row.revoked_at && new Date(row.expires_at) > new Date() ? `<button type="button" data-revoke-enrollment="${escapeHTML(row.id)}">撤销</button>` : ''}</article>`;
    }).join('') : '<p class="loading">暂无注册凭据</p>';
  } catch (error) { $('enrollments').textContent = error.message; }
}
async function revokeEnrollment(id) {
  if (!confirm('撤销此注册凭据？尚未使用的 token 和批量接入能力将立即失效。')) return;
  try { const response = await fetch(`/api/agents/enrollment/${encodeURIComponent(id)}`, { method: 'DELETE' }); if (!response.ok) throw new Error('撤销失败'); await loadEnrollments(); }
  catch (error) { $('enrollment-error').textContent = error.message; $('enrollment-error').hidden = false; }
}
$('add-node').addEventListener('click', showEnrollmentModal);
$('close-node-modal').addEventListener('click', hideEnrollmentModal);
$('node-modal').addEventListener('click', (event) => { if (event.target === $('node-modal')) hideEnrollmentModal(); });
$('create-enrollment').addEventListener('click', createEnrollment);
$('copy-enrollment').addEventListener('click', async () => { await navigator.clipboard.writeText($('enrollment-token').value); $('copy-enrollment').textContent = '已复制'; });
$('enrollments').addEventListener('click', (event) => { const button = event.target.closest('[data-revoke-enrollment]'); if (button) revokeEnrollment(button.dataset.revokeEnrollment); });
$('pending-nodes').addEventListener('click', async (event) => { const button = event.target.closest('[data-approve], [data-reject]'); if (!button) return; try { button.disabled = true; await updatePending(button.dataset.approve || button.dataset.reject, button.dataset.approve ? 'approve' : 'reject'); } catch (error) { $('error').textContent = error.message; $('error').hidden = false; button.disabled = false; } });
$('nodes').addEventListener('click', async (event) => { const button = event.target.closest('[data-toggle-node], [data-delete-node]'); if (!button) return; try { button.disabled = true; await changeNode(button.dataset.toggleNode || button.dataset.deleteNode, button.dataset.deleteNode ? 'delete' : (button.dataset.disabled === 'true' ? 'disable' : 'enable'), button.dataset.disabled === 'true'); } catch (error) { $('error').textContent = error.message; $('error').hidden = false; button.disabled = false; } });
loadNodes();
setInterval(loadNodes, refreshInterval);

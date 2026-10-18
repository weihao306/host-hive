const nodeID = decodeURIComponent(location.pathname.split('/').filter(Boolean)[1] || 'local');
const $ = (id) => document.getElementById(id);
const nodeURL = `/nodes/${encodeURIComponent(nodeID)}`;
$('node-switch').href = '/nodes';
$('overview-link').href = nodeURL;
$('breadcrumb-node').href = nodeURL;

async function loadNode() {
  try {
    const response = await fetch(`/api/nodes/${encodeURIComponent(nodeID)}`, { headers: { Accept: 'application/json' } });
    if (!response.ok) throw new Error(response.status === 404 ? '没有找到该节点。' : '节点接口暂时不可用。');
    const node = await response.json();
    if (!node || !node.id) throw new Error('节点接口返回了无效的数据。');
    const name = node.name || '未命名节点';
    document.title = `网站 · ${name} · Host Hive`;
    $('sidebar-name').textContent = name;
    $('sidebar-hostname').textContent = node.hostname || '—';
    $('sidebar-status').textContent = node.status === 'online' ? '在线' : '离线';
    $('sidebar-dot').classList.toggle('offline', node.status !== 'online');
    $('website-count').textContent = '00';
    $('node-label').textContent = `${name} · ${node.hostname || node.id}`;
    const nginx = node.nginx || {};
    $('nginx-state').textContent = nginx.installed ? 'Nginx 已安装' : '未检测到 Nginx';
    $('nginx-detail').textContent = nginx.installed
      ? (nginx.version ? `版本 ${nginx.version}` : '已找到 nginx 可执行文件，版本信息不可用。')
      : '当前节点未找到 nginx 可执行文件。';
    $('nginx-badge').textContent = nginx.installed ? '已安装' : '未安装';
    $('nginx-badge').classList.toggle('installed', Boolean(nginx.installed));
  } catch (error) {
    $('error').textContent = error.message;
    $('error').hidden = false;
  }
}

loadNode();

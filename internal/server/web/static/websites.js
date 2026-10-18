const nodeID = decodeURIComponent(location.pathname.split('/').filter(Boolean)[1] || 'local');
const $ = (id) => document.getElementById(id);
const nodeURL = `/nodes/${encodeURIComponent(nodeID)}`;
$('node-switch').href = '/nodes';
$('overview-link').href = nodeURL;
$('breadcrumb-node').href = nodeURL;
let currentNode;

function setInstallerMessage(message, isError = false) {
  const element = $('installer-message');
  element.textContent = message;
  element.classList.toggle('error-message', isError);
  element.hidden = !message;
}

async function installNginx() {
  if (!currentNode || nodeID !== 'local') {
    setInstallerMessage('仅支持在本机节点上安装 Nginx。', true);
    return;
  }
  if (!window.confirm('确认在控制中心所在的本机安装 Nginx？此操作将使用系统包管理器，并需要 root 权限或免密 sudo。')) return;

  const button = $('install-package');
  button.disabled = true;
  button.textContent = '正在安装…';
  setInstallerMessage('正在通过系统包管理器安装 Nginx，请稍候。');
  try {
    const response = await fetch(`/api/nodes/${encodeURIComponent(nodeID)}/nginx/install`, {
      method: 'POST',
      headers: { Accept: 'application/json', 'Content-Type': 'application/json' },
      body: JSON.stringify({ method: 'package_manager', confirmed: true }),
    });
    const result = await response.json();
    if (!response.ok) throw new Error(result.error || 'Nginx 安装失败。');
    setInstallerMessage(result.message || 'Nginx 安装命令已完成。');
    await loadNode();
  } catch (error) {
    setInstallerMessage(error.message || 'Nginx 安装失败。', true);
  } finally {
    button.disabled = $('method-package').dataset.available !== 'true' || Boolean(currentNode?.nginx?.installed);
    button.textContent = '安装 Nginx';
  }
}

$('install-package').addEventListener('click', installNginx);

async function loadNode() {
  try {
    const response = await fetch(`/api/nodes/${encodeURIComponent(nodeID)}`, { headers: { Accept: 'application/json' } });
    if (!response.ok) throw new Error(response.status === 404 ? '没有找到该节点。' : '节点接口暂时不可用。');
    const node = await response.json();
    if (!node || !node.id) throw new Error('节点接口返回了无效的数据。');
    currentNode = node;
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
    $('nginx-installer').hidden = Boolean(nginx.installed);
    const packageSupported = Array.isArray(nginx.install_methods) && nginx.install_methods.includes('package_manager');
    $('method-package').dataset.available = String(packageSupported);
    $('install-package').disabled = !packageSupported || node.id !== 'local';
    $('package-detail').textContent = packageSupported
      ? '通过 dnf 或 yum 快速安装，支持 RedHat 系发行版。'
      : '当前系统暂不支持包管理器安装（目前仅支持 RedHat 系）。';
    if (nginx.installed) setInstallerMessage('');
    else if (node.id !== 'local') setInstallerMessage('远程节点暂不支持执行安装操作。', true);
  } catch (error) {
    $('error').textContent = error.message;
    $('error').hidden = false;
  }
}

loadNode();

document.querySelectorAll('.account-trigger').forEach((button) => {
  const account = button.closest('.account, .sidebar-bottom');
  const menu = document.createElement('div');
  menu.className = 'account-menu';
  menu.hidden = true;
  const logout = document.createElement('button');
  logout.type = 'button';
  logout.textContent = '退出登录';
  menu.append(logout);
  account.append(menu);

  button.setAttribute('aria-haspopup', 'menu');
  button.setAttribute('aria-label', '管理员菜单');
  button.setAttribute('aria-expanded', 'false');
  button.addEventListener('click', () => {
    menu.hidden = !menu.hidden;
    button.setAttribute('aria-expanded', String(!menu.hidden));
  });
  logout.addEventListener('click', async () => {
    button.disabled = true;
    try {
      await fetch('/api/auth/logout', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json', Origin: location.origin },
        body: '{}',
      });
    } finally {
      location.assign('/login');
    }
  });
  document.addEventListener('click', (event) => {
    if (!account.contains(event.target)) {
      menu.hidden = true;
      button.setAttribute('aria-expanded', 'false');
    }
  });
  document.addEventListener('keydown', (event) => {
    if (event.key === 'Escape') {
      menu.hidden = true;
      button.setAttribute('aria-expanded', 'false');
      button.focus();
    }
  });
});

(() => {
  const key = 'host-hive-theme';
  const controls = document.querySelectorAll('[data-theme-control]');
  const media = window.matchMedia('(prefers-color-scheme: dark)');
  const stored = localStorage.getItem(key);
  const preference = ['light', 'dark', 'system'].includes(stored) ? stored : 'system';

  function apply(theme) {
    const resolved = theme === 'system' ? (media.matches ? 'dark' : 'light') : theme;
    document.documentElement.dataset.theme = resolved;
    document.documentElement.style.colorScheme = resolved;
    controls.forEach((control) => control.querySelectorAll('[data-theme-value]').forEach((button) => {
      const selected = button.dataset.themeValue === theme;
      button.classList.toggle('active', selected);
      button.setAttribute('aria-pressed', String(selected));
    }));
  }

  apply(preference);
  controls.forEach((control) => control.addEventListener('click', (event) => {
    const button = event.target.closest('[data-theme-value]');
    if (!button) return;
    localStorage.setItem(key, button.dataset.themeValue);
    apply(button.dataset.themeValue);
  }));
  media.addEventListener('change', () => {
    if (localStorage.getItem(key) === 'system' || !localStorage.getItem(key)) apply('system');
  });
})();

(() => {
  'use strict';
  // The upstream AppLayout provides only Sidebar.Trigger (desktop); its
  // mobile MenuToggle and Sidebar.Mobile are absent. The desktop tree still
  // contains the permission-filtered navigation model. Reuse those rows;
  // never invent menu entries or expose tabs excluded by the application.
  const tabs = new Set([
    'dashboard', 'battlegroup', 'players', 'database', 'logs', 'blueprints',
    'bases', 'guilds', 'landsraad', 'storage', 'livemap', 'server', 'director',
    'market', 'welcome', 'events', 'battlepass', 'permissions', 'diagnostics'
  ]);
  const mobile = window.matchMedia('(max-width: 767.98px)');
  let pending = false;
  let state = null;

  function routeFor(row) {
    for (const name of ['data-key', 'data-id', 'id', 'href']) {
      const value = (row.getAttribute(name) || '').replace(/^#?\//, '');
      if (tabs.has(value)) return value;
    }
    return null;
  }

  function reconcile() {
    const header = document.querySelector('.app-layout__header .navbar__header');
    if (!mobile.matches || !header) {
      state?.root.remove();
      state = null;
      return;
    }
    if (!state || state.header !== header || !state.root.isConnected) {
      state?.root.remove();
      const root = document.createElement('details');
      root.className = 'amp3-mobile-nav';
      const trigger = document.createElement('summary');
      trigger.textContent = '☰ Menu';
      const list = document.createElement('nav');
      list.setAttribute('aria-label', 'Application navigation');
      root.append(trigger, list);
      header.prepend(root);
      state = {header, root, list, signature: ''};
    }
    const rows = [...document.querySelectorAll('.sidebar__menu-item')];
    const entries = [];
    const seen = new Set();
    for (const row of rows) {
      const key = routeFor(row);
      if (!key || seen.has(key)) continue;
      const label = row.querySelector('.sidebar__menu-label-text, .sidebar__menu-label')?.textContent.trim()
        || row.getAttribute('aria-label') || key;
      seen.add(key);
      entries.push({key, label});
    }
    const current = location.hash.replace(/^#\//, '').split('/')[0];
    const signature = JSON.stringify([entries, current]);
    if (signature === state.signature) return;
    state.signature = signature;
    state.list.replaceChildren();
    if (!entries.length) {
      const status = document.createElement('span');
      status.textContent = 'Navigation loading…';
      state.list.append(status);
      return;
    }
    for (const {key, label} of entries) {
      const link = document.createElement('a');
      link.href = '#/' + key;
      link.textContent = label;
      if (current === key) link.setAttribute('aria-current', 'page');
      link.addEventListener('click', () => { if (state) state.root.open = false; });
      state.list.append(link);
    }
  }

  function schedule() {
    if (pending) return;
    pending = true;
    requestAnimationFrame(() => { pending = false; reconcile(); });
  }
  function start() {
    new MutationObserver(schedule).observe(document.body, {
      childList: true, subtree: true, characterData: true,
      attributes: true, attributeFilter: ['data-key', 'data-id', 'id', 'aria-current']
    });
    mobile.addEventListener('change', schedule);
    window.addEventListener('hashchange', schedule);
    document.addEventListener('keydown', e => {
      if (e.key === 'Escape' && state?.root.open) {
        state.root.open = false;
        state.root.querySelector('summary')?.focus();
      }
    });
    document.addEventListener('pointerdown', e => {
      if (state?.root.open && !state.root.contains(e.target)) state.root.open = false;
    });
    schedule();
  }
  if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', start);
  else start();
})();

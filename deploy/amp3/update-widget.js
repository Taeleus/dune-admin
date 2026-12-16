(() => {
  'use strict';
  async function api(path, method = 'GET', body) {
    const response = await fetch('/api/v1/update/' + path, {
      method, credentials: 'same-origin', cache: 'no-store',
      headers: body ? {'Content-Type': 'application/json'} : {},
      ...(body ? {body: JSON.stringify(body)} : {})
    });
    const result = await response.json();
    if (!response.ok) throw new Error(result.error || 'Update request failed');
    return result;
  }
  function element(tag, text, parent) {
    const el = document.createElement(tag);
    if (text) el.textContent = text;
    if (parent) parent.append(el);
    return el;
  }
  function start() {
    if (document.getElementById('amp3-update-widget')) return;
    const root = element('aside', '', document.body);
    root.id = 'amp3-update-widget';
    const toggle = element('button', 'AMP 3 Updates', root);
    const panel = element('section', '', root);
    panel.hidden = true;
    toggle.setAttribute('aria-expanded', 'false');
    const title = element('h2', 'Dune Admin Updates', panel);
    title.id = 'amp3-update-heading';
    panel.setAttribute('aria-labelledby', title.id);
    const label = element('label', 'Release channel', panel);
    const channel = element('select', '', label);
    for (const [value, text] of [['stable', 'Stable'], ['development', 'Development']]) {
      const option = element('option', text, channel);
      option.value = value;
    }
    const help = element('p', 'Stable: manually promoted releases. Development: CI-passed preview builds. Both come from Taeleus/dune-admin.', panel);
    help.className = 'amp3-update-help';
    const status = element('p', '', panel);
    status.setAttribute('role', 'status');
    status.setAttribute('aria-live', 'polite');
    const actions = element('div', '', panel);
    actions.className = 'amp3-update-actions';
    const check = element('button', 'Check for updates', actions);
    const apply = element('button', 'Install update', actions);
    const refresh = element('button', 'Refresh status', actions);
    apply.disabled = true;
    let current = null;
    let candidate = null;
    let busy = false;
    function setBusy(value) {
      busy = value;
      channel.disabled = value || !current;
      check.disabled = value || !current;
      refresh.disabled = value;
      apply.disabled = value || !candidate || !candidate.needs_update;
    }
    function display(result) {
      status.textContent = [
        'Installed: ' + (result.current || 'Unknown') + (result.installed_channel ? ' (' + result.installed_channel + ')' : ''),
        result.latest ? 'Available: ' + result.latest : '',
        result.message || '', result.status || ''
      ].filter(Boolean).join('\n');
    }
    async function run(fn) {
      if (busy) return;
      setBusy(true);
      try { await fn(); }
      catch (err) { candidate = null; status.textContent = err.message; }
      finally { setBusy(false); }
    }
    async function load() {
      current = await api('channel');
      channel.value = current.channel;
      candidate = null;
      display(current);
    }
    toggle.addEventListener('click', () => {
      panel.hidden = !panel.hidden;
      toggle.setAttribute('aria-expanded', String(!panel.hidden));
      if (!panel.hidden) run(load);
    });
    channel.addEventListener('change', () => run(async () => {
      const chosen = channel.value;
      if (chosen === 'development' && !confirm('Development releases contain experimental code. Switch channels?')) {
        channel.value = current.channel;
        return;
      }
      try { await api('channel', 'POST', {channel: chosen}); }
      finally { await load(); }
    }));
    check.addEventListener('click', () => run(async () => {
      candidate = await api('check');
      channel.value = candidate.channel;
      display(candidate);
    }));
    apply.addEventListener('click', () => run(async () => {
      if (!candidate?.needs_update || !confirm('Install the latest ' + channel.value + ' release? Dune Admin will restart; the game will not.')) return;
      const result = await api('apply', 'POST', {});
      candidate = null;
      status.textContent = result.message || 'Update queued. Refresh status after the dashboard restarts.';
    }));
    refresh.addEventListener('click', () => run(load));
    setBusy(false);
  }
  if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', start);
  else start();
})();

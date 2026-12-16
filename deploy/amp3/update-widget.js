(() => {
  'use strict';
  // The preview uses upstream's prebuilt (licensed) SPA. Enhance only its
  // global Settings dialog, never the page body or unrelated dialogs.
  const settings = new WeakMap();
  const checkLabels = new Set([
    'Check for Updates', 'Nach Updates suchen', 'Buscar actualizaciones',
    'Vérifier les mises à jour', '更新を確認', 'Sprawdź aktualizacje',
    'Verificar atualizações', 'Проверить обновления',
    'Güncellemeleri Kontrol Et', '检查更新'
  ]);
  const sleep = ms => new Promise(resolve => setTimeout(resolve, ms));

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
    if (tag === 'button') el.type = 'button';
    if (text) el.textContent = text;
    if (parent) parent.append(el);
    return el;
  }

  function mount(dialog, footer, spacer) {
    const root = element('div');
    root.className = 'amp3-settings-update-footer';
    root.setAttribute('aria-label', 'Application updates');
    footer.insertBefore(root, spacer);
    const check = element('button', 'Check for Updates', root);
    const apply = element('button', 'Install Update', root);
    apply.dataset.primary = '';
    const status = element('span', 'Loading update status…', root);
    status.className = 'amp3-settings-update-status';
    status.setAttribute('role', 'status');
    status.setAttribute('aria-live', 'polite');
    let current = null;
    let candidate = null;
    let busy = false;
    let channel = null;
    let section = null;

    function sync() {
      check.disabled = busy;
      apply.hidden = !candidate?.needs_update;
      apply.disabled = busy || !candidate?.needs_update || candidate?.confirmation_protocol !== 1;
      apply.textContent = candidate?.downgrade ? "Return to Stable" : "Install Update";
      if (channel) {
        channel.disabled = busy || !current;
        if (current) channel.value = current.channel;
      }
    }

    function display(result) {
      status.textContent = [
        'Installed: ' + (result.current || 'Unknown') + (result.installed_channel ? ' (' + result.installed_channel + ')' : ''),
        result.latest ? 'Available: ' + result.latest : '',
        result.message || (result.latest && !result.needs_update ? 'Up to date' : ''),
        result.needs_update && result.confirmation_protocol !== 1 ? 'Host updater requires the one-time compatibility upgrade.' : '',
        result.status || ''
      ].filter(Boolean).join('\n');
    }

    async function run(fn) {
      if (busy) return;
      busy = true;
      sync();
      try { await fn(); }
      catch (err) {
        candidate = null;
        status.textContent = err.message;
      }
      finally { busy = false; sync(); }
    }

    async function load() {
      current = await api('channel');
      candidate = null;
      display(current);
    }

    check.addEventListener('click', () => run(async () => {
      candidate = await api('check');
      current = candidate;
      display(candidate);
    }));

    apply.addEventListener('click', () => run(async () => {
      if (!candidate?.needs_update || candidate.confirmation_protocol !== 1) return;
      const confirmation = {target: candidate.latest, current: candidate.current, allow_downgrade: candidate.downgrade === true};
      const prompt = confirmation.allow_downgrade
        ? 'Return to Stable: ' + confirmation.current + ' → ' + confirmation.target + '? The updater checks dashboard data compatibility and creates a private backup before switching.'
        : 'Install ' + confirmation.target + ' over ' + confirmation.current + '?';
      if (!confirm(prompt + ' Dune Admin will restart; the game will not.')) return;
      const result = await api('apply', 'POST', confirmation);
      candidate = null;
      sync();
      const match = /^amp3-(stable|development)-([0-9]+)$/.exec(result.version || '');
      if (!result.updated || !match) throw new Error(result.message || 'Update was not queued');
      status.textContent = 'Installing ' + result.version + '…';
      // The host updater is asynchronous. An HTTP 200 from the old binary
      // does not mean the installation succeeded. Wait for the expected
      // installed build AND the updater's successful completion status.
      const deadline = Date.now() + 10 * 60 * 1000;
      while (Date.now() < deadline) {
        await sleep(2500);
        let report;
        try { report = await api('channel'); }
        catch { continue; } // dashboard temporarily unavailable
        current = report;
        if (/^Update failed/.test(report.status || '')) {
          display(report);
          return;
        }
        if (report.current === 'amp3-' + match[2] &&
            report.installed_channel === match[1] &&
            report.status === 'Installed ' + result.version) {
          localStorage.removeItem('dune_update_cache');
          window.location.reload();
          return;
        }
        display(report);
      }
      throw new Error('Update has not confirmed completion. Check the host updater status before retrying.');
    }));

    function reconcile() {
      if (!dialog.isConnected) return;
      if (!root.isConnected && footer.isConnected && spacer.isConnected) footer.insertBefore(root, spacer);
      // The stock footer renders its own check/reinstall/install buttons
      // before the flex spacer. Replace their presentation in place; do
      // not intercept React events or remove React-owned elements.
      for (const child of footer.children) {
        if (child === spacer) break;
        if (child !== root && child.matches('button')) child.dataset.amp3NativeUpdate = '';
      }
      // AdminAdvancedPanel is the only global Settings tab with the
      // listen-address field. Its container is the direct child of the form.
      const listen = dialog.querySelector('form input[placeholder=":8080"]');
      if (!listen) {
        section?.remove();
        section = null;
        channel = null;
        return;
      }
      const form = listen.closest('form');
      let target = listen;
      while (target.parentElement && target.parentElement !== form) target = target.parentElement;
      if (target.parentElement !== form) return;
      if (section?.isConnected && section.parentElement === target) return;
      section?.remove();
      section = element('section', '', target);
      section.className = 'amp3-settings-update-channel';
      element('h3', 'Application Updates', section);
      const label = element('label', 'Release channel', section);
      channel = element('select', '', label);
      for (const [value, text] of [['stable', 'Stable'], ['development', 'Development']]) {
        element('option', text, channel).value = value;
      }
      element('p', 'Stable: manually promoted releases. Development: CI-passed preview builds. Source: Taeleus/dune-admin.', section);
      element('p', 'Channel changes are saved immediately. Use Check for Updates in the Settings footer. Returning from Development to an older Stable build requires explicit confirmation and compatible dashboard data.', section);
      channel.addEventListener('change', () => {
        const chosen = channel.value;
        run(async () => {
          if (chosen === 'development' && !confirm('Development releases contain experimental code. Switch channels?')) return;
          candidate = null;
          await api('channel', 'POST', {channel: chosen});
          localStorage.removeItem('dune_update_cache');
          await load();
        });
      });
      sync();
    }

    const state = {reconcile};
    settings.set(dialog, state);
    reconcile();
    sync();
    run(load);
  }

  function reconcileAll() {
    for (const dialog of document.querySelectorAll('[role="dialog"], dialog')) {
      const state = settings.get(dialog);
      if (state) {
        state.reconcile();
        continue;
      }
      // Fail closed if the upstream Settings footer layout cannot be found.
      const native = [...dialog.querySelectorAll('button')].find(el => checkLabels.has(el.textContent.trim()));
      if (!native) continue;
      const footer = native.parentElement;
      const spacer = [...footer.children].find(el => el.matches('span.flex-1'));
      if (!spacer || !dialog.querySelector('form')) continue;
      mount(dialog, footer, spacer);
    }
  }

  function start() {
    let pending = false;
    const schedule = () => {
      if (pending) return;
      pending = true;
      requestAnimationFrame(() => {
        pending = false;
        reconcileAll();
      });
    };
    new MutationObserver(schedule).observe(document.body, {childList: true, subtree: true, characterData: true});
    schedule();
  }
  if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', start);
  else start();
})();

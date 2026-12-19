// Appended to the AMP preview's PlayersTab module. Use its authenticated,
// server-scoped API client. Fetch only when the operator opens the report.
function AmpPlaytimeReport({react, panel, load, save, refreshSummary}) {
  const h = react.createElement;
  const [open, setOpen] = react.useState(false);
  const [days, setDays] = react.useState(7);
  const [revision, setRevision] = react.useState(0);
  const [result, setResult] = react.useState(null);
  const [busy, setBusy] = react.useState(false);
  const [notice, setNotice] = react.useState('');
  react.useEffect(() => {
    if (!open) return;
    let current = true;
    setResult(null);
    load(days).then(data => {
      if (current) setResult({data});
    }).catch(() => {
      if (current) setResult({error: 'Playtime report unavailable. Try refreshing.'});
    });
    return () => { current = false; };
  }, [open, days, revision, load]);

  const button = {type: 'button', disabled: busy, className: 'text-accent cursor-pointer text-sm'};
  const controls = h('div', {className: 'flex flex-wrap items-center gap-3'},
    h('button', {...button, 'aria-expanded': open, onClick: () => {
      setResult(null);
      setOpen(!open);
    }}, open ? '▾ Playtime report' : '▸ Playtime report'),
    open && h('select', {disabled: busy, value: days, 'aria-label': 'Playtime window',
      className: 'rounded border border-border bg-surface text-foreground text-sm',
      onChange: e => { setResult(null); setDays(Number(e.target.value)); }},
    [7, 30, 90].map(d => h('option', {key: d, value: d}, 'Last ' + d + ' days'))),
    open && h('button', {...button, disabled: busy || !result, onClick: () => setRevision(v => v + 1)}, 'Refresh'));
  if (!open) return h(panel, null, controls);
  if (!result?.data) return h(panel, null, controls,
    h('p', {role: 'status'}, result?.error || 'Loading playtime…'));

  const {players, from, until, intervals, batches, digest, can_manage} = result.data;
  const duration = seconds => {
    const minutes = Math.floor(seconds / 60);
    return seconds && !minutes ? '<1m' : Math.floor(minutes / 60) + 'h ' + (minutes % 60) + 'm';
  };
  const fields = ['recorded_secs', 'recovered_secs', 'estimated_secs', 'overlap_secs', 'zero_rows', 'samples'];
  const totals = Object.fromEntries(fields.map(k => [k, players.reduce((n, p) => n + p[k], 0)]));
  const cell = {padding: '6px 10px', textAlign: 'right', whiteSpace: 'nowrap'};
  function row(p, label) {
    return h('tr', {key: p.account_id || 'total', className: 'border-t border-border'},
      h('th', {scope: 'row', style: {...cell, textAlign: 'left'}}, label),
      ...[duration(p.recorded_secs), duration(p.recovered_secs), duration(p.estimated_secs),
        duration(p.recorded_secs + p.recovered_secs + p.estimated_secs), p.samples, p.zero_rows,
        duration(p.overlap_secs)].map((value, i) => h('td', {key: i, style: cell}, value)));
  }
  const when = seconds => new Date(seconds * 1000).toLocaleString();
  const names = new Map(players.map(p => [p.account_id, p.name]));
  function details(spans, label) {
    return h('details', {className: 'text-sm mt-2'},
      h('summary', {className: 'cursor-pointer'}, label),
      h('ul', {style: {maxHeight: '14rem', overflowY: 'auto'}}, ...spans.map((s, i) =>
        h('li', {key: i}, (names.get(s.account_id) || 'Account') + ' #' + s.account_id +
          ' · ' + when(s.start_unix) + ' – ' + when(s.end_unix) + ' · ' +
          (s.end_unix - s.start_unix) + 's'))));
  }
  async function change(batch) {
    const seconds = batch ? batch.intervals.reduce((n, s) => n + s.end_unix - s.start_unix, 0) : totals.estimated_secs;
    const prompt = batch ? 'Undo batch #' + batch.id + ' and remove ' + duration(seconds) + ' across all dates?'
      : 'Add ' + duration(seconds) + ' of estimated time for ' + players.filter(p => p.estimated_secs).length +
        ' players on this server? Original sessions will be preserved.';
    if (busy || !window.confirm(prompt)) return;
    setBusy(true);
    try {
      await save(batch ? {action: 'undo', batch: batch.id} : {
        action: 'apply', from: Date.parse(from) / 1000, until: Date.parse(until) / 1000, digest
      });
      setNotice(batch ? 'Recovery undone.' : 'Estimated time applied.');
      refreshSummary();
    } catch (err) {
      setNotice((err.message || 'Request failed.') + ' Check recovery history before retrying.');
    } finally {
      setBusy(false);
      setResult(null);
      setRevision(v => v + 1);
    }
  }
  return h(panel, null, controls,
    notice && h('p', {role: 'status', className: 'text-sm mt-2'}, notice),
    h('p', {className: 'text-xs text-muted mt-2'},
      new Date(from).toLocaleString() + ' – ' + new Date(until).toLocaleString() + ' · Local time'),
    h('div', {style: {overflowX: 'auto', margin: '10px 0'}},
      h('table', {className: 'w-full text-sm tabular-nums'},
        h('thead', null, h('tr', null,
          ...['Player', 'Recorded', 'Recovered', 'Extra estimate', 'Projected', 'Snapshots', 'Zero rows', 'Overlap removed']
            .map((label, i) => h('th', {key: label, scope: 'col',
              style: {...cell, textAlign: i ? 'right' : 'left'}}, label)))),
        h('tbody', null, ...[...players].sort((a, b) => b.estimated_secs - a.estimated_secs)
          .map(p => row(p, (p.name || 'Account') + ' #' + p.account_id))),
        h('tfoot', null, row(totals, 'Server total')))),
    h('p', {className: 'text-xs text-muted'},
      'Extra estimates use online snapshots up to 5m 30s apart. Short disconnects can be missed. The last minute is excluded.'),
    intervals.length > 0 && details(intervals, 'Review ' + intervals.length + ' proposed intervals'),
    can_manage && intervals.length > 0 && h('button', {...button, onClick: () => change(null)},
      busy ? 'Updating…' : 'Apply estimates (' + duration(totals.estimated_secs) + ')'),
    batches.length > 0 && h('div', {className: 'mt-2'},
      h('strong', null, 'Recovery history · All dates'),
      ...batches.map(batch => h('div', {key: batch.id},
        details(batch.intervals, '#' + batch.id + ' · ' + when(batch.applied_at) + ' · ' +
          duration(batch.intervals.reduce((n, s) => n + s.end_unix - s.start_unix, 0)) +
          (batch.undone_at ? ' · Undone ' + when(batch.undone_at) : ' · Applied')),
        can_manage && !batch.undone_at && h('button', {...button, onClick: () => change(batch)}, 'Undo batch #' + batch.id)))));
}

// The existing 14-day chart uses UTC dates. Sum seconds before rounding.
function ampCreditDays(days, record) {
  let start = Date.parse(record.started_at) / 1000;
  const end = start + record.duration_secs;
  if (!Number.isFinite(start) || !Number.isFinite(end)) return;
  start = Math.max(start, (Math.floor(Date.now() / 86400000) - 13) * 86400);
  while (start < end && start <= Date.now() / 1000) {
    const day = new Date(start * 1000).toISOString().slice(0, 10);
    const next = Math.min(end, (Math.floor(start / 86400) + 1) * 86400);
    days.set(day, (days.get(day) || 0) + next - start);
    start = next;
  }
}

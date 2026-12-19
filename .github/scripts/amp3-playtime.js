// Appended to the AMP preview's PlayersTab module. Use its authenticated,
// server-scoped API client. Fetch only when the operator opens the report.
function AmpPlaytimeReport({react, panel, load}) {
  const h = react.createElement;
  const [open, setOpen] = react.useState(false);
  const [days, setDays] = react.useState(7);
  const [revision, setRevision] = react.useState(0);
  const [result, setResult] = react.useState(null);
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

  const button = {type: 'button', className: 'text-accent cursor-pointer text-sm'};
  const controls = h('div', {className: 'flex flex-wrap items-center gap-3'},
    h('button', {...button, 'aria-expanded': open, onClick: () => {
      setResult(null);
      setOpen(!open);
    }}, open ? '▾ Playtime report' : '▸ Playtime report'),
    open && h('select', {value: days, 'aria-label': 'Playtime window',
      className: 'rounded border border-border bg-surface text-foreground text-sm',
      onChange: e => { setResult(null); setDays(Number(e.target.value)); }},
    [7, 30, 90].map(d => h('option', {key: d, value: d}, 'Last ' + d + ' days'))),
    open && h('button', {...button, disabled: !result, onClick: () => setRevision(v => v + 1)}, 'Refresh'));
  if (!open) return h(panel, null, controls);
  if (!result?.data) return h(panel, null, controls,
    h('p', {role: 'status'}, result?.error || 'Loading playtime…'));

  const {players, from, until} = result.data;
  const duration = seconds => {
    const minutes = Math.floor(seconds / 60);
    return seconds && !minutes ? '<1m' : Math.floor(minutes / 60) + 'h ' + (minutes % 60) + 'm';
  };
  const fields = ['recorded_secs', 'estimated_secs', 'overlap_secs', 'zero_rows', 'samples'];
  const totals = Object.fromEntries(fields.map(k => [k, players.reduce((n, p) => n + p[k], 0)]));
  const cell = {padding: '6px 10px', textAlign: 'right', whiteSpace: 'nowrap'};
  function row(p, label) {
    return h('tr', {key: p.account_id || 'total', className: 'border-t border-border'},
      h('th', {scope: 'row', style: {...cell, textAlign: 'left'}}, label),
      ...[duration(p.recorded_secs), duration(p.estimated_secs),
        duration(p.recorded_secs + p.estimated_secs), p.samples, p.zero_rows,
        duration(p.overlap_secs)].map((value, i) => h('td', {key: i, style: cell}, value)));
  }
  return h(panel, null, controls,
    h('p', {className: 'text-xs text-muted mt-2'},
      new Date(from).toLocaleString() + ' – ' + new Date(until).toLocaleString() + ' · Local time'),
    h('div', {style: {overflowX: 'auto', margin: '10px 0'}},
      h('table', {className: 'w-full text-sm tabular-nums'},
        h('thead', null, h('tr', null,
          ...['Player', 'Recorded', 'Extra estimate', 'Projected', 'Snapshots', 'Zero rows', 'Overlap removed']
            .map((label, i) => h('th', {key: label, scope: 'col',
              style: {...cell, textAlign: i ? 'right' : 'left'}}, label)))),
        h('tbody', null, ...[...players].sort((a, b) => b.estimated_secs - a.estimated_secs)
          .map(p => row(p, (p.name || 'Account') + ' #' + p.account_id))),
        h('tfoot', null, row(totals, 'Server total')))),
    h('p', {className: 'text-xs text-muted'},
      'Recorded time excludes overlapping seconds. Extra time is inferred between online snapshots up to 5m 30s apart, outside recorded time. Short disconnects can be missed. No history is changed.'));
}

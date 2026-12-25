(function () {
  'use strict';
  const addView = window.boxdeck && window.boxdeck.addView;
  if (!addView) return;
  const esc = (value) =>
    String(value == null ? '' : value).replace(
      /[&<>"']/g,
      (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' })[c],
    );
  // Alert links and action paths come from the server, but the inbox lets any local process file an
  // alert, so only deck hash links and same origin paths are ever rendered.
  var safeLink = function (u) {
    var s = String(u || '#/overview').trim();
    return /^#\//.test(s) || /^\/(?!\/)/.test(s) ? s : '#/overview';
  };
  var safePath = function (p) {
    var s = String(p || '').trim();
    return /^\/api\/[A-Za-z0-9_\-\/.]+$/.test(s) ? s : '';
  };
  const api = async (path, options) => {
    const response = await fetch(path, Object.assign({ cache: 'no-store' }, options || {}));
    const value = await response.json().catch(() => ({}));
    if (!response.ok)
      throw Object.assign(new Error(value.error || 'Request failed'), { status: response.status });
    return value;
  };
  let mode = 'open';
  let alerts = [];
  let config = null;
  let container = null;

  function updateCount(rows) {
    const open = groupRows(
      rows.filter((item) => item.state === 'open' || item.state === 'acked'),
    ).length;
    const critical = rows.some((item) => item.state === 'open' && item.severity === 'critical');
    const rail = document.querySelector('[data-nav="alerts"]');
    if (rail) {
      let badge = rail.querySelector('.alert-badge');
      if (!badge) {
        badge = document.createElement('span');
        badge.className = 'alert-badge';
        rail.append(badge);
      }
      badge.textContent = open ? String(open) : '';
      badge.hidden = !open;
      rail.classList.toggle('alert-critical', critical);
    }
    const mast = document.getElementById('alert-masthead');
    if (mast) {
      mast.hidden = !open;
      mast.textContent = open + (open === 1 ? ' open alert' : ' open alerts');
      mast.classList.toggle('critical', critical);
    }
    const line = document.getElementById('overview-alert-line');
    if (line) {
      line.hidden = !open;
      line.innerHTML = open
        ? '<a href="#/alerts"><span class="lamp"></span>' +
          open +
          (open === 1 ? ' open alert' : ' open alerts') +
          '</a>'
        : '';
    }
  }
  const answerAction = (action) =>
    action.path === '/api/herd/keys' || /^(approve|yes|no)$/i.test(String(action.label).trim());
  let waitingPanes = new Set();
  async function waitingNow() {
    const { agents } = await api('/api/state');
    const waiting = (agents || []).filter((a) => ['waiting', 'needs_you'].includes(a.agent_status));
    return new Set(waiting.flatMap((a) => [a.pane, a.pane_id]).filter(Boolean));
  }
  function actionButton(action, alert) {
    if (
      answerAction(action) &&
      (mode !== 'open' ||
        alert.state !== 'open' ||
        alert.rule !== 'agent_needs_you' ||
        !waitingPanes.has(action.body?.pane))
    )
      return '';
    const body = encodeURIComponent(JSON.stringify(action.body || {}));
    return (
      '<button class="alert-action" data-alert-path="' +
      esc(safePath(action.path)) +
      '" data-alert-method="' +
      esc(action.method || 'POST') +
      '" data-alert-body="' +
      body +
      '">' +
      esc(action.label) +
      '</button>'
    );
  }

  const ruleNames = {
    agent_needs_you: 'Agent waiting for input',
    agent_stuck: 'Agent stopped responding',
    agent_done: 'Agent finished',
    agent_limit: 'Agent limit reached',
    quota_high: 'Quota running low',
    box_unreachable: 'Machine unreachable',
    box_pressure: 'High resource use',
    process_died: 'Process stopped',
    probe_failed: 'Health check failed',
  };
  const ruleName = (name) => ruleNames[name] || String(name || 'Other').replaceAll('_', ' ');
  const el = (id) => container.querySelector('#' + id);
  let generation = 0,
    busy = false;
  const expanded = new Set();
  const when = (at) => {
    const t = new Date(at);
    if (isNaN(t)) return 'Unknown time';
    const today = t.toDateString() === new Date().toDateString();
    return t.toLocaleString(undefined, {
      ...(!today && { day: 'numeric', month: 'short' }),
      hour: '2-digit',
      minute: '2-digit',
      hourCycle: 'h23',
    });
  };
  function groupKey(a) {
    const detail =
      a.rule === 'box_unreachable'
        ? ''
        : a.group || a.groupKey || [a.title, a.link || '', a.link?.includes('?pane=') ? '' : a.body];
    return JSON.stringify([a.box, a.rule, detail]);
  }
  function groupRows(rows) {
    const map = new Map();
    for (const a of [...rows].sort((a, b) => Date.parse(b.at) - Date.parse(a.at))) {
      const key = groupKey(a);
      if (!map.has(key)) map.set(key, { key, rows: [], total: 0 });
      const group = map.get(key);
      group.rows.push(a);
      group.total += Number(a.count) || 1;
    }
    return Array.from(map.values());
  }
  function causeTitle(a) {
    if (a.rule === 'box_unreachable') return (a.box || 'Machine') + ' unreachable';
    if (a.rule?.startsWith('agent_')) {
      const pane =
        new URLSearchParams((a.link || '').split('?')[1]).get('pane') ||
        a.actions?.find((action) => action.body?.pane)?.body.pane;
      const agent =
        pane && state?.agents?.find((agent) => agent.pane_id === pane || agent.pane === pane);
      if (agent) return agentName(agent);
      if (a.rule === 'agent_stuck' && pane)
        return 'Agent on ' + (a.box || 'this machine') + ' · ' + pane;
    }
    return a.title || ruleName(a.rule);
  }
  function entry(a) {
    const actions = (a.actions || []).map((action) => actionButton(action, a)).join('');
    return `<div class="alert-entry" data-alert-id="${esc(a.id)}">
     <p>${esc(a.body)}</p>
     <small>${esc(when(a.at))}${a.count > 1 ? ' · ' + esc(a.count) + ' times' : ''}</small>
     <div class="alert-actions"><a href="${esc(safeLink(a.link))}">Open</a><details><summary>More</summary><div>${actions}
      <button data-alert-command="ack">Acknowledge</button>
      <button data-alert-command="snooze">Snooze 2h</button>
      ${mode !== 'resolved' ? '<button data-alert-command="resolve">Resolve</button>' : ''}
     </div></details></div></div>`;
  }

  function renderList() {
    if (!container || !el('alerts-list')) return;
    const box = el('alerts-box-filter').value,
      rule = el('alerts-rule-filter').value;
    const filters = Number(!!box) + Number(!!rule);
    el('filter-count').textContent = filters || '';
    el('alerts-reset').hidden = !filters;
    el('alert-filter').setAttribute(
      'aria-label',
      filters ? `Filters, ${filters} active` : 'Filter alerts',
    );
    let groups = groupRows(alerts.filter((a) => (!box || a.box === box) && (!rule || a.rule === rule)));
    const list = el('alerts-list');
    el('alerts-summary').textContent = groups.length + ' ' + (groups.length === 1 ? 'cause' : 'causes');
    if (mode === 'open') {
      const cutoff = Date.now() - 7 * 86400000;
      const older = groups.filter((g) => Date.parse(g.rows[0].at) < cutoff);
      if (older.length) {
        const old = new Set(older);
        groups = groups.filter((g) => !old.has(g));
        groups.push({ key: 'older', older, rows: older.flatMap((g) => g.rows) });
      }
    }
    const rows = groups
      .map(({ key, rows, total, older }, i) => {
        if (older) {
          const open = expanded.has(key);
          const history = open
            ? older
                .map(
                  (g) =>
                    `<section><h3>${esc(causeTitle(g.rows[0]))}</h3>${g.rows.map(entry).join('')}</section>`,
                )
                .join('')
            : '';
          return `<article class="alert-cause older">
            <div class="alert-summary">
              <button class="alert-open" data-expand="${i}" aria-expanded="${open}" aria-controls="cause-${i}">
                <span><strong>Older</strong><small>${older.length} ${older.length === 1 ? 'cause' : 'causes'} · over 7 days ago</small></span>
                <svg class="nav-icon" viewBox="0 0 22 24" aria-hidden="true"><path d="M6 9l5 5 5-5"/></svg>
              </button>
              <button class="resolve-cause" data-resolve="${i}">Resolve all older</button>
            </div>
            <div id="cause-${i}" ${open ? '' : 'hidden'}>${history}</div>
          </article>`;
        }
        const a = rows[0],
          repeat = total > 1,
          open = expanded.has(key);
        const title = causeTitle(a);
        const text = repeat ? `${total.toLocaleString()} times · last ${when(a.at)}` : when(a.at);
        const extra = [
          a.rule !== 'box_unreachable' && a.box,
          ruleName(a.rule) !== title && a.rule !== 'box_unreachable' && ruleName(a.rule),
        ]
          .filter(Boolean)
          .join(' · ');
        const severity = rows.some((v) => v.severity === 'critical') ? 'critical' : a.severity;
        return `<article class="alert-cause ${esc(severity)}">
       <div class="alert-summary">
        <button class="alert-open" data-expand="${i}" aria-expanded="${open}" aria-controls="cause-${i}">
          <span class="alert-mark" aria-label="${esc(severity)}"></span>
          <span><strong>${esc(title)}</strong><small>${extra ? esc(extra) + ' · ' : ''}${esc(text)}</small></span>
          <svg class="nav-icon" viewBox="0 0 22 24" aria-hidden="true"><path d="M6 9l5 5 5-5"/></svg>
        </button>
        ${mode === 'resolved' ? '' : `<button class="resolve-cause" data-resolve="${i}" aria-label="Resolve ${esc(title)}${repeat ? ', all ' + total + ' occurrences' : ''}">Resolve${repeat ? ' all' : ''}</button>`}
       </div>
       <div id="cause-${i}" ${open ? '' : 'hidden'}>${open ? rows.map(entry).join('') : ''}</div>
      </article>`;
      })
      .join('');
    const empty = filters
      ? 'No alerts match these filters.'
      : mode === 'open'
        ? 'No open alerts.'
        : mode === 'snoozed'
          ? 'No snoozed alerts.'
          : 'No resolved alerts.';
    const markup = rows || `<div class="alert-empty">${empty}</div>`;
    if (list._revision !== markup) {
      list.innerHTML = markup;
      // Polling identical rows must not discard scroll, focus or open details.
      list._revision = markup;
    }
    list.onclick = async (event) => {
      const button = event.target.closest('button');
      if (!button || busy) return;
      if (button.hasAttribute('data-expand')) {
        const { key } = groups[button.dataset.expand];
        if (expanded.has(key)) expanded.delete(key);
        else expanded.add(key);
        renderList();
        list
          .querySelector('[data-expand="' + button.dataset.expand + '"]')
          ?.focus({ preventScroll: true });
        return;
      }
      if (button.hasAttribute('data-resolve')) {
        const group = groups[button.dataset.resolve];
        if (
          group.older &&
          !confirm(
            `Resolve all ${group.older.length} older ${group.older.length === 1 ? 'cause' : 'causes'} in this view? You can still read them in Resolved.`,
          )
        )
          return;
        const ids = group.rows.map((a) => a.id);
        return change(button, () => resolveGroup(ids));
      }
      if (button.dataset.alertCommand) {
        const id = button.closest('[data-alert-id]').dataset.alertId;
        const cmd = button.dataset.alertCommand;
        return change(button, () =>
          post(
            '/api/alerts/' + encodeURIComponent(id) + '/' + cmd,
            cmd === 'snooze' ? { until: '2h' } : {},
          ),
        );
      }
      if (button.dataset.alertPath)
        return change(button, async () => {
          const body = decodeURIComponent(button.dataset.alertBody);
          if (answerAction({ path: button.dataset.alertPath, label: button.textContent })) {
            waitingPanes = await waitingNow();
            if (!waitingPanes.has(JSON.parse(body).pane))
              throw Error('This agent is no longer waiting.');
          }
          await api(button.dataset.alertPath, {
            method: button.dataset.alertMethod,
            body,
            headers: { 'Content-Type': 'application/json' },
          });
        });
    };
  }
  const post = (url, data) =>
    api(url, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(data),
    });
  async function resolveGroup(ids) {
    const one = (id) => post('/api/alerts/' + encodeURIComponent(id) + '/resolve', {});
    if (ids.length === 1) return one(ids[0]);
    for (let i = 0; i < ids.length; i += 2000) {
      const batch = ids.slice(i, i + 2000);
      try {
        const result = await post('/api/alerts/resolve', { ids: batch });
        if ((Array.isArray(result.unknown) ? result.unknown.length : Number(result.unknown)) > 0)
          throw Error('Some alerts could not be found. Check the updated list.');
      } catch (error) {
        if (error.status !== 404) throw error;
        for (let offset = 0; offset < batch.length; offset += 3) {
          const finished = await Promise.allSettled(batch.slice(offset, offset + 3).map(one));
          if (finished.some((r) => r.status === 'rejected'))
            throw Error('Some alerts could not be resolved. Try the remaining items again.');
        }
      }
    }
  }
  async function change(button, action) {
    if (busy) return;
    busy = true;
    ++generation;
    button.disabled = true;
    el('alerts-status').textContent = 'Updating…';
    try {
      await action();
      el('alerts-status').textContent = '';
    } catch (error) {
      el('alerts-status').textContent = error.message;
    } finally {
      busy = false;
      button.disabled = false;
      if (mode !== 'rules' && mode !== 'delivery') await load();
    }
  }
  function filterOptions() {
    for (const [id, key, label] of [
      ['alerts-box-filter', 'box', 'All machines'],
      ['alerts-rule-filter', 'rule', 'All rules'],
    ]) {
      const select = el(id),
        current = select.value;
      const choices = Array.from(new Set(alerts.map((item) => item[key]).filter(Boolean))).sort();
      if (current && !choices.includes(current)) choices.push(current);
      select.replaceChildren(
        new Option(label, ''),
        ...choices.map((v) => new Option(key === 'rule' ? ruleName(v) : v, v)),
      );
      select.value = current;
    }
  }

  function renderRules() {
    const rules = (config && config.rules) || {};
    const names = [
      'agent_needs_you',
      'agent_stuck',
      'agent_done',
      'agent_limit',
      'quota_high',
      'box_unreachable',
      'box_pressure',
      'process_died',
      'probe_failed',
    ];
    container.querySelector('#alerts-panel').innerHTML =
      '<div class="alert-rule-list">' +
      names
        .map(
          (name) =>
            '<label class="alert-rule-row"><span><strong>' +
            esc(ruleName(name)) +
            '</strong></span><input type="checkbox" data-rule="' +
            name +
            '"' +
            (rules[name] ? ' checked' : '') +
            '></label>',
        )
        .join('') +
      '</div><div class="alert-form-row"><label>Stuck minutes <input id="rule-stuck" type="number" min="1" value="' +
      esc(rules.stuckMinutes || 10) +
      '"></label><label>Quota percent <input id="rule-quota" type="number" min="1" max="100" value="' +
      esc(rules.quotaPercent || 90) +
      '"></label></div><button id="rules-save">Save rules</button>';
    container.querySelector('#rules-save').onclick = async () => {
      const next = Object.assign({}, rules);
      container.querySelectorAll('[data-rule]').forEach((input) => {
        next[input.dataset.rule] = input.checked;
      });
      next.stuckMinutes = Number(container.querySelector('#rule-stuck').value);
      next.quotaPercent = Number(container.querySelector('#rule-quota').value);
      try {
        await api('/api/alerts/rules', {
          method: 'PUT',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({
            rules: next,
            quiet: config.quiet,
            quietAllowCritical: config.quietAllowCritical,
          }),
        });
        await loadRules();
        container.querySelector('#alerts-status').textContent = 'Rules saved';
      } catch (error) {
        container.querySelector('#alerts-status').textContent = error.message;
      }
    };
  }
  function sinkLabel(sink) {
    if (sink.type === 'apns') return 'Native push';
    if (sink.type === 'webpush') return 'Browser push';
    if (sink.type === 'ntfy') return 'ntfy, optional if you do not want to run the iOS app';
    return sink.type;
  }
  function renderDelivery() {
    const order = { apns: 0, webpush: 1 };
    const sinks = ((config && config.sinks) || [])
      .slice()
      .sort((left, right) => (order[left.type] ?? 9) - (order[right.type] ?? 9));
    const delivery = (config && config.delivery) || {};
    const rows = sinks.length
      ? sinks
          .map((sink) => {
            const name = sink.name || sink.type;
            return (
              '<div class="alert-delivery-row"><span><strong>' +
              esc(sinkLabel(sink)) +
              '</strong><small>' +
              esc(name) +
              '</small></span><span class="alert-delivery-result">' +
              esc(delivery[name]?.status || 'not tested') +
              '</span><button data-test-sink="' +
              esc(name) +
              '">Test</button></div>'
            );
          })
          .join('')
      : '<div class="alert-empty">No delivery sinks are enabled. Turn on browser push below, configure native push in Settings, or ntfy if you do not want to run the iOS app.</div>';
    container.querySelector('#alerts-panel').innerHTML =
      '<div class="alert-delivery-list">' +
      rows +
      '</div><section id="webpush-block" class="alert-webpush" aria-live="polite"></section><div class="alert-quiet"><strong>Quiet hours</strong><span>' +
      esc((config.quiet && config.quiet.from) || 'not set') +
      ' to ' +
      esc((config.quiet && config.quiet.to) || 'not set') +
      '</span><button id="disarm-alerts">' +
      (config.disarmed ? 'Turn alerts on' : 'Disarm alerts') +
      '</button></div>';
    container.querySelectorAll('[data-test-sink]').forEach(
      (button) =>
        (button.onclick = async () => {
          try {
            await api('/api/alerts/sinks/test?name=' + encodeURIComponent(button.dataset.testSink));
            await loadRules();
          } catch (error) {
            container.querySelector('#alerts-status').textContent = error.message;
          }
        }),
    );
    container.querySelector('#disarm-alerts').onclick = async () => {
      try {
        await api('/api/alerts/disarm', {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ on: !config.disarmed }),
        });
        await loadRules();
      } catch (error) {
        container.querySelector('#alerts-status').textContent = error.message;
      }
    };
    renderWebPush();
  }

  // Browser push. The deck signs with its own VAPID key, so no third party account is needed.
  // Push only works from a secure context: localhost, or https behind Tailscale or a proxy.
  const webPush = {
    supported() {
      return Boolean(
        window.isSecureContext &&
        'serviceWorker' in navigator &&
        'PushManager' in window &&
        'Notification' in window,
      );
    },
    async registration() {
      return navigator.serviceWorker.register('/sw.js', { scope: '/' });
    },
    async current() {
      if (!this.supported()) return null;
      const registration = await navigator.serviceWorker.getRegistration('/');
      return registration ? registration.pushManager.getSubscription() : null;
    },
    async subscribe(publicKey) {
      const permission = await Notification.requestPermission();
      if (permission !== 'granted')
        throw new Error(
          'Notifications are blocked for this site. Allow them in the browser site settings and try again.',
        );
      const registration = await this.registration();
      await navigator.serviceWorker.ready;
      const subscription = await registration.pushManager.subscribe({
        userVisibleOnly: true,
        applicationServerKey: publicKey,
      });
      await api('/api/push/web/subscribe', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ subscription: subscription.toJSON(), name: '' }),
      });
      return subscription;
    },
    async unsubscribe() {
      const subscription = await this.current();
      if (!subscription) return;
      await api('/api/push/web/subscribe', {
        method: 'DELETE',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ endpoint: subscription.endpoint }),
      }).catch(() => {});
      await subscription.unsubscribe();
    },
  };
  // Same id the server derives: the first 16 characters of base64url(sha256(endpoint)).
  async function endpointID(endpoint) {
    if (!window.crypto || !crypto.subtle) return '';
    const digest = await crypto.subtle.digest('SHA-256', new TextEncoder().encode(endpoint));
    return btoa(String.fromCharCode.apply(null, new Uint8Array(digest)))
      .replace(/\+/g, '-')
      .replace(/\//g, '_')
      .replace(/=+$/, '')
      .slice(0, 16);
  }
  function webPushStatusText() {
    if (!window.isSecureContext)
      return (
        'Browser push needs a secure page. Open the deck at http://localhost:' +
        (location.port || '8100') +
        ' on the box, or over https behind Tailscale or a proxy.'
      );
    if (!('serviceWorker' in navigator) || !('PushManager' in window))
      return 'This browser does not support Web Push.';
    if (window.Notification && Notification.permission === 'denied')
      return 'Notifications are blocked for this site. Allow them in the browser site settings to get alerts here.';
    return '';
  }
  async function renderWebPush() {
    const block = container && container.querySelector('#webpush-block');
    if (!block) return;
    let status = null;
    let mine = null;
    try {
      status = await api('/api/push/web');
    } catch (error) {
      block.innerHTML = '<div class="alert-empty">' + esc(error.message) + '</div>';
      return;
    }
    try {
      mine = await webPush.current();
    } catch (error) {
      mine = null;
    }
    if (!block.isConnected) return;
    const subscriptions = status.subscriptions || [];
    const mineID = mine ? await endpointID(mine.endpoint) : '';
    const blocked = webPushStatusText();
    const head =
      '<div class="alert-webpush-head"><span><strong>Browser push</strong><small>' +
      (mine
        ? 'This device gets alerts, even with the deck closed.'
        : 'Get alerts on this device without the iOS app or ntfy.') +
      '</small></span>' +
      (blocked
        ? ''
        : mine
          ? '<span class="alert-webpush-buttons"><button id="webpush-test">Send test</button><button id="webpush-stop" class="button-quiet">Stop</button></span>'
          : '<button id="webpush-start" class="button-primary">Get alerts on this device</button>') +
      '</div>';
    const note = blocked ? '<p class="alert-webpush-note">' + esc(blocked) + '</p>' : '';
    const rows = subscriptions.length
      ? '<div class="alert-webpush-list">' +
        subscriptions
          .map(
            (item) =>
              '<div class="alert-delivery-row"><span><strong>' +
              esc(item.name || 'Browser') +
              (mineID && item.id === mineID ? ' <em>this device</em>' : '') +
              '</strong><small>' +
              esc(item.host || '') +
              '</small></span><span class="alert-delivery-result">' +
              esc(
                item.lastDelivery && item.lastDelivery.status
                  ? item.lastDelivery.status +
                      (item.lastDelivery.message ? ', ' + item.lastDelivery.message : '')
                  : 'no delivery yet',
              ) +
              '</span><button data-webpush-remove="' +
              esc(item.id) +
              '" class="button-quiet">Forget</button></div>',
          )
          .join('') +
        '</div>'
      : '<p class="alert-webpush-note">No browser is subscribed yet.</p>';
    block.innerHTML = head + note + rows;
    const say = (text) => {
      const line = container.querySelector('#alerts-status');
      if (line) line.textContent = text;
    };
    const start = block.querySelector('#webpush-start');
    if (start)
      start.onclick = async () => {
        start.disabled = true;
        try {
          await webPush.subscribe(status.publicKey);
          say('This device now gets alerts');
          await loadRules();
        } catch (error) {
          say(error.message);
          start.disabled = false;
        }
      };
    const stop = block.querySelector('#webpush-stop');
    if (stop)
      stop.onclick = async () => {
        stop.disabled = true;
        try {
          await webPush.unsubscribe();
          say('This device no longer gets alerts');
          await loadRules();
        } catch (error) {
          say(error.message);
          stop.disabled = false;
        }
      };
    const test = block.querySelector('#webpush-test');
    if (test)
      test.onclick = async () => {
        test.disabled = true;
        try {
          const result = await api('/api/push/web/test', { method: 'POST' });
          const failed = (result.results || []).filter((item) => item.status !== 'delivered');
          say(failed.length ? failed.map((item) => item.message).join('; ') : 'Test sent');
          await loadRules();
        } catch (error) {
          say(error.message);
        }
        test.disabled = false;
      };
    block.querySelectorAll('[data-webpush-remove]').forEach(
      (button) =>
        (button.onclick = async () => {
          try {
            await api('/api/push/web/subscribe', {
              method: 'DELETE',
              headers: { 'Content-Type': 'application/json' },
              body: JSON.stringify({ id: button.dataset.webpushRemove }),
            });
            if (mine && mineID && button.dataset.webpushRemove === mineID)
              await mine.unsubscribe().catch(() => {});
            await loadRules();
          } catch (error) {
            say(error.message);
          }
        }),
    );
  }

  async function loadRules() {
    const requested = ++generation;
    const result = await api('/api/alerts/rules');
    if (generation !== requested) return;
    config = result;
    if (mode === 'rules') renderRules();
    if (mode === 'delivery') renderDelivery();
  }
  async function load() {
    const requested = ++generation;
    if (!el('alerts-list'))
      el('alerts-panel').innerHTML = '<div id="alerts-list" aria-live="polite">Loading alerts…</div>';
    try {
      const result = await api('/api/alerts?state=' + encodeURIComponent(mode));
      if (requested !== generation) return;
      const waiting =
        mode === 'open' && result.some((row) => row.actions?.some(answerAction))
          ? await waitingNow().catch(() => new Set())
          : new Set();
      if (requested !== generation) return;
      waitingPanes = waiting;
      alerts = result;
      filterOptions();
      renderList();
      if (mode === 'open') updateCount(alerts);
    } catch (error) {
      if (requested !== generation) return;
      el('alerts-list')._revision = null;
      el('alerts-list').innerHTML =
        '<div class="alert-empty">' +
        esc(error.message) +
        ' <button id="alert-retry">Retry</button></div>';
      el('alert-retry').onclick = load;
    }
  }
  function refreshBadge() {
    if (document.hidden || busy) return;
    if (mode === 'open' && location.hash.startsWith('#/alerts')) return load();
    api('/api/alerts?state=open')
      .then(updateCount)
      .catch(() => {});
  }
  async function tab(name) {
    mode = name;
    const settings = mode === 'rules' || mode === 'delivery';
    container
      .querySelectorAll('[data-alert-tab]')
      .forEach((b) => b.setAttribute('aria-pressed', String(b.dataset.alertTab === mode)));
    el('alerts-summary').hidden = settings;
    el('alert-settings').setAttribute('aria-expanded', String(settings));
    el('alert-settings-tabs').hidden = !settings;
    el('alert-filter').hidden = settings;
    el('alerts-filters').hidden = true;
    el('alert-filter').setAttribute('aria-expanded', 'false');
    el('alerts-status').textContent = '';
    el('alerts-snooze-all').hidden = name !== 'open';
    if (!settings) return load();
    el('alerts-panel').textContent = 'Loading…';
    try {
      await loadRules();
    } catch (error) {
      if (mode === name) el('alerts-panel').textContent = error.message;
    }
  }
  function render(target) {
    container = target;
    target.innerHTML = `<section class="alerts-view">
      <p id="alerts-summary"></p>
      <nav class="alert-tabs" aria-label="Alerts">
        <button data-alert-tab="open">Open</button><button data-alert-tab="snoozed">Snoozed</button><button data-alert-tab="resolved">Resolved</button>
        <button id="alert-filter" aria-label="Filter alerts" aria-controls="alerts-filters" aria-expanded="false" title="Filter alerts">
         <svg class="nav-icon" viewBox="0 0 22 24" aria-hidden="true"><path d="M2 6h18M5 12h12M9 18h4"/></svg><span id="filter-count"></span>
        </button>
        <button id="alert-settings" aria-controls="alert-settings-tabs" aria-expanded="false" title="Rules and delivery" aria-label="Alert settings">
          <svg class="nav-icon" viewBox="0 0 22 24" aria-hidden="true"><path d="M2 7h4m5 0h9M2 17h9m5 0h4M11 7a2.5 2.5 0 1 1-5 0 2.5 2.5 0 1 1 5 0M16 17a2.5 2.5 0 1 1-5 0 2.5 2.5 0 1 1 5 0"/></svg>
        </button>
      </nav>
      <nav id="alert-settings-tabs" aria-label="Alert settings" hidden><button data-alert-tab="rules">Rules</button><button data-alert-tab="delivery">Delivery</button></nav>
      <div id="alerts-filters" class="alert-filters" hidden>
       <select id="alerts-box-filter" aria-label="Filter alerts by machine"></select>
       <select id="alerts-rule-filter" aria-label="Filter alerts by rule"></select>
       <button id="alerts-reset">Clear filters</button>
       <button id="alerts-snooze-all">Snooze all 2h</button>
      </div>
      <p id="alerts-status" role="status"></p>
      <div id="alerts-panel"></div>
    </section>`;
    target
      .querySelectorAll('[data-alert-tab]')
      .forEach((b) => (b.onclick = () => tab(b.dataset.alertTab)));
    el('alert-settings').onclick = () => tab(el('alert-settings-tabs').hidden ? 'rules' : 'open');
    el('alert-filter').onclick = () => {
      const filters = el('alerts-filters');
      filters.hidden = !filters.hidden;
      el('alert-filter').setAttribute('aria-expanded', String(!filters.hidden));
    };
    el('alerts-reset').onclick = () => {
      el('alerts-box-filter').value = el('alerts-rule-filter').value = '';
      renderList();
    };
    el('alerts-box-filter').onchange = el('alerts-rule-filter').onchange = renderList;
    el('alerts-snooze-all').onclick = (e) =>
      change(e.currentTarget, () => post('/api/alerts/snooze-all', { until: '2h' }));
    tab('open');
  }
  addView('alerts', 'Alerts', render);
  setInterval(refreshBadge, 5000);
  if (location.hash.startsWith('#/alerts')) window.dispatchEvent(new Event('hashchange'));
})();

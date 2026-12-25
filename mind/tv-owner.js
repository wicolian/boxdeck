// Owner controls live in the authenticated deck. The display cannot import this module.
const panel = document.createElement('section');
panel.className = 'connect-card pair-tv';
panel.innerHTML = `
  <h2>Pair a TV</h2>
  <p>Enter the six characters shown on your TV. The screen shows activity and machine health. Thread titles stay private.</p>
  <form class="push-key-row">
    <label>Code on TV <input required name="code" size="7" maxlength="6" pattern="[a-zA-Z0-9]{6}" autocapitalize="characters" autocomplete="one-time-code"></label>
    <label>Name this TV <input required name="name" maxlength="48" placeholder="Living room"></label>
    <button class="bd-button primary" type="submit">Pair TV</button>
  </form>
  <p role="status"></p>
  <div class="push-devices"></div>`;
const form = panel.querySelector('form'),
  message = panel.querySelector('[role=status]'),
  list = panel.lastElementChild;
document.getElementById('settings-view').prepend(panel);

async function action(path, body) {
  const response = await fetch('/api/tv/' + path, {
    method: body ? 'POST' : 'GET',
    headers: { 'Content-Type': 'application/json' },
    body: body && JSON.stringify(body),
    cache: 'no-store',
  });
  const result = await response.json();
  if (!response.ok) throw new Error(result.error || 'Check your connection and try again.');
  return result;
}
async function refresh() {
  if (document.body.dataset.view !== 'settings') return;
  try {
    const { devices } = await action('devices');
    list.replaceChildren();
    for (const screen of devices) {
      const row = document.createElement('div');
      row.className = 'push-device';
      const name = document.createElement('span');
      name.textContent = screen.name;
      const remove = document.createElement('button');
      remove.textContent = 'Revoke access';
      remove.onclick = async () => {
        if (!confirm('Disconnect ' + screen.name + '? A new code will be required to reconnect.'))
          return;
        remove.disabled = true;
        try {
          await action('revoke', { id: screen.id });
          row.remove();
          message.textContent = 'Disconnected ' + screen.name + '.';
        } catch (error) {
          message.textContent = error.message;
          remove.disabled = false;
        }
      };
      row.append(name, remove);
      list.append(row);
    }
  } catch (error) {
    message.textContent = error.message;
  }
}
form.onsubmit = async (e) => {
  e.preventDefault();
  const submit = form.querySelector('button');
  const { code, name } = Object.fromEntries(new FormData(form));
  if (!name.trim()) {
    message.textContent = 'Enter a screen name.';
    return;
  }
  submit.disabled = true;
  message.textContent = 'Checking code…';
  try {
    await action('approve', { code, name, displayOnly: true });
    form.reset();
    message.textContent = 'Approved ' + name + '. The TV will connect in a few seconds.';
    // The screen registers itself at its next poll, after owner approval.
    setTimeout(refresh, 4000);
  } catch (error) {
    message.textContent = error.message;
  } finally {
    submit.disabled = false;
  }
};
addEventListener('hashchange', refresh);
refresh();

// All results open local destinations. Only a thread detail may offer an
// external link. Search text and ontology names are never markup.
export function installSearch({ data, live, open, focusProject }) {
  const dialog = document.createElement('dialog');
  dialog.className = 'bd-sheet mind-search';
  dialog.setAttribute('aria-label', 'Search Boxdeck');
  dialog.innerHTML = `<header><input class="bd-field" type="search" aria-label="Search" autocomplete="off" placeholder="Find a thread, project, PR, agent or tool">
    <button class="bd-button" aria-label="Close search">Esc</button></header>
    <div class="mind-scope"></div><div class="mind-results"></div>`;
  document.body.append(dialog);
  const input = dialog.querySelector('input');
  const results = dialog.querySelector('.mind-results');
  const scope = dialog.querySelector('.mind-scope');
  let catalog,
    projectId,
    threadsOnly,
    debounce,
    generation = 0,
    limit = 40;
  const routes = nav.map(([id, label]) => ({
    name: label,
    detail: navGroups.find((g) => g[2].includes(id))?.[1],
    route: id,
  }));
  const normalize = (s) =>
    String(s ?? '')
      .trim()
      .toLowerCase();
  const threadID = (s) => (s?.startsWith('thread:') ? s.slice(7) : null);
  function linkedThread(result) {
    if (result.type === 'agent') {
      const child = result.links?.find((link) => link.type === 'ran' && threadID(link.toId));
      if (child) return threadID(child.toId);
    }
    return result.links?.flatMap((link) => [threadID(link.fromId), threadID(link.toId)]).find(Boolean);
  }
  function button(item) {
    const row = document.createElement('button');
    row.className = 'bd-row';
    const label = document.createElement('span');
    label.textContent = item.name;
    const detail = document.createElement('small');
    detail.textContent = item.detail;
    row.append(label, detail);
    row.onclick = () => {
      if (item.project) return show(true, item.project);
      dialog.close();
      if (item.route) location.hash = '/' + item.route;
      else open(item.thread);
    };
    return row;
  }
  function render() {
    const q = normalize(input.value);
    const version = ++generation;
    const projects = new Map(catalog?.projects?.map((p) => [p.id, p.name]));
    const agents = new Map(live()?.agents?.map((a) => [a.threadId, a]));
    const match = (...parts) => normalize(parts.join(' ')).includes(q);
    const choices = [];
    if (!threadsOnly) {
      choices.push(...routes.filter((item) => match(item.name, item.detail)));
      if (q)
        for (const [id, name] of projects)
          if (match(name)) choices.push({ name, project: id, detail: 'Project' });
      for (const [id, a] of agents) {
        if (match(a.title, a.activity?.label, a.account, a.model, a.machine, projects.get(a.projectId)))
          choices.push({
            name: a.title || projects.get(a.projectId),
            thread: id,
            detail: a.activity?.label,
          });
      }
    }
    if (q || threadsOnly)
      for (const t of catalog?.threads || []) {
        if (projectId && t.projectId !== projectId) continue;
        if (!threadsOnly && agents.has(t.id)) continue;
        const name = projects.get(t.projectId);
        if (match(t.title, name, t.model, t.account, t.id))
          choices.push({ name: t.title || name, thread: t.id, detail: name });
      }
    scope.hidden = !threadsOnly;
    if (threadsOnly)
      scope.innerHTML = `<button class="bd-button">← ${esc(projects.get(projectId) || 'All threads')}</button>`;
    results.replaceChildren(...choices.slice(0, limit).map(button));
    if (!catalog && threadsOnly) results.innerHTML = loadingText;
    else if (!choices.length)
      results.innerHTML = '<p>Nothing found. Try a shorter name or search by project.</p>';
    if (choices.length > limit) {
      const more = document.createElement('button');
      more.textContent = 'Show more';
      more.className = 'bd-button';
      more.onclick = () => {
        const first = limit;
        limit += 40;
        render();
        results.children[first]?.focus();
      };
      results.append(more);
    }
    clearTimeout(debounce);
    if (!q || threadsOnly) return;
    debounce = setTimeout(async () => {
      try {
        const { results: objects } = await getJSON('/api/ontology/search?q=' + encodeURIComponent(q));
        if (version !== generation) return;
        for (const obj of objects || []) {
          if (!['agent', 'PR'].includes(obj.type)) continue;
          const id = linkedThread(obj);
          if (!id || !obj.name || choices.some((item) => item.thread === id && item.name === obj.name))
            continue;
          results.querySelector('p')?.remove();
          results.prepend(button({ name: obj.name, detail: obj.type, thread: id }));
        }
      } catch (err) {
        if (version !== generation) return;
        const msg = document.createElement('p');
        msg.textContent =
          err.status === 403
            ? 'This session cannot search related work.'
            : 'Related work is unavailable. Try again shortly.';
        results.append(msg);
      }
    }, 180);
  }
  const loadingText = '<p>Loading threads…</p>';
  async function show(only = false, id) {
    if (document.querySelector('.sheet-backdrop:not([hidden])')) closeSheets();
    threadsOnly = only;
    projectId = id;
    dialog.toggleAttribute('data-project', !!id);
    focusProject(id);
    limit = 40;
    input.value = '';
    input.placeholder = only ? 'Find a thread' : 'Find a thread, project, PR, agent or tool';
    catalog = data();
    if (!dialog.open) dialog.showModal();
    input.focus();
    results.scrollTop = 0;
    render();
    if (!catalog) {
      try {
        const next = await getJSON('/api/mind');
        if (dialog.open) {
          catalog = next;
          render();
        }
      } catch {
        if (dialog.open && threadsOnly)
          results.innerHTML = '<p>Cannot load threads. Close and try again.</p>';
      }
    }
  }
  dialog.querySelector('header button').onclick = () => dialog.close();
  dialog.addEventListener('click', (e) => {
    if (e.target === dialog) dialog.close();
  });
  dialog.addEventListener('close', () => {
    focusProject(null);
    ++generation;
    clearTimeout(debounce);
  });
  scope.onclick = () => show();
  input.oninput = () => {
    limit = 40;
    render();
    results.scrollTop = 0;
  };
  dialog.onkeydown = (e) => {
    const options = [input, ...results.querySelectorAll('button')];
    if (e.key === 'Enter' && e.target === input) {
      e.preventDefault();
      options[1]?.click();
    }
    if (['ArrowDown', 'ArrowUp'].includes(e.key)) {
      e.preventDefault();
      const next = options.indexOf(e.target) + (e.key === 'ArrowDown' ? 1 : -1);
      options[(next + options.length) % options.length].focus();
    }
  };
  $('command-open').onclick = () => show();
  document.addEventListener('keydown', (e) => {
    if (dialog.open || document.querySelector('dialog[open]')) return;
    if (
      ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === 'k') ||
      (e.key === '/' && current === 'mind' && !e.target.matches('input,textarea,select'))
    ) {
      e.preventDefault();
      show();
    }
  });
  return {
    openProject: (id) => show(true, id),
    openThreads: () => show(true),
    close: () => dialog.close(),
  };
}

// The page of loop window. It talks only to the loop that served it.
'use strict';

const token = new URLSearchParams(location.hash.slice(1)).get('t') || sessionStorage.getItem('loop-token') || '';
sessionStorage.setItem('loop-token', token);
history.replaceState(null, '', location.pathname); // keep the secret out of the address

const $ = (id) => document.getElementById(id);
const log = $('log'), input = $('input'), sendButton = $('send'), stopButton = $('stop');
const statusBar = $('status'), folderButton = $('folder'), meta = $('meta');

let state = null;
let running = null; // AbortController of the request in progress

async function api(path, body) {
  const options = { headers: { 'X-Loop-Token': token } };
  if (body !== undefined) {
    options.method = 'POST';
    options.headers['Content-Type'] = 'application/json';
    options.body = JSON.stringify(body);
  }
  const response = await fetch(path, options);
  const data = await response.json().catch(() => ({}));
  if (!response.ok) throw new Error(data.error || 'loop did not answer (' + response.status + ').');
  return data;
}

// ---- A small, safe renderer: every piece of text goes in as text. ----

function inline(parent, text) {
  const parts = text.split(/(`[^`\n]+`|\*\*[^*\n]+\*\*)/);
  for (const part of parts) {
    if (part.length > 2 && part.startsWith('`') && part.endsWith('`')) {
      const code = document.createElement('code');
      code.textContent = part.slice(1, -1);
      parent.append(code);
    } else if (part.length > 4 && part.startsWith('**') && part.endsWith('**')) {
      const strong = document.createElement('strong');
      strong.textContent = part.slice(2, -2);
      parent.append(strong);
    } else if (part) {
      parent.append(part);
    }
  }
}

function render(parent, text) {
  parent.replaceChildren();
  const blocks = text.split(/```/);
  blocks.forEach((block, i) => {
    if (i % 2 === 1) { // inside a code fence
      const pre = document.createElement('pre');
      const code = document.createElement('code');
      code.textContent = block.replace(/^[^\n]*\n/, '').replace(/\n$/, '');
      pre.append(code);
      parent.append(pre);
      return;
    }
    for (const paragraph of block.split(/\n{2,}/)) {
      const trimmed = paragraph.trim();
      if (!trimmed) continue;
      const heading = /^#{1,6}\s+(.*)$/.exec(trimmed);
      const element = document.createElement(heading && !trimmed.includes('\n') ? 'h3' : 'p');
      inline(element, element.tagName === 'H3' ? heading[1] : trimmed);
      parent.append(element);
    }
  });
}

// ---- The conversation ----

function showEmpty() {
  const empty = document.createElement('div');
  empty.className = 'empty';
  const title = document.createElement('h1');
  title.textContent = 'loop';
  const line = document.createElement('div');
  line.textContent = 'A coding agent for this folder. Say what you want done.';
  empty.append(title, line);
  log.replaceChildren(empty);
}

function addTurn(message) {
  log.querySelector('.empty')?.remove();
  const turn = document.createElement('section');
  turn.className = 'turn';
  const said = document.createElement('div');
  said.className = 'message';
  said.textContent = message;
  const tools = document.createElement('ul');
  tools.className = 'tools';
  const answer = document.createElement('div');
  answer.className = 'answer';
  turn.append(said, tools, answer);
  log.append(turn);
  const view = {
    tool(tool) {
      const item = document.createElement('li');
      item.textContent = tool.name + '  ' + (tool.millis < 1000 ? tool.millis + ' ms' : (tool.millis / 1000).toFixed(1) + ' s');
      tools.append(item);
      scroll();
    },
    // approval asks before a tool call, and gives the answer to loop.
    approval(ask) {
      const card = document.createElement('div');
      card.className = 'approval';
      const question = document.createElement('p');
      question.textContent = ask.question;
      const allow = document.createElement('button');
      allow.className = 'primary';
      allow.textContent = 'Allow';
      const refuse = document.createElement('button');
      refuse.textContent = 'Refuse';
      const answerWith = async (yes) => {
        allow.disabled = refuse.disabled = true;
        try {
          await api('/api/approve', { id: ask.id, allow: yes });
          card.replaceChildren(question, yes ? 'Allowed.' : 'Refused.');
          card.classList.add('answered');
        } catch (error) {
          card.replaceChildren(question, error.message);
          card.classList.add('answered', 'error');
        }
      };
      allow.addEventListener('click', () => answerWith(true));
      refuse.addEventListener('click', () => answerWith(false));
      card.append(question, allow, refuse);
      turn.insertBefore(card, answer);
      scroll();
      refuse.focus();
    },
    // closeApprovals marks what the user did not answer before the end.
    closeApprovals() {
      for (const card of turn.querySelectorAll('.approval:not(.answered)')) {
        card.querySelectorAll('button').forEach((button) => button.remove());
        card.append('Not answered.');
        card.classList.add('answered');
      }
    },
    working() {
      const waiting = document.createElement('p');
      waiting.className = 'working';
      waiting.textContent = 'Working';
      answer.replaceChildren(waiting);
    },
    text(text) { render(answer, text); scroll(); },
    note(text, bad) {
      const note = document.createElement('div');
      note.className = bad ? 'note error' : 'note';
      note.textContent = text;
      answer.querySelector('.working')?.remove();
      turn.append(note);
      scroll();
    },
  };
  scroll();
  return view;
}

function scroll() { log.scrollTop = log.scrollHeight; }

async function loadHistory() {
  const history = await api('/api/history');
  if (!history.turns.length) { showEmpty(); return; }
  log.replaceChildren();
  for (const turn of history.turns) {
    const view = addTurn(turn.message);
    (turn.tools || []).forEach(view.tool);
    if (turn.answer) view.text(turn.answer);
    if (turn.stopped) view.note('Stopped.');
    if (turn.error) view.note(turn.error, true);
  }
}

// ---- One request ----

async function send(message) {
  const view = addTurn(message);
  view.working();
  running = new AbortController();
  setBusy(true);
  let preview = '';
  try {
    const response = await fetch('/api/chat', {
      method: 'POST',
      headers: { 'X-Loop-Token': token, 'Content-Type': 'application/json' },
      body: JSON.stringify({ message }),
      signal: running.signal,
    });
    if (!response.ok) {
      const data = await response.json().catch(() => ({}));
      throw new Error(data.error || 'loop did not answer (' + response.status + ').');
    }
    const reader = response.body.pipeThrough(new TextDecoderStream()).getReader();
    let buffer = '', finished = false;
    while (!finished) {
      const { value, done } = await reader.read();
      if (done) break;
      buffer += value;
      let end;
      while ((end = buffer.indexOf('\n\n')) >= 0) {
        const frame = buffer.slice(0, end);
        buffer = buffer.slice(end + 2);
        const name = (/^event: (.*)$/m.exec(frame) || [])[1];
        const data = JSON.parse((/^data: (.*)$/m.exec(frame) || [])[1] || '{}');
        if (name === 'text') { preview += data.text; view.text(preview); }
        else if (name === 'restart') { preview = ''; view.working(); }
        else if (name === 'tool') view.tool(data);
        else if (name === 'approval') view.approval(data);
        else if (name === 'done') { view.text(data.text || '(The agent gave no text.)'); finished = true; }
        else if (name === 'error') { view.note(data.message, true); finished = true; }
      }
    }
    if (!finished) view.note('The answer ended early.', true);
  } catch (error) {
    if (error.name === 'AbortError') view.note('Stopped.');
    else view.note(error.message, true);
  } finally {
    view.closeApprovals();
    running = null;
    setBusy(false);
    input.focus();
  }
}

function setBusy(busy) {
  sendButton.hidden = busy;
  stopButton.hidden = !busy;
  $('new').disabled = busy;
  folderButton.disabled = busy;
  updateSend();
}

function updateSend() {
  sendButton.disabled = !state || state.engine !== 'ready' || !input.value.trim();
}

$('composer').addEventListener('submit', (event) => {
  event.preventDefault();
  const message = input.value.trim();
  if (!message || running || !state || state.engine !== 'ready') return;
  input.value = '';
  resize();
  send(message);
});

input.addEventListener('keydown', (event) => {
  if (event.key === 'Enter' && !event.shiftKey && !event.isComposing) {
    event.preventDefault();
    $('composer').requestSubmit();
  }
});

function resize() {
  input.style.height = 'auto';
  input.style.height = Math.min(input.scrollHeight + 2, window.innerHeight * 0.4) + 'px';
  updateSend();
}
input.addEventListener('input', resize);

stopButton.addEventListener('click', () => running?.abort());

$('new').addEventListener('click', async () => {
  try {
    await api('/api/new', {});
    showEmpty();
    input.focus();
  } catch (error) { showStatus(error.message, true); }
});

// ---- The state of loop and kdeps ----

function showStatus(text, failed) {
  statusBar.hidden = !text;
  statusBar.textContent = text || '';
  statusBar.classList.toggle('failed', !!failed);
}

async function refresh() {
  let next;
  try {
    next = await api('/api/state');
  } catch (error) {
    showStatus(error.message, true);
    return;
  }
  const changed = !state || state.workspace !== next.workspace || state.session !== next.session;
  state = next;
  folderButton.textContent = '\u200e' + state.workspace; // keep the path left to right
  folderButton.title = state.workspace + '\nClick to change the folder';
  document.title = state.workspace.split(/[\\/]/).filter(Boolean).pop() + ' - loop';
  meta.textContent = [state.model, state.mode].filter(Boolean).join('  \u00b7  ');
  if (state.engine === 'ready') showStatus(state.notice || '');
  else if (state.engine === 'failed') showStatus(state.detail, true);
  else showStatus('Starting kdeps' + (state.detail ? ': ' + state.detail : '...'));
  updateSend();
  if (changed) await loadHistory().catch((error) => showStatus(error.message, true));
}

// ---- The folder ----

const dialog = $('folders');

folderButton.addEventListener('click', () => {
  $('dir').value = state ? state.workspace : '';
  $('folderError').hidden = true;
  $('browse').hidden = !(state && state.canBrowse);
  const recent = $('recent');
  recent.replaceChildren();
  for (const dir of (state ? state.recent : [])) {
    const item = document.createElement('li');
    const pick = document.createElement('button');
    pick.type = 'button';
    pick.textContent = dir;
    pick.addEventListener('click', () => { $('dir').value = dir; });
    item.append(pick);
    recent.append(item);
  }
  dialog.showModal();
});

$('cancelFolder').addEventListener('click', () => dialog.close());

$('browse').addEventListener('click', async () => {
  try {
    const picked = await api('/api/browse', {});
    if (picked.dir) $('dir').value = picked.dir;
  } catch (error) {
    $('folderError').textContent = error.message;
    $('folderError').hidden = false;
  }
});

$('folderForm').addEventListener('submit', async (event) => {
  event.preventDefault();
  try {
    await api('/api/workspace', { dir: $('dir').value });
    dialog.close();
    await refresh();
  } catch (error) {
    $('folderError').textContent = error.message;
    $('folderError').hidden = false;
  }
});

// ---- Start ----

new EventSource('/api/alive?t=' + encodeURIComponent(token)); // loop leaves when the last page closes
refresh();
setInterval(() => { if (!running) refresh(); }, 1500);

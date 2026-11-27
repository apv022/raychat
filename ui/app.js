// Raychat UI. It only calls actions (sol.call); the backend holds the keys and decrypts. Every
// value that came from data reaches the DOM through html`` (escaped). Decrypted messages are
// never written to localStorage or any other browser storage: they live in this page only.
import { call, events, html, render } from '/sol.js';
import { toast, contextMenu, showMenu } from '/kit/kit.js';
import { layout, listTime, clock, snippet, sendsOnKey } from '/lib.js';

const $ = (id) => document.getElementById(id);
const $app = $('app'), $convs = $('convs'), $q = $('q'), $chat = $('chat'), $none = $('none');
const $msgs = $('msgs'), $scroll = $('scroll'), $text = $('text'), $ctx = $('ctx'), $who = $('who'), $notes = $('notes');

const state = {
  convs: [],
  cur: decodeURIComponent(location.hash.slice(1)) || null, // person id
  hist: null,
  reply: null, // message being answered
  editing: null, // message being edited
  query: '',
};

const fail = (e) => toast(e?.message || String(e), { kind: 'error' });
const byId = (id) => state.hist?.messages.find((m) => m.id === id);

// ---------- conversation list ----------

function renderConvs() {
  const q = state.query.toLowerCase();
  const rows = state.convs.filter((c) => !q || c.name.toLowerCase().includes(q));
  if (!rows.length) {
    render($convs, html`<div class="empty small"><p>${q ? 'Nobody by that name.' : 'No contacts yet. Pair with someone in Sol, then write to them here.'}</p></div>`);
    return;
  }
  render($convs, html`${rows.map((c) => html`
    <button type="button" class="conv" role="listitem" data-person="${c.person}" aria-current="${c.person === state.cur ? 'page' : 'false'}">
      <sol-avatar name="${c.name}" id="${c.person}" ${c.online ? html`online` : ''}></sol-avatar>
      <span class="conv-main">
        <span class="conv-top"><strong class="conv-name">${c.name}</strong><small class="conv-time">${listTime(c.time)}</small></span>
        <span class="conv-sub">${!c.contact ? html`<em>No longer paired</em>` : !c.ready && !c.last ? html`<em>Hasn't opened Raychat yet</em>` : html`${c.last_me ? 'You: ' : ''}${c.last || 'No messages yet'}`}</span>
      </span>
      ${c.unread ? html`<span class="badge tint" aria-label="${c.unread} unread">${c.unread}</span>` : ''}
    </button>`)}`);
}

$convs.addEventListener('click', (e) => {
  const b = e.target.closest('[data-person]');
  if (b) open(b.dataset.person);
});
$q.addEventListener('input', () => { state.query = $q.value.trim(); renderConvs(); });

// ---------- one conversation ----------

function open(person) {
  if (state.cur !== person) { state.reply = state.editing = null; state.hist = null; $text.value = ''; }
  state.cur = person;
  history.replaceState(null, '', '#' + encodeURIComponent(person));
  $app.dataset.view = 'chat';
  renderConvs();
  // Paint the conversation's frame from the list at once; the messages follow in a moment.
  const c = state.convs.find((x) => x.person === person);
  if (c && !state.hist) {
    $none.hidden = true;
    $chat.hidden = false;
    render($who, whoHTML(c.name, person));
    render($notes, html``);
    render($msgs, html``);
  }
  loadHistory(true).then(() => $text.focus({ preventScroll: true }));
}

$('back').addEventListener('click', () => { $app.dataset.view = 'list'; });
// Android's Back button asks the page first (the APK calls this): leave a conversation for the
// list on a phone, else let Android close the app.
globalThis.raychatBack = () => {
  if ($app.dataset.view === 'chat' && getComputedStyle($('back')).display !== 'none') { $app.dataset.view = 'list'; return true; }
  return false;
};

async function loadHistory(scrollDown) {
  const person = state.cur;
  if (!person) { $chat.hidden = true; $none.hidden = false; return; }
  let h;
  try { h = await call('raychat.history', { with: person, limit: 500 }); } catch (e) { fail(e); return; }
  if (state.cur !== person) return;
  const atBottom = $scroll.scrollHeight - $scroll.scrollTop - $scroll.clientHeight < 40;
  state.hist = h;
  renderChat();
  if (scrollDown || atBottom) $scroll.scrollTop = $scroll.scrollHeight;
  if (h.unread > 0 && document.visibilityState === 'visible') {
    call('raychat.mark_read', { with: person }).then(refreshList).catch(() => {});
  }
}

const whoHTML = (name, person) => html`<sol-avatar name="${name}" id="${person}"></sol-avatar>
  <span><strong>${name}</strong><small class="muted"><sol-icon name="lock"></sol-icon> End-to-end encrypted</small></span>`;

function renderChat() {
  const h = state.hist;
  $none.hidden = true;
  $chat.hidden = false;
  render($who, whoHTML(h.name, h.person));
  const notes = [];
  if (!h.contact) notes.push(html`<div class="banner">You are no longer paired with ${h.name}. You can read this conversation but not write.</div>`);
  else if (!h.ready) notes.push(html`<div class="banner">${h.name} hasn't opened Raychat yet, so there is no key to encrypt to. You can write once they do.</div>`);
  if (h.unreadable) notes.push(html`<div class="banner muted">${h.unreadable === 1 ? '1 earlier message was' : `${h.unreadable} earlier messages were`} sealed before this device was set up, so it can't be read here. Your other devices can read it.</div>`);
  if (h.more) notes.push(html`<p class="muted center">Older messages are not shown. Export the conversation to see everything.</p>`);
  render($notes, html`${notes}`);
  const mine = h.messages.filter((m) => m.me && !m.deleted);
  const lastMine = mine[mine.length - 1]?.id;
  if (!h.messages.length) {
    render($msgs, html`<div class="empty small"><p>No messages yet. Say hello.</p></div>`);
  } else {
    render($msgs, html`${layout(h.messages).map((r) => r.day ? html`<div class="day" role="separator">${r.day}</div>` : bubble(r, r.msg.id === lastMine))}`);
  }
  const can = h.contact && h.ready;
  $text.disabled = !can;
  $('send').disabled = !can;
  $text.placeholder = can ? 'Message' : 'Not possible yet';
  renderCtx();
}

function bubble({ msg: m, first, last }, isLastMine) {
  const q = m.reply ? byId(m.reply) : null;
  const status = isLastMine ? (state.hist.read_by_them === m.id ? 'Read' : 'Sent') : '';
  return html`<div class="msg ${m.me ? 'me' : 'them'} ${first ? 'first' : ''} ${last ? 'last' : ''}" data-id="${m.id}">
    <div class="bubble ${m.deleted ? 'deleted' : ''}" tabindex="0">
      ${m.reply ? html`<button type="button" class="quote" data-jump="${m.reply}">${q ? html`<strong>${q.me ? 'You' : q.from_name}</strong> ` : ''}${snippet(q)}</button>` : ''}
      <span class="text">${m.deleted ? 'Message deleted' : m.text}</span>
      <small class="meta">${m.edited ? 'edited · ' : ''}${clock(m.time)}</small>
    </div>
    ${status ? html`<small class="status">${status}</small>` : ''}
  </div>`;
}

$msgs.addEventListener('click', (e) => {
  const j = e.target.closest('[data-jump]');
  if (!j) return;
  const el = $msgs.querySelector(`[data-id="${CSS.escape(j.dataset.jump)}"]`);
  if (el) { el.scrollIntoView({ block: 'center', behavior: 'smooth' }); el.classList.add('flash'); setTimeout(() => el.classList.remove('flash'), 1200); }
});

function menuFor(m) {
  if (!m || m.deleted) return [];
  const can = state.hist.contact && state.hist.ready;
  const items = [
    { label: 'Reply', icon: 'back', disabled: !can, onSelect: () => { state.editing = null; state.reply = m; renderCtx(); $text.focus(); } },
    { label: 'Copy text', icon: 'copy', onSelect: () => navigator.clipboard?.writeText(m.text).then(() => toast('Copied'), fail) },
  ];
  if (m.me) {
    items.push({ separator: true },
      { label: 'Edit', icon: 'edit', disabled: !can, onSelect: () => { state.reply = null; state.editing = m; $text.value = m.text; renderCtx(); autosize(); $text.focus(); } },
      { label: 'Delete for everyone', icon: 'trash', danger: true, disabled: !can, onSelect: () => remove(m) });
  }
  return items;
}

contextMenu($msgs, (e) => menuFor(byId(e.target.closest('[data-id]')?.dataset.id)));
$msgs.addEventListener('keydown', (e) => {
  if (e.key !== 'Enter' && e.key !== 'ContextMenu') return;
  const row = e.target.closest('[data-id]');
  if (!row) return;
  e.preventDefault();
  const r = row.querySelector('.bubble').getBoundingClientRect();
  showMenu(menuFor(byId(row.dataset.id)), { x: r.left, y: r.bottom });
});

async function remove(m) {
  if (!confirm('Delete this message for everyone?')) return;
  try { await call('raychat.delete', { with: state.cur, id: m.id }); await loadHistory(); refreshList(); } catch (e) { fail(e); }
}

$('more').addEventListener('click', (e) => {
  const h = state.hist;
  if (!h) return;
  showMenu([
    { label: 'Verify keys', icon: 'lock', onSelect: () => showKeys(h.person) },
    { label: 'Export as Markdown', icon: 'download', onSelect: () => exportChat(h.person) },
  ], { anchor: e.currentTarget });
});

async function exportChat(person) {
  try {
    const out = await call('raychat.export', { with: person });
    // In the Android app a WebView cannot save a blob: hand the text to Android's share sheet.
    if (globalThis.RaychatAndroid?.share) { globalThis.RaychatAndroid.share(out.filename, out.markdown); return; }
    const url = URL.createObjectURL(new Blob([out.markdown], { type: 'text/markdown' }));
    const a = document.createElement('a');
    a.href = url; a.download = out.filename;
    document.body.append(a); a.click(); a.remove();
    setTimeout(() => URL.revokeObjectURL(url), 1000);
  } catch (e) { fail(e); }
}

// ---------- keys ----------

async function showKeys(person) {
  const dlg = $('keys');
  try {
    const mine = await call('raychat.keys', {});
    const theirs = person ? await call('raychat.keys', { with: person }) : null;
    const list = (k) => html`<h3 class="group-title">${k.person === mine.person ? 'Your devices' : k.name + "'s devices"}</h3>
      <div class="list">${k.keys.length ? k.keys.map((d) => html`<div class="keyrow" data-item>
        <span class="row-title">${d.device_name || 'Device'}${d.current ? html` <span class="badge">this device</span>` : ''}</span>
        <code class="fp">${d.fingerprint}</code></div>`) : html`<div class="keyrow muted" data-item>No keys yet.</div>`}</div>`;
    render($('keys-body'), html`<p class="muted">Messages are sealed to each device's key (${mine.suite}). To be sure nobody is in between, compare these numbers with ${theirs ? theirs.name : 'the other person'} in person or on a call: they must match what their Raychat shows.</p>
      ${list(mine)}${theirs ? list(theirs) : ''}`);
    dlg.show();
  } catch (e) { fail(e); }
}
$('mykeys').addEventListener('click', () => showKeys(state.cur));

// ---------- composer ----------

function renderCtx() {
  const m = state.editing || state.reply;
  $ctx.hidden = !m;
  if (!m) return;
  render($ctx, html`<sol-icon name="${state.editing ? 'edit' : 'back'}"></sol-icon>
    <span class="grow"><strong>${state.editing ? 'Editing' : 'Replying to ' + (m.me ? 'yourself' : m.from_name)}</strong> ${snippet(m, 60)}</span>
    <button type="button" class="ghost icon-btn" id="ctx-x" aria-label="Cancel"><sol-icon name="close"></sol-icon></button>`);
  $('ctx-x').addEventListener('click', () => { if (state.editing) $text.value = ''; state.reply = state.editing = null; renderCtx(); autosize(); });
}

function autosize() {
  $text.style.height = 'auto';
  $text.style.height = Math.min($text.scrollHeight, 160) + 'px';
}
$text.addEventListener('input', autosize);
$text.addEventListener('keydown', (e) => {
  if (sendsOnKey(e)) { e.preventDefault(); $('compose').requestSubmit(); }
  if (e.key === 'Escape' && (state.reply || state.editing)) { if (state.editing) $text.value = ''; state.reply = state.editing = null; renderCtx(); }
});

let sending = false;
$('compose').addEventListener('submit', async (e) => {
  e.preventDefault();
  const text = $text.value;
  if (!text.trim() || sending || !state.cur) return;
  sending = true;
  try {
    if (state.editing) await call('raychat.edit', { with: state.cur, id: state.editing.id, text });
    else await call('raychat.send', { to: state.cur, text, ...(state.reply ? { reply: state.reply.id } : {}) });
    $text.value = '';
    state.reply = state.editing = null;
    autosize();
    await loadHistory(true);
    refreshList();
  } catch (err) { fail(err); } finally { sending = false; }
});

// ---------- data ----------

async function refreshList() {
  try {
    const out = await call('raychat.conversations', {});
    state.convs = out.conversations;
    renderConvs();
    document.title = (() => { const n = state.convs.reduce((s, c) => s + c.unread, 0); return n ? `(${n}) Raychat` : 'Raychat'; })();
  } catch (e) { fail(e); }
}

// Changes are pushed: any entry in a Raychat feed (a message, a receipt, a key) or a contact
// change refreshes what is shown. Bursts are coalesced into one refresh.
let pending = 0;
function changed() {
  clearTimeout(pending);
  pending = setTimeout(() => { refreshList(); if (state.cur) loadHistory(); }, 60);
}
events({ people: true }, (ev) => { if (ev.type !== 'theme') changed(); });
document.addEventListener('visibilitychange', () => { if (document.visibilityState === 'visible' && state.hist?.unread) loadHistory(); });

await refreshList();
if (state.cur && state.convs.some((c) => c.person === state.cur)) open(state.cur);
else state.cur = null;

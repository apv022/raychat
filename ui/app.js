// Raychat UI. It only calls actions (sol.call); the backend holds the keys and decrypts. Every
// value that came from data reaches the DOM through html`` (escaped). Decrypted messages are
// never written to localStorage or any other browser storage: they live in this page only.
import { call, html, render } from '/sol.js';
import { toast, contextMenu, showMenu } from '/kit/kit.js';
import { layout, listTime, clock, snippet, sendsOnKey, split, matches, labels, chatLine, presence, isChat } from '/lib.js';

const $ = (id) => document.getElementById(id);
const $app = $('app'), $convs = $('convs'), $q = $('q'), $chat = $('chat'), $none = $('none');
const $newchat = $('newchat'), $paneHead = $('pane-head');
const $msgs = $('msgs'), $scroll = $('scroll'), $text = $('text'), $ctx = $('ctx'), $who = $('who'), $notes = $('notes');

const state = {
  convs: [],
  me: null, // {person, name, avatar}: how Sol shows me now
  cur: null, // person id of the open conversation
  wanted: null, // person id from the link (#<person id>) that is not in the list (yet)
  hist: null,
  reply: null, // message being answered
  editing: null, // message being edited
  query: '',
  pane: 'chats', // the sidebar shows 'chats' (conversations) or 'new' (contacts to start one with)
  waitingOpen: false, // whether the "Waiting for a Raychat key" group is expanded
};

const fail = (e) => toast(e?.message || String(e), { kind: 'error' });
const byId = (id) => state.hist?.messages.find((m) => m.id === id);

// ---------- conversation list: Chats and New chat ----------
//
// Chats lists conversations (raychat.conversations rows with history, including ones that are
// no longer paired). New chat lists Sol contacts never written to: ready ones first, those with
// no Raychat key on a listed device under a collapsed group. Nothing here sends, invites or
// creates a feed; picking someone only opens the conversation view.

function convRow(c, names, sub) {
  return html`<button type="button" class="conv" role="listitem" data-person="${c.person}" aria-current="${c.person === state.cur ? 'page' : 'false'}">
      <sol-avatar name="${c.name}" id="${c.person}" src="${c.avatar || ''}" ${c.online ? html`online` : ''}></sol-avatar>
      <span class="conv-main">
        <span class="conv-top"><strong class="conv-name">${names.get(c.person)}</strong><small class="conv-time">${listTime(c.time)}</small></span>
        <span class="conv-sub">${sub}</span>
      </span>
      ${c.unread ? html`<span class="badge tint" aria-label="${c.unread} unread">${c.unread}</span>` : ''}
    </button>`;
}

function renderConvs() {
  const { chats, ready, waiting } = split(state.convs);
  const names = labels(state.convs);
  const q = state.query;
  if (state.pane === 'chats') {
    const rows = chats.filter((c) => matches(c, q));
    if (rows.length) {
      render($convs, html`<div role="list" aria-label="Chats">${rows.map((c) => convRow(c, names, c.last && c.contact ? chatLine(c) : html`<em>${chatLine(c)}</em>`))}</div>`);
    } else if (q) {
      render($convs, html`<div class="empty small"><p>No chats match.</p></div>`);
    } else if (ready.length || waiting.length) {
      render($convs, html`<div class="empty small"><p>No chats yet.</p><button type="button" class="primary" data-action="new">Start a new chat</button></div>`);
    } else {
      render($convs, html`<div class="empty small"><p>No contacts yet. Pair with someone in Sol, then write to them here. Raychat needs no account and no separate pairing.</p></div>`);
    }
    return;
  }
  const r = ready.filter((c) => matches(c, q)), w = waiting.filter((c) => matches(c, q));
  const parts = [];
  if (r.length) parts.push(html`<div role="list" aria-label="Ready to message">${r.map((c) => convRow(c, names, presence(c)))}</div>`);
  if (w.length) {
    parts.push(html`<details class="waiting" ${state.waitingOpen ? html`open` : ''}>
      <summary>Waiting for a Raychat key <span class="badge">${w.length}</span></summary>
      <p class="hint">These people are paired with you in Sol, but none of their devices has a Raychat key yet, so there is nothing to encrypt to. The key arrives when they open Raychat on one of their devices, and they move up to the list above by themselves. Raychat doesn't message or invite anyone for you.</p>
      <div role="list" aria-label="Waiting for a Raychat key">${w.map((c) => convRow(c, names, html`<em>Waiting for a Raychat key</em>`))}</div>
    </details>`);
  }
  if (!parts.length) {
    const msg = q ? 'Nobody by that name.' : state.convs.some((c) => c.contact)
      ? 'Everyone you are paired with already has a chat.'
      : 'No contacts yet. Pair with someone in Sol, then they show up here. Raychat needs no account and no separate pairing.';
    parts.push(html`<div class="empty small"><p>${msg}</p></div>`);
  }
  render($convs, html`${parts}`);
}

// Me, as Sol shows me now (name and picture follow Sol's profile). Display only: the chat
// identity is the person id and the keys, which a rename never touches.
function renderMe() {
  const m = state.me;
  if (!m?.name) { render($('me'), html``); return; }
  render($('me'), html`<sol-avatar name="${m.name}" id="${m.person}" src="${m.avatar || ''}"></sol-avatar><span class="me-name">${m.name}</span>`);
}

// One listener each, on containers that outlive every render.
$convs.addEventListener('click', (e) => {
  if (e.target.closest('[data-action="new"]')) { setPane('new'); return; }
  const b = e.target.closest('[data-person]');
  if (b) open(b.dataset.person);
});
// toggle does not bubble: listen in the capture phase to remember the group's state.
$convs.addEventListener('toggle', (e) => { if (e.target.matches?.('details.waiting')) state.waitingOpen = e.target.open; }, true);
$q.addEventListener('input', () => { state.query = $q.value.trim(); renderConvs(); });

/** Shows Chats or New chat in the sidebar. The search box filters the shown pane only. */
function setPane(pane, focus = true) {
  if (state.pane === pane) return;
  state.pane = pane;
  state.query = '';
  $q.value = '';
  const label = pane === 'new' ? 'Search contacts' : 'Search chats';
  $q.placeholder = label;
  $q.setAttribute('aria-label', label);
  $paneHead.hidden = pane !== 'new';
  $newchat.setAttribute('aria-pressed', String(pane === 'new'));
  renderConvs();
  if (focus) (pane === 'new' ? $('pane-back') : $newchat).focus({ preventScroll: true });
}
$newchat.addEventListener('click', () => setPane(state.pane === 'new' ? 'chats' : 'new'));
$('pane-back').addEventListener('click', () => setPane('chats'));
// Escape leaves New chat for Chats, unless the search box has text to clear first (the
// browser's own Escape on a search field). Menus and dialogs live outside the sidebar.
$('side').addEventListener('keydown', (e) => {
  if (e.key !== 'Escape' || state.pane !== 'new' || e.defaultPrevented) return;
  if (e.target === $q && $q.value) return;
  e.preventDefault();
  setPane('chats');
});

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
  if (state.pane === 'new') { setPane('chats', false); return true; }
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

// The header names the person (with a short id when the name repeats) and shows presence
// apart from readiness: an offline contact with a key can still be written to; Sol delivers
// when one of their devices is back.
function whoHTML(name, person) {
  const c = state.convs.find((x) => x.person === person);
  const p = presence(c);
  return html`<sol-avatar name="${name}" id="${person}" src="${c?.avatar || ''}" ${c?.online ? html`online` : ''}></sol-avatar>
  <span><strong>${labels(state.convs).get(person) || name}</strong><small class="muted">${p ? html`<span class="presence">${p}</span> · ` : ''}<sol-icon name="lock"></sol-icon> End-to-end encrypted</small></span>`;
}

function renderChat() {
  const h = state.hist;
  $none.hidden = true;
  $chat.hidden = false;
  render($who, whoHTML(h.name, h.person));
  const notes = [];
  if (!h.contact) notes.push(html`<div class="banner">You are no longer paired with ${h.name}. You can read this conversation but not write.</div>`);
  else if (!h.ready) notes.push(html`<div class="banner">Waiting for a Raychat key: none of ${h.name}'s devices has one yet, so there is nothing to encrypt to. It arrives when they open Raychat on one of their devices, and then you can write. Anything you typed stays here.</div>`);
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
  // Disabling keeps the textarea's value, so a draft survives a key going away and coming back.
  const can = h.contact && h.ready;
  $text.disabled = !can;
  $('send').disabled = !can;
  $text.placeholder = can ? 'Message' : !h.contact ? 'Not paired, so you can only read' : 'Waiting for a Raychat key';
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
  if (!text.trim() || sending || !state.cur || !state.hist?.contact || !state.hist?.ready) return;
  sending = true;
  try {
    if (state.editing) await call('raychat.edit', { with: state.cur, id: state.editing.id, text });
    else await call('raychat.send', { to: state.cur, text, ...(state.reply ? { reply: state.reply.id } : {}) });
    $text.value = '';
    state.reply = state.editing = null;
    autosize();
    await loadHistory(true);
    await refreshList();
    // The first message makes a New chat contact a chat: show them where they now are.
    if (state.pane === 'new' && state.convs.some((c) => c.person === state.cur && isChat(c))) setPane('chats', false);
  } catch (err) { fail(err); } finally { sending = false; }
});

// ---------- data ----------

async function refreshList() {
  try {
    const out = await call('raychat.conversations', {});
    state.convs = out.conversations;
    state.me = out.me;
    renderMe();
    renderConvs();
    // A link's person who was not in the list when it opened may be by now.
    if (state.wanted && hashPerson() === state.wanted && state.convs.some((c) => c.person === state.wanted)) openFromHash();
    document.title = (() => { const n = state.convs.reduce((s, c) => s + c.unread, 0); return n ? `(${n}) Raychat` : 'Raychat'; })();
  } catch (e) { fail(e); }
}

// Changes are pushed: any entry in a Raychat feed (a message, a receipt, a key) or a contact
// change refreshes what is shown. Bursts are coalesced into one refresh.
let pending = 0;
function changed() {
  clearTimeout(pending);
  // The chat header uses the directory snapshot for names and avatars.
  pending = setTimeout(async () => { await refreshList(); if (state.cur) await loadHistory(); }, 60);
}
// The SDK events helper does not expose open. Reconcile after each connection
// so pairing and profile changes between the initial read and subscription
// (or while disconnected) cannot leave the conversation stale.
const stream = new EventSource('/_sol/v1/events?people=1');
for (const type of ['open', 'entry', 'feed', 'person']) stream.addEventListener(type, changed);
document.addEventListener('visibilitychange', () => { if (document.visibilityState === 'visible' && state.hist?.unread) loadHistory(); });

// A link to Raychat is <app URL>#<person id> (Sol's person page "Message"): a fresh load and a
// hashchange while the page is open both land here. A person we know opens their conversation
// (ready or not: the chat itself says "Waiting for a Raychat key"); one we don't know shows what
// is going on instead of a blank or another chat, and opens by itself if they show up (a contact
// still syncing) while the link is still the page's address.
function hashPerson() {
  try { return decodeURIComponent(location.hash.slice(1)).trim(); } catch { return ''; }
}

function showMissing(person) {
  state.cur = null;
  state.hist = null;
  state.wanted = person;
  $chat.hidden = true;
  $none.hidden = false;
  $app.dataset.view = 'chat';
  render($none, html`<sol-icon name="send"></sol-icon><h3 id="missing-title">This person isn't in Raychat yet</h3>
    <p>Raychat found nobody with that id among the people you are paired with in Sol. If you just paired, give Sol a moment to sync and this opens by itself. Otherwise pair with them in Sol first; Raychat needs no account of its own.</p>
    <button type="button" id="missing-back" class="primary">Back to chats</button>`);
  $('missing-back').addEventListener('click', () => { state.wanted = null; $app.dataset.view = 'list'; history.replaceState(null, '', location.pathname + location.search); renderConvs(); });
  renderConvs();
}

function openFromHash() {
  const person = hashPerson();
  if (!person) { state.wanted = null; return; }
  if (person === state.cur) return;
  const c = state.convs.find((x) => x.person === person);
  if (!c) { showMissing(person); return; }
  state.wanted = null;
  if (!isChat(c)) setPane('new', false); else if (state.pane === 'new') setPane('chats', false);
  open(person);
}
addEventListener('hashchange', openFromHash);
await refreshList();
openFromHash();

// Raychat UI. It only calls actions (sol.call); the backend holds the keys and decrypts. Every
// value that came from data reaches the DOM through html`` (escaped). Decrypted messages are
// never written to localStorage or any other browser storage: they live in this page only.
import './icons.js'; // before the kit, so the page's own icons find Raychat's
import { call, events, html, render } from '/sol.js';
import { toast, contextMenu, showMenu } from '/kit/kit.js';
import { layout, listTime, clock, snippet, sendsOnKey, split, matches, labels, chatLine, presence, isChat } from '/lib.js';
import { createRecorder, createPlayer, liveWave, waveBytes, dur } from '/voice.js';
import { createOutbox, xhrUpload, sizeText, nameOf } from '/outbox.js';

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
  tray: [], // files picked for the open conversation, not sent yet: {key, blob, name, type, size, url, upload?}
  trayFor: null, // the conversation the tray belongs to
  voiceFor: null, // the conversation a voice message is being recorded in or reviewed for
  shared: null, // files another app shared into Raychat, waiting for a chat to be picked
  sharedText: null, // text another app shared, put in the composer when a chat opens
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
  if (state.cur !== person) {
    state.reply = state.editing = null; state.hist = null; $text.value = '';
    rec.leave('hidden'); // the mic never stays on for a chat that is not shown
  }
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
  // Until the history says whether we can write here, the composer waits (renderChat enables it).
  if (!state.hist) for (const id of ['text', 'send', 'attach', 'mic']) $(id).disabled = true;
  loadHistory(true).then(() => {
    if (state.shared && state.hist?.ready) takeShared();
    renderButtons();
    $text.focus({ preventScroll: true });
  });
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
  const shown = new Set(h.messages.map((m) => m.id));
  outbox.settle(shown);
  const pending = outbox.for(h.person);
  if (!h.messages.length && !pending.length) {
    render($msgs, html`<div class="empty small"><p>No messages yet. Say hello.</p></div>`);
  } else {
    render($msgs, html`${layout(h.messages).map((r) => r.day ? html`<div class="day" role="separator">${r.day}</div>` : bubble(r, r.msg.id === lastMine))}${pending.map(outgoing)}`);
  }
  mountMedia();
  // Disabling keeps the textarea's value, so a draft survives a key going away and coming back.
  const can = h.contact && h.ready;
  $text.disabled = !can;
  $('send').disabled = !can;
  $('attach').disabled = !can;
  $('mic').disabled = !can;
  $text.placeholder = can ? 'Message' : !h.contact ? 'Not paired, so you can only read' : 'Waiting for a Raychat key';
  renderCtx();
  renderTray();
  renderVoice();
}

// ---------- attachments in the conversation ----------
//
// Files are served decrypted by the backend at f.url (same origin, Range works). render()
// rebuilds the list on every change, so players and pictures are kept by URL and moved into
// their slot again (mountMedia): one that is playing keeps playing, and nothing is fetched twice.
// Only images, voice and audio/video the backend serves as media show inline; every other file is
// a card with Save, never opened in the page.

const media = new Map(); // url → {el, player?}

function fileCard(m, f) {
  const icon = f.kind === 'video' ? 'video' : f.kind === 'audio' ? 'music' : f.kind === 'image' ? 'image' : 'file';
  return html`<div class="att-file">
    <sol-icon name="${icon}"></sol-icon>
    <span class="att-name"><strong>${f.name}</strong><small>${sizeText(f.size)}</small></span>
    <button type="button" class="plain icon-btn" data-save="${m.id}" aria-label="Save ${f.name}"><sol-icon name="download"></sol-icon></button>
  </div>`;
}

function attachment(m) {
  const f = m.file;
  if (!f) return '';
  if (f.kind === 'voice') return html`<span class="media voice" data-media="${f.url}" data-kind="voice" data-ms="${f.duration_ms || 0}" data-wave="${(f.wave || []).join(',')}" data-label="Voice message from ${m.me ? 'you' : m.from_name}"></span>`;
  if (f.kind === 'audio') return html`${fileCard(m, f)}<span class="media audio" data-media="${f.url}" data-kind="audio" data-ms="0" data-wave="" data-label="${f.name}"></span>`;
  if (f.kind === 'video') return html`<span class="media video" data-media="${f.url}" data-kind="video" data-label="${f.name}"></span>${fileCard(m, f)}`;
  if (f.kind === 'image' && f.size <= IMAGE_INLINE) return html`<button type="button" class="media image" data-media="${f.url}" data-kind="image" data-label="${f.name}" data-pic="${m.id}" aria-label="Open picture ${f.name}"></button>`;
  return fileCard(m, f);
}
const IMAGE_INLINE = 12 * 1024 * 1024; // larger pictures are a card: no surprise download of a huge file

function mountMedia() {
  const used = new Set();
  for (const slot of $msgs.querySelectorAll('[data-media]')) {
    const url = slot.dataset.media;
    used.add(url);
    let m = media.get(url);
    if (!m) {
      if (slot.dataset.kind === 'video') {
        const v = document.createElement('video');
        v.controls = true; v.preload = 'metadata'; v.className = 'att-media'; v.setAttribute('playsinline', '');
        v.setAttribute('aria-label', slot.dataset.label || 'Video');
        v.src = url;
        m = { el: v, video: v };
      } else if (slot.dataset.kind === 'voice' || slot.dataset.kind === 'audio') {
        const p = createPlayer(document, { src: url, ms: Number(slot.dataset.ms), wave: slot.dataset.wave ? slot.dataset.wave.split(',').map(Number) : [], label: slot.dataset.label,
          onError: () => m.el.classList.add('failed') });
        m = { el: p.el, player: p };
        const why = document.createElement('button');
        why.type = 'button'; why.className = 'plain media-retry'; why.textContent = "Not here yet: the sender's devices are offline. Try again";
        why.addEventListener('click', () => { p.el.classList.remove('failed'); p.retry(); p.play(); });
        p.el.append(why);
      } else {
        const img = document.createElement('img');
        img.alt = slot.dataset.label || '';
        img.decoding = 'async';
        const box = document.createElement('span');
        box.className = 'img-box';
        const why = document.createElement('span');
        why.className = 'media-retry';
        why.textContent = "Picture not here yet: the sender's devices are offline. Tap to try again";
        img.addEventListener('error', () => box.classList.add('failed'));
        img.addEventListener('load', () => box.classList.remove('failed'));
        box.append(img, why);
        img.src = url;
        m = { el: box, img };
      }
      media.set(url, m);
    }
    slot.append(m.el);
    m.player?.paint();
  }
  for (const [url, m] of media) {
    if (used.has(url)) continue;
    m.player?.destroy();
    if (m.video) { m.video.pause(); m.video.removeAttribute('src'); m.video.load(); }
    media.delete(url);
  }
}

$msgs.addEventListener('click', (e) => {
  // (#app carries data-view for the layout, so pictures use data-pic.)
  const img = e.target.closest('[data-pic]');
  if (img) {
    const m = media.get(img.dataset.media);
    if (m?.el.classList.contains('failed')) { m.el.classList.remove('failed'); m.img.src = img.dataset.media + '?r=' + Date.now(); return; }
    viewPicture(byId(img.dataset.pic));
    return;
  }
  const save = e.target.closest('[data-save]');
  if (save) { saveFile(byId(save.dataset.save)); return; }
  const out = e.target.closest('[data-out]');
  if (out) {
    const id = out.dataset.out;
    if (out.dataset.act === 'retry') outbox.retry(id);
    else if (out.dataset.act === 'cancel') outbox.cancel(id);
  }
});

function viewPicture(m) {
  if (!m?.file) return;
  render($('picture-body'), html`<img class="picture-full" src="${m.file.url}" alt="${m.file.name}">
    <div class="picture-bar"><span class="muted">${m.file.name} · ${sizeText(m.file.size)}</span><button type="button" class="ghost" id="picture-save"><sol-icon name="download"></sol-icon> Save</button></div>`);
  $('picture-save').addEventListener('click', () => saveFile(m));
  $('picture').show();
}

/**
 * Saves a file where the person chooses. In the Android app the APK saves it (Downloads) or
 * hands it to another app; in a browser it is a download of the decrypted file. Either way the
 * saved copy is the person's own and stays if the message is deleted later.
 */
function saveFile(m) {
  const f = m?.file;
  if (!f) return;
  if (globalThis.RaychatAndroid?.saveFile) { globalThis.RaychatAndroid.saveFile(f.url, f.name, f.mime || ''); return; }
  const a = document.createElement('a');
  a.href = f.url + '?dl=1'; a.download = f.name;
  document.body.append(a); a.click(); a.remove();
}

/** A message on its way: what it holds and how far it got. */
function outgoing(it) {
  const f = it.file;
  const pct = Math.round((it.progress || 0) * 100);
  const state = it.state === 'uploading' ? html`<span class="out-state"><progress max="100" value="${pct}" aria-label="Uploading ${f?.name || ''}"></progress> ${pct}% · <button type="button" class="link" data-out="${it.id}" data-act="cancel">Cancel</button></span>`
    : it.state === 'failed' ? html`<span class="out-state failed" role="alert">${it.error || 'Not sent.'} ${it.canRetry ? html`<button type="button" class="link" data-out="${it.id}" data-act="retry">Try again</button> · ` : ''}<button type="button" class="link" data-out="${it.id}" data-act="cancel">Remove</button></span>`
    : html`<span class="out-state">Sending…</span>`;
  const what = f ? (f.kind === 'voice' ? html`<span class="att-file"><sol-icon name="rc-mic"></sol-icon><span class="att-name"><strong>Voice message</strong><small>${dur(f.ms)}</small></span></span>`
    : html`<span class="att-file"><sol-icon name="${f.type?.startsWith('image/') ? 'image' : 'file'}"></sol-icon><span class="att-name"><strong>${f.name}</strong><small>${sizeText(f.size)}</small></span></span>`) : '';
  return html`<div class="msg me first last pending ${it.state}" data-out-id="${it.id}">
    <div class="bubble">${what}${it.text ? html`<span class="text">${it.text}</span>` : ''}</div>
    <small class="status">${state}</small>
  </div>`;
}

function bubble({ msg: m, first, last }, isLastMine) {
  const q = m.reply ? byId(m.reply) : null;
  const status = isLastMine ? (state.hist.read_by_them === m.id ? 'Read' : 'Sent') : '';
  const kind = m.file && !m.deleted ? ' has-' + m.file.kind : '';
  return html`<div class="msg ${m.me ? 'me' : 'them'} ${first ? 'first' : ''} ${last ? 'last' : ''}" data-id="${m.id}">
    <div class="bubble ${m.deleted ? 'deleted' : ''}${kind}" tabindex="0">
      ${m.reply ? html`<button type="button" class="quote" data-jump="${m.reply}">${q ? html`<strong>${q.me ? 'You' : q.from_name}</strong> ` : ''}${snippet(q)}</button>` : ''}
      ${m.deleted ? '' : attachment(m)}
      ${m.deleted ? html`<span class="text">Message deleted</span>` : m.text ? html`<span class="text">${m.text}</span>` : ''}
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
  ];
  if (m.text) items.push({ label: 'Copy text', icon: 'copy', onSelect: () => navigator.clipboard?.writeText(m.text).then(() => toast('Copied'), fail) });
  if (m.file) items.push({ label: 'Save file', icon: 'download', onSelect: () => saveFile(m) });
  if (m.file && globalThis.RaychatAndroid?.openFile) items.push({ label: 'Open with…', icon: 'share', onSelect: () => globalThis.RaychatAndroid.openFile(m.file.url, m.file.name, m.file.mime || '') });
  if (m.me) {
    items.push({ separator: true });
    if (m.text) items.push({ label: m.file ? 'Edit caption' : 'Edit', icon: 'edit', disabled: !can, onSelect: () => { state.reply = null; state.editing = m; $text.value = m.text; renderCtx(); autosize(); $text.focus(); } });
    items.push(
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

// Send or mic: the mic shows while there is nothing to send, like any messenger.
function renderButtons() {
  const has = $text.value.trim() !== '' || (state.tray.length > 0 && state.trayFor === state.cur) || !!state.editing;
  $('send').hidden = !has;
  $('mic').hidden = has;
}
$text.addEventListener('input', renderButtons);

$('compose').addEventListener('submit', async (e) => {
  e.preventDefault();
  const h = state.hist;
  if (!state.cur || !h?.contact || !h?.ready) return;
  const text = $text.value;
  const files = state.trayFor === state.cur ? state.tray : [];
  if (state.editing) {
    if (!text.trim()) return;
    try { await call('raychat.edit', { with: state.cur, id: state.editing.id, text }); } catch (err) { fail(err); return; }
    $text.value = '';
    state.editing = null;
    autosize();
    renderButtons();
    await loadHistory(true);
    refreshList();
    return;
  }
  if (!text.trim() && !files.length) return;
  const to = state.cur, reply = state.reply?.id || '';
  // One file takes the text as its caption; with several, the text goes first on its own.
  const caption = files.length === 1 ? text.trim() ? text : '' : '';
  if (text.trim() && files.length !== 1) outbox.add({ to, text, reply });
  files.forEach((f, i) => outbox.add({ to, text: i === 0 ? caption : '', reply: i === 0 && files.length === 1 ? reply : '', upload: f.upload,
    file: { blob: f.blob, name: f.name, type: f.type, size: f.size } }));
  for (const f of files) if (f.url) URL.revokeObjectURL(f.url);
  state.tray = []; state.trayFor = null;
  $text.value = '';
  state.reply = null;
  autosize();
  renderCtx();
  renderButtons();
  renderChat();
  $scroll.scrollTop = $scroll.scrollHeight;
});

// ---------- the outbox ----------

let outboxFrame = 0;
const outbox = createOutbox({
  call,
  upload: (blob, meta, onProgress) => xhrUpload(blob, meta, onProgress),
  onChange: () => { // progress comes many times a second: draw at most 20 times a second
    if (outboxFrame) return;
    outboxFrame = setTimeout(() => { outboxFrame = 0; if (state.hist) renderChat(); }, 50);
  },
  onSent: async (it) => {
    if (state.cur === it.to) await loadHistory(true);
    await refreshList();
    // The first message makes a New chat contact a chat: show them where they now are.
    if (state.pane === 'new' && state.convs.some((c) => c.person === state.cur && isChat(c))) setPane('chats', false);
  },
});
addEventListener('beforeunload', (e) => { if (outbox.busy) e.preventDefault(); });

// ---------- the attachment tray ----------

function addFiles(list) {
  if (!state.cur || !state.hist?.contact || !state.hist?.ready) return;
  if (state.trayFor !== state.cur) clearTray();
  state.trayFor = state.cur;
  for (const blob of list) {
    if (!blob) continue;
    const name = nameOf(blob);
    state.tray.push({ key: Math.random().toString(36).slice(2), blob, name, type: blob.type || '', size: blob.size,
      url: /^image\/(png|jpeg|gif|webp)$/.test(blob.type) ? URL.createObjectURL(blob) : '' });
  }
  renderTray();
  renderButtons();
  $text.focus({ preventScroll: true });
}

function clearTray() {
  for (const f of state.tray) if (f.url) URL.revokeObjectURL(f.url);
  state.tray = []; state.trayFor = null;
}

function renderTray() {
  const $tray = $('tray');
  const files = state.trayFor === state.cur ? state.tray : [];
  $tray.hidden = !files.length;
  if (!files.length) { render($tray, html``); return; }
  render($tray, html`${files.map((f) => html`<div class="chip" data-key="${f.key}">
    ${f.url ? html`<img src="${f.url}" alt="">` : html`<sol-icon name="${f.type.startsWith('audio/') ? 'music' : f.type.startsWith('video/') ? 'video' : 'file'}"></sol-icon>`}
    <span class="att-name"><strong>${f.name}</strong><small>${sizeText(f.size)}</small></span>
    <button type="button" class="plain icon-btn" data-untray="${f.key}" aria-label="Remove ${f.name}"><sol-icon name="close"></sol-icon></button>
  </div>`)}`);
}
$('tray').addEventListener('click', (e) => {
  const x = e.target.closest('[data-untray]');
  if (!x) return;
  const i = state.tray.findIndex((f) => f.key === x.dataset.untray);
  if (i >= 0) { if (state.tray[i].url) URL.revokeObjectURL(state.tray[i].url); state.tray.splice(i, 1); }
  renderTray();
  renderButtons();
});

$('attach').addEventListener('click', () => $('file').click());
$('file').addEventListener('change', () => { addFiles([...$('file').files]); $('file').value = ''; });
// Pasting a picture or file into the message box attaches it.
$text.addEventListener('paste', (e) => {
  const files = [...(e.clipboardData?.files || [])];
  if (files.length) { e.preventDefault(); addFiles(files); }
});
// Dropping files anywhere on the open conversation attaches them.
let dragDepth = 0;
$chat.addEventListener('dragenter', (e) => { if ([...(e.dataTransfer?.types || [])].includes('Files')) { dragDepth++; $chat.classList.add('dropping'); e.preventDefault(); } });
$chat.addEventListener('dragover', (e) => { if ([...(e.dataTransfer?.types || [])].includes('Files')) { e.preventDefault(); e.dataTransfer.dropEffect = 'copy'; } });
$chat.addEventListener('dragleave', () => { if (--dragDepth <= 0) { dragDepth = 0; $chat.classList.remove('dropping'); } });
$chat.addEventListener('drop', (e) => {
  dragDepth = 0; $chat.classList.remove('dropping');
  const files = [...(e.dataTransfer?.files || [])];
  if (!files.length) return;
  e.preventDefault();
  addFiles(files);
});

// ---------- voice messages ----------
//
// Mic → recording (live waveform, timer, Stop, Discard) → review (listen, Send, Discard). Nothing
// is sent until Send. A recording belongs to the conversation it was made in: switching chats or
// the page hiding stops it (the mic goes off) and keeps the clip to review there.

const rec = createRecorder({
  secure: globalThis.isSecureContext || /^(localhost|127\.0\.0\.1)$|\.localhost$/.test(location.hostname),
  getUserMedia: navigator.mediaDevices?.getUserMedia ? (c) => navigator.mediaDevices.getUserMedia(c) : undefined,
  MediaRecorder: globalThis.MediaRecorder,
  onChange: () => renderVoice(),
});
let live = null, levels = [], reviewPlayer = null, voiceKey = '';

function renderVoice() {
  const v = rec.view();
  const $v = $('voice'), $row = $('row');
  const here = state.voiceFor === state.cur || v.phase === 'idle' || v.phase === 'error';
  const active = here && v.phase !== 'idle';
  $row.hidden = active && v.phase !== 'error';
  $v.hidden = !(active || (here && v.message));
  const key = [v.phase, v.message, v.url, here].join('|');
  const $clock = $v.querySelector('[data-clock]');
  if (key === voiceKey) { if ($clock) $clock.textContent = dur(v.elapsed); return; }
  voiceKey = key;
  if (v.phase !== 'recording' && live) { levels = live.levels(); live.stop(); live = null; }
  reviewPlayer?.destroy(); reviewPlayer = null;
  if ($v.hidden) { render($v, html``); return; }
  switch (v.phase) {
    case 'asking':
      render($v, html`<span class="vbar-msg grow" role="status">Waiting for the microphone…</span><button type="button" class="ghost" data-v="discard">Cancel</button>`);
      break;
    case 'recording':
    case 'stopping':
      render($v, html`<button type="button" class="plain icon-btn danger" data-v="discard" aria-label="Discard the recording"><sol-icon name="trash"></sol-icon></button>
        <span class="rec-dot" aria-hidden="true"></span><span class="vclock" data-clock role="timer" aria-label="Recording time">${dur(v.elapsed)}</span>
        <canvas class="live-wave grow" aria-hidden="true"></canvas>
        <button type="button" class="primary icon-btn stop" data-v="stop" aria-label="Stop recording" ${v.phase === 'stopping' ? html`disabled` : ''}><span class="stop-sq"></span></button>`);
      if (v.phase === 'recording') { levels = []; live = liveWave($v.querySelector('canvas'), rec.stream); }
      $v.querySelector('[data-v="stop"]')?.focus({ preventScroll: true });
      break;
    case 'review':
      render($v, html`<button type="button" class="plain icon-btn danger" data-v="discard" aria-label="Discard the voice message"><sol-icon name="trash"></sol-icon></button>
        <span class="vslot grow"></span>
        <button type="button" class="primary icon-btn" data-v="send" aria-label="Send the voice message"><sol-icon name="send"></sol-icon></button>
        ${v.message ? html`<p class="vbar-note muted" role="status">${v.message}</p>` : ''}`);
      reviewPlayer = createPlayer(document, { src: v.url, ms: v.elapsed, wave: levels.length ? waveBytes(levels) : [], label: 'your voice message' });
      $v.querySelector('.vslot').append(reviewPlayer.el);
      $v.querySelector('[data-v="send"]').focus({ preventScroll: true });
      break;
    default: // idle or error with a message
      render($v, html`<span class="vbar-msg grow" role="status">${v.message}</span><button type="button" class="plain icon-btn" data-v="dismiss" aria-label="Close"><sol-icon name="close"></sol-icon></button>`);
  }
}

$('mic').addEventListener('click', () => {
  if (!state.cur || !state.hist?.contact || !state.hist?.ready) return;
  if (state.voiceFor && state.voiceFor !== state.cur && rec.view().phase !== 'idle') rec.discard();
  state.voiceFor = state.cur;
  rec.record();
});
$('voice').addEventListener('click', (e) => {
  const act = e.target.closest('[data-v]')?.dataset.v;
  if (act === 'stop') rec.stop();
  else if (act === 'discard') { rec.discard(); state.voiceFor = null; $text.focus({ preventScroll: true }); }
  else if (act === 'dismiss') rec.dismiss();
  else if (act === 'send') {
    const ms = rec.view().elapsed;
    const wave = levels.length ? waveBytes(levels) : [];
    const c = rec.take();
    if (!c) return;
    const to = state.voiceFor || state.cur;
    state.voiceFor = null;
    outbox.add({ to, reply: state.reply?.id || '', file: { blob: c.blob, name: 'Voice message' + c.ext, type: c.type, size: c.blob.size, kind: 'voice', ms, wave } });
    state.reply = null;
    renderCtx();
    $scroll.scrollTop = $scroll.scrollHeight;
    $text.focus({ preventScroll: true });
  }
});
document.addEventListener('visibilitychange', () => { if (document.visibilityState === 'hidden') rec.leave('hidden'); });
addEventListener('pagehide', () => rec.leave('hidden'));

// ---------- files shared in from another app (Android) ----------
//
// The APK uploads what another app shared (PUT /upload, as the page would) and hands the page
// what it got: [{upload, name, type, size}]. The person picks the chat, then sends as usual.
globalThis.raychatShared = (items) => {
  // Text shared from another app (a link, a note) goes into the composer, never sent by itself.
  const text = (items || []).filter((x) => x && typeof x.text === 'string').map((x) => x.text).join('\n').trim();
  if (text) state.sharedText = text;
  state.shared = (items || []).filter((x) => x && typeof x.upload === 'string');
  if (!state.shared.length && !state.sharedText) { state.shared = null; return; }
  if (!state.shared.length) state.shared = [];
  const what = state.shared.length === 1 ? state.shared[0].name : state.shared.length ? state.shared.length + ' files' : 'this';
  if (state.cur && state.hist?.ready) takeShared(); else { $app.dataset.view = 'list'; renderConvs(); toast(`Pick a chat to send ${what} to`); }
};
function takeShared() {
  const items = state.shared;
  state.shared = null;
  if (state.sharedText) {
    const t = $('text');
    t.value = t.value ? t.value + '\n' + state.sharedText : state.sharedText;
    state.sharedText = null;
    t.dispatchEvent(new Event('input'));
  }
  if (state.trayFor !== state.cur) clearTray();
  state.trayFor = state.cur;
  for (const x of items) state.tray.push({ key: x.upload, blob: null, upload: x.upload, name: String(x.name || 'file'), type: String(x.type || ''), size: Number(x.size) || 0, url: '' });
  renderTray();
  renderButtons();
}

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
  pending = setTimeout(() => { refreshList(); if (state.cur) loadHistory(); }, 60);
}
events({ people: true }, (ev) => { if (ev.type !== 'theme') changed(); });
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

// ---------- staying at the newest message ----------
//
// Pictures and players take their height only once they load. Someone reading the newest
// messages stays there as the list grows; someone scrolled back up is left where they are.
let stickToBottom = true;
$scroll.addEventListener('scroll', () => { stickToBottom = $scroll.scrollHeight - $scroll.scrollTop - $scroll.clientHeight < 60; }, { passive: true });
if (typeof ResizeObserver === 'function') {
  new ResizeObserver(() => { if (stickToBottom) $scroll.scrollTop = $scroll.scrollHeight; }).observe($msgs);
}

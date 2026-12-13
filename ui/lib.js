// Raychat UI helpers with no DOM: time labels and how messages group into bubbles. Tested in
// ui/test (a real browser, no Node).

const DAY = 86400000;
const startOfDay = (d) => new Date(d.getFullYear(), d.getMonth(), d.getDate());
const daysBetween = (a, b) => Math.round((startOfDay(b) - startOfDay(a)) / DAY);

/** "14:03" for a time of day, in the browser's locale. */
export function clock(t) {
  return new Date(t).toLocaleTimeString(undefined, { hour: 'numeric', minute: '2-digit' });
}

/** The time shown in the conversation list: the clock today, "Yesterday", a weekday this week, else a date. */
export function listTime(t, now = new Date()) {
  if (!t) return '';
  const d = new Date(t), n = daysBetween(d, now);
  if (n <= 0) return clock(d);
  if (n === 1) return 'Yesterday';
  if (n < 7) return d.toLocaleDateString(undefined, { weekday: 'short' });
  const opts = { month: 'short', day: 'numeric' };
  if (d.getFullYear() !== now.getFullYear()) opts.year = 'numeric';
  return d.toLocaleDateString(undefined, opts);
}

/** The heading between days in a conversation. */
export function dayLabel(t, now = new Date()) {
  const d = new Date(t), n = daysBetween(d, now);
  if (n <= 0) return 'Today';
  if (n === 1) return 'Yesterday';
  const opts = { weekday: 'long', month: 'long', day: 'numeric' };
  if (d.getFullYear() !== now.getFullYear()) opts.year = 'numeric';
  return d.toLocaleDateString(undefined, opts);
}

/** Messages closer than this from the same sender share a group (one name, tight spacing). */
export const GROUP_MS = 5 * 60 * 1000;

/**
 * Lays a conversation out: a {day} row whenever the day changes, then each message as
 * {msg, first, last}, where first/last mark the ends of a run from the same sender.
 */
export function layout(messages, now = new Date()) {
  const rows = [];
  let prev = null, day = '';
  messages.forEach((m, i) => {
    const t = new Date(m.time), key = startOfDay(t).getTime();
    if (String(key) !== day) { day = String(key); rows.push({ day: dayLabel(t, now) }); prev = null; }
    const next = messages[i + 1];
    const joins = (a, b) => a && b && a.from === b.from && Math.abs(new Date(b.time) - new Date(a.time)) < GROUP_MS &&
      startOfDay(new Date(a.time)).getTime() === startOfDay(new Date(b.time)).getTime();
    rows.push({ msg: m, first: !joins(prev, m), last: !joins(m, next) });
    prev = m;
  });
  return rows;
}

/** A one-line preview of a message for a reply quote. */
export function snippet(m, n = 90) {
  if (!m) return 'Message not loaded';
  if (m.deleted) return 'Message deleted';
  const t = String(m.text || '').replace(/\s+/g, ' ').trim();
  const r = [...t];
  return r.length > n ? r.slice(0, n - 1).join('') + '…' : t;
}

/** Whether the composer's key event sends: Enter without Shift, and not while an IME composes. */
export function sendsOnKey(e) {
  return e.key === 'Enter' && !e.shiftKey && !e.isComposing && e.keyCode !== 229;
}

// ---------- the conversation list: Chats and New chat ----------
//
// raychat.conversations gives one row per Sol contact plus every past conversation. The UI
// splits them: Chats are rows that hold a conversation, New chat is contacts never written to.
// Rows are keyed by the stable person id; names are labels only and may repeat.

/** Whether a conversations row is a conversation (it belongs in Chats, not New chat). */
export function isChat(c) {
  // has_history is the backend's word for it. A row from an older backend without the field
  // still counts by its last message time, and a row that is no longer a contact is only listed
  // because it has history.
  return Boolean(c.has_history || c.time || !c.contact);
}

const byName = (a, b) => a.name.localeCompare(b.name, undefined, { sensitivity: 'base' }) || (a.person < b.person ? -1 : a.person > b.person ? 1 : 0);

/**
 * Splits conversations rows into chats (the backend's order, newest first), ready (contacts
 * with a usable key and no conversation yet, by name) and waiting (contacts with no key on a
 * listed device yet, by name). A missing key says nothing about whether they installed anything.
 */
export function split(rows) {
  const chats = [], ready = [], waiting = [];
  for (const c of rows) {
    if (isChat(c)) chats.push(c);
    else if (c.ready) ready.push(c);
    else waiting.push(c);
  }
  ready.sort(byName);
  waiting.sort(byName);
  return { chats, ready, waiting };
}

/** Whether a row matches a search, by name, case-insensitively ("" matches everything). */
export function matches(c, q) {
  q = String(q || '').trim().toLocaleLowerCase();
  return !q || String(c.name || '').toLocaleLowerCase().includes(q);
}

/** The few characters of a person id shown to tell two people of the same name apart. */
export const shortId = (id) => String(id).replace(/[^A-Za-z0-9]/g, '').slice(-6);

/**
 * The label for each person id: their name, plus a short id when another row has the same
 * name (case-insensitively), so two contacts called "Sam" can be told apart.
 */
export function labels(rows) {
  const count = new Map();
  for (const c of rows) { const k = String(c.name).toLocaleLowerCase(); count.set(k, (count.get(k) || 0) + 1); }
  const out = new Map();
  for (const c of rows) out.set(c.person, count.get(String(c.name).toLocaleLowerCase()) > 1 ? `${c.name} · ${shortId(c.person)}` : c.name);
  return out;
}

/** The second line of a Chats row. A blank preview never hides a conversation. */
export function chatLine(c) {
  if (!c.contact) return 'No longer paired';
  if (c.last) return (c.last_me ? 'You: ' : '') + c.last;
  if (c.has_history) return "Earlier messages can't be read on this device";
  return 'No messages yet';
}

/** Presence for a conversation header: a separate signal from whether they can be written to. */
export function presence(c) {
  if (!c || !c.contact) return '';
  return c.online ? 'Online' : 'Offline';
}

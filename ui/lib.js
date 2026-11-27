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

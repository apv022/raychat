import { test, assert } from '/kit/testing.js';
import { layout, listTime, dayLabel, snippet, sendsOnKey, GROUP_MS, isChat, split, matches, labels, shortId, chatLine, presence } from '../lib.js';

const now = new Date(2026, 10, 26, 15, 0);
const at = (d, h, m = 0) => new Date(2026, 10, d, h, m).toISOString();

test('listTime: clock today, Yesterday, weekday, date', () => {
  assert.ok(/\d/.test(listTime(at(26, 9), now)));
  assert.equal(listTime(at(25, 9), now), 'Yesterday');
  assert.equal(listTime(at(23, 9), now), new Date(2026, 10, 23).toLocaleDateString(undefined, { weekday: 'short' }));
  assert.ok(listTime(new Date(2025, 0, 2).toISOString(), now).includes('2025'));
  assert.equal(listTime('', now), '');
});

test('dayLabel', () => {
  assert.equal(dayLabel(at(26, 1), now), 'Today');
  assert.equal(dayLabel(at(25, 1), now), 'Yesterday');
});

test('layout: day rows and sender runs', () => {
  const ms = [
    { id: 'a', from: 'x', time: at(25, 10, 0) },
    { id: 'b', from: 'x', time: at(26, 10, 0) },
    { id: 'c', from: 'x', time: new Date(new Date(at(26, 10, 0)).getTime() + GROUP_MS - 1000).toISOString() },
    { id: 'd', from: 'y', time: at(26, 10, 5) },
    { id: 'e', from: 'y', time: at(26, 11, 0) },
  ];
  const rows = layout(ms, now);
  assert.deepEqual(rows.map((r) => r.day || r.msg.id), ['Yesterday', 'a', 'Today', 'b', 'c', 'd', 'e']);
  const f = Object.fromEntries(rows.filter((r) => r.msg).map((r) => [r.msg.id, [r.first, r.last]]));
  assert.deepEqual(f.a, [true, true]);
  assert.deepEqual(f.b, [true, false]);
  assert.deepEqual(f.c, [false, true]);
  assert.deepEqual(f.d, [true, true]); // 55 minutes apart from e
  assert.deepEqual(f.e, [true, true]);
});

test('snippet', () => {
  assert.equal(snippet({ text: '  a \n b  ' }), 'a b');
  assert.equal(snippet({ deleted: true, text: 'x' }), 'Message deleted');
  assert.equal(snippet(null), 'Message not loaded');
  assert.equal([...snippet({ text: 'x'.repeat(200) }, 10)].length, 10);
});

test('sendsOnKey', () => {
  assert.ok(sendsOnKey({ key: 'Enter' }));
  assert.ok(!sendsOnKey({ key: 'Enter', shiftKey: true }));
  assert.ok(!sendsOnKey({ key: 'Enter', isComposing: true }));
  assert.ok(!sendsOnKey({ key: 'a' }));
});

// ---------- Chats and New chat (synthetic rows, shaped like raychat.conversations) ----------

const T = '2026-11-26T10:00:00Z';
const contact = (person, name, more = {}) => ({ person, name, contact: true, ready: true, online: true, unread: 0, last: '', ...more });
const ids = (rows) => rows.map((r) => r.person);

test('split: empty account', () => {
  const s = split([]);
  assert.deepEqual([s.chats, s.ready, s.waiting], [[], [], []]);
});

test('split: conversations in Chats, ready contacts first in New chat, keyless ones apart', () => {
  const rows = [
    contact('p-chat', 'Bea', { has_history: true, last: 'synthetic', time: T }),
    contact('p-zed', 'Zed'),
    contact('p-amy', 'amy'),
    contact('p-wait', 'Cal', { ready: false }),
  ];
  const s = split(rows);
  assert.deepEqual(ids(s.chats), ['p-chat']);
  assert.deepEqual(ids(s.ready), ['p-amy', 'p-zed']); // by name, case-insensitive
  assert.deepEqual(ids(s.waiting), ['p-wait']);
});

test('split: a blank preview never drops a conversation', () => {
  const rows = [
    // every message sealed before this device existed: no last, no time
    contact('p-sealed', 'Sealed', { has_history: true }),
    // last message deleted for everyone
    contact('p-del', 'Del', { has_history: true, last: 'Message deleted', time: T }),
    // unpaired: still readable history, no key, not a contact
    { person: 'p-gone', name: 'Gone', contact: false, ready: false, online: false, unread: 0, last: 'old', time: T, has_history: true },
  ];
  assert.deepEqual(ids(split(rows).chats), ['p-sealed', 'p-del', 'p-gone']);
  assert.equal(chatLine(rows[0]), "Earlier messages can't be read on this device");
  assert.equal(chatLine(rows[1]), 'Message deleted');
  assert.equal(chatLine(rows[2]), 'No longer paired');
});

test('split: rows from a backend without has_history still count by time', () => {
  assert.ok(isChat(contact('p', 'Old', { last: 'hi', time: T })));
  assert.ok(isChat({ person: 'p', name: 'Gone', contact: false }));
  assert.ok(!isChat(contact('p', 'New')));
});

test('split: a key arriving late moves a contact from waiting to ready', () => {
  const before = split([contact('p-late', 'Late', { ready: false })]);
  const after = split([contact('p-late', 'Late', { ready: true })]);
  assert.deepEqual([ids(before.waiting), ids(before.ready)], [['p-late'], []]);
  assert.deepEqual([ids(after.waiting), ids(after.ready)], [[], ['p-late']]);
});

test('split: the last keyed device removed', () => {
  // with a conversation it stays in Chats; without one it goes to the waiting group
  assert.deepEqual(ids(split([contact('p1', 'A', { ready: false, has_history: true, last: 'x', time: T })]).chats), ['p1']);
  assert.deepEqual(ids(split([contact('p2', 'B', { ready: false })]).waiting), ['p2']);
});

test('presence: offline is separate from ready', () => {
  const off = contact('p-off', 'Off', { online: false });
  assert.deepEqual(ids(split([off]).ready), ['p-off']);
  assert.equal(presence(off), 'Offline');
  assert.equal(presence(contact('p-on', 'On')), 'Online');
  assert.equal(presence({ person: 'p', name: 'Gone', contact: false }), '');
  assert.equal(presence(undefined), '');
});

test('labels: two contacts with the same name are told apart by id', () => {
  const rows = [contact('person-aaaa111111', 'Sam'), contact('person-bbbb222222', 'sam'), contact('person-cccc333333', 'Kim')];
  const l = labels(rows);
  assert.equal(l.get('person-cccc333333'), 'Kim');
  assert.ok(l.get('person-aaaa111111').startsWith('Sam · '));
  assert.notEqual(l.get('person-aaaa111111'), l.get('person-bbbb222222'));
  assert.equal(shortId('person-aaaa111111'), '111111');
  // both stay separate rows, keyed by id
  // both stay separate rows, keyed by id; equal names order by id
  assert.deepEqual(ids(split(rows).ready), ['person-cccc333333', 'person-aaaa111111', 'person-bbbb222222']);
});

test('matches: search by name', () => {
  const c = contact('p', 'Alice Example');
  assert.ok(matches(c, ''));
  assert.ok(matches(c, 'ali'));
  assert.ok(matches(c, '  EXAMPLE '));
  assert.ok(!matches(c, 'bob'));
});

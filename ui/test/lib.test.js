import { test, assert } from '/kit/testing.js';
import { layout, listTime, dayLabel, snippet, sendsOnKey, GROUP_MS } from '../lib.js';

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

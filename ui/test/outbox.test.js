import { test, assert } from '/kit/testing.js';
import { createOutbox, newId, sizeText, nameOf, explain } from '../outbox.js';

const err = (code, message = code) => Object.assign(new Error(message), { code });
const tick = () => new Promise((r) => setTimeout(r, 0));

// A backend whose uploads and sends can be told to fail, recording what it saw.
function backend() {
  const b = { uploads: [], sends: [], failUpload: null, failSend: null, hold: null };
  b.upload = (blob, meta, progress) => {
    let rej;
    const promise = new Promise((res, j) => {
      rej = j;
      b.uploads.push({ blob, meta });
      const id = 'u' + b.uploads.length;
      progress(0.5);
      if (b.hold) { b.hold.push({ res: () => res({ upload: id }), rej }); return; }
      queueMicrotask(() => (b.failUpload ? j(b.failUpload) : res({ upload: 'u' + b.uploads.length })));
    });
    return { promise, abort: () => rej(err('cancelled')) };
  };
  b.call = async (name, args) => {
    assert.equal(name, 'raychat.send');
    b.sends.push({ ...args });
    if (b.failSend) { const e = b.failSend; b.failSend = null; throw e; }
    return { message: { id: args.id } };
  };
  return b;
}

test('a file uploads, then sends with a client id', async () => {
  const b = backend();
  const sent = [];
  const o = createOutbox({ ...b, onSent: (it) => sent.push(it.id) });
  const it = o.add({ to: 'bob', text: 'look', file: { blob: new Blob(['abc']), name: 'a.txt', size: 3 } });
  assert.equal(it.state, 'uploading');
  assert.ok(o.busy);
  await tick(); await tick();
  assert.equal(it.state, 'sent');
  assert.deepEqual(b.sends, [{ to: 'bob', id: it.id, text: 'look', upload: 'u1' }]);
  assert.deepEqual(sent, [it.id]);
  assert.ok(o.settle(new Set([it.id])));
  assert.equal(o.for('bob').length, 0);
});

test('a failed send retries with the same id and no second upload', async () => {
  const b = backend();
  b.failSend = err('network', 'Failed to fetch');
  const o = createOutbox(b);
  const it = o.add({ to: 'bob', file: { blob: new Blob(['abc']), name: 'a.txt', size: 3 } });
  await tick(); await tick();
  assert.equal(it.state, 'failed');
  assert.ok(it.canRetry);
  assert.ok(it.error);
  o.retry(it.id);
  await tick(); await tick();
  assert.equal(it.state, 'sent');
  assert.equal(b.uploads.length, 1, 'the upload is reused');
  assert.equal(b.sends.length, 2);
  assert.equal(b.sends[0].id, b.sends[1].id, 'same id: the backend keeps one message');
});

test('an upload the backend forgot is uploaded again on retry', async () => {
  const b = backend();
  b.failSend = err('not_found', 'no such upload');
  const o = createOutbox(b);
  const it = o.add({ to: 'bob', file: { blob: new Blob(['abc']), name: 'a.txt', size: 3 } });
  await tick(); await tick();
  assert.equal(it.state, 'failed');
  o.retry(it.id);
  await tick(); await tick();
  assert.equal(it.state, 'sent');
  assert.equal(b.uploads.length, 2);
});

test('cancel stops an upload and sends nothing', async () => {
  const b = backend();
  b.hold = [];
  const o = createOutbox(b);
  const it = o.add({ to: 'bob', file: { blob: new Blob(['abc']), name: 'a.txt', size: 3 } });
  assert.equal(it.progress, 0.5);
  assert.ok(o.cancel(it.id));
  await tick();
  assert.equal(b.sends.length, 0);
  assert.equal(o.for('bob').length, 0);
});

test('a full disk says so and can be retried; a shared file skips the upload', async () => {
  const b = backend();
  b.failUpload = err('no_space', 'disk full');
  const o = createOutbox(b);
  const it = o.add({ to: 'bob', file: { blob: new Blob(['abc']), name: 'a.txt', size: 3 } });
  await tick(); await tick();
  assert.equal(it.state, 'failed');
  assert.ok(/space/i.test(it.error));
  assert.ok(it.canRetry);
  b.failUpload = null;
  const shared = o.add({ to: 'bob', upload: 'shared1', file: { name: 'p.jpg', size: 9 } });
  await tick();
  assert.equal(shared.state, 'sent');
  assert.equal(b.sends.at(-1).upload, 'shared1');
});

test('helpers', () => {
  const id = newId();
  assert.ok(/^[a-z2-7]{26}$/.test(id));
  assert.notEqual(newId(), id);
  assert.equal(sizeText(0), '0 B');
  assert.ok(sizeText(1536).includes('KB'));
  assert.ok(sizeText(5 * 1024 * 1024).includes('MB'));
  assert.equal(nameOf({ name: '' , type: 'image/png' }).length > 0, true);
  assert.equal(explain(err('too_large')).retry, false);
});

test('two files go out in the order they were sent, even when the second uploads first', async () => {
  const b = backend();
  b.hold = [];
  const o = createOutbox(b);
  const one = o.add({ to: 'bob', file: { blob: new Blob(['1111']), name: 'one.txt', size: 4 } });
  const two = o.add({ to: 'bob', file: { blob: new Blob(['22']), name: 'two.txt', size: 2 } });
  b.hold[1].res(); // two.txt finishes uploading first
  await tick(); await tick();
  assert.equal(two.state, 'waiting');
  assert.equal(b.sends.length, 0, 'two waits for one');
  b.hold[0].res();
  await tick(); await tick(); await tick(); await tick();
  assert.deepEqual(b.sends.map((s) => s.upload), ['u1', 'u2']);
  assert.equal(one.state, 'sent');
  assert.equal(two.state, 'sent');
});

test('a failed or removed message does not hold back the next one', async () => {
  const b = backend();
  b.hold = [];
  const o = createOutbox(b);
  const one = o.add({ to: 'bob', file: { blob: new Blob(['1111']), name: 'one.txt', size: 4 } });
  const two = o.add({ to: 'bob', text: 'and this' });
  await tick();
  assert.equal(two.state, 'waiting');
  assert.ok(o.cancel(one.id));
  await tick(); await tick(); await tick();
  assert.equal(two.state, 'sent');
  assert.deepEqual(b.sends.map((s) => s.text), ['and this']);
});

// The outbox: messages on their way, so sending and failed states look the same for text, files
// and voice messages. Each item gets its message id up front; raychat.send takes it, so a retry
// after a lost answer returns the message already sent instead of sending it twice. A file is
// uploaded once (PUT /upload, with progress and cancel); a retry after a failed send reuses the
// upload unless the backend says it is gone.
//
// Items live in this page only, never in browser storage (they can hold a message's text).
//
// No DOM work at import time, so test/outbox.test.js drives it with fakes.

const B32 = 'abcdefghijklmnopqrstuvwxyz234567';

/** A new message id: 26 characters of a-z and 2-7, like the backend's. */
export function newId(rand = (n) => crypto.getRandomValues(new Uint8Array(n))) {
  return Array.from(rand(26), (b) => B32[b & 31]).join('');
}

/** 1536 → "1.5 KB", 3500000 → "3.3 MB". */
export function sizeText(n) {
  if (!Number.isFinite(n) || n < 0) return '';
  if (n < 1024) return n + ' B';
  const u = ['KB', 'MB', 'GB'];
  let v = n / 1024, i = 0;
  while (v >= 1024 && i < u.length - 1) { v /= 1024; i++; }
  return (v < 10 ? v.toFixed(1) : Math.round(v)) + ' ' + u[i];
}

/** A file name for a picked, dropped or pasted file that has none. */
export function nameOf(f) {
  const n = String(f?.name || '').trim();
  if (n) return n;
  const t = String(f?.type || '');
  const ext = { 'image/png': '.png', 'image/jpeg': '.jpg', 'image/gif': '.gif', 'image/webp': '.webp' }[t] || '';
  return (t.startsWith('image/') ? 'image' : 'file') + ext;
}

/** What an error from upload or send means to the person, and whether a retry can help. */
export function explain(e) {
  const code = e?.code || '';
  switch (code) {
    case 'no_space': return { text: 'Not enough free space on this device. Free some up and try again.', retry: true };
    case 'too_large': return { text: e.message || 'That file is too large to send.', retry: false };
    case 'forbidden': return { text: e.message || 'You can no longer write in this conversation.', retry: false };
    case 'network': return { text: "Couldn't reach Raychat. Check the connection and try again.", retry: true };
    default: return { text: e?.message || 'Not sent.', retry: true };
  }
}

/**
 * A PUT /upload with progress. Returns {promise → {upload, size}, abort()}. XHR is used because
 * fetch has no upload progress.
 */
export function xhrUpload(file, meta, onProgress, XHR = globalThis.XMLHttpRequest) {
  const x = new XHR();
  const q = new URLSearchParams({ name: meta.name || nameOf(file), type: meta.type || file.type || '' });
  if (meta.kind === 'voice') { q.set('kind', 'voice'); q.set('dur', String(Math.round(meta.ms || 0))); q.set('wave', (meta.wave || []).join(',')); }
  const promise = new Promise((resolve, reject) => {
    x.open('PUT', '/upload?' + q.toString());
    x.upload.onprogress = (e) => { if (e.lengthComputable) onProgress(e.loaded / e.total); };
    x.onload = () => {
      let body = null;
      try { body = JSON.parse(x.responseText); } catch { /* not JSON */ }
      if (x.status === 200 && body?.upload) resolve(body);
      else if (!body?.error && x.status >= 502 && x.status <= 504) reject(Object.assign(new Error('Raychat restarted while this was uploading. Try again to send it.'), { code: 'restarted' }));
      else reject(Object.assign(new Error(body?.error?.message || `Upload failed (${x.status})`), { code: body?.error?.code || 'upload' }));
    };
    x.onerror = () => reject(Object.assign(new Error('network'), { code: 'network' }));
    x.onabort = () => reject(Object.assign(new Error('cancelled'), { code: 'cancelled' }));
    x.send(file);
  });
  return { promise, abort: () => x.abort() };
}

/**
 * The outbox. deps:
 *   call(action, args)                    sol.call
 *   upload(file, meta, onProgress)        → {promise, abort} (xhrUpload)
 *   onChange()                            redraw
 *   onSent(item, message)                 a message went out
 */
export function createOutbox(deps) {
  const items = [];
  const find = (id) => items.find((i) => i.id === id);
  const emit = () => deps.onChange?.();

  async function run(it) {
    it.error = ''; it.canRetry = true;
    let finish;
    it.done = new Promise((r) => { finish = r; });
    try {
      if (it.file && !it.upload) {
        it.state = 'uploading'; it.progress = 0; emit();
        const u = deps.upload(it.file.blob, it.file, (p) => { it.progress = p; emit(); });
        it.abort = u.abort;
        const r = await u.promise;
        it.abort = null;
        if (it.state === 'cancelled') return;
        it.upload = r.upload;
        it.progress = 1;
      }
      // Uploads run side by side, but messages go out in the order they were sent: wait for
      // the one before (sent, failed or removed) so two files never arrive swapped.
      const prev = it.prev;
      it.prev = null;
      if (prev?.done && !['sent', 'failed'].includes(prev.state)) { it.state = 'waiting'; emit(); await prev.done; }
      if (it.state === 'cancelled') return;
      it.state = 'sending'; emit();
      const args = { to: it.to, id: it.id };
      if (it.text) args.text = it.text;
      if (it.reply) args.reply = it.reply;
      if (it.upload) args.upload = it.upload;
      const out = await deps.call('raychat.send', args);
      if (it.state === 'cancelled') return;
      it.state = 'sent'; emit();
      deps.onSent?.(it, out?.message);
    } catch (e) {
      it.abort = null;
      if (it.state === 'cancelled' || e?.code === 'cancelled') return;
      // An upload the backend forgot (it waited too long) is uploaded again on retry.
      if (e?.code === 'not_found' && it.upload && /upload/i.test(e.message || '') && it.file?.blob) it.upload = null;
      const x = explain(e);
      it.state = 'failed'; it.error = x.text; it.canRetry = x.retry;
      emit();
    } finally {
      finish();
    }
  }

  return {
    /**
     * Queues a message: {to, text, reply, file: {blob, name, type, size, kind, ms, wave}, upload}.
     * upload is a file already uploaded (shared in from another app). Returns its item.
     */
    add(m) {
      const it = { id: newId(deps.rand), to: m.to, text: m.text || '', reply: m.reply || '', file: m.file || null, upload: m.upload || null,
        state: 'queued', progress: 0, error: '', canRetry: true, abort: null, time: new Date().toISOString() };
      it.prev = items.filter((i) => i.to === it.to && i.done).at(-1) || null;
      items.push(it);
      run(it);
      return it;
    },
    /** Tries a failed item again, with the same id. */
    retry(id) { const it = find(id); if (it && it.state === 'failed') run(it); },
    /** Stops an upload, or drops a failed item. A send already on its way can't be called back. */
    cancel(id) {
      const it = find(id);
      if (!it || it.state === 'sending' || it.state === 'sent') return false;
      it.state = 'cancelled';
      it.abort?.();
      items.splice(items.indexOf(it), 1);
      emit();
      return true;
    },
    /** Forgets items that the conversation now shows (their ids are in ids). */
    settle(ids) {
      let changed = false;
      for (let i = items.length - 1; i >= 0; i--) if (items[i].state === 'sent' && ids.has(items[i].id)) { items.splice(i, 1); changed = true; }
      return changed;
    },
    /** The items for one conversation, oldest first. */
    for: (peer) => items.filter((i) => i.to === peer),
    get: find,
    get busy() { return items.some((i) => i.state === 'uploading' || i.state === 'sending' || i.state === 'waiting'); },
  };
}

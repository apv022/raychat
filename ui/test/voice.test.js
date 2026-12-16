import { test, assert } from '/kit/testing.js';
import { createRecorder, MSG, unsupported, micError, pickType, extFor, dur, resample, waveBytes, WAVE_BARS, createPlayer } from '../voice.js';

// Fakes: a microphone whose tracks remember being stopped, and a recorder that hands over one chunk.
function fakes(opts = {}) {
  const env = { tracks: [], asks: 0, clock: 1000, urls: new Set(), timers: [] };
  class Track { constructor() { this.stopped = false; this.onended = null; env.tracks.push(this); } stop() { this.stopped = true; } }
  class Stream { constructor() { this.t = [new Track()]; } getTracks() { return this.t; } }
  class MR {
    static isTypeSupported(t) { return t === 'audio/webm;codecs=opus'; }
    constructor(stream, o) { this.stream = stream; this.mimeType = o?.mimeType || ''; this.state = 'inactive'; MR.last = this; }
    start() { this.state = 'recording'; }
    stop() {
      this.state = 'inactive';
      const fire = () => { if (opts.noData !== true) this.ondataavailable?.({ data: new Blob(['x'.repeat(100)], { type: 'audio/webm;codecs=opus' }) }); this.onstop?.(); };
      if (opts.slowStop) env.pendingStop = fire; else queueMicrotask(fire);
    }
  }
  let answer = null;
  const deps = {
    secure: true,
    MediaRecorder: MR,
    getUserMedia: () => {
      env.asks++;
      if (opts.deny) return Promise.reject(Object.assign(new Error('no'), { name: opts.deny }));
      if (opts.hold) return new Promise((res) => { answer = () => res(new Stream()); });
      return Promise.resolve(new Stream());
    },
    now: () => env.clock,
    createURL: () => { const u = 'blob:' + env.urls.size + Math.random(); env.urls.add(u); return u; },
    revokeURL: (u) => env.urls.delete(u),
    setInterval: () => 1, clearInterval() {},
    setTimeout: (f) => { env.timers.push(f); return 1; },
    onChange: (v) => { env.view = v; },
  };
  env.answer = () => answer?.();
  env.live = () => env.tracks.filter((t) => !t.stopped).length;
  return { deps, env, MR };
}
const tick = () => new Promise((r) => setTimeout(r, 0));

test('record, stop, listen, then send: the mic is off from Stop on', async () => {
  const { deps, env } = fakes();
  const r = createRecorder(deps);
  assert.equal(env.asks, 0, 'nothing asked before record()');
  assert.ok(await r.record());
  assert.equal(r.view().phase, 'recording');
  assert.equal(env.live(), 1);
  env.clock += 4200;
  r.stop();
  assert.equal(env.live(), 0, 'tracks stop at once');
  await tick();
  const v = r.view();
  assert.equal(v.phase, 'review');
  assert.equal(v.ext, '.webm');
  assert.ok(v.url.startsWith('blob:'));
  const c = r.take();
  assert.equal(c.ms, 4200);
  assert.equal(c.type, 'audio/webm');
  assert.equal(c.ext, '.webm');
  assert.equal(r.view().phase, 'idle');
  assert.equal(env.urls.size, 0, 'the preview URL is let go');
  assert.equal(r.take(), null, 'nothing twice');
});

test('nothing is sent by itself: a clip waits for take()', async () => {
  const { deps, env } = fakes();
  const r = createRecorder(deps);
  await r.record(); env.clock += 2000; r.stop(); await tick();
  await tick();
  assert.equal(r.view().phase, 'review');
  assert.equal(await r.record(), false, 'a second recording waits until this clip is sent or thrown away');
  r.discard();
  assert.equal(r.view().phase, 'idle');
  assert.equal(env.urls.size, 0);
});

test('a second recording after the first is sent', async () => {
  const { deps, env } = fakes();
  const r = createRecorder(deps);
  await r.record(); env.clock += 1500; r.stop(); await tick(); r.take();
  assert.ok(await r.record(), 'records again');
  env.clock += 3000; r.stop(); await tick();
  assert.equal(r.take().ms, 3000);
  assert.equal(env.asks, 2);
  assert.equal(env.live(), 0);
});

test('mic denial says how to fix it and leaves nothing open', async () => {
  const { deps, env } = fakes({ deny: 'NotAllowedError' });
  const r = createRecorder(deps);
  assert.equal(await r.record(), false);
  assert.equal(r.view().phase, 'error');
  assert.equal(r.view().message, MSG.denied);
  assert.equal(env.live(), 0);
  r.dismiss();
  assert.equal(r.view().phase, 'idle');
  assert.equal(micError({ name: 'NotFoundError' }), MSG.nomic);
  assert.equal(micError({ name: 'NotReadableError' }), MSG.capture);
});

test('the page hiding mid-recording keeps the clip for review and stops the mic', async () => {
  const { deps, env } = fakes();
  const r = createRecorder(deps);
  await r.record(); env.clock += 3000;
  r.leave('hidden');
  assert.equal(env.live(), 0);
  await tick();
  assert.equal(r.view().phase, 'review');
  assert.equal(r.view().message, MSG.hidden);
});

test('the mic going away (another app took it) ends the recording with a note', async () => {
  const { deps, env } = fakes();
  const r = createRecorder(deps);
  await r.record(); env.clock += 2500;
  env.tracks[0].onended();
  await tick();
  assert.equal(r.view().phase, 'review');
  assert.equal(r.view().message, MSG.interrupted);
});

test('leaving while the permission prompt is up never opens the mic later', async () => {
  const { deps, env } = fakes({ hold: true });
  const r = createRecorder(deps);
  const p = r.record();
  assert.equal(r.view().phase, 'asking');
  r.leave('hidden');
  assert.equal(r.view().phase, 'idle');
  env.answer();
  assert.equal(await p, false);
  assert.equal(env.live(), 0, 'the late stream is stopped');
});

test('a tap that is too short, or no audio at all, sends nothing', async () => {
  let { deps, env } = fakes();
  let r = createRecorder(deps);
  await r.record(); env.clock += 200; r.stop(); await tick();
  assert.equal(r.view().phase, 'idle');
  assert.equal(r.view().message, MSG.short);
  ({ deps, env } = fakes({ noData: true }));
  r = createRecorder(deps);
  await r.record(); env.clock += 2000; r.stop(); await tick();
  assert.equal(r.view().message, MSG.empty);
});

test('a recorder that never reports its stop still ends', async () => {
  const { deps, env } = fakes({ slowStop: true, noData: true });
  const r = createRecorder(deps);
  await r.record(); env.clock += 2000; r.stop();
  assert.equal(r.view().phase, 'stopping');
  assert.equal(env.live(), 0);
  env.timers.forEach((f) => f());
  assert.equal(r.view().phase, 'idle');
});

test('support checks', () => {
  assert.equal(unsupported({ secure: false }), 'insecure');
  assert.equal(unsupported({ secure: true }), 'nomedia');
  assert.equal(unsupported({ secure: true, getUserMedia() {} }), 'norecorder');
  const None = function () {}; None.isTypeSupported = () => false;
  assert.equal(unsupported({ secure: true, getUserMedia() {}, MediaRecorder: None }), 'codec');
  assert.equal(pickType(function () {}), '', 'a recorder without isTypeSupported picks its own');
  assert.equal(extFor('audio/ogg; codecs=opus'), '.ogg');
  assert.equal(extFor('video/x-weird'), '');
});

test('times and waveforms', () => {
  assert.equal(dur(0), '0:00');
  assert.equal(dur(75400), '1:15');
  assert.equal(dur(-1), '0:00');
  assert.deepEqual(resample([1, 5, 2, 8], 2), [5, 8]);
  assert.equal(resample([1, 2], 5).length, 5);
  const w = waveBytes([0.1, 0.5, 0.2]);
  assert.equal(w.length, WAVE_BARS);
  assert.equal(Math.max(...w), 255);
  assert.ok(w.every((v) => v >= 0 && v <= 255));
});

test('the player: one plays at a time, seek by keyboard, a failed load offers a retry', async () => {
  class FakeAudio extends EventTarget {
    constructor() { super(); this.paused = true; this.currentTime = 0; this.duration = NaN; this.src = ''; }
    play() { this.paused = false; this.dispatchEvent(new Event('play')); return Promise.resolve(); }
    pause() { if (!this.paused) { this.paused = true; this.dispatchEvent(new Event('pause')); } }
    load() {}
    removeAttribute(a) { if (a === 'src') this.src = ''; }
    addEventListener(t, f) { super.addEventListener(t, f); }
  }
  let failed = 0;
  const a = createPlayer(document, { src: '/a', ms: 10000, wave: [10, 200, 30], Audio: FakeAudio, label: 'Voice message from Bob' });
  const b = createPlayer(document, { src: '/b', ms: 4000, Audio: FakeAudio, onError: () => failed++ });
  document.body.append(a.el, b.el);
  assert.equal(a.audio.src, '', 'nothing loads until play');
  assert.equal(a.el.querySelector('.vtime').textContent, '0:10');
  a.play();
  assert.equal(a.audio.src, '/a');
  assert.equal(a.el.querySelector('.vplay').getAttribute('aria-label'), 'Pause Voice message from Bob');
  b.play();
  assert.ok(a.audio.paused, 'starting one pauses the other');
  const wave = a.el.querySelector('.vwave');
  wave.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowRight', bubbles: true }));
  assert.equal(a.audio.currentTime, 2);
  wave.dispatchEvent(new KeyboardEvent('keydown', { key: 'End', bubbles: true }));
  assert.equal(a.audio.currentTime, 10);
  b.audio.dispatchEvent(new Event('error'));
  assert.equal(failed, 1);
  assert.ok(b.el.classList.contains('failed'));
  b.retry();
  assert.ok(!b.el.classList.contains('failed'));
  a.destroy(); b.destroy();
  assert.ok(!a.el.isConnected);
});

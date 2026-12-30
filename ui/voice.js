// Voice messages: the composer's recorder and the compact waveform player.
//
// The flow follows Sol Notes' Voice Notes (record, live waveform and timer, stop, listen,
// then keep or throw away), laid out for a chat composer: nothing is ever sent by itself;
// the person presses Send after listening. The microphone is asked for only by record(), called
// from the mic button's click, and every way out (Stop, Discard, the page hiding, the chat
// switching, a failure, teardown) stops every track. An object URL lives only as long as its
// clip. No audio is kept in browser storage.
//
// The page's policy is style-src 'self': nothing here writes a style attribute; the waveforms are
// drawn on canvas and positions go through CSSOM custom properties.
//
// No DOM work at import time, so test/voice.test.js drives it with fakes.

const TYPES = ['audio/webm;codecs=opus', 'audio/webm', 'audio/ogg;codecs=opus', 'audio/ogg', 'audio/mp4', 'audio/aac'];
const EXT = { 'audio/webm': '.webm', 'audio/ogg': '.ogg', 'audio/mp4': '.m4a', 'audio/aac': '.aac' };

/** Bars a voice message carries. */
export const WAVE_BARS = 48;

/** "audio/webm;codecs=opus" → ".webm"; "" when unknown. */
export const extFor = (mime) => EXT[String(mime || '').split(';')[0].trim().toLowerCase()] || '';

/** The first type the recorder can make; "" to let a recorder without isTypeSupported pick; null when none. */
export function pickType(MR) {
  if (!MR) return null;
  if (typeof MR.isTypeSupported !== 'function') return '';
  return TYPES.find((t) => { try { return MR.isTypeSupported(t); } catch { return false; } }) ?? null;
}

export const MSG = {
  insecure: 'Recording needs a secure page. You can still attach an audio file.',
  nomedia: "This app can't use the microphone here. You can still attach an audio file.",
  norecorder: "This browser can't record audio. You can still attach an audio file.",
  codec: "This browser can't record in a format Raychat can send (WebM, Ogg or MP4 audio).",
  denied: 'Microphone access is blocked. Allow it in the browser or system settings to record a voice message.',
  nomic: 'No microphone was found.',
  capture: "Couldn't start the microphone. Another app may be using it. Try again.",
  recorder: 'The recorder failed. Try again.',
  empty: 'Nothing was recorded.',
  short: 'Too short to send. Hold on a little longer next time.',
  interrupted: 'Recording stopped early because the microphone went away. Listen before you send it.',
  hidden: 'Recording stopped when Raychat went to the background. Listen before you send it.',
};

/** Why recording can't start here (a MSG key), or "". */
export function unsupported(env) {
  if (!env.secure) return 'insecure';
  if (typeof env.getUserMedia !== 'function') return 'nomedia';
  if (typeof env.MediaRecorder !== 'function') return 'norecorder';
  if (pickType(env.MediaRecorder) === null) return 'codec';
  return '';
}

/** What a getUserMedia failure means. */
export function micError(e) {
  switch (e?.name) {
    case 'NotAllowedError': case 'SecurityError': case 'PermissionDeniedError': return MSG.denied;
    case 'NotFoundError': case 'OverconstrainedError': case 'DevicesNotFoundError': return MSG.nomic;
    case 'NotReadableError': case 'AbortError': case 'TrackStartError': return MSG.capture;
    case 'NotSupportedError': return MSG.nomedia;
    default: return 'Could not start recording: ' + (e?.message || e?.name || String(e));
  }
}

const two = (n) => String(n).padStart(2, '0');
/** 75400 ms → "1:15". */
export function dur(ms) {
  if (!Number.isFinite(ms) || ms < 0) return '0:00';
  const s = Math.floor(ms / 1000);
  return Math.floor(s / 60) + ':' + two(s % 60);
}

/** Fits bars to n slots: the loudest of each group when shrinking, the nearest when growing. */
export function resample(values, n) {
  if (!values?.length || n <= 0) return new Array(Math.max(0, n)).fill(0);
  if (values.length === n) return values.slice();
  const out = new Array(n);
  for (let i = 0; i < n; i++) {
    const a = Math.floor((i * values.length) / n), b = Math.max(a + 1, Math.floor(((i + 1) * values.length) / n));
    let m = 0;
    for (let j = a; j < b && j < values.length; j++) if (values[j] > m) m = values[j];
    out[i] = m;
  }
  return out;
}

/** Levels 0..1 recorded live → WAVE_BARS bytes 0..255, the loudest bar at 255. */
export function waveBytes(levels) {
  const r = resample(levels, WAVE_BARS);
  const max = Math.max(...r, 1e-6);
  return r.map((v) => Math.max(0, Math.min(255, Math.round((v / max) * 255))));
}

/**
 * The recorder. deps:
 *   secure, getUserMedia(constraints), MediaRecorder     the browser's (absent where unsupported)
 *   onChange(view)                                       redraw
 *   createURL, revokeURL, Blob, now, setInterval, clearInterval, setTimeout   (defaults: the browser's)
 * view(): {phase, message, elapsed, url, type, ext, size}. Phases: idle, asking, recording,
 * stopping, review, error.
 */
export function createRecorder(deps) {
  const d = {
    createURL: (b) => URL.createObjectURL(b), revokeURL: (u) => URL.revokeObjectURL(u),
    Blob: globalThis.Blob, now: () => Date.now(),
    setInterval: (f, ms) => setInterval(f, ms), clearInterval: (t) => clearInterval(t),
    setTimeout: (f, ms) => setTimeout(f, ms), onChange() {}, ...deps,
  };
  let phase = 'idle', message = '', started = 0, elapsed = 0;
  let stream = null, rec = null, chunks = [], type = '', timer = 0, why = '';
  let clip = null; // {blob, type, ext, url, ms}
  let seq = 0; // bumps on every cancel, so a late permission answer or recorder event is ignored

  const view = () => ({
    phase, message, elapsed: phase === 'recording' ? d.now() - started : elapsed,
    url: clip?.url || '', type: clip?.type || '', ext: clip?.ext || '', size: clip?.blob?.size || 0,
  });
  const emit = () => d.onChange(view());
  const set = (p, msg = '') => { phase = p; message = msg; emit(); };

  function release() {
    if (timer) { d.clearInterval(timer); timer = 0; }
    if (rec) { rec.ondataavailable = rec.onstop = rec.onerror = null; try { if (rec.state !== 'inactive') rec.stop(); } catch { /* stopped */ } }
    rec = null;
    stopTracks();
    stream = null;
  }
  function stopTracks() {
    if (stream) for (const t of stream.getTracks()) { t.onended = null; try { t.stop(); } catch { /* gone */ } }
  }
  function dropClip() { if (clip?.url) d.revokeURL(clip.url); clip = null; }
  function fail(msg) { release(); set('error', msg); return false; }

  /** Starts recording. Call only from the mic button's click. */
  async function record() {
    if (phase === 'asking' || phase === 'recording' || phase === 'stopping' || clip) return false;
    const u = unsupported(d);
    if (u) return fail(MSG[u]);
    const my = ++seq;
    type = pickType(d.MediaRecorder);
    why = ''; elapsed = 0;
    set('asking');
    let st;
    try { st = await d.getUserMedia({ audio: { echoCancellation: true, noiseSuppression: true } }); } catch (e) {
      if (my !== seq) return false;
      return fail(micError(e));
    }
    if (my !== seq) { for (const t of st.getTracks()) t.stop(); return false; } // cancelled while asking
    stream = st;
    try { rec = type ? new d.MediaRecorder(st, { mimeType: type }) : new d.MediaRecorder(st); } catch (e) {
      return fail(e?.name === 'NotSupportedError' ? MSG.codec : MSG.recorder);
    }
    chunks = [];
    rec.ondataavailable = (e) => { if (my === seq && e.data && e.data.size) chunks.push(e.data); };
    rec.onstop = () => { if (my === seq) done(); };
    rec.onerror = () => { if (my === seq) { why = 'interrupted'; stop(); } };
    for (const t of st.getTracks()) t.onended = () => { if (my === seq && phase === 'recording') { why = 'interrupted'; stop(); } };
    try { rec.start(250); } catch { return fail(MSG.recorder); }
    started = d.now();
    timer = d.setInterval(emit, 200);
    set('recording');
    return true;
  }

  /** Stops recording and keeps the clip to listen to. reason: '' | 'hidden' | 'interrupted'. */
  function stop(reason = '') {
    if (phase !== 'recording') return;
    if (reason) why = reason;
    elapsed = d.now() - started;
    if (timer) { d.clearInterval(timer); timer = 0; }
    set('stopping');
    const my = seq;
    let waiting = false;
    try { if (rec && rec.state !== 'inactive') { rec.stop(); waiting = true; } } catch { /* fall through */ }
    stopTracks(); // the mic goes off now, not when the recorder gets round to its stop event
    if (!waiting) { done(); return; }
    d.setTimeout(() => { if (my === seq && phase === 'stopping') done(); }, 3000);
  }
  function done() {
    const mime = (chunks[0]?.type || rec?.mimeType || type || '').trim();
    release();
    if (!chunks.some((c) => c.size)) { chunks = []; set('idle', MSG.empty); return; }
    const blob = new d.Blob(chunks, { type: mime });
    chunks = [];
    const ext = extFor(mime);
    if (!ext) { set('error', MSG.codec); return; }
    if (elapsed < 500) { set('idle', MSG.short); return; }
    clip = { blob, type: mime.split(';')[0], ext, url: d.createURL(blob), ms: elapsed };
    set('review', why ? MSG[why] : '');
  }

  /** Hands the clip over for sending and clears the recorder: {blob, type, ext, ms} or null. */
  function take() {
    if (phase !== 'review' || !clip) return null;
    const c = { blob: clip.blob, type: clip.type, ext: clip.ext, ms: clip.ms };
    dropClip();
    set('idle');
    return c;
  }

  /** Throws away whatever is in progress or waiting. */
  function discard() {
    seq++;
    release();
    chunks = [];
    dropClip();
    set('idle');
  }
  /** The chat switched or the page hid: never keep the mic open. A recording becomes a clip to review. */
  function leave(reason = 'hidden') {
    if (phase === 'asking') { seq++; release(); set('idle'); } else if (phase === 'recording') stop(reason);
  }
  /** Clears a message with no clip behind it. */
  function dismiss() { if (!clip && (phase === 'error' || phase === 'idle')) set('idle'); }
  function destroy() { seq++; release(); dropClip(); phase = 'idle'; }

  return {
    record, stop, take, discard, leave, dismiss, destroy, view,
    get stream() { return phase === 'recording' ? stream : null; },
  };
}

// ---------------------------------------------------------------- drawing

function fit(canvas) {
  const r = canvas.getBoundingClientRect(), dpr = canvas.ownerDocument.defaultView.devicePixelRatio || 1;
  const w = Math.max(1, Math.round(r.width)), h = Math.max(1, Math.round(r.height));
  if (canvas.width !== Math.round(w * dpr) || canvas.height !== Math.round(h * dpr)) { canvas.width = Math.round(w * dpr); canvas.height = Math.round(h * dpr); }
  const ctx = canvas.getContext('2d');
  if (ctx) ctx.setTransform(dpr, 0, 0, dpr, 0, 0);
  return { ctx, w, h };
}

/** Bars that fit a canvas of width w (2px bars, 2px gaps). */
export const barsFor = (w) => Math.max(8, Math.floor(w / 4));

/** Draws rounded bars centred on the midline; bars left of progress (0..1) use --wave-played. */
export function drawBars(canvas, values, progress = 0) {
  const { ctx, w, h } = fit(canvas);
  if (!ctx || !values.length) return;
  const cs = canvas.ownerDocument.defaultView.getComputedStyle(canvas);
  const played = cs.getPropertyValue('--wave-played').trim() || 'currentColor';
  const rest = cs.getPropertyValue('--wave-rest').trim() || 'gray';
  const n = values.length, slot = w / n, bw = Math.max(1.5, Math.min(2.5, slot * 0.6));
  ctx.clearRect(0, 0, w, h);
  for (let i = 0; i < n; i++) {
    const bh = Math.max(2, values[i] * (h - 2));
    const x = i * slot + (slot - bw) / 2, y = (h - bh) / 2;
    ctx.fillStyle = (i + 0.5) / n <= progress ? played : rest;
    ctx.beginPath();
    if (ctx.roundRect) ctx.roundRect(x, y, bw, bh, bw / 2); else ctx.rect(x, y, bw, bh);
    ctx.fill();
  }
}

/**
 * The microphone's level as bars scrolling in from the right while recording, from the
 * recorder's own stream (no second getUserMedia). Returns {stop(), levels()}: levels are every
 * level seen (20 a second), which become the voice message's waveform.
 */
export function liveWave(canvas, stream, AC = globalThis.AudioContext || globalThis.webkitAudioContext) {
  const win = canvas.ownerDocument.defaultView;
  let ctx = null, src = null, an = null, raf = 0, stopped = false, last = 0;
  const all = [];
  try {
    if (AC && stream) {
      ctx = new AC();
      src = ctx.createMediaStreamSource(stream);
      an = ctx.createAnalyser(); an.fftSize = 1024;
      src.connect(an);
    }
  } catch { ctx = null; an = null; }
  const data = an ? new Float32Array(an.fftSize) : null;
  const frame = (t) => {
    if (stopped) return;
    raf = win.requestAnimationFrame(frame);
    if (t - last < 50) return;
    last = t;
    let level = 0;
    if (an) { an.getFloatTimeDomainData(data); let sum = 0; for (const v of data) sum += v * v; level = Math.min(1, Math.sqrt(sum / data.length) * 4); }
    all.push(Math.max(0.04, Math.sqrt(level)));
    const n = barsFor(canvas.getBoundingClientRect().width);
    const tail = all.slice(-n);
    drawBars(canvas, new Array(n - tail.length).fill(0).concat(tail), 1);
  };
  raf = win.requestAnimationFrame(frame);
  return {
    stop() {
      stopped = true;
      win.cancelAnimationFrame(raf);
      try { src?.disconnect(); } catch { /* gone */ }
      try { ctx?.close(); } catch { /* closed */ }
    },
    levels: () => all.slice(),
  };
}

// ---------------------------------------------------------------- the compact player

let playing = null; // the one player that may play at a time

/**
 * A one-line player: play/pause, the waveform you tap or drag to seek (a slider for the keyboard
 * and screen readers: arrows move 2 s, Home/End), and the time. opts:
 *   src             what to play (same-origin or blob: URL)
 *   ms              length in milliseconds when known (a WebM from MediaRecorder carries none)
 *   wave            bar heights 0..255 (or 0..1 with unit: 1); none draws an even line
 *   label           for screen readers ("Voice message from Bob")
 *   onError(audio)  playback could not start (the file isn't here yet)
 * Returns {el, audio, play(), pause(), seek(sec), destroy()}.
 */
export function createPlayer(doc, opts) {
  const win = doc.defaultView;
  const Audio = opts.Audio || win.Audio;
  const el = (tag, cls, text) => { const n = doc.createElement(tag); if (cls) n.className = cls; if (text != null) n.textContent = text; return n; };
  const root = el('div', 'vplayer');
  const audio = new Audio();
  audio.preload = 'metadata';
  let duration = opts.ms > 0 ? opts.ms / 1000 : NaN, dragging = false, raf = 0, destroyed = false, loaded = false;
  const bars = opts.wave?.length ? opts.wave.map((v) => (opts.unit ? v : v / 255)) : new Array(WAVE_BARS).fill(0.12);

  const btn = el('button', 'vplay');
  btn.type = 'button';
  const ico = el('sol-icon');
  btn.append(ico);
  const wave = el('div', 'vwave');
  wave.tabIndex = 0;
  wave.setAttribute('role', 'slider');
  wave.setAttribute('aria-label', 'Position in ' + (opts.label || 'voice message'));
  wave.setAttribute('aria-valuemin', '0');
  const canvas = el('canvas');
  canvas.setAttribute('aria-hidden', 'true');
  wave.append(canvas);
  const time = el('span', 'vtime');
  root.append(btn, wave, time);

  const known = () => Number.isFinite(duration) && duration > 0;
  const pos = () => (Number.isFinite(audio.currentTime) ? audio.currentTime : 0);
  function paint() {
    if (destroyed) return;
    const p = known() ? Math.min(1, pos() / duration) : 0;
    const started = pos() > 0 || !audio.paused;
    time.textContent = started ? dur(pos() * 1000) : known() ? dur(duration * 1000) : '0:00';
    wave.setAttribute('aria-valuemax', known() ? String(Math.round(duration)) : '0');
    wave.setAttribute('aria-valuenow', String(Math.round(pos())));
    wave.setAttribute('aria-valuetext', known() ? `${dur(pos() * 1000)} of ${dur(duration * 1000)}` : dur(pos() * 1000));
    const w = canvas.getBoundingClientRect().width;
    if (canvas.isConnected && w) drawBars(canvas, resample(bars, barsFor(w)), p);
  }
  function setPlaying(on) {
    root.classList.toggle('playing', on);
    ico.setAttribute('name', on ? 'pause' : 'play');
    btn.setAttribute('aria-label', (on ? 'Pause ' : 'Play ') + (opts.label || 'voice message'));
    btn.setAttribute('aria-pressed', String(on));
  }
  setPlaying(false);
  const loop = () => { paint(); if (!audio.paused) raf = win.requestAnimationFrame(loop); };
  audio.addEventListener('play', () => { setPlaying(true); win.cancelAnimationFrame(raf); loop(); });
  audio.addEventListener('pause', () => { setPlaying(false); paint(); });
  audio.addEventListener('ended', () => { setPlaying(false); try { audio.currentTime = 0; } catch { /* */ } paint(); });
  audio.addEventListener('timeupdate', paint);
  const learn = () => { if (!known() && Number.isFinite(audio.duration) && audio.duration > 0) { duration = audio.duration; paint(); } };
  audio.addEventListener('loadedmetadata', learn);
  audio.addEventListener('durationchange', learn);
  audio.addEventListener('error', () => { setPlaying(false); root.classList.add('failed'); loaded = false; opts.onError?.(api); });

  function load() { if (!loaded) { loaded = true; root.classList.remove('failed'); audio.src = opts.src; } }
  function seek(sec) {
    load();
    const max = known() ? duration : 0;
    try { audio.currentTime = Math.max(0, Math.min(max, sec)); } catch { /* not seekable yet */ }
    paint();
  }
  function play() {
    load();
    if (playing && playing !== api) playing.pause();
    playing = api;
    const p = audio.play();
    if (p?.catch) p.catch((e) => { if (e?.name !== 'AbortError') setPlaying(false); });
  }
  function pause() { audio.pause(); }

  btn.addEventListener('click', () => (audio.paused ? play() : pause()));
  const fromX = (x) => { const r = wave.getBoundingClientRect(); return known() && r.width ? Math.max(0, Math.min(1, (x - r.left) / r.width)) * duration : 0; };
  wave.addEventListener('pointerdown', (e) => {
    if (!known()) return;
    dragging = true; wave.setPointerCapture?.(e.pointerId); seek(fromX(e.clientX)); e.preventDefault(); e.stopPropagation();
  });
  wave.addEventListener('pointermove', (e) => { if (dragging) seek(fromX(e.clientX)); });
  const end = () => { dragging = false; };
  wave.addEventListener('pointerup', end); wave.addEventListener('pointercancel', end);
  wave.addEventListener('keydown', (e) => {
    const step = { ArrowLeft: -2, ArrowDown: -2, ArrowRight: 2, ArrowUp: 2 }[e.key];
    if (step) seek(pos() + step);
    else if (e.key === 'Home') seek(0);
    else if (e.key === 'End' && known()) seek(duration);
    else if (e.key === ' ' || e.key === 'Enter') (audio.paused ? play : pause)();
    else return;
    e.preventDefault(); e.stopPropagation();
  });
  const ro = typeof win.ResizeObserver === 'function' ? new win.ResizeObserver(() => paint()) : null;
  ro?.observe(wave);
  paint();
  win.requestAnimationFrame(paint);

  const api = {
    el: root, audio, play, pause, seek, paint,
    /** Tries the source again (after "not here yet"). */
    retry() { loaded = false; root.classList.remove('failed'); load(); },
    destroy() {
      destroyed = true; ro?.disconnect(); win.cancelAnimationFrame(raf); audio.pause(); setPlaying(false);
      if (playing === api) playing = null;
      audio.removeAttribute('src'); try { audio.load(); } catch { /* */ }
      root.remove();
    },
  };
  return api;
}

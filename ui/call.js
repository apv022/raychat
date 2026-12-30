// One-to-one voice and video calls in the page (design/DESIGN.md "Calls").
//
// The page runs WebRTC (DTLS-SRTP, the browser's own stack) and the backend does the rest: it
// seals the offer and answer to the other person's devices, removes this device's addresses from
// them, and carries the media packets between the two devices over a Sol stream. So the page
// gathers only host candidates (no STUN or TURN servers are configured, nothing leaves through a
// public relay) and is given one remote candidate: its own backend's relay socket.
//
// The microphone and camera start only when the person starts or answers a call (and only with
// the browser's permission), and every track stops when the call ends, however it ends.

/** How a call reads in the conversation (the same words as the backend's callLabel). */
export function callText(c, mine) {
  const w = c.video ? 'video call' : 'voice call';
  const cap = w[0].toUpperCase() + w.slice(1);
  switch (c.state) {
    case 'ended': case 'failed':
      if (c.dur > 0) return `${cap}, ${mmss(c.dur)}`;
      return c.state === 'failed' ? `${cap} failed` : cap;
    case 'ongoing': return `${cap} in progress`;
    case 'ringing': return mine ? 'Calling…' : `Incoming ${w}`;
    case 'missed': case 'cancelled': return mine ? `${cap}, no answer` : `Missed ${w}`;
    case 'declined': case 'busy': return mine ? `${cap}, declined` : `${cap}, you declined`;
    case 'unsupported': return `${cap} (not possible between two phones yet)`;
  }
  return cap;
}

/** m:ss, or h:mm:ss past an hour. */
export function mmss(ms) {
  const s = Math.max(0, Math.round(ms / 1000));
  const h = Math.floor(s / 3600), m = Math.floor(s / 60) % 60, r = String(s % 60).padStart(2, '0');
  return h ? `${h}:${String(m).padStart(2, '0')}:${r}` : `${m}:${r}`;
}

/** The mid of an SDP's first media section, to add the remote candidate to. */
export function firstMid(sdp) {
  return /^a=mid:(\S+)/m.exec(String(sdp || ''))?.[1] ?? '0';
}

/** What a failed getUserMedia means for a call, in the person's words. */
export function mediaProblem(e, video) {
  const n = e?.name || '';
  if (n === 'NotAllowedError' || n === 'SecurityError') {
    return video ? 'Raychat is not allowed to use the camera or microphone. Allow them in the browser or phone settings and call again.'
      : 'Raychat is not allowed to use the microphone. Allow it in the browser or phone settings and call again.';
  }
  if (n === 'NotFoundError' || n === 'OverconstrainedError') return video ? 'No camera or microphone was found.' : 'No microphone was found.';
  if (n === 'NotReadableError' || n === 'AbortError') return 'Another app is using the microphone or camera.';
  return 'The microphone could not start.';
}

const REASONS = {
  declined: 'Declined', busy: 'Busy', missed: 'No answer', cancelled: 'Cancelled', failed: 'The call dropped',
  ended: 'Call ended', unsupported: 'Calls between two phones need a newer Sol', denied: 'No microphone',
};
export const endWords = (r) => REASONS[r] || 'Call ended';

/**
 * A call controller. deps: { call(action, args) → Promise, RTC (RTCPeerConnection), media
 * (navigator.mediaDevices), bridge (RaychatAndroid or null), onChange(state), setTimeout,
 * clearTimeout, now() }. One call at a time; state is a plain object the page renders.
 */
export function createCall(deps) {
  const { call, RTC, media, bridge = null, onChange = () => {}, now = () => Date.now() } = deps;
  const st = deps.setTimeout || setTimeout, ct = deps.clearTimeout || clearTimeout;
  let s = blank();
  let pc = null, dc = null, local = null, remote = null, timers = [], restartTimer = 0, failTimer = 0;
  let remoteSet = false, seenSeq = 0, busy = false;

  function blank() {
    return { phase: 'idle', id: '', peer: '', name: '', dir: '', video: false, reason: '', note: '', code: '',
      muted: false, cam: false, facing: 'user', speaker: false, since: 0, connectedAt: 0, peerMic: true, peerCam: false, linked: false };
  }
  const set = (patch) => { s = { ...s, ...patch }; onChange(s); };
  const ended = () => s.phase === 'ended' || s.phase === 'idle';

  async function getMedia(video) {
    try { return await getMedia1(video); } catch (e) { throw Object.assign(new Error(mediaProblem(e, video)), { media: true }); }
  }
  async function getMedia1(video) {
    const audio = { echoCancellation: true, noiseSuppression: true, autoGainControl: true };
    try {
      return await media.getUserMedia({ audio, video: video ? { facingMode: 'user', width: { ideal: 1280 }, height: { ideal: 720 } } : false });
    } catch (e) {
      if (!video) throw e;
      // No camera (or not allowed): the call still goes, as a voice call.
      const a = await media.getUserMedia({ audio, video: false });
      set({ note: 'Your camera is off: ' + mediaProblem(e, true).replace('camera or microphone', 'camera') });
      return a;
    }
  }

  function makePC() {
    const p = new RTC({ iceServers: [], bundlePolicy: 'max-bundle', rtcpMuxPolicy: 'require' });
    remote = new MediaStream();
    p.ontrack = (e) => { if (!remote.getTracks().includes(e.track)) remote.addTrack(e.track); set({}); };
    p.onconnectionstatechange = () => {
      const c = p.connectionState;
      if (c === 'connected') {
        ct(restartTimer); ct(failTimer); restartTimer = failTimer = 0;
        set({ phase: 'connected', connectedAt: s.connectedAt || now() });
        sendState();
      } else if ((c === 'disconnected' || c === 'failed') && !ended()) {
        set({ phase: 'reconnecting' });
        // The side that offered restarts ICE after a moment (a network change keeps it from
        // coming back by itself); the other side answers the restart.
        if (s.dir === 'out' && !restartTimer) restartTimer = st(() => { restartTimer = 0; restart(); }, c === 'failed' ? 0 : 2500);
        if (!failTimer) failTimer = st(() => { failTimer = 0; if (s.phase === 'reconnecting') end('failed'); }, 45000);
      }
    };
    dc = p.createDataChannel('ctl', { negotiated: true, id: 0 });
    dc.onopen = sendState;
    dc.onmessage = (e) => {
      try { const m = JSON.parse(e.data); set({ peerMic: m.mic !== false, peerCam: !!m.cam }); } catch { /* not ours */ }
    };
    return p;
  }

  function sendState() {
    if (dc?.readyState === 'open') dc.send(JSON.stringify({ mic: !s.muted, cam: s.cam }));
  }

  async function gathered(p) {
    if (p.iceGatheringState === 'complete') return p.localDescription.sdp;
    await new Promise((res) => {
      const t = st(res, 3000);
      p.addEventListener('icegatheringstatechange', () => { if (p.iceGatheringState === 'complete') { ct(t); res(); } });
    });
    return p.localDescription.sdp;
  }

  function attachLocal(stream) {
    local = stream;
    const a = stream.getAudioTracks()[0], v = stream.getVideoTracks()[0] || null;
    return { a, v };
  }

  async function addRemoteCandidate(cand, sdp) {
    if (!cand) return;
    try { await pc.addIceCandidate({ candidate: cand, sdpMid: firstMid(sdp), sdpMLineIndex: 0 }); } catch { /* replaced by a newer one */ }
  }

  function audioOn() { try { bridge?.callAudio?.(true, !!s.speaker); } catch { /* not on Android */ } }

  /** Starts a call to peer. */
  async function start(peer, name, video) {
    if (!ended() || busy) return;
    busy = true;
    s = { ...blank(), phase: 'starting', peer, name, dir: 'out', video, since: now(), speaker: video };
    onChange(s);
    try {
      const { a, v } = attachLocal(await getMedia(video));
      if (s.phase === 'ended') { stopLocal(); return; }
      pc = makePC();
      pc.addTransceiver(a, { direction: 'sendrecv', streams: [local] });
      pc.addTransceiver(v || 'video', { direction: 'sendrecv', streams: [local] });
      set({ cam: !!v });
      await pc.setLocalDescription(await pc.createOffer());
      const sdp = await gathered(pc);
      if (s.phase === 'ended') { cleanup(); return; }
      const out = await call('raychat.call', { to: peer, sdp, video: !!v || video });
      set({ id: out.id, phase: 'ringing' });
      audioOn();
      poll();
    } catch (e) {
      finish(e?.media ? 'denied' : 'failed', e?.message || String(e));
    } finally { busy = false; }
  }

  /** Answers the ringing call c (from raychat.calls), with the camera or without. */
  async function accept(c, withVideo) {
    if (!ended() || busy) return;
    busy = true;
    s = { ...blank(), phase: 'starting', id: c.id, peer: c.peer, name: c.name, dir: 'in', video: c.video, since: now(), speaker: withVideo };
    onChange(s);
    try {
      const { a, v } = attachLocal(await getMedia(withVideo));
      pc = makePC();
      await pc.setRemoteDescription({ type: 'offer', sdp: c.remote });
      const tr = pc.getTransceivers();
      const at = tr.find((t) => t.receiver.track.kind === 'audio'), vt = tr.find((t) => t.receiver.track.kind === 'video');
      if (at) { await at.sender.replaceTrack(a); at.direction = 'sendrecv'; at.sender.setStreams?.(local); }
      if (vt) { await vt.sender.replaceTrack(v); vt.direction = 'sendrecv'; vt.sender.setStreams?.(local); }
      set({ cam: !!v });
      await pc.setLocalDescription(await pc.createAnswer());
      const sdp = await gathered(pc);
      const out = await call('raychat.answer', { id: c.id, sdp });
      remoteSet = true;
      await addRemoteCandidate(out.candidate, c.remote);
      set({ phase: 'connecting', code: out.code || '' });
      audioOn();
      poll();
    } catch (e) {
      if (e?.media) {
        finish('denied', e.message);
        call('raychat.end_call', { id: c.id, reason: 'declined' }).catch(() => {});
      } else {
        finish('failed', e?.message || String(e));
      }
    } finally { busy = false; }
  }

  /** Declines a ringing call without answering it. */
  function decline(c, reason = 'declined') {
    return call('raychat.end_call', { id: c.id, reason }).catch(() => {});
  }

  async function restart() {
    if (!pc || ended() || s.dir !== 'out') return;
    try {
      await pc.setLocalDescription(await pc.createOffer({ iceRestart: true }));
      const sdp = await gathered(pc);
      const out = await call('raychat.call_update', { id: s.id, sdp });
      s.restartCand = out.candidate;
      s.awaitSeq = true;
    } catch { /* tried again by the next disconnect */ }
  }

  // Follows the call on the backend: the answer, the other side's renegotiations, the end.
  let pollTimer = 0;
  async function poll() {
    ct(pollTimer);
    if (ended() || !s.id) return;
    let list;
    try { list = (await call('raychat.calls', {})).calls; } catch { list = null; }
    if (list && !ended()) await sync(list.find((x) => x.id === s.id));
    if (!ended()) pollTimer = st(poll, s.phase === 'connected' ? 1500 : 500);
  }

  async function sync(c) {
    if (!c) { if (s.phase !== 'starting') finish('ended'); return; }
    if (c.state === 'ended') { finish(c.reason || 'ended'); return; }
    set({ linked: c.linked, code: c.code || s.code });
    if (s.dir === 'out' && !remoteSet && c.remote && c.candidate) {
      remoteSet = true;
      await pc.setRemoteDescription({ type: 'answer', sdp: c.remote });
      await addRemoteCandidate(c.candidate, c.remote);
      if (s.phase === 'ringing') set({ phase: 'connecting' });
    }
    const u = c.update;
    if (u && u.seq > seenSeq && remoteSet) {
      seenSeq = u.seq;
      if (s.dir === 'out') {
        await pc.setRemoteDescription({ type: 'answer', sdp: u.sdp });
        await addRemoteCandidate(s.restartCand, u.sdp);
      } else {
        await pc.setRemoteDescription({ type: 'offer', sdp: u.sdp });
        await pc.setLocalDescription(await pc.createAnswer());
        const sdp = await gathered(pc);
        const out = await call('raychat.call_update', { id: s.id, sdp });
        await addRemoteCandidate(out.candidate, u.sdp);
      }
    }
  }

  function stopLocal() {
    for (const t of local?.getTracks() || []) t.stop();
    local = null;
  }

  function cleanup() {
    ct(pollTimer); ct(restartTimer); ct(failTimer);
    for (const t of timers) ct(t);
    timers = [];
    stopLocal();
    try { pc?.close(); } catch { /* closed */ }
    pc = dc = null;
    remote = null;
    remoteSet = false; seenSeq = 0;
    try { bridge?.callAudio?.(false, false); } catch { /* not on Android */ }
  }

  function finish(reason, note = '') {
    if (s.phase === 'ended') return;
    cleanup();
    set({ phase: 'ended', reason, note: note || s.note });
  }

  /** Hangs up: tells the other side (with how long the call was connected) and stops everything. */
  function end(reason) {
    if (ended()) return Promise.resolve();
    const r = reason || (s.connectedAt ? 'ended' : s.dir === 'out' ? 'cancelled' : 'ended');
    const dur = s.connectedAt ? now() - s.connectedAt : 0;
    const id = s.id;
    finish(r);
    return id ? call('raychat.end_call', { id, reason: r, dur_ms: dur }).catch(() => {}) : Promise.resolve();
  }

  function toggleMute() {
    if (!local) return;
    const muted = !s.muted;
    for (const t of local.getAudioTracks()) t.enabled = !muted;
    set({ muted });
    sendState();
  }

  function videoSender() {
    return pc?.getTransceivers().find((t) => t.receiver.track.kind === 'video')?.sender;
  }

  /** Camera off stops the camera (its light goes off); on starts it again. */
  async function toggleCamera() {
    if (!pc || ended()) return;
    const sender = videoSender();
    if (s.cam) {
      for (const t of local.getVideoTracks()) { t.stop(); local.removeTrack(t); }
      await sender?.replaceTrack(null);
      set({ cam: false });
    } else {
      try {
        const v = (await media.getUserMedia({ video: { facingMode: s.facing } })).getVideoTracks()[0];
        if (ended()) { v.stop(); return; }
        local.addTrack(v);
        await sender?.replaceTrack(v);
        set({ cam: true, note: '' });
      } catch (e) { set({ note: mediaProblem(e, true) }); return; }
    }
    sendState();
  }

  /** The front or back camera (phones), or the next camera (computers). */
  async function switchCamera() {
    if (!s.cam || ended()) return;
    const facing = s.facing === 'user' ? 'environment' : 'user';
    const old = local.getVideoTracks()[0];
    let constraints = { facingMode: { exact: facing } };
    const cams = (await media.enumerateDevices?.() || []).filter((d) => d.kind === 'videoinput');
    if (cams.length > 1 && !bridge) {
      const i = cams.findIndex((d) => d.deviceId === old?.getSettings?.().deviceId);
      constraints = { deviceId: { exact: cams[(i + 1) % cams.length].deviceId } };
    }
    try {
      old?.stop();
      const v = (await media.getUserMedia({ video: constraints })).getVideoTracks()[0];
      if (old) local.removeTrack(old);
      local.addTrack(v);
      await videoSender()?.replaceTrack(v);
      set({ facing });
    } catch (e) {
      set({ note: 'Could not switch the camera.' });
    }
  }

  /** Audio only: the camera goes off and stays off for the rest of the call. */
  async function audioOnly() {
    if (s.cam) await toggleCamera();
    set({ video: false });
  }

  function setSpeaker(on) {
    set({ speaker: on });
    try { bridge?.callAudio?.(true, on); } catch { /* not on Android */ }
  }

  return {
    get state() { return s; },
    get local() { return local; },
    get remote() { return remote; },
    start, accept, decline, end, toggleMute, toggleCamera, switchCamera, audioOnly, setSpeaker,
    /** Forgets an ended call (its screen was closed). */
    reset() { if (s.phase === 'ended') { s = blank(); onChange(s); } },
    /** For tests: the peer connection. */
    get pc() { return pc; },
  };
}

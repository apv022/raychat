import { test, assert } from '/kit/testing.js';
import { createCall, callText, mmss, firstMid, mediaProblem, endWords } from '../call.js';

const tick = () => new Promise((r) => setTimeout(r, 0));
const named = (name) => Object.assign(new Error(name), { name });

function track(kind) {
  return { kind, enabled: true, readyState: 'live', stop() { this.readyState = 'ended'; }, getSettings: () => ({}) };
}
function stream(tracks) {
  return {
    tracks,
    getTracks() { return [...this.tracks]; },
    getAudioTracks() { return this.tracks.filter((t) => t.kind === 'audio'); },
    getVideoTracks() { return this.tracks.filter((t) => t.kind === 'video'); },
    addTrack(t) { this.tracks.push(t); },
    removeTrack(t) { this.tracks = this.tracks.filter((x) => x !== t); },
  };
}
// The browser's media and WebRTC, as far as call.js uses them.
function fakes({ deny = null, noCamera = false } = {}) {
  const f = { asked: [], calls: [], pcs: [], tracks: [] };
  f.media = {
    async getUserMedia(c) {
      f.asked.push(c);
      if (deny) throw named(deny);
      if (c.video && noCamera) throw named('NotFoundError');
      const s = stream([...(c.audio ? [track('audio')] : []), ...(c.video ? [track('video')] : [])]);
      f.tracks.push(...s.tracks);
      return s;
    },
  };
  f.RTC = class {
    constructor(cfg) { this.cfg = cfg; this.tr = []; this.remote = []; this.cands = []; this.iceGatheringState = 'complete'; this.connectionState = 'new'; f.pcs.push(this); }
    addTransceiver(t) { const sender = { track: typeof t === 'string' ? null : t, replaceTrack: async (x) => { sender.track = x; } }; this.tr.push({ sender, receiver: { track: { kind: typeof t === 'string' ? t : t.kind } } }); }
    getTransceivers() { return this.tr; }
    createDataChannel() { return { readyState: 'connecting', send() {} }; }
    async createOffer() { return { type: 'offer', sdp: 'v=0\r\na=mid:0\r\na=ice-ufrag:abcd\r\n' }; }
    async createAnswer() { return { type: 'answer', sdp: 'v=0\r\na=mid:0\r\n' }; }
    async setLocalDescription(d) { this.localDescription = d; }
    async setRemoteDescription(d) { this.remote.push(d); }
    async addIceCandidate(c) { this.cands.push(c); }
    addEventListener() {}
    close() { this.closed = true; }
  };
  f.call = async (action, args) => {
    f.calls.push([action, args]);
    if (action === 'raychat.call') { f.list = [{ id: 'call1', dir: 'out', state: 'ringing' }]; return { id: 'call1' }; }
    if (action === 'raychat.calls') return { calls: f.list || [] };
    return {};
  };
  return f;
}
const make = (f) => createCall({ call: f.call, RTC: f.RTC, media: f.media, setTimeout: (fn, ms) => setTimeout(fn, Math.min(ms, 5)) });

test('call rows read like a phone log, from either side', () => {
  assert.equal(callText({ video: true, state: 'ended', dur: 61000 }, true), 'Video call, 1:01');
  assert.equal(callText({ video: false, state: 'missed' }, false), 'Missed voice call');
  assert.equal(callText({ video: false, state: 'missed' }, true), 'Voice call, no answer');
  assert.equal(callText({ video: false, state: 'declined' }, false), 'Voice call, you declined');
  assert.equal(callText({ video: false, state: 'ringing' }, true), 'Calling…');
  assert.equal(mmss(3725000), '1:02:05');
  assert.equal(mmss(4000), '0:04');
  assert.equal(firstMid('v=0\r\na=mid:audio\r\na=mid:1\r\n'), 'audio');
  assert.equal(endWords('declined'), 'Declined');
});

test('mic denied: nothing is sent, the screen says how to allow it', async () => {
  const f = fakes({ deny: 'NotAllowedError' });
  const c = make(f);
  await c.start('bob', 'Bob', false);
  assert.equal(c.state.phase, 'ended');
  assert.equal(c.state.reason, 'denied');
  assert.ok(/not allowed to use the microphone/.test(c.state.note), c.state.note);
  assert.equal(f.calls.length, 0, 'no call goes out without a microphone');
  assert.ok(/another app/i.test(mediaProblem(named('NotReadableError'), false)));
});

test('a video call with no camera goes as a voice call and says so', async () => {
  const f = fakes({ noCamera: true });
  const c = make(f);
  await c.start('bob', 'Bob', true);
  assert.equal(c.state.phase, 'ringing');
  assert.equal(c.state.cam, false);
  assert.ok(/camera is off/i.test(c.state.note));
  assert.equal(f.calls[0][0], 'raychat.call');
  assert.equal(f.pcs[0].cfg.iceServers.length, 0, 'no STUN or TURN server: nothing public');
  c.end();
});

test('ringing, answered, then ended: the answer and the relay candidate are applied and every track stops', async () => {
  const f = fakes();
  const c = make(f);
  await c.start('bob', 'Bob', true);
  assert.equal(c.state.phase, 'ringing');
  const tracks = [...f.tracks];
  assert.equal(tracks.length, 2);
  f.list = [{ id: 'call1', dir: 'out', state: 'connecting', remote: 'v=0\r\na=mid:0\r\n', candidate: 'candidate:1 1 udp 2130706431 127.0.0.1 5000 typ host', code: '1234 5678' }];
  for (let i = 0; i < 20 && c.state.phase !== 'connecting'; i++) await new Promise((r) => setTimeout(r, 10));
  const pc = f.pcs[0];
  assert.equal(c.state.phase, 'connecting');
  assert.equal(pc.remote[0].type, 'answer');
  assert.equal(pc.cands[0].candidate, f.list[0].candidate);
  assert.equal(c.state.code, '1234 5678');
  await c.end();
  assert.ok(tracks.every((t) => t.readyState === 'ended'), 'mic and camera are off');
  assert.ok(pc.closed);
  const end = f.calls.find(([a]) => a === 'raychat.end_call');
  assert.equal(end[1].reason, 'cancelled', 'ended before it connected: cancelled, so Bob sees a missed call');
});

test('camera off stops the camera; mute disables the mic track', async () => {
  const f = fakes();
  const c = make(f);
  await c.start('bob', 'Bob', true);
  const v = c.local.getVideoTracks()[0], a = c.local.getAudioTracks()[0];
  await c.toggleCamera();
  assert.equal(v.readyState, 'ended');
  assert.equal(c.state.cam, false);
  c.toggleMute();
  assert.equal(a.enabled, false);
  assert.equal(c.state.muted, true);
  await c.toggleCamera();
  assert.equal(c.state.cam, true);
  assert.equal(c.local.getVideoTracks()[0].readyState, 'live');
  await c.end();
  assert.ok(f.tracks.every((t) => t.readyState === 'ended'));
});

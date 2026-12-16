package raychat

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/apv022/sol/sdk/go/sol"
)

// One-to-one voice and video calls (design/DESIGN.md "Calls").
//
// Signaling is ops in the conversation's encrypted feed, like messages: "call" (the offer),
// "call_ans" (the answer), "call_end" and "call_upd" (a renegotiation, such as an ICE restart
// after a network change). So the SDP each side sends, with its DTLS fingerprint, is sealed by
// Raychat's end-to-end encryption and written under the sending device's Sol identity; the call
// log is the same ops.
//
// Media is WebRTC in the UI: audio and video are DTLS-SRTP between the two browsers, the
// established stack, no crypto of Raychat's own. There is no STUN, no TURN and no public
// candidate. Each backend takes every candidate out of the SDP it sends, and the two backends
// carry the UIs' UDP packets over one Sol stream (Dial) between the two devices: each UI sees one
// remote candidate, a relay socket of its own backend on this machine. The relay takes packets
// only from this machine, and only from addresses that sent an ICE check carrying its own UI's
// username fragment (browsers hide their address behind an mDNS name, so the ufrag, not the
// address, is how the relay knows its UI). What Sol (and any Sol relay) sees of a call is a stream between two
// devices of two paired people, its timing and its size; it carries SRTP it cannot open.
//
// The device that offered, or the one that answered, must accept Sol streams: Android's
// external apps cannot yet (a Sol gap), so a call between two phones is refused at once.

// ringFor is how long a call rings before it counts as missed (a variable for tests).
var ringFor = 60 * time.Second

const (
	// endedKeep is how long an ended call stays in raychat.calls, so the UI sees how it ended.
	endedKeep = 30 * time.Second
	// redialFor is how long a dropped stream is dialled again (a laptop waking, a network change)
	// before the call ends as failed.
	redialFor = 90 * time.Second
	// maxSDP bounds an SDP in an op.
	maxSDP = 16 << 10
	// maxPacket is the largest UDP packet carried.
	maxPacket = 1500
)

// callOp is the call part of an op.
type callOp struct {
	ID       string `json:"id"`
	Video    bool   `json:"video,omitempty"`    // call: video asked
	SDP      string `json:"sdp,omitempty"`      // call, call_ans, call_upd: candidates removed
	Dialable bool   `json:"dialable,omitempty"` // call, call_ans: this device accepts Sol streams
	To       string `json:"to,omitempty"`       // call_ans: the offering device
	Reason   string `json:"reason,omitempty"`   // call_end
	Dur      int64  `json:"dur,omitempty"`      // call_end: milliseconds connected
	Seq      int    `json:"seq,omitempty"`      // call_upd: increasing per call
}

var endReasons = map[string]bool{"ended": true, "declined": true, "cancelled": true, "missed": true, "busy": true, "failed": true, "unsupported": true}

func validCallOp(t string, c *callOp) bool {
	if c == nil || !idRe.MatchString(c.ID) || len(c.SDP) > maxSDP {
		return false
	}
	switch t {
	case "call":
		return c.SDP != ""
	case "call_ans":
		return c.SDP != "" && c.To != ""
	case "call_end":
		return endReasons[c.Reason] && c.Dur >= 0
	case "call_upd":
		return c.SDP != "" && c.Seq > 0
	}
	return false
}

// callRec is a call folded from its ops. Ops may arrive in any order (they are in two feeds),
// so every field fills in as its op is folded.
type callRec struct {
	id       string
	from     string // offering person ("" until the offer is folded)
	dev      string // offering device
	time     time.Time
	video    bool
	sdp      string
	dialable bool
	ans      *callAns
	end      *callEnd
	upd      map[string]callUpd // person -> newest renegotiation
}

type callAns struct {
	from, dev, to, sdp string
	dialable           bool
	time               time.Time
}

type callEnd struct {
	by, reason string
	dur        int64
	time       time.Time
}

type callUpd struct {
	dev, sdp string
	seq      int
}

func (c *convo) callLocked(id string) *callRec {
	if c.calls == nil {
		c.calls = map[string]*callRec{}
	}
	r := c.calls[id]
	if r == nil {
		r = &callRec{id: id, upd: map[string]callUpd{}}
		c.calls[id] = r
	}
	return r
}

// answer is the answer the call goes on with: an answer by the other person to the offering
// device. The first one written wins (two devices of a person may both answer).
func (r *callRec) answer() *callAns {
	if r.ans == nil || r.from == "" || r.ans.from == r.from || r.ans.to != r.dev {
		return nil
	}
	return r.ans
}

// foldCall folds one call op written by owner's device dev. It returns a notice when the call
// starts or stops ringing here. a.mu held.
func (a *App) foldCall(c *convo, owner, dev string, at time.Time, t string, o *callOp) *notice {
	r := c.callLocked(o.ID)
	wasRinging := a.ringingLocked(c, r, time.Now())
	switch t {
	case "call":
		if r.from != "" {
			return nil
		}
		r.from, r.dev, r.time, r.video, r.sdp, r.dialable = owner, dev, at, o.Video, o.SDP, o.Dialable
	case "call_ans":
		if r.ans == nil || at.Before(r.ans.time) || (at.Equal(r.ans.time) && dev < r.ans.dev) {
			r.ans = &callAns{from: owner, dev: dev, to: o.To, sdp: o.SDP, dialable: o.Dialable, time: at}
		}
	case "call_end":
		if r.end == nil || at.Before(r.end.time) {
			r.end = &callEnd{by: owner, reason: o.Reason, dur: o.Dur, time: at}
		}
	case "call_upd":
		if u, ok := r.upd[owner]; !ok || o.Seq > u.seq {
			r.upd[owner] = callUpd{dev: dev, sdp: o.SDP, seq: o.Seq}
		}
	}
	a.callChanged(c.peer, r)
	if !a.live {
		return nil
	}
	ringing := a.ringingLocked(c, r, time.Now())
	switch {
	case ringing && !wasRinging:
		// Nothing is written when a call rings out unanswered while the caller's page is
		// closed, so time it here too: the ring notification must turn into a missed call.
		peer, id := c.peer, r.id
		time.AfterFunc(ringFor-time.Since(r.time)+50*time.Millisecond, func() { a.ringTimedOut(peer, id) })
		al := &Alert{Kind: "call", Peer: c.peer, Name: a.nameLocked(c.peer), ID: r.id, Video: r.video, Time: r.time,
			Text: callWord(r.video, "Incoming "), CanAnswer: r.dialable || a.dialable()}
		if a.cfg.Notify == nil {
			return &notice{peer: c.peer, call: al}
		}
		return &notice{peer: c.peer, alert: al}
	case wasRinging && !ringing:
		// Missed unless someone answered or this person declined (on any of their devices).
		missed := r.answer() == nil && (r.end == nil || r.end.by != a.me)
		al := &Alert{Kind: "call_gone", Peer: c.peer, Name: a.nameLocked(c.peer), ID: r.id, Video: r.video, Time: r.time, Missed: missed}
		if missed {
			al.Text = "Missed " + strings.ToLower(callWord(r.video, ""))
		}
		if a.cfg.Notify == nil {
			if missed {
				return &notice{peer: c.peer, call: al}
			}
			return nil
		}
		return &notice{peer: c.peer, alert: al}
	}
	return nil
}

// ringTimedOut tells that a call stopped ringing because nobody answered in time, when nothing
// was written to say so (the caller's device writes "missed" only while its page is open).
func (a *App) ringTimedOut(peer, id string) {
	a.mu.Lock()
	c := a.convos[peer]
	var r *callRec
	if c != nil {
		r = c.calls[id]
	}
	if r == nil || r.from != peer || r.ans != nil || r.end != nil || time.Since(r.time) < ringFor {
		a.mu.Unlock()
		return // answered, ended (and told then) or not this device's ring
	}
	al := &Alert{Kind: "call_gone", Peer: peer, Name: a.nameLocked(peer), ID: id, Video: r.video, Time: r.time,
		Missed: true, Text: "Missed " + strings.ToLower(callWord(r.video, ""))}
	n := notice{peer: peer, alert: al}
	if a.cfg.Notify == nil {
		n = notice{peer: peer, call: al}
	}
	ctx := a.ctx
	a.mu.Unlock()
	if ctx == nil || ctx.Err() != nil {
		return
	}
	a.tell(ctx, []notice{n})
}

func callWord(video bool, prefix string) string {
	if video {
		return prefix + "video call"
	}
	return prefix + "voice call"
}

// ringingLocked reports whether r is a call from the peer ringing on this device: offered less
// than ringFor ago, not answered by me anywhere and not ended. a.mu held.
func (a *App) ringingLocked(c *convo, r *callRec, now time.Time) bool {
	return r.from == c.peer && r.end == nil && r.ans == nil && now.Sub(r.time) < ringFor && now.Sub(r.time) > -ringFor
}

// CallInfo is a call as a message of the conversation shows it.
type CallInfo struct {
	Video  bool   `json:"video"`
	State  string `json:"state"` // ringing, ongoing, ended, missed, declined, cancelled, busy, failed, unsupported
	Dur    int64  `json:"dur,omitempty"`
	Device string `json:"device,omitempty"` // "other" when it was answered on another of my devices
}

// callMessagesLocked are the conversation's calls as messages. a.mu held.
func (a *App) callMessagesLocked(c *convo, live func(string) bool) []Message {
	var out []Message
	now := time.Now()
	for _, r := range c.calls {
		if r.from == "" {
			continue
		}
		ci := &CallInfo{Video: r.video}
		ans := r.answer()
		switch {
		case r.end != nil && ans != nil:
			ci.State, ci.Dur = "ended", r.end.dur
			if r.end.reason == "failed" {
				ci.State = "failed"
			}
		case r.end != nil:
			ci.State = r.end.reason
			if ci.State == "ended" || ci.State == "cancelled" && r.from == c.peer {
				ci.State = "missed" // from my side: they gave up before I answered
			}
		case ans != nil:
			ci.State = "ended"
			if live(r.id) || now.Sub(ans.time) < 10*time.Second {
				ci.State = "ongoing"
			}
		case now.Sub(r.time) < ringFor:
			ci.State = "ringing"
		default:
			ci.State = "missed"
		}
		if ans != nil && ans.from == a.me && ans.dev != a.dev {
			ci.Device = "other"
		}
		out = append(out, Message{ID: r.id, From: r.from, FromName: a.nameLocked(r.from), Me: r.from == a.me, Time: r.time, Call: ci})
	}
	return out
}

// callLabel is how a call reads in a list or a transcript.
func callLabel(c *CallInfo, mine bool) string {
	w := callWord(c.Video, "")
	cap := strings.ToUpper(w[:1]) + w[1:]
	switch c.State {
	case "ended", "failed":
		if c.Dur > 0 {
			return cap + ", " + duration(c.Dur)
		}
		if c.State == "failed" {
			return cap + " failed"
		}
		return cap
	case "ongoing":
		return cap + " in progress"
	case "ringing":
		if mine {
			return "Calling…"
		}
		return "Incoming " + w
	case "missed", "cancelled":
		if mine {
			return cap + ", no answer"
		}
		return "Missed " + w
	case "declined", "busy":
		if mine {
			return cap + ", declined"
		}
		return cap + ", you declined"
	case "unsupported":
		return cap + " (not possible between two phones yet)"
	}
	return cap
}

// ---- SDP: one host candidate in, none out ----

var candRe = regexp.MustCompile(`(?m)^a=candidate:\S+ 1 (?i:udp) \d+ (\S+) (\d+) typ host\b.*$`)

// hostCandidate is the UI's IPv4 UDP host candidate for component 1, when its SDP shows one.
// Browsers often hide it behind an mDNS name (.local); then there is none and uiSide picks.
func hostCandidate(sdp string) (*net.UDPAddr, error) {
	for _, m := range candRe.FindAllStringSubmatch(sdp, -1) {
		ip := net.ParseIP(m[1]).To4()
		port, err := strconv.Atoi(m[2])
		if ip == nil || err != nil || port <= 0 || port > 65535 {
			continue
		}
		return &net.UDPAddr{IP: ip, Port: port}, nil
	}
	return nil, sol.Errorf("unavailable", "no IPv4 host candidate")
}

var ufragRe = regexp.MustCompile(`(?m)^a=ice-ufrag:(\S+)`)

// uiSide is what the backend takes from its own UI's SDP: the ICE username fragment its
// connectivity checks carry (how the relay knows the UI's packets), and the local address to
// put the relay socket on: the UI's own host address when the SDP shows it, else this machine's
// main IPv4 address (the UI runs on this same machine), else loopback.
func uiSide(sdp string) (net.IP, string, error) {
	m := ufragRe.FindStringSubmatch(sdp)
	if m == nil {
		return nil, "", sol.Errorf("bad_request", "the call description has no ICE credentials")
	}
	if ui, err := hostCandidate(sdp); err == nil {
		return ui.IP, m[1], nil
	}
	return mainIP(), m[1], nil
}

// mainIP is the IPv4 address this machine would use toward the internet (nothing is sent to
// find it), or loopback when it has none.
func mainIP() net.IP {
	if c, err := net.Dial("udp4", "198.51.100.1:9"); err == nil {
		defer c.Close()
		if a, ok := c.LocalAddr().(*net.UDPAddr); ok && a.IP.To4() != nil && !a.IP.IsUnspecified() {
			return a.IP.To4()
		}
	}
	return net.IPv4(127, 0, 0, 1).To4()
}

// localIPs are this machine's own addresses: the relay only takes packets that come from it.
func localIPs() []net.IP {
	out := []net.IP{net.IPv4(127, 0, 0, 1)}
	if addrs, err := net.InterfaceAddrs(); err == nil {
		for _, a := range addrs {
			if n, ok := a.(*net.IPNet); ok {
				out = append(out, n.IP)
			}
		}
	}
	return out
}

// stunUser is the USERNAME of a STUN Binding Request (an ICE connectivity check), or "".
// A UI's own check reads "<the other side's ufrag>:<the UI's ufrag>".
func stunUser(p []byte) string {
	if len(p) < 20 || p[0] != 0 || p[1] != 1 || binary.BigEndian.Uint32(p[4:8]) != 0x2112A442 {
		return ""
	}
	n := int(binary.BigEndian.Uint16(p[2:4]))
	if 20+n > len(p) {
		return ""
	}
	a := p[20 : 20+n]
	for len(a) >= 4 {
		t, l := binary.BigEndian.Uint16(a), int(binary.BigEndian.Uint16(a[2:]))
		if 4+l > len(a) {
			return ""
		}
		if t == 0x0006 {
			return string(a[4 : 4+l])
		}
		next := 4 + (l+3)&^3
		if next > len(a) {
			return ""
		}
		a = a[next:]
	}
	return ""
}

// stripCandidates removes every candidate (and end-of-candidates) line, so the SDP sent to the
// other person says nothing of this device's addresses.
func stripCandidates(sdp string) string {
	lines := strings.Split(strings.ReplaceAll(sdp, "\r\n", "\n"), "\n")
	out := lines[:0]
	for _, l := range lines {
		if strings.HasPrefix(l, "a=candidate:") || strings.HasPrefix(l, "a=end-of-candidates") {
			continue
		}
		out = append(out, l)
	}
	return strings.Join(out, "\r\n")
}

// candidateLine is the one remote candidate a UI is given: its own backend's relay socket.
func candidateLine(addr *net.UDPAddr) string {
	return fmt.Sprintf("candidate:1 1 udp 2130706431 %s %d typ host", addr.IP, addr.Port)
}

var fpRe = regexp.MustCompile(`(?m)^a=fingerprint:(\S+ [0-9A-Fa-f:]+)`)

// securityCode is the same eight digits on both devices: a hash of the two DTLS fingerprints
// the call runs on, to compare out loud.
func securityCode(offer, answer string) string {
	a, b := fpRe.FindStringSubmatch(offer), fpRe.FindStringSubmatch(answer)
	if a == nil || b == nil {
		return ""
	}
	fps := []string{strings.ToUpper(a[1]), strings.ToUpper(b[1])}
	sort.Strings(fps)
	sum := sha256.Sum256([]byte(fps[0] + "\n" + fps[1]))
	n := new(big.Int).SetBytes(sum[:8])
	s := fmt.Sprintf("%08d", new(big.Int).Mod(n, big.NewInt(1e8)))
	return s[:4] + " " + s[4:]
}

// ---- live calls on this device ----

// liveCall is a call this device takes part in: its relay socket and its Sol stream.
type liveCall struct {
	id, peer string
	out      bool // this device offered
	video    bool
	dial     bool // this device dials the stream (else it accepts it)
	started  time.Time

	mu        sync.Mutex
	peerDev   string
	ui        *net.UDPAddr   // where the UI's packets came from last: where the other side's go
	uis       []*net.UDPAddr // the UI's addresses: each sent a connectivity check with its ufrag
	ufrag     string         // the UI's ICE username fragment
	locals    []net.IP       // this machine's addresses
	relay     *net.UDPConn
	conn      net.Conn
	linked    time.Time // when the stream last came up
	connected time.Time // first time packets flowed both ways
	ended     time.Time
	reason    string
	seq       int // my last renegotiation
	gotFromUI bool
	gotFromMe bool
	ctx       context.Context
	cancel    context.CancelFunc
}

// Dialable reports whether this instance accepts Sol streams (false in external mode).
func (a *App) dialable() bool { return !a.cfg.NoStreams }

func (a *App) liveCall(id string) *liveCall {
	a.callMu.Lock()
	defer a.callMu.Unlock()
	return a.calls[id]
}

// callChanged is told when a call's ops change: it ends or links a live call. a.mu held; the
// work goes to a goroutine so no lock is held across the network.
func (a *App) callChanged(peer string, r *callRec) {
	lc := a.liveCall(r.id)
	if lc == nil || lc.peer != peer {
		return
	}
	if r.end != nil {
		reason := r.end.reason
		go lc.close(reason)
		return
	}
	if ans := r.answer(); ans != nil && lc.out {
		if ans.from == a.me {
			return // cannot happen: I am the offerer
		}
		lc.mu.Lock()
		first := lc.peerDev == ""
		if first {
			lc.peerDev = ans.dev
			lc.dial = !a.dialable() && ans.dialable
		}
		lc.mu.Unlock()
		if first {
			go a.linkCall(lc)
		}
	}
}

// bindRelay (re)binds the relay socket on ip for a UI whose checks carry ufrag. A new ufrag on
// the same address (an ICE restart) keeps the socket. lc.mu held.
func (lc *liveCall) bindRelay(ip net.IP, ufrag string) (*net.UDPAddr, error) {
	lc.ufrag = ufrag
	if lc.relay != nil && lc.relay.LocalAddr().(*net.UDPAddr).IP.Equal(ip) {
		return lc.relay.LocalAddr().(*net.UDPAddr), nil
	}
	c, err := net.ListenUDP("udp4", &net.UDPAddr{IP: ip})
	if err != nil {
		return nil, sol.Errorf("unavailable", "cannot open a local socket for the call")
	}
	if lc.relay != nil {
		lc.relay.Close()
	}
	lc.relay, lc.ui, lc.uis, lc.locals = c, nil, nil, localIPs()
	go lc.fromUI(c)
	return c.LocalAddr().(*net.UDPAddr), nil
}

// fromUILocked says whether a packet from src is the UI's: src already sent a connectivity
// check with the UI's ufrag, or this packet is one (from this machine). lc.mu held.
func (lc *liveCall) fromUILocked(src *net.UDPAddr, p []byte) bool {
	for _, u := range lc.uis {
		if u.IP.Equal(src.IP) && u.Port == src.Port {
			lc.ui = u
			return true
		}
	}
	u := stunUser(p)
	i := strings.LastIndexByte(u, ':')
	if i < 0 || lc.ufrag == "" || u[i+1:] != lc.ufrag || len(lc.uis) >= 8 {
		return false
	}
	local := false
	for _, ip := range lc.locals {
		local = local || ip.Equal(src.IP)
	}
	if !local {
		return false
	}
	a := &net.UDPAddr{IP: append(net.IP(nil), src.IP...), Port: src.Port}
	lc.uis = append(lc.uis, a)
	lc.ui = a
	return true
}

// fromUI carries the UI's packets into the stream. Anything not from the UI is
// dropped: the socket answers nobody else.
func (lc *liveCall) fromUI(c *net.UDPConn) {
	buf := make([]byte, maxPacket+64)
	frame := make([]byte, 2+maxPacket)
	for {
		n, src, err := c.ReadFromUDP(buf)
		if err != nil {
			return
		}
		lc.mu.Lock()
		conn := lc.conn
		ok := n <= maxPacket && lc.fromUILocked(src, buf[:n])
		if ok {
			lc.gotFromUI = true
		}
		lc.mu.Unlock()
		if !ok || conn == nil {
			continue
		}
		binary.BigEndian.PutUint16(frame, uint16(n))
		copy(frame[2:], buf[:n])
		if _, err := conn.Write(frame[:2+n]); err != nil {
			conn.Close()
		}
	}
}

// fromPeer carries the stream's packets to the UI until the stream ends.
func (lc *liveCall) fromPeer(conn net.Conn) {
	var hdr [2]byte
	buf := make([]byte, maxPacket)
	for {
		if _, err := io.ReadFull(conn, hdr[:]); err != nil {
			return
		}
		n := int(binary.BigEndian.Uint16(hdr[:]))
		if n > maxPacket {
			return
		}
		if _, err := io.ReadFull(conn, buf[:n]); err != nil {
			return
		}
		lc.mu.Lock()
		relay, ui := lc.relay, lc.ui
		lc.gotFromMe = true
		if lc.connected.IsZero() && lc.gotFromUI {
			lc.connected = time.Now()
		}
		lc.mu.Unlock()
		if relay != nil && ui != nil {
			_, _ = relay.WriteToUDP(buf[:n], ui)
		}
	}
}

// attach makes conn the call's stream (a newer one replaces an older one) and serves it.
func (lc *liveCall) attach(conn net.Conn) {
	lc.mu.Lock()
	if !lc.ended.IsZero() {
		lc.mu.Unlock()
		conn.Close()
		return
	}
	old := lc.conn
	lc.conn, lc.linked = conn, time.Now()
	lc.mu.Unlock()
	if old != nil {
		old.Close()
	}
	lc.fromPeer(conn)
	lc.mu.Lock()
	if lc.conn == conn {
		lc.conn = nil
	}
	lc.mu.Unlock()
	conn.Close()
}

func (lc *liveCall) close(reason string) {
	lc.mu.Lock()
	if !lc.ended.IsZero() {
		lc.mu.Unlock()
		return
	}
	lc.ended, lc.reason = time.Now(), reason
	relay, conn := lc.relay, lc.conn
	lc.relay, lc.conn = nil, nil
	lc.mu.Unlock()
	lc.cancel()
	if relay != nil {
		relay.Close()
	}
	if conn != nil {
		conn.Close()
	}
}

// linkCall dials the stream when this device is the one to dial, again whenever it drops.
func (a *App) linkCall(lc *liveCall) {
	lc.mu.Lock()
	dial, dev := lc.dial, lc.peerDev
	lc.mu.Unlock()
	if !dial || dev == "" {
		return
	}
	failingSince := time.Time{}
	for lc.ctx.Err() == nil {
		ctx, cancel := context.WithTimeout(lc.ctx, 15*time.Second)
		conn, err := a.api.Dial(ctx, sol.DialRequest{Person: lc.peer, App: AppID, Device: dev, Path: "/call/" + lc.id})
		cancel()
		if err == nil {
			failingSince = time.Time{}
			lc.attach(conn)
		} else {
			a.logf("raychat: call stream: %v", err)
			if failingSince.IsZero() {
				failingSince = time.Now()
			} else if time.Since(failingSince) > redialFor {
				a.endCall(context.Background(), lc, "failed", 0)
				return
			}
		}
		select {
		case <-lc.ctx.Done():
			return
		case <-time.After(time.Second):
		}
	}
}

// ServeStream takes a Sol stream dialled to "/call/<id>" by the other device of a live call.
// sol.AcceptStream gives it from the app's handler; memsol's OnDial gives it in tests.
func (a *App) ServeStream(conn net.Conn, caller sol.Caller, path string) {
	id, ok := strings.CutPrefix(path, "/call/")
	if !ok || !idRe.MatchString(id) || caller.Self {
		conn.Close()
		return
	}
	// The answer may still be on its way to this device: give it a moment.
	deadline := time.Now().Add(10 * time.Second)
	for {
		if lc := a.liveCall(id); lc != nil {
			lc.mu.Lock()
			okPeer := lc.peer == caller.Person && lc.peerDev != "" && lc.peerDev == caller.Device && !lc.dial
			lc.mu.Unlock()
			if okPeer {
				lc.attach(conn)
				return
			}
		}
		if time.Now().After(deadline) {
			conn.Close()
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = a.pull(ctx, sol.Address(caller.Person, AppID, "dm."+a.me))
		cancel()
		time.Sleep(200 * time.Millisecond)
	}
}

func (a *App) serveCallStream(w http.ResponseWriter, r *http.Request) {
	conn, caller, err := sol.AcceptStream(w, r)
	if err != nil {
		return
	}
	a.ServeStream(conn, caller, r.URL.Path)
}

func (a *App) newLive(id, peer string, out, video bool) *liveCall {
	ctx, cancel := context.WithCancel(context.Background())
	lc := &liveCall{id: id, peer: peer, out: out, video: video, started: time.Now(), ctx: ctx, cancel: cancel}
	a.callMu.Lock()
	defer a.callMu.Unlock()
	if a.calls == nil {
		a.calls = map[string]*liveCall{}
	}
	for k, old := range a.calls {
		old.mu.Lock()
		gone := !old.ended.IsZero() && time.Since(old.ended) > endedKeep
		old.mu.Unlock()
		if gone {
			delete(a.calls, k)
		}
	}
	a.calls[id] = lc
	return lc
}

// endCall writes the end of a live call (once) and closes it here.
func (a *App) endCall(ctx context.Context, lc *liveCall, reason string, dur int64) error {
	lc.mu.Lock()
	done := !lc.ended.IsZero()
	lc.mu.Unlock()
	if done {
		return nil
	}
	lc.close(reason)
	d, err := a.directory(ctx)
	if err != nil {
		return err
	}
	_, _, err = a.seal(ctx, d, lc.peer, op{T: "call_end", Call: &callOp{ID: lc.id, Reason: reason, Dur: dur}})
	return err
}

// ---- actions ----

// CallState is a call as raychat.calls shows it to the UI.
type CallState struct {
	ID     string    `json:"id"`
	Peer   string    `json:"peer"`
	Name   string    `json:"name"`
	Video  bool      `json:"video"`
	Dir    string    `json:"dir"`   // in, out
	State  string    `json:"state"` // ringing, connecting, connected, ended
	Reason string    `json:"reason,omitempty"`
	Since  time.Time `json:"since"`
	// CanAnswer is false when neither device can carry the call (two phones; a Sol gap).
	CanAnswer bool `json:"can_answer"`
	// Remote is the other side's SDP once there is one: the offer (incoming) or the answer.
	Remote string `json:"remote,omitempty"`
	// Candidate is the one remote candidate for this UI: its own backend's relay.
	Candidate string `json:"candidate,omitempty"`
	// Update is the other side's newest renegotiation.
	Update *CallUpdate `json:"update,omitempty"`
	Linked bool        `json:"linked"` // the Sol stream between the devices is up
	Code   string      `json:"code,omitempty"`
}

// CallUpdate is a renegotiation from the other side.
type CallUpdate struct {
	Seq int    `json:"seq"`
	SDP string `json:"sdp"`
}

func (a *App) actCalls(ctx context.Context, _ sol.Call) (any, error) {
	now := time.Now()
	a.mu.Lock()
	var out []CallState
	for peer, c := range a.convos {
		for _, r := range c.calls {
			if r.from == "" {
				continue
			}
			lc := a.liveCall(r.id)
			if lc == nil {
				if a.ringingLocked(c, r, now) {
					out = append(out, CallState{ID: r.id, Peer: peer, Name: a.nameLocked(peer), Video: r.video, Dir: "in",
						State: "ringing", Since: r.time, Remote: r.sdp, CanAnswer: r.dialable || a.dialable()})
				}
				continue
			}
			s := CallState{ID: r.id, Peer: peer, Name: a.nameLocked(peer), Video: r.video, Dir: "in", Since: r.time, CanAnswer: true}
			if lc.out {
				s.Dir = "out"
			}
			ans := r.answer()
			lc.mu.Lock()
			switch {
			case !lc.ended.IsZero():
				s.State, s.Reason = "ended", lc.reason
			case lc.out && ans == nil:
				s.State = "ringing"
			case !lc.connected.IsZero():
				s.State = "connected"
			default:
				s.State = "connecting"
			}
			s.Linked = lc.conn != nil
			if lc.relay != nil && (!lc.out || ans != nil) {
				s.Candidate = candidateLine(lc.relay.LocalAddr().(*net.UDPAddr))
			}
			lc.mu.Unlock()
			if lc.out && ans != nil {
				s.Remote = ans.sdp
			} else if !lc.out {
				s.Remote = r.sdp
			}
			if ans != nil {
				s.Code = securityCode(r.sdp, ans.sdp)
			}
			if u, ok := r.upd[peer]; ok {
				s.Update = &CallUpdate{Seq: u.seq, SDP: u.sdp}
			}
			out = append(out, s)
		}
	}
	a.mu.Unlock()
	// A call nobody answered in time ends as missed, written by the device that offered it.
	for _, s := range out {
		if s.Dir == "out" && s.State == "ringing" && now.Sub(s.Since) > ringFor {
			if lc := a.liveCall(s.ID); lc != nil {
				_ = a.endCall(ctx, lc, "missed", 0)
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Since.Before(out[j].Since) })
	if out == nil {
		out = []CallState{}
	}
	return map[string]any{"calls": out}, nil
}

func (a *App) actCall(ctx context.Context, c sol.Call) (any, error) {
	var in struct {
		To, SDP string
		Video   bool
	}
	if err := c.Decode(&in); err != nil || len(in.SDP) > maxSDP || in.SDP == "" {
		return nil, sol.Errorf("bad_request", "give to and sdp")
	}
	ip, ufrag, err := uiSide(in.SDP)
	if err != nil {
		return nil, err
	}
	d, err := a.directory(ctx)
	if err != nil {
		return nil, err
	}
	peer, err := a.resolve(d, in.To)
	if err != nil {
		return nil, err
	}
	if _, ok := d.contacts[peer]; !ok {
		return nil, sol.Errorf("forbidden", "you are no longer paired with "+a.name(peer))
	}
	if c.DryRun {
		return map[string]any{"dry_run": true, "would": "call " + a.name(peer)}, nil
	}
	id := newID()
	lc := a.newLive(id, peer, true, in.Video)
	lc.mu.Lock()
	_, err = lc.bindRelay(ip, ufrag)
	lc.mu.Unlock()
	if err != nil {
		lc.close("failed")
		return nil, err
	}
	if _, _, err := a.seal(ctx, d, peer, op{T: "call", Call: &callOp{ID: id, Video: in.Video, SDP: stripCandidates(in.SDP), Dialable: a.dialable()}}); err != nil {
		lc.close("failed")
		return nil, err
	}
	return map[string]any{"id": id}, nil
}

// callFor finds the conversation and folded record of a call. a.mu not held.
func (a *App) callFor(id string) (string, callRec, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for peer, c := range a.convos {
		if r, ok := c.calls[id]; ok && r.from != "" {
			cp := *r
			return peer, cp, true
		}
	}
	return "", callRec{}, false
}

func (a *App) actAnswer(ctx context.Context, c sol.Call) (any, error) {
	var in struct{ ID, SDP string }
	if err := c.Decode(&in); err != nil || !idRe.MatchString(in.ID) || in.SDP == "" || len(in.SDP) > maxSDP {
		return nil, sol.Errorf("bad_request", "give id and sdp")
	}
	ip, ufrag, err := uiSide(in.SDP)
	if err != nil {
		return nil, err
	}
	peer, r, ok := a.callFor(in.ID)
	if !ok || r.from != peer {
		return nil, sol.Errorf("not_found", "no such call")
	}
	if r.end != nil || r.ans != nil {
		return nil, sol.Errorf("conflict", "the call has ended or was answered elsewhere")
	}
	if !r.dialable && !a.dialable() {
		return nil, sol.Errorf("unsupported", "calls between two phones need a newer Sol")
	}
	d, err := a.directory(ctx)
	if err != nil {
		return nil, err
	}
	lc := a.newLive(in.ID, peer, false, r.video)
	lc.mu.Lock()
	lc.peerDev = r.dev
	lc.dial = r.dialable
	relay, err := lc.bindRelay(ip, ufrag)
	lc.mu.Unlock()
	if err != nil {
		lc.close("failed")
		return nil, err
	}
	if _, _, err := a.seal(ctx, d, peer, op{T: "call_ans", Call: &callOp{ID: in.ID, SDP: stripCandidates(in.SDP), To: r.dev, Dialable: a.dialable()}}); err != nil {
		lc.close("failed")
		return nil, err
	}
	go a.linkCall(lc)
	return map[string]any{"candidate": candidateLine(relay), "code": securityCode(r.sdp, in.SDP)}, nil
}

func (a *App) actUpdate(ctx context.Context, c sol.Call) (any, error) {
	var in struct{ ID, SDP string }
	if err := c.Decode(&in); err != nil || !idRe.MatchString(in.ID) || in.SDP == "" || len(in.SDP) > maxSDP {
		return nil, sol.Errorf("bad_request", "give id and sdp")
	}
	lc := a.liveCall(in.ID)
	if lc == nil {
		return nil, sol.Errorf("not_found", "no such call on this device")
	}
	ip, ufrag, err := uiSide(in.SDP)
	if err != nil {
		return nil, err
	}
	lc.mu.Lock()
	if !lc.ended.IsZero() {
		lc.mu.Unlock()
		return nil, sol.Errorf("conflict", "the call has ended")
	}
	relay, err := lc.bindRelay(ip, ufrag)
	lc.seq++
	seq := lc.seq
	lc.mu.Unlock()
	if err != nil {
		return nil, err
	}
	d, err := a.directory(ctx)
	if err != nil {
		return nil, err
	}
	if _, _, err := a.seal(ctx, d, lc.peer, op{T: "call_upd", Call: &callOp{ID: in.ID, SDP: stripCandidates(in.SDP), Seq: seq}}); err != nil {
		return nil, err
	}
	return map[string]any{"candidate": candidateLine(relay), "seq": seq}, nil
}

func (a *App) actEndCall(ctx context.Context, c sol.Call) (any, error) {
	var in struct {
		ID, Reason string
		Dur        int64 `json:"dur_ms"`
	}
	if err := c.Decode(&in); err != nil || !idRe.MatchString(in.ID) {
		return nil, sol.Errorf("bad_request", "give id")
	}
	if in.Reason == "" {
		in.Reason = "ended"
	}
	if !endReasons[in.Reason] || in.Dur < 0 {
		return nil, sol.Errorf("bad_request", "bad reason")
	}
	if lc := a.liveCall(in.ID); lc != nil {
		return map[string]any{"ended": true}, a.endCall(ctx, lc, in.Reason, in.Dur)
	}
	// Declining a call that rings here (it never became live on this device).
	peer, r, ok := a.callFor(in.ID)
	if !ok || r.from != peer {
		return nil, sol.Errorf("not_found", "no such call")
	}
	if r.end != nil {
		return map[string]any{"ended": true}, nil
	}
	if r.ans != nil {
		return nil, sol.Errorf("conflict", "the call was answered on another device")
	}
	d, err := a.directory(ctx)
	if err != nil {
		return nil, err
	}
	if _, _, err := a.seal(ctx, d, peer, op{T: "call_end", Call: &callOp{ID: in.ID, Reason: in.Reason}}); err != nil {
		return nil, err
	}
	return map[string]any{"ended": true}, nil
}

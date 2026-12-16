package raychat

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/apv022/sol/sdk/go/sol/memsol"
)

// browser stands in for a UI's WebRTC stack: one UDP socket, the host candidate of its SDP.
type browser struct {
	t     *testing.T
	conn  *net.UDPConn
	ufrag string
	mdns  bool // hide the host candidate behind an mDNS name, as Chrome does
	said  map[string]bool
}

func newBrowser(t *testing.T) *browser {
	c, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return &browser{t: t, conn: c, ufrag: fmt.Sprintf("u%d", c.LocalAddr().(*net.UDPAddr).Port), said: map[string]bool{}}
}

// check is a STUN Binding Request, as an ICE connectivity check, with USERNAME user.
func check(user string) []byte {
	l := len(user)
	pad := (l + 3) &^ 3
	p := make([]byte, 20+4+pad)
	p[1] = 1
	binary.BigEndian.PutUint16(p[2:], uint16(4+pad))
	binary.BigEndian.PutUint32(p[4:], 0x2112A442)
	binary.BigEndian.PutUint16(p[20:], 0x0006)
	binary.BigEndian.PutUint16(p[22:], uint16(l))
	copy(p[24:], user)
	return p
}

// sdp is a minimal SDP with this browser's candidate and a DTLS fingerprint.
func (b *browser) sdp(fp string) string {
	a := b.conn.LocalAddr().(*net.UDPAddr)
	host := a.IP.String()
	if b.mdns {
		host = "4b1e9c6a-1f6e-4a52-9d2b-3c1d9e0f7a11.local"
	}
	return strings.Join([]string{"v=0", "o=- 1 2 IN IP4 127.0.0.1", "s=-", "t=0 0", "a=group:BUNDLE 0",
		"m=audio 9 UDP/TLS/RTP/SAVPF 111", "c=IN IP4 0.0.0.0", "a=mid:0", "a=ice-ufrag:" + b.ufrag, "a=ice-pwd:synthetic-password-0123456789",
		"a=fingerprint:sha-256 " + fp,
		fmt.Sprintf("a=candidate:842163049 1 udp 2122260223 %s %d typ host generation 0", host, a.Port),
		"a=candidate:1 1 udp 2122260223 fe80::1 5000 typ host",
		"a=end-of-candidates", ""}, "\r\n")
}

// sendTo sends one packet to a candidate line's address, after a connectivity check the first
// time (as a browser does: checks come before media).
func (b *browser) sendTo(cand, payload string) {
	b.t.Helper()
	f := strings.Fields(cand)
	addr, err := net.ResolveUDPAddr("udp4", net.JoinHostPort(f[4], f[5]))
	if err != nil {
		b.t.Fatal(err)
	}
	if !b.said[cand] {
		b.said[cand] = true
		if _, err := b.conn.WriteToUDP(check("peer:"+b.ufrag), addr); err != nil {
			b.t.Fatal(err)
		}
	}
	if payload == "" {
		return
	}
	if _, err := b.conn.WriteToUDP([]byte(payload), addr); err != nil {
		b.t.Fatal(err)
	}
}

// recv waits for a packet; it fails the test after a while.
func (b *browser) recv() (string, *net.UDPAddr) {
	b.t.Helper()
	_ = b.conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	buf := make([]byte, 2000)
	for {
		n, from, err := b.conn.ReadFromUDP(buf)
		if err != nil {
			b.t.Fatalf("no packet: %v", err)
		}
		if stunUser(buf[:n]) == "" { // the other browser's checks pass through too
			return string(buf[:n]), from
		}
	}
}

func calls(n *node) []CallState {
	n.t.Helper()
	b, _ := json.Marshal(n.must("raychat.calls", nil)["calls"])
	var out []CallState
	_ = json.Unmarshal(b, &out)
	return out
}

func callIn(n *node, id string) (CallState, bool) {
	for _, c := range calls(n) {
		if c.ID == id {
			return c, true
		}
	}
	return CallState{}, false
}

func streams(p *memsol.Person, n *node) { p.OnDial(AppID, n.app.ServeStream) }

const fpA = "AA:11:22:33:44:55:66:77:88:99:00:AA:BB:CC:DD:EE:FF:00:11:22:33:44:55:66:77:88:99:00:AA:BB:CC:DD"
const fpB = "BB:11:22:33:44:55:66:77:88:99:00:AA:BB:CC:DD:EE:FF:00:11:22:33:44:55:66:77:88:99:00:AA:BB:CC:DD"

// relay carries packets both ways between the two browsers and answers nobody else.
func checkMedia(t *testing.T, ba, bb *browser, candA, candB string) {
	t.Helper()
	// Both start with connectivity checks, as browsers do: that is how each relay learns its UI.
	ba.sendTo(candA, "")
	bb.sendTo(candB, "")
	var got string
	deadline := time.Now().Add(5 * time.Second)
	for got != "from alice" {
		if time.Now().After(deadline) {
			t.Fatal("alice's packet never reached bob")
		}
		ba.sendTo(candA, "from alice")
		_ = bb.conn.SetReadDeadline(time.Now().Add(200 * time.Millisecond))
		buf := make([]byte, 100)
		n, _, err := bb.conn.ReadFromUDP(buf)
		if err == nil && stunUser(buf[:n]) == "" {
			got = string(buf[:n])
		}
	}
	bb.sendTo(candB, "from bob")
	if p, from := ba.recv(); p != "from bob" || from.String() != strings.Fields(candA)[4]+":"+strings.Fields(candA)[5] {
		t.Fatalf("alice got %q from %v", p, from)
	}
}

func TestCallEndToEnd(t *testing.T) {
	_, a, b := pair(t)
	alice := start(t, a.Devices[0], a, "")
	bob := start(t, b.Devices[0], b, "")
	streams(a, alice)
	streams(b, bob)
	ba, bb := newBrowser(t), newBrowser(t)
	bb.mdns = true // bob's browser hides its address, as Chrome does: his relay knows it by its ufrag

	id := alice.must("raychat.call", map[string]any{"to": "Bob", "sdp": ba.sdp(fpA), "video": true})["id"].(string)
	if c, _ := callIn(alice, id); c.State != "ringing" || c.Dir != "out" || c.Candidate != "" {
		t.Fatalf("alice: %+v", c)
	}
	var in CallState
	eventually(t, "ring at bob", func() bool { var ok bool; in, ok = callIn(bob, id); return ok })
	if in.Dir != "in" || in.State != "ringing" || !in.Video || !in.CanAnswer || in.Name != "Alice" {
		t.Fatalf("bob: %+v", in)
	}
	if strings.Contains(in.Remote, "candidate") || strings.Contains(in.Remote, "127.0.0.1 ") || !strings.Contains(in.Remote, fpA) {
		t.Fatalf("the offer bob gets must hold no address of alice's, and her fingerprint: %q", in.Remote)
	}
	if h := bob.history("Alice"); h.Messages[len(h.Messages)-1].Call == nil || h.Messages[len(h.Messages)-1].Call.State != "ringing" {
		t.Fatalf("bob's history: %+v", h.Messages)
	}

	ans := bob.must("raychat.answer", map[string]any{"id": id, "sdp": bb.sdp(fpB)})
	candB := ans["candidate"].(string)
	var out CallState
	eventually(t, "answer at alice", func() bool { out, _ = callIn(alice, id); return out.Candidate != "" && out.Linked })
	if !strings.Contains(out.Remote, fpB) || strings.Contains(out.Remote, "a=candidate") {
		t.Fatalf("alice's view of the answer: %q", out.Remote)
	}
	if out.Code == "" || out.Code != ans["code"] {
		t.Fatalf("security codes differ: %q %q", out.Code, ans["code"])
	}
	checkMedia(t, ba, bb, out.Candidate, candB)
	eventually(t, "connected", func() bool { c, _ := callIn(alice, id); return c.State == "connected" })

	// A stranger's packet to bob's relay goes nowhere, even after a check with another ufrag.
	stranger := newBrowser(t)
	stranger.sendTo(candB, "spoof")
	ba.sendTo(out.Candidate, "after spoof")
	p, _ := bb.recv()
	for p == "from alice" { // left over from checkMedia's retries
		p, _ = bb.recv()
	}
	if p != "after spoof" {
		t.Fatalf("bob got %q", p)
	}

	// The stream drops (a laptop sleeping): bob dials again and media flows.
	bl := bob.app.liveCall(id)
	bl.mu.Lock()
	bl.conn.Close()
	bl.mu.Unlock()
	time.Sleep(50 * time.Millisecond)
	checkMedia(t, ba, bb, out.Candidate, candB)

	// A network change: alice's UI restarts ICE from a new socket; bob sees the update.
	ba2 := newBrowser(t)
	up := alice.must("raychat.call_update", map[string]any{"id": id, "sdp": ba2.sdp(fpA)})
	eventually(t, "update at bob", func() bool { c, _ := callIn(bob, id); return c.Update != nil && c.Update.Seq == 1 })
	checkMedia(t, ba2, bb, up["candidate"].(string), candB)

	alice.must("raychat.end_call", map[string]any{"id": id, "dur_ms": 61000})
	eventually(t, "ended at bob", func() bool { c, _ := callIn(bob, id); return c.State == "ended" && c.Reason == "ended" })
	for _, n := range []*node{alice, bob} {
		h := n.history(map[*node]string{alice: "Bob", bob: "Alice"}[n])
		m := h.Messages[len(h.Messages)-1]
		if m.Call == nil || m.Call.State != "ended" || m.Call.Dur != 61000 || !m.Call.Video {
			t.Fatalf("history: %+v", m)
		}
		if got := preview(m); got != "Video call, 1:01" {
			t.Fatalf("preview %q", got)
		}
	}
	// The relay is closed: nothing reaches bob any more.
	bl.mu.Lock()
	closed := bl.relay == nil
	bl.mu.Unlock()
	if !closed {
		t.Fatal("relay still open after the call")
	}
}

func TestCallDeclineMissAndBusy(t *testing.T) {
	_, a, b := pair(t)
	alice := start(t, a.Devices[0], a, "")
	rec := &alerts{}
	bob := startCfg(t, b.Devices[0], b, rec.cfg("", t))
	ba := newBrowser(t)

	id := alice.must("raychat.call", map[string]any{"to": "Bob", "sdp": ba.sdp(fpA)})["id"].(string)
	eventually(t, "ring alert", func() bool {
		rec.mu.Lock()
		defer rec.mu.Unlock()
		return len(rec.got) == 1 && rec.got[0].Kind == "call" && rec.got[0].ID == id && rec.got[0].Text == "Incoming voice call"
	})
	bob.must("raychat.end_call", map[string]any{"id": id, "reason": "declined"})
	eventually(t, "declined at alice", func() bool { c, _ := callIn(alice, id); return c.State == "ended" && c.Reason == "declined" })
	if _, ok := callIn(bob, id); ok {
		t.Fatal("a declined call still rings")
	}
	rec.mu.Lock()
	gone := len(rec.got) == 2 && rec.got[1].Kind == "call_gone" && !rec.got[1].Missed && rec.got[0].CanAnswer
	rec.mu.Unlock()
	if !gone {
		t.Fatalf("alerts: %+v", rec.got)
	}
	if m := alice.history("Bob").Messages; preview(m[len(m)-1]) != "Voice call, declined" {
		t.Fatalf("alice sees %q", preview(m[len(m)-1]))
	}

	// Nobody answers: the call ends as missed when it has rung long enough.
	old := ringFor
	ringFor = 300 * time.Millisecond
	t.Cleanup(func() { ringFor = old })
	id2 := alice.must("raychat.call", map[string]any{"to": "Bob", "sdp": ba.sdp(fpA)})["id"].(string)
	eventually(t, "ring 2", func() bool { _, ok := callIn(bob, id2); return ok })
	time.Sleep(350 * time.Millisecond)
	if _, ok := callIn(bob, id2); ok {
		t.Fatal("still ringing after the ring time")
	}
	eventually(t, "missed at alice", func() bool { c, _ := callIn(alice, id2); return c.State == "ended" && c.Reason == "missed" })
	m := bob.history("Alice").Messages
	if preview(m[len(m)-1]) != "Missed voice call" {
		t.Fatalf("bob sees %q", preview(m[len(m)-1]))
	}
	eventually(t, "missed alert", func() bool {
		rec.mu.Lock()
		defer rec.mu.Unlock()
		l := rec.got[len(rec.got)-1]
		return l.Kind == "call_gone" && l.ID == id2 && l.Missed && l.Text == "Missed voice call"
	})
	if _, code := bob.call("raychat.answer", map[string]any{"id": id2, "sdp": newBrowser(t).sdp(fpB)}); code != "conflict" {
		t.Fatalf("answering a missed call: %q", code)
	}
}

func TestCallBetweenTwoPhonesIsRefused(t *testing.T) {
	_, a, b := pair(t)
	alice := startCfg(t, a.Devices[0], a, Config{Logf: t.Logf, NoStreams: true})
	rec := &alerts{}
	cfg := rec.cfg("", t)
	cfg.NoStreams = true
	bob := startCfg(t, b.Devices[0], b, cfg)
	id := alice.must("raychat.call", map[string]any{"to": "Bob", "sdp": newBrowser(t).sdp(fpA)})["id"].(string)
	var in CallState
	eventually(t, "ring", func() bool { var ok bool; in, ok = callIn(bob, id); return ok })
	if in.CanAnswer {
		t.Fatal("two phones cannot carry a call yet; the UI must say so instead of offering Answer")
	}
	eventually(t, "ring alert", func() bool {
		rec.mu.Lock()
		defer rec.mu.Unlock()
		return len(rec.got) == 1 && rec.got[0].Kind == "call" && !rec.got[0].CanAnswer
	})
	if _, code := bob.call("raychat.answer", map[string]any{"id": id, "sdp": newBrowser(t).sdp(fpB)}); code != "unsupported" {
		t.Fatalf("answer: %q", code)
	}
}

func TestCallPhoneToDesktop(t *testing.T) {
	// The phone (no streams) calls the desktop: the phone dials the stream once answered.
	_, a, b := pair(t)
	phone := startCfg(t, a.Devices[0], a, Config{Logf: t.Logf, NoStreams: true})
	desk := start(t, b.Devices[0], b, "")
	streams(b, desk)
	bp, bd := newBrowser(t), newBrowser(t)
	id := phone.must("raychat.call", map[string]any{"to": "Bob", "sdp": bp.sdp(fpA)})["id"].(string)
	eventually(t, "ring", func() bool { _, ok := callIn(desk, id); return ok })
	candD := desk.must("raychat.answer", map[string]any{"id": id, "sdp": bd.sdp(fpB)})["candidate"].(string)
	var out CallState
	eventually(t, "linked", func() bool { out, _ = callIn(phone, id); return out.Linked })
	checkMedia(t, bp, bd, out.Candidate, candD)
}

func TestSDPHelpers(t *testing.T) {
	sdp := "v=0\r\na=candidate:1 1 udp 1 abcd.local 5 typ host\r\na=candidate:2 1 UDP 7 10.0.0.2 4000 typ host\r\na=candidate:3 1 udp 2 1.2.3.4 9 typ srflx raddr 10.0.0.2 rport 4000\r\na=end-of-candidates\r\na=mid:0\r\n"
	c, err := hostCandidate(sdp)
	if err != nil || c.String() != "10.0.0.2:4000" {
		t.Fatalf("%v %v", c, err)
	}
	if s := stripCandidates(sdp); strings.Contains(s, "candidate") || !strings.Contains(s, "a=mid:0") {
		t.Fatalf("%q", s)
	}
	if _, err := hostCandidate("v=0\r\na=candidate:1 1 udp 1 abcd.local 5 typ host\r\n"); err == nil {
		t.Fatal("an mDNS-only SDP has no host address")
	}
	// The relay goes on the UI's own address when it shows, else on this machine's main one.
	if ip, uf, err := uiSide(sdp + "a=ice-ufrag:Ab3d\r\n"); err != nil || ip.String() != "10.0.0.2" || uf != "Ab3d" {
		t.Fatalf("%v %q %v", ip, uf, err)
	}
	if ip, uf, err := uiSide("a=ice-ufrag:Zz9y\r\na=candidate:1 1 udp 1 abcd.local 5 typ host\r\n"); err != nil || ip.To4() == nil || uf != "Zz9y" {
		t.Fatalf("%v %q %v", ip, uf, err)
	}
	if _, _, err := uiSide("v=0\r\n"); err == nil {
		t.Fatal("an SDP without ICE credentials is refused")
	}
	if u := stunUser(check("abcd:efgh")); u != "abcd:efgh" {
		t.Fatalf("%q", u)
	}
	for _, p := range [][]byte{nil, []byte("not stun at all, just media bytes"), check("x")[:22], append(check("ab:cd")[:20], 0, 6, 0, 200)} {
		if u := stunUser(p); u != "" {
			t.Fatalf("%q from %x", u, p)
		}
	}
	a, b := securityCode("a=fingerprint:sha-256 AA:BB", "a=fingerprint:sha-256 cc:dd"), securityCode("a=fingerprint:sha-256 CC:DD", "a=fingerprint:sha-256 aa:bb")
	if a == "" || a != b || len(a) != 9 {
		t.Fatalf("codes %q %q", a, b)
	}
}

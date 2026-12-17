package raychat

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/apv022/sol/sdk/go/sol"
	"github.com/apv022/sol/sdk/go/sol/memsol"
)

// node is one device running Raychat in a test.
type node struct {
	t   *testing.T
	p   *memsol.Person
	d   *memsol.Device
	c   *memsol.Client
	app *App
}

func start(t *testing.T, d *memsol.Device, p *memsol.Person, dir string) *node {
	t.Helper()
	c := d.Client(AppID)
	app := New(c, Config{DataDir: dir, Logf: t.Logf})
	if err := app.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Stop)
	return &node{t: t, p: p, d: d, c: c, app: app}
}

// call runs an action through the app's handler as one of the person's own devices.
func (n *node) call(name string, args any) (map[string]any, string) {
	n.t.Helper()
	if args == nil {
		args = map[string]any{}
	}
	body, _ := json.Marshal(args)
	r := httptest.NewRequest("POST", "/_sol/actions/"+name, bytes.NewReader(body))
	r.Header.Set("Sol-Person", n.p.ID)
	r.Header.Set("Sol-Device", n.d.ID)
	r.Header.Set("Sol-Self", "1")
	w := httptest.NewRecorder()
	n.app.Handler().ServeHTTP(w, r)
	var out map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	if w.Code != 200 {
		e, _ := out["error"].(map[string]any)
		code, _ := e["code"].(string)
		return out, code
	}
	return out, ""
}

func (n *node) must(name string, args any) map[string]any {
	n.t.Helper()
	out, code := n.call(name, args)
	if code != "" {
		n.t.Fatalf("%s: %s %v", name, code, out)
	}
	return out
}

func (n *node) history(with string) History {
	n.t.Helper()
	out := n.must("raychat.history", map[string]any{"with": with})
	b, _ := json.Marshal(out)
	var h History
	_ = json.Unmarshal(b, &h)
	return h
}

func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for i := 0; i < 400; i++ {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func pair(t *testing.T) (*memsol.Network, *memsol.Person, *memsol.Person) {
	net := memsol.New()
	a, b := net.AddPerson("Alice"), net.AddPerson("Bob")
	net.Pair(a, b)
	return net, a, b
}

// rawBodies is every entry body of a feed, as Sol stores and carries it.
func rawBodies(t *testing.T, c *memsol.Client, addr string) []byte {
	t.Helper()
	es, err := c.Read(context.Background(), addr, 1, 5000)
	if err != nil {
		t.Fatal(err)
	}
	var all []byte
	for _, e := range es {
		all = append(all, e.Body...)
	}
	return all
}

func TestConversationEndToEnd(t *testing.T) {
	_, a, b := pair(t)
	alice := start(t, a.Devices[0], a, t.TempDir())
	bob := start(t, b.Devices[0], b, t.TempDir())

	sent := alice.must("raychat.send", map[string]any{"to": "Bob", "text": "hello bob, the code is 4417"})
	id := sent["message"].(map[string]any)["id"].(string)

	h := bob.history(a.ID)
	if len(h.Messages) != 1 || h.Messages[0].Text != "hello bob, the code is 4417" || h.Messages[0].Me || h.Unread != 1 {
		t.Fatalf("bob sees %+v", h)
	}
	convs := bob.must("raychat.conversations", nil)["conversations"].([]any)
	if len(convs) != 1 || convs[0].(map[string]any)["unread"].(float64) != 1 || convs[0].(map[string]any)["ready"] != true {
		t.Fatalf("bob's conversations %v", convs)
	}

	bob.must("raychat.send", map[string]any{"to": "alice", "text": "got it", "reply": id})
	bob.must("raychat.mark_read", map[string]any{"with": "Alice"})

	h = alice.history("Bob")
	if len(h.Messages) != 2 || h.Messages[1].Text != "got it" || h.Messages[1].Reply != id || h.Unread != 1 {
		t.Fatalf("alice sees %+v", h)
	}
	if h.ReadByThem != id {
		t.Fatalf("read receipt: %q, want %q", h.ReadByThem, id)
	}
	if bob.history("Alice").Unread != 0 {
		t.Fatal("bob still has unread after mark_read")
	}

	// Sol only ever holds ciphertext.
	for _, addr := range []string{sol.Address(a.ID, AppID, "dm."+b.ID), sol.Address(b.ID, AppID, "dm."+a.ID)} {
		raw := rawBodies(t, alice.c, addr)
		if len(raw) == 0 {
			t.Fatalf("no entries in %s", addr)
		}
		for _, plain := range []string{"hello", "4417", "got it", `"msg"`, `"read"`, `"reply"`} {
			if bytes.Contains(raw, []byte(plain)) {
				t.Fatalf("feed %s holds plaintext %q", addr, plain)
			}
		}
	}
}

func TestPeerWithoutRaychatIsNotReady(t *testing.T) {
	_, a, b := pair(t)
	alice := start(t, a.Devices[0], a, "")
	if _, code := alice.call("raychat.send", map[string]any{"to": "Bob", "text": "hi"}); code != "unavailable" {
		t.Fatalf("send to a peer with no keys: %q", code)
	}
	convs := alice.must("raychat.conversations", nil)["conversations"].([]any)
	if convs[0].(map[string]any)["ready"] != false {
		t.Fatalf("bob shown ready: %v", convs)
	}
	// Once Bob opens Raychat, his key reaches Alice and she can write.
	start(t, b.Devices[0], b, "")
	alice.must("raychat.send", map[string]any{"to": "Bob", "text": "hi"})
}

func TestEveryDeviceOfBothReads(t *testing.T) {
	_, a, b := pair(t)
	laptop := a.AddDevice("laptop", false)
	phone := start(t, a.Devices[0], a, "")
	lap := start(t, laptop, a, "")
	bob := start(t, b.Devices[0], b, "")

	phone.must("raychat.send", map[string]any{"to": "Bob", "text": "from my phone"})
	if h := lap.history("Bob"); len(h.Messages) != 1 || !h.Messages[0].Me || h.Messages[0].Text != "from my phone" {
		t.Fatalf("laptop sees %+v", h)
	}
	bob.must("raychat.send", map[string]any{"to": "Alice", "text": "to both"})
	for _, n := range []*node{phone, lap} {
		if h := n.history("Bob"); len(h.Messages) != 2 || h.Messages[1].Text != "to both" {
			t.Fatalf("%s sees %+v", n.d.Name, h)
		}
	}
	// Reading on one device clears unread on the other.
	lap.must("raychat.mark_read", map[string]any{"with": "Bob"})
	if phone.history("Bob").Unread != 0 {
		t.Fatal("read on laptop not seen on phone")
	}

	// A device added later cannot read what was sealed before it existed, and says so; it reads
	// everything after.
	tablet := start(t, a.AddDevice("tablet", false), a, "")
	h := tablet.history("Bob")
	if len(h.Messages) != 0 || h.Unreadable < 2 {
		t.Fatalf("new device: %+v", h)
	}
	bob.must("raychat.send", map[string]any{"to": "Alice", "text": "welcome tablet"})
	if h := tablet.history("Bob"); len(h.Messages) != 1 || h.Messages[0].Text != "welcome tablet" {
		t.Fatalf("tablet after: %+v", h)
	}
	keys := tablet.must("raychat.keys", nil)["keys"].([]any)
	if len(keys) != 3 {
		t.Fatalf("alice's keys: %v", keys)
	}
}

func TestEditDeleteOnlyOwnMessages(t *testing.T) {
	_, a, b := pair(t)
	alice := start(t, a.Devices[0], a, "")
	bob := start(t, b.Devices[0], b, "")
	id := alice.must("raychat.send", map[string]any{"to": "Bob", "text": "typo"})["message"].(map[string]any)["id"].(string)

	if _, code := bob.call("raychat.edit", map[string]any{"with": "Alice", "id": id, "text": "hacked"}); code != "forbidden" {
		t.Fatalf("bob edited alice's message: %q", code)
	}
	// Even a hand-made op in Bob's own feed naming Alice's message changes nothing.
	d, err := bob.app.directory(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, o := range []op{{T: "del", ID: id}, {T: "edit", ID: id, Text: "forged"}} {
		if _, _, err := bob.app.seal(context.Background(), d, a.ID, o); err != nil {
			t.Fatal(err)
		}
	}
	if h := alice.history("Bob"); h.Messages[0].Text != "typo" || h.Messages[0].Deleted || h.Messages[0].Edited {
		t.Fatalf("forged op applied: %+v", h.Messages[0])
	}

	alice.must("raychat.edit", map[string]any{"with": "Bob", "id": id, "text": "fixed"})
	if m := bob.history("Alice").Messages[0]; m.Text != "fixed" || !m.Edited {
		t.Fatalf("edit: %+v", m)
	}
	alice.must("raychat.delete", map[string]any{"with": "Bob", "id": id})
	if m := bob.history("Alice").Messages[0]; !m.Deleted || m.Text != "" {
		t.Fatalf("delete: %+v", m)
	}
	if _, code := alice.call("raychat.edit", map[string]any{"with": "Bob", "id": id, "text": "again"}); code != "conflict" {
		t.Fatalf("edit after delete: %q", code)
	}
}

func TestGarbageInFeedsIsIgnored(t *testing.T) {
	_, a, b := pair(t)
	alice := start(t, a.Devices[0], a, "")
	bob := start(t, b.Devices[0], b, "")
	ctx := context.Background()
	// Alice's own Raychat feed, written by something other than her app's code.
	alice.c.Share(ctx, sol.ShareRequest{Feed: "dm." + b.ID, People: []string{b.ID}})
	for _, body := range []any{"nope", map[string]any{"v": 1, "id": "x"}, map[string]any{"v": 1, "id": strings.Repeat("a", 26), "n": "AAAA", "ct": "AAAA", "to": []any{map[string]any{"d": b.Devices[0].ID, "kid": "00", "k": "AAAA"}}}} {
		if _, err := alice.c.Append(ctx, "dm."+b.ID, body); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := alice.c.Append(ctx, "keys", map[string]any{"t": "key", "suite": "x", "pub": "AAAA"}); err != nil {
		t.Fatal(err)
	}
	h := bob.history("Alice")
	if len(h.Messages) != 0 {
		t.Fatalf("garbage became messages: %+v", h)
	}
	alice.must("raychat.send", map[string]any{"to": "Bob", "text": "still works"})
	if h := bob.history("Alice"); len(h.Messages) != 1 {
		t.Fatalf("after garbage: %+v", h)
	}
}

func TestCallersAndDryRun(t *testing.T) {
	_, a, b := pair(t)
	alice := start(t, a.Devices[0], a, "")
	start(t, b.Devices[0], b, "")

	r := httptest.NewRequest("POST", "/_sol/actions/raychat.history", strings.NewReader(`{"with":"Bob"}`))
	r.Header.Set("Sol-Person", b.ID)
	w := httptest.NewRecorder()
	alice.app.Handler().ServeHTTP(w, r)
	if w.Code != 403 {
		t.Fatalf("a peer read my history: %d", w.Code)
	}

	body, _ := json.Marshal(map[string]any{"to": "Bob", "text": "draft"})
	r = httptest.NewRequest("POST", "/_sol/actions/raychat.send", bytes.NewReader(body))
	r.Header.Set("Sol-Self", "1")
	r.Header.Set("Sol-Dry-Run", "1")
	w = httptest.NewRecorder()
	alice.app.Handler().ServeHTTP(w, r)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "dry_run") {
		t.Fatalf("dry run: %d %s", w.Code, w.Body)
	}
	if fs, _ := alice.c.Feeds(context.Background(), a.ID); len(fs) != 1 { // only keys
		t.Fatalf("dry run wrote: %v", fs)
	}
	if _, code := alice.call("raychat.send", map[string]any{"to": "Bob", "text": "   "}); code != "bad_request" {
		t.Fatalf("blank message: %q", code)
	}
	if _, code := alice.call("raychat.send", map[string]any{"to": "Bob", "text": strings.Repeat("x", MaxText+1)}); code != "bad_request" {
		t.Fatalf("long message: %q", code)
	}
	if _, code := alice.call("raychat.send", map[string]any{"to": "Carol", "text": "hi"}); code != "not_found" {
		t.Fatalf("unknown person: %q", code)
	}
}

func TestRestartKeepsKeyAndHistory(t *testing.T) {
	_, a, b := pair(t)
	dir := filepath.Join(t.TempDir(), "data")
	alice := start(t, a.Devices[0], a, dir)
	bob := start(t, b.Devices[0], b, "")
	bob.must("raychat.send", map[string]any{"to": "Alice", "text": "before restart"})
	alice.history("Bob")
	alice.app.Stop()

	st, err := os.Stat(filepath.Join(dir, "device-key.json"))
	if err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("key file: %v %v", st, err)
	}
	again := start(t, a.Devices[0], a, dir)
	if h := again.history("Bob"); len(h.Messages) != 1 || h.Messages[0].Text != "before restart" {
		t.Fatalf("after restart: %+v", h)
	}
	es, _ := again.c.Read(context.Background(), sol.Address(a.ID, AppID, "keys"), 1, 100)
	if len(es) != 1 {
		t.Fatalf("key republished on restart: %d entries", len(es))
	}
}

func TestNoticeWithoutText(t *testing.T) {
	_, a, b := pair(t)
	alice := start(t, a.Devices[0], a, "")
	bob := start(t, b.Devices[0], b, "")
	notices := func() []memsol.InboxItem {
		var out []memsol.InboxItem
		for _, it := range b.Inbox() {
			if it.Kind == "notice" {
				out = append(out, it)
			}
		}
		return out
	}
	alice.must("raychat.send", map[string]any{"to": "Bob", "text": "secret one"})
	eventually(t, "a notice", func() bool { return len(notices()) == 1 })
	alice.must("raychat.send", map[string]any{"to": "Bob", "text": "secret two"})
	bob.history("Alice")
	time.Sleep(20 * time.Millisecond)
	if n := notices(); len(n) != 1 || strings.Contains(n[0].Title+n[0].Body, "secret") || !strings.Contains(n[0].Title, "Alice") {
		t.Fatalf("notices: %+v", n)
	}
	bob.must("raychat.mark_read", map[string]any{"with": "Alice"})
	alice.must("raychat.send", map[string]any{"to": "Bob", "text": "secret three"})
	eventually(t, "a second notice after reading", func() bool { return len(notices()) == 2 })
}

func TestExportMarkdown(t *testing.T) {
	_, a, b := pair(t)
	alice := start(t, a.Devices[0], a, "")
	bob := start(t, b.Devices[0], b, "")
	alice.must("raychat.send", map[string]any{"to": "Bob", "text": "line one\nline two"})
	bob.must("raychat.send", map[string]any{"to": "Alice", "text": "ok"})
	out := alice.must("raychat.export", map[string]any{"with": "Bob"})
	md := out["markdown"].(string)
	for _, want := range []string{"# Raychat with Bob", "You: line one\n  line two", "Bob: ok"} {
		if !strings.Contains(md, want) {
			t.Fatalf("export lacks %q:\n%s", want, md)
		}
	}
	if out["filename"] != "raychat-bob.md" {
		t.Fatalf("filename %v", out["filename"])
	}
}

func TestManifestActionsAllHandled(t *testing.T) {
	m, err := sol.ParseManifest(ManifestJSON)
	if err != nil {
		t.Fatal(err)
	}
	act := sol.NewActions(m)
	(&App{}).registerActions(act)
	if miss := act.Missing(); len(miss) > 0 {
		t.Fatalf("unhandled: %v", miss)
	}
}

// alerts records Config.Notify and Config.Read calls.
type alerts struct {
	mu    sync.Mutex
	got   []Alert
	reads []string
}

func (r *alerts) cfg(dir string, t *testing.T) Config {
	return Config{DataDir: dir, Logf: t.Logf,
		Notify: func(a Alert) { r.mu.Lock(); r.got = append(r.got, a); r.mu.Unlock() },
		Read:   func(p string) { r.mu.Lock(); r.reads = append(r.reads, p); r.mu.Unlock() }}
}

func (r *alerts) texts() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []string
	for _, a := range r.got {
		out = append(out, a.Text)
	}
	return out
}

func startCfg(t *testing.T, d *memsol.Device, p *memsol.Person, cfg Config) *node {
	t.Helper()
	c := d.Client(AppID)
	app := New(c, cfg)
	if err := app.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Stop)
	return &node{t: t, p: p, d: d, c: c, app: app}
}

func TestNotifyEveryMessageWithTextAndCatchUp(t *testing.T) {
	_, a, b := pair(t)
	dir := t.TempDir()
	bot := start(t, b.Devices[0], b, "")
	// History from before Raychat first ran on this phone is not news.
	start(t, a.Devices[0], a, dir).app.Stop()
	bot.must("raychat.send", map[string]any{"to": "Alice", "text": "old news"})

	rec := &alerts{}
	phone := startCfg(t, a.Devices[0], a, rec.cfg(dir, t))
	if got := rec.texts(); len(got) != 0 {
		t.Fatalf("first start alerted history: %v", got)
	}
	if h := phone.history("Bob"); len(h.Messages) != 1 || h.Messages[0].Text != "old news" {
		t.Fatalf("history not readable: %+v", h)
	}
	bot.must("raychat.send", map[string]any{"to": "Alice", "text": "BUY AAPL 190.20"})
	bot.must("raychat.send", map[string]any{"to": "Alice", "text": "SELL TSLA 251.00"})
	eventually(t, "two alerts", func() bool { return len(rec.texts()) == 2 })
	if got := rec.texts(); got[0] != "BUY AAPL 190.20" || got[1] != "SELL TSLA 251.00" {
		t.Fatalf("alerts %v", got)
	}
	if rec.got[0].Name != "Bob" || rec.got[0].Peer != b.ID {
		t.Fatalf("alert %+v", rec.got[0])
	}
	if n := len(a.Inbox()); n != 0 {
		t.Fatalf("also posted %d inbox notices", n)
	}
	phone.must("raychat.mark_read", map[string]any{"with": "Bob"})
	eventually(t, "a read callback", func() bool { rec.mu.Lock(); defer rec.mu.Unlock(); return len(rec.reads) > 0 })

	// Messages that arrive while the app is down are alerted when it comes back, once.
	phone.app.Stop()
	bot.must("raychat.send", map[string]any{"to": "Alice", "text": "while you were away"})
	rec2 := &alerts{}
	startCfg(t, a.Devices[0], a, rec2.cfg(dir, t)).app.Stop()
	if got := rec2.texts(); len(got) != 1 || got[0] != "while you were away" {
		t.Fatalf("catch-up: %v", got)
	}
	rec3 := &alerts{}
	startCfg(t, a.Devices[0], a, rec3.cfg(dir, t))
	if got := rec3.texts(); len(got) != 0 {
		t.Fatalf("alerted again after restart: %v", got)
	}
}

// row finds person's row in a conversations list.
func row(t *testing.T, rows []Conversation, person string) Conversation {
	t.Helper()
	for _, r := range rows {
		if r.Person == person {
			return r
		}
	}
	t.Fatalf("no row for %s in %+v", person, rows)
	return Conversation{}
}

// convs is raychat.conversations decoded, as the UI receives it.
func (n *node) convs() []Conversation {
	n.t.Helper()
	out := n.must("raychat.conversations", nil)
	b, _ := json.Marshal(out["conversations"])
	var rows []Conversation
	_ = json.Unmarshal(b, &rows)
	return rows
}

// The UI splits Chats (has_history) from New chat (contacts never written to), so a real
// conversation must say so even when its preview is blank, and readiness and presence must stay
// separate signals.
func TestConversationsTellHistoryReadyAndOnlineApart(t *testing.T) {
	_, a, b := pair(t)
	alice := start(t, a.Devices[0], a, "")
	start(t, b.Devices[0], b, "")

	eventually(t, "bob's key", func() bool { return row(t, alice.convs(), b.ID).Ready })
	if r := row(t, alice.convs(), b.ID); r.HasHistory || r.Last != "" || !r.Time.IsZero() {
		t.Fatalf("contact never written to looks like a conversation: %+v", r)
	}
	if raw, _ := json.Marshal(row(t, alice.convs(), b.ID)); bytes.Contains(raw, []byte("has_history")) {
		t.Fatalf("has_history should be omitted when false (older clients): %s", raw)
	}

	// A ready contact who is offline stays ready.
	b.SetOnline(false)
	eventually(t, "bob offline", func() bool { return !row(t, alice.convs(), b.ID).Online })
	if !row(t, alice.convs(), b.ID).Ready {
		t.Fatal("offline contact shown not ready")
	}
	b.SetOnline(true)

	// Deleting the only message keeps the conversation.
	id := alice.must("raychat.send", map[string]any{"to": b.ID, "text": "synthetic one"})["message"].(map[string]any)["id"].(string)
	alice.must("raychat.delete", map[string]any{"with": b.ID, "id": id})
	if r := row(t, alice.convs(), b.ID); !r.HasHistory || r.Last != "Message deleted" {
		t.Fatalf("conversation with its last message deleted: %+v", r)
	}

	// A device added later has a blank preview but still a conversation.
	tablet := start(t, a.AddDevice("tablet", false), a, "")
	if r := row(t, tablet.convs(), b.ID); !r.HasHistory || r.Last != "" || !r.Time.IsZero() {
		t.Fatalf("unreadable-only conversation on a new device: %+v", r)
	}

	d, err := alice.app.directory(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	// The last device of Bob that had a key is no longer listed: not ready, still a contact.
	noDevices := directory{contacts: d.contacts, devices: map[string]map[string]sol.Device{a.ID: d.devices[a.ID], b.ID: {}}}
	if r := row(t, alice.app.conversations(noDevices), b.ID); r.Ready || !r.Contact || !r.HasHistory {
		t.Fatalf("contact without a listed keyed device: %+v", r)
	}
	// Unpaired: the history stays readable, and nobody can be written to.
	unpaired := directory{contacts: map[string]sol.Contact{}, devices: map[string]map[string]sol.Device{a.ID: d.devices[a.ID]}}
	if r := row(t, alice.app.conversations(unpaired), b.ID); r.Ready || r.Contact || !r.HasHistory {
		t.Fatalf("unpaired conversation: %+v", r)
	}
	if h := alice.app.history(unpaired, b.ID, 0); h.Ready || h.Contact || len(h.Messages) != 1 || !h.Messages[0].Deleted {
		t.Fatalf("unpaired history: %+v", h)
	}
}

// flaky wraps an API so a test can end its events stream (as Sol does for a refused resume or
// a restart) and keep it refused for a while, like a device that slept and woke up.
type flaky struct {
	sol.API
	mu   sync.Mutex
	down bool
	cut  chan struct{} // closed to end the current stream
	subs int
}

func (f *flaky) Events(ctx context.Context, o sol.EventOptions) (<-chan sol.Event, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.down {
		return nil, sol.Errorf("unavailable", "asleep")
	}
	in, err := f.API.Events(ctx, o)
	if err != nil {
		return nil, err
	}
	f.subs++
	cut := make(chan struct{})
	f.cut = cut
	out := make(chan sol.Event)
	go func() {
		defer close(out)
		for {
			select {
			case e, ok := <-in:
				if !ok {
					return
				}
				select {
				case out <- e:
				case <-cut:
					return
				case <-ctx.Done():
					return
				}
			case <-cut:
				return
			case <-ctx.Done():
				return
			}
		}
	}()
	return out, nil
}

// sleep ends the stream and refuses new ones until wake.
func (f *flaky) sleep() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.down = true
	if f.cut != nil {
		close(f.cut)
		f.cut = nil
	}
}

func (f *flaky) wake() { f.mu.Lock(); f.down = false; f.mu.Unlock() }

func (f *flaky) subscriptions() int { f.mu.Lock(); defer f.mu.Unlock(); return f.subs }

// TestNotifyExactlyOnceAcrossSleepAndReconnect is the regression for a deaf Raychat: once the
// events stream ended for good the follow loop exited, so nothing sent afterwards notified until
// the process was restarted. Every incoming message must notify once, own messages never, and
// nothing may repeat after the reconnect or a restart.
func TestNotifyExactlyOnceAcrossSleepAndReconnect(t *testing.T) {
	_, a, b := pair(t)
	dir := t.TempDir()
	bot := start(t, b.Devices[0], b, "")
	start(t, a.Devices[0], a, dir).app.Stop() // first run: history is not news

	rec := &alerts{}
	fl := &flaky{API: a.Devices[0].Client(AppID)}
	app := New(fl, rec.cfg(dir, t))
	app.resubscribeWait = 10 * time.Millisecond
	if err := app.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Stop)
	phone := &node{t: t, p: a, d: a.Devices[0], c: a.Devices[0].Client(AppID), app: app}

	send := func(n *node, to, prefix string, from, upto int) (want []string) {
		for i := from; i <= upto; i++ {
			text := fmt.Sprintf("%s-%d", prefix, i)
			n.must("raychat.send", map[string]any{"to": to, "text": text})
			want = append(want, text)
		}
		return want
	}
	var want []string
	want = append(want, send(bot, "Alice", "in", 1, 3)...)
	eventually(t, "first three alerts", func() bool { return len(rec.texts()) == 3 })
	send(phone, "Bob", "own", 1, 1)

	fl.sleep()
	want = append(want, send(bot, "Alice", "in", 4, 8)...) // arrive while the phone is away
	send(phone, "Bob", "own", 2, 2)
	time.Sleep(100 * time.Millisecond)
	before := fl.subscriptions()
	fl.wake()
	eventually(t, "resubscribed", func() bool { return fl.subscriptions() > before })
	want = append(want, send(bot, "Alice", "in", 9, 10)...) // and one live after waking

	eventually(t, "all alerts", func() bool { return len(rec.texts()) >= len(want) })
	time.Sleep(200 * time.Millisecond) // a duplicate would show up now
	got := rec.texts()
	sort.Strings(got)
	sort.Strings(want)
	if !slices.Equal(got, want) {
		t.Fatalf("alerts after reconnect\n got %v\nwant %v", got, want)
	}
	if h := phone.history("Bob"); len(h.Messages) != len(want)+2 {
		t.Fatalf("history has %d messages, want %d", len(h.Messages), len(want)+2)
	}

	// A restart repeats nothing.
	app.Stop()
	rec2 := &alerts{}
	startCfg(t, a.Devices[0], a, rec2.cfg(dir, t))
	if got := rec2.texts(); len(got) != 0 {
		t.Fatalf("alerted again after restart: %v", got)
	}
}

// TestProfileFollowsRenameAndAvatar: when Sol shows a contact (or me) under a new name or
// picture, the list, the history and "me" follow, while the person id, the keys and the whole
// conversation stay as they were.
func TestProfileFollowsRenameAndAvatar(t *testing.T) {
	net, a, b := pair(t)
	var mu sync.Mutex
	pics := map[string]string{}
	setPic := func(person, url string) { mu.Lock(); pics[person] = url; mu.Unlock() }
	cfg := Config{Logf: t.Logf, Avatar: func(p string) string { mu.Lock(); defer mu.Unlock(); return pics[p] }}
	alice := startCfg(t, a.Devices[0], a, cfg)
	bob := start(t, b.Devices[0], b, "")
	bob.must("raychat.send", map[string]any{"to": "Alice", "text": "synthetic one"})
	eventually(t, "message", func() bool { return len(alice.history(b.ID).Messages) == 1 })
	alice.must("raychat.send", map[string]any{"to": b.ID, "text": "synthetic two"})
	fp := func() any { return alice.must("raychat.keys", map[string]any{"with": b.ID})["keys"] }
	keysBefore := fp()

	r := row(t, alice.convs(), b.ID)
	if r.Name != "Bob" || r.Avatar != "" {
		t.Fatalf("before: %+v", r)
	}
	// Bob renames himself and gets a picture; Alice renames herself too.
	b.Rename("Robert")
	a.Rename("Alicia")
	setPic(b.ID, "/avatars/bobpic1")
	setPic(a.ID, "/avatars/alicepic")
	net.Pair(a, b) // memsol's way to announce a contact change
	eventually(t, "new name", func() bool { return row(t, alice.convs(), b.ID).Name == "Robert" })
	r = row(t, alice.convs(), b.ID)
	if r.Avatar != "/avatars/bobpic1" || r.Person != b.ID || !r.Ready {
		t.Fatalf("after rename: %+v", r)
	}
	out := alice.must("raychat.conversations", nil)
	me, _ := out["me"].(map[string]any)
	if me["name"] != "Alicia" || me["avatar"] != "/avatars/alicepic" || me["person"] != a.ID {
		t.Fatalf("me: %v", me)
	}
	h := alice.history(b.ID)
	if len(h.Messages) != 2 || h.Name != "Robert" || h.Messages[0].FromName != "Robert" || h.Messages[0].Text != "synthetic one" {
		t.Fatalf("history after rename: %+v", h)
	}
	if b, a2 := fmt.Sprint(keysBefore), fmt.Sprint(fp()); b != a2 {
		t.Fatalf("keys changed: %s vs %s", b, a2)
	}
	// Picture change alone, then the conversation keeps working both ways.
	setPic(b.ID, "/avatars/bobpic2")
	if r = row(t, alice.convs(), b.ID); r.Avatar != "/avatars/bobpic2" {
		t.Fatalf("avatar change: %+v", r)
	}
	bob.must("raychat.send", map[string]any{"to": a.ID, "text": "synthetic three"})
	eventually(t, "message after rename", func() bool { return len(alice.history(b.ID).Messages) == 3 })
}

// A contact who does not show their devices (Sol device privacy) sends no device names: the
// keys of their devices are still listed, labelled by device id, for comparing in person.
func TestKeysWithoutDeviceNames(t *testing.T) {
	_, a, b := pair(t)
	b.Devices[0].Name = ""
	alice := start(t, a.Devices[0], a, "")
	bob := start(t, b.Devices[0], b, "")
	bob.must("raychat.send", map[string]any{"to": "Alice", "text": "synthetic hello"})
	eventually(t, "message", func() bool { return len(alice.history(b.ID).Messages) == 1 })
	keys := alice.must("raychat.keys", map[string]any{"with": b.ID})["keys"].([]any)
	if len(keys) != 1 {
		t.Fatalf("keys: %v", keys)
	}
	k := keys[0].(map[string]any)
	if want := "Device " + shortID(b.Devices[0].ID); k["device_name"] != want || k["fingerprint"] == "" {
		t.Fatalf("key row %v, want name %q", k, want)
	}
}

// olderArrival models a message persisted by Sol after a newer message, but
// with an older sender timestamp. The contents and ordering remain unchanged.
type olderArrival struct {
	sol.API
	feed string
}

func (f olderArrival) Read(ctx context.Context, feed string, from uint64, limit int) ([]sol.Entry, error) {
	es, err := f.API.Read(ctx, feed, from, limit)
	if feed == f.feed {
		es = append([]sol.Entry(nil), es...)
		for i := range es {
			if es[i].Pos == 2 {
				es[i].Time = time.Unix(1, 0)
			}
		}
	}
	return es, err
}

func TestNotifyOlderArrivalAfterRestart(t *testing.T) {
	_, a, b := pair(t)
	dir := t.TempDir()
	bot := start(t, b.Devices[0], b, "")
	api := olderArrival{API: a.Devices[0].Client(AppID), feed: sol.Address(b.ID, AppID, "dm."+a.ID)}
	startPhone := func(rec *alerts) *App {
		phone := New(api, rec.cfg(dir, t))
		if err := phone.Start(t.Context()); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(phone.Stop)
		return phone
	}
	live := &alerts{}
	phone := startPhone(live)
	bot.must("raychat.send", map[string]any{"to": "Alice", "text": "newer timestamp"})
	eventually(t, "live alert", func() bool { return len(live.texts()) == 1 })
	phone.Stop()
	bot.must("raychat.send", map[string]any{"to": "Alice", "text": "late arrival"})
	after := &alerts{}
	startPhone(after).Stop()
	if got := after.texts(); len(got) != 1 || got[0] != "late arrival" {
		t.Fatalf("catch-up: %v", got)
	}
	again := &alerts{}
	startPhone(again).Stop()
	if got := again.texts(); len(got) != 0 {
		t.Fatalf("repeated alert at restart: %v", got)
	}
}

func TestAlertCheckpointAfterFeedRestore(t *testing.T) {
	saved := map[string]uint64{"restored": 90, "intact": 7}
	resetRegressedAlertPositions(saved, map[string]uint64{"restored": 5, "intact": 9})
	if !afterAlertCheckpoint(&message{feed: "restored", pos: 5}, saved, time.Time{}) {
		t.Fatal("a reused position on a restored feed was suppressed")
	}
	if afterAlertCheckpoint(&message{feed: "intact", pos: 7}, saved, time.Time{}) ||
		!afterAlertCheckpoint(&message{feed: "intact", pos: 8}, saved, time.Time{}) {
		t.Fatal("unrelated feed's checkpoint changed")
	}
}

// Pairing while the events stream is down leaves no person event to trigger
// sharing. The other side must still be able to send without a manual restart.
func TestPairDuringDisconnect(t *testing.T) {
	net := memsol.New()
	a, b := net.AddPerson("Alice"), net.AddPerson("Bob")
	fl := &flaky{API: a.Client(AppID)}
	rec := &alerts{}
	app := New(fl, rec.cfg(t.TempDir(), t))
	app.resubscribeWait = 10 * time.Millisecond
	if err := app.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Stop)
	fl.sleep()
	net.Pair(a, b)
	bob := start(t, b.Devices[0], b, "")
	fl.wake()
	eventually(t, "key shared with new contact", func() bool {
		return bob.history("Alice").Ready
	})

	fl.sleep()
	const body = "synthetic offline delivery"
	bob.must("raychat.send", map[string]any{"to": a.ID, "text": body})
	raw := rawBodies(t, bob.c, sol.Address(b.ID, AppID, "dm."+a.ID))
	if len(raw) == 0 || bytes.Contains(raw, []byte(body)) {
		t.Fatal("expected ciphertext in DM feed")
	}
	fl.wake()
	eventually(t, "incoming alert", func() bool { return len(rec.texts()) > 0 })
	app.Stop()
	if !slices.Equal(rec.texts(), []string{body}) {
		t.Fatal("expected exactly one matching alert")
	}
}

// memsol has no unpair operation. Change only the sender's directory view,
// leaving the old keys and readable replicas in place.
type revocationView struct {
	sol.API
	mu            sync.Mutex
	removedDevice string
	unpaired      bool
}

func (v *revocationView) People(ctx context.Context) ([]sol.Contact, error) {
	people, err := v.API.People(ctx)
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.unpaired {
		return nil, err
	}
	for i, p := range people {
		people[i].Devices = slices.DeleteFunc(slices.Clone(p.Devices), func(d sol.Device) bool { return d.ID == v.removedDevice })
	}
	return people, err
}

func TestSendAfterRevocation(t *testing.T) {
	_, a, b := pair(t)
	old := b.AddDevice("old", false)
	removed := start(t, old, b, "")
	current := start(t, b.Devices[0], b, "")
	view := &revocationView{API: a.Client(AppID)}
	app := New(view, Config{})
	if err := app.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Stop)
	alice := &node{t: t, p: a, d: a.Devices[0], c: a.Client(AppID), app: app}
	send := func(body string) string {
		_, code := alice.call("raychat.send", map[string]any{"to": b.ID, "text": body})
		return code
	}
	if send("before") != "" || len(removed.history(a.ID).Messages) != 1 {
		t.Fatal("original device did not decrypt")
	}
	view.mu.Lock()
	view.removedDevice = old.ID
	view.mu.Unlock()
	if send("after") != "" || len(current.history(a.ID).Messages) != 2 {
		t.Fatal("remaining device lost access")
	}
	if h := removed.history(a.ID); len(h.Messages) != 1 || h.Unreadable != 1 {
		t.Fatal("removed device should only decrypt original message")
	}
	view.mu.Lock()
	view.unpaired = true
	view.mu.Unlock()
	if send("blocked") != "forbidden" || len(current.history(a.ID).Messages) != 2 {
		t.Fatal("send after unpair was not blocked")
	}
}

func TestDesktopInboxCatchUp(t *testing.T) {
	_, a, b := pair(t)
	dir := t.TempDir()
	open := func() *node { return start(t, b.Devices[0], b, dir) }
	alice := start(t, a.Devices[0], a, "")
	open().app.Stop()
	send := func() { alice.must("raychat.send", map[string]any{"to": b.ID, "text": "private fixture"}) }
	send()
	send()
	bob := open()
	if len(b.Inbox()) != 1 {
		t.Fatal("expected one notice for two offline messages")
	}
	bob.app.Stop()
	send()
	bob = open()
	send()
	bob.history(a.ID)
	if len(b.Inbox()) != 1 {
		t.Fatal("unread conversation notified again across restart")
	}
	bob.must("raychat.mark_read", map[string]any{"with": a.ID})
	bob.app.Stop()
	send()
	bob = open()
	if len(b.Inbox()) != 2 {
		t.Fatal("missing notice after read and restart")
	}
	data, err := os.ReadFile(bob.app.alertedFile())
	if err != nil || bytes.Contains(data, []byte("private fixture")) {
		t.Fatal("expected a private position-only checkpoint")
	}
}

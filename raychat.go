// Package raychat is Raychat, an end-to-end encrypted messenger that is a Sol app: one-to-one
// conversations with Sol contacts, carried peer to peer by Sol's feeds (design/DESIGN.md).
//
// Each device publishes its public key in the person's "keys" feed, shared with every contact.
// A conversation is two feeds: mine, "dm.<their id>", shared with them, and theirs,
// "dm.<my id>", shared with me. Every entry of a dm feed is an e2e.Envelope sealed to all
// current devices of both people. So Sol (the daemon, its store, anchors, relays) carries
// only ciphertext, and an offline peer catches up from Sol's feed replication.
//
// Invariants:
//   - no plaintext ever goes into a feed, a log line, an error or an inbox notice: the daemon
//     sees envelopes and who talks to whom, never what is said;
//   - feed content is untrusted: every envelope and op is size-checked and validated, and an op
//     only touches messages of its own feed's owner (so nobody edits or deletes another's words);
//   - keys are taken only from a person's own keys feed, signed by the device that publishes
//     them, and encrypted to only while that device is still listed by Sol;
//   - state is rebuilt from the feeds at start and folded in an order-independent way;
//     nothing is polled: feeds are read at start, then follow the events stream, and actions
//     read whatever arrived just before they answer;
//   - every action requires a Sol-Self caller; the UI uses only actions.
package raychat

import (
	"context"
	"crypto/rand"
	_ "embed"
	"encoding/base32"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/apv022/raychat/e2e"
	"github.com/apv022/sol/sdk/go/sol"
)

// AppID is Raychat's Sol app id.
const AppID = "raychat"

// ManifestJSON is the app's app.json.
//
//go:embed app.json
var ManifestJSON []byte

// MaxText is the longest message text in bytes. It keeps an envelope to many devices well
// under Sol's 64 KiB entry limit.
const MaxText = 8000

const keysFeed = "keys"

// Config is how a Raychat instance is set up.
type Config struct {
	// DataDir holds this device's private key. Empty means $SOL_APP_DATA; none at all keeps the
	// key in memory (a new key, and unreadable history, on every start: for tests and dev only).
	DataDir string
	// Listener is where the UI and actions are served; nil means sol.Serve (SOL_APP_LISTEN).
	Listener net.Listener
	// Logf receives diagnostics; nil discards them. Never given message text or keys.
	Logf func(format string, args ...any)
	// Notify, when set, is called once for every new message from a peer, text included,
	// instead of posting a Sol inbox notice (which never carries text). The Android app sets it to
	// show its own notifications. Messages that arrived while the app was not running are
	// reported at start; history from before the first start never is. Called with no lock held.
	Notify func(Alert)
	// Read, when set, is called when a conversation was read, here or on another of my devices,
	// so its notification can go away.
	Read func(peer string)
	// NoStreams says this instance cannot accept Sol streams (external mode: Sol cannot dial an
	// app it did not start). A call then needs the other device to accept the stream.
	NoStreams bool
	// Avatar optionally overrides same-origin avatar URLs for dev and test fixtures.
	// Production resolves hashes from the Sol directory over the existing people scope.
	Avatar func(person string) string
}

// Alert is a new message for Config.Notify.
type Alert struct {
	// Kind is "" for a message, "call" for a call starting to ring here, "call_gone" when it
	// stops ringing (answered, declined or missed: Missed says which).
	Kind   string    `json:"kind,omitempty"`
	Peer   string    `json:"peer"`
	Name   string    `json:"name"`
	ID     string    `json:"id"`
	Text   string    `json:"text"`
	Time   time.Time `json:"time"`
	Video  bool      `json:"video,omitempty"`
	Missed bool      `json:"missed,omitempty"`
	// CanAnswer, for "call": this device can carry the call (false for a call between two
	// phones, which Sol cannot connect yet; the phone then says to answer on a computer).
	CanAnswer bool `json:"can_answer,omitempty"`
}

// devKey is one device's published public key.
type devKey struct {
	pub  []byte
	kid  string
	time time.Time
}

// App is one running Raychat instance.
type App struct {
	api      sol.API
	cfg      Config
	manifest *sol.Manifest
	handler  http.Handler

	me, dev string
	key     *e2e.PrivateKey

	pullMu sync.Mutex // serialises feed reads so each entry is folded once

	mu       sync.Mutex
	cursors  map[string]uint64            // feed address -> last folded pos
	keys     map[string]map[string]devKey // person -> device -> key
	convos   map[string]*convo            // peer -> conversation
	names    map[string]string            // person -> display name
	shared   map[string]bool              // peers whose dm feed this run already shared with them
	notified map[string]bool              // peers with an unread notice already posted
	ctx      context.Context              // Start's, for work that is not a reply (a ring timing out)
	live     bool                         // past the first sync: new messages notify

	uploads uploads // files put by the UI, waiting for raychat.send

	callMu sync.Mutex
	calls  map[string]*liveCall // calls this device takes part in, by id

	resubscribeWait time.Duration // pause between attempts to follow events again

	started bool
	cancel  context.CancelFunc
	wg      sync.WaitGroup
}

// New creates a Raychat instance. Call Start (or Run) to begin.
func New(api sol.API, cfg Config) *App {
	m, err := sol.ParseManifest(ManifestJSON)
	if err != nil {
		panic("raychat: bad embedded app.json: " + err.Error())
	}
	if cfg.DataDir == "" {
		cfg.DataDir = os.Getenv("SOL_APP_DATA")
	}
	a := &App{api: api, cfg: cfg, manifest: m,
		cursors: map[string]uint64{}, keys: map[string]map[string]devKey{}, convos: map[string]*convo{},
		names: map[string]string{}, shared: map[string]bool{}, notified: map[string]bool{}, resubscribeWait: time.Second}
	a.handler = a.buildHandler()
	return a
}

// Handler serves the UI and the action endpoints.
func (a *App) Handler() http.Handler { return a.handler }

func (a *App) logf(format string, args ...any) {
	if a.cfg.Logf != nil {
		a.cfg.Logf(format, args...)
	}
}

// Run starts the app and serves until ctx ends.
func (a *App) Run(ctx context.Context) error {
	if err := a.Start(ctx); err != nil {
		return err
	}
	defer a.Stop()
	var err error
	if a.cfg.Listener != nil {
		err = sol.ServeListener(ctx, a.cfg.Listener, a.api, a.handler)
	} else {
		err = sol.Serve(ctx, a.api, a.handler)
	}
	if ctx.Err() != nil {
		return nil
	}
	return err
}

// Start loads (or makes) this device's key, reads every feed, publishes the key, shares the
// keys feed with every contact and follows the events stream.
func (a *App) Start(ctx context.Context) error {
	if a.started {
		return errors.New("raychat: already started")
	}
	who, err := a.api.WhoAmI(ctx)
	if err != nil {
		return err
	}
	a.me, a.dev = who.Person.ID, who.Device.ID
	if a.key, err = a.loadKey(); err != nil {
		return err
	}
	ctx, a.cancel = context.WithCancel(ctx)
	a.ctx = ctx
	// Subscribe before the first read so nothing slips between them.
	ev, err := a.api.Events(ctx, sol.EventOptions{People: true})
	if err != nil {
		a.cancel()
		return err
	}
	a.loadNames(ctx)
	if err := a.sync(ctx); err != nil {
		a.cancel()
		return err
	}
	if err := a.publishKey(ctx); err != nil {
		a.cancel()
		return err
	}
	a.shareKeys(ctx)
	a.catchUpAlerts()
	a.mu.Lock()
	a.live = true
	a.mu.Unlock()
	a.started = true
	a.wg.Add(1)
	go a.follow(ctx, ev)
	return nil
}

// Stop ends the event loop.
func (a *App) Stop() {
	if !a.started {
		return
	}
	a.cancel()
	a.wg.Wait()
	a.started = false
}

// keyFile is the on-disk form of the device key. The device id is kept so a data directory
// copied to another device is not used there under the wrong id.
type keyFile struct {
	Device string `json:"device"`
	Suite  string `json:"suite"`
	Key    []byte `json:"key"`
}

func (a *App) loadKey() (*e2e.PrivateKey, error) {
	if a.cfg.DataDir == "" {
		a.logf("raychat: no data directory: this device's key lives in memory only")
		return e2e.Generate()
	}
	path := filepath.Join(a.cfg.DataDir, "device-key.json")
	if b, err := os.ReadFile(path); err == nil {
		var kf keyFile
		if json.Unmarshal(b, &kf) == nil && kf.Device == a.dev && kf.Suite == e2e.Suite {
			if k, err := e2e.ParsePrivateKey(kf.Key); err == nil {
				return k, nil
			}
		}
		a.logf("raychat: the stored device key is unusable here; making a new one")
	}
	k, err := e2e.Generate()
	if err != nil {
		return nil, err
	}
	raw, err := k.Bytes()
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(a.cfg.DataDir, 0o700); err != nil {
		return nil, err
	}
	b, _ := json.Marshal(keyFile{Device: a.dev, Suite: e2e.Suite, Key: raw})
	clear(raw)
	if err := writeAtomic(path, b); err != nil {
		return nil, err
	}
	return k, nil
}

// writeAtomic writes b to path through a 0600 temporary file and a rename.
func writeAtomic(path string, b []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tmp-")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// keyEntry is a body of the keys feed.
type keyEntry struct {
	T     string `json:"t"` // "key"
	Suite string `json:"suite"`
	Pub   []byte `json:"pub"`
}

// publishKey appends this device's public key to my keys feed unless it is already the latest
// one published for this device.
func (a *App) publishKey(ctx context.Context) error {
	pub := a.key.Public()
	a.mu.Lock()
	cur, ok := a.keys[a.me][a.dev]
	a.mu.Unlock()
	if ok && cur.kid == e2e.KeyID(pub) {
		return nil
	}
	if _, err := a.api.Append(ctx, keysFeed, keyEntry{T: "key", Suite: e2e.Suite, Pub: pub}); err != nil {
		return err
	}
	return a.pull(ctx, sol.Address(a.me, AppID, keysFeed))
}

// shareKeys shares my keys feed (public keys only) with every contact who does not have it yet,
// so anyone I am paired with can write to me.
func (a *App) shareKeys(ctx context.Context) {
	people, err := a.api.People(ctx)
	if err != nil {
		a.logf("raychat: people: %v", err)
		return
	}
	have := map[string]bool{}
	shares, err := a.api.Shares(ctx, keysFeed)
	if err != nil {
		a.logf("raychat: shares: %v", err)
		return
	}
	for _, s := range shares {
		have[s.Person] = true
	}
	var missing []string
	for _, p := range people {
		if !have[p.ID] {
			missing = append(missing, p.ID)
		}
	}
	if len(missing) == 0 {
		return
	}
	if err := a.api.Share(ctx, sol.ShareRequest{Feed: keysFeed, People: missing, Mode: sol.ModeRead}); err != nil {
		a.logf("raychat: share keys: %v", err)
	}
}

func (a *App) loadNames(ctx context.Context) {
	people, err := a.api.People(ctx)
	if err != nil {
		a.logf("raychat: people: %v", err)
		return
	}
	a.mu.Lock()
	for _, p := range people {
		a.names[p.ID] = p.DisplayName()
	}
	a.mu.Unlock()
}

// follow folds feed events as they arrive. When the stream ends for good (the client library
// retries transient drops itself with Last-Event-ID, but gives up on a refusal, e.g. after Sol
// restarted and its event ids reset), it subscribes again and re-reads every feed: events
// missed while the stream was down are found by cursor, so each message is folded once.
func (a *App) follow(ctx context.Context, ev <-chan sol.Event) {
	defer a.wg.Done()
	for {
		a.drain(ctx, ev)
		for {
			if ctx.Err() != nil {
				return
			}
			var err error
			// Subscribe before the sync so nothing slips between them.
			if ev, err = a.api.Events(ctx, sol.EventOptions{People: true}); err == nil {
				// A person event may have been missed along with entries.
				// Refresh names before notifying and share with newly paired peers.
				a.loadNames(ctx)
				a.shareKeys(ctx)
				if err = a.sync(ctx); err == nil {
					break
				}
			}
			a.logf("raychat: resubscribe: %v", err)
			select {
			case <-time.After(a.resubscribeWait):
			case <-ctx.Done():
				return
			}
		}
	}
}

// drain folds events until the stream closes.
func (a *App) drain(ctx context.Context, ev <-chan sol.Event) {
	for e := range ev {
		switch {
		case e.Type == sol.EventEntry && e.Entry != nil:
			_ = a.pull(ctx, e.Entry.Feed)
		case e.Type == sol.EventFeed && e.Feed != nil && e.Feed.Readable:
			_ = a.pull(ctx, e.Feed.Feed)
		case e.Type == sol.EventPerson && e.Person != nil:
			a.mu.Lock()
			a.names[e.Person.ID] = e.Person.DisplayName()
			a.mu.Unlock()
			a.shareKeys(ctx)
		case e.Type == sol.EventError:
			a.logf("raychat: events stream ended: %s", e.Err)
		}
	}
}

// sync reads every readable feed that has entries not folded yet.
func (a *App) sync(ctx context.Context) error {
	infos, err := a.api.Feeds(ctx, "")
	if err != nil {
		return err
	}
	var first error
	for _, fi := range infos {
		a.mu.Lock()
		known := a.cursors[fi.Feed] >= fi.Pos
		a.mu.Unlock()
		if known {
			continue
		}
		if err := a.pull(ctx, fi.Feed); err != nil && first == nil {
			first = err
		}
	}
	return first
}

// classify says what a feed address is to me: a keys feed, or one side of my conversation with
// peer. ok is false for anything else.
func (a *App) classify(addr string) (owner, peer string, keys, ok bool) {
	owner, app, feed, err := sol.ParseAddress(addr)
	if err != nil || app != AppID {
		return "", "", false, false
	}
	if feed == keysFeed {
		return owner, "", true, true
	}
	other, isDM := strings.CutPrefix(feed, "dm.")
	switch {
	case !isDM || other == "":
		return "", "", false, false
	case owner == a.me && other != a.me:
		return owner, other, false, true
	case other == a.me && owner != a.me:
		return owner, owner, false, true
	}
	return "", "", false, false
}

// notice is what to tell the person once the state lock is released: a Sol inbox notice
// (neither alert nor read set), an Alert for Config.Notify, or that a conversation was read.
type notice struct {
	peer  string
	alert *Alert
	read  bool
	call  *Alert // a call ringing or missed, for the Sol inbox (no Notify)
}

// pull reads and folds the new entries of one feed.
func (a *App) pull(ctx context.Context, addr string) error {
	owner, peer, keys, ok := a.classify(addr)
	if !ok {
		return nil
	}
	a.pullMu.Lock()
	defer a.pullMu.Unlock()
	for {
		var notices []notice
		a.mu.Lock()
		from := a.cursors[addr] + 1
		a.mu.Unlock()
		es, err := a.api.Read(ctx, addr, from, 500)
		if err != nil {
			return err
		}
		a.mu.Lock()
		for _, e := range es {
			if e.Pos < from {
				continue
			}
			if keys {
				a.foldKey(owner, e)
			} else if n := a.foldDM(addr, owner, peer, e); n != nil {
				notices = append(notices, *n)
			}
			a.cursors[addr] = e.Pos
		}
		live := a.live
		a.mu.Unlock()
		a.tell(ctx, notices)
		if live && !keys && owner == peer && len(es) > 0 {
			a.saveAlerted()
		}
		if len(es) < 500 {
			break
		}
	}
	return nil
}

// tell delivers notices. a.mu not held.
func (a *App) tell(ctx context.Context, notices []notice) {
	for _, n := range notices {
		switch {
		case n.read:
			if a.cfg.Read != nil {
				a.cfg.Read(n.peer)
			}
		case n.alert != nil:
			a.cfg.Notify(*n.alert)
		case n.call != nil:
			// The Sol inbox is outside the encrypted conversation.
			title := "Raychat activity from " + n.call.Name
			if _, err := a.api.PostInbox(ctx, sol.InboxPost{Kind: "notice", Title: title, Body: "Open Raychat for details.", To: "self"}); err != nil {
				a.logf("raychat: inbox: %v", err)
			}
		default:
			a.notify(ctx, n.peer)
		}
	}
}

// alertedFile keeps this reader’s incoming feed positions, not peer wall-clock times.
func (a *App) alertedFile() string {
	if a.cfg.DataDir == "" {
		return ""
	}
	if a.cfg.Notify == nil {
		return filepath.Join(a.cfg.DataDir, "inbox-positions.json")
	}
	return filepath.Join(a.cfg.DataDir, "alerted.json")
}

func (a *App) saveAlerted() {
	path := a.alertedFile()
	if path == "" {
		return
	}
	a.mu.Lock()
	positions := make(map[string]uint64)
	for addr, pos := range a.cursors {
		if owner, peer, keys, ok := a.classify(addr); ok && !keys && owner == peer {
			positions[addr] = pos
		}
	}
	b, _ := json.Marshal(struct {
		Device    string            `json:"device"`
		Positions map[string]uint64 `json:"positions"`
	}{a.dev, positions})
	a.mu.Unlock()
	if err := writeAtomic(path, b); err != nil {
		a.logf("raychat: save alerted: %v", err)
	}
}

// catchUpAlerts reports unread messages that arrived since the last checkpoint
// before this start. On the very first start there is nothing to catch up: history is not news.
func (a *App) catchUpAlerts() {
	if a.cfg.DataDir == "" {
		return
	}
	var saved struct {
		Upto      time.Time // old releases used sender timestamps; migrate on the first restart
		Device    string
		Positions map[string]uint64
	}
	first := true
	if path := a.alertedFile(); path != "" {
		if b, err := os.ReadFile(path); err == nil && json.Unmarshal(b, &saved) == nil && (saved.Positions == nil || saved.Device == a.dev) {
			first = false
		}
	}
	var alerts []Alert
	var ns []notice
	a.mu.Lock()
	if !first {
		resetRegressedAlertPositions(saved.Positions, a.cursors)
		for peer, c := range a.convos {
			// Desktop posts once per unread conversation. An older unread
			// message means the previous run already covered this conversation.
			var covered, fresh bool
			for _, m := range c.msgs {
				if m.from != peer || c.deleted[m.from+"/"+m.id] || !a.unreadMsgLocked(c, m) {
					continue
				}
				if !afterAlertCheckpoint(m, saved.Positions, saved.Upto) {
					covered = true
				} else if a.cfg.Notify != nil {
					alerts = append(alerts, Alert{Peer: peer, Name: a.nameLocked(peer), ID: m.id, Text: alertText(m), Time: m.time})
				} else {
					fresh = true
				}
			}
			if a.cfg.Notify == nil {
				a.notified[peer] = covered || fresh
				if fresh && !covered {
					ns = append(ns, notice{peer: peer})
				}
			}
		}
	}
	a.mu.Unlock()
	sort.Slice(alerts, func(i, j int) bool { return alerts[i].Time.Before(alerts[j].Time) })
	for i := range alerts {
		ns = append(ns, notice{peer: alerts[i].Peer, alert: &alerts[i]})
	}
	a.tell(context.Background(), ns)
	a.saveAlerted()
}

// resetRegressedAlertPositions discards an alert horizon that is ahead of the
// visible feed after an independent Sol backup restore. Replay unread entries
// in that feed instead of silently suppressing a new message at a reused position.
func resetRegressedAlertPositions(saved, current map[string]uint64) {
	for feed, pos := range saved {
		if pos > current[feed] {
			delete(saved, feed)
		}
	}
}

func afterAlertCheckpoint(m *message, positions map[string]uint64, legacy time.Time) bool {
	if positions == nil {
		return m.time.After(legacy)
	}
	return m.pos > positions[m.feed]
}

// foldKey records a device's published key, the newest one per device winning. a.mu held.
func (a *App) foldKey(owner string, e sol.Entry) {
	var k keyEntry
	if len(e.Body) > 4<<10 || json.Unmarshal(e.Body, &k) != nil || k.T != "key" || k.Suite != e2e.Suite || !e2e.ValidPublicKey(k.Pub) {
		return
	}
	m := a.keys[owner]
	if m == nil {
		m = map[string]devKey{}
		a.keys[owner] = m
	}
	if cur, ok := m[e.Device]; ok && !e.Time.After(cur.time) {
		return
	}
	m[e.Device] = devKey{pub: k.Pub, kid: e2e.KeyID(k.Pub), time: e.Time}
}

// notify posts an inbox notice that peer wrote, without the text: the notice is outside the
// encryption. One notice until the conversation is read again.
func (a *App) notify(ctx context.Context, peer string) {
	a.mu.Lock()
	name := a.nameLocked(peer)
	a.mu.Unlock()
	if _, err := a.api.PostInbox(ctx, sol.InboxPost{Kind: "notice", Title: "New message from " + name,
		Body: "Open Raychat to read it.", To: "self"}); err != nil {
		a.logf("raychat: inbox: %v", err)
	}
}

func (a *App) nameLocked(person string) string {
	if person == a.me {
		return "You"
	}
	if n := a.names[person]; n != "" {
		return n
	}
	if len(person) > 8 {
		return person[:8]
	}
	return person
}

var idRe = regexp.MustCompile(`^[a-z2-7]{26}$`)

var b32 = base32.StdEncoding.WithPadding(base32.NoPadding)

// newID is a random envelope id: 16 bytes in lowercase base32.
func newID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return strings.ToLower(b32.EncodeToString(b))
}

package raychat

import (
	"context"
	"encoding/json"
	"fmt"
	"mime"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/apv022/raychat/e2e"
	"github.com/apv022/sol/sdk/go/sol"
)

func (a *App) registerActions(act *sol.Actions) {
	h := func(name string, f sol.ActionFunc) {
		act.Handle(name, func(ctx context.Context, c sol.Call) (any, error) {
			if !c.Caller.Self {
				return nil, sol.Errorf("forbidden", "only your own devices and agents can use Raychat's actions")
			}
			if !a.started {
				return nil, sol.Errorf("unavailable", "Raychat is starting")
			}
			// Answer from everything that has arrived, even if the event for it is still on its way.
			if err := a.sync(ctx); err != nil {
				a.logf("raychat: sync: %v", err)
			}
			return f(ctx, c)
		})
	}
	h("raychat.conversations", a.actConversations)
	h("raychat.history", a.actHistory)
	h("raychat.send", a.actSend)
	h("raychat.edit", a.actEdit)
	h("raychat.delete", a.actDelete)
	h("raychat.mark_read", a.actMarkRead)
	h("raychat.keys", a.actKeys)
	h("raychat.export", a.actExport)
	h("raychat.save_file", a.actSaveFile)
	h("raychat.call", a.actCall)
	h("raychat.calls", a.actCalls)
	h("raychat.answer", a.actAnswer)
	h("raychat.call_update", a.actUpdate)
	h("raychat.end_call", a.actEndCall)
}

// directory is a snapshot of who exists right now, from Sol: my contacts and every listed
// device of them and of me.
type directory struct {
	contacts map[string]sol.Contact
	devices  map[string]map[string]sol.Device // person -> device id -> device
	meAvatar string                           // my current Sol avatar hash
	me       string                           // my current Sol name
}

func (a *App) directory(ctx context.Context) (directory, error) {
	people, err := a.api.People(ctx)
	if err != nil {
		return directory{}, err
	}
	mine, err := a.api.Devices(ctx)
	if err != nil {
		return directory{}, err
	}
	who, err := a.api.WhoAmI(ctx)
	if err != nil {
		return directory{}, err
	}
	d := directory{contacts: map[string]sol.Contact{}, devices: map[string]map[string]sol.Device{}, me: who.Person.DisplayName(), meAvatar: who.Person.Avatar}
	add := func(person string, ds []sol.Device) {
		m := map[string]sol.Device{}
		for _, dv := range ds {
			m[dv.ID] = dv
		}
		d.devices[person] = m
	}
	add(a.me, mine)
	if _, ok := d.devices[a.me][a.dev]; !ok {
		d.devices[a.me][a.dev] = sol.Device{ID: a.dev}
	}
	for _, p := range people {
		d.contacts[p.ID] = p
		add(p.ID, p.Devices)
	}
	a.mu.Lock()
	for _, p := range people {
		a.names[p.ID] = p.DisplayName()
	}
	a.mu.Unlock()
	return d, nil
}

func (d directory) deviceSet(person string) map[string]bool {
	out := map[string]bool{}
	for id := range d.devices[person] {
		out[id] = true
	}
	return out
}

// resolve finds a person by id, petname or name (case-insensitive) among my contacts and the
// people I have conversations with.
func (a *App) resolve(d directory, who string) (string, error) {
	who = strings.TrimSpace(who)
	if who == "" {
		return "", sol.Errorf("bad_request", "say who: a person id or name")
	}
	if who == a.me {
		return "", sol.Errorf("bad_request", "that is you: Raychat is for talking with your contacts")
	}
	if _, ok := d.contacts[who]; ok {
		return who, nil
	}
	a.mu.Lock()
	_, known := a.convos[who]
	a.mu.Unlock()
	if known {
		return who, nil
	}
	var hits []string
	for id, c := range d.contacts {
		if strings.EqualFold(c.DisplayName(), who) || strings.EqualFold(c.Name, who) || strings.EqualFold(c.Petname, who) {
			hits = append(hits, id)
		}
	}
	switch len(hits) {
	case 1:
		return hits[0], nil
	case 0:
		return "", sol.Errorf("not_found", "no contact named "+who)
	}
	return "", sol.Errorf("conflict", "more than one contact is named "+who+": use their id")
}

// recipients are the devices a message to peer is sealed to: every device of both of us that
// Sol lists and that published a key.
func (a *App) recipients(d directory, peer string) (to []e2e.Recipient, peerDevices int) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, person := range []string{a.me, peer} {
		listed := d.devices[person]
		ids := make([]string, 0, len(a.keys[person]))
		for dev := range a.keys[person] {
			if _, ok := listed[dev]; ok {
				ids = append(ids, dev)
			}
		}
		sort.Strings(ids)
		for _, dev := range ids {
			to = append(to, e2e.Recipient{Device: dev, Public: a.keys[person][dev].pub})
			if person == peer {
				peerDevices++
			}
		}
	}
	return to, peerDevices
}

// entryBody is a dm feed entry: the envelope, plus the blobs it carries a file in and the blobs
// it releases, in the clear because Sol reads them (design/DESIGN.md "Attachments").
type entryBody struct {
	e2e.Envelope
	Blobs   []string `json:"blobs,omitempty"`
	Release []string `json:"release,omitempty"`
}

// sealOpts are the extras of one seal.
type sealOpts struct {
	id      string   // the envelope id; "" makes a new one
	blobs   []string // blobs the op refers to
	release []string // blobs no longer referred to
}

// seal encrypts o to everyone in the conversation with peer and appends it to my side.
func (a *App) seal(ctx context.Context, d directory, peer string, o op, opts ...sealOpts) (sol.Entry, string, error) {
	var so sealOpts
	if len(opts) > 0 {
		so = opts[0]
	}
	to, n := a.recipients(d, peer)
	if n == 0 {
		return sol.Entry{}, "", sol.Errorf("unavailable", a.name(peer)+" has not opened Raychat yet, so there is no key to encrypt to")
	}
	feed := "dm." + peer
	addr := sol.Address(a.me, AppID, feed)
	pt, _ := json.Marshal(o)
	id := so.id
	if id == "" {
		id = newID()
	}
	env, err := e2e.Seal(addr, id, pt, to)
	clear(pt)
	if err != nil {
		return sol.Entry{}, "", err
	}
	a.mu.Lock()
	shared := a.shared[peer]
	a.mu.Unlock()
	if !shared {
		if err := a.api.Share(ctx, sol.ShareRequest{Feed: feed, People: []string{peer}, Mode: sol.ModeRead}); err != nil {
			return sol.Entry{}, "", err
		}
		a.mu.Lock()
		a.shared[peer] = true
		a.mu.Unlock()
	}
	e, err := a.api.Append(ctx, feed, entryBody{Envelope: env, Blobs: so.blobs, Release: so.release})
	if err != nil {
		return sol.Entry{}, "", err
	}
	if err := a.pull(ctx, addr); err != nil {
		a.logf("raychat: read back: %v", err)
	}
	return e, id, nil
}

func (a *App) name(person string) string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.nameLocked(person)
}

// Conversation is one row of raychat.conversations.
type Conversation struct {
	Person  string    `json:"person"`
	Name    string    `json:"name"`
	Avatar  string    `json:"avatar,omitempty"`
	Contact bool      `json:"contact"`
	Ready   bool      `json:"ready"`
	Online  bool      `json:"online"`
	Unread  int       `json:"unread"`
	Last    string    `json:"last"`
	LastMe  bool      `json:"last_me,omitempty"`
	Time    time.Time `json:"time,omitzero"`
	// HasHistory is true when the conversation holds anything at all: messages (deleted ones
	// included) or envelopes this device cannot open. A row with a blank preview and no time
	// can still be a real conversation (all of it sealed before this device existed), and the
	// UI must not mistake it for a contact never written to.
	HasHistory bool `json:"has_history,omitempty"`
}

func preview(m Message) string {
	if m.Deleted {
		return "Message deleted"
	}
	t := strings.Join(strings.Fields(m.Text), " ")
	if m.Call != nil {
		t = callLabel(m.Call, m.Me)
	}
	if m.File != nil {
		label := fileLabel(&fileRef{Name: m.File.Name, Mime: m.File.Mime, Dur: m.File.DurationMS, Kind: map[bool]string{true: "voice"}[m.File.Kind == "voice"]})
		if t == "" {
			t = label
		} else {
			t = label + ": " + t
		}
	}
	if r := []rune(t); len(r) > 80 {
		t = string(r[:79]) + "…"
	}
	return t
}

func (a *App) actConversations(ctx context.Context, _ sol.Call) (any, error) {
	d, err := a.directory(ctx)
	if err != nil {
		return nil, err
	}
	me := map[string]string{"person": a.me, "name": d.me}
	if u := a.avatarURL(a.me, d.meAvatar); u != "" {
		me["avatar"] = u
	}
	return map[string]any{"conversations": a.conversations(d), "me": me}, nil
}

// conversations is one row per contact in d and per past conversation, newest first. Ready is
// judged against d's device list, so a contact whose last keyed device Sol no longer lists is
// not ready even though their old keys are still known.
func (a *App) conversations(d directory) []Conversation {
	a.mu.Lock()
	defer a.mu.Unlock()
	people := map[string]bool{}
	for id := range d.contacts {
		people[id] = true
	}
	for id, c := range a.convos {
		if len(c.msgs) > 0 || c.unreadable > 0 {
			people[id] = true
		}
	}
	out := []Conversation{}
	for id := range people {
		ct, isContact := d.contacts[id]
		row := Conversation{Person: id, Name: a.nameLocked(id), Contact: isContact, Online: ct.Online,
			Ready: isContact && a.readyLocked(id, d.deviceSet(id))}
		row.Avatar = a.avatarURL(id, ct.Avatar)
		if c := a.convos[id]; c != nil {
			if ms := a.messagesLocked(c); len(ms) > 0 {
				last := ms[len(ms)-1]
				row.Last, row.LastMe, row.Time = preview(last), last.Me, last.Time
			}
			row.Unread = a.unreadLocked(c)
			row.HasHistory = len(c.msgs) > 0 || c.unreadable > 0
		}
		out = append(out, row)
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].Time.Equal(out[j].Time) {
			return out[i].Time.After(out[j].Time)
		}
		if out[i].Name != out[j].Name {
			return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
		}
		return out[i].Person < out[j].Person
	})
	return out
}

// History is the output of raychat.history.
type History struct {
	Person     string    `json:"person"`
	Name       string    `json:"name"`
	Ready      bool      `json:"ready"`
	Contact    bool      `json:"contact"`
	Messages   []Message `json:"messages"`
	More       bool      `json:"more"`
	Unread     int       `json:"unread"`
	ReadByThem string    `json:"read_by_them,omitempty"`
	// Unreadable counts envelopes this device cannot open: sent before it (or its current key)
	// existed. Their content is not lost; it is on the devices it was sealed to.
	Unreadable int `json:"unreadable"`
}

func (a *App) history(d directory, peer string, limit int) History {
	a.mu.Lock()
	defer a.mu.Unlock()
	_, isContact := d.contacts[peer]
	h := History{Person: peer, Name: a.nameLocked(peer), Contact: isContact, Messages: []Message{},
		Ready: isContact && a.readyLocked(peer, d.deviceSet(peer))}
	if c := a.convos[peer]; c != nil {
		ms := a.messagesLocked(c)
		h.ReadByThem = a.readByThemLocked(c, ms)
		if limit > 0 && len(ms) > limit {
			ms, h.More = ms[len(ms)-limit:], true
		}
		h.Messages, h.Unread, h.Unreadable = ms, a.unreadLocked(c), c.unreadable
	}
	return h
}

func (a *App) actHistory(ctx context.Context, c sol.Call) (any, error) {
	var in struct {
		With  string `json:"with"`
		Limit int    `json:"limit"`
	}
	if err := c.Decode(&in); err != nil {
		return nil, sol.Errorf("bad_request", "bad arguments")
	}
	if in.Limit <= 0 {
		in.Limit = 200
	}
	d, err := a.directory(ctx)
	if err != nil {
		return nil, err
	}
	peer, err := a.resolve(d, in.With)
	if err != nil {
		return nil, err
	}
	return a.history(d, peer, min(in.Limit, 5000)), nil
}

// lookup returns one message of the conversation.
func (a *App) lookup(peer, id string) (Message, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	c := a.convos[peer]
	if c == nil {
		return Message{}, false
	}
	for _, m := range a.messagesLocked(c) {
		if m.ID == id {
			return m, true
		}
	}
	return Message{}, false
}

func (a *App) actSend(ctx context.Context, c sol.Call) (any, error) {
	var in struct {
		To, Text, Reply string
		// ID makes a retried send idempotent: if I already sent a message with this id to this
		// person, that message is returned and nothing is sent again.
		ID string
		// Upload is a file the UI put with PUT /upload; Path is a local file (agents and the CLI).
		Upload, Path string
		Name         string // with path: the name to show (default: the file's own)
		Kind         string // with path: "voice" for a voice message
		DurationMS   int64  `json:"duration_ms"`
	}
	if err := c.Decode(&in); err != nil {
		return nil, sol.Errorf("bad_request", "bad arguments")
	}
	hasFile := in.Upload != "" || in.Path != ""
	if (!hasFile || in.Text != "") && !validText(in.Text) {
		return nil, sol.Errorf("bad_request", fmt.Sprintf("a message is 1 to %d bytes of text, or a file", MaxText))
	}
	if in.ID != "" && !idRe.MatchString(in.ID) {
		return nil, sol.Errorf("bad_request", "id is 26 characters of a-z and 2-7")
	}
	if in.Upload != "" && in.Path != "" {
		return nil, sol.Errorf("bad_request", "give upload or path, not both")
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
	if in.ID != "" {
		if m, ok := a.lookup(peer, in.ID); ok && m.Me {
			return map[string]any{"message": m}, nil
		}
	}
	if in.Reply != "" {
		if _, ok := a.lookup(peer, in.Reply); !ok {
			return nil, sol.Errorf("not_found", "no message "+in.Reply+" in this conversation")
		}
	}
	var file *fileRef
	if in.Upload != "" {
		f, ok := a.uploads.get(in.Upload)
		if !ok {
			return nil, sol.Errorf("not_found", "that upload is gone: attach the file again")
		}
		file = &f
	}
	if c.DryRun {
		to, n := a.recipients(d, peer)
		if n == 0 {
			return nil, sol.Errorf("unavailable", a.name(peer)+" has not opened Raychat yet, so there is no key to encrypt to")
		}
		what := "an encrypted message"
		if hasFile {
			what = "an encrypted file"
		}
		return map[string]any{"dry_run": true, "would": "send " + what + " to " + a.name(peer), "devices": len(to)}, nil
	}
	if in.Path != "" {
		if file, err = a.fileFromPath(ctx, in.Path, in.Name, in.Kind, in.DurationMS); err != nil {
			return nil, err
		}
	}
	opts := sealOpts{id: in.ID}
	if file != nil {
		// Keep my copy for as long as the message exists, whatever Sol's collector decides.
		if err := a.api.Pin(ctx, []string{file.Blob}); err != nil {
			return nil, err
		}
		opts.blobs = []string{file.Blob}
	}
	_, id, err := a.seal(ctx, d, peer, op{T: "msg", Text: in.Text, Reply: in.Reply, File: file}, opts)
	if err != nil {
		return nil, err
	}
	m, _ := a.lookup(peer, id)
	return map[string]any{"message": m}, nil
}

// fileFromPath encrypts a local file into a blob.
func (a *App) fileFromPath(ctx context.Context, path, name, kind string, dur int64) (*fileRef, error) {
	if !filepath.IsAbs(path) {
		return nil, sol.Errorf("bad_request", "path must be absolute")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, sol.Errorf("not_found", "cannot open that file")
	}
	defer f.Close()
	if st, err := f.Stat(); err != nil || !st.Mode().IsRegular() {
		return nil, sol.Errorf("bad_request", "not a regular file")
	} else if st.Size() > MaxFile {
		return nil, sol.Errorf("too_large", "files are at most 2 GiB")
	}
	ref, err := a.putFile(ctx, f)
	if err != nil {
		return nil, err
	}
	if name = cleanName(name); name == "" {
		name = cleanName(filepath.Base(path))
	}
	if name == "" {
		name = "file"
	}
	ref.Name, ref.Mime = name, baseMime(mime.TypeByExtension(filepath.Ext(name)))
	if kind == "voice" {
		ref.Kind, ref.Dur = "voice", dur
	}
	if !ref.valid() {
		return nil, sol.Errorf("bad_request", "bad file details")
	}
	return &ref, nil
}

func (a *App) actSaveFile(ctx context.Context, c sol.Call) (any, error) {
	var in struct{ With, From, ID, Path string }
	if err := c.Decode(&in); err != nil {
		return nil, sol.Errorf("bad_request", "bad arguments")
	}
	d, err := a.directory(ctx)
	if err != nil {
		return nil, err
	}
	peer, err := a.resolve(d, in.With)
	if err != nil {
		return nil, err
	}
	m, ok := a.lookup(peer, in.ID)
	if !ok || m.File == nil {
		return nil, sol.Errorf("not_found", "no file "+in.ID+" in this conversation")
	}
	if c.DryRun {
		return map[string]any{"dry_run": true, "would": "save " + m.File.Name + " to " + in.Path}, nil
	}
	n, err := a.saveFile(ctx, peer, m.From, m.ID, in.Path)
	if err != nil {
		return nil, err
	}
	return map[string]any{"saved": n, "name": m.File.Name}, nil
}

// ownMessage finds a message I sent that is not deleted.
func (a *App) ownMessage(ctx context.Context, with, id string) (directory, string, Message, error) {
	d, err := a.directory(ctx)
	if err != nil {
		return d, "", Message{}, err
	}
	peer, err := a.resolve(d, with)
	if err != nil {
		return d, "", Message{}, err
	}
	m, ok := a.lookup(peer, id)
	switch {
	case !ok:
		return d, "", Message{}, sol.Errorf("not_found", "no message "+id+" in this conversation")
	case !m.Me:
		return d, "", Message{}, sol.Errorf("forbidden", "you can only change messages you sent")
	case m.Deleted:
		return d, "", Message{}, sol.Errorf("conflict", "that message was deleted")
	}
	return d, peer, m, nil
}

func (a *App) actEdit(ctx context.Context, c sol.Call) (any, error) {
	var in struct{ With, ID, Text string }
	if err := c.Decode(&in); err != nil {
		return nil, sol.Errorf("bad_request", "bad arguments")
	}
	if !validText(in.Text) {
		return nil, sol.Errorf("bad_request", fmt.Sprintf("a message is 1 to %d bytes of text", MaxText))
	}
	d, peer, _, err := a.ownMessage(ctx, in.With, in.ID)
	if err != nil {
		return nil, err
	}
	if c.DryRun {
		return map[string]any{"dry_run": true, "would": "change the text of message " + in.ID}, nil
	}
	if _, _, err := a.seal(ctx, d, peer, op{T: "edit", ID: in.ID, Text: in.Text}); err != nil {
		return nil, err
	}
	m, _ := a.lookup(peer, in.ID)
	return map[string]any{"message": m}, nil
}

func (a *App) actDelete(ctx context.Context, c sol.Call) (any, error) {
	var in struct{ With, ID string }
	if err := c.Decode(&in); err != nil {
		return nil, sol.Errorf("bad_request", "bad arguments")
	}
	d, peer, _, err := a.ownMessage(ctx, in.With, in.ID)
	if err != nil {
		return nil, err
	}
	if c.DryRun {
		return map[string]any{"dry_run": true, "would": "delete message " + in.ID + " for everyone"}, nil
	}
	opts := sealOpts{}
	if f, ok := a.fileOf(peer, a.me, in.ID); ok {
		// The message goes for everyone, so its file does too (copies someone saved are theirs).
		// Unpin first: while an entry still references the blob, Sol keeps it, and the release
		// below lets it go at once.
		opts.release = []string{f.Blob}
		if err := a.api.Unpin(ctx, opts.release); err != nil {
			a.logf("raychat: unpin: %v", err)
		}
	}
	if _, _, err := a.seal(ctx, d, peer, op{T: "del", ID: in.ID}, opts); err != nil {
		return nil, err
	}
	return map[string]any{"deleted": in.ID}, nil
}

func (a *App) actMarkRead(ctx context.Context, c sol.Call) (any, error) {
	var in struct{ With string }
	if err := c.Decode(&in); err != nil {
		return nil, sol.Errorf("bad_request", "bad arguments")
	}
	d, err := a.directory(ctx)
	if err != nil {
		return nil, err
	}
	peer, err := a.resolve(d, in.With)
	if err != nil {
		return nil, err
	}
	a.mu.Lock()
	var newest *Message
	unread := 0
	if cv := a.convos[peer]; cv != nil {
		unread = a.unreadLocked(cv)
		ms := a.messagesLocked(cv)
		for i := len(ms) - 1; i >= 0; i-- {
			if ms[i].From == peer {
				newest = &ms[i]
				break
			}
		}
	}
	a.mu.Unlock()
	if unread == 0 || newest == nil {
		return map[string]any{"changed": false}, nil
	}
	if c.DryRun {
		return map[string]any{"dry_run": true, "would": fmt.Sprintf("mark %d messages read", unread)}, nil
	}
	if _, _, err := a.seal(ctx, d, peer, op{T: "read", Upto: newest.ID, At: newest.Time.UTC().Format(time.RFC3339Nano)}); err != nil {
		return nil, err
	}
	return map[string]any{"changed": true, "read": unread}, nil
}

// DeviceKey is one row of raychat.keys.
type DeviceKey struct {
	Device      string    `json:"device"`
	DeviceName  string    `json:"device_name"`
	KeyID       string    `json:"key_id"`
	Fingerprint string    `json:"fingerprint"`
	Current     bool      `json:"current"`
	Since       time.Time `json:"since"`
}

func (a *App) actKeys(ctx context.Context, c sol.Call) (any, error) {
	var in struct{ With string }
	if err := c.Decode(&in); err != nil {
		return nil, sol.Errorf("bad_request", "bad arguments")
	}
	d, err := a.directory(ctx)
	if err != nil {
		return nil, err
	}
	person := a.me
	if strings.TrimSpace(in.With) != "" {
		if person, err = a.resolve(d, in.With); err != nil {
			return nil, err
		}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	out := []DeviceKey{}
	for dev, k := range a.keys[person] {
		listed, ok := d.devices[person][dev]
		if !ok {
			continue // a removed device: never encrypted to, not shown
		}
		name := listed.Name
		if name == "" {
			// A contact who does not show their devices (Sol beta 9 device privacy) sends no
			// names: label the key by its device id so it can still be compared in person.
			name = "Device " + shortID(dev)
		}
		out = append(out, DeviceKey{Device: dev, DeviceName: name, KeyID: k.kid, Fingerprint: e2e.Fingerprint(k.pub),
			Current: person == a.me && dev == a.dev, Since: k.time})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].DeviceName+out[i].Device < out[j].DeviceName+out[j].Device })
	return map[string]any{"person": person, "name": a.nameLocked(person), "suite": e2e.Suite, "keys": out}, nil
}

func (a *App) actExport(ctx context.Context, c sol.Call) (any, error) {
	var in struct{ With string }
	if err := c.Decode(&in); err != nil {
		return nil, sol.Errorf("bad_request", "bad arguments")
	}
	d, err := a.directory(ctx)
	if err != nil {
		return nil, err
	}
	peer, err := a.resolve(d, in.With)
	if err != nil {
		return nil, err
	}
	h := a.history(d, peer, 0)
	return map[string]any{"markdown": transcript(h), "filename": "raychat-" + slug(h.Name) + ".md"}, nil
}

// transcript renders a conversation as Markdown: a heading per day, one item per message.
func transcript(h History) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# Raychat with %s\n", h.Name)
	day := ""
	for _, m := range h.Messages {
		t := m.Time.Local()
		if d := t.Format("2006-01-02"); d != day {
			day = d
			fmt.Fprintf(&b, "\n## %s\n\n", d)
		}
		text := m.Text
		if m.Call != nil {
			text = "*(" + callLabel(m.Call, m.Me) + ")*"
		}
		if m.File != nil {
			text = strings.TrimSuffix(preview(Message{File: m.File})+": "+text, ": ")
		}
		switch {
		case m.Deleted:
			text = "*(deleted)*"
		case m.Edited:
			text += " *(edited)*"
		}
		fmt.Fprintf(&b, "- **%s** %s: %s\n", t.Format("15:04"), m.FromName, strings.ReplaceAll(text, "\n", "\n  "))
	}
	if h.Unreadable > 0 {
		fmt.Fprintf(&b, "\n_%d messages were sent before this device could read them and are not included._\n", h.Unreadable)
	}
	return b.String()
}

func slug(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
		case b.Len() > 0 && !strings.HasSuffix(b.String(), "-"):
			b.WriteByte('-')
		}
	}
	if out := strings.Trim(b.String(), "-"); out != "" {
		return out
	}
	return "conversation"
}

// shortID is the first 8 characters of a Sol id, as Sol shows device ids.
func shortID(id string) string {
	if len(id) > 8 {
		return id[:8]
	}
	return id
}

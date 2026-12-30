package raychat

import (
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/apv022/raychat/e2e"
	"github.com/apv022/sol/sdk/go/sol"
)

// op is the plaintext inside an envelope (design/DESIGN.md "Ops"). A message's id is the id of
// the envelope that carried its "msg" op; the other ops name a message by that id.
type op struct {
	T     string   `json:"t"`               // msg, edit, del, read
	Text  string   `json:"text,omitempty"`  // msg, edit
	Reply string   `json:"reply,omitempty"` // msg: the message it answers
	ID    string   `json:"id,omitempty"`    // edit, del: the message
	Upto  string   `json:"upto,omitempty"`  // read: the newest message of the other person read
	At    string   `json:"at,omitempty"`    // read: that message's time (RFC 3339), to order by
	File  *fileRef `json:"file,omitempty"`  // msg: an attachment or voice message (text may then be empty)
	Call  *callOp  `json:"call,omitempty"`  // call, call_ans, call_end, call_upd (calls.go)
}

// message is a folded "msg". Edits and deletes are kept apart and applied when viewed, so the
// fold does not depend on the order entries arrive in.
type message struct {
	id, from, reply string
	feed            string
	pos             uint64
	time            time.Time
	text            string
	file            *fileRef
}

type edit struct {
	text string
	time time.Time
}

// marker is a read receipt: everything of the other person up to (at, upto) was read.
type marker struct {
	upto string
	at   time.Time
	time time.Time // when the receipt was written, newest wins
}

// convo is one conversation's folded state. Message keys are "<sender>/<id>", so an op only
// ever reaches messages of the feed it came from.
type convo struct {
	peer       string
	seen       map[string]bool // envelope keys already folded
	msgs       map[string]*message
	edits      map[string]edit
	deleted    map[string]bool
	reads      map[string]marker // reader person -> their receipt
	unreadable int               // envelopes this device cannot open
	calls      map[string]*callRec
}

func (a *App) convoLocked(peer string) *convo {
	c := a.convos[peer]
	if c == nil {
		c = &convo{peer: peer, seen: map[string]bool{}, msgs: map[string]*message{}, edits: map[string]edit{},
			deleted: map[string]bool{}, reads: map[string]marker{}}
		a.convos[peer] = c
	}
	return c
}

func validText(s string) bool {
	return strings.TrimSpace(s) != "" && len(s) <= MaxText && utf8.ValidString(s)
}

// validMsg checks a "msg" op: text, a file, or a file with a caption.
func validMsg(o op) bool {
	if o.File == nil {
		return validText(o.Text)
	}
	return o.File.valid() && (o.Text == "" || validText(o.Text))
}

// fileLabel is how a message's file reads where there is no room to show it.
func fileLabel(f *fileRef) string {
	if f.Kind == "voice" {
		return "Voice message (" + duration(f.Dur) + ")"
	}
	switch t := baseMime(f.Mime); {
	case inlineTypes[t] && strings.HasPrefix(t, "image/"):
		return "Photo: " + f.Name
	case inlineTypes[t] && strings.HasPrefix(t, "video/"):
		return "Video: " + f.Name
	}
	return "File: " + f.Name
}

// duration is m:ss for a length in milliseconds.
func duration(ms int64) string {
	s := ms / 1000 // whole seconds, as the player shows them
	return strconv.FormatInt(s/60, 10) + ":" + fmt.Sprintf("%02d", s%60)
}

func alertText(m *message) string {
	if m.file == nil {
		return m.text
	}
	if m.text != "" {
		return fileLabel(m.file) + ": " + m.text
	}
	return fileLabel(m.file)
}

// foldDM opens one entry of a dm feed owned by owner and folds its op. It returns a notice to
// post when a new message from the peer arrived live. a.mu held.
func (a *App) foldDM(addr, owner, peer string, e sol.Entry) *notice {
	var env e2e.Envelope
	if json.Unmarshal(e.Body, &env) != nil || !idRe.MatchString(env.ID) {
		return nil
	}
	c := a.convoLocked(peer)
	k := owner + "/" + env.ID
	if c.seen[k] {
		return nil // a repeated envelope id: the first one wins
	}
	c.seen[k] = true
	pt, err := e2e.Open(addr, env, a.dev, a.key)
	if err != nil {
		c.unreadable++
		return nil
	}
	var o op
	if json.Unmarshal(pt, &o) != nil {
		return nil
	}
	switch o.T {
	case "msg":
		if !validMsg(o) || (o.Reply != "" && !idRe.MatchString(o.Reply)) {
			return nil
		}
		m := &message{id: env.ID, from: owner, feed: addr, pos: e.Pos, reply: o.Reply, time: e.Time, text: o.Text, file: o.File}
		c.msgs[k] = m
		if owner != peer || !a.live || c.deleted[k] || !a.unreadMsgLocked(c, m) {
			return nil
		}
		if a.cfg.Notify != nil {
			return &notice{peer: peer, alert: &Alert{Peer: peer, Name: a.nameLocked(peer), ID: m.id, Text: alertText(m), Time: m.time}}
		}
		if !a.notified[peer] {
			a.notified[peer] = true
			return &notice{peer: peer}
		}
	case "edit":
		t := owner + "/" + o.ID
		if !idRe.MatchString(o.ID) || !validText(o.Text) {
			return nil
		}
		if cur, ok := c.edits[t]; !ok || e.Time.After(cur.time) {
			c.edits[t] = edit{text: o.Text, time: e.Time}
		}
	case "del":
		if idRe.MatchString(o.ID) {
			c.deleted[owner+"/"+o.ID] = true
		}
	case "call", "call_ans", "call_end", "call_upd":
		if !validCallOp(o.T, o.Call) {
			return nil
		}
		return a.foldCall(c, owner, e.Device, e.Time, o.T, o.Call)
	case "read":
		at, err := time.Parse(time.RFC3339Nano, o.At)
		if err != nil || !idRe.MatchString(o.Upto) {
			return nil
		}
		if cur, ok := c.reads[owner]; !ok || e.Time.After(cur.time) {
			c.reads[owner] = marker{upto: o.Upto, at: at, time: e.Time}
		}
		if owner == a.me {
			a.notified[peer] = false // read here or on another of my devices
			return &notice{peer: peer, read: true}
		}
	}
	return nil
}

// Message is one message as actions return it.
type Message struct {
	ID       string    `json:"id"`
	From     string    `json:"from"`
	FromName string    `json:"from_name"`
	Me       bool      `json:"me"`
	Time     time.Time `json:"time"`
	Text     string    `json:"text"`
	Reply    string    `json:"reply,omitempty"`
	Edited   bool      `json:"edited,omitempty"`
	Deleted  bool      `json:"deleted,omitempty"`
	File     *File     `json:"file,omitempty"`
	Call     *CallInfo `json:"call,omitempty"`
}

// before orders messages by time, then sender, then id: the same order on every device.
func before(at time.Time, from, id string, bt time.Time, bfrom, bid string) bool {
	if !at.Equal(bt) {
		return at.Before(bt)
	}
	if from != bfrom {
		return from < bfrom
	}
	return id < bid
}

// messagesLocked returns the conversation's messages in order, edits and deletes applied.
func (a *App) messagesLocked(c *convo) []Message {
	out := make([]Message, 0, len(c.msgs))
	for k, m := range c.msgs {
		v := Message{ID: m.id, From: m.from, FromName: a.nameLocked(m.from), Me: m.from == a.me, Time: m.time,
			Text: m.text, Reply: m.reply}
		if ed, ok := c.edits[k]; ok {
			v.Text, v.Edited = ed.text, true
		}
		if m.file != nil {
			v.File = viewFile(c.peer, m.from, m.id, m.file)
		}
		if c.deleted[k] {
			v.Text, v.Edited, v.Deleted, v.File = "", false, true, nil
		}
		out = append(out, v)
	}
	out = append(out, a.callMessagesLocked(c, func(id string) bool { return a.liveCall(id) != nil })...)
	sort.Slice(out, func(i, j int) bool {
		return before(out[i].Time, out[i].From, out[i].ID, out[j].Time, out[j].From, out[j].ID)
	})
	return out
}

// unreadLocked counts the peer's messages after my read receipt.
func (a *App) unreadLocked(c *convo) int {
	n := 0
	for k, m := range c.msgs {
		if m.from == c.peer && !c.deleted[k] && a.unreadMsgLocked(c, m) {
			n++
		}
	}
	return n
}

// unreadMsgLocked reports whether m comes after my read receipt in c.
func (a *App) unreadMsgLocked(c *convo, m *message) bool {
	mk, has := c.reads[a.me]
	return !has || before(mk.at, c.peer, mk.upto, m.time, m.from, m.id)
}

// readByThemLocked is the id of my newest message the peer has read ("" if none).
func (a *App) readByThemLocked(c *convo, msgs []Message) string {
	mk, ok := c.reads[c.peer]
	if !ok {
		return ""
	}
	last := ""
	for _, m := range msgs {
		if m.Me && !before(mk.at, a.me, mk.upto, m.Time, m.From, m.ID) {
			last = m.ID
		}
	}
	return last
}

// readyLocked reports whether person has at least one key on a device Sol still lists for
// them (devices nil: any key).
func (a *App) readyLocked(person string, devices map[string]bool) bool {
	for d := range a.keys[person] {
		if devices == nil || devices[d] {
			return true
		}
	}
	return false
}

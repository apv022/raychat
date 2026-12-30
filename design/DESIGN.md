# Raychat design

Status: v0.1 plus attachments, voice messages and one-to-one calls (branch raychat-e2e), built. This is the contract: the feed layout, the envelope and the ops. Code that
disagrees with this file is wrong.

Raychat is one-to-one messaging between Sol contacts. Sol already moves the bytes peer to peer:
it signs feed entries with the sender's device key, pushes them to whoever a feed is shared
with, catches offline devices up, and keeps a copy on anchors. Raychat adds what Sol
deliberately does not do, **end-to-end encryption**: the daemon, its store, anchors and relays
carry only ciphertext.

## Threat model

| Who | Can see | Cannot |
|---|---|---|
| Sol on my own devices | everything: Raychat runs there and decrypts | n/a (it is me) |
| My anchor, a relay, a peer's daemon storing replicas | who talks to whom, when, how big, which devices | text, edits, deletes, reply links, read receipts (op types are inside) |
| A contact | messages in our conversation | other conversations; editing or deleting my messages |
| Someone who steals a device's key file | messages sealed to that device | messages sealed only to other devices |
| Sol, an anchor or relay carrying a file | an encrypted blob: its size (rounded to 64 KiB chunks), when, between whom | the name, type, contents, or which message it belongs to |
| Sol carrying a call | that two paired devices hold a stream, when, how long, packet sizes and timing | the audio and video (SRTP keyed by DTLS between the two pages), the signaling (sealed ops) |

Authenticity comes from Sol: an envelope sits in the sender's own feed, which only the
sender's devices can append to, and every entry is signed by the device that wrote it. Pairing in
Sol (QR, link, nearby) is what binds a person ID to a real person; `raychat.keys` shows key
fingerprints so two people can also compare device keys by eye.

**Not provided in v0.1** (honest list): forward secrecy within a device key's lifetime (one key
per device, no ratchet), key rotation, group conversations, group calls, history for a device
added after a message was sent (it shows "N earlier messages can't be read here"; the other
devices keep them). Import of a transcript is deliberately absent: it would forge the other
person's words into a signed feed. Export is Markdown.

## Feeds

All feeds belong to the `raychat` app, so another app cannot read them.

| Feed | Owner | Shared with | Entries |
|---|---|---|---|
| `keys` | each person | every contact, read (shared at start and whenever contacts change) | one `key` entry per device key |
| `dm.<peer person id>` | each person | that peer, read (shared on the first message) | envelopes |

A conversation between A and B is `A/raychat/dm.B` (A's side) and `B/raychat/dm.A` (B's side).
Each side writes only its own feed, so there are no write conflicts and no CRDT is needed. Every
device of A writes into A's side (Sol keeps one chain per device).

### `key` entry (plaintext; public keys only)

```json
{"t": "key", "suite": "hpke-mlkem768x25519-hkdfsha256-aes256gcm", "pub": "<base64 public key>"}
```

The device that appends it is the device the key belongs to (the entry's `device`, which Sol
signs). The newest entry per device wins. A key is encrypted to only while Sol still lists that
device for its person (`/v1/people`, `/v1/devices`), so a device removed from Sol stops
receiving new messages at once.

## Crypto (package `e2e`)

- **Device key:** HPKE (RFC 9180) with KEM `MLKEM768-X25519` (hybrid post-quantum), KDF
  HKDF-SHA256, AEAD AES-256-GCM, all from Go's standard library (`crypto/hpke`). Made on first
  start, kept in `$SOL_APP_DATA/device-key.json` (0600, atomic write) with the device ID it
  belongs to; never leaves the device.
- **Envelope:** a fresh random 32-byte content key encrypts the op with AES-256-GCM (random
  12-byte nonce; the key is used once). The content key is sealed with HPKE single-shot to every
  recipient device: all of the sender's listed devices with a key, and all of the peer's.

```json
{"v": 1, "id": "<26 base32 chars>", "n": "<nonce b64>", "ct": "<ciphertext b64>",
 "to": [{"d": "<device id>", "kid": "<first 8 bytes of sha256(pub), hex>", "k": "<hpke enc||ct b64>"}]}
```

- Content AAD: `"raychat v1 content\0" + feed address + "\0" + id`.
- Wrap info: `"raychat v1 wrap\0" + feed address + "\0" + id + "\0" + device id`.

So an envelope copied into another feed, given another id, or a wrap relabelled for another
device does not open. An envelope id seen twice in one feed: the first wins.

Visible to Sol: version, id, nonce, the recipient device list and key ids, sizes, timing.

## Ops (the plaintext inside an envelope)

| Op | Fields | Meaning |
|---|---|---|
| `msg` | `text` (1..8000 bytes UTF-8, not blank), `reply` (optional message id) | a message; its id is the envelope's id |
| `edit` | `id`, `text` | new text for my message `id`; newest edit (entry time) wins |
| `del` | `id` | my message `id` is deleted for everyone |
| `read` | `upto` (peer's message id), `at` (its time, RFC 3339) | I have read the peer's messages up to that one |
| `msg` with `file` | `file` {`blob`, `size`, `name`, `mime`, `key`, `kind` ("" or `voice`), `dur`, `wave`} | an attachment or voice message ("Attachments"); `text` is then an optional caption |
| `call` | `call` {`id`, `video`, `sdp`, `dialable`} | I ring the peer: my page's WebRTC offer, candidates removed ("Calls") |
| `call_ans` | `call` {`id`, `sdp`, `dialable`, `to`} | one of my devices answers the offering device `to` |
| `call_upd` | `call` {`id`, `sdp`, `seq`} | renegotiation (ICE restart after a network change), newest `seq` wins |
| `call_end` | `call` {`id`, `reason`, `dur`} | ended, declined, cancelled, missed, busy, failed or unsupported; `dur` ms connected |

An op only names messages of the feed it is in: message keys are `<sender person>/<id>`, so a
peer cannot edit or delete my messages even with a hand-made op. Message time is the Sol entry's
signed `time`, never a claimed one. Messages order by (time, sender, id) on every device.

My `read` ops are in my own feed, so read state syncs across my devices, and the peer sees a
receipt. Unread = peer messages after my newest receipt.

## Attachments

A file is encrypted on the sending device (`e2e/file.go`): a fresh random 32-byte key,
AES-256-GCM in 64 KiB chunks whose nonce is the chunk index with a last-chunk flag, so chunks
cannot be reordered, dropped, repeated or cut. The ciphertext is a Sol blob (`blobs` scope; Sol
moves and stores it like any blob); the key, name, type and size travel only inside the sealed
`msg` op. Up to 2 GiB.

- **Sending:** the page `PUT /upload`s the plaintext to its own backend (same origin, progress
  shown), which encrypts it into a blob and returns an upload id kept an hour; `raychat.send
  {upload, id}` then writes the op. `id` is chosen by the page before the first try, so a retry
  after a failure or restart returns the message already sent instead of a second copy. Messages
  of one conversation go out in the order they were sent, even when a later file uploads first.
- **Receiving:** `GET /file/{peer}/{from}/{id}` fetches the blob from Sol, checks it against
  its hash and opens it chunk by chunk (range requests work, so a voice message or video plays
  and seeks before it is all there). Always `Content-Security-Policy: sandbox`, `no-store`,
  `nosniff`. Inline only for images, audio and video whose first bytes agree with the claimed
  type; everything else (HTML and SVG included) is `attachment` and `application/octet-stream`,
  so nothing received runs. No link previews: nothing is fetched from anyone else.
- **Saving:** `raychat.save_file` (desktop) or Android's Save picker writes a copy that is the
  person's own: deleting the message for everyone leaves it.
- **Voice messages** are files with `kind: voice`, the length and up to 64 bar heights, so the
  chat draws the waveform before downloading anything.

## Calls

One-to-one voice and video. The media stack is the browser's WebRTC (DTLS-SRTP), the same in
the desktop browser and Android's WebView; Raychat writes no media crypto of its own.

- **Signaling** is ops in the encrypted conversation feeds (`call`, `call_ans`, `call_upd`,
  `call_end`), so only the two people see it. Every ICE candidate is removed from the SDP before
  it is sealed: neither side learns the other's addresses.
- **Media path:** the page is given no STUN or TURN server (`iceServers: []`). Each side's
  backend opens a UDP socket on the same machine as its page and hands the page that one
  candidate; the two backends carry the packets (length-framed) over one Sol stream
  (`dial` scope) between the two paired devices. So media goes only where Sol already goes, with
  Sol's own authentication of the device at each end, and there is no public relay and no
  unencrypted fallback. The relay socket takes packets only from this machine and only from the
  address whose ICE checks carry the page's own ICE username fragment (browsers hide their host
  address behind mDNS names, so the relay cannot know it in advance).
- **Who is on the other end:** the ops are in the peer's own Sol feed, signed by their device;
  the SDPs carry each page's DTLS certificate fingerprint, and the page shows a code made from
  both fingerprints ("1234 5678"). Both screens show the same code when nobody is in between.
- **Who dials:** the answering device dials the offering one when the offering one accepts Sol
  streams; otherwise the offering one dials. A dropped stream is dialled again for 90 s (sleep,
  Wi-Fi to mobile), and the page restarts ICE; past 45 s without media the call ends as failed.
- **Ringing:** a call rings for 60 s on every device of the person that can show it; answered
  or declined on one, it stops on all. Unanswered, it is missed; the calls appear in the chat as
  history rows ("Missed voice call", "Video call, 2:14").
- **Camera and microphone** start only when the person starts or answers a call (with the
  browser's or Android's permission) and every track stops on End, decline, or the other side
  hanging up. A denied camera turns a video call into a voice call; a denied mic ends it before
  anything rings.
- **Gap (Sol):** an external app (Raychat for Android) cannot receive Sol streams yet, so two
  phones cannot call each other; the phone says to answer on a computer. Phone to computer works
  both ways. The page must run on the same machine as its backend (true for Sol's own browser
  origin and for the APK's WebView).

## Notifications

On Android, see "Android": every message notifies, with its text, and calls ring. On desktop, when a new message from the peer arrives while Raychat runs and the conversation has unread
messages, Raychat posts one Sol inbox notice, "New message from <name>", with **no text** (the
inbox is outside the encryption). No more notices for that conversation until it is read. Desktop also checks incoming feed
positions on restart to cover unread messages that arrived during downtime or initial sync.
The first run with no saved positions treats existing history as the baseline.

## Actions

All require a Sol-Self caller (my devices and my agents). An agent's `send`, `edit` and `delete`
need my approval. Every write supports `--dry-run`.

| Action | Effect |
|---|---|
| `raychat.conversations` | every contact (and past conversations), last message, unread, ready, online, `has_history` (the row holds a conversation, even one whose preview is blank) |
| `raychat.history {with, limit}` | messages oldest first, `read_by_them`, `unreadable` |
| `raychat.send {to, text, reply}` | send; `unavailable` if the peer has no key yet |
| `raychat.edit {with, id, text}` | edit my message |
| `raychat.delete {with, id}` | delete my message for everyone |
| `raychat.mark_read {with}` | receipt up to the peer's newest message |
| `raychat.keys {with}` | device keys with fingerprints, mine or a contact's |
| `raychat.export {with}` | Markdown transcript |

Actions first read whatever feeds advanced (a local read, not polling), so a reply is never
behind an event still on its way.

## Android

Sol on Android cannot run an app's binary or serve its UI (Android runs programs only from an
app's own native library directory), so Raychat for Android is its own APK (`app.raychat`,
`android/`): an **external Sol app** (API.md "Apps Sol does not run") that ships this same Go
program as `lib/<abi>/libraychat.so`.

- **Connect:** `app.sol.action.CONNECT`, pinned to Sol's package, app id `raychat`, scopes
  `feeds blobs people dial inbox` (a phone connected with fewer is asked once to connect again). The token and API address stay in the APK's private storage (no backup,
  no device transfer). Connecting again replaces the token; a refused token makes the binary
  exit 3, and the APK asks to connect again.
- **Backend:** `RaychatService`, a foreground service (type `specialUse`, minimal-importance
  notification), runs the binary with `SOL_API`, `SOL_APP_TOKEN`, `SOL_APP_DATA` and
  `RAYCHAT_UI_SECRET` in its environment (never argv), restarts it with backoff if it stops, and
  is started again after a reboot or an update. Android restarts the service if it kills the app.
- **UI:** the binary serves `ui/` on a free loopback port (`cmd/raychat` external mode,
  `ExternalHandler`) with the two bridge calls the UI makes (`/_sol/v1/actions/call` for
  `raychat.*` only, run in process as this device; `/_sol/v1/events`). Every request must carry
  the per-run secret as the `raychat_ui` cookie, which the APK puts in its own WebView only, and
  name the listening address as Host; a POST must have the same Origin. Any other app on the
  phone can reach loopback, but not the secret.
- **Notifications:** in external mode the binary reports each new message from a peer on its
  stdout pipe to the APK (`RAYCHAT_NOTIFY`, with the text; never logged, never through Sol), and
  the APK shows it on its "Messages" channel, one notification per conversation with the newest
  messages. They go away when the conversation is read here or on another device
  (`RAYCHAT_READ`). Messages that arrived while the backend was down are alerted when it comes
  back (the newest alerted time is kept in `alerted.json`); history from before the first start
  is not. No push service of any kind: delivery is Sol's own feed sync.
- **Lock screen:** message notifications are private, with a public version that says only
  "New message". Calls ring on a "Calls" channel (ringtone, repeating) with Decline and Answer;
  a full-screen intent opens the call screen over the lock screen, showing who calls, and Raychat
  shows over the lock screen only while the call screen is up. The call notification's own lock
  screen text is "Incoming call". Missed calls leave a private "Missed call" notification.
- **Call audio:** headset, else earpiece (screen off near the ear), or speaker when chosen
  (video calls start on speaker). During a call the foreground service also claims the
  microphone (and camera, when allowed) so the call survives switching apps.
- **Not on Android:** `sol do raychat.*` on the phone answers `not_implemented` (Sol cannot call
  into an external app yet); use the UI there, or `sol do` on a desktop device.

## Later

Groups (a `grp.<id>` feed per member, membership signed by the creator), group calls, phone to
phone calls (needs Sol to deliver streams to external apps), key rotation with a ratchet for forward secrecy, and
re-sealing history to a newly added device of mine from one that can read it.

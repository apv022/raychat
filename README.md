# Raychat

End-to-end encrypted messages with your Sol contacts, peer to peer. No server, no phone number,
no account: if you are paired with someone in Sol, you can write to them.

- **Only you and they can read it.** Each device has a post-quantum hybrid key (ML-KEM-768 +
  X25519, HPKE from Go's standard library). Sol, your anchors and relays carry only ciphertext.
- **Peer to peer, works offline.** Messages travel over Sol's feeds: pushed the moment they are
  written, caught up when a device comes back, held by your anchor while you are away.
- **All your devices.** Every message is sealed to every device of both people.
- **Agent first.** Everything is an action: `sol do raychat.send --to Bob --text "hi"`,
  `sol do raychat.history --with Bob --json`. An agent writing as you needs your approval.
- **Yours to keep.** `raychat.export` gives a Markdown transcript.

How it works, what Sol can and cannot see, and what is not built yet:
[design/DESIGN.md](design/DESIGN.md).

## Install

### First install on Linux

Start Sol first. Run as the user who owns that node on x86_64 or aarch64.
Have `sol`, curl, Python 3.8+ and OpenSSL 3.5+ with ML-DSA-87 on PATH.
Open the app with `sol open raychat` after installation.

```sh
curl -qfsSL --proto '=https' https://raw.githubusercontent.com/apv022/raychat/refs/heads/main/install.sh | sh
```

This trusts the script on the default branch. You can download and inspect
it first. It checks the stable GitHub release against Sol's pinned publisher
key and verifies the complete platform app bundle before calling
`sol app install` on the local Unix socket. Set `SOL_DIR` to select a local
profile. Avoid concurrent installs. Existing registrations are left unchanged.
Use `sol update --app raychat --check` and then `sol update --app raychat`
for later updates. No dependencies are installed.

### Other install options

```sh
make package                  # build/raychat-app
sol app install build/raychat-app
sol open raychat
```

Raychat is only ever a Sol app: Sol starts and supervises its backend when you open it and serves
it at its own app address (`http://raychat.localhost:<port>/`, the same one Sol Apps and
`sol open raychat` use). From an unpacked release the binary does the same two steps for you:

```sh
./raychat web      # registers it with Sol if needed, then runs `sol open raychat`
./raychat install  # only register or update it
```

`raychat web` starts no server of its own, so there is never a second URL or listener, and no
terminal has to stay open (after a reboot Sol starts it on demand when you open it).

Both people need Raychat installed and opened once (that publishes their device key). Until then
the other side shows "Hasn't opened Raychat yet".

## Android

```sh
android/build.sh                       # android/build/raychat.apk (needs Sol's Android toolchain)
adb install -r android/build/raychat.apk
```

Open Raychat, tap **Connect to Sol**, and allow it in Sol. It then runs in the background (a quiet
"Raychat is listening" notification you can hide) and notifies every new message with its text,
also after a reboot. Details: [design/DESIGN.md](design/DESIGN.md) "Android".

## A bot that messages you

Give the bot its own Sol node (a server), pair it with you, install Raychat there, and send from
the bot's code:

```sh
sol do raychat.send --to <your name or id> --text "BUY AAPL 190.20"
```

Run as the node's own user this needs no approval. With an agent key (`--as-agent`), `send` needs
the bot node's approval: set `"approval": "never"` on `raychat.send` in that node's `app.json`
if the agent should send on its own.

## Try it without Sol

```sh
make dev    # Alice http://127.0.0.1:8793/  Bob http://127.0.0.1:8794/
```

## Develop

```sh
make check          # gofmt, vet on Linux/Windows/macOS, tests with -race
make browser-test   # UI helper tests in headless Firefox
```

Standard library Go and Sol's SDK only. Rules: [AGENTS.md](AGENTS.md).

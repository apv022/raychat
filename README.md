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

**Release [0.3.6](https://github.com/apv022/raychat/releases/tag/v0.3.6).** Select a paired contact, send a message and open the same conversation on a narrow screen. The demo uses two in-memory Sol identities. Restarting it clears the chat.

<p align="center">
<a href="docs/tour/raychat-desktop.webp"><img src="docs/tour/raychat-desktop.webp" alt="Alice and Bob plan a climbing session" width="75%"></a>
<a href="docs/tour/raychat-mobile.webp"><img src="docs/tour/raychat-mobile.webp" alt="The conversation at phone width" width="21%"></a>
</p>

## Install

### First signed install on Linux or macOS

Start Sol 0.3.39 or later as the local owner. Independently confirm Raychat's
publisher fingerprint before installing. For releases with the GitHub update
declaration (after 0.3.5), install once with

```sh
sol app bootstrap raychat apv022/raychat bja6x4jgzws63iiuez76niakqnlhqcryyhtb5vbtxkbrw2r3k3tq
sol open raychat
```

Sol verifies the signed record, exact repository, publisher and platform
bundle. To check and apply later updates use `sol update --apps --check` and
`sol update --apps`, or target Raychat with `sol update --app raychat`.
To revoke approval, run `sol app revoke-updates raychat INSTALLED_VERSION`.
A manual directory install or a local development build does not grant update
trust. For a previously verified official unbound install, explicitly approve
the existing version after checking its source and publisher.

```sh
sol app trust-updates raychat INSTALLED_VERSION apv022/raychat bja6x4jgzws63iiuez76niakqnlhqcryyhtb5vbtxkbrw2r3k3tq
```

The Linux compatibility installer `sh install.sh` supports x86_64 and aarch64.
Review the script before using it. It requires curl, Python 3.8+, OpenSSL 3.5+
with ML-DSA-87 and Sol 0.3.39+. It checks the signed stable bundle, then pins
that exact digest for bootstrap. For pre-declaration releases through 0.3.5
it registers the verified directory and approves the original publisher once.
Rerunning leaves existing registrations and revocations alone. Use `SOL_DIR`
to select the local profile. Avoid concurrent installs.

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
./raychat install  # register a local build without granting update trust
```

`raychat web` starts no server of its own, so there is never a second URL or listener, and no
terminal has to stay open (after a reboot Sol starts it on demand when you open it).

Both people need Raychat installed and opened once (that publishes their device key). Until then
the other side shows "Hasn't opened Raychat yet".

## Android

For official releases, use the signed `app.raychat` APK and Sol Mobile
0.3.39+. On **Connect to Sol**, review the publisher above, repository
`apv022/raychat` and signing certificate in Sol. The requested scopes are
feeds, blobs, people, dial and inbox. Android still confirms installation. Existing
connections continue using their grants until an explicit reconnect.
Debug builds omit the official update declaration.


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

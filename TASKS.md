# TASKS.md

## Headless media checks

- [x] Supply synthetic media devices and audio output in the disposable Firefox app suite profile. Keep the full browser suite mandatory for signing.
- [x] Allow the sequential call scenarios to report individual failures before the overall browser process deadline.
- [x] Place the disposable profile in the runner home directory so a confined Firefox can read its media preferences.
- [x] Keep media preferences in prefs.js so the pinned Sol launcher can write its network isolation rules to user.js independently.
- [ ] Verify calls on physical devices over real networks.

## Sol 0.3.39 update binding

- [x] Declare the original publisher and GitHub repository in the desktop bundle and signed APK CONNECT manifest. Preserve the real package, original signing certificate and separate scope lists. Keep debug builds unbound.
- [x] Exercise the SDK bootstrap, restart, update check and revocation against an isolated signed fixture. Verify the public 0.3.5 compatibility install separately. Check wrong Android signer, package, changed source, and retained registration via `sh scripts/test-connect.sh`.
- [ ] After the next signed release, compare the published payloads with the source, verify bootstrap from Latest and update from an existing 0.3.5 installation. On a disposable phone, confirm the normal Android upgrade prompt, existing encrypted history and notification handoff, then check CONNECT approval and denial on Sol Mobile 0.3.39+. The local signing drill uses temporary keys and cannot substitute for these checks.

## First install from a Linux shell

- [x] Verify the official stable Sol app record against the Home publisher pin with OpenSSL ML-DSA-87 and accept only the matching Linux bundle and manifest. Skip an existing installation.
- [x] Run `sh scripts/test-install.sh` with Sol on PATH and network access. Disposable Linux amd64 daemon tested against v0.3.4 with corrupted signature and archive, first install, restart, rerun and retained state and browser helper fixtures.
- [ ] Verify on native Linux arm64 hardware.

## Beta release integration

Sol 0.3.39 supersedes the beta 9 SDK pin. Validate with GOWORK=off against the published Sol source. Physical upgrade, phone handoff and device-only checks remain open. Preserve previous installers and data.

Beta 9 external UI forwards the kit’s theme-only subscription with a snapshot on connect. No new permissions. Verify Android scheme changes alongside the peer handoff.

Open work for this repo. Canonical with AGENTS.md: read both first. Work on the default branch,
keep this list current in the same commit as the work, and delete a task when it is done.
Report on finishing: final SHA, checks run with counts, remaining risks, manual phone steps,
and anything Sol (Codex) must pin or provide.

Profile race regression: use synchronized memsol rename in the sibling Sol workspace.
Exercise rename/avatar with live readers under race. Physical Android handoff remains open.

## Messenger integration from f165144 on e03a281

Keep the signed CONNECT publisher and feed checkpoints. Review the new blobs and dial grants on both platforms. Message playback must stop on a conversation switch before the new history loads. Recheck duplex audio and video, lock-screen controls, reconnect with reduced grants and the signed upgrade on disposable devices before release.

### Original branch handoff

Voice messages, attachments, one-to-one voice and video calls, and polish, on desktop and in
Raychat's own Android app. Design: design/DESIGN.md "Attachments" and "Calls". Existing chats
and identities are kept (new op fields only; old messages still render).

Passed here (Linux cloud machine, no phone):
- `make check`: gofmt, vet for linux/windows/darwin, `go test -race ./...`. Call tests also
  `-race -count=3`.
- `go run ./cmd/browsertest` in headless Chromium against memsol: ui/apptest 18 pass, ui/test
  40 pass (composer, recorder states incl. mic denied, second recording, discard; attachment
  tray, cancel, retry without duplicates, failed states; call ringing, answer, decline, missed,
  mute, camera off, audio-only, end stops every track; Android Back and notification actions).
- Two real Sol daemons from the pinned Sol source, two identities (Alice laptop, Bob desktop),
  paired, clearnet over loopback, Raychat installed with `sol app install`, driven in headless
  Chromium with a fake camera and mic: 9 of 9. Text both ways; a voice memo recorded, not sent
  until Send, played by Bob; a 24 MB file arrives once with the same SHA-256; a saved copy
  survives delete-for-everyone; text and a 3 MB file sent while Bob's Sol was stopped arrive
  after it restarts; a 60 MB upload cut by killing Alice's Raychat, then Try again, gives
  exactly one copy; a voice call over a Sol stream with audio both ways, the same security
  code on both, mics off after End; a video call the other way with video both ways, camera
  off seen by the peer, all tracks off after End; a missed call row; the voice message still
  plays after Bob reloads the chat. Harness (Node, so kept out of this repo):
  realsol/up.sh and realsol-e2e.mjs in the project files.
- Android Java compiled with javac against android-all-14 (Robolectric jar) with a stub R:
  no errors. Manifest parses.

Simulated, not real:
- Media is Chromium's fake camera and mic; the network is loopback, so no Wi-Fi to mobile
  switch, NAT or packet loss. Laptop sleep is covered only by the 90 s redial in unit tests.
- Android flows (picker, share sheet, Save, open with, call ring, Decline, Answer, audio
  routing) are exercised through the page's bridge calls in ui/apptest, not on Android.

Needs a real device (in this order):
1. Build the APK (`make apk`). Not done here: dl.google.com is blocked from the cloud machine,
   so no SDK build-tools or platform.
2. Phone connects again to get the new scopes (blobs, dial) and the reconnect prompt reads well.
3. Desktop calls the phone while it is locked: full-screen ring over the lock screen (Android 14
   may need "Full screen notifications" allowed for Raychat), lock screen shows "Incoming
   call" only, Answer and Decline from the notification, missed-call notice after 60 s.
4. Phone calls desktop (voice, then video): audio both ways, same code on both, earpiece with
   the screen off near the ear, speaker, wired and Bluetooth headset switching, camera switch.
5. The status-bar mic and camera dots go away when the call ends, also when ended from the
   desktop side; the call survives switching apps (foreground service mic/camera types).
6. Voice memo on the phone: permission denied, then allowed; a phone call or another app
   taking the mic mid-recording; send, reopen chat, play.
7. Share a file into Raychat from another app; a large file over mobile data; turn on airplane
   mode mid-upload, then Try again; Save and Open with on a phone that is nearly full.
8. Message notifications through Doze, without message text on the lock screen.
9. A call across two networks (phone on mobile data, desktop on home Wi-Fi) and switching
   Wi-Fi to mobile during a call.

Sol gaps (recorded, Sol not changed):
- An external app (Raychat for Android) cannot receive Sol streams (`dial`), so phone to phone
  calls cannot connect; the phone says to answer on a computer. Needs Sol to deliver incoming
  streams to external apps.
- Call media needs the page on the same machine as its backend (true for Sol's own browser
  origin and the APK). A Raychat page opened from another machine cannot call.

## Beta 9: desktop launch, peer handoff and Sol profile

- [ ] Launch (code done, commit "Launch as a Sol app", device check open). Root cause: there was
  no `raychat web`; the binary only runs under Sol (needs SOL_API) and ignored its arguments,
  so a hand-run binary failed with "SOL_API is not set" and the only URL came from elsewhere.
  Now run by hand, `raychat web|open` (or no argument) registers the package next to the binary
  with Sol if not listed, then runs `sol open raychat`; `raychat install` only registers. No
  listener of its own. Tested with a disposable daemon: install, `sol open --print` URL answers
  200, restart gives one raychat process; launcher unit tests (4). Left: APV checks after a real
  reboot and on the desktop launcher entry (sol-app-raychat.desktop already uses `sol open`).
- [ ] Peer-page handoff (code done, device check open). Contract: Sol's person page links to
  `<raychat app URL>#<person id>`. A fresh load and a hashchange while open both open the existing
  conversation (a person without a key shows the "Waiting for a Raychat key" chat); an id Sol does
  not list shows "This person isn't in Raychat yet" with a Back to chats button, and opens by
  itself if Sol lists them a moment later (still syncing). Raychat shows only its own messages:
  the peer's file shares stay Sol's shared-items view. Tested in a real browser against memsol
  (`ui/apptest`, 6 pass, also fails on the old app.js). Not tested with two real identities. Android: Sol Apps launches the APK's launcher
  activity (unchanged, singleTask `MainActivity`, `onNewIntent` ignores intents without `peer`); a
  notification tap with `peer` now also works while the page is open (hashchange). An Android
  person page has no app URL to link: Sol should start `app.raychat` with string extra `peer=<person id>`.
- [ ] Sol profiles (code done, real device test open). Names and current avatar hashes come
  from the Sol directory. The same-origin proxy serves only the current self/contact avatar
  with the existing people permission, including in the authenticated Android WebView.
  Verify remote profile changes and removal across actual paired devices during the beta.
  HTTP regression covers old, replaced and removed contact avatars; denied responses are not cached.

## Sol device privacy (v0.3 sweep)

Sol beta 9 sends contacts no device names unless they choose to show their devices. Raychat
only needs the device ids (per-device keys), so encryption is unaffected; `raychat.keys --with`
now labels a nameless device "Device <first 8 of its id>" (`TestKeysWithoutDeviceNames`;
commit with this note; `make check` green). Next: nothing here; APV compares a contact's key
fingerprints in person once both sides run Sol beta 9.

## Notifications through sleep and reconnect

Beta 8 Pass 1, state at the commit that added `TestNotifyExactlyOnceAcrossSleepAndReconnect`:

- Bug found and fixed: `App.follow` exited for good when the events stream channel closed (the
  SDK client retries transient drops itself, but ends the stream after a refusal such as
  Sol restarting and resetting event ids). Raychat then stayed deaf: no notification for
  anything sent afterwards until the process restarted. Fix: `follow` resubscribes (1 s
  backoff), then `sync`s every feed by cursor, so missed messages notify once and nothing
  repeats. Reproduced first: the new test fails ("timed out waiting for resubscribed") with
  the old loop, passes with the fix.
- Test (memsol, synthetic texts, Alice phone with Notify vs Bob): 3 live, stream cut and
  resubscribe refused, 5 sent while away plus own messages, wake, 2 more live: exactly the 10
  incoming alerts once each, none for own, none after a restart.
- Commands: `go test -race -count=50 -run NotifyExactly .` and the same with GOMAXPROCS=2 pass;
  `make check` and `make browser-test` (15 pass) green. Desktop/memsol only, no emulator, no
  physical device.
- Untested (device only): Android Doze/app standby killing the backend or foreground
  service, OS notification delivery and channel settings, Backend.java restart on exit code,
  two real Sol nodes over a real network drop.
- Catch-up uses persisted incoming feed positions, not sender clocks. A delayed entry with
  an older timestamp alerts once on a clean restart (synthetic memsol regression).
  Legacy timestamp checkpoints migrate on first startup. Notification delivery and disk writes
  are not atomic: an abrupt kill before the checkpoint can repeat a delivered alert.
- Next: exercise genuine Android Doze and restart on the physical phone; verify backup recovery on a real phone. A saved alert position ahead of the restored feed
  now replays unread entries for that feed instead of suppressing reused positions (unit tested).
  This can repeat an older unread alert; a restore that has already caught up to the old
  position cannot be detected by this check.


## Physical phone notification smoke

APV confirmed Raychat worked with the receiving phone asleep on Dec 13. Record this as one
physical smoke pass, not proof of repeated Doze, all reconnect cases, or overnight catch-up.

## Verify on a phone

The chat directory change has only been tested in a desktop browser: check it on Android
(narrow layout, key arriving late, offline ready contact).

## v0.3.0 candidate on 91cb796

APV confirmed the updated username and real profile icon. Preserve both. The new ensō replaces the launcher and app artwork. Local make check, 6 app and 15 browser helper cases passed. APK certificate and application ID match beta 3. Android 14 emulator upgraded in place and launched. Phone handoff and notifications across sleep and reconnect remain physical checks.

v0.3.0 066b86c published as Latest. All 13 assets downloaded and verified against the signed release.

Downloaded Linux package installed on a disposable Sol db3a095. Restart, app registration and sol open raychat returned the Raychat HTML page. No physical handoff claim.

## Signed Latest

The read-only workflow_dispatch preflight verifies the published channel and
runs source checks. Only a qualifying default-branch push can publish.
Local make check and signed v0.3.0 asset verification passed. The GitHub
preflight passed on the Sol 1513fe7 pin. Only publishing targets the release
environment. Verified its default-branch-only policy and no required
reviewer per APV. Both jobs use the Android SDK's explicit sdkmanager
path. Verified these environment secrets by name only: ANDROID_STORE_B64, ANDROID_STORE_PASS,
ANDROID_STORE_ALIAS and CHANNEL_KEY_B64. Preserve existing identities.
Confirm the Android upgrade on a physical device. No release cut here.
Follow up the intermittent Firefox ui/apptest timeout waiting for renamed. Keep the browser test mandatory before signing.

## Pairing and reconnect regression

- Raychat now refreshes names and shares public keys after a missed person event.
  The web UI refreshes on stream open and waits for the directory before rendering
  the chat header. Firefox covers pairing between initial lookup and subscription.
- Synthetic memsol checks cover pairing while disconnected, encrypted feed catch-up,
  one Notify callback, and removing a device or contact from the sender's directory
  while old keys remain cached. The directory test simulates removal only.
- Tested the Linux package on three real Sol a2e4901d75b1 daemons (temporary
  identities, loopback direct transport, nearby off). Join a sender anchor,
  pair by invite, install Raychat on sender and recipient, send via sol do,
  mark read, stop recipient, send again, wait for identical signed v1 DM logs
  at the anchor, stop sender, then restart recipient. History recovered both
  messages. Sol inbox showed two text-free notices, one per unread period,
  with unchanged IDs after another restart and sender reconnect.
- Fixed missed Sol inbox notices when anchor replication wins the race with
  Raychat startup. Desktop keeps incoming positions in inbox-positions.json
  separately from Android. First launch establishes a baseline. A crash between
  posting and saving can repeat a notice, and failed inbox posts are not retried.
- Unpair while connected propagated to both sides. With recipient offline the
  sender blocked sends before and after recipient restart, but the recipient
  still listed the contact after 30 seconds. Sol only notifies online sessions.
  Follow up offline unpair propagation in Sol. OS alerts remain unverified.
  Check cold and warm Android peer intents and sleep/restart on a physical phone.
  Voice has no action or encrypted op in the current contract.

# TASKS.md

Open work for this repo. Canonical with AGENTS.md: read both first. Work on the default branch,
keep this list current in the same commit as the work, and delete a task when it is done.
Report on finishing: final SHA, checks run with counts, remaining risks, manual phone steps,
and anything Sol (Codex) must pin or provide.

## Beta 9: desktop launch, peer handoff and Sol profile

- [ ] Launch (code done, commit "Launch as a Sol app", device check open). Root cause: there was
  no `raychat web`; the binary only runs under Sol (needs SOL_API) and ignored its arguments,
  so a hand-run binary failed with "SOL_API is not set" and the only URL came from elsewhere.
  Now run by hand, `raychat web|open` (or no argument) registers the package next to the binary
  with Sol if not listed, then runs `sol open raychat`; `raychat install` only registers. No
  listener of its own. Tested with a disposable daemon: install, `sol open --print` URL answers
  200, restart gives one raychat process; launcher unit tests (4). Left: APV checks after a real
  reboot and on the desktop launcher entry (sol-app-raychat.desktop already uses `sol open`).
- [ ] APV can message a peer from inside Raychat but couldn't open it from the Sol peer page
  or find what the peer shared there. Reproduce those separately with two identities. Verify a
  Raychat link opens the correct existing conversation (or offers a clear connect/install path);
  coordinate any missing Sol peer-page/deep-link capability with Sol rather than mixing chat
  history with the peer's file shares.
- [ ] Show the current authenticated Sol display name and avatar, not stale Raychat copy:
  APV changed ap to apv and added a profile image. Follow updates while preserving the stable
  identity/key and existing conversation. Test with both peers after rename, avatar change,
  reconnect and cache refresh. Respect Sol's actual profile visibility.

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
- Known weak spot, not fixed: `catchUpAlerts` after a restart compares the sender's entry time
  with the newest alerted time, so a message written offline with an older timestamp that syncs
  only after a newer one was alerted is not alerted on catch-up (live arrival is not affected).
  An id-based alerted set would remove it.
- Next: install the APK on a phone, put it to sleep (Doze) with Sol reachable, send from a
  second device, and confirm one notification per message; then decide on the id-based set.

## Physical phone notification smoke

APV confirmed Raychat worked with the receiving phone asleep on Dec 13. Record this as one
physical smoke pass, not proof of repeated Doze, all reconnect cases, or overnight catch-up.

## Verify on a phone

The chat directory change has only been tested in a desktop browser: check it on Android
(narrow layout, key arriving late, offline ready contact).

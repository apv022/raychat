# AGENTS.md

Rules for anyone (human or agent) building Raychat. Read [design/DESIGN.md](design/DESIGN.md)
first: it is the contract (feeds, envelope format, ops, what Sol can and cannot see).

Raychat is a Sol app. Sol's rules apply (github.com/apv022/sol AGENTS.md); the ones that matter
most here:

1. **Sol's public API only.** Import the stdlib, `github.com/apv022/sol/sdk/...` and
   `github.com/apv022/sol/ui/kit`. Never Sol's `internal/`. No other Go dependency, no
   third-party JS, no Node/npm, no build step for the UI.
2. **Sol only sees ciphertext.** No message text, op type or reply id in a feed body, a log line,
   an error, or an inbox notice. Only the fields DESIGN.md lists travel in the clear.
3. **Agent first.** Every user-visible operation is an action in `app.json`, reachable from
   `sol do raychat.* --json`. A button that isn't an action is a bug.
4. **No polling.** New messages come from Sol's events stream.
5. **Never log secrets.** No keys, message text or request bodies. The key file is `0600` in a
   `0700` dir, written atomically. Decrypted messages are never put in browser storage.
6. **Feed content is untrusted.** Validate every envelope and op; an op only touches messages of
   its own feed's owner.
7. **Honest stubs.** Unbuilt behaviour returns `not_implemented`, never fake success.
8. **Tests with every change.** The app tests against `memsol`; the UI helpers in `ui/test`.
9. **Godoc on every exported identifier**, a package comment saying the package's job and
   invariants. Comment the why.
10. **Escape everything** from data before it reaches the DOM (`html```).
11. Linux, macOS, Windows must build (`make check` vets all three).

## Commands

```sh
make check         # gofmt + go vet (3 OSes) + go test -race ./... ; must pass before you say done
make build         # bin/raychat
make dev           # Alice http://127.0.0.1:8793/ and Bob http://127.0.0.1:8794/ on an in-memory Sol
make browser-test  # ui/test and ui/apptest (the real UI on memsol) in headless Firefox
make package       # build/raychat-app for `sol app install`
make apk           # android/build/raychat.apk (Sol's Android toolchain in ~/sol-mobile/.toolchain)
```

Android (`android/`): Android framework only, no Gradle, no AndroidX, no third-party code. Never
log a stdout line of the backend: it carries message text.

## Branches

Default branch only (APV, 2026-12-12): no feature branches, worktrees or PRs. Pull, small green commit, push; revert on the default branch if needed. Two files are canonical in every repo: AGENTS.md (rules; this file) and TASKS.md (open work, briefs, handoffs). Read both before starting; update TASKS.md in the same commit as the work.

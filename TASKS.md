# TASKS.md

Open work for this repo. Canonical with AGENTS.md: read both first. Work on the default branch,
keep this list current in the same commit as the work, and delete a task when it is done.
Report on finishing: final SHA, checks run with counts, remaining risks, manual phone steps,
and anything Sol (Codex) must pin or provide.

## Notifications through sleep and reconnect

The chat directory change (c745730) is merged. Next: trace local notifications through sleep
and reconnect. Start with a reproducible missing or duplicate notification and a regression
test with synthetic messages. No proprietary push. Never log message bodies. Run make check and
make browser-test. Report device-only gaps and missing Sol SDK capabilities to APV.

## Verify on a phone

The chat directory change has only been tested in a desktop browser: check it on Android
(narrow layout, key arriving late, offline ready contact).

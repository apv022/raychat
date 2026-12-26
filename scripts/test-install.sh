#!/bin/sh
# Run from the checkout with a trusted sol on PATH. Only the negative tests
# wrap curl. The positive pipe fetches the actual signed stable bundle.
set -eu
umask 077
app=raychat
unset SOL_AGENT_KEY SOL_APP_TOKEN SOL_API SOL_TOKEN XDG_DATA_HOME XDG_CONFIG_HOME
HOME=$(mktemp -d)
SOL_DIR=$HOME/node
export HOME SOL_DIR
trap 'sol stop >/dev/null 2>&1 || true; rm -rf "$HOME"' EXIT
mkdir -p "$HOME/bin" "$HOME/.config/chromium/NativeMessagingHosts" "$HOME/.local/bin"
helper=$HOME/.config/chromium/NativeMessagingHosts/app.solcrypt.native.json
printf 'keep' > "$helper"
printf 'keep' > "$HOME/.local/bin/solcrypt-native"
if sh < install.sh >"$HOME/log" 2>&1; then exit 1; fi
grep -q 'Start Sol locally' "$HOME/log"
port=$(python3 -I -c 'import socket;s=socket.socket();s.bind(("127.0.0.1",0));print(s.getsockname()[1])')
sol init --name Test --device Anchor --ui "127.0.0.1:$port" --listen 127.0.0.1:0 --transport clearnet --files "$HOME/drive" >/dev/null
sol start >/dev/null
mkdir -p "$SOL_DIR/appdata/$app"
state=$SOL_DIR/appdata/$app/keep
printf 'keep' > "$state"
REAL_CURL=$(command -v curl)
export REAL_CURL
cat > "$HOME/bin/curl" <<'WRAPPER'
#!/bin/sh
set -eu
"$REAL_CURL" "$@"
while [ "$1" != -o ]; do shift; done
case "$3" in
    *"$CORRUPT") python3 -I -c 'import pathlib,sys;p=pathlib.Path(sys.argv[1]);b=p.read_bytes();p.write_bytes(b[:-1]+bytes([b[-1]^1]))' "$2";;
esac
WRAPPER
chmod 700 "$HOME/bin/curl"
for bad in sol-channel.bin tar.gz; do
    if PATH="$HOME/bin:$PATH" CORRUPT=$bad sh < install.sh >"$HOME/log" 2>&1; then exit 1; fi
    case "$bad" in
        sol-channel.bin) grep -q 'Signature verification failed' "$HOME/log";;
        tar.gz) grep -q 'Bundle verification failed' "$HOME/log";;
    esac
    test ! -e "$SOL_DIR/apps/$app"
    echo "Rejected corrupted $bad"
done
cat install.sh | sh
dir=$SOL_DIR/apps/$app
test -x "$dir/$app" && test -s "$dir/icon.svg" && test -s "$dir/app.json" || exit 1
before=$(stat -c '%i %y' "$dir/$app")
sol restart >/dev/null
cat install.sh | sh
test "$before" = "$(stat -c '%i %y' "$dir/$app")"
for file in "$state" "$helper" "$HOME/.local/bin/solcrypt-native"; do
    test "$(cat "$file")" = keep
done
sol apps --json | python3 -I -c 'import json,sys;sys.exit(not any(a["id"]==sys.argv[1] and a["running"] for a in json.load(sys.stdin)))' "$app"
sol update --apps --check >"$HOME/updates"
grep -E "^raychat [0-9.]+: (up to date|available [0-9.]+)$" "$HOME/updates"
echo "$app running after restart, state and helper preserved"

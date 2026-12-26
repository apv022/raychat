#!/bin/sh
# Parse the complete function before acting when read through a pipe.
install_app() {
    set -eu
    umask 077
    [ "$(id -u)" != 0 ] || { echo "Run as the Sol user, without sudo." >&2; exit 1; }
    for tool in python3 curl sol openssl; do
        command -v "$tool" >/dev/null || { echo "Missing $tool" >&2; exit 1; }
    done
    python3 -I - <<'PY'
import base64, fcntl, gzip, hashlib, io, json, os, platform, re, subprocess, tarfile, tempfile
from pathlib import Path

app = "raychat"
# Sol Home publisher fingerprint, independent of the downloaded release.
pin = "bja6x4jgzws63iiuez76niakqnlhqcryyhtb5vbtxkbrw2r3k3tq"
arch = {"x86_64": "amd64", "aarch64": "arm64"}.get(platform.machine())
def require(ok, reason):
    if not ok:
        raise SystemExit(reason)

require(platform.system() == "Linux" and arch, "Requires Linux x86_64 or aarch64")
require(not (os.getenv("SOL_AGENT_KEY") or os.getenv("SOL_APP_TOKEN")), "Use a local owner shell")
xdg = Path(os.getenv("XDG_DATA_HOME") or ".")
node = Path(os.getenv("SOL_DIR") or (xdg if xdg.is_absolute() else Path.home()/".local/share")/"sol").absolute()

def fresh():
    api = node/"api.url"
    require(api.is_file() and api.read_text().strip().startswith("unix:///"), "Start Sol locally first")
    apps = json.loads(subprocess.check_output(["sol", "apps", "--json", "--dir", node]))
    ids = {a["id"] for a in apps}
    if app in ids:
        print(app, "already installed. Left unchanged.")
        raise SystemExit(0)
    if app == "solcrypt":
        require("raypass" not in ids, "Follow the documented Raypass migration first")
    require(not any(os.path.lexists(node/"apps"/name) for name in (app, app+".tmp")),
            "Existing app files found. Inspect them before installing.")

def download(url, path, limit):
    subprocess.run(["curl", "-q", "-fsSL", "--proto", "=https", "--max-time", "180",
                    "--max-filesize", str(limit), "-o", path, url], check=True)
    require(path.stat().st_size <= limit, "Oversize download")
    return path.read_bytes()

# Sol app-release v1 uses big-endian lengths and counts. Verify the exact
# signed body with OpenSSL before interpreting any artifact metadata.
def read(n):
    data = stream.read(n)
    require(len(data) == n, "Truncated release")
    return data

def number(n=8):
    return int.from_bytes(read(n), "big")

def field():
    return read(number(4))

def count(limit):
    n = number()
    require(n <= limit, "Invalid release count")
    return range(n)

require(node.is_dir(), "Start Sol locally first")
lock = os.open(node, os.O_RDONLY | os.O_DIRECTORY)
with tempfile.TemporaryDirectory() as tmp:
    fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
    fresh()
    work = Path(tmp)
    latest = json.loads(download(f"https://api.github.com/repos/apv022/{app}/releases/latest", work/"latest", 1048576))
    tag = latest["tag_name"]
    require(not latest["draft"] and not latest["prerelease"] and re.fullmatch(r"v[0-9]+\.[0-9]+\.[0-9]+", tag), "Expected stable release")
    base = f"https://github.com/apv022/{app}/releases/download/{tag}/"
    stream = io.BytesIO(download(base+"sol-channel.bin", work/"record", 40960))
    body, sig = field(), field()
    require(len(sig) == 4627 and not stream.read(), "Invalid signature framing")
    stream = io.BytesIO(body)
    require(field() == b"sol app-release v1", "Unknown release format")
    key = field()
    ref = base64.b32encode(hashlib.sha256(b"sol key v2"+key).digest()).decode().lower().rstrip("=")
    require(len(key) == 2592 and ref == pin, "Wrong publisher")
    # DER SubjectPublicKeyInfo for ML-DSA-87 (2.16.840.1.101.3.4.3.19).
    (work/"pub").write_bytes(bytes.fromhex("30820a32300b060960864801650304031303820a2100")+key)
    (work/"body").write_bytes(body)
    (work/"sig").write_bytes(sig)
    result = subprocess.run(["openssl","pkeyutl","-verify","-rawin","-pubin","-keyform","DER",
                             "-inkey","pub","-in","body","-sigfile","sig"], cwd=work, stdout=subprocess.DEVNULL)
    require(result.returncode == 0, "Signature verification failed. Requires OpenSSL 3.5+ with ML-DSA-87.")
    require(number() and field() == app.encode() and field() == tag[1:].encode(), "Wrong app or version")
    number()  # timestamp
    field()   # notes
    target = "linux-"+arch
    url = base+app+"-app-"+target+".tar.gz"
    offers = []
    for _ in count(8):
        system, kind, digest, size = field(), field(), field(), number()
        mirrors = [field() for _ in count(4)]
        if system == target.encode():
            require(kind == b"sol-app" and mirrors == [url.encode()] and 0 < size <= 64<<20, "Wrong bundle")
            offers.append((size, digest))
    require(not stream.read() and len(offers) == 1, "Expected one compatible app")
    size, digest = offers[0]
    blob = download(url, work/"bundle", size)
    require(len(blob) == size and hashlib.sha256(blob).digest() == digest, "Bundle verification failed")
    dest = work/"app"
    dest.mkdir()
    prefix = app+"-app/"
    expected = {prefix+name for name in (app, "app.json", "icon.svg")}
    with gzip.GzipFile(fileobj=io.BytesIO(blob)) as gz:
        raw = gz.read((96<<20)+1)
    require(len(raw) <= 96<<20, "Oversize archive")
    with tarfile.open(fileobj=io.BytesIO(raw), mode="r:") as archive:
        for member in archive:
            if member.isdir() and member.name == prefix[:-1]:
                continue
            require(member.name in expected and member.isfile() and member.size > 0, "Unexpected archive entry")
            expected.remove(member.name)
            # Write only these fixed names. Never extract links, paths or modes.
            out = dest/member.name[len(prefix):]
            out.write_bytes(archive.extractfile(member).read())
    require(not expected, "Incomplete app")
    manifest = json.loads((dest/"app.json").read_bytes())
    require([manifest[k] for k in ("id","version","exec","icon")] == [app,tag[1:],app,"icon.svg"], "Wrong manifest")
    with (dest/app).open("rb") as binary:
        header = binary.read(20)
    machine = {"amd64": 62, "arm64": 183}[arch]
    require(header[:6] == b"\x7fELF\x02\x01" and int.from_bytes(header[18:20], "little") == machine, "Wrong Linux executable")
    (dest/app).chmod(0o700)
    fresh()
    source = dict(method="github-channel", format="sol-app", repository="apv022/raychat", publisher=pin)
    if "updates" in manifest:
        require(manifest["updates"] == source, "Unexpected update source")
        # Bind approval to the exact bytes verified above, even if Latest changes.
        subprocess.run(["sol","app","bootstrap",app,source["repository"],pin,digest.hex(),"--dir",node], check=True)
    else:
        # Only the signed releases predating the declaration use manual registration.
        require(tuple(map(int, tag[1:].split("."))) <= (0,3,5), "Missing update declaration")
        subprocess.run(["sol","app","install",dest,"--dir",node], check=True)
        subprocess.run(["sol","app","trust-updates",app,tag[1:],source["repository"],pin,"--dir",node], check=True)
PY
}
install_app

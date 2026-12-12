#!/usr/bin/env bash
# Check the packaged service with PostgreSQL running outside the app container.
set -euo pipefail
umask 077
image=${1:-dj-console:local}
root=$(mktemp -d)
suffix=$(openssl rand -hex 6)
network=dj-test-$suffix
db=dj-db-$suffix
app=dj-app-$suffix
cleanup() {
    docker rm -fv "$app" "$db" >/dev/null 2>&1 || true
    docker network rm "$network" >/dev/null 2>&1 || true
    rm -rf "$root"
}
trap cleanup EXIT

POSTGRES_PASSWORD=$(openssl rand -hex 24)
export POSTGRES_PASSWORD
openssl rand -out "$root/credentials.key" 32
openssl req -x509 -newkey rsa:2048 -nodes -days 1 -subj '/CN=localhost' \
    -addext 'subjectAltName=DNS:localhost' -keyout "$root/tls.key" -out "$root/tls.crt" 2>/dev/null
python3 - "$root" <<'PY'
import json, os, secrets, sys
from pathlib import Path
directory = Path(sys.argv[1])
admin = {"username": "tester", "password": secrets.token_hex(24)}
config = {"admin": admin, "postgres": {
    "endpoint": "postgres://db:5432?sslmode=disable",
    "console": {"username": "postgres", "password": os.environ["POSTGRES_PASSWORD"],
                "database": "postgres", "schema": "console_state", "table": "entries",
                "key_file": "credentials.key"}}}
(directory / "console.json").write_text(json.dumps(config))
PY
docker network create "$network" >/dev/null
docker run -d --name "$db" --network "$network" --network-alias db \
    -e POSTGRES_PASSWORD postgres:16-bookworm >/dev/null
for ((i=0; i<60; i++)); do
    if docker exec "$db" pg_isready -h 127.0.0.1 -U postgres >/dev/null; then break; fi
    sleep 1
done
docker exec "$db" pg_isready -h 127.0.0.1 -U postgres
docker run -d --name "$app" --network "$network" -p 127.0.0.1::19120 \
    --mount "type=bind,src=$root,dst=/etc/juicefs-console" "$image" >/dev/null
port=$(docker port "$app" 19120/tcp)
base=https://localhost:${port##*:}
curl --noproxy '*' -fsS --retry 20 --retry-delay 1 --retry-all-errors \
    --cacert "$root/tls.crt" "$base/" >"$root/index.html" || { docker logs "$app"; exit 1; }
python3 - "$root" "$base" <<'PY'
import http.cookiejar, json, re, ssl, sys, urllib.request
from pathlib import Path
root, base = Path(sys.argv[1]), sys.argv[2]
client = urllib.request.build_opener(
    urllib.request.ProxyHandler({}),
    urllib.request.HTTPSHandler(context=ssl.create_default_context(cafile=str(root/"tls.crt"))),
    urllib.request.HTTPCookieProcessor(http.cookiejar.CookieJar()))
asset = re.search(r'src="(/assets/[^"]+\.js)"', (root/"index.html").read_text()).group(1)
with client.open(base + asset, timeout=10) as res:
    assert len(res.read()) > 0
admin = json.loads((root/"console.json").read_text())["admin"]
req = urllib.request.Request(base+"/api/session", json.dumps({"Name": admin["username"], "Password": admin["password"]}).encode(),
                             {"Content-Type": "application/json"})
with client.open(req, timeout=10) as res:
    assert res.status == 200
with client.open(base+"/api/schema", timeout=10) as res:
    assert json.load(res)["catalog"] == "console_state.entries"
PY
test "$(docker exec "$db" psql -U postgres -Atc "SELECT to_regclass('console_state.entries')")" = "console_state.entries"
docker exec "$app" djfs version | grep -F "djfs version"
docker exec "$app" djfs mount --help | grep -F -- "--token-file"
echo 'Verified HTTPS, Vue assets, administrator login, CLI and external PostgreSQL catalog.'

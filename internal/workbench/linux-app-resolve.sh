# resolve, shared by the install (linux-app-install.sh) and the update check
# (linux-app-check.sh): it needs $temporary and $arch set by its caller.
# resolve prints the latest release as JSON. It runs as the ordinary user,
# with only the download proxy and a clean environment, and must finish soon.
resolve() {
  printf '%s' "$app_resolver" | base64 -d > "$temporary/resolve"
  local runner=(/bin/bash)
  [[ $app_resolver_kind == py ]] && runner=(/usr/bin/python3 -I)
  mapfile -d '' -t arguments < <(python3 -I -c 'import json,sys
for value in json.loads(sys.argv[1]): sys.stdout.write(value + "\0")' "$app_resolver_args")
  printf '正在查询最新版本…\n'
  (cd "$temporary" && timeout 90 env -i HOME="$HOME" PATH=/usr/bin:/bin LANG=C.UTF-8 \
    http_proxy="${http_proxy:-}" https_proxy="${https_proxy:-}" HTTP_PROXY="${HTTP_PROXY:-}" HTTPS_PROXY="${HTTPS_PROXY:-}" \
    "${runner[@]}" "$temporary/resolve" "$arch" ${arguments[@]+"${arguments[@]}"}) | head -c 65536 > "$temporary/release.json"
  python3 -I - "$temporary/release.json" "$app_hosts" > "$temporary/release" <<'CHECK'
import json, re, sys
from urllib.parse import urlsplit
try:
    release = json.load(open(sys.argv[1]))
except ValueError:
    sys.exit("desktop-app-release-json")
hosts = sys.argv[2].split()
if not isinstance(release, dict):
    sys.exit("desktop-app-release-json")
version, url, digest = release.get("version"), release.get("url"), release.get("sha256", "")
if not isinstance(version, str) or not re.fullmatch(r"[A-Za-z0-9][A-Za-z0-9.+_~-]{0,63}", version):
    sys.exit("desktop-app-release-invalid")
if not isinstance(url, str) or len(url) > 2048 or any(c in url for c in " \t\r\n\\\"'"):
    sys.exit("desktop-app-release-invalid")
parts = urlsplit(url)
if parts.scheme != "https" or parts.username or parts.password or parts.port not in (None, 443) or parts.hostname not in hosts:
    sys.exit("desktop-app-release-host")
if not isinstance(digest, str) or digest and not re.fullmatch(r"[0-9a-fA-F]{64}", digest):
    sys.exit("desktop-app-release-invalid")
print(version)
print(url)
print(digest.lower())
CHECK
  { read -r release_version; read -r release_url; read -r release_digest || :; } < "$temporary/release"
}

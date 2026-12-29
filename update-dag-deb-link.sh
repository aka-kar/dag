#!/bin/bash
set -euo pipefail

# Refresh upstream .deb URLs, versions, sizes, and SHA-256 checksums in
# dag_package_url.yml without downloading any large .deb archives.
#
# Supported updater specs inside dag_package_url.yml:
#   apt <repo_base_url> <dist> <component> <deb_pkg_name>
#   aur <aur_pkgname>
#   github <owner/repo> <asset_suffix>
#   redirect <url> [version_regex]
#
# Usage:
#   ./update-dag-deb-link.sh                     # update all entries in dag_package_url.yml
#   ./update-dag-deb-link.sh google-chrome brave # update specific entries only
#   ./update-dag-deb-link.sh --dry-run           # preview changes without writing
#   ./update-dag-deb-link.sh --push              # update and upload dag_package_url.yml to R2

SCRIPT_DIR="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)"
YML_FILE="${DAG_YML_FILE:-$SCRIPT_DIR/dag_package_url.yml}"
R2_DAG_REMOTE="${R2_DAG_REMOTE:-r2g:/gopi-os/gopi-2-5/dag}"

if [ -z "${RCLONE_CONFIG_R2G_TYPE:-}" ]; then
    for _r2env in "$SCRIPT_DIR/../privateFolder/r2.env" "$SCRIPT_DIR/../../privateFolder/r2.env"; do
        if [ -f "$_r2env" ]; then
            set -a; . "$_r2env"; set +a
            break
        fi
    done
fi
for _rclone_dir in "$SCRIPT_DIR/../privateFolder/bin" "$SCRIPT_DIR/../../privateFolder/bin"; do
    [ -x "$_rclone_dir/rclone" ] && PATH="$_rclone_dir:$PATH" && break
done

DRY_RUN=0
PUSH_R2=0
TARGETS=()

while [ $# -gt 0 ]; do
    case "$1" in
        --dry-run)
            DRY_RUN=1
            shift
            ;;
        --push)
            PUSH_R2=1
            shift
            ;;
        --file)
            YML_FILE="$2"
            shift 2
            ;;
        -h|--help)
            sed -n '4,16p' "$0" | sed 's/^# \{0,1\}//'
            exit 0
            ;;
        -*)
            echo "ERROR: Unknown option '$1'" >&2
            exit 1
            ;;
        *)
            TARGETS+=("$1")
            shift
            ;;
    esac
done

if [ ! -f "$YML_FILE" ]; then
    echo "ERROR: $YML_FILE not found." >&2
    exit 1
fi

python3 - "$YML_FILE" "$DRY_RUN" "${TARGETS[@]}" <<'PYEOF'
import sys, os, re, json, gzip, urllib.request, urllib.error

yml_path = sys.argv[1]
dry_run = (sys.argv[2] == "1")
targets = set(sys.argv[3:])

USER_AGENT = "GopiOS-DAG-Updater/2.6"

def http_get(url, timeout=25):
    req = urllib.request.Request(url, headers={"User-Agent": USER_AGENT})
    with urllib.request.urlopen(req, timeout=timeout) as resp:
        return resp.read(), resp.geturl(), resp.headers

def http_head(url, timeout=25):
    req = urllib.request.Request(url, method="HEAD", headers={"User-Agent": USER_AGENT})
    try:
        with urllib.request.urlopen(req, timeout=timeout) as resp:
            return resp.geturl(), resp.headers
    except urllib.error.HTTPError as e:
        if e.code in (403, 405):
            # Fallback to ranged GET when server rejects HEAD
            req2 = urllib.request.Request(url, headers={"User-Agent": USER_AGENT, "Range": "bytes=0-0"})
            with urllib.request.urlopen(req2, timeout=timeout) as resp:
                return resp.geturl(), resp.headers
        raise

def human_size(n):
    try:
        n = int(n)
    except Exception:
        return ""
    if n <= 0:
        return ""
    if n >= 1024**3:
        return f"{n / 1024**3:.1f}G"
    return f"{max(1, round(n / 1024**2))}M"

def ver_key(v):
    # Natural Debian-ish numeric version comparison key
    parts = re.split(r"([0-9]+)", str(v))
    out = []
    for p in parts:
        if p.isdigit():
            out.append((1, int(p), ""))
        elif p:
            out.append((0, 0, p))
    return out

def resolve_apt(repo_base, dist, component, pkg_name):
    repo_base = repo_base.rstrip("/")
    plain_url = f"{repo_base}/dists/{dist}/{component}/binary-amd64/Packages"
    gz_url = plain_url + ".gz"
    raw = None
    try:
        data, _, _ = http_get(gz_url)
        raw = gzip.decompress(data).decode("utf-8", errors="replace")
    except Exception:
        data, _, _ = http_get(plain_url)
        raw = data.decode("utf-8", errors="replace")

    best = None
    for block in raw.strip().split("\n\n"):
        stanza = {}
        for line in block.splitlines():
            if not line or line[0] in (" ", "\t"):
                continue
            if ":" in line:
                k, v = line.split(":", 1)
                stanza[k.strip()] = v.strip()
        if stanza.get("Package") != pkg_name:
            continue
        ver = stanza.get("Version", "")
        fn = stanza.get("Filename", "")
        if not ver or not fn:
            continue
        cand = {
            "version": ver,
            "url": f"{repo_base}/{fn.lstrip('/')}",
            "sha256": stanza.get("SHA256", ""),
            "size": human_size(stanza.get("Size", "0")),
        }
        if best is None or ver_key(cand["version"]) > ver_key(best["version"]):
            best = cand

    if best is None:
        raise RuntimeError(f"Package '{pkg_name}' not found in {plain_url}")
    return best

def resolve_aur(aur_pkg):
    srcinfo_url = f"https://aur.archlinux.org/cgit/aur.git/plain/.SRCINFO?h={aur_pkg}"
    data, _, _ = http_get(srcinfo_url)
    text = data.decode("utf-8", errors="replace")

    pkgver = ""
    sources_x64, sums_x64 = [], []
    sources_any, sums_any = [], []

    for line in text.splitlines():
        s = line.strip()
        if " = " not in s:
            continue
        k, v = s.split(" = ", 1)
        if k == "pkgver" and not pkgver:
            pkgver = v
        elif k == "source_x86_64":
            sources_x64.append(v)
        elif k == "sha256sums_x86_64":
            sums_x64.append(v)
        elif k == "source":
            sources_any.append(v)
        elif k == "sha256sums":
            sums_any.append(v)

    def pick_deb(srcs, sums):
        for i, src in enumerate(srcs):
            url = src.split("::", 1)[1] if "::" in src else src
            if url.startswith(("http://", "https://")) and ".deb" in url.lower():
                sha = sums[i] if i < len(sums) and sums[i] != "SKIP" else ""
                return url, sha
        return None, ""

    url, sha = pick_deb(sources_x64, sums_x64)
    if not url:
        url, sha = pick_deb(sources_any, sums_any)
    if not url:
        raise RuntimeError(f"No .deb URL found in AUR .SRCINFO for '{aur_pkg}'")

    size = ""
    try:
        _, hdrs = http_head(url)
        cl = hdrs.get("Content-Length") or ""
        if not cl and hdrs.get("Content-Range") and "/" in hdrs.get("Content-Range"):
            cl = hdrs.get("Content-Range").rsplit("/", 1)[-1]
        size = human_size(cl)
    except Exception:
        pass

    return {
        "version": pkgver or "latest",
        "url": url,
        "sha256": sha,
        "size": size,
    }

def resolve_github(repo, suffix):
    api_url = f"https://api.github.com/repos/{repo}/releases/latest"
    data, _, _ = http_get(api_url)
    rel = json.loads(data.decode("utf-8"))
    ver = str(rel.get("tag_name", "")).lstrip("v")
    for asset in rel.get("assets", []):
        name = asset.get("name", "")
        if name.endswith(suffix):
            sha = ""
            digest = asset.get("digest") or ""
            if digest.startswith("sha256:"):
                sha = digest.split(":", 1)[1]
            return {
                "version": ver or "latest",
                "url": asset["browser_download_url"],
                "sha256": sha,
                "size": human_size(asset.get("size", 0)),
            }
    raise RuntimeError(f"No asset ending with '{suffix}' in GitHub release {repo} ({ver})")

def resolve_redirect(url, ver_regex=""):
    final_url, hdrs = http_head(url)
    ver = "latest"
    if ver_regex:
        m = re.search(ver_regex, final_url)
        if m:
            ver = m.group(1) if m.groups() else m.group(0)
    cl = hdrs.get("Content-Length") or ""
    if not cl and hdrs.get("Content-Range") and "/" in hdrs.get("Content-Range"):
        cl = hdrs.get("Content-Range").rsplit("/", 1)[-1]
    return {
        "version": ver,
        "url": final_url,
        "sha256": "",
        "size": human_size(cl),
    }

def run_updater(spec):
    parts = spec.split()
    kind = parts[0]
    if kind == "apt":
        return resolve_apt(parts[1], parts[2], parts[3], parts[4])
    elif kind == "aur":
        return resolve_aur(parts[1])
    elif kind == "github":
        return resolve_github(parts[1], parts[2])
    elif kind == "redirect":
        return resolve_redirect(parts[1], parts[2] if len(parts) > 2 else "")
    raise RuntimeError(f"Unknown updater type: {kind}")

# Parse simple YAML preserving comments, order, and formatting
with open(yml_path, "r", encoding="utf-8") as f:
    lines = f.read().splitlines()

# Identify package blocks under `packages:`
pkg_blocks = []  # list of (pkg_id, start_idx, end_idx, fields_dict)
in_packages = False
cur_id = None
cur_start = None
cur_fields = {}

for i, line in enumerate(lines):
    if re.match(r"^packages:\s*$", line):
        in_packages = True
        continue
    if not in_packages:
        continue
    m_pkg = re.match(r"^  ([a-zA-Z0-9._-]+):\s*$", line)
    if m_pkg:
        if cur_id is not None:
            pkg_blocks.append((cur_id, cur_start, i, cur_fields))
        cur_id = m_pkg.group(1)
        cur_start = i
        cur_fields = {}
        continue
    m_kv = re.match(r"^    ([a-zA-Z0-9_-]+):\s*(.*)$", line)
    if cur_id is not None and m_kv:
        k, v = m_kv.group(1), m_kv.group(2).strip().strip('"').strip("'")
        cur_fields[k] = (i, v)

if cur_id is not None:
    pkg_blocks.append((cur_id, cur_start, len(lines), cur_fields))

def fmt_val(v):
    if v == "":
        return '""'
    if any(ch in v for ch in (": ", "#", "{", "}", "[", "]")) or v.startswith((" ", "'", '"')):
        return json.dumps(v)
    return v

updated_count = 0
failed_count = 0

for pkg_id, start, end, fields in pkg_blocks:
    if targets and pkg_id not in targets:
        continue
    if "updater" not in fields:
        print(f"  [skip] {pkg_id:22s} (no updater defined)")
        continue
    spec = fields["updater"][1]
    old_ver = fields.get("version", (-1, ""))[1]
    old_url = fields.get("url", (-1, ""))[1]

    try:
        res = run_updater(spec)
    except Exception as e:
        print(f"  [FAIL] {pkg_id:22s} -> {e}", file=sys.stderr)
        failed_count += 1
        continue

    changed = (res["version"] != old_ver) or (res["url"] != old_url) or (res["sha256"] and res["sha256"] != fields.get("sha256", (-1, ""))[1])
    status = "UPDATED" if changed else "ok"
    print(f"  [{status:7s}] {pkg_id:22s} {old_ver:16s} -> {res['version']:18s} ({res['size'] or '?':>4s})  {res['url']}")

    if changed:
        updated_count += 1
        for k in ("version", "url", "sha256", "size"):
            if k in fields:
                idx = fields[k][0]
                lines[idx] = f"    {k}: {fmt_val(res[k])}"

if dry_run:
    print(f"\nDry run complete: {updated_count} package(s) would be updated, {failed_count} failed.")
else:
    if updated_count > 0:
        with open(yml_path, "w", encoding="utf-8") as f:
            f.write("\n".join(lines) + "\n")
        print(f"\nWrote {updated_count} update(s) to {yml_path} ({failed_count} failed).")
    else:
        print(f"\nAll packages in {yml_path} are already up to date ({failed_count} failed).")

if failed_count > 0:
    sys.exit(1)
PYEOF

if [ "$PUSH_R2" -eq 1 ]; then
    if [ "$DRY_RUN" -eq 1 ]; then
        echo "==> [dry-run] Would upload $YML_FILE -> $R2_DAG_REMOTE/dag_package_url.yml"
    else
        echo "==> Uploading $YML_FILE -> $R2_DAG_REMOTE/dag_package_url.yml..."
        rclone copyto "$YML_FILE" "$R2_DAG_REMOTE/dag_package_url.yml" --no-traverse -v
        echo "==> Published dag_package_url.yml to $R2_DAG_REMOTE/dag_package_url.yml!"
    fi
fi

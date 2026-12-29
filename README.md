# DAG

**DAG** (`v2.6.1`) is the standalone rootless application and package manager for **GopiOS** (and Arch-based Linux desktops). It installs official upstream `.deb` packages, `.pkg.tar.zst` archives, GopiOS rolling catalog apps, Nix developer toolchains, and AppImages without `sudo` or `pacman`.

---

## Features

- **Self-Updating Binary (`dag update` / `dag self-update`)**:
  - Automatically checks `https://api.github.com/repos/aka-kar/dag/releases/latest`, downloads `dag-linux-amd64`, verifies `SHA256SUMS.txt`, and replaces the binary cleanly (falling back rootlessly to `~/.local/bin/dag` if non-root).
- **Direct Upstream `.deb` Index (`dag_package_url.yml`)**:
  - Defaults to **`https://raw.githubusercontent.com/aka-kar/dag/master/dag_package_url.yml`** (with automatic R2 fallback, and auto-converts GitHub `blob/` URLs to raw).
  - `dag get google-chrome`, `dag get claude-desktop`, `dag get brave`, `dag get vscode`, `dag get antigravity`, `dag get discord`, `dag get obsidian`, `dag get freedownloadmanager`.
  - Downloads `.deb` archives straight from the official vendor servers (Google, Anthropic, Brave, Microsoft, Discord, Obsidian, FDM), verifies SHA-256 checksums, and installs rootlessly into `~/.local/opt/dag/<id>/`.
  - Kept fresh automatically by `./update-dag-deb-link.sh` and the daily GitHub Actions workflow (`.github/workflows/update-deb-links.yml`) — zero proprietary binaries stored in git.
- **Local `.deb` & `.pkg.tar.zst` Installer (`dag -i` / `dag install`)**:
  - Install any local `.deb`, `.pkg.tar.zst`/`.xz`/`.gz`, or direct HTTPS download URL rootlessly.
  - Resolves relative/absolute symlinks and rewrites hardcoded `/opt/<app>` & `/usr/lib/<app>` shell wrapper paths.
  - Generates CLI wrappers in `~/.local/bin/`, desktop launchers in `~/.local/share/applications/dag-<id>.desktop`, and icons in `~/.local/share/icons/dag/`.
  - Runs an automatic `ldd` shared library check on ELF binaries and warns clearly if an app needs Debian/Ubuntu-only `.so` libraries (suggesting Distrobox/BoxBuddy).
- **Developer Toolchains via Nix (`dag dev`)**:
  - Manage Go, Node.js, Rust, and isolated dev shells without touching `/usr`.
- **Dual-Mode UI & System Utilities**:
  - Native KDE Plasma GUI (`kdialog`) with terminal fallback (`dialog`), AppImage support, community scripts, GPG key wizard, and `dag info`.

---

## Repository Structure

```text
dag/
├── main.go                                 # Core CLI, GUI/TUI, AppImage, Nix dev & utilities
├── pkg_install.go                          # Rootless .deb, .pkg.tar.*, URL & YAML index installer
├── go.mod                                  # Pure Go stdlib module (zero external Go deps)
├── dag_package_url.yml                     # Curated direct upstream .deb index (auto-updated)
├── update-dag-deb-link.sh                  # Refreshes versions, URLs & SHA-256 from vendor feeds
├── assets/
│   ├── dag.desktop                         # Desktop launcher entry
│   └── dag.png                             # Application icon
├── .github/workflows/
│   ├── update-deb-links.yml                # Daily cron to refresh dag_package_url.yml
│   └── release.yml                         # Builds Linux amd64 release binary on v* tags
├── Makefile                                # build, install, sync-gopios, update-links
├── install.sh                              # System-wide installer script
└── LICENSE
```

---

## Quick Start

### Build & Install
```bash
make
sudo make install

# Optional: sync into sibling ../gopios/gopios/src/ for ISO builds
make sync-gopios
```

### Usage
```bash
# Install from dag_package_url.yml (direct official vendor .deb)
dag get google-chrome
dag get claude-desktop
dag get vscode
dag get brave

# Install a local .deb, .pkg.tar.zst, or direct URL
dag -i ./app.deb
dag install ./package.pkg.tar.zst
dag install https://example.com/app.deb

# List, update (self-updates DAG binary + all installed apps), and remove
dag list --available
dag update                           # updates DAG binary from GitHub Releases + installed apps
dag update --no-self                 # update installed apps only
dag self-update                      # update DAG binary only
dag remove google-chrome

# Check or override the dag_package_url.yml URL (defaults to aka-kar/dag master)
dag --get-deb-index
dag --set-deb-index "https://github.com/aka-kar/dag/blob/master/dag_package_url.yml"

# Refresh upstream .deb links locally (or with --push to also upload to R2)
./update-dag-deb-link.sh
./update-dag-deb-link.sh --dry-run
./update-dag-deb-link.sh --push

# Developer toolchains via Nix
dag dev status
dag dev install all
dag dev shell go
```

---

## Rootless Install Layout

```text
~/.local/
├── bin/<cmd>                              # Executable CLI wrapper (+ alias symlinks)
├── opt/dag/<id>/                          # Extracted package root
└── share/
    ├── applications/dag-<id>.desktop      # Application launcher entry
    ├── dag/installed.json                 # Installed package state database
    └── icons/dag/<id>.png                 # Extracted application icon
```

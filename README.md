# DAG

**DAG** (`v2.6.0`) is the standalone rootless application and package manager for **GopiOS** (and Arch-based Linux desktops). It installs official upstream `.deb` packages, `.pkg.tar.zst` archives, GopiOS rolling catalog apps, Nix developer toolchains, and AppImages without `sudo` or `pacman`.

---

## Features

- **Direct Upstream `.deb` Index (`dag_package_url.yml`)**:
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

# List, update, and remove rootless DAG packages
dag list --available
dag update
dag remove google-chrome

# Point DAG at your GitHub Raw dag_package_url.yml
dag --set-deb-index "https://raw.githubusercontent.com/<user>/dag/main/dag_package_url.yml"
dag --get-deb-index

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

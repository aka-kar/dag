PREFIX ?= /usr/local
BINDIR ?= $(PREFIX)/bin
APPDIR ?= /usr/share/applications
ICONDIR ?= /usr/share/icons/hicolor/48x48/apps
PIXMAPDIR ?= /usr/share/pixmaps
GOPIOS_SRC ?= ../gopios/gopios/src

.PHONY: all build install sync-gopios update-links clean

all: build

build:
	@echo "==> Compiling DAG..."
	@mkdir -p bin
	go build -ldflags="-s -w" -o bin/dag .
	@echo "==> Build complete: bin/dag"

install: build
	@echo "==> Installing DAG system-wide..."
	@sudo mkdir -p $(BINDIR) $(APPDIR) $(ICONDIR) $(PIXMAPDIR)
	@sudo cp -f bin/dag $(BINDIR)/dag
	@sudo chmod 755 $(BINDIR)/dag
	@sudo cp -f assets/dag.desktop $(APPDIR)/dag.desktop
	@sudo chmod 644 $(APPDIR)/dag.desktop
	@sudo cp -f assets/dag.png $(PIXMAPDIR)/dag.png
	@sudo cp -f assets/dag.png $(ICONDIR)/dag.png
	@sudo update-desktop-database $(APPDIR) 2>/dev/null || true
	@sudo gtk-update-icon-cache -f /usr/share/icons/hicolor 2>/dev/null || true
	@echo "==> DAG installed successfully to $(BINDIR)/dag"

sync-gopios: build
	@echo "==> Syncing DAG into GopiOS codebase ($(GOPIOS_SRC))..."
	@mkdir -p $(GOPIOS_SRC)/usr/bin $(GOPIOS_SRC)/usr/local/bin $(GOPIOS_SRC)/usr/share/applications $(GOPIOS_SRC)/usr/share/pixmaps $(GOPIOS_SRC)/usr/share/icons/hicolor/48x48/apps
	@cp -f bin/dag $(GOPIOS_SRC)/usr/bin/dag
	@chmod 755 $(GOPIOS_SRC)/usr/bin/dag
	@ln -sf /usr/bin/dag $(GOPIOS_SRC)/usr/local/bin/dag
	@cp -f assets/dag.desktop $(GOPIOS_SRC)/usr/share/applications/dag.desktop
	@cp -f assets/dag.png $(GOPIOS_SRC)/usr/share/pixmaps/dag.png
	@cp -f assets/dag.png $(GOPIOS_SRC)/usr/share/icons/hicolor/48x48/apps/dag.png
	@echo "==> Synced into $(GOPIOS_SRC)/"

update-links:
	./update-dag-deb-link.sh

clean:
	@rm -rf bin dist

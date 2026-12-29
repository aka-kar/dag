package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const (
	DefaultDagCatalogURL      = "https://gopi-os.siliconpin.in/gopi-2-5/dag/"
	DefaultDagDebIndexURL     = "https://raw.githubusercontent.com/aka-kar/dag/master/dag_package_url.yml"
	FallbackDagDebIndexURL    = "https://gopi-os.siliconpin.in/gopi-2-5/dag/dag_package_url.yml"
	DagGitHubRepo             = "aka-kar/dag"
	DagReleaseAssetName       = "dag-linux-amd64"
	DagReleaseChecksumsName   = "SHA256SUMS.txt"
)

// DagDebEntry represents an entry from dag_package_url.yml (direct upstream .deb index).
type DagDebEntry struct {
	ID          string
	Name        string
	Version     string
	URL         string
	SHA256      string
	Size        string
	Bin         string
	Aliases     []string
	Entrypoint  string
	WMClass     string
	Description string
	Updater     string
}

// DagCatalogEntry matches the schema produced by sync-dag-r2.sh in dag/apps.json.
type DagCatalogEntry struct {
	ID             string   `json:"id"`
	Name           string   `json:"name"`
	Version        string   `json:"version"`
	Filename       string   `json:"filename"`
	SHA256         string   `json:"sha256"`
	ArchiveBytes   int64    `json:"archive_bytes"`
	InstalledBytes int64    `json:"installed_bytes"`
	Size           string   `json:"size"`
	Description    string   `json:"description"`
	Category       string   `json:"category"`
	Icon           string   `json:"icon"`
	Bin            string   `json:"bin"`
	Aliases        []string `json:"aliases"`
	Entrypoint     string   `json:"entrypoint"`
	WMClass        string   `json:"wm_class"`
	MimeTypes      string   `json:"mime_types"`
	Terminal       bool     `json:"terminal"`
	Depends        []string `json:"depends"`
}

// InstalledDagPkg tracks a rootless package installed under ~/.local/opt/dag/<id>/.
type InstalledDagPkg struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Version     string   `json:"version"`
	SourceType  string   `json:"source_type"` // "deb", "pkg", or "dag-catalog"
	SourceRef   string   `json:"source_ref"`
	InstallDir  string   `json:"install_dir"`
	Bin         string   `json:"bin"`
	Aliases     []string `json:"aliases,omitempty"`
	Entrypoint  string   `json:"entrypoint"`
	DesktopFile string   `json:"desktop_file,omitempty"`
	IconFile    string   `json:"icon_file,omitempty"`
	InstalledAt string   `json:"installed_at"`
}

type desktopEntryInfo struct {
	Name        string
	Comment     string
	Exec        string
	Icon        string
	Categories  string
	WMClass     string
	MimeType    string
	Terminal    bool
	NoDisplay   bool
	SourceRel   string
}

func dagBaseDirs() (optDir, binDir, appsDir, iconsDir, stateFile string) {
	home, _ := os.UserHomeDir()
	optDir = filepath.Join(home, ".local", "opt", "dag")
	binDir = filepath.Join(home, ".local", "bin")
	appsDir = filepath.Join(home, ".local", "share", "applications")
	iconsDir = filepath.Join(home, ".local", "share", "icons", "dag")
	stateFile = filepath.Join(home, ".local", "share", "dag", "installed.json")
	return
}

func loadInstalledDagPkgs() ([]InstalledDagPkg, error) {
	_, _, _, _, stateFile := dagBaseDirs()
	data, err := os.ReadFile(stateFile)
	if err != nil {
		if os.IsNotExist(err) {
			return []InstalledDagPkg{}, nil
		}
		return nil, err
	}
	var list []InstalledDagPkg
	if err := json.Unmarshal(data, &list); err != nil {
		return nil, err
	}
	return list, nil
}

func saveInstalledDagPkgs(list []InstalledDagPkg) error {
	_, _, _, _, stateFile := dagBaseDirs()
	if err := os.MkdirAll(filepath.Dir(stateFile), 0755); err != nil {
		return err
	}
	sort.Slice(list, func(i, j int) bool { return list[i].ID < list[j].ID })
	data, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return os.WriteFile(stateFile, data, 0644)
}

func upsertInstalledDagPkg(rec InstalledDagPkg) error {
	list, err := loadInstalledDagPkgs()
	if err != nil {
		list = []InstalledDagPkg{}
	}
	updated := false
	for i := range list {
		if list[i].ID == rec.ID {
			list[i] = rec
			updated = true
			break
		}
	}
	if !updated {
		list = append(list, rec)
	}
	return saveInstalledDagPkgs(list)
}

func fetchDagCatalog(baseURL string) ([]DagCatalogEntry, error) {
	if baseURL == "" {
		baseURL = DefaultDagCatalogURL
	}
	if !strings.HasSuffix(baseURL, "/") {
		baseURL += "/"
	}
	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Get(baseURL + "apps.json")
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d fetching %sapps.json", resp.StatusCode, baseURL)
	}
	var entries []DagCatalogEntry
	if err := json.NewDecoder(resp.Body).Decode(&entries); err != nil {
		return nil, err
	}
	return entries, nil
}

func findCatalogEntry(entries []DagCatalogEntry, query string) *DagCatalogEntry {
	q := strings.ToLower(strings.TrimSpace(query))
	for i := range entries {
		e := &entries[i]
		if strings.ToLower(e.ID) == q || strings.ToLower(e.Bin) == q || strings.ToLower(e.Name) == q {
			return e
		}
		for _, a := range e.Aliases {
			if strings.ToLower(a) == q {
				return e
			}
		}
	}
	return nil
}

func sanitizePkgID(raw string) string {
	raw = strings.ToLower(strings.TrimSpace(raw))
	var b strings.Builder
	for _, r := range raw {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '_' || r == '.' {
			b.WriteRune(r)
		} else if r == ' ' {
			b.WriteRune('-')
		}
	}
	res := strings.Trim(b.String(), "-._")
	if res == "" {
		return "dag-app"
	}
	return res
}

func isDebFile(path string) bool {
	return strings.HasSuffix(strings.ToLower(path), ".deb")
}

func isArchPkgFile(path string) bool {
	l := strings.ToLower(path)
	return strings.HasSuffix(l, ".pkg.tar.zst") ||
		strings.HasSuffix(l, ".pkg.tar.xz") ||
		strings.HasSuffix(l, ".pkg.tar.gz") ||
		strings.HasSuffix(l, ".pkg.tar")
}

func isHTTPURL(s string) bool {
	return strings.HasPrefix(s, "http://") || strings.HasPrefix(s, "https://")
}

func sha256OfFile(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func downloadFileCLI(url, dest string) error {
	resp, err := http.Get(url)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("server returned HTTP %d for %s", resp.StatusCode, url)
	}
	out, err := os.Create(dest)
	if err != nil {
		return err
	}
	defer out.Close()

	total := resp.ContentLength
	buf := make([]byte, 64*1024)
	var written int64
	lastPrint := time.Now()
	for {
		n, rErr := resp.Body.Read(buf)
		if n > 0 {
			if _, wErr := out.Write(buf[:n]); wErr != nil {
				return wErr
			}
			written += int64(n)
			if time.Since(lastPrint) >= 250*time.Millisecond {
				if total > 0 {
					pct := float64(written) * 100 / float64(total)
					fmt.Printf("\r    Downloading: %.1f / %.1f MiB (%.0f%%)", float64(written)/1048576, float64(total)/1048576, pct)
				} else {
					fmt.Printf("\r    Downloading: %.1f MiB", float64(written)/1048576)
				}
				lastPrint = time.Now()
			}
		}
		if rErr != nil {
			if rErr == io.EOF {
				break
			}
			return rErr
		}
	}
	if total > 0 {
		fmt.Printf("\r    Downloaded:  %.1f / %.1f MiB (100%%)\n", float64(written)/1048576, float64(total)/1048576)
	} else {
		fmt.Printf("\r    Downloaded:  %.1f MiB\n", float64(written)/1048576)
	}
	return nil
}

func parseDebControl(debPath string) (map[string]string, string, error) {
	if _, err := exec.LookPath("bsdtar"); err != nil {
		return nil, "", fmt.Errorf("bsdtar (libarchive) is required to inspect .deb files")
	}
	out, err := exec.Command("bsdtar", "-tf", debPath).Output()
	if err != nil {
		return nil, "", fmt.Errorf("failed to list .deb archive: %w", err)
	}
	var controlMember, dataMember string
	for _, line := range strings.Split(string(out), "\n") {
		m := strings.TrimSpace(line)
		if strings.HasPrefix(m, "control.tar") {
			controlMember = m
		} else if strings.HasPrefix(m, "data.tar") {
			dataMember = m
		}
	}
	if dataMember == "" {
		return nil, "", fmt.Errorf("invalid .deb archive: missing data.tar.* payload")
	}

	fields := make(map[string]string)
	if controlMember != "" {
		ctrlTar, err := exec.Command("bsdtar", "-xOf", debPath, controlMember).Output()
		if err == nil {
			// Try "./control" then "control"
			var ctrlBytes []byte
			for _, name := range []string{"./control", "control"} {
				c := exec.Command("bsdtar", "-xOf", "-", name)
				c.Stdin = bytes.NewReader(ctrlTar)
				if b, e := c.Output(); e == nil && len(b) > 0 {
					ctrlBytes = b
					break
				}
			}
			for _, line := range strings.Split(string(ctrlBytes), "\n") {
				if line == "" || strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t") {
					continue
				}
				if idx := strings.Index(line, ":"); idx > 0 {
					k := strings.TrimSpace(line[:idx])
					v := strings.TrimSpace(line[idx+1:])
					if _, exists := fields[k]; !exists {
						fields[k] = v
					}
				}
			}
		}
	}
	return fields, dataMember, nil
}

func extractDebData(debPath, dataMember, destDir string) error {
	outer := exec.Command("bsdtar", "-xOf", debPath, dataMember)
	inner := exec.Command("bsdtar", "--no-same-owner", "-xf", "-", "-C", destDir)

	pipe, err := outer.StdoutPipe()
	if err != nil {
		return err
	}
	var outerErr, innerErr bytes.Buffer
	outer.Stderr = &outerErr
	inner.Stdin = pipe
	inner.Stderr = &innerErr

	if err := outer.Start(); err != nil {
		return err
	}
	if err := inner.Start(); err != nil {
		_ = outer.Process.Kill()
		return err
	}
	if err := inner.Wait(); err != nil {
		_ = outer.Wait()
		return fmt.Errorf("failed to extract %s: %v (%s)", dataMember, err, strings.TrimSpace(innerErr.String()))
	}
	if err := outer.Wait(); err != nil {
		return fmt.Errorf("failed to read %s from .deb: %v (%s)", dataMember, err, strings.TrimSpace(outerErr.String()))
	}
	return nil
}

func parseArchPkgInfo(pkgPath string) (map[string]string, error) {
	out, err := exec.Command("bsdtar", "-xOf", pkgPath, ".PKGINFO").Output()
	if err != nil {
		return nil, fmt.Errorf("failed to read .PKGINFO from archive: %w", err)
	}
	fields := make(map[string]string)
	for _, line := range strings.Split(string(out), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if parts := strings.SplitN(line, " = ", 2); len(parts) == 2 {
			k, v := strings.TrimSpace(parts[0]), strings.TrimSpace(parts[1])
			if _, exists := fields[k]; !exists {
				fields[k] = v
			}
		}
	}
	return fields, nil
}

func extractArchPkg(pkgPath, destDir string) error {
	cmd := exec.Command("bsdtar", "--no-same-owner",
		"--exclude=.PKGINFO", "--exclude=.MTREE", "--exclude=.BUILDINFO", "--exclude=.INSTALL",
		"-xf", pkgPath, "-C", destDir)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("failed to extract package archive: %v (%s)", err, strings.TrimSpace(stderr.String()))
	}
	return nil
}

// ensureUserWritableDirs makes extracted directories user-writable so later removal never fails.
func ensureUserWritableDirs(root string) {
	_ = filepath.Walk(root, func(p string, info os.FileInfo, err error) error {
		if err != nil || info == nil {
			return nil
		}
		if info.IsDir() && info.Mode().Perm()&0200 == 0 {
			_ = os.Chmod(p, info.Mode().Perm()|0700)
		}
		return nil
	})
}

func parseDesktopFile(absPath, relPath string) desktopEntryInfo {
	var d desktopEntryInfo
	d.SourceRel = relPath
	data, err := os.ReadFile(absPath)
	if err != nil {
		return d
	}
	inMain := false
	for _, line := range strings.Split(string(data), "\n") {
		s := strings.TrimSpace(line)
		if strings.HasPrefix(s, "[") {
			inMain = (s == "[Desktop Entry]")
			continue
		}
		if !inMain || s == "" || strings.HasPrefix(s, "#") {
			continue
		}
		idx := strings.Index(s, "=")
		if idx <= 0 {
			continue
		}
		k := strings.TrimSpace(s[:idx])
		v := strings.TrimSpace(s[idx+1:])
		switch k {
		case "Name":
			if d.Name == "" {
				d.Name = v
			}
		case "Comment":
			if d.Comment == "" {
				d.Comment = v
			}
		case "Exec":
			if d.Exec == "" {
				d.Exec = v
			}
		case "Icon":
			if d.Icon == "" {
				d.Icon = v
			}
		case "Categories":
			if d.Categories == "" {
				d.Categories = v
			}
		case "StartupWMClass":
			if d.WMClass == "" {
				d.WMClass = v
			}
		case "MimeType":
			if d.MimeType == "" {
				d.MimeType = v
			}
		case "Terminal":
			d.Terminal = strings.EqualFold(v, "true")
		case "NoDisplay":
			d.NoDisplay = strings.EqualFold(v, "true")
		}
	}
	return d
}

func findPrimaryDesktopEntry(installDir, pkgID string) *desktopEntryInfo {
	appsDir := filepath.Join(installDir, "usr", "share", "applications")
	entries, err := os.ReadDir(appsDir)
	if err != nil {
		return nil
	}
	var candidates []desktopEntryInfo
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".desktop") {
			continue
		}
		abs := filepath.Join(appsDir, e.Name())
		rel := filepath.Join("usr", "share", "applications", e.Name())
		d := parseDesktopFile(abs, rel)
		if d.Exec != "" {
			candidates = append(candidates, d)
		}
	}
	if len(candidates) == 0 {
		return nil
	}
	sort.Slice(candidates, func(i, j int) bool {
		// Prefer visible entries over NoDisplay=true
		if candidates[i].NoDisplay != candidates[j].NoDisplay {
			return !candidates[i].NoDisplay
		}
		// Prefer filename matching pkgID
		iMatch := strings.Contains(strings.ToLower(candidates[i].SourceRel), strings.ToLower(pkgID))
		jMatch := strings.Contains(strings.ToLower(candidates[j].SourceRel), strings.ToLower(pkgID))
		if iMatch != jMatch {
			return iMatch
		}
		return len(candidates[i].SourceRel) < len(candidates[j].SourceRel)
	})
	return &candidates[0]
}

// resolveInsideRoot follows absolute or relative symlinks while staying anchored to installDir.
func resolveInsideRoot(installDir, relPath string) string {
	cur := strings.TrimPrefix(filepath.Clean(relPath), "/")
	for depth := 0; depth < 12; depth++ {
		abs := filepath.Join(installDir, cur)
		fi, err := os.Lstat(abs)
		if err != nil {
			return ""
		}
		if fi.Mode()&os.ModeSymlink == 0 {
			if fi.IsDir() {
				return ""
			}
			return cur
		}
		target, err := os.Readlink(abs)
		if err != nil {
			return ""
		}
		if filepath.IsAbs(target) {
			cur = strings.TrimPrefix(filepath.Clean(target), "/")
		} else {
			cur = filepath.Clean(filepath.Join(filepath.Dir(cur), target))
		}
	}
	return ""
}

func isELFFile(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	hdr := make([]byte, 4)
	n, err := f.Read(hdr)
	return err == nil && n == 4 && hdr[0] == 0x7f && hdr[1] == 'E' && hdr[2] == 'L' && hdr[3] == 'F'
}

// patchShellWrapperPaths rewrites hardcoded /usr/lib/<dir> or /opt/<dir> paths in small shell wrappers
// when those directories exist inside installDir (e.g. claude-desktop, code, google-chrome wrappers).
func patchShellWrapperPaths(installDir, relEntry string) {
	abs := filepath.Join(installDir, relEntry)
	fi, err := os.Stat(abs)
	if err != nil || fi.IsDir() || fi.Size() == 0 || fi.Size() > 128*1024 || isELFFile(abs) {
		return
	}
	data, err := os.ReadFile(abs)
	if err != nil || !bytes.HasPrefix(data, []byte("#!")) {
		return
	}
	content := string(data)
	modified := false

	// Collect top-level dirs present under installDir/opt and installDir/usr/lib and installDir/usr/share
	for _, parent := range []string{"opt", "usr/lib", "usr/share"} {
		entries, err := os.ReadDir(filepath.Join(installDir, parent))
		if err != nil {
			continue
		}
		for _, e := range entries {
			if !e.IsDir() {
				continue
			}
			absPrefix := "/" + parent + "/" + e.Name()
			newPrefix := filepath.Join(installDir, parent, e.Name())
			if strings.Contains(content, absPrefix) {
				content = strings.ReplaceAll(content, absPrefix, newPrefix)
				modified = true
			}
		}
	}
	if modified {
		_ = os.WriteFile(abs, []byte(content), fi.Mode().Perm()|0755)
	}
}

func splitExecTokens(execLine string) []string {
	var tokens []string
	var cur strings.Builder
	inSingle, inDouble := false, false
	for i := 0; i < len(execLine); i++ {
		c := execLine[i]
		switch {
		case c == '\'' && !inDouble:
			inSingle = !inSingle
		case c == '"' && !inSingle:
			inDouble = !inDouble
		case (c == ' ' || c == '\t') && !inSingle && !inDouble:
			if cur.Len() > 0 {
				tokens = append(tokens, cur.String())
				cur.Reset()
			}
		default:
			cur.WriteByte(c)
		}
	}
	if cur.Len() > 0 {
		tokens = append(tokens, cur.String())
	}
	return tokens
}

func detectEntrypointInTree(installDir, pkgID string, desktop *desktopEntryInfo, explicitEntry string) (string, []string) {
	if explicitEntry != "" {
		if r := resolveInsideRoot(installDir, explicitEntry); r != "" {
			return r, nil
		}
	}

	if desktop != nil && desktop.Exec != "" {
		tokens := splitExecTokens(desktop.Exec)
		// Skip leading env assignments (e.g. env FOO=1 /opt/app/bin)
		idx := 0
		if len(tokens) > 0 && tokens[0] == "env" {
			idx = 1
			for idx < len(tokens) && strings.Contains(tokens[idx], "=") {
				idx++
			}
		}
		if idx < len(tokens) {
			cmdTok := tokens[idx]
			var extraArgs []string
			for _, arg := range tokens[idx+1:] {
				// Strip freedesktop field codes (%U, %u, %F, %f, %i, %c, %k)
				if strings.HasPrefix(arg, "%") && len(arg) == 2 {
					continue
				}
				extraArgs = append(extraArgs, arg)
			}

			var candidates []string
			if strings.HasPrefix(cmdTok, "/") {
				candidates = append(candidates, strings.TrimPrefix(cmdTok, "/"))
			} else {
				candidates = append(candidates,
					filepath.Join("usr", "bin", cmdTok),
					filepath.Join("usr", "local", "bin", cmdTok),
					filepath.Join("bin", cmdTok),
				)
			}
			for _, cand := range candidates {
				if r := resolveInsideRoot(installDir, cand); r != "" {
					patchShellWrapperPaths(installDir, r)
					return r, extraArgs
				}
			}
		}
	}

	// Fallback: search usr/bin/* then opt/*/*
	for _, dir := range []string{"usr/bin", "usr/local/bin"} {
		entries, err := os.ReadDir(filepath.Join(installDir, dir))
		if err != nil {
			continue
		}
		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			if r := resolveInsideRoot(installDir, filepath.Join(dir, e.Name())); r != "" {
				patchShellWrapperPaths(installDir, r)
				return r, nil
			}
		}
	}
	if optEntries, err := os.ReadDir(filepath.Join(installDir, "opt")); err == nil {
		for _, sub := range optEntries {
			if !sub.IsDir() {
				continue
			}
			subEntries, err := os.ReadDir(filepath.Join(installDir, "opt", sub.Name()))
			if err != nil {
				continue
			}
			for _, e := range subEntries {
				if e.IsDir() {
					continue
				}
				rel := filepath.Join("opt", sub.Name(), e.Name())
				abs := filepath.Join(installDir, rel)
				if fi, err := os.Stat(abs); err == nil && fi.Mode()&0111 != 0 {
					if strings.HasSuffix(e.Name(), ".sh") || isELFFile(abs) {
						patchShellWrapperPaths(installDir, rel)
						return rel, nil
					}
				}
			}
		}
	}

	return "", nil
}

func findBestIconInTree(installDir, iconHint string) string {
	if iconHint != "" && strings.HasPrefix(iconHint, "/") {
		if r := resolveInsideRoot(installDir, strings.TrimPrefix(iconHint, "/")); r != "" {
			return filepath.Join(installDir, r)
		}
	}

	var candidates []string
	_ = filepath.Walk(installDir, func(p string, info os.FileInfo, err error) error {
		if err != nil || info == nil || info.IsDir() {
			return nil
		}
		l := strings.ToLower(p)
		if !strings.HasSuffix(l, ".png") && !strings.HasSuffix(l, ".svg") {
			return nil
		}
		rel, _ := filepath.Rel(installDir, p)
		if strings.Contains(rel, "icons/") || strings.Contains(rel, "pixmaps/") || strings.HasSuffix(l, "/icon.png") {
			if r := resolveInsideRoot(installDir, rel); r != "" {
				candidates = append(candidates, filepath.Join(installDir, r))
			}
		}
		return nil
	})
	if len(candidates) == 0 {
		return ""
	}

	score := func(p string) int {
		s := 100
		if strings.Contains(p, "/256x256/") {
			s = 10
		} else if strings.Contains(p, "/512x512/") {
			s = 15
		} else if strings.Contains(p, "/scalable/") {
			s = 20
		} else if strings.Contains(p, "/128x128/") {
			s = 25
		} else if strings.Contains(p, "/pixmaps/") {
			s = 30
		} else if strings.HasSuffix(strings.ToLower(p), "/icon.png") {
			s = 40
		}
		if iconHint != "" && strings.Contains(strings.ToLower(filepath.Base(p)), strings.ToLower(iconHint)) {
			s -= 5
		}
		return s
	}
	sort.Slice(candidates, func(i, j int) bool {
		si, sj := score(candidates[i]), score(candidates[j])
		if si != sj {
			return si < sj
		}
		return len(candidates[i]) < len(candidates[j])
	})
	return candidates[0]
}

func collectBundledLibDirs(installDir string) []string {
	checkDirs := []string{
		"usr/lib",
		"usr/lib64",
		"usr/lib/x86_64-linux-gnu",
		"lib",
		"lib/x86_64-linux-gnu",
	}
	var found []string
	for _, rel := range checkDirs {
		abs := filepath.Join(installDir, rel)
		entries, err := os.ReadDir(abs)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if !e.IsDir() && strings.Contains(e.Name(), ".so") {
				found = append(found, abs)
				break
			}
		}
	}
	return found
}

func checkMissingSharedLibs(binaryPath string, extraLibDirs []string) []string {
	if !isELFFile(binaryPath) {
		return nil
	}
	if _, err := exec.LookPath("ldd"); err != nil {
		return nil
	}
	cmd := exec.Command("ldd", binaryPath)
	env := os.Environ()
	libDirs := append([]string{filepath.Dir(binaryPath)}, extraLibDirs...)
	existingLD := os.Getenv("LD_LIBRARY_PATH")
	if existingLD != "" {
		libDirs = append(libDirs, existingLD)
	}
	env = append(env, "LD_LIBRARY_PATH="+strings.Join(libDirs, ":"))
	cmd.Env = env

	out, err := cmd.CombinedOutput()
	if err != nil && len(out) == 0 {
		return nil
	}
	var missing []string
	seen := make(map[string]bool)
	for _, line := range strings.Split(string(out), "\n") {
		if strings.Contains(line, "=> not found") {
			lib := strings.TrimSpace(strings.Split(line, "=>")[0])
			if lib != "" && !seen[lib] {
				seen[lib] = true
				missing = append(missing, lib)
			}
		}
	}
	sort.Strings(missing)
	return missing
}

func writeWrapperScript(wrapperPath, installDir, relEntry string, extraArgs, libDirs []string) error {
	var b strings.Builder
	b.WriteString("#!/bin/sh\n")
	b.WriteString("# Generated by DAG (rootless package wrapper)\n")
	b.WriteString(fmt.Sprintf("DAG_ROOT=%q\n", installDir))

	if len(libDirs) > 0 {
		b.WriteString(fmt.Sprintf("export LD_LIBRARY_PATH=%q\"${LD_LIBRARY_PATH:+:$LD_LIBRARY_PATH}\"\n", strings.Join(libDirs, ":")))
	}
	if fi, err := os.Stat(filepath.Join(installDir, "usr", "share")); err == nil && fi.IsDir() {
		b.WriteString("export XDG_DATA_DIRS=\"$DAG_ROOT/usr/share:${XDG_DATA_DIRS:-/usr/local/share:/usr/share}\"\n")
	}

	b.WriteString(fmt.Sprintf("exec \"$DAG_ROOT/%s\"", relEntry))
	for _, a := range extraArgs {
		b.WriteString(fmt.Sprintf(" %q", a))
	}
	b.WriteString(" \"$@\"\n")

	if err := os.MkdirAll(filepath.Dir(wrapperPath), 0755); err != nil {
		return err
	}
	return os.WriteFile(wrapperPath, []byte(b.String()), 0755)
}

func finalizeRootlessInstall(
	pkgID, pkgName, pkgVersion, pkgDesc, sourceType, sourceRef, stageDir string,
	catalogOverride *DagCatalogEntry,
) (*InstalledDagPkg, error) {
	optDir, binDir, appsDir, iconsDir, _ := dagBaseDirs()
	if err := os.MkdirAll(optDir, 0755); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(binDir, 0755); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(appsDir, 0755); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(iconsDir, 0755); err != nil {
		return nil, err
	}

	ensureUserWritableDirs(stageDir)

	installDir := filepath.Join(optDir, pkgID)
	if _, err := os.Stat(installDir); err == nil {
		ensureUserWritableDirs(installDir)
		if err := os.RemoveAll(installDir); err != nil {
			return nil, fmt.Errorf("failed to replace existing %s: %w", installDir, err)
		}
	}
	if err := os.Rename(stageDir, installDir); err != nil {
		return nil, fmt.Errorf("failed to move extracted files to %s: %w", installDir, err)
	}

	desktop := findPrimaryDesktopEntry(installDir, pkgID)

	explicitEntry := ""
	binName := ""
	var aliases []string
	wmClass := ""
	category := "Utility;"
	mimeTypes := ""
	terminal := false

	if desktop != nil {
		if pkgName == "" && desktop.Name != "" {
			pkgName = desktop.Name
		}
		if pkgDesc == "" && desktop.Comment != "" {
			pkgDesc = desktop.Comment
		}
		if desktop.Categories != "" {
			category = desktop.Categories
		}
		wmClass = desktop.WMClass
		mimeTypes = desktop.MimeType
		terminal = desktop.Terminal
	}

	if catalogOverride != nil {
		if catalogOverride.Name != "" {
			pkgName = catalogOverride.Name
		}
		if catalogOverride.Description != "" {
			pkgDesc = catalogOverride.Description
		}
		if catalogOverride.Entrypoint != "" {
			explicitEntry = catalogOverride.Entrypoint
		}
		if catalogOverride.Bin != "" {
			binName = catalogOverride.Bin
		}
		aliases = catalogOverride.Aliases
		if catalogOverride.WMClass != "" {
			wmClass = catalogOverride.WMClass
		}
		if catalogOverride.Category != "" {
			category = catalogOverride.Category
		}
		if catalogOverride.MimeTypes != "" {
			mimeTypes = catalogOverride.MimeTypes
		}
		terminal = catalogOverride.Terminal
	}

	if pkgName == "" {
		pkgName = pkgID
	}
	if pkgDesc == "" {
		pkgDesc = pkgName + " (installed via DAG)"
	}

	relEntry, extraArgs := detectEntrypointInTree(installDir, pkgID, desktop, explicitEntry)
	if relEntry == "" {
		return nil, fmt.Errorf("could not detect an executable entrypoint inside %s", installDir)
	}

	if binName == "" {
		base := strings.TrimSuffix(filepath.Base(relEntry), ".sh")
		if base != "" {
			binName = sanitizePkgID(base)
		} else {
			binName = pkgID
		}
	}

	libDirs := collectBundledLibDirs(installDir)
	wrapperPath := filepath.Join(binDir, binName)
	if err := writeWrapperScript(wrapperPath, installDir, relEntry, extraArgs, libDirs); err != nil {
		return nil, fmt.Errorf("failed to write CLI wrapper %s: %w", wrapperPath, err)
	}

	// Create alias symlinks in ~/.local/bin/
	var createdAliases []string
	for _, a := range aliases {
		a = strings.TrimSpace(a)
		if a == "" || a == binName {
			continue
		}
		aliasPath := filepath.Join(binDir, a)
		_ = os.Remove(aliasPath)
		if err := os.Symlink(wrapperPath, aliasPath); err == nil {
			createdAliases = append(createdAliases, a)
		}
	}

	// Install icon if available
	iconHint := ""
	if desktop != nil {
		iconHint = desktop.Icon
	}
	iconFile := ""
	if srcIcon := findBestIconInTree(installDir, iconHint); srcIcon != "" {
		ext := strings.ToLower(filepath.Ext(srcIcon))
		if ext == "" {
			ext = ".png"
		}
		dstIcon := filepath.Join(iconsDir, pkgID+ext)
		if b, err := os.ReadFile(srcIcon); err == nil {
			if err := os.WriteFile(dstIcon, b, 0644); err == nil {
				iconFile = dstIcon
			}
		}
	}

	// Write desktop launcher
	desktopPath := filepath.Join(appsDir, fmt.Sprintf("dag-%s.desktop", pkgID))
	var dBuf strings.Builder
	dBuf.WriteString("[Desktop Entry]\n")
	dBuf.WriteString("Version=1.0\n")
	dBuf.WriteString("Type=Application\n")
	dBuf.WriteString(fmt.Sprintf("Name=%s\n", pkgName))
	dBuf.WriteString(fmt.Sprintf("Comment=%s\n", pkgDesc))
	dBuf.WriteString(fmt.Sprintf("Exec=%q %%U\n", wrapperPath))
	if iconFile != "" {
		dBuf.WriteString(fmt.Sprintf("Icon=%s\n", iconFile))
	} else {
		dBuf.WriteString("Icon=application-x-executable\n")
	}
	if terminal {
		dBuf.WriteString("Terminal=true\n")
	} else {
		dBuf.WriteString("Terminal=false\n")
	}
	if !strings.HasSuffix(category, ";") {
		category += ";"
	}
	dBuf.WriteString(fmt.Sprintf("Categories=%s\n", category))
	if wmClass != "" {
		dBuf.WriteString(fmt.Sprintf("StartupWMClass=%s\n", wmClass))
	}
	if mimeTypes != "" {
		dBuf.WriteString(fmt.Sprintf("MimeType=%s\n", mimeTypes))
	}
	dBuf.WriteString("StartupNotify=true\n")

	if err := os.WriteFile(desktopPath, []byte(dBuf.String()), 0644); err != nil {
		return nil, fmt.Errorf("failed to write desktop file %s: %w", desktopPath, err)
	}
	_ = exec.Command("update-desktop-database", appsDir).Run()

	rec := InstalledDagPkg{
		ID:          pkgID,
		Name:        pkgName,
		Version:     pkgVersion,
		SourceType:  sourceType,
		SourceRef:   sourceRef,
		InstallDir:  installDir,
		Bin:         binName,
		Aliases:     createdAliases,
		Entrypoint:  relEntry,
		DesktopFile: desktopPath,
		IconFile:    iconFile,
		InstalledAt: time.Now().Format(time.RFC3339),
	}
	if err := upsertInstalledDagPkg(rec); err != nil {
		return nil, fmt.Errorf("failed to record install state: %w", err)
	}

	// Pre-flight shared library check
	entryAbs := filepath.Join(installDir, relEntry)
	missingLibs := checkMissingSharedLibs(entryAbs, libDirs)

	fmt.Printf("\n==> Installed %s (%s) rootlessly via DAG!\n", rec.Name, rec.Version)
	fmt.Printf("    ID:       %s\n", rec.ID)
	fmt.Printf("    Root:     %s\n", rec.InstallDir)
	fmt.Printf("    Command:  %s", wrapperPath)
	if len(createdAliases) > 0 {
		fmt.Printf(" (aliases: %s)", strings.Join(createdAliases, ", "))
	}
	fmt.Println()
	fmt.Printf("    Launcher: %s\n", rec.DesktopFile)
	if len(missingLibs) > 0 {
		fmt.Println("\n[WARNING] Missing shared libraries detected on host:")
		for _, lib := range missingLibs {
			fmt.Printf("    - %s\n", lib)
		}
		fmt.Println("    If this app fails to launch, run it inside Linux Installer (BoxBuddy / Distrobox) instead.")
	} else if isELFFile(entryAbs) {
		fmt.Println("    Libraries: OK (all host shared libraries resolved)")
	}

	return &rec, nil
}

func parseDagDebIndexYAML(data []byte) []DagDebEntry {
	var entries []DagDebEntry
	inPackages := false
	var cur *DagDebEntry

	flush := func() {
		if cur != nil && cur.ID != "" && cur.URL != "" {
			entries = append(entries, *cur)
		}
		cur = nil
	}

	unquote := func(s string) string {
		s = strings.TrimSpace(s)
		if len(s) >= 2 && ((s[0] == '"' && s[len(s)-1] == '"') || (s[0] == '\'' && s[len(s)-1] == '\'')) {
			return s[1 : len(s)-1]
		}
		return s
	}

	for _, rawLine := range strings.Split(string(data), "\n") {
		line := strings.TrimRight(rawLine, "\r")
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		if trimmed == "packages:" {
			inPackages = true
			continue
		}
		if !inPackages {
			continue
		}
		// Top-level key ends packages section
		if !strings.HasPrefix(line, " ") {
			flush()
			inPackages = false
			continue
		}
		// 2-space indented package id: "  google-chrome:"
		if strings.HasPrefix(line, "  ") && !strings.HasPrefix(line, "    ") && strings.HasSuffix(trimmed, ":") {
			flush()
			id := strings.TrimSuffix(trimmed, ":")
			cur = &DagDebEntry{ID: strings.TrimSpace(id)}
			continue
		}
		// 4-space indented field: "    key: value"
		if cur != nil && strings.HasPrefix(line, "    ") {
			idx := strings.Index(trimmed, ":")
			if idx <= 0 {
				continue
			}
			k := strings.TrimSpace(trimmed[:idx])
			v := strings.TrimSpace(trimmed[idx+1:])
			switch k {
			case "name":
				cur.Name = unquote(v)
			case "version":
				cur.Version = unquote(v)
			case "url":
				cur.URL = unquote(v)
			case "sha256":
				cur.SHA256 = unquote(v)
			case "size":
				cur.Size = unquote(v)
			case "bin":
				cur.Bin = unquote(v)
			case "entrypoint":
				cur.Entrypoint = unquote(v)
			case "wm_class":
				cur.WMClass = unquote(v)
			case "description":
				cur.Description = unquote(v)
			case "updater":
				cur.Updater = unquote(v)
			case "aliases":
				inner := strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(v, "["), "]"))
				if inner != "" {
					for _, part := range strings.Split(inner, ",") {
						a := unquote(part)
						if a != "" {
							cur.Aliases = append(cur.Aliases, a)
						}
					}
				}
			}
		}
	}
	flush()
	sort.Slice(entries, func(i, j int) bool { return entries[i].ID < entries[j].ID })
	return entries
}

// normalizeDebIndexURL converts GitHub web blob URLs into raw.githubusercontent.com URLs.
func normalizeDebIndexURL(u string) string {
	u = strings.TrimSpace(u)
	const ghPrefix = "https://github.com/"
	if strings.HasPrefix(u, ghPrefix) && strings.Contains(u, "/blob/") {
		rest := strings.TrimPrefix(u, ghPrefix)
		rest = strings.Replace(rest, "/blob/", "/", 1)
		return "https://raw.githubusercontent.com/" + rest
	}
	return u
}

func resolveDagDebIndexURL(cfg Config) string {
	if env := strings.TrimSpace(os.Getenv("DAG_DEB_INDEX_URL")); env != "" {
		return normalizeDebIndexURL(env)
	}
	if strings.TrimSpace(cfg.DebIndexURL) != "" {
		return normalizeDebIndexURL(cfg.DebIndexURL)
	}
	return DefaultDagDebIndexURL
}

func fetchURLBytes(src string) ([]byte, error) {
	if strings.HasPrefix(src, "file://") {
		return os.ReadFile(strings.TrimPrefix(src, "file://"))
	}
	if !isHTTPURL(src) {
		return os.ReadFile(src)
	}
	client := &http.Client{Timeout: 10 * time.Second}
	req, err := http.NewRequest("GET", src, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "GopiOS-DAG/"+AppVersion)
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d fetching %s", resp.StatusCode, src)
	}
	return io.ReadAll(resp.Body)
}

func fetchDagDebIndex(cfg Config) ([]DagDebEntry, error) {
	src := resolveDagDebIndexURL(cfg)
	data, err := fetchURLBytes(src)
	if err != nil && src == DefaultDagDebIndexURL && FallbackDagDebIndexURL != "" {
		if fbData, fbErr := fetchURLBytes(FallbackDagDebIndexURL); fbErr == nil {
			data, err = fbData, nil
		}
	}
	if err != nil {
		return nil, err
	}
	return parseDagDebIndexYAML(data), nil
}

func findDebIndexEntry(entries []DagDebEntry, query string) *DagDebEntry {
	q := strings.ToLower(strings.TrimSpace(query))
	for i := range entries {
		e := &entries[i]
		if strings.ToLower(e.ID) == q || strings.ToLower(e.Bin) == q || strings.ToLower(e.Name) == q {
			return e
		}
		for _, a := range e.Aliases {
			if strings.ToLower(a) == q {
				return e
			}
		}
	}
	return nil
}

func installLocalDeb(debPath, sourceRef string) error {
	return installLocalDebWithOverride(debPath, "deb", sourceRef, nil)
}

func installLocalDebWithOverride(debPath, sourceType, sourceRef string, debOverride *DagDebEntry) error {
	absDeb, err := filepath.Abs(debPath)
	if err != nil {
		return err
	}
	if _, err := os.Stat(absDeb); err != nil {
		return fmt.Errorf("file not found: %s", debPath)
	}

	fmt.Printf("==> Inspecting .deb package: %s\n", filepath.Base(absDeb))
	fields, dataMember, err := parseDebControl(absDeb)
	if err != nil {
		return err
	}

	arch := fields["Architecture"]
	if arch != "" && arch != "amd64" && arch != "x86_64" && arch != "all" {
		fmt.Printf("[WARNING] Package architecture is %q (host is x86_64/amd64)\n", arch)
	}

	rawPkg := fields["Package"]
	if rawPkg == "" {
		rawPkg = strings.TrimSuffix(filepath.Base(absDeb), filepath.Ext(absDeb))
	}
	pkgID := sanitizePkgID(rawPkg)
	pkgVer := fields["Version"]
	if pkgVer == "" {
		pkgVer = "unknown"
	}
	pkgDesc := fields["Description"]

	var catOverride *DagCatalogEntry
	if debOverride != nil {
		if debOverride.ID != "" {
			pkgID = sanitizePkgID(debOverride.ID)
		}
		if debOverride.Version != "" && debOverride.Version != "latest" && debOverride.Version != "pending" {
			pkgVer = debOverride.Version
		}
		catOverride = &DagCatalogEntry{
			ID:          pkgID,
			Name:        debOverride.Name,
			Version:     pkgVer,
			Description: debOverride.Description,
			Bin:         debOverride.Bin,
			Aliases:     debOverride.Aliases,
			Entrypoint:  debOverride.Entrypoint,
			WMClass:     debOverride.WMClass,
		}
	}

	optDir, _, _, _, _ := dagBaseDirs()
	if err := os.MkdirAll(optDir, 0755); err != nil {
		return err
	}
	stageDir, err := os.MkdirTemp(optDir, fmt.Sprintf(".stage-%s-", pkgID))
	if err != nil {
		return err
	}
	defer func() {
		if _, statErr := os.Stat(stageDir); statErr == nil {
			ensureUserWritableDirs(stageDir)
			_ = os.RemoveAll(stageDir)
		}
	}()

	fmt.Printf("==> Extracting %s (%s %s) into ~/.local/opt/dag/%s...\n", dataMember, pkgID, pkgVer, pkgID)
	if err := extractDebData(absDeb, dataMember, stageDir); err != nil {
		return err
	}

	if sourceType == "" {
		sourceType = "deb"
	}
	if sourceRef == "" {
		sourceRef = absDeb
	}
	_, err = finalizeRootlessInstall(pkgID, "", pkgVer, pkgDesc, sourceType, sourceRef, stageDir, catOverride)
	return err
}

func installFromDebIndex(entry *DagDebEntry) error {
	if entry.URL == "" {
		return fmt.Errorf("no download URL configured for %s in dag_package_url.yml", entry.ID)
	}
	tmpDir, err := os.MkdirTemp("", "dag-deb-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmpDir)

	base := filepath.Base(strings.SplitN(entry.URL, "?", 2)[0])
	if !strings.HasSuffix(strings.ToLower(base), ".deb") {
		base = entry.ID + ".deb"
	}
	dlPath := filepath.Join(tmpDir, base)
	sizeLabel := ""
	if entry.Size != "" {
		sizeLabel = fmt.Sprintf(" (%s)", entry.Size)
	}
	fmt.Printf("==> Downloading %s %s%s from upstream...\n", entry.Name, entry.Version, sizeLabel)
	fmt.Printf("    URL: %s\n", entry.URL)
	if err := downloadFileCLI(entry.URL, dlPath); err != nil {
		return err
	}

	if entry.SHA256 != "" {
		fmt.Print("==> Verifying SHA-256 checksum... ")
		got, err := sha256OfFile(dlPath)
		if err != nil {
			fmt.Println("ERROR")
			return err
		}
		if !strings.EqualFold(got, entry.SHA256) {
			fmt.Println("MISMATCH")
			return fmt.Errorf("checksum mismatch for %s: expected %s, got %s", entry.ID, entry.SHA256, got)
		}
		fmt.Println("OK")
	}

	return installLocalDebWithOverride(dlPath, "deb-index", entry.URL, entry)
}

func installLocalArchPkg(pkgPath, sourceType, sourceRef string, catalogOverride *DagCatalogEntry) error {
	absPkg, err := filepath.Abs(pkgPath)
	if err != nil {
		return err
	}
	if _, err := os.Stat(absPkg); err != nil {
		return fmt.Errorf("file not found: %s", pkgPath)
	}

	fmt.Printf("==> Inspecting Arch package archive: %s\n", filepath.Base(absPkg))
	fields, err := parseArchPkgInfo(absPkg)
	if err != nil {
		return err
	}

	pkgID := sanitizePkgID(fields["pkgname"])
	pkgVer := fields["pkgver"]
	pkgDesc := fields["pkgdesc"]
	if catalogOverride != nil {
		if catalogOverride.ID != "" {
			pkgID = sanitizePkgID(catalogOverride.ID)
		}
		if catalogOverride.Version != "" {
			pkgVer = catalogOverride.Version
		}
	}

	optDir, _, _, _, _ := dagBaseDirs()
	if err := os.MkdirAll(optDir, 0755); err != nil {
		return err
	}
	stageDir, err := os.MkdirTemp(optDir, fmt.Sprintf(".stage-%s-", pkgID))
	if err != nil {
		return err
	}
	defer func() {
		if _, statErr := os.Stat(stageDir); statErr == nil {
			ensureUserWritableDirs(stageDir)
			_ = os.RemoveAll(stageDir)
		}
	}()

	fmt.Printf("==> Extracting %s (%s) into ~/.local/opt/dag/%s...\n", pkgID, pkgVer, pkgID)
	if err := extractArchPkg(absPkg, stageDir); err != nil {
		return err
	}

	if sourceType == "" {
		sourceType = "pkg"
	}
	if sourceRef == "" {
		sourceRef = absPkg
	}
	_, err = finalizeRootlessInstall(pkgID, "", pkgVer, pkgDesc, sourceType, sourceRef, stageDir, catalogOverride)
	return err
}

func installFromURL(rawURL string) error {
	base := filepath.Base(strings.SplitN(rawURL, "?", 2)[0])
	if !isDebFile(base) && !isArchPkgFile(base) {
		return fmt.Errorf("unsupported URL file type %q (expected .deb or .pkg.tar.*)", base)
	}
	tmpDir, err := os.MkdirTemp("", "dag-dl-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmpDir)

	dlPath := filepath.Join(tmpDir, base)
	fmt.Printf("==> Fetching %s\n", rawURL)
	if err := downloadFileCLI(rawURL, dlPath); err != nil {
		return err
	}
	if isDebFile(base) {
		return installLocalDeb(dlPath, rawURL)
	}
	return installLocalArchPkg(dlPath, "pkg", rawURL, nil)
}

func installFromDagCatalog(entry *DagCatalogEntry, baseURL string) error {
	if baseURL == "" {
		baseURL = DefaultDagCatalogURL
	}
	if !strings.HasSuffix(baseURL, "/") {
		baseURL += "/"
	}

	dlURL := entry.Filename
	if !isHTTPURL(dlURL) {
		dlURL = baseURL + strings.TrimPrefix(entry.Filename, "/")
	}

	tmpDir, err := os.MkdirTemp("", "dag-cat-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmpDir)

	dlPath := filepath.Join(tmpDir, filepath.Base(dlURL))
	fmt.Printf("==> Downloading %s %s (%s) from DAG catalog...\n", entry.Name, entry.Version, entry.Size)
	if err := downloadFileCLI(dlURL, dlPath); err != nil {
		return err
	}

	if entry.SHA256 != "" {
		fmt.Print("==> Verifying SHA-256 checksum... ")
		got, err := sha256OfFile(dlPath)
		if err != nil {
			fmt.Println("ERROR")
			return err
		}
		if !strings.EqualFold(got, entry.SHA256) {
			fmt.Println("MISMATCH")
			return fmt.Errorf("checksum mismatch for %s: expected %s, got %s", entry.ID, entry.SHA256, got)
		}
		fmt.Println("OK")
	}

	if isDebFile(dlPath) {
		return installLocalDeb(dlPath, dlURL)
	}
	return installLocalArchPkg(dlPath, "dag-catalog", dlURL, entry)
}

func removeDagPkg(target string) error {
	list, err := loadInstalledDagPkgs()
	if err != nil {
		return err
	}
	q := strings.ToLower(strings.TrimSpace(target))
	idx := -1
	for i, p := range list {
		if strings.ToLower(p.ID) == q || strings.ToLower(p.Bin) == q || strings.ToLower(p.Name) == q {
			idx = i
			break
		}
		for _, a := range p.Aliases {
			if strings.ToLower(a) == q {
				idx = i
				break
			}
		}
		if idx >= 0 {
			break
		}
	}
	if idx < 0 {
		return fmt.Errorf("package %q is not installed via DAG (run 'dag list' to see installed packages)", target)
	}

	rec := list[idx]
	_, binDir, appsDir, _, _ := dagBaseDirs()

	if rec.InstallDir != "" {
		ensureUserWritableDirs(rec.InstallDir)
		_ = os.RemoveAll(rec.InstallDir)
	}
	if rec.Bin != "" {
		_ = os.Remove(filepath.Join(binDir, rec.Bin))
	}
	for _, a := range rec.Aliases {
		_ = os.Remove(filepath.Join(binDir, a))
	}
	if rec.DesktopFile != "" {
		_ = os.Remove(rec.DesktopFile)
	}
	if rec.IconFile != "" {
		_ = os.Remove(rec.IconFile)
	}
	_ = exec.Command("update-desktop-database", appsDir).Run()

	list = append(list[:idx], list[idx+1:]...)
	if err := saveInstalledDagPkgs(list); err != nil {
		return err
	}
	fmt.Printf("==> Removed %s (%s) from DAG.\n", rec.Name, rec.ID)
	return nil
}

func listDagPkgsCLI(showAvailable bool) {
	installed, err := loadInstalledDagPkgs()
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error reading installed packages: %v\n", err)
		os.Exit(1)
	}

	fmt.Printf("Installed DAG Packages (%d):\n", len(installed))
	if len(installed) == 0 {
		fmt.Println("  (none)")
	} else {
		for _, p := range installed {
			fmt.Printf("  %-22s %-18s [%-11s] bin=%s\n", p.ID, p.Version, p.SourceType, p.Bin)
		}
	}

	if showAvailable {
		cfg := loadConfig()
		instMap := make(map[string]string)
		for _, p := range installed {
			instMap[p.ID] = p.Version
		}
		seenIDs := make(map[string]bool)

		if debEntries, err := fetchDagDebIndex(cfg); err == nil && len(debEntries) > 0 {
			fmt.Printf("\nAvailable Direct .deb Apps (dag_package_url.yml — %d):\n", len(debEntries))
			for _, e := range debEntries {
				seenIDs[e.ID] = true
				for _, a := range e.Aliases {
					seenIDs[a] = true
				}
				status := "[Available]"
				if v, ok := instMap[e.ID]; ok {
					if v == e.Version {
						status = "[Installed]"
					} else {
						status = "[Update]"
					}
				}
				fmt.Printf("  %-11s %-22s %-20s %5s  bin=%s\n", status, e.ID, e.Version, e.Size, e.Bin)
			}
		}

		if entries, err := fetchDagCatalog(DefaultDagCatalogURL); err == nil && len(entries) > 0 {
			var extra []DagCatalogEntry
			for _, e := range entries {
				if !seenIDs[e.ID] {
					extra = append(extra, e)
				}
			}
			if len(extra) > 0 {
				fmt.Printf("\nAvailable Rolling Apps (R2 dag/apps.json — %d):\n", len(extra))
				for _, e := range extra {
					status := "[Available]"
					if v, ok := instMap[e.ID]; ok {
						if v == e.Version {
							status = "[Installed]"
						} else {
							status = "[Update]"
						}
					}
					fmt.Printf("  %-11s %-22s %-20s %5s  bin=%s\n", status, e.ID, e.Version, e.Size, e.Bin)
				}
			}
		}
	}
}

type githubReleaseInfo struct {
	TagName string `json:"tag_name"`
	Assets  []struct {
		Name               string `json:"name"`
		BrowserDownloadURL string `json:"browser_download_url"`
	} `json:"assets"`
}

func compareSemver(a, b string) int {
	clean := func(v string) []int {
		v = strings.TrimPrefix(strings.TrimSpace(v), "v")
		if idx := strings.IndexAny(v, "-+"); idx >= 0 {
			v = v[:idx]
		}
		parts := strings.Split(v, ".")
		nums := make([]int, 3)
		for i := 0; i < len(parts) && i < 3; i++ {
			n := 0
			for _, r := range parts[i] {
				if r >= '0' && r <= '9' {
					n = n*10 + int(r-'0')
				} else {
					break
				}
			}
			nums[i] = n
		}
		return nums
	}
	va, vb := clean(a), clean(b)
	for i := 0; i < 3; i++ {
		if va[i] > vb[i] {
			return 1
		}
		if va[i] < vb[i] {
			return -1
		}
	}
	return 0
}

func selfUpdateDag(quietIfLatest bool) error {
	apiURL := fmt.Sprintf("https://api.github.com/repos/%s/releases/latest", DagGitHubRepo)
	data, err := fetchURLBytes(apiURL)
	if err != nil {
		return fmt.Errorf("could not check GitHub releases (%s): %w", DagGitHubRepo, err)
	}
	var rel githubReleaseInfo
	if err := json.Unmarshal(data, &rel); err != nil {
		return fmt.Errorf("failed to parse GitHub release metadata: %w", err)
	}
	latestVer := strings.TrimPrefix(strings.TrimSpace(rel.TagName), "v")
	if latestVer == "" {
		return fmt.Errorf("no release tag found on %s", DagGitHubRepo)
	}
	if compareSemver(latestVer, AppVersion) <= 0 {
		if !quietIfLatest {
			fmt.Printf("==> DAG binary is already up to date (v%s).\n", AppVersion)
		}
		return nil
	}

	var binURL, sumURL string
	for _, asset := range rel.Assets {
		switch asset.Name {
		case DagReleaseAssetName:
			binURL = asset.BrowserDownloadURL
		case DagReleaseChecksumsName:
			sumURL = asset.BrowserDownloadURL
		}
	}
	if binURL == "" {
		return fmt.Errorf("release %s does not include %s asset", rel.TagName, DagReleaseAssetName)
	}

	tmpDir, err := os.MkdirTemp("", "dag-selfupdate-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmpDir)

	newBin := filepath.Join(tmpDir, DagReleaseAssetName)
	fmt.Printf("==> Updating DAG binary: v%s -> v%s (from github.com/%s)...\n", AppVersion, latestVer, DagGitHubRepo)
	if err := downloadFileCLI(binURL, newBin); err != nil {
		return err
	}

	if sumURL != "" {
		if sumData, err := fetchURLBytes(sumURL); err == nil {
			expected := ""
			for _, line := range strings.Split(string(sumData), "\n") {
				fields := strings.Fields(line)
				if len(fields) >= 2 && (fields[1] == DagReleaseAssetName || strings.HasSuffix(fields[1], "/"+DagReleaseAssetName)) {
					expected = fields[0]
					break
				}
			}
			if expected != "" {
				fmt.Print("==> Verifying DAG binary SHA-256... ")
				got, err := sha256OfFile(newBin)
				if err != nil {
					fmt.Println("ERROR")
					return err
				}
				if !strings.EqualFold(got, expected) {
					fmt.Println("MISMATCH")
					return fmt.Errorf("SHA-256 mismatch for %s: expected %s, got %s", DagReleaseAssetName, expected, got)
				}
				fmt.Println("OK")
			}
		}
	}

	if err := os.Chmod(newBin, 0755); err != nil {
		return err
	}

	exePath, _ := os.Executable()
	if resolved, err := filepath.EvalSymlinks(exePath); err == nil && resolved != "" {
		exePath = resolved
	}

	// 1. Try direct atomic replacement if current binary directory is writable
	if exePath != "" {
		testTmp := filepath.Join(filepath.Dir(exePath), fmt.Sprintf(".dag-update-%d.tmp", os.Getpid()))
		if b, rErr := os.ReadFile(newBin); rErr == nil {
			if wErr := os.WriteFile(testTmp, b, 0755); wErr == nil {
				if renErr := os.Rename(testTmp, exePath); renErr == nil {
					fmt.Printf("==> Updated DAG binary at %s to v%s!\n", exePath, latestVer)
					return nil
				}
				_ = os.Remove(testTmp)
			}
		}

		// 2. Try passwordless sudo to update system-wide binary cleanly
		if err := exec.Command("sudo", "-n", "install", "-m", "755", newBin, exePath).Run(); err == nil {
			fmt.Printf("==> Updated system DAG binary at %s to v%s!\n", exePath, latestVer)
			return nil
		}
	}

	// 3. Rootless fallback: install into ~/.local/bin/dag (which precedes /usr/bin in PATH on GopiOS)
	_, binDir, _, _, _ := dagBaseDirs()
	if err := os.MkdirAll(binDir, 0755); err != nil {
		return err
	}
	userBin := filepath.Join(binDir, "dag")
	userTmp := filepath.Join(binDir, fmt.Sprintf(".dag-update-%d.tmp", os.Getpid()))
	b, err := os.ReadFile(newBin)
	if err != nil {
		return err
	}
	if err := os.WriteFile(userTmp, b, 0755); err != nil {
		return err
	}
	if err := os.Rename(userTmp, userBin); err != nil {
		_ = os.Remove(userTmp)
		return err
	}
	fmt.Printf("==> Updated DAG binary rootlessly at %s to v%s!\n", userBin, latestVer)
	return nil
}

func updateDagPkgsCLI(target string, skipSelf bool) error {
	if strings.EqualFold(target, "self") || strings.EqualFold(target, "dag") {
		return selfUpdateDag(false)
	}
	if target == "" && !skipSelf {
		if err := selfUpdateDag(false); err != nil {
			fmt.Fprintf(os.Stderr, "[WARNING] Skipping DAG binary self-update: %v\n", err)
		}
	}

	installed, err := loadInstalledDagPkgs()
	if err != nil {
		return err
	}
	cfg := loadConfig()
	debEntries, _ := fetchDagDebIndex(cfg)
	catEntries, _ := fetchDagCatalog(DefaultDagCatalogURL)
	if len(debEntries) == 0 && len(catEntries) == 0 {
		return fmt.Errorf("could not fetch dag_package_url.yml or DAG catalog")
	}

	updated := 0
	for _, p := range installed {
		if target != "" && !strings.EqualFold(p.ID, target) && !strings.EqualFold(p.Bin, target) {
			continue
		}
		if dEntry := findDebIndexEntry(debEntries, p.ID); dEntry != nil {
			if dEntry.Version == p.Version {
				fmt.Printf("  %s is already up to date (%s)\n", p.ID, p.Version)
				continue
			}
			fmt.Printf("==> Updating %s: %s -> %s\n", p.ID, p.Version, dEntry.Version)
			if err := installFromDebIndex(dEntry); err != nil {
				return err
			}
			updated++
			continue
		}
		if entry := findCatalogEntry(catEntries, p.ID); entry != nil {
			if entry.Version == p.Version {
				fmt.Printf("  %s is already up to date (%s)\n", p.ID, p.Version)
				continue
			}
			fmt.Printf("==> Updating %s: %s -> %s\n", p.ID, p.Version, entry.Version)
			if err := installFromDagCatalog(entry, DefaultDagCatalogURL); err != nil {
				return err
			}
			updated++
		}
	}
	if updated == 0 {
		fmt.Println("==> All DAG packages are up to date.")
	}
	return nil
}

// handleInstallTarget routes `dag -i` / `dag install` / `dag get` across local .deb,
// local .pkg.tar.*, direct URLs, dag_package_url.yml direct .deb index, DAG catalog, AppImages, and Nix.
func handleInstallTarget(target string) {
	currentUIMode = UIModeCLI
	initNixEnv()

	// 1. Local .deb or .pkg.tar.* file
	if isDebFile(target) && !isHTTPURL(target) {
		if err := installLocalDeb(target, ""); err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			os.Exit(1)
		}
		return
	}
	if isArchPkgFile(target) && !isHTTPURL(target) {
		if err := installLocalArchPkg(target, "pkg", "", nil); err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			os.Exit(1)
		}
		return
	}

	// 2. Direct HTTP/HTTPS URL to .deb or .pkg.tar.*
	if isHTTPURL(target) {
		if err := installFromURL(target); err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			os.Exit(1)
		}
		return
	}

	// 3. Explicit compiler shortcuts or Nix flake refs
	lower := strings.ToLower(target)
	switch lower {
	case "go", "node", "nodejs", "rust", "all":
		handleDevCLI("get", lower)
		return
	}
	if strings.Contains(target, "#") {
		handleDevCLI("get", target)
		return
	}

	// 4. Explicit .AppImage file
	cfg := loadConfig()
	if strings.HasSuffix(lower, ".appimage") {
		fmt.Printf("==> Fetching %s via DAG...\n", target)
		if err := installAppImage(target, cfg.RepoURL); err != nil {
			os.Exit(1)
		}
		return
	}

	// 5. Check direct upstream .deb index (dag_package_url.yml) first
	if debEntries, err := fetchDagDebIndex(cfg); err == nil {
		if dEntry := findDebIndexEntry(debEntries, target); dEntry != nil {
			if err := installFromDebIndex(dEntry); err != nil {
				fmt.Fprintf(os.Stderr, "Error: %v\n", err)
				os.Exit(1)
			}
			return
		}
	}

	// 6. Check DAG Rolling Apps catalog (apps.json)
	if entries, err := fetchDagCatalog(DefaultDagCatalogURL); err == nil {
		if entry := findCatalogEntry(entries, target); entry != nil {
			if err := installFromDagCatalog(entry, DefaultDagCatalogURL); err != nil {
				fmt.Fprintf(os.Stderr, "Error: %v\n", err)
				os.Exit(1)
			}
			return
		}
	}

	// 7. Check legacy AppImage repository
	apps, _ := fetchAvailableAppImages(cfg.RepoURL)
	for _, app := range apps {
		clean := strings.TrimSuffix(strings.ToLower(app), ".appimage")
		if strings.EqualFold(app, target) || strings.EqualFold(clean, target) {
			fmt.Printf("==> Fetching %s via DAG...\n", target)
			if err := installAppImage(app, cfg.RepoURL); err != nil {
				os.Exit(1)
			}
			return
		}
	}

	// 8. Fallback to Nix profile
	handleDevCLI("get", target)
}

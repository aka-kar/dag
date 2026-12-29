package main

import (
	"bufio"
	"embed"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

//go:embed assets/*
var embeddedAssets embed.FS

const (
	AppTitle       = "DAG"
	AppVersion     = "2.6.1"
	DefaultRepoURL = "https://gopios-packages-repo.siliconpin.in/gopi-2-5/appimage/"
	ScriptsListURL = "https://apprepogopios.siliconpin.com/gopi/pkg/gopi-2-4/DAG/scripts.txt"
	ScriptsBaseURL = "https://apprepogopios.siliconpin.com/gopi/pkg/gopi-2-4/DAG/apps/scripts/"
)

type Config struct {
	RepoURL     string `json:"repo_url"`
	DebIndexURL string `json:"deb_index_url,omitempty"`
}

func getConfigPath() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".config", "dag", "config.json")
}

func loadConfig() Config {
	cfg := Config{RepoURL: DefaultRepoURL}
	data, err := os.ReadFile(getConfigPath())
	if err == nil {
		var userCfg Config
		if err := json.Unmarshal(data, &userCfg); err == nil {
			val := strings.TrimSpace(userCfg.RepoURL)
			if val != "" && val != "https://gopios-packages-repo.siliconpin.in/downloads/appimages/" {
				cfg.RepoURL = val
			}
			cfg.DebIndexURL = strings.TrimSpace(userCfg.DebIndexURL)
		}
	}
	if !strings.HasSuffix(cfg.RepoURL, "/") {
		cfg.RepoURL += "/"
	}
	return cfg
}

func saveConfig(cfg Config) error {
	p := getConfigPath()
	if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
		return err
	}
	if !strings.HasSuffix(cfg.RepoURL, "/") {
		cfg.RepoURL += "/"
	}
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(p, data, 0644)
}

type UIMode int

const (
	UIModeGUI UIMode = iota
	UIModeTUI
	UIModeCLI
)

var currentUIMode = UIModeGUI

func detectUIMode(forceCLI bool) {
	if forceCLI {
		if _, err := exec.LookPath("dialog"); err == nil {
			currentUIMode = UIModeTUI
		} else {
			currentUIMode = UIModeCLI
		}
		return
	}

	display := os.Getenv("DISPLAY")
	wayland := os.Getenv("WAYLAND_DISPLAY")
	if display != "" || wayland != "" {
		if _, err := exec.LookPath("kdialog"); err == nil {
			currentUIMode = UIModeGUI
			return
		}
	}

	if _, err := exec.LookPath("dialog"); err == nil {
		currentUIMode = UIModeTUI
	} else {
		currentUIMode = UIModeCLI
	}
}

// -----------------------------------------------------------------------------
// UI Abstraction Methods
// -----------------------------------------------------------------------------

func kdialogCmd(args ...string) *exec.Cmd {
	fullArgs := append([]string{"--desktopfile", "dag.desktop"}, args...)
	return exec.Command("kdialog", fullArgs...)
}

func uiMsg(title, msg string) {
	switch currentUIMode {
	case UIModeGUI:
		_ = kdialogCmd("--title", title, "--msgbox", msg).Run()
	case UIModeTUI:
		_ = exec.Command("dialog", "--title", title, "--msgbox", msg, "12", "65").Run()
	default:
		fmt.Printf("\n=== %s ===\n%s\n", title, msg)
	}
}

func uiError(title, msg string) {
	switch currentUIMode {
	case UIModeGUI:
		_ = kdialogCmd("--title", title, "--error", msg).Run()
	case UIModeTUI:
		_ = exec.Command("dialog", "--title", "Error: "+title, "--msgbox", msg, "10", "65").Run()
	default:
		fmt.Printf("\n[ERROR] %s: %s\n", title, msg)
	}
}

func uiYesNo(title, msg string) bool {
	switch currentUIMode {
	case UIModeGUI:
		err := kdialogCmd("--title", title, "--yesno", msg).Run()
		return err == nil
	case UIModeTUI:
		err := exec.Command("dialog", "--title", title, "--yesno", msg, "10", "65").Run()
		return err == nil
	default:
		fmt.Printf("\n%s (y/N): ", msg)
		var response string
		_, _ = fmt.Scanln(&response)
		response = strings.TrimSpace(strings.ToLower(response))
		return response == "y" || response == "yes"
	}
}

func uiInput(title, prompt, defaultVal string) string {
	switch currentUIMode {
	case UIModeGUI:
		out, err := kdialogCmd("--title", title, "--inputbox", prompt, defaultVal).Output()
		if err != nil {
			return ""
		}
		return strings.TrimSpace(string(out))
	case UIModeTUI:
		cmd := exec.Command("dialog", "--stdout", "--title", title, "--inputbox", prompt, "10", "65", defaultVal)
		out, err := cmd.Output()
		if err != nil {
			return ""
		}
		return strings.TrimSpace(string(out))
	default:
		fmt.Printf("%s [%s]: ", prompt, defaultVal)
		reader := bufio.NewReader(os.Stdin)
		val, _ := reader.ReadString('\n')
		val = strings.TrimSpace(val)
		if val == "" {
			return defaultVal
		}
		return val
	}
}

func uiPassword(title, prompt string) string {
	switch currentUIMode {
	case UIModeGUI:
		out, err := kdialogCmd("--title", title, "--password", prompt).Output()
		if err != nil {
			return ""
		}
		return strings.TrimSpace(string(out))
	case UIModeTUI:
		cmd := exec.Command("dialog", "--stdout", "--title", title, "--passwordbox", prompt, "10", "65")
		out, err := cmd.Output()
		if err != nil {
			return ""
		}
		return strings.TrimSpace(string(out))
	default:
		fmt.Printf("%s: ", prompt)
		reader := bufio.NewReader(os.Stdin)
		val, _ := reader.ReadString('\n')
		return strings.TrimSpace(val)
	}
}

func uiMenu(title, prompt string, items [][2]string) string {
	switch currentUIMode {
	case UIModeGUI:
		args := []string{"--title", title, "--menu", prompt}
		for _, item := range items {
			args = append(args, item[0], item[1])
		}
		cmd := kdialogCmd(args...)
		out, err := cmd.Output()
		if err != nil {
			if exitErr, ok := err.(*exec.ExitError); ok && len(exitErr.Stderr) > 0 {
				if _, lookErr := exec.LookPath("dialog"); lookErr == nil {
					currentUIMode = UIModeTUI
				} else {
					currentUIMode = UIModeCLI
				}
				return uiMenu(title, prompt, items)
			}
			return ""
		}
		return strings.TrimSpace(string(out))
	case UIModeTUI:
		args := []string{"--stdout", "--clear", "--title", title, "--menu", prompt, "22", "75", "12"}
		for _, item := range items {
			args = append(args, item[0], item[1])
		}
		out, err := exec.Command("dialog", args...).Output()
		if err != nil {
			return ""
		}
		return strings.TrimSpace(string(out))
	default:
		fmt.Printf("\n=== %s ===\n%s\n", title, prompt)
		for i, item := range items {
			fmt.Printf(" [%d] %s - %s\n", i+1, item[0], item[1])
		}
		fmt.Print("Choose option: ")
		var choice int
		_, _ = fmt.Scanln(&choice)
		if choice >= 1 && choice <= len(items) {
			return items[choice-1][0]
		}
		return ""
	}
}

// -----------------------------------------------------------------------------
// Progress Bar Controller
// -----------------------------------------------------------------------------

type ProgressController struct {
	svc string
	obj string
}

func startProgress(title, label string) *ProgressController {
	if currentUIMode != UIModeGUI {
		fmt.Printf("\n==> %s: %s\n", title, label)
		return nil
	}

	out, err := kdialogCmd("--title", title, "--progressbar", label, "100").Output()
	if err != nil {
		return nil
	}

	parts := strings.Fields(string(out))
	if len(parts) >= 2 {
		return &ProgressController{svc: parts[0], obj: parts[1]}
	}
	return nil
}

func (p *ProgressController) update(percent int, label string) {
	if p == nil || p.svc == "" {
		return
	}
	_ = exec.Command("busctl", "--user", "set-property", p.svc, p.obj, "org.kde.kdialog.ProgressDialog", "value", "i", strconv.Itoa(percent)).Run()
	_ = exec.Command("busctl", "--user", "call", p.svc, p.obj, "org.kde.kdialog.ProgressDialog", "setLabelText", "s", label).Run()
}

func (p *ProgressController) close() {
	if p == nil || p.svc == "" {
		return
	}
	_ = exec.Command("busctl", "--user", "call", p.svc, p.obj, "org.kde.kdialog.ProgressDialog", "close").Run()
}

// -----------------------------------------------------------------------------
// Streaming Downloader with Live Progress Tracking
// -----------------------------------------------------------------------------

func downloadWithProgress(url, dest, title, label string) error {
	destDir := filepath.Dir(dest)
	_ = os.MkdirAll(destDir, 0755)
	if _, err := os.Stat(destDir); os.IsNotExist(err) {
		_ = exec.Command("sudo", "-n", "mkdir", "-p", destDir).Run()
		_ = exec.Command("sudo", "-n", "chmod", "1777", destDir).Run()
	}

	// Try creating temporary file inside the target directory first for atomic same-filesystem rename
	tmpDest := filepath.Join(destDir, fmt.Sprintf(".dag_%d_%s.part", os.Getpid(), filepath.Base(dest)))
	out, err := os.OpenFile(tmpDest, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0755)
	if err != nil {
		tmpDest = filepath.Join(os.TempDir(), fmt.Sprintf("dag_%d_%s.tmp", os.Getpid(), filepath.Base(dest)))
		out, err = os.OpenFile(tmpDest, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0755)
		if err != nil {
			return fmt.Errorf("unable to create temporary file: %w", err)
		}
	}

	resp, err := http.Get(url)
	if err != nil {
		out.Close()
		_ = os.Remove(tmpDest)
		return fmt.Errorf("network connection error: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		out.Close()
		_ = os.Remove(tmpDest)
		return fmt.Errorf("server returned HTTP %d", resp.StatusCode)
	}

	totalBytes := resp.ContentLength
	defer func() {
		out.Close()
		_ = os.Remove(tmpDest)
	}()

	progress := startProgress(title, label)
	defer progress.close()

	buf := make([]byte, 64*1024)
	var downloaded int64
	lastUpdate := time.Now()

	for {
		n, rErr := resp.Body.Read(buf)
		if n > 0 {
			if _, wErr := out.Write(buf[:n]); wErr != nil {
				return fmt.Errorf("write error: %w", wErr)
			}
			downloaded += int64(n)

			if time.Since(lastUpdate) > 200*time.Millisecond {
				lastUpdate = time.Now()
				curMB := downloaded / (1024 * 1024)
				if totalBytes > 0 {
					pct := int(downloaded * 100 / totalBytes)
					totMB := totalBytes / (1024 * 1024)
					msg := fmt.Sprintf("%s (%d MB / %d MB - %d%%)", label, curMB, totMB, pct)
					progress.update(pct, msg)
				} else {
					msg := fmt.Sprintf("%s (%d MB downloaded)", label, curMB)
					progress.update(50, msg)
				}
			}
		}
		if rErr != nil {
			if rErr == io.EOF {
				break
			}
			return fmt.Errorf("read error: %w", rErr)
		}
	}

	progress.update(100, label+" (Complete)")
	out.Close()

	if err := os.Rename(tmpDest, dest); err != nil {
		copySuccess := false
		if srcF, oErr := os.Open(tmpDest); oErr == nil {
			if dstF, cErr := os.OpenFile(dest, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0755); cErr == nil {
				if _, cpErr := io.Copy(dstF, srcF); cpErr == nil {
					copySuccess = true
				}
				dstF.Close()
			}
			srcF.Close()
		}
		if !copySuccess {
			if mvErr := exec.Command("mv", "-f", tmpDest, dest).Run(); mvErr != nil {
				cmd := exec.Command("sudo", "-n", "mv", "-f", tmpDest, dest)
				if sErr := cmd.Run(); sErr != nil {
					return fmt.Errorf("failed to save file to %s: %w", dest, sErr)
				}
			}
		}
	}
	_ = os.Chmod(dest, 0755)
	_ = exec.Command("sudo", "-n", "chmod", "755", dest).Run()

	return nil
}

// -----------------------------------------------------------------------------
// AppImage Management & AppCenter Integration
// -----------------------------------------------------------------------------

type AppImageMeta struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Filename    string `json:"filename"`
	Version     string `json:"version"`
	Size        string `json:"size"`
	Description string `json:"description"`
	Category    string `json:"category"`
	Icon        string `json:"icon"`
	Exec        string `json:"exec"`
}

func fetchAppCatalog(repoURL string) ([]AppImageMeta, error) {
	if !strings.HasSuffix(repoURL, "/") {
		repoURL += "/"
	}

	client := &http.Client{Timeout: 6 * time.Second}

	// 1. Try loading structured apps.json
	resp, err := client.Get(repoURL + "apps.json")
	if err == nil && resp.StatusCode == http.StatusOK {
		defer resp.Body.Close()
		var catalog []AppImageMeta
		if decodeErr := json.NewDecoder(resp.Body).Decode(&catalog); decodeErr == nil && len(catalog) > 0 {
			return catalog, nil
		}
	} else if resp != nil {
		resp.Body.Close()
	}

	// 2. Fallback to HTML/text directory listing
	rawFiles, err := fetchAvailableAppImages(repoURL)
	if err != nil {
		return nil, err
	}

	var catalog []AppImageMeta
	for _, file := range rawFiles {
		clean := strings.TrimSuffix(file, ".AppImage")
		clean = strings.TrimSuffix(clean, "-x86_64")
		parts := strings.Split(clean, "-")
		name := parts[0]
		if len(parts) > 1 && !regexp.MustCompile(`^[0-9]`).MatchString(parts[1]) {
			name += " " + parts[1]
		}
		id := strings.ToLower(strings.ReplaceAll(name, " ", "-"))

		catalog = append(catalog, AppImageMeta{
			ID:          id,
			Name:        name,
			Filename:    file,
			Category:    "Application",
			Description: fmt.Sprintf("%s Application", name),
			Icon:        "icons/" + id + ".png",
		})
	}
	return catalog, nil
}

func fetchAvailableAppImages(repoURL string) ([]string, error) {
	client := &http.Client{Timeout: 6 * time.Second}
	resp, err := client.Get(repoURL)
	if err != nil {
		return []string{"Google-Chrome.AppImage", "Firefox.AppImage"}, nil
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return []string{"Google-Chrome.AppImage", "Firefox.AppImage"}, nil
	}

	seen := make(map[string]bool)
	var list []string

	// Parse line-by-line for simplified plain-text catalog response
	scanner := bufio.NewScanner(strings.NewReader(string(body)))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		if strings.HasSuffix(strings.ToLower(line), ".appimage") && !strings.ContainsAny(line, "<>\"'") {
			if !seen[line] {
				seen[line] = true
				list = append(list, line)
			}
		}
	}

	// Fallback to regex for HTML directory listings
	if len(list) == 0 {
		re := regexp.MustCompile(`(?i)(?:href=["']?)?([a-zA-Z0-9_\-\.]+\.AppImage)`)
		matches := re.FindAllStringSubmatch(string(body), -1)
		for _, m := range matches {
			if len(m) > 1 && !seen[m[1]] {
				seen[m[1]] = true
				list = append(list, m[1])
			}
		}
	}

	if len(list) == 0 {
		list = []string{"Google-Chrome.AppImage", "Firefox.AppImage"}
	}
	return list, nil
}

func downloadAppIcon(repoURL, iconRelPath, iconName string) {
	if iconName == "" {
		return
	}
	home := os.Getenv("HOME")
	userIconDir := filepath.Join(home, ".local", "share", "icons", "hicolor", "256x256", "apps")
	_ = os.MkdirAll(userIconDir, 0755)
	userIconFlat := filepath.Join(home, ".local", "share", "icons")
	_ = os.MkdirAll(userIconFlat, 0755)

	targetIcon := filepath.Join(userIconDir, iconName+".png")
	if _, err := os.Stat(targetIcon); err == nil {
		return
	}

	if iconRelPath == "" {
		iconRelPath = "icons/" + iconName + ".png"
	}
	if !strings.HasSuffix(repoURL, "/") {
		repoURL += "/"
	}
	iconURL := repoURL + strings.TrimPrefix(iconRelPath, "/")

	client := &http.Client{Timeout: 8 * time.Second}
	resp, err := client.Get(iconURL)
	if err != nil || resp.StatusCode != http.StatusOK {
		if resp != nil {
			resp.Body.Close()
		}
		fallbackURL := repoURL + "icons/" + iconName + ".png"
		resp, err = client.Get(fallbackURL)
		if err != nil || resp.StatusCode != http.StatusOK {
			if resp != nil {
				resp.Body.Close()
			}
			return
		}
	}
	defer resp.Body.Close()

	out, err := os.Create(targetIcon)
	if err != nil {
		return
	}
	_, _ = io.Copy(out, resp.Body)
	_ = out.Close()

	// Mirror icon to flat ~/.local/share/icons and system pixmaps/appimages
	_ = exec.Command("cp", "-f", targetIcon, filepath.Join(userIconFlat, iconName+".png")).Run()
	_ = exec.Command("sudo", "-n", "mkdir", "-p", "/opt/appimages/icons").Run()
	_ = exec.Command("sudo", "-n", "cp", "-f", targetIcon, filepath.Join("/opt/appimages/icons", iconName+".png")).Run()
	_ = exec.Command("sudo", "-n", "cp", "-f", targetIcon, filepath.Join("/usr/share/pixmaps", iconName+".png")).Run()
}

func isAppInstalled(meta AppImageMeta) (bool, string) {
	home := os.Getenv("HOME")
	candidates := []string{
		filepath.Join("/opt/appimages", meta.Filename),
		filepath.Join("/opt/appimages", meta.Name+".AppImage"),
		filepath.Join(home, "Applications", meta.Filename),
		filepath.Join(home, "Applications", meta.Name+".AppImage"),
	}
	if meta.ID != "" {
		candidates = append(candidates,
			filepath.Join("/opt/appimages", meta.ID+".AppImage"),
			filepath.Join(home, "Applications", meta.ID+".AppImage"),
		)
	}
	for _, p := range candidates {
		if _, err := os.Stat(p); err == nil {
			return true, p
		}
	}
	return false, ""
}

func setupDesktopIntegration(meta AppImageMeta, appPath string) {
	home := os.Getenv("HOME")
	desktopDir := filepath.Join(home, "Desktop")
	appsDir := filepath.Join(home, ".local", "share", "applications")
	iconsDir := filepath.Join(home, ".local", "share", "icons")

	_ = os.MkdirAll(desktopDir, 0755)
	_ = os.MkdirAll(appsDir, 0755)
	_ = os.MkdirAll(iconsDir, 0755)

	cleanName := meta.Name
	if cleanName == "" {
		cleanName = strings.TrimSuffix(meta.Filename, ".AppImage")
	}
	iconName := meta.ID
	if iconName == "" {
		iconName = strings.ToLower(cleanName)
	}

	desktopFile := cleanName + ".desktop"
	desktopDest := filepath.Join(desktopDir, desktopFile)
	appMenuDest := filepath.Join(appsDir, desktopFile)

	if strings.Contains(strings.ToLower(cleanName), "chrome") {
		_ = os.Remove(filepath.Join(desktopDir, "Get-Chrome.desktop"))
	}
	if strings.Contains(strings.ToLower(cleanName), "office") {
		_ = os.Remove(filepath.Join(desktopDir, "Get-Office.desktop"))
	}

	category := meta.Category
	if category == "" {
		category = "Utility"
	}
	category = strings.ReplaceAll(category, " ", "")

	comment := meta.Description
	if comment == "" {
		comment = fmt.Sprintf("%s Application", cleanName)
	}

	content := fmt.Sprintf(`[Desktop Entry]
Version=1.0
Type=Application
Name=%s
Comment=%s
Exec="%s" %%U
Icon=%s
Terminal=false
Categories=%s;
StartupNotify=true
`, cleanName, comment, appPath, iconName, category)

	_ = os.WriteFile(desktopDest, []byte(content), 0755)
	_ = os.WriteFile(appMenuDest, []byte(content), 0755)

	_ = os.Chmod(desktopDest, 0755)
	_ = exec.Command("gio", "set", desktopDest, "metadata::trusted", "true").Run()

	_ = exec.Command("update-desktop-database", appsDir).Run()
	_ = exec.Command("gtk-update-icon-cache", "-f", iconsDir).Run()
	_ = exec.Command("notify-send", "-i", iconName, AppTitle, fmt.Sprintf("%s installed and configured on Desktop.", cleanName)).Run()
}

func uninstallAppImage(meta AppImageMeta) error {
	installed, path := isAppInstalled(meta)
	if !installed {
		uiError("Uninstall Error", meta.Name+" is not currently installed.")
		return nil
	}

	if !uiYesNo("Confirm Uninstall", fmt.Sprintf("Are you sure you want to remove %s from your system?\n\nTarget: %s", meta.Name, path)) {
		return nil
	}

	home := os.Getenv("HOME")
	desktopDir := filepath.Join(home, "Desktop")
	appsDir := filepath.Join(home, ".local", "share", "applications")

	if err := os.Remove(path); err != nil {
		_ = exec.Command("sudo", "-n", "rm", "-f", path).Run()
	}

	cleanName := meta.Name
	if cleanName == "" {
		cleanName = strings.TrimSuffix(meta.Filename, ".AppImage")
	}
	desktopFile := cleanName + ".desktop"
	_ = os.Remove(filepath.Join(desktopDir, desktopFile))
	_ = os.Remove(filepath.Join(appsDir, desktopFile))

	_ = exec.Command("update-desktop-database", appsDir).Run()
	_ = exec.Command("notify-send", AppTitle, fmt.Sprintf("%s has been uninstalled.", meta.Name)).Run()
	uiMsg("Uninstalled", fmt.Sprintf("%s has been removed from your system.", meta.Name))
	return nil
}

func installAppImage(appName, repoURL string) error {
	targetDir := "/opt/appimages"
	useSudo := false

	if err := exec.Command("sudo", "-n", "mkdir", "-p", targetDir).Run(); err == nil {
		useSudo = true
		_ = exec.Command("sudo", "-n", "chmod", "1777", targetDir).Run()
	} else {
		_ = os.MkdirAll(targetDir, 0755)
	}

	if testFile, err := os.CreateTemp(targetDir, ".dag_test*"); err == nil {
		_ = testFile.Close()
		_ = os.Remove(testFile.Name())
	} else {
		_ = exec.Command("sudo", "-n", "chmod", "1777", targetDir).Run()
		if testFile2, err2 := os.CreateTemp(targetDir, ".dag_test*"); err2 == nil {
			_ = testFile2.Close()
			_ = os.Remove(testFile2.Name())
		} else {
			home, _ := os.UserHomeDir()
			targetDir = filepath.Join(home, "Applications")
			_ = os.MkdirAll(targetDir, 0755)
			useSudo = false
		}
	}

	if !strings.HasSuffix(repoURL, "/") {
		repoURL += "/"
	}

	catalog, _ := fetchAppCatalog(repoURL)
	var targetMeta AppImageMeta
	found := false

	for _, app := range catalog {
		if strings.EqualFold(app.Filename, appName) || strings.EqualFold(app.ID, appName) || strings.EqualFold(app.Name, appName) {
			targetMeta = app
			found = true
			break
		}
	}

	if !found {
		cleanName := strings.TrimSuffix(appName, ".AppImage")
		targetMeta = AppImageMeta{
			ID:          strings.ToLower(cleanName),
			Name:        cleanName,
			Filename:    appName,
			Category:    "Utility",
			Description: cleanName + " Application",
			Icon:        "icons/" + strings.ToLower(cleanName) + ".png",
		}
	}

	finalDest := filepath.Join(targetDir, targetMeta.Filename)
	url := repoURL + targetMeta.Filename

	err := downloadWithProgress(url, finalDest, "Installing "+targetMeta.Name, "Downloading "+targetMeta.Name)
	if err != nil {
		uiError("Download Failed", fmt.Sprintf("Failed to download %s:\n%v", targetMeta.Name, err))
		return err
	}

	_ = os.Chmod(finalDest, 0755)

	if targetMeta.Name != "" && !strings.EqualFold(targetMeta.Filename, targetMeta.Name+".AppImage") {
		aliasDest := filepath.Join(targetDir, targetMeta.Name+".AppImage")
		_ = os.Remove(aliasDest)
		if useSudo {
			_ = exec.Command("sudo", "-n", "ln", "-sf", finalDest, aliasDest).Run()
		} else {
			_ = os.Symlink(finalDest, aliasDest)
		}
	}

	downloadAppIcon(repoURL, targetMeta.Icon, targetMeta.ID)
	setupDesktopIntegration(targetMeta, finalDest)

	if uiYesNo("Installation Complete", fmt.Sprintf("%s has been installed to %s.\n\nDesktop and Application Menu launchers created.\n\nWould you like to launch it now?", targetMeta.Name, finalDest)) {
		cmd := exec.Command(finalDest)
		_ = cmd.Start()
	}

	return nil
}

func handleAppImageMenu(cfg *Config) {
	for {
		catalog, err := fetchAppCatalog(cfg.RepoURL)
		if err != nil || len(catalog) == 0 {
			uiError("Repository Error", "Unable to fetch AppImage catalog from "+cfg.RepoURL)
			return
		}

		var menuItems [][2]string
		for _, app := range catalog {
			installed, _ := isAppInstalled(app)
			var label string
			if installed {
				label = fmt.Sprintf("[Installed] %s (v%s)", app.Name, app.Version)
			} else {
				if app.Size != "" {
					label = fmt.Sprintf("[Available] %s — %s (%s)", app.Name, app.Category, app.Size)
				} else {
					label = fmt.Sprintf("[Available] %s — %s", app.Name, app.Category)
				}
			}
			menuItems = append(menuItems, [2]string{app.Filename, label})
		}
		menuItems = append(menuItems, [2]string{"BACK", "<- Return to Main Menu"})

		chosen := uiMenu("GopiOS AppCenter", fmt.Sprintf("Repository: %s\nSelect an application to manage:", cfg.RepoURL), menuItems)
		if chosen == "" || chosen == "BACK" {
			return
		}

		var selectedApp AppImageMeta
		for _, app := range catalog {
			if app.Filename == chosen {
				selectedApp = app
				break
			}
		}

		installed, installedPath := isAppInstalled(selectedApp)
		if !installed {
			prompt := fmt.Sprintf("Application: %s\nCategory: %s\nVersion: %s\nDownload Size: %s\n\nDescription:\n%s",
				selectedApp.Name, selectedApp.Category, selectedApp.Version, selectedApp.Size, selectedApp.Description)
			action := uiMenu("AppCenter: "+selectedApp.Name, prompt, [][2]string{
				{"install", "Download & Install Application"},
				{"back", "<- Return to AppCenter"},
			})
			if action == "install" {
				_ = installAppImage(selectedApp.Filename, cfg.RepoURL)
			}
		} else {
			prompt := fmt.Sprintf("Application: %s [INSTALLED]\nVersion: %s\nLocation: %s\n\nDescription:\n%s",
				selectedApp.Name, selectedApp.Version, installedPath, selectedApp.Description)
			action := uiMenu("AppCenter: "+selectedApp.Name, prompt, [][2]string{
				{"launch", "Launch Application"},
				{"update", "Update / Reinstall Latest Version"},
				{"uninstall", "Uninstall & Remove from System"},
				{"back", "<- Return to AppCenter"},
			})
			switch action {
			case "launch":
				cmd := exec.Command(installedPath)
				_ = cmd.Start()
				return
			case "update":
				_ = installAppImage(selectedApp.Filename, cfg.RepoURL)
			case "uninstall":
				_ = uninstallAppImage(selectedApp)
			}
		}
	}
}

// -----------------------------------------------------------------------------
// Settings: Repository URL Configuration
// -----------------------------------------------------------------------------

func handleSettings(cfg *Config) {
	for {
		choice := uiMenu("Settings", fmt.Sprintf("Current AppImage Repository URL:\n%s\n\nChoose an option:", cfg.RepoURL), [][2]string{
			{"change", "Change AppImage Download URL"},
			{"reset", "Reset Download URL to Default"},
			{"test", "Test Connection to Repository"},
			{"back", "<- Return to Main Menu"},
		})

		switch choice {
		case "change":
			newURL := uiInput("Change AppImage Repository", "Enter the new URL for AppImage downloads:", cfg.RepoURL)
			if newURL != "" && newURL != cfg.RepoURL {
				if !strings.HasPrefix(newURL, "http://") && !strings.HasPrefix(newURL, "https://") {
					uiError("Invalid URL", "URL must begin with http:// or https://")
					continue
				}
				if !strings.HasSuffix(newURL, "/") {
					newURL += "/"
				}

				// Quick test
				client := &http.Client{Timeout: 5 * time.Second}
				resp, err := client.Get(newURL)
				reachable := (err == nil && resp.StatusCode == http.StatusOK)
				if resp != nil {
					resp.Body.Close()
				}

				if !reachable {
					if !uiYesNo("Connection Warning", "Could not verify connection to the specified URL.\n\nDo you still want to save this repository URL?") {
						continue
					}
				}

				cfg.RepoURL = newURL
				if err := saveConfig(*cfg); err != nil {
					uiError("Save Error", "Failed to save configuration: "+err.Error())
				} else {
					uiMsg("Settings Updated", fmt.Sprintf("AppImage download URL updated to:\n%s", newURL))
				}
			}
		case "reset":
			if uiYesNo("Confirm Reset", fmt.Sprintf("Reset AppImage download URL to default?\n\n%s", DefaultRepoURL)) {
				cfg.RepoURL = DefaultRepoURL
				_ = saveConfig(*cfg)
				uiMsg("Reset Complete", "Repository URL has been reset to default.")
			}
		case "test":
			client := &http.Client{Timeout: 5 * time.Second}
			resp, err := client.Get(cfg.RepoURL)
			if err != nil {
				uiError("Connection Failed", fmt.Sprintf("Could not connect to:\n%s\n\nError: %v", cfg.RepoURL, err))
			} else {
				defer resp.Body.Close()
				apps, _ := fetchAvailableAppImages(cfg.RepoURL)
				uiMsg("Connection Successful", fmt.Sprintf("Connected to repository!\nHTTP Status: %d OK\nAppImages discovered: %d", resp.StatusCode, len(apps)))
			}
		case "back", "":
			return
		}
	}
}

// -----------------------------------------------------------------------------
// Scripts Management
// -----------------------------------------------------------------------------

func handleScriptsMenu() {
	resp, err := http.Get(ScriptsListURL)
	if err != nil {
		uiError("Connection Error", "Unable to reach scripts server: "+err.Error())
		return
	}
	defer resp.Body.Close()

	var scripts []string
	scanner := bufio.NewScanner(resp.Body)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line != "" && line != "N/A" {
			scripts = append(scripts, line)
		}
	}

	if len(scripts) == 0 {
		uiMsg("Scripts", "No community scripts currently available.")
		return
	}

	var menuItems [][2]string
	for _, s := range scripts {
		menuItems = append(menuItems, [2]string{s, "Helper script: " + s})
	}
	menuItems = append(menuItems, [2]string{"BACK", "<- Return to Main Menu"})

	chosen := uiMenu("Download Scripts", "Select a script to download to ~/Desktop/scripts/:", menuItems)
	if chosen == "" || chosen == "BACK" {
		return
	}

	home := os.Getenv("HOME")
	scriptsDir := filepath.Join(home, "Desktop", "scripts")
	_ = os.MkdirAll(scriptsDir, 0755)
	dest := filepath.Join(scriptsDir, chosen)

	if err := downloadWithProgress(ScriptsBaseURL+chosen, dest, "Downloading "+chosen, "Downloading "+chosen); err != nil {
		uiError("Error", "Download failed: "+err.Error())
		return
	}

	_ = os.Chmod(dest, 0755)
	if uiYesNo("Script Ready", fmt.Sprintf("Script saved to %s.\n\nExecute it now in a terminal?", dest)) {
		_ = exec.Command("konsole", "-e", dest).Start()
	}
}

// -----------------------------------------------------------------------------
// GPG Key Generation Wizard
// -----------------------------------------------------------------------------

func handleGPGWizard() {
	if _, err := exec.LookPath("gpg"); err != nil {
		uiError("Dependency Missing", "GPG is not installed. Please run: sudo pacman -S gnupg")
		return
	}

	keyTypeChoice := uiMenu("GPG Key Type", "Select Key Type:", [][2]string{
		{"1", "RSA and RSA (Default, Recommended)"},
		{"2", "DSA and Elgamal"},
		{"3", "ECDSA and ECDH (Modern Elliptic Curves)"},
	})
	if keyTypeChoice == "" {
		return
	}

	keySize := "4096"
	if keyTypeChoice == "1" || keyTypeChoice == "2" {
		keySize = uiInput("GPG Key Size", "Enter key length in bits (2048 - 4096):", "4096")
		if keySize == "" {
			return
		}
	}

	user := os.Getenv("USER")
	name := uiInput("Real Name", "Enter your full name:", user)
	if name == "" {
		return
	}

	email := uiInput("Email Address", "Enter your email address:", user+"@gopios.local")
	if email == "" {
		return
	}

	pass := uiPassword("Passphrase Protection", "Enter a secure passphrase (leave blank for none):")
	if pass != "" {
		confirm := uiPassword("Confirm Passphrase", "Re-type passphrase to confirm:")
		if pass != confirm {
			uiError("Mismatch", "Passphrases did not match.")
			return
		}
	}

	summary := fmt.Sprintf("Generate GPG key with settings?\n\nName: %s\nEmail: %s\nType: %s\nBits: %s\nProtected: %v",
		name, email, keyTypeChoice, keySize, pass != "")
	if !uiYesNo("Confirm Generation", summary) {
		return
	}

	passConfig := "%no-protection"
	if pass != "" {
		passConfig = "Passphrase: " + pass
	}

	batchContent := fmt.Sprintf(`%%echo Generating GPG Key
Key-Type: %s
Key-Length: %s
Subkey-Type: %s
Subkey-Length: %s
Name-Real: %s
Name-Email: %s
Expire-Date: 0
%s
%%commit
%%echo Done
`, keyTypeChoice, keySize, keyTypeChoice, keySize, name, email, passConfig)

	prog := startProgress("Generating GPG Key", "Generating high-entropy key...")
	defer prog.close()

	cmd := exec.Command("gpg", "--batch", "--generate-key")
	cmd.Stdin = strings.NewReader(batchContent)
	err := cmd.Run()

	prog.close()

	if err != nil {
		uiError("Generation Failed", "Failed to generate GPG key: "+err.Error())
		return
	}

	uiMsg("Key Generated", fmt.Sprintf("GPG Key successfully created for %s <%s>!", name, email))

	if uiYesNo("Export Key", "Export your ASCII-armored public key to Desktop?") {
		home := os.Getenv("HOME")
		cleanName := strings.ReplaceAll(name, " ", "_")
		exportPath := filepath.Join(home, "Desktop", cleanName+"_public-key.asc")
		out, err := exec.Command("gpg", "--armor", "--export", email).Output()
		if err == nil {
			_ = os.WriteFile(exportPath, out, 0644)
			uiMsg("Export Success", "Public key saved to:\n"+exportPath)
		}
	}
}

// -----------------------------------------------------------------------------
// System Information
// -----------------------------------------------------------------------------

func getSystemInfoString(cfg Config) string {
	var sb strings.Builder
	sb.WriteString("==========================================\n")
	sb.WriteString(" GopiOS System Information\n")
	sb.WriteString("==========================================\n\n")

	if osRel, err := os.ReadFile("/etc/os-release"); err == nil {
		for _, line := range strings.Split(string(osRel), "\n") {
			if strings.HasPrefix(line, "PRETTY_NAME=") {
				sb.WriteString("• " + strings.Trim(strings.TrimPrefix(line, "PRETTY_NAME="), "\"") + "\n")
			}
		}
	}

	if k, err := exec.Command("uname", "-r").Output(); err == nil {
		sb.WriteString("• Kernel: " + strings.TrimSpace(string(k)) + "\n")
	}

	if h, err := os.Hostname(); err == nil {
		sb.WriteString("• Hostname: " + h + "\n")
	}

	if mem, err := exec.Command("free", "-h").Output(); err == nil {
		for _, line := range strings.Split(string(mem), "\n") {
			if strings.HasPrefix(line, "Mem:") {
				f := strings.Fields(line)
				if len(f) >= 3 {
					sb.WriteString("• Memory: " + f[2] + " / " + f[1] + "\n")
				}
			}
		}
	}

	if df, err := exec.Command("df", "-h", "/").Output(); err == nil {
		lines := strings.Split(string(df), "\n")
		if len(lines) >= 2 {
			f := strings.Fields(lines[1])
			if len(f) >= 5 {
				sb.WriteString("• Disk Usage (/): " + f[2] + " / " + f[1] + " (" + f[4] + " used)\n")
			}
		}
	}

	sb.WriteString("• DAG Version: " + AppVersion + "\n")
	sb.WriteString("• AppImage Repo URL: " + cfg.RepoURL + "\n")
	return sb.String()
}

func handleSystemInfo(cfg Config) {
	uiMsg("System Overview", getSystemInfoString(cfg))
}

// -----------------------------------------------------------------------------
// Developer Tools & Compilers (Nix Integration)
// -----------------------------------------------------------------------------

func initNixEnv() {
	if os.Getenv("NIX_REMOTE") == "" {
		_ = os.Setenv("NIX_REMOTE", "daemon")
	}
	home, _ := os.UserHomeDir()
	if home != "" {
		nixBin := filepath.Join(home, ".nix-profile", "bin")
		defBin := "/nix/var/nix/profiles/default/bin"
		curPath := os.Getenv("PATH")
		if !strings.Contains(":"+curPath+":", ":"+nixBin+":") {
			_ = os.Setenv("PATH", nixBin+":"+defBin+":"+curPath)
		}
	}
}

func appendOrUpdateNixSnippet(filePath, snippet string) {
	marker := "# Nix profile PATH"
	if data, err := os.ReadFile(filePath); err == nil {
		content := string(data)
		if idx := strings.Index(content, marker); idx != -1 {
			before := content[:idx]
			_ = os.WriteFile(filePath, []byte(strings.TrimRight(before, "\n")+"\n"+snippet), 0644)
			return
		}
		newContent := strings.TrimRight(content, "\n") + "\n" + snippet
		_ = os.WriteFile(filePath, []byte(newContent), 0644)
	} else if os.IsNotExist(err) {
		_ = os.WriteFile(filePath, []byte(strings.TrimPrefix(snippet, "\n")), 0644)
	}
}

func fixFileOwnership(filePath, targetUser string) {
	if os.Geteuid() != 0 || targetUser == "" || targetUser == "root" {
		return
	}
	if u, err := user.Lookup(targetUser); err == nil {
		uid, _ := strconv.Atoi(u.Uid)
		gid, _ := strconv.Atoi(u.Gid)
		_ = os.Chown(filePath, uid, gid)
	}
}

func configureUserShells(targetHome, targetUser string) {
	if targetHome == "" {
		return
	}
	nixProfileBin := filepath.Join(targetHome, ".nix-profile", "bin")
	defaultNixBin := "/nix/var/nix/profiles/default/bin"

	// 1. Fish shell integration
	if p, err := exec.LookPath("fish"); err == nil {
		if targetUser != "" && targetUser != os.Getenv("USER") && os.Geteuid() == 0 {
			_ = exec.Command("su", "-", targetUser, "-c", fmt.Sprintf("%s -c 'fish_add_path -m %s %s 2>/dev/null || true'", p, nixProfileBin, defaultNixBin)).Run()
		} else {
			_ = exec.Command(p, "-c", fmt.Sprintf("fish_add_path -m %s %s 2>/dev/null || true", nixProfileBin, defaultNixBin)).Run()
		}
	}

	fishConfDir := filepath.Join(targetHome, ".config", "fish", "conf.d")
	_ = os.MkdirAll(fishConfDir, 0755)
	fixFileOwnership(fishConfDir, targetUser)
	fishConfFile := filepath.Join(fishConfDir, "nix.fish")
	fishSnippet := `# Nix profile PATH and daemon environment (managed by DAG)
set -gx NIX_REMOTE daemon
fish_add_path -m ~/.nix-profile/bin /nix/var/nix/profiles/default/bin 2>/dev/null || true
`
	if data, err := os.ReadFile(fishConfFile); err != nil || !strings.Contains(string(data), ".nix-profile/bin") {
		_ = os.WriteFile(fishConfFile, []byte(fishSnippet), 0644)
		fixFileOwnership(fishConfFile, targetUser)
	}

	fishConfigFile := filepath.Join(targetHome, ".config", "fish", "config.fish")
	fishConfigSnippet := `
# Nix profile PATH (managed by DAG)
set -gx NIX_REMOTE daemon
fish_add_path -m ~/.nix-profile/bin /nix/var/nix/profiles/default/bin 2>/dev/null || true
`
	appendOrUpdateNixSnippet(fishConfigFile, fishConfigSnippet)
	fixFileOwnership(fishConfigFile, targetUser)

	// 2. Bash shell integration (~/.bashrc)
	bashSnippet := `
# Nix profile PATH and daemon environment (managed by DAG)
export NIX_REMOTE=daemon
case ":$PATH:" in
    *":$HOME/.nix-profile/bin:"*) ;;
    *) export PATH="$HOME/.nix-profile/bin:/nix/var/nix/profiles/default/bin:$PATH" ;;
esac
`
	bashRc := filepath.Join(targetHome, ".bashrc")
	appendOrUpdateNixSnippet(bashRc, bashSnippet)
	fixFileOwnership(bashRc, targetUser)

	// 3. Zsh shell integration (~/.zshrc and ~/.zshenv)
	zshSnippet := `
# Nix profile PATH and daemon environment (managed by DAG)
export NIX_REMOTE=daemon
case ":$PATH:" in
    *":$HOME/.nix-profile/bin:"*) ;;
    *) export PATH="$HOME/.nix-profile/bin:/nix/var/nix/profiles/default/bin:$PATH" ;;
esac
`
	zshRc := filepath.Join(targetHome, ".zshrc")
	appendOrUpdateNixSnippet(zshRc, zshSnippet)
	fixFileOwnership(zshRc, targetUser)

	zshEnv := filepath.Join(targetHome, ".zshenv")
	appendOrUpdateNixSnippet(zshEnv, zshSnippet)
	fixFileOwnership(zshEnv, targetUser)
}

func ensureNixProfileInShells() {
	initNixEnv()
	home, _ := os.UserHomeDir()
	curUser := os.Getenv("USER")
	configureUserShells(home, curUser)

	if sudoUser := os.Getenv("SUDO_USER"); sudoUser != "" && sudoUser != "root" && sudoUser != curUser {
		sudoHome := filepath.Join("/home", sudoUser)
		if _, err := os.Stat(sudoHome); err == nil {
			configureUserShells(sudoHome, sudoUser)
		}
	}
	ensureSystemNixShells()
}

func ensureSystemNixShells() {
	if os.Geteuid() != 0 {
		return
	}
	_ = os.MkdirAll("/etc/fish/conf.d", 0755)
	fishSysSnippet := `# Nix profile PATH and daemon environment (system-wide GopiOS / DAG)
set -gx NIX_REMOTE daemon
fish_add_path -m ~/.nix-profile/bin /nix/var/nix/profiles/default/bin 2>/dev/null || true
`
	_ = os.WriteFile("/etc/fish/conf.d/nix.fish", []byte(fishSysSnippet), 0644)

	shSysSnippet := `
# Nix profile PATH and daemon environment (system-wide GopiOS / DAG)
export NIX_REMOTE=daemon
case ":$PATH:" in
    *":$HOME/.nix-profile/bin:"*) ;;
    *) export PATH="$HOME/.nix-profile/bin:/nix/var/nix/profiles/default/bin:$PATH" ;;
esac
`
	appendOrUpdateNixSnippet("/etc/bash.bashrc", shSysSnippet)
	_ = os.MkdirAll("/etc/zsh", 0755)
	appendOrUpdateNixSnippet("/etc/zsh/zshrc", shSysSnippet)

	_ = os.MkdirAll("/etc/profile.d", 0755)
	profileSnippet := `#!/bin/sh
# Nix profile PATH and daemon environment for all login shells (GopiOS / DAG)
export NIX_REMOTE=daemon
case ":$PATH:" in
    *":$HOME/.nix-profile/bin:"*) ;;
    *) export PATH="$HOME/.nix-profile/bin:/nix/var/nix/profiles/default/bin:$PATH" ;;
esac
`
	_ = os.WriteFile("/etc/profile.d/nix.sh", []byte(profileSnippet), 0755)

	// Ensure /etc/skel is prepared for future users
	_ = os.MkdirAll("/etc/skel/.config/fish/conf.d", 0755)
	_ = os.WriteFile("/etc/skel/.config/fish/conf.d/nix.fish", []byte(fishSysSnippet), 0644)
	appendOrUpdateNixSnippet("/etc/skel/.config/fish/config.fish", "\n# Nix profile PATH (managed by DAG)\nset -gx NIX_REMOTE daemon\nfish_add_path -m ~/.nix-profile/bin /nix/var/nix/profiles/default/bin 2>/dev/null || true\n")
	appendOrUpdateNixSnippet("/etc/skel/.bashrc", shSysSnippet)
	appendOrUpdateNixSnippet("/etc/skel/.zshrc", shSysSnippet)
}

func getDevStatusString() string {
	var sb strings.Builder
	sb.WriteString("==========================================\n")
	sb.WriteString(" GopiOS Developer Toolchains (Nix)\n")
	sb.WriteString("==========================================\n\n")

	nixDaemonActive := false
	if out, err := exec.Command("systemctl", "is-active", "nix-daemon.service").Output(); err == nil {
		if strings.TrimSpace(string(out)) == "active" {
			nixDaemonActive = true
		}
	}
	if nixDaemonActive {
		sb.WriteString("• Nix Daemon: Active & Running\n\n")
	} else {
		sb.WriteString("• Nix Daemon: Inactive / Not Running\n\n")
	}

	sb.WriteString("Installed Toolchains:\n")

	// Go
	if p, err := exec.LookPath("go"); err == nil {
		if out, err := exec.Command(p, "version").Output(); err == nil && len(strings.TrimSpace(string(out))) > 0 {
			sb.WriteString(fmt.Sprintf("  • Go:      %s (%s)\n", strings.TrimSpace(string(out)), p))
		} else {
			sb.WriteString(fmt.Sprintf("  • Go:      Installed at %s\n", p))
		}
	} else {
		sb.WriteString("  • Go:      Not installed in PATH\n")
	}

	// Node.js
	if p, err := exec.LookPath("node"); err == nil {
		if out, err := exec.Command(p, "--version").Output(); err == nil && len(strings.TrimSpace(string(out))) > 0 {
			sb.WriteString(fmt.Sprintf("  • Node.js: %s (%s)\n", strings.TrimSpace(string(out)), p))
		} else {
			sb.WriteString(fmt.Sprintf("  • Node.js: Installed at %s\n", p))
		}
	} else {
		sb.WriteString("  • Node.js: Not installed in PATH\n")
	}

	// Rust
	if p, err := exec.LookPath("rustc"); err == nil {
		if out, err := exec.Command(p, "--version").Output(); err == nil && len(strings.TrimSpace(string(out))) > 0 {
			sb.WriteString(fmt.Sprintf("  • Rustc:   %s (%s)\n", strings.TrimSpace(string(out)), p))
		} else {
			sb.WriteString("  • Rustc:   Installed but toolchain unconfigured\n")
		}
	} else {
		sb.WriteString("  • Rustc:   Not installed in PATH\n")
	}

	if p, err := exec.LookPath("cargo"); err == nil {
		if out, err := exec.Command(p, "--version").Output(); err == nil && len(strings.TrimSpace(string(out))) > 0 {
			sb.WriteString(fmt.Sprintf("  • Cargo:   %s (%s)\n", strings.TrimSpace(string(out)), p))
		}
	}

	// uv (Python)
	if p, err := exec.LookPath("uv"); err == nil {
		if out, err := exec.Command(p, "--version").Output(); err == nil {
			sb.WriteString(fmt.Sprintf("  • uv:      %s (Python manager)\n", strings.TrimSpace(string(out))))
		}
	}

	sb.WriteString("\nNix User Profile Packages:\n")
	if out, err := exec.Command("nix", "profile", "list").Output(); err == nil && len(strings.TrimSpace(string(out))) > 0 {
		sb.WriteString(string(out))
	} else {
		sb.WriteString("  (No packages currently installed in user Nix profile)\n")
	}

	return sb.String()
}

func getNixFlakeRefs(target string) []string {
	switch strings.ToLower(target) {
	case "go":
		return []string{"nixpkgs#go"}
	case "node", "nodejs":
		return []string{"nixpkgs#nodejs"}
	case "rust":
		return []string{"nixpkgs#rustc", "nixpkgs#cargo"}
	case "all", "":
		return []string{"nixpkgs#go", "nixpkgs#nodejs", "nixpkgs#rustc", "nixpkgs#cargo"}
	default:
		if strings.Contains(target, "#") {
			return []string{target}
		}
		return []string{"nixpkgs#" + target}
	}
}

func runInTerminalOrDirect(title, cmdStr string) error {
	for _, term := range []string{"konsole", "kitty", "ghostty", "xterm"} {
		if p, err := exec.LookPath(term); err == nil {
			switch term {
			case "konsole":
				return exec.Command(p, "-p", "tabtitle="+title, "-e", "bash", "-c", cmdStr).Start()
			case "kitty":
				return exec.Command(p, "--title", title, "bash", "-c", cmdStr).Start()
			case "ghostty":
				return exec.Command(p, "--title="+title, "-e", "bash", "-c", cmdStr).Start()
			default:
				return exec.Command(p, "-title", title, "-e", "bash", "-c", cmdStr).Start()
			}
		}
	}
	cmd := exec.Command("bash", "-c", cmdStr)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

func handleDevCLI(subAction, target string) {
	currentUIMode = UIModeCLI
	initNixEnv()
	switch strings.ToLower(subAction) {
	case "status":
		fmt.Print(getDevStatusString())
	case "install", "add", "get":
		if target == "" {
			target = "all"
		}
		pkgs := getNixFlakeRefs(target)
		fmt.Printf("==> Installing toolchain(s) via Nix profile: %s\n", strings.Join(pkgs, ", "))
		args := append([]string{"profile", "add"}, pkgs...)
		cmd := exec.Command("nix", args...)
		cmd.Stdin = os.Stdin
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		if err := cmd.Run(); err != nil {
			fmt.Fprintf(os.Stderr, "Error installing packages: %v\n", err)
			os.Exit(1)
		}
		ensureNixProfileInShells()
		fmt.Println("==> Toolchain installation complete!")
		fmt.Println("    Binaries in ~/.nix-profile/bin are now available in fish, zsh, and bash.")
		fmt.Println("    In fish: active immediately (configured via fish_add_path).")
		fmt.Println("    In bash/zsh: active in new terminals, or run: export PATH=\"$HOME/.nix-profile/bin:$PATH\"")
	case "sync-shells":
		ensureNixProfileInShells()
		fmt.Println("==> Synchronized ~/.nix-profile/bin to fish, zsh, and bash PATH.")
	case "update", "upgrade":
		fmt.Println("==> Updating all Nix profile toolchains...")
		cmd := exec.Command("nix", "profile", "upgrade", ".*")
		cmd.Stdin = os.Stdin
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		if err := cmd.Run(); err != nil {
			fmt.Fprintf(os.Stderr, "Error updating Nix profile: %v\n", err)
			os.Exit(1)
		}
		fmt.Println("==> Nix profile packages successfully updated!")
	case "clean", "gc":
		fmt.Println("==> Collecting old Nix generations and garbage...")
		_ = exec.Command("nix-collect-garbage", "-d").Run()
		fmt.Println("==> Optimizing Nix store...")
		_ = exec.Command("nix", "store", "optimise").Run()
		fmt.Println("==> Nix store cleaned and optimized!")
	case "shell":
		if target == "" {
			target = "all"
		}
		pkgs := getNixFlakeRefs(target)
		fmt.Printf("==> Launching ephemeral Nix shell with: %s...\n", strings.Join(pkgs, " "))
		args := append([]string{"shell"}, pkgs...)
		cmd := exec.Command("nix", args...)
		cmd.Stdin = os.Stdin
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		_ = cmd.Run()
	case "all", "go", "node", "nodejs", "rust":
		handleDevCLI("install", subAction)
	case "help", "-h", "--help":
		printDevHelp()
	case "":
		fmt.Print(getDevStatusString())
		printDevHelp()
	default:
		fmt.Printf("Unknown dev subcommand '%s'. See 'gopi dev help'.\n", subAction)
		os.Exit(1)
	}
}

func handleDevMenu() {
	for {
		choice := uiMenu("Developer Tools & Compilers", "Manage developer toolchains, language runtimes, and Nix:", [][2]string{
			{"status", "View Status of Developer Toolchains"},
			{"install-all", "Install All (Go, Node.js, Rust & Cargo)"},
			{"install-go", "Install Go Compiler (nixpkgs#go)"},
			{"install-node", "Install Node.js (nixpkgs#nodejs)"},
			{"install-rust", "Install Rustc & Cargo (nixpkgs#rustc, cargo)"},
			{"update", "Upgrade Installed Nix Toolchains"},
			{"clean", "Clean & Optimize Nix Store (Reclaim Disk Space)"},
			{"guide", "Option A Guide: Ephemeral Nix Shells & Flakes"},
			{"back", "<- Return to Main Menu"},
		})

		switch choice {
		case "status":
			uiMsg("Developer Environment Status", getDevStatusString())
		case "install-all":
			installDevUI("all")
		case "install-go":
			installDevUI("go")
		case "install-node":
			installDevUI("node")
		case "install-rust":
			installDevUI("rust")
		case "update":
			updateDevUI()
		case "clean":
			cleanDevUI()
		case "guide":
			showDevGuideUI()
		case "back", "":
			return
		}
	}
}

func installDevUI(target string) {
	ensureNixProfileInShells()
	pkgs := getNixFlakeRefs(target)
	cmdStr := fmt.Sprintf("echo '==> Installing %s via Nix...'; export NIX_REMOTE=daemon; nix profile add %s; which fish >/dev/null 2>&1 && fish -c 'fish_add_path -m ~/.nix-profile/bin' 2>/dev/null || true; echo ''; echo '==> Installation complete! Binaries are available in fish, zsh, and bash.'; echo '==> Press Enter to close.'; read x", target, strings.Join(pkgs, " "))
	if currentUIMode == UIModeGUI {
		_ = runInTerminalOrDirect("Nix Developer Setup", cmdStr)
	} else {
		handleDevCLI("get", target)
	}
}

func updateDevUI() {
	cmdStr := "echo '==> Updating Nix profile packages...'; nix profile upgrade '.*'; echo ''; echo '==> Update complete! Press Enter to close.'; read x"
	if currentUIMode == UIModeGUI {
		_ = runInTerminalOrDirect("Update Nix Toolchains", cmdStr)
	} else {
		handleDevCLI("update", "")
	}
}

func cleanDevUI() {
	cmdStr := "echo '==> Collecting garbage & optimizing store...'; nix-collect-garbage -d; nix store optimise; echo ''; echo '==> Complete! Press Enter to close.'; read x"
	if currentUIMode == UIModeGUI {
		_ = runInTerminalOrDirect("Clean Nix Store", cmdStr)
	} else {
		handleDevCLI("clean", "")
	}
}

func showDevGuideUI() {
	msg := `Ephemeral Development Environments (Option A):

Instead of installing compilers permanently, launch temporary environments:

1. Quick Ad-Hoc Shell:
   dag dev shell go
   dag dev shell node
   dag dev shell rust
   dag dev shell all

2. In Project Repositories (Flakes):
   Add a flake.nix to your project and run:
   nix develop

3. Automatic Shell with direnv:
   echo "use flake" > .envrc && direnv allow

Full documentation available at:
/usr/share/doc/gopios/working-with-compilers-on-gopios.md`
	uiMsg("Developer Guide (Option A)", msg)
}

func printDevHelp() {
	fmt.Println(`GopiOS Developer & Compiler Manager (dag dev)

USAGE:
    dag dev [COMMAND] [TARGET]

COMMANDS:
    status                   Show current status of compilers and Nix daemon
    install [all|go|node|rust] Install compiler toolchains into user profile (Option B)
    update                   Upgrade installed Nix packages to latest revisions
    clean                    Collect garbage and optimize Nix store disk space
    shell [all|go|node|rust] Spin up an ephemeral temporary shell with toolchain (Option A)
    help                     Show this help message

OPTION A (EPHEMERAL DEV SHELLS - Recommended):
    Instead of installing globally, run toolchains on demand:
      dag dev shell go
      dag dev shell node
      dag dev shell rust
      dag dev shell all
    Or via standard Nix commands:
      nix shell nixpkgs#go
      nix shell nixpkgs#nodejs
      nix shell nixpkgs#rustc nixpkgs#cargo

OPTION B (GLOBAL USER PROFILE):
    Install compilers permanently into ~/.nix-profile/bin:
      dag dev install all
      dag dev install go
      dag dev install node
      dag dev install rust

DOCUMENTATION:
    See /usr/share/doc/gopios/working-with-compilers-on-gopios.md`)
}

func printGeneralHelp() {
	fmt.Println(`GopiOS Official System & Package Utility (DAG)

USAGE:
    dag [COMMAND] [ARGS]

COMMANDS:
    install, get, -i <target>   Install a local .deb / .pkg.tar.zst, URL, DAG catalog app, AppImage, or Nix tool
    remove, uninstall, -r <id>  Remove a rootless DAG-installed package
    list, -l [--available]      List installed DAG packages (and available apps from GitHub/R2)
    update [id|--no-self]       Update DAG binary from GitHub Releases and all installed DAG apps
    self-update                 Update only the DAG binary from GitHub Releases (aka-kar/dag)
    dev [subcommand]            Manage developer toolchains (Go, Node.js, Rust via Nix)
    apps                        Manage and download AppImages
    info                        Display system information overview
    help                        Display this help message

EXAMPLES:
    dag -i ./app.deb                     Install a local .deb rootlessly into ~/.local/opt/dag/
    dag install ./claude-desktop.pkg.tar.zst
    dag install https://.../app.deb      Download and install a .deb from a direct URL
    dag install claude-desktop           Install from the GopiOS DAG rolling app catalog
    dag install google-chrome            Install Google Chrome from the DAG catalog
    dag list --available                 List installed & available DAG rolling apps
    dag remove claude-desktop            Uninstall a DAG package cleanly

INTERACTIVE MODES:
    Running 'dag' with no arguments launches the interactive
    KDE graphical interface (or TUI dialog in console environments).

OPTIONS:
    -i, --install <target>   Install a .deb, .pkg.tar.zst, URL, DAG app, or AppImage
    -r, --remove <id>        Uninstall a rootless DAG package
    -l, --list               List installed & available DAG packages
    --cli                    Force console TUI mode
    --dev <command>          Manage developer toolchains
    --version                Display version information`)
}

// -----------------------------------------------------------------------------
// Self-Installer
// -----------------------------------------------------------------------------

func installSelf() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}

	targetBin := "/usr/local/bin/dag"
	desktopTarget := "/usr/share/applications/dag.desktop"
	pixmapTarget := "/usr/share/pixmaps/dag.png"
	iconTarget := "/usr/share/icons/hicolor/48x48/apps/dag.png"

	fmt.Println("==> Installing DAG system-wide...")

	_ = exec.Command("sudo", "-n", "mkdir", "-p", "/usr/local/bin", "/usr/share/applications", "/usr/share/pixmaps", "/usr/share/icons/hicolor/48x48/apps").Run()
	_ = exec.Command("sudo", "-n", "cp", "-f", exe, targetBin).Run()
	_ = exec.Command("sudo", "-n", "chmod", "755", targetBin).Run()

	if iconBytes, err := embeddedAssets.ReadFile("assets/dag.png"); err == nil {
		tmpIcon := "/tmp/dag.png"
		_ = os.WriteFile(tmpIcon, iconBytes, 0644)
		_ = exec.Command("sudo", "-n", "cp", "-f", tmpIcon, pixmapTarget).Run()
		_ = exec.Command("sudo", "-n", "cp", "-f", tmpIcon, iconTarget).Run()
		_ = os.Remove(tmpIcon)
	}

	if desktopBytes, err := embeddedAssets.ReadFile("assets/dag.desktop"); err == nil {
		tmpDesk := "/tmp/dag.desktop"
		_ = os.WriteFile(tmpDesk, desktopBytes, 0644)
		_ = exec.Command("sudo", "-n", "cp", "-f", tmpDesk, desktopTarget).Run()
		_ = os.Remove(tmpDesk)
	}

	_ = exec.Command("sudo", "-n", "update-desktop-database", "/usr/share/applications").Run()
	_ = exec.Command("sudo", "-n", "gtk-update-icon-cache", "-f", "/usr/share/icons/hicolor").Run()

	// Sync into gopios codebase if nearby
	scriptDir, _ := os.Getwd()
	gopiosSrc := filepath.Join(scriptDir, "..", "gopios", "src")
	if _, err := os.Stat(gopiosSrc); err == nil {
		fmt.Println("==> Syncing DAG into GopiOS OS image tree...")
		_ = exec.Command("mkdir", "-p", filepath.Join(gopiosSrc, "usr", "local", "bin"), filepath.Join(gopiosSrc, "usr", "share", "applications"), filepath.Join(gopiosSrc, "usr", "share", "pixmaps"), filepath.Join(gopiosSrc, "usr", "share", "icons", "hicolor", "48x48", "apps")).Run()
		_ = exec.Command("cp", "-f", exe, filepath.Join(gopiosSrc, "usr", "local", "bin", "dag")).Run()
		_ = exec.Command("cp", "-f", filepath.Join(scriptDir, "assets", "dag.desktop"), filepath.Join(gopiosSrc, "usr", "share", "applications", "dag.desktop")).Run()
		_ = exec.Command("cp", "-f", filepath.Join(scriptDir, "assets", "dag.png"), filepath.Join(gopiosSrc, "usr", "share", "pixmaps", "dag.png")).Run()
		_ = exec.Command("cp", "-f", filepath.Join(scriptDir, "assets", "dag.png"), filepath.Join(gopiosSrc, "usr", "share", "icons", "hicolor", "48x48", "apps", "dag.png")).Run()
	}

	fmt.Println("==> DAG successfully installed!")
	fmt.Printf("    Binary:  %s\n", targetBin)
	fmt.Printf("    Launcher: %s\n", desktopTarget)
	return nil
}

// -----------------------------------------------------------------------------
// Entrypoint
// -----------------------------------------------------------------------------

func handleGetCLI(target string) {
	handleInstallTarget(target)
}

func printGetHelp() {
	fmt.Println(`GopiOS Package & App Installer (dag install / dag -i / dag get)

USAGE:
    dag -i <TARGET>
    dag install <TARGET>
    dag get <TARGET>

SUPPORTED TARGETS:
    Local .deb file            dag -i ./app.deb
    Local Arch .pkg.tar.zst    dag -i ./package.pkg.tar.zst
    Direct .deb / .pkg URL     dag install https://example.com/app.deb
    DAG Rolling App Catalog    dag install google-chrome | claude-desktop | brave | zed
    Nix Developer Toolchains   dag get go | node | rust | all | <nixpkgs-pkg>
    Legacy AppImages           dag get OnlyOffice.AppImage

MANAGEMENT:
    dag list                   Show installed rootless DAG packages
    dag list --available       Show installed & available DAG catalog apps
    dag update [id]            Update installed DAG catalog apps
    dag remove <id>            Uninstall a DAG package cleanly`)
}

func main() {
	initNixEnv()
	ensureNixProfileInShells()

	// Support CLI subcommands before standard flag parsing
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "get", "install", "-i":
			if len(os.Args) < 3 {
				printGetHelp()
				return
			}
			handleInstallTarget(os.Args[2])
			return
		case "remove", "uninstall", "-r":
			if len(os.Args) < 3 {
				fmt.Fprintln(os.Stderr, "Usage: dag remove <id>")
				os.Exit(1)
			}
			if err := removeDagPkg(os.Args[2]); err != nil {
				fmt.Fprintf(os.Stderr, "Error: %v\n", err)
				os.Exit(1)
			}
			return
		case "list", "-l":
			showAvail := false
			for _, a := range os.Args[2:] {
				if a == "--available" || a == "-a" || a == "--all" {
					showAvail = true
				}
			}
			listDagPkgsCLI(showAvail)
			return
		case "update", "upgrade":
			target := ""
			skipSelf := false
			for _, a := range os.Args[2:] {
				if a == "--no-self" {
					skipSelf = true
				} else if target == "" {
					target = a
				}
			}
			if err := updateDagPkgsCLI(target, skipSelf); err != nil {
				fmt.Fprintf(os.Stderr, "Error: %v\n", err)
				os.Exit(1)
			}
			return
		case "self-update":
			if err := selfUpdateDag(false); err != nil {
				fmt.Fprintf(os.Stderr, "Error: %v\n", err)
				os.Exit(1)
			}
			return
		case "dev", "compilers", "toolchain":
			subAction := ""
			if len(os.Args) > 2 {
				subAction = os.Args[2]
			}
			target := ""
			if len(os.Args) > 3 {
				target = os.Args[3]
			}
			handleDevCLI(subAction, target)
			return
		case "apps":
			cfg := loadConfig()
			handleAppImageMenu(&cfg)
			return
		case "info", "sysinfo":
			fmt.Print(getSystemInfoString(loadConfig()))
			return
		case "help", "-h", "--help":
			printGeneralHelp()
			return
		}
	}

	var (
		installAppFlag  = flag.String("install", "", "Directly install a .deb, .pkg.tar.zst, URL, DAG app, or AppImage")
		removeAppFlag   = flag.String("remove", "", "Uninstall a rootless DAG package")
		listFlag        = flag.Bool("list", false, "List installed & available DAG packages")
		cliFlag         = flag.Bool("cli", false, "Force command-line / TUI mode")
		installSelfFlag = flag.Bool("install-self", false, "Self-install DAG binary, icon, and desktop launcher to system")
		devFlag         = flag.String("dev", "", "Manage developer toolchains (status, install, update, clean, shell)")
		setRepoFlag     = flag.String("set-repo", "", "Set custom AppImage repository download URL")
		getRepoFlag     = flag.Bool("get-repo", false, "Display current AppImage repository download URL")
		setDebIndexFlag = flag.String("set-deb-index", "", "Set custom dag_package_url.yml URL (e.g. GitHub raw URL)")
		getDebIndexFlag = flag.Bool("get-deb-index", false, "Display current dag_package_url.yml URL")
		versionFlag     = flag.Bool("version", false, "Display DAG version")
	)
	flag.Parse()

	cfg := loadConfig()

	if *versionFlag {
		fmt.Printf("DAG version %s (GopiOS)\n", AppVersion)
		return
	}

	if *devFlag != "" {
		handleDevCLI(*devFlag, "")
		return
	}

	if *getDebIndexFlag {
		fmt.Printf("DAG .deb Index URL: %s\n", resolveDagDebIndexURL(cfg))
		return
	}

	if *setDebIndexFlag != "" {
		newURL := normalizeDebIndexURL(strings.TrimSpace(*setDebIndexFlag))
		if !strings.HasPrefix(newURL, "http://") && !strings.HasPrefix(newURL, "https://") && !strings.HasPrefix(newURL, "file://") {
			fmt.Fprintln(os.Stderr, "Error: URL must begin with http://, https://, or file://")
			os.Exit(1)
		}
		cfg.DebIndexURL = newURL
		if err := saveConfig(cfg); err != nil {
			fmt.Fprintf(os.Stderr, "Error saving config: %v\n", err)
			os.Exit(1)
		}
		fmt.Printf("Successfully updated DAG .deb Index URL to: %s\n", cfg.DebIndexURL)
		return
	}

	if *getRepoFlag {
		fmt.Printf("AppImage Repository URL: %s\n", cfg.RepoURL)
		return
	}

	if *setRepoFlag != "" {
		newURL := strings.TrimSpace(*setRepoFlag)
		if !strings.HasPrefix(newURL, "http://") && !strings.HasPrefix(newURL, "https://") {
			fmt.Fprintln(os.Stderr, "Error: URL must begin with http:// or https://")
			os.Exit(1)
		}
		if !strings.HasSuffix(newURL, "/") {
			newURL += "/"
		}
		cfg.RepoURL = newURL
		if err := saveConfig(cfg); err != nil {
			fmt.Fprintf(os.Stderr, "Error saving config: %v\n", err)
			os.Exit(1)
		}
		fmt.Printf("Successfully updated AppImage Repository URL to: %s\n", cfg.RepoURL)
		return
	}

	if *installSelfFlag {
		if err := installSelf(); err != nil {
			fmt.Fprintf(os.Stderr, "Installation failed: %v\n", err)
			os.Exit(1)
		}
		return
	}

	if *removeAppFlag != "" {
		if err := removeDagPkg(*removeAppFlag); err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			os.Exit(1)
		}
		return
	}

	if *listFlag {
		listDagPkgsCLI(true)
		return
	}

	detectUIMode(*cliFlag)

	if *installAppFlag != "" {
		handleInstallTarget(*installAppFlag)
		return
	}

	// Interactive Main Menu
	for {
		choice := uiMenu(AppTitle, "Welcome to DAG / GopiOS Manager. Please choose an option:", [][2]string{
			{"apps", "AppCenter (Install, Update & Manage AppImages)"},
			{"dev", "Developer Tools & Compilers (Go, Node.js, Rust via Nix)"},
			{"settings", "Settings (AppImage Repository URL)"},
			{"scripts", "Download Community Scripts"},
			{"gpg", "Generate GPG Key Wizard"},
			{"info", "System Information & Status"},
			{"exit", "Exit"},
		})

		switch choice {
		case "apps":
			handleAppImageMenu(&cfg)
		case "dev":
			handleDevMenu()
		case "settings":
			handleSettings(&cfg)
		case "scripts":
			handleScriptsMenu()
		case "gpg":
			handleGPGWizard()
		case "info":
			handleSystemInfo(cfg)
		case "exit", "":
			return
		}
	}
}

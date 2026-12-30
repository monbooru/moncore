// Package desktop is the per-OS side of the -desktop profile.
package desktop

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

type Layout struct {
	ConfigPath string
	ConfigDir  string
	DataDir    string
	LogDir     string
	Portable   bool
}

func Resolve(app, explicitConfig string) (Layout, error) {
	data, err := dataHome(app)
	if err != nil {
		return Layout{}, err
	}
	l := Layout{DataDir: data}
	switch {
	case explicitConfig != "":
		l.ConfigPath = explicitConfig
	default:
		// A file test, never a write attempt, so a read-only install
		// folder is not seeded.
		if !sandboxed() {
			if dir := installDir(); dir != "" {
				// An archive ships the marker and no config, so unpacking a
				// newer one over an install keeps its settings.
				p := filepath.Join(dir, app+".toml")
				if IsFile(p) || IsFile(filepath.Join(dir, app+".portable")) {
					l.ConfigPath, l.Portable = p, true
					l.DataDir = filepath.Join(dir, "data")
				}
			}
		}
		if l.ConfigPath == "" {
			cfgDir, err := os.UserConfigDir()
			if err != nil {
				return Layout{}, fmt.Errorf("locating the config directory: %w", err)
			}
			l.ConfigPath = filepath.Join(cfgDir, app, app+".toml")
		}
	}
	l.ConfigDir = filepath.Dir(l.ConfigPath)
	l.LogDir = filepath.Join(l.DataDir, "logs")
	return l, nil
}

// macOS does not separate data from config, so its data lives under the
// config dir.
func dataHome(app string) (string, error) {
	switch runtime.GOOS {
	case "windows":
		if dir := os.Getenv("LocalAppData"); dir != "" {
			return filepath.Join(dir, app), nil
		}
	case "darwin":
	default:
		if dir := os.Getenv("XDG_DATA_HOME"); dir != "" {
			return filepath.Join(dir, app), nil
		}
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, ".local", "share", app), nil
		}
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("locating the data directory: %w", err)
	}
	return filepath.Join(dir, app, "data"), nil
}

// program is the AppImage itself when run from one: the executable's mount
// is gone once it exits.
func program() string {
	if p := os.Getenv("APPIMAGE"); p != "" {
		return p
	}
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	return exe
}

// installDir is not for bundled tools: ExeDir has to keep pointing
// inside the AppImage mount.
func installDir() string {
	p := program()
	if p == "" {
		return ""
	}
	return filepath.Dir(p)
}

func sandboxed() bool {
	return os.Getenv("FLATPAK_ID") != "" || IsFile("/.flatpak-info")
}

var userDirNames = map[string]string{
	"DESKTOP": "Desktop", "DOCUMENTS": "Documents", "DOWNLOAD": "Downloads",
	"MUSIC": "Music", "PICTURES": "Pictures", "VIDEOS": "Videos",
}

func UserDir(key string) string {
	name := userDirNames[key]
	if name == "" {
		return ""
	}
	if runtime.GOOS == "windows" {
		if home := os.Getenv("USERPROFILE"); home != "" {
			return filepath.Join(home, name)
		}
		return ""
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	if dir := xdgUserDir("XDG_"+key+"_DIR", home); dir != "" {
		return dir
	}
	return filepath.Join(home, name)
}

func xdgUserDir(key, home string) string {
	cfgDir, err := os.UserConfigDir()
	if err != nil {
		return ""
	}
	f, err := os.Open(filepath.Join(cfgDir, "user-dirs.dirs"))
	if err != nil {
		return ""
	}
	defer func() { _ = f.Close() }()
	scan := bufio.NewScanner(f)
	for scan.Scan() {
		line := strings.TrimSpace(scan.Text())
		rest, ok := strings.CutPrefix(line, key+"=")
		if !ok {
			continue
		}
		val := strings.Trim(strings.TrimSpace(rest), `"`)
		val = strings.TrimSpace(strings.Replace(val, "$HOME", home, 1))
		if val == "" {
			continue
		}
		// xdg-user-dirs writes $HOME itself for a disabled folder; that
		// must not stand for it.
		if val = filepath.Clean(val); val != home {
			return val
		}
	}
	return ""
}

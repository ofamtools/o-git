package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"ofam.dev/ochazuke/config"
	"ofam.dev/ochazuke/core"
	"ofam.dev/ochazuke/ui"
)

// Version is the o-git v2 build version.
const Version = "0.2.0-next"

const (
	defaultDiffLines = 20000
	maxDiffBytes     = 2 << 20 // retained hunk bytes per file; counts remain complete
)

var defaultEndpoints = []string{
	"head=HEAD", "worktree=WORKTREE", "index=INDEX", "main={main}", "upstream={upstream}",
	"origin/main=origin/{main}", "{remote}/main={remote}/{main}", "{remote}/branch={remote}/{branch}",
	"merge-base=merge-base({main})", "fork-point=fork-point(origin/{main} | {main})",
}

var defaultPairs = []string{
	"dirty=HEAD..WORKTREE", "upstream={upstream}..HEAD", "main={main}..HEAD",
	"origin/main=origin/{main}..HEAD", "{remote}/main={remote}/{main}..HEAD",
	"{remote}/branch={remote}/{branch}..HEAD", "merge-base=merge-base({main})..HEAD",
	"fork-point=fork-point(origin/{main} | {main})..HEAD",
}

// CompareConfig is copied on the event loop before a pending read starts.
type CompareConfig struct {
	StateDir         string
	Endpoints, Pairs []string
	Main             string
	MainNames        []string
	Collapse         bool
	DefaultPair      string
	StaleAfter       time.Duration
}

func defaultCompareConfig(state string) CompareConfig {
	return CompareConfig{
		StateDir:    state,
		Endpoints:   slices.Clone(defaultEndpoints),
		Pairs:       slices.Clone(defaultPairs),
		MainNames:   []string{"main", "master"},
		Collapse:    true,
		DefaultPair: "dirty",
		StaleAfter:  24 * time.Hour,
	}
}

var defaultSettings = map[string]any{
	"matchMode":              "substring",
	"listRatio":              0.42,
	"stackWidth":             100,
	"diff.context":           3,
	"diff.maxLines":          defaultDiffLines,
	"diff.mode":              "unified",
	"commits.limit":          200,
	"comparison.defaultPair": "dirty",
	"comparison.collapse":    true,
	"comparison.staleHours":  24,
}

// Config holds optional user overrides loaded from ~/.config/o-git.
type Config struct {
	Bindings []core.Binding
	Theme    *ui.Theme
	Settings *config.Settings
	Notes    []string
}

func configDir() string {
	if x := os.Getenv("XDG_CONFIG_HOME"); x != "" {
		return filepath.Join(x, "o-git")
	}
	if home, err := os.UserHomeDir(); err == nil {
		return filepath.Join(home, ".config", "o-git")
	}
	return ""
}

func stateDir() string {
	if x := os.Getenv("XDG_STATE_HOME"); x != "" {
		return filepath.Join(x, "o-git")
	}
	if home, err := os.UserHomeDir(); err == nil {
		return filepath.Join(home, ".local", "state", "o-git")
	}
	return ""
}

func loadConfig(dir string) (Config, *config.Settings) {
	var cfg Config
	read := func(name string) []byte {
		if dir == "" {
			return nil
		}
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			cfg.Notes = append(cfg.Notes, name+": "+err.Error())
		}
		return data
	}
	if data := read("bindings.json"); data != nil {
		if bs, err := config.LoadBindings(data); err != nil {
			cfg.Notes = append(cfg.Notes, err.Error())
		} else {
			cfg.Bindings = bs
		}
	}
	if data := read("themes.json"); data != nil {
		if th, err := config.LoadTheme(data, ui.DefaultDarkTheme()); err != nil {
			cfg.Notes = append(cfg.Notes, err.Error())
		} else {
			cfg.Theme = &th
		}
	}
	set, err := config.LoadSettings(read("settings.json"), defaultSettings)
	if err != nil {
		cfg.Notes = append(cfg.Notes, err.Error())
		set, _ = config.LoadSettings(nil, defaultSettings)
	}
	cfg.Settings = set
	return cfg, set
}

// --- pure formatting helpers --------------------------------------------------

func syncText(upstream string, gone bool, ahead, behind int) string {
	switch {
	case upstream == "":
		return "-"
	case gone:
		return "gone"
	case ahead == 0 && behind == 0:
		return "="
	}
	var parts []string
	if ahead > 0 {
		parts = append(parts, fmt.Sprintf("↑%d", ahead))
	}
	if behind > 0 {
		parts = append(parts, fmt.Sprintf("↓%d", behind))
	}
	return strings.Join(parts, " ")
}

func changesText(s TreeStatus) string {
	var parts []string
	for _, p := range []struct {
		mark string
		n    int
	}{{"+", s.Staged}, {"~", s.Unstaged}, {"?", s.Untracked}, {"!", s.Conflicts}} {
		if p.n > 0 {
			parts = append(parts, fmt.Sprintf("%s%d", p.mark, p.n))
		}
	}
	if len(parts) == 0 {
		return "clean"
	}
	return strings.Join(parts, " ")
}

func branchText(s TreeStatus) string {
	switch {
	case s.Detached:
		return "(detached " + shortSHA(s.Head) + ")"
	case s.Branch == "":
		return "-"
	}
	return s.Branch
}

func shortSHA(sha string) string { return sha[:min(len(sha), 7)] }

func worktreeState(w WorktreeRow) string {
	state := w.Status
	if w.Status == "dirty" {
		state = fmt.Sprintf("dirty %d", w.Changes)
	}
	if w.Locked != "" {
		state += " locked"
	}
	if w.Main {
		state += " main"
	}
	return state
}

func age(now time.Time, unix int64) string {
	if unix == 0 {
		return ""
	}
	d := now.Sub(time.Unix(unix, 0))
	switch {
	case d < time.Minute:
		return "now"
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d/time.Minute))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh", int(d/time.Hour))
	case d < 14*24*time.Hour:
		return fmt.Sprintf("%dd", int(d/(24*time.Hour)))
	case d < 60*24*time.Hour:
		return fmt.Sprintf("%dw", int(d/(7*24*time.Hour)))
	case d < 365*24*time.Hour:
		return fmt.Sprintf("%dmo", int(d/(30*24*time.Hour)))
	}
	return fmt.Sprintf("%dy", int(d/(365*24*time.Hour)))
}

func counted(n int, singular string) string {
	if n == 1 {
		return "1 " + singular
	}
	return fmt.Sprintf("%d %ss", n, singular)
}

func repositoryPath(root, path string) (string, error) {
	if path == "" {
		return "", nil
	}
	if strings.ContainsRune(path, 0) {
		return "", fmt.Errorf("file path contains NUL")
	}
	if filepath.IsAbs(path) {
		var err error
		path, err = filepath.Rel(root, path)
		if err != nil {
			return "", err
		}
	}
	path = filepath.Clean(path)
	if path == ".." || strings.HasPrefix(path, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("file path must be inside repository %s", root)
	}
	return path, nil
}

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"ofam.dev/ochazuke/cli"
	"ofam.dev/ochazuke/core"
	"ofam.dev/ochazuke/widgets/diff"
	"ofam.dev/ochazuke/widgets/table"
	"ofam.dev/oden"
)

func buildApp(args []string, opts ...oden.Option) *oden.App {
	cfg, _ := loadConfig(configDir())
	info := cli.AppInfo{
		Name:    "o-git",
		Version: Version,
		Summary: "Git working tree, commits, branches, and comparisons on Ochazuke v2",
		Modes:   func() []core.Mode { return modes },
		Bindings: func() []core.Binding {
			return defaultBindings()
		},
		Specs: func() []core.CommandSpec { return commandSpecs() },
		ExportConfig: func(jsonl bool) ([]byte, error) {
			if jsonl {
				var sb strings.Builder
				for k, v := range defaultSettings {
					b, err := json.Marshal(map[string]any{"key": k, "value": v})
					if err != nil {
						return nil, err
					}
					sb.Write(b)
					sb.WriteByte('\n')
				}
				return []byte(sb.String()), nil
			}
			return json.MarshalIndent(defaultSettings, "", "  ")
		},
		RunTUI: func(ctx context.Context, rootArgs []string) error {
			repoWord := ""
			for i := 0; i < len(rootArgs); i++ {
				if rootArgs[i] == "--repo" && i+1 < len(rootArgs) {
					i++
					repoWord = rootArgs[i]
				} else if v, ok := strings.CutPrefix(rootArgs[i], "--repo="); ok {
					repoWord = v
				}
			}
			name, dir, err := resolve(ctx, repoWord)
			if err != nil {
				return err
			}
			env := newEnv(name, dir, cfg)
			sh := newShell(env)
			_, err = tea.NewProgram(sh).Run()
			return err
		},
		RunSmoke:     runSmoke,
		Manifest:     gitManifest(),
		Capabilities: gitCapabilities(),
		Query:        queryGit,
	}

	app := cli.NewApp(info, args, opts...)
	app.Add(
		statusCommand(),
		changesCommand(),
		commitsCommand(),
		branchesCommand(),
		compareCommand(),
		diffCommand(),
		worktreesCommand(),
		stageCommand(),
		unstageCommand(),
		commitCommand(),
	)
	return app
}

var repoParam = oden.Parameter{
	Name:        "repo",
	Short:       "C",
	Type:        "string",
	Description: "Repository path or o-proj name (default: current directory)",
}

func resolveRepoFrom(ctx context.Context, p oden.Parsed) (string, string, error) {
	return resolve(ctx, p.String("repo"))
}

func statusCommand() oden.Command {
	params := []oden.Parameter{repoParam}
	return oden.Command{
		Name:       "status",
		Summary:    "show repository branch, upstream sync, and working tree counts",
		Usage:      "[--repo DIR] [--json]",
		Parameters: params,
		Handle: func(c *oden.Ctx) error {
			p, err := c.Parse(params)
			if err != nil {
				return err
			}
			name, dir, err := resolveRepoFrom(c.Context, p)
			if err != nil {
				return err
			}
			st, err := ReadStatus(c.Context, dir)
			if err != nil {
				return err
			}
			if p.Format() == "json" {
				return c.WriteJSON(map[string]any{
					"repo":   name,
					"path":   dir,
					"status": st,
				})
			}
			rows := [][]string{
				{"repo", name},
				{"path", tilde(dir)},
				{"branch", branchText(st)},
				{"head", shortSHA(st.Head)},
				{"sync", syncText(st.Upstream, st.Gone, st.Ahead, st.Behind)},
				{"changes", changesText(st)},
			}
			return c.WriteTable([]string{"field", "value"}, rows)
		},
	}
}

func changesCommand() oden.Command {
	params := []oden.Parameter{
		repoParam,
		{Name: "pair", Type: "string", Description: "Saved comparison pair name (default: dirty)"},
		{Name: "from", Type: "string", Description: "Left endpoint spec"},
		{Name: "to", Type: "string", Description: "Right endpoint spec"},
	}
	return oden.Command{
		Name:       "changes",
		Aliases:    []string{"change"},
		Summary:    "list changed files in the working tree or between refs",
		Usage:      "[--repo DIR] [--pair NAME | --from REF --to REF] [--json]",
		Parameters: params,
		Handle: func(c *oden.Ctx) error {
			p, err := c.Parse(params)
			if err != nil {
				return err
			}
			_, dir, err := resolveRepoFrom(c.Context, p)
			if err != nil {
				return err
			}
			pairName, from, to := p.String("pair"), p.String("from"), p.String("to")
			if pairName == "" && from == "" && to == "" {
				pairName = "dirty"
			}
			r, err := NewEndpointResolver(c.Context, dir, defaultCompareConfig(stateDir()), time.Now(), &CompareCache{})
			if err != nil {
				return err
			}
			pairs := r.Show(pairName, from, to)
			if len(pairs) == 0 {
				return errors.New("no matching comparison pair")
			}
			cl, err := ReadChanges(c.Context, dir, pairs[0], false)
			if err != nil {
				return err
			}
			if p.Format() == "json" {
				return c.WriteJSON(cl)
			}
			rows := make([][]string, 0, len(cl.Files))
			for _, f := range cl.Files {
				add, rem := changeCountsDisplay(f)
				rows = append(rows, []string{f.Status, changePathDisplay(f), add, rem})
			}
			return c.WriteTable([]string{"status", "path", "added", "removed"}, rows)
		},
	}
}

func commitsCommand() oden.Command {
	listParams := []oden.Parameter{
		repoParam,
		{Name: "pair", Type: "string", Description: "Saved comparison pair name"},
		{Name: "from", Type: "string", Description: "Left endpoint spec"},
		{Name: "to", Type: "string", Description: "Right endpoint spec"},
		{Name: "limit", Short: "n", Type: "int", Default: "50", Description: "Maximum commits to return"},
	}
	showParams := []oden.Parameter{repoParam}
	return oden.Command{
		Name:       "commits",
		Aliases:    []string{"commit-log", "log"},
		Summary:    "list commits on HEAD or across a comparison range (or 'commits show [REF]')",
		Usage:      "[show REF] [--repo DIR] [--pair NAME | --from REF --to REF] [--limit N] [--json]",
		Parameters: listParams,
		Handle: func(c *oden.Ctx) error {
			if len(c.Args) > 0 && c.Args[0] == "show" {
				p, err := oden.ParseFlags(c.Args[1:], showParams)
				if err != nil {
					return err
				}
				_, dir, err := resolveRepoFrom(c.Context, p)
				if err != nil {
					return err
				}
				ref := p.Arg(0, "HEAD")
				cm, err := ReadCommit(c.Context, dir, ref, time.Now())
				if err != nil {
					return err
				}
				if p.Format() == "json" {
					return c.WriteJSON(cm)
				}
				rows := [][]string{
					{"sha", cm.SHA},
					{"author", cm.Author},
					{"age", cm.Age},
					{"subject", cm.Subject},
				}
				return c.WriteTable([]string{"field", "value"}, rows)
			}
			p, err := c.Parse(listParams)
			if err != nil {
				return err
			}
			_, dir, err := resolveRepoFrom(c.Context, p)
			if err != nil {
				return err
			}
			limit := p.Int("limit")
			if limit <= 0 {
				limit = 50
			}
			pairName, from, to := p.String("pair"), p.String("from"), p.String("to")
			now := time.Now()
			var commits []Commit
			if pairName != "" || from != "" || to != "" {
				r, err := NewEndpointResolver(c.Context, dir, defaultCompareConfig(stateDir()), now, &CompareCache{})
				if err != nil {
					return err
				}
				pairs := r.Show(pairName, from, to)
				if len(pairs) == 0 {
					return errors.New("no matching comparison pair")
				}
				cl, err := ReadCommits(c.Context, dir, pairs[0], limit, true, now)
				if err != nil {
					return err
				}
				commits = cl.Commits
			} else {
				commits, err = ReadLog(c.Context, dir, "HEAD", limit, now)
				if err != nil {
					return err
				}
			}
			if p.Format() == "json" {
				return c.WriteJSON(commits)
			}
			rows := make([][]string, 0, len(commits))
			for _, cm := range commits {
				rows = append(rows, []string{cm.ShortSHA, cm.Subject, cm.Author, cm.Age})
			}
			return c.WriteTable([]string{"commit", "subject", "author", "age"}, rows)
		},
	}
}

func branchesCommand() oden.Command {
	listParams := []oden.Parameter{repoParam}
	createParams := []oden.Parameter{
		repoParam,
		{Name: "from", Type: "string", Description: "Base ref (default: HEAD)"},
	}
	deleteParams := []oden.Parameter{
		repoParam,
		{Name: "force", Short: "f", Type: "bool", Description: "Force delete even if unmerged"},
	}
	return oden.Command{
		Name:       "branches",
		Aliases:    []string{"branch"},
		Summary:    "list, checkout, create, and delete local branches",
		Usage:      "[checkout|create|delete ...] [--repo DIR] [--json]",
		Parameters: listParams,
		Handle: func(c *oden.Ctx) error {
			if len(c.Args) > 0 {
				switch c.Args[0] {
				case "checkout", "switch":
					p, err := oden.ParseFlags(c.Args[1:], listParams)
					if err != nil {
						return err
					}
					_, dir, err := resolveRepoFrom(c.Context, p)
					if err != nil {
						return err
					}
					branches, err := ListBranches(c.Context, dir)
					if err != nil {
						return err
					}
					cands := make([]oden.Candidate, 0, len(branches))
					for _, br := range branches {
						cands = append(cands, oden.Candidate{ID: br.Name, Title: br.Name, Subtitle: br.Subject})
					}
					picked, err := c.Resolve(p.Arg(0, ""), cands, "branch")
					if err != nil {
						return err
					}
					if err := SwitchBranch(c.Context, dir, picked.ID); err != nil {
						return err
					}
					if p.Format() == "json" {
						return c.WriteJSON(map[string]string{"branch": picked.ID})
					}
					return c.Printf("switched to %s\n", picked.ID)

				case "create", "new":
					p, err := oden.ParseFlags(c.Args[1:], createParams)
					if err != nil {
						return err
					}
					_, dir, err := resolveRepoFrom(c.Context, p)
					if err != nil {
						return err
					}
					name := p.Arg(0, "")
					if name == "" {
						return errors.New("branch name is required")
					}
					if err := CreateBranch(c.Context, dir, name, p.String("from")); err != nil {
						return err
					}
					if p.Format() == "json" {
						return c.WriteJSON(map[string]string{"branch": name})
					}
					return c.Printf("created branch %s\n", name)

				case "delete", "rm":
					p, err := oden.ParseFlags(c.Args[1:], deleteParams)
					if err != nil {
						return err
					}
					_, dir, err := resolveRepoFrom(c.Context, p)
					if err != nil {
						return err
					}
					branches, err := ListBranches(c.Context, dir)
					if err != nil {
						return err
					}
					cands := make([]oden.Candidate, 0, len(branches))
					for _, br := range branches {
						if !br.Current {
							cands = append(cands, oden.Candidate{ID: br.Name, Title: br.Name, Subtitle: br.Subject})
						}
					}
					picked, err := c.Resolve(p.Arg(0, ""), cands, "branch")
					if err != nil {
						return err
					}
					if err := DeleteBranch(c.Context, dir, picked.ID, p.Bool("force")); err != nil {
						return err
					}
					if p.Format() == "json" {
						return c.WriteJSON(map[string]string{"deleted": picked.ID})
					}
					return c.Printf("deleted branch %s\n", picked.ID)
				}
			}

			p, err := c.Parse(listParams)
			if err != nil {
				return err
			}
			_, dir, err := resolveRepoFrom(c.Context, p)
			if err != nil {
				return err
			}
			branches, err := ListBranches(c.Context, dir)
			if err != nil {
				return err
			}
			if p.Format() == "json" {
				return c.WriteJSON(branches)
			}
			now := time.Now()
			rows := make([][]string, 0, len(branches))
			for _, br := range branches {
				name := br.Name
				if br.Current {
					name = "* " + name
				}
				rows = append(rows, []string{
					name,
					syncText(br.Upstream, br.Gone, br.Ahead, br.Behind),
					age(now, br.Date),
					br.Upstream,
					br.Subject,
				})
			}
			return c.WriteTable([]string{"branch", "sync", "age", "upstream", "subject"}, rows)
		},
	}
}

func compareCommand() oden.Command {
	params := []oden.Parameter{
		repoParam,
		{Name: "pair", Type: "string", Description: "Saved comparison pair name"},
		{Name: "from", Type: "string", Description: "Left endpoint spec"},
		{Name: "to", Type: "string", Description: "Right endpoint spec"},
	}
	return oden.Command{
		Name:       "compare",
		Aliases:    []string{"comparison"},
		Summary:    "list saved comparisons or resolve a custom FROM..TO pair",
		Usage:      "[--repo DIR] [--pair NAME | --from REF --to REF] [--json]",
		Parameters: params,
		Handle: func(c *oden.Ctx) error {
			p, err := c.Parse(params)
			if err != nil {
				return err
			}
			_, dir, err := resolveRepoFrom(c.Context, p)
			if err != nil {
				return err
			}
			r, err := NewEndpointResolver(c.Context, dir, defaultCompareConfig(stateDir()), time.Now(), &CompareCache{})
			if err != nil {
				return err
			}
			pairName, from, to := p.String("pair"), p.String("from"), p.String("to")
			var pairs []Comparison
			if pairName != "" || from != "" || to != "" {
				pairs = r.Show(pairName, from, to)
			} else {
				pairs = r.Pairs()
			}
			if p.Format() == "json" {
				return c.WriteJSON(pairs)
			}
			rows := make([][]string, 0, len(pairs))
			for _, cp := range pairs {
				rows = append(rows, []string{
					cp.Name,
					resolvedRef(cp.From),
					resolvedRef(cp.To),
					strconv.Itoa(cp.Ahead),
					strconv.Itoa(cp.Behind),
					cp.Status,
				})
			}
			return c.WriteTable([]string{"pair", "from", "to", "ahead", "behind", "status"}, rows)
		},
	}
}

func diffCommand() oden.Command {
	params := []oden.Parameter{
		repoParam,
		{Name: "pair", Type: "string", Description: "Saved comparison pair name (default: dirty)"},
		{Name: "from", Type: "string", Description: "Left endpoint spec"},
		{Name: "to", Type: "string", Description: "Right endpoint spec"},
		{Name: "path", Type: "string", Description: "Limit diff to one repository-relative path"},
		{Name: "context", Short: "U", Type: "int", Default: "3", Description: "Unified diff context lines"},
	}
	return oden.Command{
		Name:       "diff",
		Summary:    "show unified or structured JSON diff for a comparison",
		Usage:      "[--repo DIR] [--pair NAME | --from REF --to REF] [--path FILE] [--json]",
		Parameters: params,
		Handle: func(c *oden.Ctx) error {
			p, err := c.Parse(params)
			if err != nil {
				return err
			}
			_, dir, err := resolveRepoFrom(c.Context, p)
			if err != nil {
				return err
			}
			pairName, from, to := p.String("pair"), p.String("from"), p.String("to")
			if pairName == "" && from == "" && to == "" {
				pairName = "dirty"
			}
			r, err := NewEndpointResolver(c.Context, dir, defaultCompareConfig(stateDir()), time.Now(), &CompareCache{})
			if err != nil {
				return err
			}
			pairs := r.Show(pairName, from, to)
			if len(pairs) == 0 {
				return errors.New("no matching comparison pair")
			}
			opt := DiffOptions{
				Path:     p.String("path"),
				Context:  max(0, p.Int("context")),
				MaxLines: defaultDiffLines,
				Plain:    p.Format() != "json",
			}
			d, err := BuildDiff(c.Context, pairs[0], opt)
			if err != nil {
				return err
			}
			if p.Format() == "json" {
				return c.WriteJSON(d)
			}
			_, err = io.WriteString(c.Stdout, d.Unified)
			return err
		},
	}
}

func worktreesCommand() oden.Command {
	params := []oden.Parameter{repoParam}
	return oden.Command{
		Name:       "worktrees",
		Aliases:    []string{"worktree"},
		Summary:    "list worktrees of the repository",
		Usage:      "[--repo DIR] [--json]",
		Parameters: params,
		Handle: func(c *oden.Ctx) error {
			p, err := c.Parse(params)
			if err != nil {
				return err
			}
			_, dir, err := resolveRepoFrom(c.Context, p)
			if err != nil {
				return err
			}
			wts, err := listWorktreeRows(c.Context, dir)
			if err != nil {
				return err
			}
			if p.Format() == "json" {
				return c.WriteJSON(wts)
			}
			rows := make([][]string, 0, len(wts))
			for _, w := range wts {
				br := w.Branch
				if w.Bare {
					br = "(bare)"
				} else if w.Detached {
					br = "(detached " + shortSHA(w.Head) + ")"
				}
				rows = append(rows, []string{br, worktreeState(w), tilde(w.Path), shortSHA(w.Head)})
			}
			return c.WriteTable([]string{"branch", "status", "path", "head"}, rows)
		},
	}
}

func stageCommand() oden.Command {
	params := []oden.Parameter{
		repoParam,
		{Name: "all", Short: "a", Type: "bool", Description: "Stage all changes"},
	}
	return oden.Command{
		Name:       "stage",
		Summary:    "stage paths (or --all) into the git index",
		Usage:      "[PATH...] [--all] [--repo DIR]",
		Parameters: params,
		Handle: func(c *oden.Ctx) error {
			p, err := c.Parse(params)
			if err != nil {
				return err
			}
			_, dir, err := resolveRepoFrom(c.Context, p)
			if err != nil {
				return err
			}
			if p.Bool("all") {
				if err := StageAll(c.Context, dir); err != nil {
					return err
				}
				return c.Printf("staged all changes\n")
			}
			pos := p.Positional()
			if len(pos) == 0 {
				return errors.New("specify one or more paths, or --all")
			}
			for _, path := range pos {
				if err := StagePath(c.Context, dir, path); err != nil {
					return err
				}
			}
			return c.Printf("staged %d path(s)\n", len(pos))
		},
	}
}

func unstageCommand() oden.Command {
	params := []oden.Parameter{
		repoParam,
		{Name: "all", Short: "a", Type: "bool", Description: "Unstage all changes"},
	}
	return oden.Command{
		Name:       "unstage",
		Summary:    "unstage paths (or --all) from the git index",
		Usage:      "[PATH...] [--all] [--repo DIR]",
		Parameters: params,
		Handle: func(c *oden.Ctx) error {
			p, err := c.Parse(params)
			if err != nil {
				return err
			}
			_, dir, err := resolveRepoFrom(c.Context, p)
			if err != nil {
				return err
			}
			if p.Bool("all") {
				if err := UnstageAll(c.Context, dir); err != nil {
					return err
				}
				return c.Printf("unstaged all changes\n")
			}
			pos := p.Positional()
			if len(pos) == 0 {
				return errors.New("specify one or more paths, or --all")
			}
			for _, path := range pos {
				if err := UnstagePath(c.Context, dir, path); err != nil {
					return err
				}
			}
			return c.Printf("unstaged %d path(s)\n", len(pos))
		},
	}
}

func commitCommand() oden.Command {
	params := []oden.Parameter{
		repoParam,
		{Name: "message", Short: "m", Type: "string", Required: true, Description: "Commit message"},
	}
	return oden.Command{
		Name:       "commit",
		Summary:    "commit staged changes",
		Usage:      "-m MESSAGE [--repo DIR]",
		Parameters: params,
		Handle: func(c *oden.Ctx) error {
			p, err := c.Parse(params)
			if err != nil {
				return err
			}
			_, dir, err := resolveRepoFrom(c.Context, p)
			if err != nil {
				return err
			}
			out, err := CommitChanges(c.Context, dir, p.String("message"))
			if err != nil {
				return err
			}
			if p.Format() == "json" {
				return c.WriteJSON(map[string]string{"output": out})
			}
			return c.Printf("%s\n", out)
		},
	}
}

// --- headless smoke test (purely on a temporary git repo) ---------------------

var ansiRe = regexp.MustCompile(`\x1b\[[0-9;:?]*[A-Za-z]|\x1b\][^\a\x1b]*(\a|\x1b\\)`)

func plain(s string) string { return ansiRe.ReplaceAllString(s, "") }

func maxLineW(s string) int {
	w := 0
	for _, l := range strings.Split(s, "\n") {
		w = max(w, textW(l))
	}
	return w
}

func smokeGit(dir string, args ...string) error {
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(gitEnv(),
		"GIT_CONFIG_GLOBAL="+os.DevNull,
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=Smoke",
		"GIT_AUTHOR_EMAIL=smoke@example.com",
		"GIT_COMMITTER_NAME=Smoke",
		"GIT_COMMITTER_EMAIL=smoke@example.com",
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return nil
}

// runSmoke drives a headless 120x32 Ochazuke v2 session over an isolated
// temporary git repository created in os.MkdirTemp.
func runSmoke(out io.Writer, dump bool) error {
	tmp, err := os.MkdirTemp("", "o-git-smoke-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)

	repoDir := filepath.Join(tmp, "demo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		return err
	}
	if err := smokeGit(repoDir, "init", "-q", "-b", "main"); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(repoDir, "README.md"), []byte("# Demo\nhello\n"), 0o644); err != nil {
		return err
	}
	if err := smokeGit(repoDir, "add", "README.md"); err != nil {
		return err
	}
	if err := smokeGit(repoDir, "commit", "-q", "-m", "initial commit"); err != nil {
		return err
	}
	if err := smokeGit(repoDir, "branch", "feature"); err != nil {
		return err
	}
	// Modify README.md and add a new untracked file.
	if err := os.WriteFile(filepath.Join(repoDir, "README.md"), []byte("# Demo\nhello world\n"), 0o644); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(repoDir, "notes.txt"), []byte("smoke note\n"), 0o644); err != nil {
		return err
	}

	top, err := Toplevel(context.Background(), repoDir)
	if err != nil {
		return err
	}

	env := newEnv("demo", top, Config{})
	sh := newShell(env)
	d := newDriver(sh, 120, 32)
	app := func() App { return appOf(sh.State) }
	frame := func() string { return plain(sh.View().Content) }

	var results []string
	fails := 0
	check := func(name string, ok bool) {
		mark := "ok  "
		if !ok {
			mark, fails = "FAIL", fails+1
		}
		results = append(results, mark+" "+name)
	}

	f := frame()
	check("frame is 120x32", len(strings.Split(f, "\n")) == 32 && maxLineW(f) <= 120)
	check("loads 2 changes on CHANGES tab", len(app().Changes) == 2 && strings.Contains(f, " CHANGES "))

	// Filter with / and readline ctrl+u, then esc.
	d.keys("/")
	d.typeText("README")
	check("/ filters changes while typing", app().Typing && app().filteredCount() == 1)
	d.keys("ctrl+u")
	check("readline ctrl+u clears filter", app().Query == "" && app().filteredCount() == 2)
	d.keys("esc")
	check("esc exits filter mode", !app().Typing)

	// Sort cycle.
	d.keys("s")
	check("s sorts changes", app().List.SortField == cellStatus && app().List.SortDir == table.SortAsc)

	// Toggle diff unified/side-by-side.
	d.keys("d")
	check("d toggles side-by-side diff", app().Diff.Mode == diff.ModeSideBySide)
	d.keys("d")
	check("d toggles back to unified diff", app().Diff.Mode == diff.ModeUnified)

	// Switch tabs: Commits (2), Branches (3), Compare (4), Changes (1).
	d.keys("2")
	check("2 switches to commits tab", app().Tab == tabCommits && len(app().Commits) == 1 && strings.Contains(frame(), " COMMITS "))
	d.keys("3")
	check("3 switches to branches tab", app().Tab == tabBranches && len(app().Branches) == 2 && strings.Contains(frame(), " BRANCHES "))
	d.keys("4")
	check("4 switches to compare tab", app().Tab == tabCompare && len(app().Comparisons) > 0 && strings.Contains(frame(), " COMPARE "))
	d.keys("1")
	check("1 returns to changes tab", app().Tab == tabChanges)

	// Stage focused file with space.
	d.keys("space")
	check("space stages focused file", app().RepoStatus.Staged == 1)

	// Focus diff pane and return.
	d.keys("enter")
	check("enter focuses diff pane", app().Focus == nodeDetail && strings.Contains(frame(), " DIFF "))
	d.keys("esc")
	check("esc returns to table", app().Focus == nodeList)

	// Palette & help.
	d.keys(":")
	check(": opens palette", len(sh.State.Modals) == 1 && sh.State.Modals[0].ID == modalPalette)
	d.keys("esc", "?")
	check("? opens live help", len(sh.State.Modals) == 1 && strings.Contains(frame(), "filter.open"))
	d.keys("esc")

	// Extension protocol check.
	qr, qerr := queryGit(context.Background(), kindChange, []string{"--repo", top})
	check("query git.change returns 2 items", qerr == nil && qr.Total == 2)

	if dump {
		f = frame()
		for _, line := range strings.Split(f, "\n") {
			fmt.Fprintln(out, strings.TrimRight(line, " "))
		}
		fmt.Fprintln(out)
	}
	for _, r := range results {
		fmt.Fprintln(out, r)
	}
	fmt.Fprintf(out, "smoke: %d/%d checks passed · %d changes · %d commits · %d branches · %d renders\n",
		len(results)-fails, len(results), len(app().Changes), len(app().Commits), len(app().Branches), sh.Renders)
	if fails > 0 {
		return fmt.Errorf("smoke failed: %d/%d checks failed", fails, len(results))
	}
	return nil
}

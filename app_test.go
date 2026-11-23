package main

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"

	"ofam.dev/ochazuke/widgets/diff"
	"ofam.dev/oden"
)

func runCLI(t *testing.T, args ...string) (string, string, error) {
	t.Helper()
	var outBuf, errBuf bytes.Buffer
	app := buildApp(args,
		oden.WithPath(""),
		oden.WithStdio(strings.NewReader(""), &outBuf, &errBuf),
	)
	err := app.Run(context.Background())
	return outBuf.String(), errBuf.String(), err
}

func TestCLIBuiltinsAndExtensionProtocol(t *testing.T) {
	dir := newRepo(t, "cli")
	write(t, dir, "README", "updated\n")
	write(t, dir, "extra.txt", "new\n")
	sh(t, dir, "branch", "topic")

	// --version
	out, _, err := runCLI(t, "--version")
	if err != nil || !strings.Contains(out, "o-git "+Version) {
		t.Fatalf("--version: %q %v", out, err)
	}

	// binding check
	out, _, err = runCLI(t, "binding", "check")
	if err != nil || !strings.Contains(out, "0 errors") {
		t.Fatalf("binding check: %q %v", out, err)
	}

	// inspect actions
	out, _, err = runCLI(t, "inspect", "actions")
	if err != nil || !strings.Contains(out, "view.changes") || !strings.Contains(out, "diff.mode.toggle") {
		t.Fatalf("inspect actions: %q %v", out, err)
	}

	// catalog
	out, _, err = runCLI(t, "catalog")
	if err != nil {
		t.Fatalf("catalog: %v", err)
	}
	var mf oden.ExtManifest
	if err := json.Unmarshal([]byte(out), &mf); err != nil {
		t.Fatalf("catalog json: %v\n%s", err, out)
	}
	if mf.Name != "o-git" || len(mf.Schemas) != 3 {
		t.Fatalf("unexpected manifest: %+v", mf)
	}

	// capabilities --json
	out, _, err = runCLI(t, "capabilities", "--json")
	if err != nil {
		t.Fatalf("capabilities: %v", err)
	}
	var caps oden.Capabilities
	if err := json.Unmarshal([]byte(out), &caps); err != nil || caps.Name != "o-git" {
		t.Fatalf("capabilities json: %+v %v", caps, err)
	}

	// query
	for _, kind := range []string{kindChange, kindCommit, kindBranch} {
		out, _, err = runCLI(t, "query", "--kind", kind, "--repo", dir)
		if err != nil {
			t.Fatalf("query %s: %v", kind, err)
		}
		var qr oden.ExtQueryResult
		if err := json.Unmarshal([]byte(out), &qr); err != nil || qr.Total == 0 {
			t.Fatalf("query %s result: %+v %v", kind, qr, err)
		}
	}

	// --smoke
	out, _, err = runCLI(t, "--smoke")
	if err != nil || !strings.Contains(out, "checks passed") {
		t.Fatalf("--smoke: %q %v", out, err)
	}
}

func TestCLISubcommands(t *testing.T) {
	dir := newRepo(t, "subcmds")
	write(t, dir, "README", "changed line\n")
	write(t, dir, "added.txt", "hello\n")

	// status
	out, _, err := runCLI(t, "status", "--repo", dir, "--json")
	if err != nil || !strings.Contains(out, `"branch": "main"`) {
		t.Fatalf("status: %q %v", out, err)
	}

	// changes
	out, _, err = runCLI(t, "changes", "--repo", dir, "--json")
	if err != nil {
		t.Fatalf("changes: %v", err)
	}
	var cl ChangeList
	if err := json.Unmarshal([]byte(out), &cl); err != nil || len(cl.Files) != 2 {
		t.Fatalf("changes json: %+v %v", cl, err)
	}

	// diff (unified and JSON)
	out, _, err = runCLI(t, "diff", "--repo", dir, "--path", "README")
	if err != nil || !strings.Contains(out, "+changed line") {
		t.Fatalf("diff plain: %q %v", out, err)
	}
	out, _, err = runCLI(t, "diff", "--repo", dir, "--path", "README", "--json")
	if err != nil {
		t.Fatalf("diff json: %v", err)
	}
	var dr DiffResult
	if err := json.Unmarshal([]byte(out), &dr); err != nil || len(dr.Files) != 1 {
		t.Fatalf("diff json decode: %+v %v", dr, err)
	}

	// stage + commit + commits
	if _, _, err := runCLI(t, "stage", "--all", "--repo", dir); err != nil {
		t.Fatalf("stage: %v", err)
	}
	if _, _, err := runCLI(t, "commit", "-m", "second commit", "--repo", dir); err != nil {
		t.Fatalf("commit: %v", err)
	}
	out, _, err = runCLI(t, "commits", "--repo", dir, "--json")
	if err != nil {
		t.Fatalf("commits: %v", err)
	}
	var commits []Commit
	if err := json.Unmarshal([]byte(out), &commits); err != nil || len(commits) != 2 {
		t.Fatalf("commits json: %+v %v", commits, err)
	}

	// branches create + checkout (with prefix resolution via c.Resolve) + delete
	if _, _, err := runCLI(t, "branches", "create", "feat-alpha", "--repo", dir); err != nil {
		t.Fatalf("branches create: %v", err)
	}
	if _, _, err := runCLI(t, "branches", "checkout", "feat", "--repo", dir); err != nil {
		t.Fatalf("branches checkout prefix: %v", err)
	}
	if st, err := ReadStatus(context.Background(), dir); err != nil || st.Branch != "feat-alpha" {
		t.Fatalf("after checkout: %+v %v", st, err)
	}
	if _, _, err := runCLI(t, "branches", "checkout", "main", "--repo", dir); err != nil {
		t.Fatalf("checkout main: %v", err)
	}
	if _, _, err := runCLI(t, "branches", "delete", "feat-alpha", "--repo", dir); err != nil {
		t.Fatalf("branches delete: %v", err)
	}

	// compare
	out, _, err = runCLI(t, "compare", "--repo", dir, "--from", "HEAD~1", "--to", "HEAD", "--json")
	if err != nil || !strings.Contains(out, `"ahead": 1`) {
		t.Fatalf("compare: %q %v", out, err)
	}
}

func TestTUIWorkflowsHeadless(t *testing.T) {
	dir := newRepo(t, "tui")
	write(t, dir, "README", "tui change\n")
	write(t, dir, "extra.go", "package main\n")

	env := newEnv("tui", dir, Config{})
	sh := newShell(env)
	d := newDriver(sh, 120, 32)
	app := func() App { return appOf(sh.State) }

	// Stage all, then commit via form.
	d.keys("A")
	if app().RepoStatus.Staged != 2 {
		t.Fatalf("stage all: %+v", app().RepoStatus)
	}
	d.keys("c")
	d.typeText("tui commit")
	d.keys("enter")
	if len(app().Changes) != 0 || len(app().Commits) != 2 {
		t.Fatalf("after commit: changes=%d commits=%d status=%q", len(app().Changes), len(app().Commits), app().Status)
	}

	// Create branch via form (`n`), switch to it (`b`).
	d.keys("n")
	d.typeText("tui-branch")
	d.keys("enter")
	if app().Tab != tabBranches || len(app().Branches) != 2 {
		t.Fatalf("after branch.new: tab=%s branches=%d", app().Tab, len(app().Branches))
	}
	d.keys("b")
	if app().RepoStatus.Branch != "tui-branch" {
		t.Fatalf("after checkout: %+v", app().RepoStatus)
	}

	// Switch to Commits tab, toggle diff layout.
	d.keys("2")
	d.keys("d")
	if app().Diff.Mode != diff.ModeSideBySide {
		t.Fatalf("expected side-by-side diff mode, got %s", app().Diff.Mode)
	}
}

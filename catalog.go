package main

import (
	"context"
	"strings"
	"time"

	"ofam.dev/oden"
)

const (
	kindChange = "git.change"
	kindCommit = "git.commit"
	kindBranch = "git.branch"
)

func gitManifest() *oden.ExtManifest {
	return &oden.ExtManifest{
		Name:    "o-git",
		Version: Version,
		Schemas: []oden.ExtSchema{
			{
				Kind:           kindChange,
				Title:          "Change",
				Plural:         "Changes",
				SummaryField:   "path",
				DefaultColumns: []string{"status", "path", "added", "removed"},
				Fields: []oden.ExtField{
					{Name: "repo", Type: "string", Description: "Repository root path"},
					{Name: "path", Type: "string", Required: true, Description: "Repository-relative path"},
					{Name: "old_path", Type: "string", Description: "Previous path for renames/copies"},
					{Name: "status", Type: "string", Required: true, Description: "Git status code (XY or single letter)"},
					{Name: "added", Type: "int", Description: "Lines added"},
					{Name: "removed", Type: "int", Description: "Lines removed"},
					{Name: "binary", Type: "bool", Description: "Whether the file is binary"},
					{Name: "untracked", Type: "bool", Description: "Whether the file is untracked"},
				},
			},
			{
				Kind:           kindCommit,
				Title:          "Commit",
				Plural:         "Commits",
				SummaryField:   "subject",
				DefaultColumns: []string{"short_sha", "subject", "author", "age"},
				Fields: []oden.ExtField{
					{Name: "repo", Type: "string", Description: "Repository root path"},
					{Name: "sha", Type: "string", Required: true, Description: "Full commit SHA"},
					{Name: "short_sha", Type: "string", Description: "Short commit SHA"},
					{Name: "subject", Type: "string", Required: true, Description: "Commit subject line"},
					{Name: "author", Type: "string", Description: "Author name"},
					{Name: "age", Type: "string", Description: "Relative commit age"},
					{Name: "decorations", Type: "string", Description: "Ref decorations"},
					{Name: "parent_count", Type: "int", Description: "Number of parents"},
				},
			},
			{
				Kind:           kindBranch,
				Title:          "Branch",
				Plural:         "Branches",
				SummaryField:   "name",
				DefaultColumns: []string{"name", "current", "upstream", "ahead", "behind", "subject"},
				Fields: []oden.ExtField{
					{Name: "repo", Type: "string", Description: "Repository root path"},
					{Name: "name", Type: "string", Required: true, Description: "Branch name"},
					{Name: "current", Type: "bool", Description: "Checked out in current worktree"},
					{Name: "upstream", Type: "string", Description: "Upstream tracking branch"},
					{Name: "ahead", Type: "int", Description: "Commits ahead of upstream"},
					{Name: "behind", Type: "int", Description: "Commits behind upstream"},
					{Name: "merged", Type: "bool", Description: "Merged into HEAD"},
					{Name: "commit", Type: "string", Description: "Short tip commit SHA"},
					{Name: "subject", Type: "string", Description: "Tip commit subject"},
				},
			},
		},
	}
}

func gitCapabilities() *oden.Capabilities {
	return &oden.Capabilities{
		Name:         "o-git",
		Version:      Version,
		Summary:      "Git working tree, commits, branches, and comparisons",
		Capabilities: []string{"tui", "cli", "query", "catalog", "diff"},
	}
}

func queryGit(ctx context.Context, kind string, args []string) (oden.ExtQueryResult, error) {
	var repoWord string
	var terms []string
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--repo" && i+1 < len(args) {
			i++
			repoWord = args[i]
			continue
		}
		if v, ok := strings.CutPrefix(arg, "--repo="); ok {
			repoWord = v
			continue
		}
		terms = append(terms, arg)
	}
	needle := strings.ToLower(strings.TrimSpace(strings.Join(terms, " ")))
	_, dir, err := resolve(ctx, repoWord)
	if err != nil {
		return oden.ExtQueryResult{}, err
	}

	var items []oden.ExtRecord
	matches := func(parts ...string) bool {
		if needle == "" {
			return true
		}
		hay := strings.ToLower(strings.Join(parts, " "))
		return strings.Contains(hay, needle)
	}

	wantKind := func(k string) bool {
		return kind == "" || kind == k
	}

	if wantKind(kindChange) {
		r, err := NewEndpointResolver(ctx, dir, defaultCompareConfig(stateDir()), time.Now(), &CompareCache{})
		if err == nil {
			pairs := r.Show("dirty", "", "")
			if len(pairs) > 0 {
				cl, err := ReadChanges(ctx, dir, pairs[0], false)
				if err == nil {
					for _, f := range cl.Files {
						if !matches(f.Path, f.OldPath, f.Status) {
							continue
						}
						items = append(items, oden.ExtRecord{
							Kind: kindChange,
							ID:   dir + ":" + f.Path,
							Fields: map[string]any{
								"repo":      f.Repo,
								"path":      f.Path,
								"old_path":  f.OldPath,
								"status":    f.Status,
								"added":     f.Added,
								"removed":   f.Removed,
								"binary":    f.Binary,
								"untracked": f.Untracked,
							},
						})
					}
				}
			}
		}
	}

	if wantKind(kindCommit) {
		commits, err := ReadLog(ctx, dir, "HEAD", 100, time.Now())
		if err == nil {
			for _, c := range commits {
				if !matches(c.ShortSHA, c.SHA, c.Subject, c.Author, c.Decorations) {
					continue
				}
				items = append(items, oden.ExtRecord{
					Kind: kindCommit,
					ID:   c.SHA,
					Fields: map[string]any{
						"repo":         c.Repo,
						"sha":          c.SHA,
						"short_sha":    c.ShortSHA,
						"subject":      c.Subject,
						"author":       c.Author,
						"age":          c.Age,
						"decorations":  c.Decorations,
						"parent_count": c.ParentCount,
					},
				})
			}
		}
	}

	if wantKind(kindBranch) {
		branches, err := ListBranches(ctx, dir)
		if err == nil {
			for _, b := range branches {
				if !matches(b.Name, b.Upstream, b.Subject, b.Author) {
					continue
				}
				items = append(items, oden.ExtRecord{
					Kind: kindBranch,
					ID:   b.Name,
					Fields: map[string]any{
						"repo":     dir,
						"name":     b.Name,
						"current":  b.Current,
						"upstream": b.Upstream,
						"ahead":    b.Ahead,
						"behind":   b.Behind,
						"merged":   b.Merged,
						"commit":   b.Commit,
						"subject":  b.Subject,
					},
				})
			}
		}
	}

	if items == nil {
		items = []oden.ExtRecord{}
	}
	return oden.ExtQueryResult{Items: items, Total: len(items)}, nil
}

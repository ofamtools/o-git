package main

import (
	"context"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"
)

func listPair(t *testing.T, dir, from, to string) Comparison {
	t.Helper()
	return compareResolver(t, dir, compareDefaults()).Show("", from, to)[0]
}

func TestCommitGitOrderCountsAndLimit(t *testing.T) {
	isolateCompare(t)
	dir := newRepo(t, "r")
	sh(t, dir, "checkout", "-q", "-b", "feature")
	for i := range 3 {
		commit(t, dir, "feature", "feature "+strconv.Itoa(i))
	}
	sh(t, dir, "checkout", "-q", "main")
	for i := range 2 {
		commit(t, dir, "main", "main "+strconv.Itoa(i))
	}
	pair := listPair(t, dir, "main", "feature")
	for _, split := range []bool{false, true} {
		list, err := ReadCommits(context.Background(), dir, pair, 500, split, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		got, ahead, behind := []string{}, 0, 0
		for _, c := range list.Commits {
			mark := ">"
			if c.Side == "behind" {
				mark = "<"
				behind++
			} else {
				ahead++
			}
			got = append(got, mark+" "+c.SHA)
		}
		want := strings.Split(sh(t, dir, "log", "--left-right", "--format=%m %H", "main...feature"), "\n")
		if split {
			grouped := []string{}
			for _, mark := range []string{">", "<"} {
				for _, line := range want {
					if strings.HasPrefix(line, mark) {
						grouped = append(grouped, line)
					}
				}
			}
			want = grouped
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("git order: %v != %v", got, want)
		}
		counts := strings.Fields(sh(t, dir, "rev-list", "--left-right", "--count", "main...feature"))
		if counts[0] != strconv.Itoa(behind) || counts[1] != strconv.Itoa(ahead) {
			t.Fatalf("counts: %v vs %d %d", counts, behind, ahead)
		}
	}
	for _, limit := range []int{0, 1, 2, 500} {
		list, err := ReadCommits(context.Background(), dir, pair, limit, true, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		seen, more := map[string]int{}, map[string]int{}
		for _, c := range list.Commits {
			if c.More > 0 {
				more[c.Side] = c.More
			} else {
				seen[c.Side]++
			}
		}
		if seen["ahead"] != min(limit, 3) || seen["behind"] != min(limit, 2) || seen["ahead"]+more["ahead"] != 3 || seen["behind"]+more["behind"] != 2 {
			t.Fatalf("limit %d: seen %v more %v", limit, seen, more)
		}
	}
}

func TestCommitReadAndMerge(t *testing.T) {
	isolateCompare(t)
	dir := newRepo(t, "r")
	root := sh(t, dir, "rev-parse", "HEAD")
	sh(t, dir, "checkout", "-q", "-b", "feature")
	commit(t, dir, "feature", "feat: topic")
	sh(t, dir, "checkout", "-q", "main")
	commit(t, dir, "main", "fix: main")
	sh(t, dir, "merge", "-q", "--no-ff", "feature", "-m", "merge topic\n\nfull body\nmore")
	sh(t, dir, "tag", "release")
	c, err := ReadCommit(context.Background(), dir, "HEAD", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if c.ParentCount != 2 || len(c.Parents) != 2 || !strings.Contains(c.Decorations, "tag: release") || !strings.Contains(c.Message, "full body\nmore\n") || c.ShortSHA == "" || c.Author != "Test" || c.Side != "" {
		t.Fatalf("merge: %+v", c)
	}
	list, err := ReadCommits(context.Background(), dir, listPair(t, dir, root, "HEAD"), 500, true, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, item := range list.Commits {
		if item.SHA == c.SHA {
			found = item.ParentCount == 2
		}
	}
	if !found {
		t.Fatal("merge missing from list")
	}
}

func TestCommitDegenerateAndUnborn(t *testing.T) {
	isolateCompare(t)
	dir := newRepo(t, "r")
	for _, tc := range []struct{ from, to, reason string }{
		{"HEAD", "HEAD", "same commit"}, {"HEAD", "WORKTREE", "not a commit"}, {"INDEX", "HEAD", "not a commit"}, {"absent", "HEAD", "absent"},
	} {
		list, err := ReadCommits(context.Background(), dir, listPair(t, dir, tc.from, tc.to), 500, true, time.Now())
		if err != nil || len(list.Commits) != 0 || !strings.Contains(list.Reason, tc.reason) {
			t.Fatalf("%+v: %+v %v", tc, list, err)
		}
	}
	unborn := t.TempDir()
	sh(t, unborn, "init", "-q", "-b", "main")
	empty := oneEndpoint(t, compareResolver(t, unborn, compareDefaults()), "HEAD")
	if empty.Kind != "empty" {
		t.Fatalf("unborn: %+v", empty)
	}
	list, err := ReadCommits(context.Background(), unborn, listPair(t, unborn, "HEAD", "HEAD"), 500, true, time.Now())
	if err != nil || len(list.Commits) != 0 {
		t.Fatalf("unborn same: %+v %v", list, err)
	}
	head := oneEndpoint(t, compareResolver(t, dir, compareDefaults()), "HEAD")
	for _, reverse := range []bool{false, true} {
		f, to := empty, head
		side := "ahead"
		if reverse {
			f, to, side = head, empty, "behind"
		}
		list, err := ReadCommits(context.Background(), dir, makeComparison(dir, "empty", "", "", f, to), 500, true, time.Now())
		if err != nil || len(list.Commits) != 1 || list.Commits[0].Side != side {
			t.Fatalf("unborn whole history: %+v %v", list, err)
		}
	}
}

func TestCompareListsCoreReasonsAndDetails(t *testing.T) {
	isolateCompare(t)
	dir := newRepo(t, "r")
	pair := listPair(t, dir, "missing", "HEAD")
	if pair.Available || pair.Detail == "" || strings.Contains(pair.Reason, "fatal:") {
		t.Fatalf("core diagnostic: %+v", pair)
	}
	commits, err := ReadCommits(context.Background(), dir, pair, 500, true, time.Now())
	if err != nil || commits.Reason != pair.Reason || commits.Detail != pair.Detail || len(commits.Commits) != 0 {
		t.Fatalf("commit diagnostic: %+v %v", commits, err)
	}
	changes, err := ReadChanges(context.Background(), dir, pair, false)
	if err != nil || changes.Reason != pair.Reason || changes.Detail != pair.Detail || len(changes.Files) != 0 {
		t.Fatalf("change diagnostic: %+v %v", changes, err)
	}
}

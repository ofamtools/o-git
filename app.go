package main

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"ofam.dev/ochazuke/config"
	"ofam.dev/ochazuke/core"
	otea "ofam.dev/ochazuke/tea"
	"ofam.dev/ochazuke/ui"
	"ofam.dev/ochazuke/widgets/diff"
	"ofam.dev/ochazuke/widgets/form"
	"ofam.dev/ochazuke/widgets/input"
	"ofam.dev/ochazuke/widgets/markdown"
	"ofam.dev/ochazuke/widgets/picker"
	"ofam.dev/ochazuke/widgets/table"
)

const (
	pageID       = "main"
	nodeList     = "list"
	nodeDetail   = "detail"
	nodeFilter   = "filter"
	modalPalette = "palette"
	modalHelp    = "help"
	modalForm    = "form"
	modalChoose  = "choose"
)

const (
	tabChanges  = "changes"
	tabCommits  = "commits"
	tabBranches = "branches"
	tabCompare  = "compare"
)

const (
	cellStatus   = "status"
	cellPath     = "path"
	cellAdded    = "added"
	cellRemoved  = "removed"
	cellSHA      = "sha"
	cellSubject  = "subject"
	cellAuthor   = "author"
	cellAge      = "age"
	cellBranch   = "branch"
	cellSync     = "sync"
	cellUpstream = "upstream"
	cellPair     = "pair"
	cellFrom     = "from"
	cellTo       = "to"
	cellAhead    = "ahead"
	cellBehind   = "behind"
)

var tabSortKeys = map[string][]string{
	tabChanges:  {"", cellStatus, cellPath, cellAdded, cellRemoved},
	tabCommits:  {"", cellSHA, cellSubject, cellAuthor, cellAge},
	tabBranches: {"", cellBranch, cellSync, cellAge, cellUpstream, cellSubject},
	tabCompare:  {"", cellPair, cellFrom, cellTo, cellAhead, cellBehind},
}

var cellNames = map[string]string{
	"":           "default order",
	cellStatus:   "status",
	cellPath:     "path",
	cellAdded:    "added",
	cellRemoved:  "removed",
	cellSHA:      "sha",
	cellSubject:  "subject",
	cellAuthor:   "author",
	cellAge:      "age",
	cellBranch:   "branch",
	cellSync:     "sync",
	cellUpstream: "upstream",
	cellPair:     "pair",
	cellFrom:     "from",
	cellTo:       "to",
	cellAhead:    "ahead",
	cellBehind:   "behind",
}

// App is the page state kept by value in the page frame's Data.
type App struct {
	Tab         string
	RepoDir     string
	RepoName    string
	RepoStatus  TreeStatus
	Changes     []Change
	Commits     []Commit
	Branches    []Branch
	Comparisons []Comparison

	CompareFrom string
	CompareTo   string

	base []table.Row
	List table.Model

	Query     string
	QueryLine input.Line
	Match     table.MatchMode
	FilterErr string
	Typing    bool

	Diff        diff.Model
	Detail      markdown.Model
	UseMarkdown bool
	DetailKey   string

	Focus string
	Ratio float64

	Status, Tone string
}

func (a App) clone() App {
	a.List = a.List.Copy()
	a.QueryLine.Text = slices.Clone(a.QueryLine.Text)
	if a.Diff.Doc.Sections != nil {
		a.Diff.Doc.Sections = slices.Clone(a.Diff.Doc.Sections)
	}
	return a
}

func appOf(s core.State) App {
	a, _ := s.Pages[pageID].Data.(App)
	return a
}

func withApp(s core.State, a App) core.State {
	f := s.Pages[pageID]
	f.Data = a
	f.FocusID = a.Focus
	if a.Typing {
		f.FocusID = nodeFilter
	}
	s.Pages = maps.Clone(s.Pages)
	s.Pages[pageID] = f
	return s
}

func (a *App) note(msg string) { a.Status, a.Tone = msg, "success" }
func (a *App) info(msg string) { a.Status, a.Tone = msg, "info" }
func (a *App) warn(msg string) { a.Status, a.Tone = msg, "warning" }
func (a *App) fail(msg string) { a.Status, a.Tone = msg, "error" }

// Env is the immutable session configuration shared by handlers and the view.
type Env struct {
	RepoDir      string
	RepoName     string
	Km           *core.Keymap
	Bindings     []core.Binding
	Specs        []core.CommandSpec
	Theme        ui.Theme
	Match        table.MatchMode
	Ratio        float64
	StackW       int
	DiffContext  int
	DiffMaxLines int
	DiffMode     diff.Mode
	CommitLimit  int
	CompareCfg   CompareConfig
	Cache        *CompareCache
	Notes        []string
}

var modes = []core.Mode{
	{Name: "normal"},
	{Name: "input"},
	{Name: "palette"},
	{Name: "help"},
	{Name: "form"},
	{Name: "choose"},
}

func newEnv(repoName, repoDir string, cfg Config) *Env {
	env := &Env{
		RepoName:     repoName,
		RepoDir:      repoDir,
		Theme:        ui.DefaultDarkTheme(),
		Cache:        &CompareCache{},
		CompareCfg:   defaultCompareConfig(stateDir()),
		DiffContext:  3,
		DiffMaxLines: defaultDiffLines,
		DiffMode:     diff.ModeUnified,
		CommitLimit:  200,
		Notes:        cfg.Notes,
	}
	if cfg.Theme != nil {
		env.Theme = *cfg.Theme
	}
	set := cfg.Settings
	if set == nil {
		set, _ = config.LoadSettings(nil, defaultSettings)
	}
	switch m := table.MatchMode(set.String("matchMode", "substring")); m {
	case table.MatchSubstring, table.MatchFuzzy, table.MatchRegex:
		env.Match = m
	default:
		env.Match = table.MatchSubstring
		env.Notes = append(env.Notes, "settings: matchMode must be substring, fuzzy or regex")
	}
	env.Ratio = min(max(set.Float("listRatio", 0.42), 0.2), 0.8)
	env.StackW = set.Int("stackWidth", 100)
	env.DiffContext = max(0, set.Int("diff.context", 3))
	env.DiffMaxLines = max(1, set.Int("diff.maxLines", defaultDiffLines))
	if set.String("diff.mode", "unified") == string(diff.ModeSideBySide) {
		env.DiffMode = diff.ModeSideBySide
	}
	env.CommitLimit = max(1, set.Int("commits.limit", 200))
	env.CompareCfg.DefaultPair = set.String("comparison.defaultPair", "dirty")
	env.CompareCfg.Collapse = set.Bool("comparison.collapse", true)
	if hrs := set.Int("comparison.staleHours", 24); hrs >= 0 {
		env.CompareCfg.StaleAfter = time.Duration(hrs) * time.Hour
	}

	env.Specs = commandSpecs()
	for _, d := range config.CheckBindings(modes, cfg.Bindings, env.Specs...) {
		if d.Severity == config.SevError {
			env.Notes = append(env.Notes, fmt.Sprintf("bindings.json #%d: %s", d.Index, d.Message))
		}
	}
	env.Bindings = config.MergeBindings(defaultBindings(), cfg.Bindings)
	km, err := core.NewKeymap(modes, env.Bindings, env.Specs...)
	if err != nil && len(env.Notes) == 0 {
		env.Notes = append(env.Notes, "bindings: "+strings.ReplaceAll(err.Error(), "\n", "; "))
	}
	env.Km = km
	return env
}

// --- commands and bindings ----------------------------------------------------

func commandSpecs() []core.CommandSpec {
	user := func(id, desc string) core.CommandSpec {
		return core.CommandSpec{ID: id, Description: desc, Tags: []string{"user"}}
	}
	internal := func(id, desc string) core.CommandSpec { return core.CommandSpec{ID: id, Description: desc} }
	specs := []core.CommandSpec{
		user("view.changes", "Switch to the Changes tab"),
		user("view.commits", "Switch to the Commits tab"),
		user("view.branches", "Switch to the Branches tab"),
		user("view.compare", "Switch to the Compare tab"),
		user("filter.open", "Filter rows"),
		user("filter.mode.cycle", "Cycle filter match mode: substring, fuzzy, regex"),
		user("filter.clear", "Clear active filter"),
		user("sort.cycle", "Sort by the next column"),
		user("sort.reverse", "Reverse sort direction"),
		user("list.reload", "Reload repository state"),
		user("focus.toggle", "Switch focus between the table and the diff/detail pane"),
		user("focus.detail", "Focus the diff/detail pane"),
		user("focus.list", "Focus the table"),
		user("change.toggle", "Stage or unstage the focused file"),
		user("change.stage-all", "Stage all working tree changes"),
		user("change.unstage-all", "Unstage all staged changes"),
		user("commit.new", "Create a new commit from staged changes"),
		user("branch.checkout", "Checkout / switch to the focused branch"),
		user("branch.new", "Create a new branch"),
		user("branch.delete", "Delete the focused branch"),
		user("compare.from.pick", "Pick comparison From ref"),
		user("compare.to.pick", "Pick comparison To ref"),
		user("compare.swap", "Swap comparison From and To refs"),
		user("palette.open", "Open the command palette"),
		user("help.open", "Show active key bindings"),
		user("app.close", "Quit"),

		internal("input.insert", "Type into the filter"),
		internal("input.backspace", "Delete the last filter character"),
		internal("input.accept", "Keep the filter and return to the table"),
		internal("input.cancel", "Clear the filter and return to the table"),
		internal("palette.insert", "Type into the palette query"),
		internal("palette.backspace", "Delete the last query character"),
		internal("palette.close", "Close the palette"),
		internal("choose.insert", "Type into the picker query"),
		internal("choose.backspace", "Delete the last query character"),
		internal("choose.close", "Close the picker"),
		internal(picker.CmdConfirm, "Choose the highlighted item"),
		internal(picker.CmdModeCycle, "Cycle the match mode"),
		internal("help.close", "Close help"),
		internal(form.CmdInsert, "Type into the field"),
		internal(form.CmdBackspace, "Delete the last character"),
		internal("form.clear", "Clear the field"),
		internal(form.CmdSubmit, "Apply the form"),
		internal(form.CmdCancel, "Discard the form"),
	}
	for _, sp := range diff.Specs() {
		sp.Tags = append(slices.Clone(sp.Tags), "user")
		specs = append(specs, sp)
	}
	for _, sp := range markdown.Specs() {
		sp.Tags = append(slices.Clone(sp.Tags), "user")
		specs = append(specs, sp)
	}
	return append(specs, input.ReadlineSpecs()...)
}

func b(mode, keys, cmd, hint string) core.Binding {
	return core.Binding{Mode: mode, Keys: strings.Fields(keys), Command: cmd, Hint: hint}
}

func sb(scope, mode, keys, cmd, hint string) core.Binding {
	bd := b(mode, keys, cmd, hint)
	bd.Scope = scope
	return bd
}

func class(mode, cls, cmd string, args map[string]any, hint string) core.Binding {
	return core.Binding{Mode: mode, Class: cls, Command: cmd, Args: args, Hint: hint}
}

var unusedMotions = []string{
	"motion.word.next", "motion.word.prev", "motion.word.end",
	"motion.group.next", "motion.group.prev",
	"motion.left", "motion.right", "motion.start", "motion.end",
}

func standard(mode string) []core.Binding {
	var out []core.Binding
	for _, bd := range core.StandardBindings(mode) {
		if !slices.Contains(unusedMotions, bd.Command) {
			out = append(out, bd)
		}
	}
	return out
}

func defaultBindings() []core.Binding {
	text := map[string]any{"text": "$text"}
	out := []core.Binding{
		b("normal", "1", "view.changes", "changes tab"),
		b("normal", "2", "view.commits", "commits tab"),
		b("normal", "3", "view.branches", "branches tab"),
		b("normal", "4", "view.compare", "compare tab"),
		b("normal", "/", "filter.open", "filter"),
		b("normal", "alt+m", "filter.mode.cycle", "match mode"),
		sb("list", "normal", "esc", "filter.clear", "clear filter"),
		b("normal", "s", "sort.cycle", "sort"),
		b("normal", "S", "sort.reverse", "reverse sort"),
		b("normal", "R", "list.reload", "reload"),
		b("normal", "tab", "focus.toggle", "table / diff"),
		sb("list", "normal", "enter", "focus.detail", "diff / detail"),
		sb("list", "normal", "l", "focus.detail", "diff / detail"),
		sb("diff", "normal", "esc", "focus.list", "back to table"),
		sb("diff", "normal", "h", "focus.list", "back to table"),
		sb("markdown", "normal", "esc", "focus.list", "back to table"),
		sb("markdown", "normal", "h", "focus.list", "back to table"),
		b("normal", "space", "change.toggle", "stage / unstage"),
		b("normal", "A", "change.stage-all", "stage all"),
		b("normal", "U", "change.unstage-all", "unstage all"),
		b("normal", "c", "commit.new", "commit"),
		b("normal", "b", "branch.checkout", "checkout branch"),
		b("normal", "n", "branch.new", "new branch"),
		b("normal", "D", "branch.delete", "delete branch"),
		b("normal", "f", "compare.from.pick", "pick from ref"),
		b("normal", "t", "compare.to.pick", "pick to ref"),
		b("normal", "x", "compare.swap", "swap refs"),
		b("normal", "d", diff.CmdModeToggle, "unified / side-by-side"),
		b("normal", "z a", diff.CmdSectionToggle, "collapse diff section"),
		b("normal", "y", diff.CmdYank, "yank diff"),
		b("normal", "]", "motion.block.next", "next hunk / heading"),
		b("normal", "[", "motion.block.prev", "prev hunk / heading"),
		b("normal", ":", "palette.open", "commands"),
		b("normal", "?", "help.open", "help"),
		b("normal", "q", "app.close", "quit"),
	}
	out = append(out, standard("normal")...)

	nav := func(mode, next string) []core.Binding {
		return []core.Binding{
			b(mode, "down", "motion.down", next), b(mode, "ctrl+n", "motion.down", next),
			b(mode, "up", "motion.up", "previous"), b(mode, "ctrl+p", "motion.up", "previous"),
			b(mode, "pgdown", "motion.page.down", "page down"), b(mode, "pgup", "motion.page.up", "page up"),
		}
	}
	out = append(out,
		class("input", core.ClassPrintable, "input.insert", text, "type"),
		class("input", core.ClassPaste, "input.insert", text, "paste"),
		b("input", "backspace", "input.backspace", "delete"),
		b("input", "enter", "input.accept", "keep filter"),
		b("input", "esc", "input.cancel", "clear filter"),
		b("input", "alt+m", "filter.mode.cycle", "match mode"),
		b("input", "tab", "filter.mode.cycle", "match mode"),
	)
	out = append(out, nav("input", "next row")...)

	for _, m := range []string{"palette", "choose"} {
		out = append(out,
			class(m, core.ClassPrintable, m+".insert", text, "type"),
			class(m, core.ClassPaste, m+".insert", text, "paste"),
			b(m, "backspace", m+".backspace", "delete"),
			b(m, "enter", picker.CmdConfirm, "choose"),
			b(m, "esc", m+".close", "close"),
			b(m, "alt+m", picker.CmdModeCycle, "match mode"),
			b(m, "tab", picker.CmdModeCycle, "match mode"),
		)
		out = append(out, nav(m, "next")...)
	}

	out = append(out,
		class("form", core.ClassPrintable, form.CmdInsert, text, "type"),
		class("form", core.ClassPaste, form.CmdInsert, text, "paste"),
		b("form", "backspace", form.CmdBackspace, "delete"),
		b("form", "ctrl+u", "form.clear", "clear field"),
		b("form", "tab", "motion.down", "next field"),
		b("form", "down", "motion.down", "next field"),
		b("form", "shift+tab", "motion.up", "previous field"),
		b("form", "up", "motion.up", "previous field"),
		b("form", "enter", form.CmdSubmit, "apply"),
		b("form", "esc", form.CmdCancel, "cancel"),

		b("help", "esc", "help.close", "close"),
		b("help", "q", "help.close", "close"),
		b("help", "?", "help.close", "close"),
	)

	// Readline editing in every text line; a mode's own rows win.
	for _, mode := range []string{"input", "palette", "choose", "form"} {
		taken := map[string]bool{}
		for _, bd := range out {
			if bd.Mode == mode && len(bd.Keys) > 0 {
				taken[strings.Join(bd.Keys, " ")] = true
			}
		}
		for _, rb := range input.ReadlineBindings(mode, "") {
			k := strings.Join(rb.Keys, " ")
			if taken[k] {
				continue
			}
			taken[k] = true
			out = append(out, rb)
		}
	}
	return append(out, standard("help")...)
}

// --- columns & projection -----------------------------------------------------

func changeColumns() []table.Column {
	return []table.Column{
		{Key: cellStatus, Title: "XY", Width: 4},
		{Key: cellPath, Title: "Path"},
		{Key: cellAdded, Title: "+", Width: 6, Align: "right"},
		{Key: cellRemoved, Title: "-", Width: 6, Align: "right"},
	}
}

func commitColumns() []table.Column {
	return []table.Column{
		{Key: cellSHA, Title: "Commit", Width: 9},
		{Key: cellSubject, Title: "Subject"},
		{Key: cellAuthor, Title: "Author", Width: 16},
		{Key: cellAge, Title: "Age", Width: 6, Align: "right"},
	}
}

func branchColumns() []table.Column {
	return []table.Column{
		{Key: cellBranch, Title: "Branch", Width: 22},
		{Key: cellSync, Title: "Sync", Width: 8},
		{Key: cellAge, Title: "Age", Width: 6, Align: "right"},
		{Key: cellUpstream, Title: "Upstream", Width: 18},
		{Key: cellSubject, Title: "Subject"},
	}
}

func compareColumns() []table.Column {
	return []table.Column{
		{Key: cellPair, Title: "Pair", Width: 16},
		{Key: cellFrom, Title: "From", Width: 14},
		{Key: cellTo, Title: "To", Width: 14},
		{Key: cellAhead, Title: "↑", Width: 4, Align: "right"},
		{Key: cellBehind, Title: "↓", Width: 4, Align: "right"},
		{Key: cellStatus, Title: "Status"},
	}
}

func (env *Env) reload(a *App, focusID string) {
	ctx := context.Background()
	now := time.Now()
	keep := focusID
	if keep == "" {
		keep, _ = a.focusedID()
	}

	st, err := ReadStatus(ctx, env.RepoDir)
	if err != nil {
		a.fail("status: " + err.Error())
		return
	}
	a.RepoStatus = st

	r, err := NewEndpointResolver(ctx, env.RepoDir, env.CompareCfg, now, env.Cache)
	if err == nil {
		if pairs := r.Show("dirty", "", ""); len(pairs) > 0 {
			if cl, cerr := ReadChanges(ctx, env.RepoDir, pairs[0], false); cerr == nil {
				a.Changes = cl.Files
			}
		}
		pairs := r.Pairs()
		if a.CompareFrom != "" || a.CompareTo != "" {
			from := a.CompareFrom
			if from == "" {
				from = "HEAD"
			}
			to := a.CompareTo
			if to == "" {
				to = "WORKTREE"
			}
			custom := r.Show("", from, to)
			pairs = append(custom, pairs...)
		}
		a.Comparisons = pairs
	}

	if commits, cerr := ReadLog(ctx, env.RepoDir, "HEAD", env.CommitLimit, now); cerr == nil {
		a.Commits = commits
	} else {
		a.Commits = nil
	}

	if branches, berr := ListBranches(ctx, env.RepoDir); berr == nil {
		a.Branches = branches
	} else {
		a.Branches = nil
	}

	env.rebuildBase(a)
	a.reproject()
	if keep != "" {
		a.focusRow(keep)
	}
	a.DetailKey = ""
	env.syncDetail(a)
}

func (env *Env) rebuildBase(a *App) {
	now := time.Now()
	switch a.Tab {
	case tabCommits:
		a.List.Columns = commitColumns()
		base := make([]table.Row, len(a.Commits))
		for i, c := range a.Commits {
			subj := c.Subject
			if c.Decorations != "" {
				subj = "(" + c.Decorations + ") " + subj
			}
			base[i] = table.Row{
				ID:  c.SHA,
				Ref: &core.Ref{Kind: kindCommit, ID: c.SHA},
				Cells: map[string]any{
					cellSHA:     c.ShortSHA,
					cellSubject: subj,
					cellAuthor:  c.Author,
					cellAge:     c.Age,
				},
			}
		}
		a.base = base
	case tabBranches:
		a.List.Columns = branchColumns()
		base := make([]table.Row, len(a.Branches))
		for i, br := range a.Branches {
			label := "  " + br.Name
			if br.Current {
				label = "* " + br.Name
			}
			base[i] = table.Row{
				ID:  br.Name,
				Ref: &core.Ref{Kind: kindBranch, ID: br.Name},
				Cells: map[string]any{
					cellBranch:   label,
					cellSync:     syncText(br.Upstream, br.Gone, br.Ahead, br.Behind),
					cellAge:      age(now, br.Date),
					cellUpstream: br.Upstream,
					cellSubject:  br.Subject,
				},
			}
		}
		a.base = base
	case tabCompare:
		a.List.Columns = compareColumns()
		base := make([]table.Row, len(a.Comparisons))
		for i, c := range a.Comparisons {
			id := fmt.Sprintf("%d:%s", i, c.Name)
			base[i] = table.Row{
				ID: id,
				Cells: map[string]any{
					cellPair:   c.Name,
					cellFrom:   resolvedRef(c.From),
					cellTo:     resolvedRef(c.To),
					cellAhead:  c.Ahead,
					cellBehind: c.Behind,
					cellStatus: c.Status,
				},
			}
		}
		a.base = base
	default:
		a.List.Columns = changeColumns()
		base := make([]table.Row, len(a.Changes))
		for i, ch := range a.Changes {
			added, removed := changeCountsDisplay(ch)
			base[i] = table.Row{
				ID:  ch.Path,
				Ref: &core.Ref{Kind: kindChange, ID: ch.Path},
				Cells: map[string]any{
					cellStatus:  ch.Status,
					cellPath:    changePathDisplay(ch),
					cellAdded:   added,
					cellRemoved: removed,
				},
			}
		}
		a.base = base
	}
}

func (a *App) reproject() {
	keep, onRow := a.focusedID()
	a.List.Rows = a.base
	a.List.Query, a.List.MatchMode = a.Query, a.Match
	a.List.Items()
	a.FilterErr = a.List.FilterErr
	if onRow {
		a.focusRow(keep)
	}
	a.List.Focused()
}

func (a App) filteredCount() int {
	m := a.List.Copy()
	return len(m.Filtered())
}

func (a *App) focusedID() (string, bool) {
	r, ok := a.List.FocusedRow()
	return r.ID, ok
}

func (a *App) focusRow(id string) bool {
	if id == "" {
		return false
	}
	for i, it := range a.List.Items() {
		if !it.Header && it.Row.ID == id {
			a.List.SelectedIdx = i
			a.List.Focused()
			return true
		}
	}
	return false
}

func (a *App) focusedChange() (Change, bool) {
	if a.Tab != tabChanges {
		return Change{}, false
	}
	id, ok := a.focusedID()
	if !ok {
		return Change{}, false
	}
	for _, ch := range a.Changes {
		if ch.Path == id {
			return ch, true
		}
	}
	return Change{}, false
}

func (a *App) focusedCommit() (Commit, bool) {
	if a.Tab != tabCommits {
		return Commit{}, false
	}
	id, ok := a.focusedID()
	if !ok {
		return Commit{}, false
	}
	for _, c := range a.Commits {
		if c.SHA == id {
			return c, true
		}
	}
	return Commit{}, false
}

func (a *App) focusedBranch() (Branch, bool) {
	if a.Tab != tabBranches {
		return Branch{}, false
	}
	id, ok := a.focusedID()
	if !ok {
		return Branch{}, false
	}
	for _, br := range a.Branches {
		if br.Name == id {
			return br, true
		}
	}
	return Branch{}, false
}

func (a *App) focusedComparison() (Comparison, bool) {
	if a.Tab != tabCompare {
		return Comparison{}, false
	}
	id, ok := a.focusedID()
	if !ok {
		return Comparison{}, false
	}
	prefix, _, ok := strings.Cut(id, ":")
	if !ok {
		return Comparison{}, false
	}
	idx, err := strconv.Atoi(prefix)
	if err != nil || idx < 0 || idx >= len(a.Comparisons) {
		return Comparison{}, false
	}
	return a.Comparisons[idx], true
}

func (env *Env) syncDetail(a *App) {
	id, ok := a.focusedID()
	key := a.Tab + ":" + id
	if key == a.DetailKey {
		return
	}
	a.DetailKey = key
	ctx := context.Background()
	mode := a.Diff.Mode
	if mode == "" {
		mode = env.DiffMode
	}

	if !ok {
		a.UseMarkdown = true
		md := markdown.New("Detail", "_Nothing selected._")
		a.Detail = *md
		return
	}

	switch a.Tab {
	case tabChanges:
		a.UseMarkdown = false
		ch, found := a.focusedChange()
		if !found {
			a.Diff = *diff.New(diff.Document{Title: "Diff"})
			a.Diff.Mode = mode
			return
		}
		r, err := NewEndpointResolver(ctx, env.RepoDir, env.CompareCfg, time.Now(), env.Cache)
		if err != nil {
			a.Diff = *diff.New(diff.Document{Title: ch.Path})
			a.Diff.Mode = mode
			return
		}
		pairs := r.Show("dirty", "", "")
		if len(pairs) == 0 {
			a.Diff = *diff.New(diff.Document{Title: ch.Path})
			a.Diff.Mode = mode
			return
		}
		d, err := BuildDiff(ctx, pairs[0], DiffOptions{
			Path:     ch.Path,
			Context:  env.DiffContext,
			MaxLines: env.DiffMaxLines,
			Plain:    true,
		})
		if err != nil {
			a.Diff = *diff.New(diff.Document{Title: ch.Path + " (error)"})
			a.Diff.Mode = mode
			return
		}
		doc := diff.ParseUnified(d.Unified)
		doc.Title = fmt.Sprintf("%s  [%s]", changePathDisplay(ch), ch.Status)
		m := diff.New(doc)
		m.Mode = mode
		a.Diff = *m

	case tabCommits:
		a.UseMarkdown = false
		c, found := a.focusedCommit()
		if !found {
			a.Diff = *diff.New(diff.Document{Title: "Commit Diff"})
			a.Diff.Mode = mode
			return
		}
		patch, err := CommitDiff(ctx, env.RepoDir, c.SHA, env.DiffContext)
		if err != nil {
			a.Diff = *diff.New(diff.Document{Title: c.ShortSHA + " (error)"})
			a.Diff.Mode = mode
			return
		}
		doc := diff.ParseUnified(patch)
		doc.Title = fmt.Sprintf("%s · %s (%s, %s)", c.ShortSHA, c.Subject, c.Author, c.Age)
		m := diff.New(doc)
		m.Mode = mode
		a.Diff = *m

	case tabBranches:
		a.UseMarkdown = true
		br, found := a.focusedBranch()
		if !found {
			a.Detail = *markdown.New("Branch", "_No branch selected._")
			return
		}
		var sb strings.Builder
		fmt.Fprintf(&sb, "# %s\n\n", br.Name)
		if br.Current {
			sb.WriteString("- **State:** current branch (checked out)\n")
		}
		fmt.Fprintf(&sb, "- **Commit:** `%s`\n", br.Commit)
		if br.Upstream != "" {
			fmt.Fprintf(&sb, "- **Upstream:** `%s` (%s)\n", br.Upstream, syncText(br.Upstream, br.Gone, br.Ahead, br.Behind))
		}
		if br.Worktree != "" {
			fmt.Fprintf(&sb, "- **Worktree:** `%s`\n", tilde(br.Worktree))
		}
		fmt.Fprintf(&sb, "- **Merged into HEAD:** %v\n", br.Merged)
		fmt.Fprintf(&sb, "- **Author:** %s\n", br.Author)
		fmt.Fprintf(&sb, "- **Subject:** %s\n\n", br.Subject)
		sb.WriteString("Press `b` to checkout, `n` to create a new branch, or `D` to delete.\n")
		a.Detail = *markdown.New("Branch · "+br.Name, sb.String())

	case tabCompare:
		a.UseMarkdown = false
		cmp, found := a.focusedComparison()
		if !found {
			a.Diff = *diff.New(diff.Document{Title: "Compare Diff"})
			a.Diff.Mode = mode
			return
		}
		if !cmp.Available {
			a.UseMarkdown = true
			src := fmt.Sprintf("# %s\n\n**Unavailable:** %s\n", cmp.Name, cmp.Reason)
			if cmp.Detail != "" {
				src += "\n```\n" + cmp.Detail + "\n```\n"
			}
			a.Detail = *markdown.New("Compare · "+cmp.Name, src)
			return
		}
		d, err := BuildDiff(ctx, cmp, DiffOptions{
			Context:  env.DiffContext,
			MaxLines: env.DiffMaxLines,
			Plain:    true,
		})
		if err != nil {
			a.Diff = *diff.New(diff.Document{Title: cmp.Name + " (error)"})
			a.Diff.Mode = mode
			return
		}
		doc := diff.ParseUnified(d.Unified)
		doc.Title = fmt.Sprintf("%s (%s → %s)", cmp.Name, resolvedRef(cmp.From), resolvedRef(cmp.To))
		m := diff.New(doc)
		m.Mode = mode
		a.Diff = *m
	}
}

func sortLabel(a *App) string {
	dir := "↑"
	if a.List.SortDir == table.SortDesc {
		dir = "↓"
	}
	name := cellNames[a.List.SortField]
	if name == "" {
		name = a.List.SortField
	}
	return "sorted by " + name + " " + dir
}

// --- modal data types ---------------------------------------------------------

type formKind string

const (
	formCommit    formKind = "commit"
	formNewBranch formKind = "new-branch"
)

type gitFormData struct {
	Kind formKind
	M    *form.Model
}

func (f gitFormData) clone() gitFormData {
	m := *f.M
	m.Values = maps.Clone(m.Values)
	m.Errors = maps.Clone(m.Errors)
	f.M = &m
	return f
}

type choice struct {
	Kind string // "compare-from", "compare-to", "branch-checkout"
	M    *picker.Model
}

func openModal(s core.State, id, mode string, data any) core.State {
	s = closeModal(s, id)
	s.Modals = append(slices.Clone(s.Modals), core.Frame{ID: id, Kind: core.FrameModal, Mode: mode, FocusID: id, Data: data})
	return s
}

func closeModal(s core.State, id string) core.State {
	if i := slices.IndexFunc(s.Modals, func(f core.Frame) bool { return f.ID == id }); i >= 0 {
		s.Modals = slices.Delete(slices.Clone(s.Modals), i, i+1)
	}
	return s
}

func modalData(s core.State, id string) any {
	if i := slices.IndexFunc(s.Modals, func(f core.Frame) bool { return f.ID == id }); i >= 0 {
		return s.Modals[i].Data
	}
	return nil
}

func setModalData(s core.State, id string, data any) core.State {
	if i := slices.IndexFunc(s.Modals, func(f core.Frame) bool { return f.ID == id }); i >= 0 {
		s.Modals = slices.Clone(s.Modals)
		s.Modals[i].Data = data
	}
	return s
}

func setPageMode(s core.State, mode string) core.State {
	f := s.Pages[pageID]
	f.Mode = mode
	s.Pages = maps.Clone(s.Pages)
	s.Pages[pageID] = f
	return s
}

func dispatch(c core.Command) core.Effect { return core.CustomEffect{Kind: "dispatch", Data: c} }

// --- engine & handlers --------------------------------------------------------

type appHandler func(core.State, *App, core.Command) (core.State, []core.Effect)

func (env *Env) wrap(fn appHandler) core.Handler {
	return func(s core.State, c core.Command) core.StepResult {
		a := appOf(s).clone()
		a.Status, a.Tone = "", ""
		env.size(&a, s)
		s, fx := fn(s, &a, c)
		env.syncDetail(&a)
		env.size(&a, s)
		return core.Next(withApp(s, a), fx...)
	}
}

func (env *Env) size(a *App, s core.State) {
	g := env.geometry(a, s.Width, s.Height)
	a.List.PageSize = g.listRows
	a.Detail.PageSize = g.detailRows
	a.Diff.PageSize = g.detailRows
	a.Diff.Width = max(g.detailW-2, 20)
}

var motions = []string{
	"motion.down", "motion.up", "motion.top", "motion.bottom",
	"motion.page.down", "motion.page.up", "motion.half.down", "motion.half.up",
	"motion.block.next", "motion.block.prev",
}

func newEngine(env *Env) *core.Engine {
	eng := core.NewEngine(env.Km)
	reg := func(id string, fn appHandler) { eng.Handle(id, env.wrap(fn)) }
	scoped := func(scope, id string, fn appHandler) { eng.HandleScope(scope, id, env.wrap(fn)) }

	for _, id := range motions {
		scoped("list", id, func(s core.State, a *App, c core.Command) (core.State, []core.Effect) {
			if (c.ID == "motion.bottom" || c.ID == "motion.top") && c.Count > 0 {
				a.List.SelectedIdx = c.Count - 1
				a.List.Focused()
				return s, nil
			}
			a.List.HandleCommand(c)
			return s, nil
		})
		scoped("diff", id, func(s core.State, a *App, c core.Command) (core.State, []core.Effect) {
			a.Diff.HandleCommand(c)
			return s, nil
		})
		scoped("markdown", id, func(s core.State, a *App, c core.Command) (core.State, []core.Effect) {
			a.Detail.HandleCommand(c)
			return s, nil
		})
		scoped("palette", id, env.pickCmd(modalPalette))
		scoped("choose", id, env.pickCmd(modalChoose))
		scoped("form", id, env.formCmd)
		scoped("help", id, env.helpScroll)
	}

	switchTab := func(tab string) appHandler {
		return func(s core.State, a *App, c core.Command) (core.State, []core.Effect) {
			if a.Tab != tab {
				a.Tab = tab
				a.List.SortField, a.List.SortDir = "", table.SortNone
				a.List.SelectedIdx, a.List.Offset = 0, 0
				a.DetailKey = ""
				env.rebuildBase(a)
				a.reproject()
			}
			a.Focus = nodeList
			return s, nil
		}
	}

	reg("view.changes", switchTab(tabChanges))
	reg("view.commits", switchTab(tabCommits))
	reg("view.branches", switchTab(tabBranches))
	reg("view.compare", switchTab(tabCompare))

	reg("filter.open", func(s core.State, a *App, c core.Command) (core.State, []core.Effect) {
		a.Typing, a.Focus = true, nodeList
		a.QueryLine.Sync(a.Query)
		return setPageMode(s, "input"), nil
	})
	reg("filter.mode.cycle", func(s core.State, a *App, c core.Command) (core.State, []core.Effect) {
		m := table.Model{MatchMode: a.Match}
		m.CycleMatchMode()
		a.Match = m.MatchMode
		a.reproject()
		a.info("match mode: " + string(a.Match))
		return s, nil
	})
	reg("filter.clear", func(s core.State, a *App, c core.Command) (core.State, []core.Effect) {
		if a.Query != "" {
			a.Query = ""
			a.QueryLine.Sync("")
			a.reproject()
			a.info("filter cleared")
		}
		return s, nil
	})

	lineEdit := func(s core.State, a *App, c core.Command) (core.State, []core.Effect) {
		a.QueryLine.Sync(a.Query)
		var changed bool
		switch c.ID {
		case "input.insert":
			changed = a.QueryLine.Insert(c.Arg("text"))
		default:
			changed, _ = a.QueryLine.HandleCommand(c)
		}
		if changed {
			a.Query = a.QueryLine.Value()
			a.reproject()
		}
		return s, nil
	}
	reg("input.insert", lineEdit)
	reg("input.backspace", lineEdit)
	for _, id := range input.ReadlineCommandIDs() {
		reg(id, lineEdit)
	}
	reg("input.accept", func(s core.State, a *App, c core.Command) (core.State, []core.Effect) {
		a.Typing = false
		return setPageMode(s, "normal"), nil
	})
	reg("input.cancel", func(s core.State, a *App, c core.Command) (core.State, []core.Effect) {
		a.Typing, a.Query = false, ""
		a.QueryLine.Sync("")
		a.reproject()
		return setPageMode(s, "normal"), nil
	})

	reg("sort.cycle", func(s core.State, a *App, c core.Command) (core.State, []core.Effect) {
		keys := tabSortKeys[a.Tab]
		idx := slices.Index(keys, a.List.SortField)
		next := keys[(idx+1)%len(keys)]
		a.List.SortField = next
		if next == "" {
			a.List.SortDir = table.SortNone
			a.info("default order")
		} else {
			a.List.SortDir = table.SortAsc
			a.info(sortLabel(a))
		}
		a.reproject()
		return s, nil
	})
	reg("sort.reverse", func(s core.State, a *App, c core.Command) (core.State, []core.Effect) {
		if a.List.SortField == "" {
			keys := tabSortKeys[a.Tab]
			if len(keys) > 1 {
				a.List.SortField = keys[1]
				a.List.SortDir = table.SortDesc
			}
		} else if a.List.SortDir == table.SortAsc {
			a.List.SortDir = table.SortDesc
		} else {
			a.List.SortDir = table.SortAsc
		}
		a.reproject()
		a.info(sortLabel(a))
		return s, nil
	})

	reg("list.reload", func(s core.State, a *App, c core.Command) (core.State, []core.Effect) {
		env.reload(a, "")
		a.info("reloaded")
		return s, nil
	})

	reg("focus.toggle", func(s core.State, a *App, c core.Command) (core.State, []core.Effect) {
		if a.Focus == nodeDetail {
			a.Focus = nodeList
		} else {
			a.Focus = nodeDetail
		}
		return s, nil
	})
	reg("focus.detail", func(s core.State, a *App, c core.Command) (core.State, []core.Effect) {
		a.Focus = nodeDetail
		return s, nil
	})
	reg("focus.list", func(s core.State, a *App, c core.Command) (core.State, []core.Effect) {
		a.Focus = nodeList
		return s, nil
	})

	// Git actions: stage, unstage, commit, branch, compare
	reg("change.toggle", func(s core.State, a *App, c core.Command) (core.State, []core.Effect) {
		ch, ok := a.focusedChange()
		if !ok {
			a.warn("no change focused")
			return s, nil
		}
		ctx := context.Background()
		staged := len(ch.Status) >= 1 && ch.Status[0] != ' ' && ch.Status[0] != '?'
		unstaged := len(ch.Status) >= 2 && ch.Status[1] != ' '
		if staged && !unstaged {
			if err := UnstagePath(ctx, env.RepoDir, ch.Path); err != nil {
				a.fail(err.Error())
				return s, nil
			}
			env.reload(a, ch.Path)
			a.note("unstaged " + ch.Path)
		} else {
			if err := StagePath(ctx, env.RepoDir, ch.Path); err != nil {
				a.fail(err.Error())
				return s, nil
			}
			env.reload(a, ch.Path)
			a.note("staged " + ch.Path)
		}
		return s, nil
	})

	reg("change.stage-all", func(s core.State, a *App, c core.Command) (core.State, []core.Effect) {
		if err := StageAll(context.Background(), env.RepoDir); err != nil {
			a.fail(err.Error())
			return s, nil
		}
		env.reload(a, "")
		a.note("staged all changes")
		return s, nil
	})

	reg("change.unstage-all", func(s core.State, a *App, c core.Command) (core.State, []core.Effect) {
		if err := UnstageAll(context.Background(), env.RepoDir); err != nil {
			a.fail(err.Error())
			return s, nil
		}
		env.reload(a, "")
		a.note("unstaged all changes")
		return s, nil
	})

	reg("commit.new", func(s core.State, a *App, c core.Command) (core.State, []core.Effect) {
		m := form.New("Commit Staged Changes", []core.ParamSpec{
			{Name: "message", Type: core.ParamString, Required: true, Description: "commit message"},
		}, map[string]any{"message": ""})
		m.SubmitLabel = "Commit (enter) · esc cancels"
		return openModal(s, modalForm, "form", gitFormData{Kind: formCommit, M: m}), nil
	})

	reg("branch.checkout", func(s core.State, a *App, c core.Command) (core.State, []core.Effect) {
		if br, ok := a.focusedBranch(); ok {
			if br.Current {
				a.info("already on " + br.Name)
				return s, nil
			}
			if err := SwitchBranch(context.Background(), env.RepoDir, br.Name); err != nil {
				a.fail(err.Error())
				return s, nil
			}
			env.reload(a, br.Name)
			a.note("switched to " + br.Name)
			return s, nil
		}
		var items []picker.Item
		for _, br := range a.Branches {
			sub := br.Subject
			if br.Current {
				sub = "* current · " + sub
			}
			items = append(items, picker.Item{ID: br.Name, Title: br.Name, Subtitle: sub})
		}
		m := picker.New("Checkout Branch", items)
		m.Scope, m.Placeholder, m.MatchMode = "choose", "type to filter branches", picker.MatchMode(a.Match)
		return openModal(s, modalChoose, "choose", choice{Kind: "branch-checkout", M: m}), nil
	})

	reg("branch.new", func(s core.State, a *App, c core.Command) (core.State, []core.Effect) {
		m := form.New("Create Branch", []core.ParamSpec{
			{Name: "name", Type: core.ParamString, Required: true, Description: "branch name"},
			{Name: "base", Type: core.ParamString, Required: false, Description: "base ref (optional)"},
		}, map[string]any{"name": "", "base": ""})
		m.SubmitLabel = "Create (enter) · esc cancels"
		return openModal(s, modalForm, "form", gitFormData{Kind: formNewBranch, M: m}), nil
	})

	reg("branch.delete", func(s core.State, a *App, c core.Command) (core.State, []core.Effect) {
		br, ok := a.focusedBranch()
		if !ok {
			a.warn("focus a branch on the Branches tab to delete")
			return s, nil
		}
		if br.Current {
			a.fail("cannot delete the currently checked out branch")
			return s, nil
		}
		if err := DeleteBranch(context.Background(), env.RepoDir, br.Name, false); err != nil {
			a.fail(err.Error())
			return s, nil
		}
		env.reload(a, "")
		a.note("deleted branch " + br.Name)
		return s, nil
	})

	openRefPicker := func(kind, title string) appHandler {
		return func(s core.State, a *App, c core.Command) (core.State, []core.Effect) {
			items := []picker.Item{
				{ID: "WORKTREE", Title: "WORKTREE", Subtitle: "working tree"},
				{ID: "INDEX", Title: "INDEX", Subtitle: "staged index"},
				{ID: "HEAD", Title: "HEAD", Subtitle: "current commit"},
			}
			for _, br := range a.Branches {
				items = append(items, picker.Item{ID: br.Name, Title: br.Name, Subtitle: "branch · " + br.Subject})
			}
			for i, cm := range a.Commits {
				if i >= 25 {
					break
				}
				items = append(items, picker.Item{ID: cm.ShortSHA, Title: cm.ShortSHA + " " + cm.Subject, Subtitle: cm.Author + " · " + cm.Age})
			}
			m := picker.New(title, items)
			m.Scope, m.Placeholder, m.MatchMode = "choose", "type to filter refs", picker.MatchMode(a.Match)
			return openModal(s, modalChoose, "choose", choice{Kind: kind, M: m}), nil
		}
	}
	reg("compare.from.pick", openRefPicker("compare-from", "Compare From Ref"))
	reg("compare.to.pick", openRefPicker("compare-to", "Compare To Ref"))
	reg("compare.swap", func(s core.State, a *App, c core.Command) (core.State, []core.Effect) {
		if a.CompareFrom == "" && a.CompareTo == "" {
			if cmp, ok := a.focusedComparison(); ok {
				a.CompareFrom, a.CompareTo = cmp.To.Spec, cmp.From.Spec
			} else {
				a.CompareFrom, a.CompareTo = "WORKTREE", "HEAD"
			}
		} else {
			a.CompareFrom, a.CompareTo = a.CompareTo, a.CompareFrom
		}
		a.Tab = tabCompare
		env.reload(a, "")
		a.info(fmt.Sprintf("compare %s → %s", a.CompareFrom, a.CompareTo))
		return s, nil
	})

	// Diff & Markdown widget commands
	for _, id := range []string{diff.CmdModeToggle, diff.CmdSectionToggle, diff.CmdYank} {
		reg(id, func(s core.State, a *App, c core.Command) (core.State, []core.Effect) {
			if a.UseMarkdown {
				return s, nil
			}
			a.Diff.HandleCommand(c)
			if c.ID == diff.CmdModeToggle {
				a.info("diff layout: " + string(a.Diff.Mode))
			} else if c.ID == diff.CmdYank && a.Diff.Yanked != "" {
				a.note(fmt.Sprintf("yanked %d bytes", len(a.Diff.Yanked)))
			}
			return s, nil
		})
	}
	for _, sp := range markdown.Specs() {
		reg(sp.ID, func(s core.State, a *App, c core.Command) (core.State, []core.Effect) {
			if a.UseMarkdown {
				a.Detail.HandleCommand(c)
			}
			return s, nil
		})
	}

	// Modals: form, palette, choose, help
	for _, id := range append([]string{form.CmdInsert, form.CmdBackspace, "form.clear", form.CmdSubmit, form.CmdCancel}, input.ReadlineCommandIDs()...) {
		scoped("form", id, env.formCmd)
	}
	reg("palette.open", env.paletteOpen)
	for _, id := range append([]string{"palette.insert", "palette.backspace", "palette.close", picker.CmdConfirm, picker.CmdModeCycle}, input.ReadlineCommandIDs()...) {
		scoped("palette", id, env.pickCmd(modalPalette))
	}
	for _, id := range append([]string{"choose.insert", "choose.backspace", "choose.close", picker.CmdConfirm, picker.CmdModeCycle}, input.ReadlineCommandIDs()...) {
		scoped("choose", id, env.pickCmd(modalChoose))
	}
	reg("help.open", func(s core.State, a *App, c core.Command) (core.State, []core.Effect) {
		return openModal(s, modalHelp, "help", 0), nil
	})
	reg("help.close", func(s core.State, a *App, c core.Command) (core.State, []core.Effect) {
		return closeModal(s, modalHelp), nil
	})
	reg("app.close", func(s core.State, a *App, c core.Command) (core.State, []core.Effect) {
		return s, []core.Effect{core.QuitEffect{}}
	})

	return eng
}

func (env *Env) helpScroll(s core.State, a *App, c core.Command) (core.State, []core.Effect) {
	off, _ := modalData(s, modalHelp).(int)
	lines := len(env.helpLines())
	step := max(c.Count, 1)
	switch c.ID {
	case "motion.down":
		off += step
	case "motion.up":
		off -= step
	case "motion.page.down", "motion.half.down":
		off += 10
	case "motion.page.up", "motion.half.up":
		off -= 10
	case "motion.top":
		off = 0
	case "motion.bottom":
		off = max(lines-10, 0)
	}
	off = min(max(off, 0), max(lines-1, 0))
	return setModalData(s, modalHelp, off), nil
}

func (env *Env) pickCmd(id string) appHandler {
	return func(s core.State, a *App, c core.Command) (core.State, []core.Effect) {
		var m picker.Model
		var ch choice
		switch d := modalData(s, id).(type) {
		case *picker.Model:
			m = *d
		case choice:
			ch, m = d, *d.M
		default:
			return s, nil
		}
		store := func() core.State {
			if id == modalPalette {
				return setModalData(s, id, &m)
			}
			ch.M = &m
			return setModalData(s, id, ch)
		}
		switch strings.TrimPrefix(strings.TrimPrefix(c.ID, "palette."), "choose.") {
		case "insert":
			m.AppendQuery(c.Arg("text"))
			return store(), nil
		case "backspace":
			m.BackspaceQuery()
			return store(), nil
		case "close":
			return closeModal(s, id), nil
		}
		m.PageSize = max(s.Height*70/100-4, 1)
		picked, _ := m.HandleCommand(c)
		if m.FilterErr != "" {
			a.warn("regex: " + m.FilterErr)
		}
		if picked == nil {
			return store(), nil
		}
		s = closeModal(s, id)
		if id == modalPalette {
			return s, []core.Effect{dispatch(core.Command{ID: picked.ID, Source: "palette", Actor: core.Actor{Kind: "user"}})}
		}
		switch ch.Kind {
		case "branch-checkout":
			if err := SwitchBranch(context.Background(), env.RepoDir, picked.ID); err != nil {
				a.fail(err.Error())
				return s, nil
			}
			env.reload(a, picked.ID)
			a.note("switched to " + picked.ID)
		case "compare-from":
			a.CompareFrom = picked.ID
			a.Tab = tabCompare
			env.reload(a, "")
			a.info("compare from: " + picked.ID)
		case "compare-to":
			a.CompareTo = picked.ID
			a.Tab = tabCompare
			env.reload(a, "")
			a.info("compare to: " + picked.ID)
		}
		return s, nil
	}
}

func (env *Env) formCmd(s core.State, a *App, c core.Command) (core.State, []core.Effect) {
	old, ok := modalData(s, modalForm).(gitFormData)
	if !ok {
		return s, nil
	}
	f := old.clone()
	switch c.ID {
	case "form.clear":
		if i := f.M.ActiveIdx; i >= 0 && i < len(f.M.Specs) {
			f.M.SetValue(f.M.Specs[i].Name, "")
		}
	case form.CmdSubmit:
		res, _ := f.M.HandleCommand(c)
		if !res.Submitted {
			var msgs []string
			for _, name := range res.ErrorFields {
				msgs = append(msgs, name+": "+f.M.Errors[name])
			}
			a.fail("not applied — " + strings.Join(msgs, "; "))
			return setModalData(s, modalForm, f), nil
		}
		val := func(k string) string { v, _ := f.M.Values[k].(string); return strings.TrimSpace(v) }
		ctx := context.Background()
		switch f.Kind {
		case formCommit:
			msg := val("message")
			if _, err := CommitChanges(ctx, env.RepoDir, msg); err != nil {
				a.fail(err.Error())
				return setModalData(s, modalForm, f), nil
			}
			env.reload(a, "")
			a.note("committed: " + msg)
		case formNewBranch:
			name, base := val("name"), val("base")
			if err := CreateBranch(ctx, env.RepoDir, name, base); err != nil {
				a.fail(err.Error())
				return setModalData(s, modalForm, f), nil
			}
			a.Tab = tabBranches
			env.reload(a, name)
			a.note("created branch " + name)
		}
		return closeModal(s, modalForm), nil
	default:
		res, _ := f.M.HandleCommand(c)
		if res.Cancelled {
			a.info("cancelled")
			return closeModal(s, modalForm), nil
		}
	}
	return setModalData(s, modalForm, f), nil
}

func (env *Env) paletteOpen(s core.State, a *App, c core.Command) (core.State, []core.Effect) {
	keys := keysByCommand(env)
	var items []picker.Item
	for _, spec := range env.Specs {
		if spec.HasTag("user") {
			items = append(items, paletteItem(spec, keys))
		}
	}
	for _, spec := range core.MotionSpecs() {
		if !slices.Contains(unusedMotions, spec.ID) {
			items = append(items, paletteItem(spec, keys))
		}
	}
	m := picker.New("Commands", items)
	m.Scope, m.Placeholder, m.MatchMode = "palette", "type to filter commands · tab cycles match mode", picker.MatchMode(a.Match)
	return openModal(s, modalPalette, "palette", m), nil
}

func paletteItem(spec core.CommandSpec, keys map[string][]string) picker.Item {
	sub := spec.Description
	if k := keys[spec.ID]; len(k) > 0 {
		sub = "[" + strings.Join(k, ", ") + "] " + sub
	}
	return picker.Item{ID: spec.ID, Title: spec.ID, Subtitle: sub, Keywords: append([]string{spec.Description}, keys[spec.ID]...)}
}

// --- shell & headless driver --------------------------------------------------

func newShell(env *Env) *otea.Shell {
	a := App{
		Tab:      tabChanges,
		RepoDir:  env.RepoDir,
		RepoName: env.RepoName,
		Match:    env.Match,
		Ratio:    env.Ratio,
		Focus:    nodeList,
	}
	a.List = *table.New(changeColumns(), nil)
	a.List.MatchMode = env.Match
	a.Diff = *diff.New(diff.Document{Title: "Diff"})
	a.Diff.Mode = env.DiffMode
	env.reload(&a, "")
	if len(env.Notes) > 0 {
		a.warn(strings.Join(env.Notes, " · "))
	}
	initial := withApp(core.NewState(core.Frame{ID: pageID, Mode: "normal"}), a)
	sh := otea.New(newEngine(env), initial, env.view, env.Theme)
	sh.OnPassThrough = func(e core.PassToWidgetEffect) tea.Cmd {
		if e.Mouse == nil {
			return nil
		}
		id := map[string]string{"wheeldown": "motion.down", "wheelup": "motion.up"}[e.Mouse.Button]
		if id == "" {
			return nil
		}
		return func() tea.Msg { return core.CommandEvent{Command: core.Command{ID: id, Count: 3, Source: "mouse"}} }
	}
	sh.OnCustom = func(e core.CustomEffect) tea.Cmd {
		c, ok := e.Data.(core.Command)
		if e.Kind != "dispatch" || !ok {
			return nil
		}
		return func() tea.Msg { return core.CommandEvent{Command: c} }
	}
	return sh
}

type driver struct{ sh *otea.Shell }

func newDriver(sh *otea.Shell, w, h int) *driver {
	sh.Engine.PrefixTimeout = 0
	sh.MaxFPS = 0
	d := &driver{sh: sh}
	d.send(tea.WindowSizeMsg{Width: w, Height: h})
	return d
}

func (d *driver) send(msg tea.Msg) {
	_, cmd := d.sh.Update(msg)
	d.pump(cmd)
}

func (d *driver) pump(cmd tea.Cmd) {
	if cmd == nil {
		return
	}
	done := make(chan tea.Msg, 1)
	go func() { done <- cmd() }()
	var m tea.Msg
	select {
	case m = <-done:
	case <-time.After(5 * time.Second):
		return
	}
	switch m := m.(type) {
	case tea.BatchMsg:
		for _, c := range m {
			d.pump(c)
		}
	case tea.QuitMsg, nil:
	default:
		d.send(m)
	}
}

func (d *driver) keys(names ...string) {
	for _, n := range names {
		d.send(keyMsg(n))
	}
}

func (d *driver) typeText(s string) {
	for _, r := range s {
		if r == ' ' {
			d.send(keyMsg("space"))
		} else {
			d.send(tea.KeyPressMsg{Code: r, Text: string(r)})
		}
	}
}

var namedKeys = map[string]rune{
	"enter": tea.KeyEnter, "esc": tea.KeyEscape, "tab": tea.KeyTab, "backspace": tea.KeyBackspace,
	"up": tea.KeyUp, "down": tea.KeyDown, "left": tea.KeyLeft, "right": tea.KeyRight,
	"pgup": tea.KeyPgUp, "pgdown": tea.KeyPgDown,
}

func keyMsg(n string) tea.KeyPressMsg {
	var mod tea.KeyMod
	for {
		if rest, ok := strings.CutPrefix(n, "ctrl+"); ok && len(rest) > 0 {
			mod, n = mod|tea.ModCtrl, rest
		} else if rest, ok := strings.CutPrefix(n, "alt+"); ok && len(rest) > 0 {
			mod, n = mod|tea.ModAlt, rest
		} else if rest, ok := strings.CutPrefix(n, "shift+"); ok && len(rest) > 0 {
			mod, n = mod|tea.ModShift, rest
		} else {
			break
		}
	}
	if r, ok := namedKeys[n]; ok {
		return tea.KeyPressMsg{Code: r, Mod: mod}
	}
	if n == "space" {
		return tea.KeyPressMsg{Code: tea.KeySpace, Text: " ", Mod: mod}
	}
	r := []rune(n)[0]
	if mod != 0 {
		return tea.KeyPressMsg{Code: r, Mod: mod}
	}
	return tea.KeyPressMsg{Code: r, Text: n}
}

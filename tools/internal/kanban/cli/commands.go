package cli

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/DangerDay/agent-skills/tools/internal/kanban/autoland"
	"github.com/DangerDay/agent-skills/tools/internal/kanban/launchers"
	"github.com/DangerDay/agent-skills/tools/internal/kanban/store"
)

// noArgs refuses positional arguments.
func noArgs(p *parsed, cmd string) error {
	if len(p.pos) > 0 {
		return usagef("%s takes no arguments, got %q; see agent-kanban %s --help", cmd, strings.Join(p.pos, " "), cmd)
	}
	return nil
}

// cardOut prints a card view with --json, else the one-line confirmation.
func (r *runner) cardOut(v *store.View, format string, args ...any) error {
	if r.json {
		return r.writeJSON(v)
	}
	r.printf(format+"\n", args...)
	return nil
}

func cmdInit(r *runner, p *parsed) error {
	if err := noArgs(p, "init"); err != nil {
		return err
	}
	if t, ok := p.get("template"); ok {
		if t == "bootstrap" {
			return usagef("--template bootstrap arrives in v1.1; run init without it")
		}
		return usagef("unknown --template %q", t)
	}
	target := r.cwd()
	if r.dir == "" {
		t, err := store.InitTarget(target)
		if err != nil {
			return err
		}
		target = t
	}
	_, res, err := store.Init(target, store.InitOptions{Now: r.now, Launchers: []store.LauncherFile{
		{Name: "agent-kanban", Content: []byte(launchers.Sh), Executable: true},
		{Name: "agent-kanban.cmd", Content: []byte(launchers.Cmd)},
	}})
	if err != nil {
		return err
	}
	if r.json {
		return r.writeJSON(struct {
			OK       bool     `json:"ok"`
			Root     string   `json:"root"`
			Created  []string `json:"created"`
			Updated  []string `json:"updated"`
			Appended []string `json:"appended"`
		}{true, filepath.ToSlash(res.Root), nonNil(res.Created), nonNil(res.Updated), nonNil(res.Appended)})
	}
	for _, f := range res.Created {
		r.printf("created %s\n", f)
	}
	for _, f := range res.Updated {
		r.printf("updated %s\n", f)
	}
	for _, f := range res.Appended {
		r.printf("appended %s\n", f)
	}
	r.printf("board ready: %s\n", res.Root)
	return nil
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

func cmdShow(r *runner, p *parsed) error {
	id, err := oneID(p, "show", 0)
	if err != nil {
		return err
	}
	st, err := r.board()
	if err != nil {
		return err
	}
	v, err := st.Get(id)
	if err != nil {
		return err
	}
	if r.json {
		return r.writeJSON(v)
	}
	r.showCard(st, v)
	return nil
}

// constraintsFrom pairs --source flags with --constraint flags. Sources belong to the run of
// constraints just before them (other flags between do not matter) and pair with it in order:
// `--constraint A --constraint B --source SA --source SB` gives A SA and B SB. Fewer sources than
// constraints go to the last ones, so a source right after its constraint is always its.
func constraintsFrom(p *parsed) ([]store.Constraint, bool, error) {
	var out []store.Constraint
	var sources []string
	seen, run := false, 0 // run: where the current run of constraints starts in out
	pair := func() error {
		cons := out[run:]
		if len(sources) > len(cons) {
			return usagef("%d --source flags follow %d --constraint flags; each --source needs a --constraint before it", len(sources), len(cons))
		}
		for i, src := range sources {
			cons[len(cons)-len(sources)+i].Source = src
		}
		sources = nil
		return nil
	}
	for _, f := range p.flags {
		switch f.name {
		case "constraint":
			if len(sources) > 0 {
				if err := pair(); err != nil {
					return nil, false, err
				}
				run = len(out)
			}
			seen = true
			out = append(out, store.Constraint{Text: f.value})
		case "source":
			sources = append(sources, f.value)
		}
	}
	if err := pair(); err != nil {
		return nil, false, err
	}
	return out, seen, nil
}

// optionsFrom pairs each --consequence with the --option before it.
func optionsFrom(p *parsed) ([]store.NewOption, error) {
	var out []store.NewOption
	for _, f := range p.flags {
		switch f.name {
		case "option":
			out = append(out, store.NewOption{Label: f.value})
		case "consequence":
			if len(out) == 0 {
				return nil, usagef("--consequence must follow the --option it belongs to")
			}
			out[len(out)-1].Consequence = f.value
		}
	}
	return out, nil
}

func cmdAdd(r *runner, p *parsed) error {
	if err := noArgs(p, "add"); err != nil {
		return err
	}
	title, ok := p.get("title")
	if !ok {
		return usagef("add needs --title; see agent-kanban add --help")
	}
	cons, _, err := constraintsFrom(p)
	if err != nil {
		return err
	}
	waits, err := parseIDs(p.all("waits-on"))
	if err != nil {
		return err
	}
	in := store.NewTask{Title: title, Why: p.str("why"), Goal: p.str("goal"), DoneWhen: p.all("done-when"),
		Constraints: cons, Scope: p.all("scope"), StartHere: p.all("start-here"), WaitsOn: waits, Draft: p.has("draft"), Top: p.has("top")}
	st, err := r.board()
	if err != nil {
		return err
	}
	v, err := st.Add(r.actor, in)
	if err != nil {
		if store.CodeOf(err) == store.CodeInvalid && !in.Draft && (in.Goal == "" || len(in.DoneWhen) == 0) {
			return &store.Error{Code: store.CodeInvalid,
				Message: err.Error() + " (add --draft to save it as a draft, or pass --goal and --done-when)"}
		}
		return err
	}
	r.warnWordy(v.Card, nil)
	if in.Draft {
		return r.cardOut(v, "k%d added to ready (draft)", v.Card.ID)
	}
	return r.cardOut(v, "k%d added to ready", v.Card.ID)
}

// Terse cards: every brief and summary carries the card, so a long field costs
// tokens on every read. add and edit warn on stderr and never refuse.
const (
	wordyChars = 160
	wordyItems = 4
)

// warnWordy names c's fields over the soft limits; only, when set, limits it to those fields
// (an edit warns about what it changed).
func (r *runner) warnWordy(c *store.Card, only map[string]bool) {
	var over []string
	check := func(field, text string) {
		if n := utf8.RuneCountInString(text); (only == nil || only[field]) && n > wordyChars {
			over = append(over, fmt.Sprintf("%s %d chars", field, n))
		}
	}
	checkAll := func(field string, list []string) {
		for _, t := range list {
			check(field, t)
		}
	}
	check("title", c.Title)
	check("why", c.Why)
	check("goal", c.Goal)
	checkAll("done_when", c.DoneWhen)
	for _, k := range c.Constraints {
		check("constraints", k.Text)
	}
	checkAll("scope", c.Scope)
	checkAll("start_here", c.StartHere)
	if c.Ask != nil {
		check("ask", *c.Ask)
	}
	if (only == nil || only["done_when"]) && len(c.DoneWhen) > wordyItems {
		over = append(over, fmt.Sprintf("done_when %d items", len(c.DoneWhen)))
	}
	if len(over) > 0 {
		fmt.Fprintf(r.errw, "agent-kanban: k%d saved, but it is long (%s). Every brief carries it: keep fields under %d characters and done_when to %d items.\n",
			c.ID, strings.Join(over, ", "), wordyChars, wordyItems)
	}
}

// clearable maps --clear names to the patch fields they empty.
var clearable = map[string]func(pt *store.Patch){
	"why":            func(pt *store.Patch) { pt.Why = strPtr("") },
	"goal":           func(pt *store.Patch) { pt.Goal = strPtr("") },
	"done_when":      func(pt *store.Patch) { pt.DoneWhen = &[]string{} },
	"constraints":    func(pt *store.Patch) { pt.Constraints = &[]store.Constraint{} },
	"scope":          func(pt *store.Patch) { pt.Scope = &[]string{} },
	"start_here":     func(pt *store.Patch) { pt.StartHere = &[]string{} },
	"waits_on":       func(pt *store.Patch) { pt.WaitsOn = &[]int{} },
	"ask":            func(pt *store.Patch) { pt.Ask = strPtr("") },
	"branch":         func(pt *store.Patch) { pt.Branch = strPtr("") },
	"recommendation": func(pt *store.Patch) { pt.Recommendation = strPtr("") },
}

func strPtr(s string) *string { return &s }

func cmdEdit(r *runner, p *parsed) error {
	id, err := oneID(p, "edit", 0)
	if err != nil {
		return err
	}
	var pt store.Patch
	for name, dst := range map[string]**string{"title": &pt.Title, "why": &pt.Why, "goal": &pt.Goal,
		"ask": &pt.Ask, "branch": &pt.Branch, "question": &pt.Question, "recommend": &pt.Recommendation} {
		if v, ok := p.get(name); ok {
			*dst = strPtr(v)
		}
	}
	for name, dst := range map[string]**[]string{"done-when": &pt.DoneWhen, "scope": &pt.Scope, "start-here": &pt.StartHere} {
		if vs := p.all(name); vs != nil {
			list := append([]string{}, vs...)
			*dst = &list
		}
	}
	if p.has("waits-on") {
		waits, err := parseIDs(p.all("waits-on"))
		if err != nil {
			return err
		}
		pt.WaitsOn = &waits
	}
	cons, seen, err := constraintsFrom(p)
	if err != nil {
		return err
	}
	if seen {
		pt.Constraints = &cons
	}
	if p.has("option") || p.has("consequence") {
		opts, err := optionsFrom(p)
		if err != nil {
			return err
		}
		if len(opts) > 6 {
			return usagef("at most 6 options, got %d", len(opts))
		}
		list := make([]store.Option, len(opts))
		for i, o := range opts {
			list[i] = store.Option{ID: string(rune('a' + i)), Label: o.Label, Consequence: o.Consequence}
		}
		pt.Options = &list
	}
	if pt.Recommendation != nil && strings.TrimSpace(*pt.Recommendation) != "" {
		n := 0
		var labels []string
		if pt.Options != nil {
			n = len(*pt.Options)
			for _, o := range *pt.Options {
				labels = append(labels, o.Label)
			}
		}
		rec := recommendID(*pt.Recommendation, labels)
		if err := checkRecommend(rec, *pt.Recommendation, n, labels); err != nil {
			return err
		}
		pt.Recommendation = &rec
	}
	given := map[string]bool{}
	for _, f := range pt.Fields() {
		given[f] = true
	}
	for _, name := range p.all("clear") {
		key := strings.ReplaceAll(strings.ToLower(strings.TrimSpace(name)), "-", "_")
		set := clearable[key]
		if set == nil {
			return usagef("--clear takes why, goal, done_when, constraints, scope, start_here, waits_on, ask, branch, or recommendation, got %q", name)
		}
		if given[key] {
			return usagef("%s is both set and cleared", key)
		}
		set(&pt)
	}
	fields := pt.Fields()
	if len(fields) == 0 {
		return usagef("edit needs at least one field to change; see agent-kanban edit --help")
	}
	st, err := r.board()
	if err != nil {
		return err
	}
	v, err := st.Edit(r.actor, id, pt, nil, "edit")
	if err != nil {
		return err
	}
	only := map[string]bool{}
	for _, f := range fields {
		only[f] = true
	}
	r.warnWordy(v.Card, only)
	return r.cardOut(v, "k%d updated: %s", id, strings.Join(fields, ", "))
}

func cmdReady(r *runner, p *parsed) error {
	id, err := oneID(p, "ready", 0)
	if err != nil {
		return err
	}
	st, err := r.board()
	if err != nil {
		return err
	}
	v, err := st.MarkReady(r.actor, id)
	if err != nil {
		return err
	}
	return r.cardOut(v, "k%d ready", id)
}

func cmdDelete(r *runner, p *parsed) error {
	id, err := oneID(p, "delete", 0)
	if err != nil {
		return err
	}
	st, err := r.board()
	if err != nil {
		return err
	}
	r.noticeIfInFlight(st, id)
	if err := st.Delete(r.actor, id); err != nil {
		return err
	}
	if r.json {
		return r.ok()
	}
	r.printf("k%d deleted\n", id)
	return nil
}

// noticeIfInFlight gives the anonymous lease notice for operations that need the lease only on
// In flight cards.
func (r *runner) noticeIfInFlight(st *store.Store, id int) {
	if r.actor.Session != "" || r.json {
		return
	}
	if v, err := st.Get(id); err == nil && v.Lane == store.InFlight {
		r.leaseNotice(st)
	}
}

func cmdDecide(r *runner, p *parsed) error {
	if err := noArgs(p, "decide"); err != nil {
		return err
	}
	q, ok := p.get("question")
	if !ok {
		return usagef("decide needs --question; see agent-kanban decide --help")
	}
	opts, rec, err := choiceFlags(p, "decide")
	if err != nil {
		return err
	}
	if len(opts) == 0 {
		return usagef("decide needs 2 to 6 --option flags, got 0")
	}
	st, err := r.board()
	if err != nil {
		return err
	}
	v, err := st.Decide(r.actor, store.NewDecision{Title: p.str("title"), Why: p.str("why"), Question: q,
		Options: opts, Recommend: rec})
	if err != nil {
		return err
	}
	return r.cardOut(v, "k%d waiting on you", v.Card.ID)
}

// choiceFlags reads --option (each with an optional --consequence after it) and --recommend, as
// decide and wait-on-me take them: no options, or 2 to 6, and a recommendation only among them.
func choiceFlags(p *parsed, cmd string) ([]store.NewOption, string, error) {
	opts, err := optionsFrom(p)
	if err != nil {
		return nil, "", err
	}
	if len(opts) == 1 || len(opts) > 6 {
		return nil, "", usagef("%s needs 2 to 6 --option flags, got %d", cmd, len(opts))
	}
	rec := p.str("recommend")
	if strings.TrimSpace(rec) == "" {
		return opts, "", nil
	}
	if len(opts) == 0 {
		return nil, "", usagef("--recommend names one of the --option flags; %s got none", cmd)
	}
	labels := make([]string, len(opts))
	for i, o := range opts {
		labels[i] = o.Label
	}
	given := rec
	rec = recommendID(rec, labels)
	if err := checkRecommend(rec, given, len(opts), labels); err != nil {
		return nil, "", err
	}
	return opts, rec, nil
}

// recommendID reads --recommend 2 as b, the second option, unless an option's label is "2".
func recommendID(rec string, labels []string) string {
	for _, l := range labels {
		if strings.EqualFold(store.OneLine(rec), store.OneLine(l)) {
			return rec
		}
	}
	if n, err := strconv.Atoi(strings.TrimSpace(rec)); err == nil && n >= 1 && n <= 26 {
		return string(rune('a' + n - 1))
	}
	return rec
}

// checkRecommend accepts an option's letter (a for the first option, b for the second, ...) or,
// when labels are known, an option's label. n is the option count, 0 when unknown. A number is
// already a letter (recommendID); given is what the user typed, for the message.
func checkRecommend(rec, given string, n int, labels []string) error {
	r := strings.ToLower(strings.TrimSpace(rec))
	if len(r) == 1 && r[0] >= 'a' && r[0] <= 'f' && (n == 0 || int(r[0]-'a') < n) {
		return nil
	}
	for _, l := range labels {
		if strings.EqualFold(store.OneLine(rec), store.OneLine(l)) {
			return nil
		}
	}
	last := "f"
	if n > 0 {
		last = string(rune('a' + n - 1))
	}
	return usagef("--recommend %q is not an option: use its letter, a to %s, or its number, 1 to %d (a or 1 is the first --option), or its label", given, last, int(last[0]-'a')+1)
}

// clientFlag reads --client; empty means the session's client, else claude.
func (r *runner) clientFlag(p *parsed) (string, error) {
	c, ok := p.get("client")
	if !ok {
		c = r.actor.Client
		if c != "claude" && c != "codex" {
			c = "claude"
		}
		return c, nil
	}
	c = strings.ToLower(strings.TrimSpace(c))
	if c != "claude" && c != "codex" {
		return "", usagef("--client is claude or codex, got %q", c)
	}
	return c, nil
}

func cmdStart(r *runner, p *parsed) error {
	id, err := oneID(p, "start", 0)
	if err != nil {
		return err
	}
	label, model := strings.TrimSpace(p.str("agent")), strings.TrimSpace(p.str("model"))
	if label == "" || model == "" {
		return usagef("start needs --agent LABEL and --model M; brief %d --dispatch --model M prints the exact command", id)
	}
	client, err := r.clientFlag(p)
	if err != nil {
		return err
	}
	agent := store.AgentRef{Label: label, Model: model, Client: client}
	st, err := r.board()
	if err != nil {
		return err
	}
	r.leaseNotice(st)
	v, err := st.Start(r.actor, id, agent, p.str("branch"))
	if store.CodeOf(err) == store.CodeInvalid {
		// The subagent hook starts a card when its agent spawns, so a start by hand for that same
		// agent finds it In flight already: that is success, not a second dispatch.
		if cur, gerr := st.Get(id); gerr == nil && cur.Lane == store.InFlight && cur.Card.Agent != nil && cur.Card.Agent.Label == label {
			v, err = cur, nil
		}
	}
	if err != nil {
		return err
	}
	return r.cardOut(v, "k%d started: %s (%s)", id, v.Card.Agent.Label, v.Card.Agent.Model)
}

func cmdNote(r *runner, p *parsed) error {
	if len(p.pos) < 2 {
		return usagef(`note needs a card id and text: note <id> "TEXT" [--verify pass|fail]`)
	}
	id, err := parseID(p.pos[0])
	if err != nil {
		return err
	}
	verify := ""
	if v, ok := p.get("verify"); ok {
		verify = strings.ToLower(strings.TrimSpace(v))
		if verify != "pass" && verify != "fail" {
			return usagef("--verify is pass or fail, got %q", v)
		}
	}
	st, err := r.board()
	if err != nil {
		return err
	}
	if err := st.Note(r.actor, id, strings.Join(p.pos[1:], " "), verify); err != nil {
		return err
	}
	return r.ok()
}

func cmdPhase(r *runner, p *parsed) error {
	if len(p.pos) != 2 {
		return usagef("phase needs a card id and working, verifying, or landing")
	}
	id, err := parseID(p.pos[0])
	if err != nil {
		return err
	}
	phase := strings.ToLower(strings.TrimSpace(p.pos[1]))
	if phase != store.PhaseWorking && phase != store.PhaseVerifying && phase != store.PhaseLanding {
		return usagef("phase is working, verifying, or landing, got %q", p.pos[1])
	}
	st, err := r.board()
	if err != nil {
		return err
	}
	if err := st.Phase(r.actor, id, phase); err != nil {
		return err
	}
	return r.ok()
}

func cmdLand(r *runner, p *parsed) error {
	id, err := oneID(p, "land", 0)
	if err != nil {
		return err
	}
	commit, hasCommit := p.get("commit")
	path, hasPath := p.get("recorded-in")
	if hasCommit == hasPath {
		return usagef("land takes --commit SHA (a task) or --recorded-in PATH (an answered decision)")
	}
	st, err := r.board()
	if err != nil {
		return err
	}
	if hasPath {
		v, err := st.Record(r.actor, id, path)
		if err != nil {
			return err
		}
		return r.cardOut(v, "k%d recorded in %s", id, *v.Card.Answer.RecordedIn)
	}
	r.leaseNotice(st)
	// A card whose branch is already merged is one the git poller lands by itself. Land it now
	// with the branch tip, as the poller would, so a land that races it records the same commit.
	// The git calls here and for the landing's git summary share one bound.
	ctx, cancel := context.WithTimeout(context.Background(), mergedWait)
	defer cancel()
	if cur, gerr := st.Get(id); gerr == nil && commitRE.MatchString(strings.ToLower(strings.TrimSpace(commit))) {
		if tip, branch, ok := autoland.Tip(ctx, st.Root(), cur); ok {
			v, err := st.LandMerged(r.actor, id, branch, tip)
			if err != nil {
				return err
			}
			if v != nil {
				autoland.Record(ctx, st, v, tip, "")
				return r.cardOut(v, "k%d landed %s, the tip of its merged branch %s (merging lands a card; no land needed)",
					id, shortSHA(tip), branch)
			}
		}
	}
	v, err := st.Land(r.actor, id, commit)
	if err == nil {
		autoland.RecordCommit(ctx, st, v, *v.Card.Landed)
	}
	if store.CodeOf(err) == store.CodeInvalid {
		// The server lands a card once its branch merges into main; landing it by hand as well is
		// not an error. The card keeps the commit that landed it first.
		if cur, gerr := st.Get(id); gerr == nil && store.Landed(cur.Lane) && deref(cur.Card.Outcome) == store.OutcomeLanded {
			return r.cardOut(cur, "k%d already landed %s", id, shortSHA(deref(cur.Card.Landed)))
		}
	}
	if err != nil {
		return err
	}
	return r.cardOut(v, "k%d landed %s", id, shortSHA(*v.Card.Landed))
}

func shortSHA(s string) string {
	if len(s) > 7 {
		return s[:7]
	}
	return s
}

func cmdRequeue(r *runner, p *parsed) error {
	id, err := oneID(p, "requeue", 0)
	if err != nil {
		return err
	}
	st, err := r.board()
	if err != nil {
		return err
	}
	r.noticeIfInFlight(st, id)
	v, err := st.Requeue(r.actor, id)
	if err != nil {
		return err
	}
	return r.cardOut(v, "k%d back in ready", id)
}

func cmdDrop(r *runner, p *parsed) error {
	id, err := oneID(p, "drop", 0)
	if err != nil {
		return err
	}
	st, err := r.board()
	if err != nil {
		return err
	}
	r.noticeIfInFlight(st, id)
	v, err := st.Drop(r.actor, id)
	if err != nil {
		return err
	}
	return r.cardOut(v, "k%d dropped", id)
}

// cmdReviewed is reviewed <id> or reviewed --all: landed cards leave Review for Done, as the
// page's Reviewed buttons do.
func cmdReviewed(r *runner, p *parsed) error {
	all := p.has("all")
	if all && len(p.pos) > 0 {
		return usagef("reviewed takes a card id or --all, not both")
	}
	if !all {
		id, err := oneID(p, "reviewed", 0)
		if err != nil {
			return err
		}
		st, err := r.board()
		if err != nil {
			return err
		}
		v, err := st.Reviewed(r.actor, id)
		if err != nil {
			return err
		}
		return r.cardOut(v, "k%d reviewed", id)
	}
	st, err := r.board()
	if err != nil {
		return err
	}
	ids, err := st.ReviewedAll(r.actor)
	if err != nil {
		return err
	}
	if r.json {
		return r.writeJSON(struct {
			Reviewed []int `json:"reviewed"`
		}{ids})
	}
	if len(ids) == 0 {
		r.printf("nothing in review\n")
		return nil
	}
	r.printf("reviewed %s\n", idList(ids))
	return nil
}

func cmdWaitOnMe(r *runner, p *parsed) error {
	id, err := oneID(p, "wait-on-me", 0)
	if err != nil {
		return err
	}
	reason, ok := p.get("reason")
	if !ok {
		return usagef(`wait-on-me needs --reason "what the card needs from the user"`)
	}
	opts, rec, err := choiceFlags(p, "wait-on-me")
	if err != nil {
		return err
	}
	st, err := r.board()
	if err != nil {
		return err
	}
	r.noticeIfInFlight(st, id)
	v, err := st.WaitOnMeWith(r.actor, id, store.NewAsk{Reason: reason, Options: opts, Recommend: rec})
	if err != nil {
		return err
	}
	return r.cardOut(v, "k%d waiting on you", id)
}

func cmdCheck(r *runner, p *parsed) error {
	if err := noArgs(p, "check"); err != nil {
		return err
	}
	root, err := store.Resolve(r.cwd())
	if err != nil {
		// A folder with .agent-kanban/ but no usable board.json is a broken board, which check
		// reports; with no folder at all there is nothing to check.
		target, terr := store.InitTarget(r.cwd())
		if terr != nil || store.CodeOf(err) != store.CodeNoBoard || !isDir(filepath.Join(target, store.DirName)) {
			return err
		}
		root = target
	}
	rep := store.Check(root)
	if r.json {
		if err := r.writeJSON(rep); err != nil {
			return err
		}
	} else {
		rep.Render(r.out)
	}
	if !rep.OK {
		return errCheckFailed
	}
	return nil
}

// errCheckFailed makes check exit 1 without a second message: the report said it all.
const errCheckFailed = quietExit(1)

func isDir(p string) bool {
	info, err := os.Stat(p)
	return err == nil && info.IsDir()
}

func ageString(d time.Duration) string {
	s := int(d.Seconds())
	switch {
	case s < 60:
		if s < 0 {
			s = 0
		}
		return fmt.Sprintf("%ds", s)
	case s < 3600:
		return fmt.Sprintf("%dm", s/60)
	case s < 86400:
		return fmt.Sprintf("%dh%02dm", s/3600, (s%3600)/60)
	}
	return fmt.Sprintf("%dd%dh", s/86400, (s%86400)/3600)
}

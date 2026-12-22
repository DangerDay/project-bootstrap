package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/DangerDay/agent-skills/tools/internal/kanban/store"
)

// The page's Now panel (CONTRACT.md section 5.3, GET /api/activity): a feed of recent meaningful
// events and today's numbers, from the event log and runtime/costs.json, with no model call.

const (
	// activityTail bounds how much of the event log a request reads: the size the store trims
	// the log at, so in practice the whole log.
	activityTail = 4 << 20
	// activityDefault and activityMax bound ?limit.
	activityDefault = 40
	activityMax     = 200
	// feedTextMax caps an item's text.
	feedTextMax = 120
	// activityMinutes is the sparkline's length.
	activityMinutes = 60
)

// activityItem is one line of the feed.
type activityItem struct {
	At    string `json:"at"`
	Kind  string `json:"kind"`
	Card  int    `json:"card"`
	Title string `json:"title"`
	Text  string `json:"text"`
}

// orchestratorView is the orchestrator's session for the Status panel: its recorded state, or
// offline when no live lease holds the board.
type orchestratorView struct {
	State      string `json:"state"`
	Client     string `json:"client"`
	LastTool   string `json:"last_tool"`
	LastTarget string `json:"last_target"`
	LastAt     string `json:"last_at"`
	Since      string `json:"since"`
}

// minuteBucket counts activity events in one minute: agents' tool calls and the orchestrator's
// (each throttled to one per 10 s, so a count shows presence more than volume).
type minuteBucket struct {
	T            string `json:"t"`
	Agents       int    `json:"agents"`
	Orchestrator int    `json:"orchestrator"`
}

// activityToday is today's numbers, since local midnight on the server.
type activityToday struct {
	Landed     int      `json:"landed"`
	Reviewed   int      `json:"reviewed"`
	InReview   int      `json:"in_review"`
	VerifyPass int      `json:"verify_pass"`
	VerifyFail int      `json:"verify_fail"`
	Tokens     int64    `json:"tokens"`
	USD        *float64 `json:"usd"`
}

func (s *server) activity(w http.ResponseWriter, r *http.Request) error {
	limit := activityDefault
	if q := r.URL.Query().Get("limit"); q != "" {
		n, err := strconv.Atoi(q)
		if err != nil || n < 1 || n > activityMax {
			return badRequest("limit is 1 to %d, got %q", activityMax, q)
		}
		limit = n
	}
	evs, err := s.st.TailEvents(activityTail)
	if err != nil {
		return err
	}
	sn, err := s.st.Snapshot()
	if err != nil {
		return err
	}
	now := s.now().Local()
	midnight := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	res := struct {
		Recent       []activityItem   `json:"recent"`
		Today        activityToday    `json:"today"`
		Orchestrator orchestratorView `json:"orchestrator"`
		Minutes      []minuteBucket   `json:"minutes"`
		Usage        map[string]any   `json:"usage"`
		Branches     []branchView     `json:"branches"`
	}{Recent: []activityItem{}, Orchestrator: orchestratorOf(sn), Usage: store.PublicUsage(s.st.ReadUsage()),
		Branches: s.branchList()}
	res.Today.InReview = len(sn.Board.Lanes.Review)
	// Minute buckets, oldest first, the last one the current minute (UTC).
	last := now.UTC().Truncate(time.Minute)
	first := last.Add(-(activityMinutes - 1) * time.Minute)
	res.Minutes = make([]minuteBucket, activityMinutes)
	for i := range res.Minutes {
		res.Minutes[i].T = first.Add(time.Duration(i) * time.Minute).Format(time.RFC3339)
	}
	for i := len(evs) - 1; i >= 0; i-- {
		ev := evs[i]
		if it, ok := feedItem(ev); ok && len(res.Recent) < limit {
			res.Recent = append(res.Recent, it)
		}
		at, err := time.Parse(time.RFC3339Nano, ev.At)
		if err != nil {
			continue
		}
		if m := int(at.UTC().Truncate(time.Minute).Sub(first) / time.Minute); m >= 0 && m < activityMinutes {
			switch ev.Type {
			case "agent.activity":
				res.Minutes[m].Agents++
			case "orchestrator.activity":
				res.Minutes[m].Orchestrator++
			}
		}
		if at.Before(midnight) {
			continue
		}
		var d struct {
			Cause  string `json:"cause"`
			Status string `json:"status"`
		}
		json.Unmarshal(ev.Data, &d)
		switch {
		case ev.Type == "card.moved" && d.Cause == "land":
			res.Today.Landed++
		case ev.Type == "card.moved" && d.Cause == "reviewed":
			res.Today.Reviewed++
		case ev.Type == "verify.result" && d.Status == "pass":
			res.Today.VerifyPass++
		case ev.Type == "verify.result" && d.Status == "fail":
			res.Today.VerifyFail++
		}
	}
	var dc store.DayCosts
	if s.st.ReadRuntime("costs.json", &dc) == nil {
		day := dc.Days[now.Format("2006-01-02")]
		res.Today.Tokens = day.Tokens
		if day.USD > 0 {
			usd := day.USD
			res.Today.USD = &usd
		}
	}
	s.writeJSON(w, http.StatusOK, res)
	return nil
}

// orchestratorOf is the orchestrator's state: offline without a live lease (since its last
// recorded activity), idle for a lease holder whose session recorded nothing yet, else what its
// hooks recorded.
func orchestratorOf(sn *store.Snapshot) orchestratorView {
	var o *store.OrchestratorActivity
	if sn.Live != nil {
		o = sn.Live.Orchestrator
	}
	ls := sn.Lease
	switch {
	case !ls.Connected && o == nil:
		return orchestratorView{State: "offline"}
	case !ls.Connected:
		return orchestratorView{State: "offline", Client: o.Client, LastTool: o.LastTool, LastTarget: o.LastTarget, LastAt: o.LastAt, Since: o.LastAt}
	case o == nil || o.Session != ls.Session:
		return orchestratorView{State: "idle", Client: ls.Client, LastAt: ls.Heartbeat, Since: ls.Since}
	}
	return orchestratorView{State: o.State, Client: o.Client, LastTool: o.LastTool, LastTarget: o.LastTarget, LastAt: o.LastAt, Since: o.Since}
}

// feedItem is the feed's line for ev, when it is one the Status panel shows: a card started,
// landed, reviewed, sent back, dropped, or requeued; a verify result; a decision posted or
// answered, or a waiting task answered; an agent stopped. The SSE stream carries the same item as
// data.activity (sse.go).
func feedItem(ev store.Event) (activityItem, bool) {
	var d struct {
		Cause  string `json:"cause"`
		Commit string `json:"commit"`
		Status string `json:"status"`
		Text   string `json:"text"`
		View   *struct {
			Title string `json:"title"`
			Agent *struct {
				Label string `json:"label"`
			} `json:"agent"`
			ReopenedFrom *int `json:"reopened_from"`
		} `json:"view"`
		Answer *struct {
			Option string `json:"option"`
			Label  string `json:"label"`
		} `json:"answer"`
		Reply *struct {
			Label string `json:"label"`
			Note  string `json:"note"`
		} `json:"reply"`
		Agent json.RawMessage `json:"agent"`
	}
	if json.Unmarshal(ev.Data, &d) != nil {
		return activityItem{}, false
	}
	it := activityItem{At: ev.At, Card: ev.Card}
	if d.View != nil {
		it.Title = d.View.Title
	}
	k := fmt.Sprintf("k%d", ev.Card)
	switch ev.Type {
	case "card.moved":
		switch d.Cause {
		case "start":
			it.Kind, it.Text = "started", k+" started"
			if d.View != nil && d.View.Agent != nil && d.View.Agent.Label != "" {
				it.Text += ": " + d.View.Agent.Label
			}
		case "land":
			it.Kind, it.Text = "landed", k+" landed "+short(d.Commit)
		case "reviewed":
			it.Kind, it.Text = "reviewed", k+" reviewed"
		case "answer":
			it.Kind, it.Text = "answered", k+" answered"
			if d.Answer != nil {
				it.Text += ": " + firstOf(d.Answer.Label, d.Answer.Option)
			}
		case "reply":
			it.Kind, it.Text = "answered", k+" answered"
			if d.Reply != nil {
				it.Text += ": " + firstOf(d.Reply.Label, d.Reply.Note)
			}
		case "drop":
			it.Kind, it.Text = "dropped", k+" dropped"
		case "requeue":
			it.Kind, it.Text = "requeued", k+" requeued"
		default:
			return activityItem{}, false
		}
	case "card.created":
		switch d.Cause {
		case "sendback":
			it.Kind, it.Text = "sendback", k+" sent back"
			if d.View != nil && d.View.ReopenedFrom != nil {
				it.Text = fmt.Sprintf("k%d sent back as %s", *d.View.ReopenedFrom, k)
			}
		case "decide":
			it.Kind, it.Text = "decision", k+" decision: "+it.Title
		default:
			return activityItem{}, false
		}
	case "verify.result":
		it.Kind, it.Text = "verify", "verify "+d.Status+": "+d.Text
	case "agent.stopped":
		var a struct {
			Label  string `json:"label"`
			Tokens int64  `json:"tokens"`
		}
		json.Unmarshal(d.Agent, &a)
		who := firstOf(a.Label, "an agent")
		if ev.Card > 0 {
			who = k + " " + who
		}
		it.Kind, it.Text = "agent_stopped", who+" stopped"
		if a.Tokens > 0 {
			it.Text += ", " + tokenCount(a.Tokens) + " tokens"
		}
	default:
		return activityItem{}, false
	}
	it.Text = store.OneLine(it.Text)
	if utf8.RuneCountInString(it.Text) > feedTextMax {
		it.Text = string([]rune(it.Text)[:feedTextMax-3]) + "..."
	}
	return it, true
}

func short(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}

func firstOf(ss ...string) string {
	for _, s := range ss {
		if strings.TrimSpace(s) != "" {
			return s
		}
	}
	return ""
}

// tokenCount is 950, 95.4k, or 1.2M.
func tokenCount(n int64) string {
	switch {
	case n >= 1_000_000:
		return strconv.FormatFloat(float64(n)/1_000_000, 'f', 1, 64) + "M"
	case n >= 1000:
		return strconv.FormatFloat(float64(n)/1000, 'f', 1, 64) + "k"
	}
	return strconv.FormatInt(n, 10)
}

package store

import (
	"encoding/json"
	"math/rand"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

// checkBoardFixture is a valid board with a card in every lane and both kinds:
// k1 ready draft, k2 ready (waits on k1), k3 in flight, k4 waiting task, k5 waiting decision,
// k6 done landed, k7 done answered decision.
func checkBoardFixture(t *testing.T) *Store {
	t.Helper()
	s, _ := newBoard(t)
	d := addDraft(t, s, "draft")
	addReady(t, s, "ready", d)
	flying := addReady(t, s, "flying")
	startCard(t, s, flying)
	waiting := addReady(t, s, "waiting")
	must(s.WaitOnMe(cliActor, waiting, "which name"))
	addDecision(t, s)
	landed := addReady(t, s, "landed")
	startCard(t, s, landed)
	must(s.Land(cliActor, landed, "abcdef1"))
	answered := addDecision(t, s)
	must(s.Answer(uiActor, answered, "b", "ok"))
	return s
}

// editJSON rewrites a file through a generic map, keeping it otherwise canonical-looking.
func editJSON(t *testing.T, path string, fn func(m map[string]any)) {
	t.Helper()
	var m map[string]any
	mustOK(t, json.Unmarshal(must(os.ReadFile(path)), &m))
	fn(m)
	data := must(json.MarshalIndent(m, "", "  "))
	mustOK(t, os.WriteFile(path, append(data, '\n'), 0o644))
}

func TestCheckCleanBoard(t *testing.T) {
	s := checkBoardFixture(t)
	r := Check(s.Root())
	if !r.OK || len(r.Findings) != 0 || r.Cards != 7 {
		t.Fatalf("clean board: %+v", r)
	}
	var out strings.Builder
	r.Render(&out)
	if out.String() != "CHECK: PASS (0 failures, 0 warnings, 7 cards)\n" {
		t.Fatalf("render = %q", out.String())
	}
}

func TestCheckFindings(t *testing.T) {
	cases := []struct {
		code   string
		level  string
		break_ func(t *testing.T, s *Store)
	}{
		{"KANBAN_NO_BOARD", "FAIL", func(t *testing.T, s *Store) { mustOK(t, os.Remove(s.path("board.json"))) }},
		{"KANBAN_BAD_JSON", "FAIL", func(t *testing.T, s *Store) { writeFile(t, s.cardPath(2), "{oops") }},
		{"KANBAN_BAD_JSON", "FAIL", func(t *testing.T, s *Store) {
			editJSON(t, s.cardPath(2), func(m map[string]any) { m["color"] = "red" })
		}},
		{"KANBAN_BAD_JSON", "FAIL", func(t *testing.T, s *Store) {
			editJSON(t, s.cardPath(2), func(m map[string]any) { delete(m, "scope") })
		}},
		{"KANBAN_BAD_JSON", "FAIL", func(t *testing.T, s *Store) {
			editJSON(t, s.path("board.json"), func(m map[string]any) { m["next_id"] = "eight" })
		}},
		{"KANBAN_SCHEMA", "FAIL", func(t *testing.T, s *Store) {
			editJSON(t, s.cardPath(2), func(m map[string]any) { m["schema"] = Schema + 1 })
		}},
		{"KANBAN_SCHEMA", "FAIL", func(t *testing.T, s *Store) {
			editJSON(t, s.path("board.json"), func(m map[string]any) { m["schema"] = 0 })
		}},
		{"KANBAN_NOT_CANONICAL", "WARN", func(t *testing.T, s *Store) {
			data := must(os.ReadFile(s.cardPath(2)))
			mustOK(t, os.WriteFile(s.cardPath(2), []byte(strings.ReplaceAll(string(data), "  ", "\t")), 0o644))
		}},
		{"KANBAN_DUPLICATE_ID", "FAIL", func(t *testing.T, s *Store) {
			editJSON(t, s.path("board.json"), func(m map[string]any) {
				lanes := m["lanes"].(map[string]any)
				lanes["ready"] = append(lanes["ready"].([]any), float64(3))
			})
		}},
		{"KANBAN_MISSING_CARD", "FAIL", func(t *testing.T, s *Store) { mustOK(t, os.Remove(s.cardPath(2))) }},
		{"KANBAN_ORPHAN_CARD", "FAIL", func(t *testing.T, s *Store) {
			data := must(os.ReadFile(s.cardPath(2)))
			writeFile(t, s.cardPath(40), strings.Replace(string(data), `"id": 2,`, `"id": 40,`, 1))
			editJSON(t, s.path("board.json"), func(m map[string]any) { m["next_id"] = 41 })
		}},
		{"KANBAN_ID_MISMATCH", "FAIL", func(t *testing.T, s *Store) {
			editJSON(t, s.cardPath(2), func(m map[string]any) { m["id"] = 9 })
		}},
		{"KANBAN_NEXT_ID", "FAIL", func(t *testing.T, s *Store) {
			editJSON(t, s.path("board.json"), func(m map[string]any) { m["next_id"] = 3 })
		}},
		{"KANBAN_KIND", "FAIL", func(t *testing.T, s *Store) {
			editJSON(t, s.cardPath(2), func(m map[string]any) { m["kind"] = "epic" })
		}},
		{"KANBAN_KIND_LANE", "FAIL", func(t *testing.T, s *Store) {
			editJSON(t, s.path("board.json"), func(m map[string]any) {
				lanes := m["lanes"].(map[string]any)
				lanes["ready"] = append(lanes["ready"].([]any), float64(5))
				lanes["waiting_on_me"] = []any{float64(4)}
			})
		}},
		{"KANBAN_REQUIRED", "FAIL", func(t *testing.T, s *Store) {
			editJSON(t, s.cardPath(2), func(m map[string]any) { m["goal"] = "" })
		}},
		{"KANBAN_REQUIRED", "FAIL", func(t *testing.T, s *Store) {
			editJSON(t, s.cardPath(4), func(m map[string]any) { m["ask"] = nil })
		}},
		{"KANBAN_REQUIRED", "FAIL", func(t *testing.T, s *Store) {
			editJSON(t, s.cardPath(3), func(m map[string]any) { m["agent"] = nil })
		}},
		{"KANBAN_REQUIRED", "FAIL", func(t *testing.T, s *Store) {
			editJSON(t, s.cardPath(6), func(m map[string]any) { m["outcome"] = nil })
		}},
		{"KANBAN_FIELD", "FAIL", func(t *testing.T, s *Store) {
			editJSON(t, s.cardPath(2), func(m map[string]any) { m["why"] = "two\nlines" })
		}},
		{"KANBAN_FIELD", "FAIL", func(t *testing.T, s *Store) {
			editJSON(t, s.cardPath(6), func(m map[string]any) { m["landed"] = "not-a-sha" })
		}},
		{"KANBAN_FIELD", "FAIL", func(t *testing.T, s *Store) {
			editJSON(t, s.cardPath(5), func(m map[string]any) { m["recommendation"] = "z" })
		}},
		{"KANBAN_FIELD", "FAIL", func(t *testing.T, s *Store) {
			editJSON(t, s.cardPath(2), func(m map[string]any) { m["outcome"] = "landed" })
		}},
		// A task's options: 2 to 6 of them, only with an ask, and a reply only once it left waiting.
		{"KANBAN_FIELD", "FAIL", func(t *testing.T, s *Store) {
			editJSON(t, s.cardPath(4), func(m map[string]any) {
				m["options"] = []any{map[string]any{"id": "a", "label": "only", "consequence": ""}}
			})
		}},
		{"KANBAN_FIELD", "FAIL", func(t *testing.T, s *Store) {
			editJSON(t, s.cardPath(2), func(m map[string]any) { m["recommendation"] = "a" })
		}},
		{"KANBAN_FIELD", "FAIL", func(t *testing.T, s *Store) {
			editJSON(t, s.cardPath(4), func(m map[string]any) {
				m["reply"] = map[string]any{"option": nil, "note": "yes", "answered": "2026-10-02T14:00:00Z"}
			})
		}},
		{"KANBAN_FIELD", "FAIL", func(t *testing.T, s *Store) {
			editJSON(t, s.cardPath(2), func(m map[string]any) {
				m["ask"] = "which?"
				m["reply"] = map[string]any{"option": "c", "note": "", "answered": "2026-10-02T14:00:00Z"}
			})
		}},
		{"KANBAN_BADGE", "FAIL", func(t *testing.T, s *Store) {
			editJSON(t, s.cardPath(2), func(m map[string]any) { m["badges"] = []any{"blocked"} })
		}},
		{"KANBAN_BADGE", "FAIL", func(t *testing.T, s *Store) {
			editJSON(t, s.cardPath(6), func(m map[string]any) { m["badges"] = []any{"draft"} })
		}},
		{"KANBAN_WAITS_ON", "FAIL", func(t *testing.T, s *Store) {
			editJSON(t, s.cardPath(2), func(m map[string]any) { m["waits_on"] = []any{float64(2)} })
		}},
		{"KANBAN_WAITS_ON", "FAIL", func(t *testing.T, s *Store) {
			editJSON(t, s.cardPath(1), func(m map[string]any) { m["waits_on"] = []any{float64(2)} })
		}},
		{"KANBAN_WAITS_ON_MISSING", "WARN", func(t *testing.T, s *Store) {
			editJSON(t, s.cardPath(2), func(m map[string]any) { m["waits_on"] = []any{float64(30)} })
		}},
		{"KANBAN_DONE_LIMIT", "WARN", func(t *testing.T, s *Store) {
			editJSON(t, s.path("board.json"), func(m map[string]any) {
				lanes := m["lanes"].(map[string]any)
				done := lanes["done"].([]any)
				for i := 100; i < 100+DoneLimit; i++ {
					done = append(done, float64(i))
					data := must(os.ReadFile(s.cardPath(6)))
					writeFile(t, s.cardPath(i), strings.Replace(string(data), `"id": 6,`, `"id": `+strconv.Itoa(i)+`,`, 1))
				}
				lanes["done"] = done
				m["next_id"] = 1000
			})
		}},
		{"KANBAN_SETTINGS", "FAIL", func(t *testing.T, s *Store) {
			editJSON(t, s.path("board.json"), func(m map[string]any) {
				m["cats"] = []any{map[string]any{"name": "Rex", "coat": "plaid", "personality": "sleepy"}}
			})
		}},
		{"KANBAN_STRAY_FILE", "WARN", func(t *testing.T, s *Store) { writeFile(t, s.path("cards", "notes.txt"), "hi") }},
		{"KANBAN_STRAY_FILE", "WARN", func(t *testing.T, s *Store) { writeFile(t, s.path("cards", "12.json"), "{}") }},
		{"KANBAN_STRAY_FILE", "WARN", func(t *testing.T, s *Store) {
			writeFile(t, s.path("cards", ".0002.json.tmp-123"), "{}")
		}},
		{"KANBAN_SECRET", "WARN", func(t *testing.T, s *Store) {
			editJSON(t, s.cardPath(2), func(m map[string]any) {
				m["why"] = "token ghp_" + strings.Repeat("a1B2", 9) + " leaked"
			})
		}},
	}
	for _, tc := range cases {
		t.Run(tc.code, func(t *testing.T) {
			s := checkBoardFixture(t)
			tc.break_(t, s)
			r := Check(s.Root())
			var hit *Finding
			for i, f := range r.Findings {
				if f.Code == tc.code {
					hit = &r.Findings[i]
				}
			}
			if hit == nil {
				t.Fatalf("want %s, got %+v", tc.code, r.Findings)
			}
			if hit.Level != tc.level || !strings.HasPrefix(hit.Path, DirName+"/") || hit.Message == "" {
				t.Fatalf("finding = %+v", hit)
			}
			if r.OK != (tc.level == "WARN") {
				t.Fatalf("OK = %v with findings %+v", r.OK, r.Findings)
			}
			var out strings.Builder
			r.Render(&out)
			if !strings.Contains(out.String(), hit.Level+" "+tc.code+" "+hit.Path+" - ") ||
				!strings.Contains(out.String(), "CHECK: ") {
				t.Fatalf("render:\n%s", out.String())
			}
		})
	}
}

// A CRLF checkout of a canonical board is not a hand edit.
func TestCheckToleratesCRLF(t *testing.T) {
	s := checkBoardFixture(t)
	for _, p := range []string{s.path("board.json"), s.cardPath(2)} {
		data := string(must(os.ReadFile(p)))
		mustOK(t, os.WriteFile(p, []byte(strings.ReplaceAll(data, "\n", "\r\n")), 0o644))
	}
	if r := Check(s.Root()); !r.OK || len(r.Findings) != 0 {
		t.Fatalf("CRLF board: %+v", r.Findings)
	}
}

// Random operation sequences never leave a board that fails check, and every refusal is a
// store error rather than a crash or a half-written board.
func TestRandomOperationsKeepBoardValid(t *testing.T) {
	for seed := int64(1); seed <= 6; seed++ {
		s, c := newBoard(t)
		rng := rand.New(rand.NewSource(seed))
		ids := []int{}
		pick := func() int {
			if len(ids) == 0 {
				return 1
			}
			return ids[rng.Intn(len(ids))]
		}
		actors := []Actor{cliActor, uiActor, orchActor, otherActor}
		for step := 0; step < 160; step++ {
			c.add(37 * time.Second)
			a := actors[rng.Intn(len(actors))]
			var err error
			switch rng.Intn(17) {
			case 0, 1:
				var v *View
				v, err = s.Add(a, NewTask{Title: "t", Goal: "g", DoneWhen: []string{"d"}, Draft: rng.Intn(3) == 0, Top: rng.Intn(2) == 0})
				if err == nil {
					ids = append(ids, v.Card.ID)
				}
			case 2:
				var v *View
				v, err = s.Decide(a, NewDecision{Question: "q?", Options: []NewOption{{Label: "a"}, {Label: "b"}}})
				if err == nil {
					ids = append(ids, v.Card.ID)
				}
			case 3:
				_, err = s.MarkReady(a, pick())
			case 4:
				_, err = s.Start(a, pick(), AgentRef{Label: "k-x-m", Model: "m"}, "br")
			case 5:
				_, err = s.Land(a, pick(), "abcdef1")
			case 6:
				_, err = s.Requeue(a, pick())
			case 7:
				_, err = s.Drop(a, pick())
			case 8:
				if rng.Intn(2) == 0 {
					_, err = s.WaitOnMe(a, pick(), "why")
				} else {
					_, err = s.WaitOnMeWith(a, pick(), NewAsk{Reason: "which?", Options: []NewOption{{Label: "x"}, {Label: "y"}}, Recommend: "a"})
				}
			case 9:
				_, err = s.Answer(a, pick(), "a", "")
			case 10:
				_, err = s.Reopen(a, pick())
			case 11:
				_, err = s.Reorder(a, pick(), pick())
			case 12:
				w := []int{pick()}
				_, err = s.Edit(a, pick(), Patch{WaitsOn: &w}, nil, "")
			case 13:
				err = s.Delete(a, pick())
			case 14:
				_, err = s.RequestStop(a, pick(), "drop")
			case 15:
				err = s.Note(a, pick(), "n", "")
			case 16:
				if rng.Intn(2) == 0 {
					_, err = s.Reply(a, pick(), "b", "")
				} else {
					_, err = s.Reply(a, pick(), "", "go ahead")
				}
			}
			if err != nil && CodeOf(err) == CodeInternal {
				t.Fatalf("seed %d step %d: internal error %v", seed, step, err)
			}
			if r := Check(s.Root()); !r.OK || r.Warnings != 0 {
				t.Fatalf("seed %d step %d: board fails check: %+v", seed, step, r.Findings)
			}
		}
	}
}

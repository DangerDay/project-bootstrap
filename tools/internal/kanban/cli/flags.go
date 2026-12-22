package cli

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/DangerDay/agent-skills/tools/internal/kanban/store"
)

// flagSpec says which flags a command accepts: true for a flag that takes a value, false for a
// switch. Global flags are added to every spec.
type flagSpec map[string]bool

var globalFlags = flagSpec{"json": false, "dir": true, "no-server": false, "help": false}

// flagVal is one flag as given. Order matters: --source attaches to the --constraint before it
// and --consequence to the --option before it.
type flagVal struct {
	name  string
	value string
}

// parsed is a command line: positional arguments and flags in the order given.
type parsed struct {
	pos   []string
	flags []flagVal
}

// parseArgs reads flags anywhere among the positional arguments. Both --name value and
// --name=value work; -- ends the flags; -h is --help.
func parseArgs(args []string, spec flagSpec) (*parsed, error) {
	p := &parsed{}
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			p.pos = append(p.pos, args[i+1:]...)
			break
		}
		if a == "-h" {
			a = "--help"
		}
		if !strings.HasPrefix(a, "--") || len(a) == 2 {
			p.pos = append(p.pos, a)
			continue
		}
		name, value, inline := strings.Cut(a[2:], "=")
		takes, ok := spec[name]
		if !ok {
			takes, ok = globalFlags[name]
		}
		if !ok {
			return nil, usagef("unknown flag --%s", name)
		}
		switch {
		case !takes && inline:
			return nil, usagef("--%s takes no value", name)
		case takes && !inline:
			if i+1 >= len(args) {
				return nil, usagef("--%s needs a value", name)
			}
			i++
			value = args[i]
		}
		p.flags = append(p.flags, flagVal{name: name, value: value})
	}
	return p, nil
}

func (p *parsed) has(name string) bool {
	for _, f := range p.flags {
		if f.name == name {
			return true
		}
	}
	return false
}

// get is the last value given for name.
func (p *parsed) get(name string) (string, bool) {
	v, ok := "", false
	for _, f := range p.flags {
		if f.name == name {
			v, ok = f.value, true
		}
	}
	return v, ok
}

func (p *parsed) str(name string) string {
	v, _ := p.get(name)
	return v
}

// all is every value given for name, in order.
func (p *parsed) all(name string) []string {
	var out []string
	for _, f := range p.flags {
		if f.name == name {
			out = append(out, f.value)
		}
	}
	return out
}

// usagef is a bad_request error: exit 2.
func usagef(format string, args ...any) error {
	return &store.Error{Code: store.CodeBadRequest, Message: fmt.Sprintf(format, args...)}
}

// parseID reads a card id given as 12 or k12.
func parseID(s string) (int, error) {
	t := strings.TrimSpace(s)
	if len(t) > 1 && (t[0] == 'k' || t[0] == 'K') {
		t = t[1:]
	}
	n, err := strconv.Atoi(t)
	if err != nil || n < 1 || n > 999999999 {
		return 0, usagef("%q is not a card id (use 12 or k12)", s)
	}
	return n, nil
}

// parseIDs reads repeated id flags; each value may hold several ids separated by commas or
// spaces.
func parseIDs(values []string) ([]int, error) {
	out := []int{}
	for _, v := range values {
		for _, part := range strings.FieldsFunc(v, func(r rune) bool { return r == ',' || r == ' ' }) {
			id, err := parseID(part)
			if err != nil {
				return nil, err
			}
			out = append(out, id)
		}
	}
	return out, nil
}

// oneID is the single card id a command takes as its first positional argument.
func oneID(p *parsed, cmd string, extra int) (int, error) {
	if len(p.pos) == 0 {
		return 0, usagef("%s needs a card id; see agent-kanban %s --help", cmd, cmd)
	}
	if extra >= 0 && len(p.pos) > 1+extra {
		return 0, usagef("%s takes one card id, got %q; see agent-kanban %s --help", cmd, strings.Join(p.pos, " "), cmd)
	}
	return parseID(p.pos[0])
}

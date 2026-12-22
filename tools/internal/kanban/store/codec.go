package store

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"reflect"
	"sort"
	"strings"
)

// encodeCanonical is the one serialization of committed files: fields in struct order, two-space
// indent, one array item per line, no HTML escaping, trailing newline.
func encodeCanonical(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// encodeCompact is one JSON line without HTML escaping and without the trailing newline.
func encodeCompact(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimRight(buf.Bytes(), "\n"), nil
}

// parseObject reads one JSON object, tolerating a BOM and rejecting trailing data.
func parseObject(data []byte) (map[string]any, error) {
	data = bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF})
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, fmt.Errorf("not valid JSON: %v", err)
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, fmt.Errorf("not valid JSON: more data after the top-level value")
	}
	obj, ok := v.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("the top level must be an object")
	}
	return obj, nil
}

// strictDecode decodes obj into v, which must be a pointer to a struct. Every json-tagged field
// must be present, only pointer fields may be null, and no other key may appear, at every level.
// Messages name the offending path, such as options[1].label.
func strictDecode(obj map[string]any, v any) error {
	if err := shapeCheck(obj, reflect.TypeOf(v).Elem(), ""); err != nil {
		return err
	}
	raw, err := json.Marshal(obj)
	if err != nil {
		return err
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return fmt.Errorf("wrong type: %v", typeErrorText(err))
	}
	return nil
}

func typeErrorText(err error) string {
	var te *json.UnmarshalTypeError
	if errors.As(err, &te) {
		field := te.Field
		if field == "" {
			field = "value"
		}
		return fmt.Sprintf("%s holds a %s, not a %s", field, te.Value, jsonTypeName(te.Type))
	}
	return err.Error()
}

func jsonTypeName(t reflect.Type) string {
	switch t.Kind() {
	case reflect.String:
		return "string"
	case reflect.Int, reflect.Int64, reflect.Int32:
		return "integer"
	case reflect.Float64, reflect.Float32:
		return "number"
	case reflect.Bool:
		return "boolean"
	case reflect.Slice:
		return "array"
	case reflect.Struct, reflect.Map:
		return "object"
	}
	return t.String()
}

func shapeCheck(v any, t reflect.Type, path string) error {
	name := path
	if name == "" {
		name = "the file"
	}
	if t.Kind() == reflect.Ptr {
		if v == nil {
			return nil
		}
		return shapeCheck(v, t.Elem(), path)
	}
	switch t.Kind() {
	case reflect.Struct:
		obj, ok := v.(map[string]any)
		if !ok {
			return fmt.Errorf("%s must be an object", name)
		}
		known := map[string]bool{}
		var missing []string
		for i := 0; i < t.NumField(); i++ {
			f := t.Field(i)
			key := strings.Split(f.Tag.Get("json"), ",")[0]
			if key == "" || key == "-" {
				continue
			}
			known[key] = true
			child := key
			if path != "" {
				child = path + "." + key
			}
			val, present := obj[key]
			if !present {
				missing = append(missing, child)
				continue
			}
			if val == nil && f.Type.Kind() != reflect.Ptr {
				return fmt.Errorf("%s must not be null", child)
			}
			if err := shapeCheck(val, f.Type, child); err != nil {
				return err
			}
		}
		if len(missing) > 0 {
			return fmt.Errorf("missing %s", strings.Join(missing, ", "))
		}
		var unknown []string
		for k := range obj {
			if !known[k] {
				if path != "" {
					k = path + "." + k
				}
				unknown = append(unknown, k)
			}
		}
		if len(unknown) > 0 {
			sort.Strings(unknown)
			return fmt.Errorf("unknown key %s", strings.Join(unknown, ", "))
		}
	case reflect.Slice:
		arr, ok := v.([]any)
		if !ok {
			return fmt.Errorf("%s must be an array", name)
		}
		for i, item := range arr {
			child := fmt.Sprintf("%s[%d]", path, i)
			if item == nil && t.Elem().Kind() != reflect.Ptr {
				return fmt.Errorf("%s must not be null", child)
			}
			if err := shapeCheck(item, t.Elem(), child); err != nil {
				return err
			}
		}
	}
	return nil
}

// schemaVersion is the schema this binary writes. It is a variable only so tests can exercise
// migration; production code never changes it.
var schemaVersion = Schema

// Migrations step a file's generic object from schema N to N+1, keyed by N. A bump that only
// adds keys fills them with their defaults here.
var (
	boardMigrations = map[int]func(map[string]any) error{
		1: func(map[string]any) error { return nil }, // schema 2 changed cards only
		2: addReview,
		3: func(map[string]any) error { return nil }, // schema 4 changed cards only
	}
	cardMigrations = map[int]func(map[string]any) error{
		1: addStartHere,
		2: func(map[string]any) error { return nil }, // schema 3 changed the board only
		3: addTaskOptions,
	}
)

// addTaskOptions is cards 3 to 4: task cards gain options [], recommendation null, and reply null,
// so a task waiting on the user can offer choices and keep the answer.
func addTaskOptions(obj map[string]any) error {
	if kind, _ := obj["kind"].(string); kind == string(KindTask) {
		if _, ok := obj["options"]; !ok {
			obj["options"] = []any{}
		}
		for _, k := range []string{"recommendation", "reply"} {
			if _, ok := obj[k]; !ok {
				obj[k] = nil
			}
		}
	}
	return nil
}

// addReview is board 2 to 3: an empty review lane, and settings.review on, so landed tasks go to
// Review from now on. Done keeps the cards it holds.
func addReview(obj map[string]any) error {
	if lanes, ok := obj["lanes"].(map[string]any); ok {
		if v, has := lanes["review"]; !has || v == nil {
			lanes["review"] = []any{}
		}
	}
	if settings, ok := obj["settings"].(map[string]any); ok {
		if _, has := settings["review"]; !has {
			settings["review"] = true
		}
	}
	return nil
}

// addStartHere is cards 1 to 2: task cards gain an empty start_here.
func addStartHere(obj map[string]any) error {
	if kind, _ := obj["kind"].(string); kind == string(KindTask) {
		if _, ok := obj["start_here"]; !ok {
			obj["start_here"] = []any{}
		}
	}
	return nil
}

// schemaOf reads obj's schema: an integer, 1 or more.
func schemaOf(obj map[string]any) (int, error) {
	n, ok := obj["schema"].(json.Number)
	if !ok {
		return 0, fmt.Errorf("schema must be an integer, 1 or higher")
	}
	i, err := n.Int64()
	if err != nil || i < 1 {
		return 0, fmt.Errorf("schema must be an integer, 1 or higher, got %s", n)
	}
	return int(i), nil
}

// migrate brings obj up to schemaVersion. It returns the schema the file had.
func migrate(obj map[string]any, steps map[int]func(map[string]any) error, what string) (int, error) {
	from, err := schemaOf(obj)
	if err != nil {
		return 0, &Error{Code: CodeSchema, Message: what + ": " + err.Error()}
	}
	if from > schemaVersion {
		return from, &Error{Code: CodeSchema, Message: fmt.Sprintf(
			"%s has schema %d, newer than this agent-kanban (schema %d); update the agent-kanban skill", what, from, schemaVersion)}
	}
	for v := from; v < schemaVersion; v++ {
		step, ok := steps[v]
		if !ok {
			return from, &Error{Code: CodeSchema, Message: fmt.Sprintf("%s: no migration from schema %d", what, v)}
		}
		if err := step(obj); err != nil {
			return from, &Error{Code: CodeSchema, Message: fmt.Sprintf("%s: migrating from schema %d: %v", what, v, err)}
		}
		obj["schema"] = json.Number(fmt.Sprint(v + 1))
	}
	return from, nil
}

// decodeBoard parses board.json bytes, migrating older schemas in memory.
func decodeBoard(data []byte) (*Board, int, error) {
	obj, err := parseObject(data)
	if err != nil {
		return nil, 0, errorf(CodeInternal, "board.json is %v; run agent-kanban check", err)
	}
	from, err := migrate(obj, boardMigrations, "board.json")
	if err != nil {
		return nil, from, err
	}
	var b Board
	if err := strictDecode(obj, &b); err != nil {
		return nil, from, errorf(CodeInternal, "board.json: %v; run agent-kanban check", err)
	}
	for _, lane := range AllLanes {
		b.Lanes.set(lane, b.Lanes.Get(lane))
	}
	if b.Cats == nil {
		b.Cats = []Cat{}
	}
	return &b, from, nil
}

// decodeCard parses a card file's bytes, migrating older schemas in memory. rel names the file
// in messages.
func decodeCard(data []byte, rel string) (*Card, int, error) {
	obj, err := parseObject(data)
	if err != nil {
		return nil, 0, errorf(CodeInternal, "%s is %v; run agent-kanban check", rel, err)
	}
	from, err := migrate(obj, cardMigrations, rel)
	if err != nil {
		return nil, from, err
	}
	kind, _ := obj["kind"].(string)
	switch Kind(kind) {
	case KindTask:
		var f taskFile
		if err := strictDecode(obj, &f); err != nil {
			return nil, from, errorf(CodeInternal, "%s: %v; run agent-kanban check", rel, err)
		}
		return cardFromTask(f), from, nil
	case KindDecision:
		var f decisionFile
		if err := strictDecode(obj, &f); err != nil {
			return nil, from, errorf(CodeInternal, "%s: %v; run agent-kanban check", rel, err)
		}
		return cardFromDecision(f), from, nil
	}
	return nil, from, errorf(CodeInternal, "%s: kind must be task or decision, got %q; run agent-kanban check", rel, kind)
}

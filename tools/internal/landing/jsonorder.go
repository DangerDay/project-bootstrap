package landing

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strings"
)

// jnode is a JSON value that keeps its object keys in file order, so a rewrite changes only
// what it means to. Scalars keep their source text.
type jnode struct {
	obj  bool
	arr  bool
	keys []string
	vals []*jnode
	raw  json.RawMessage // a scalar's text
}

func parseOrdered(data []byte) (*jnode, error) {
	dec := json.NewDecoder(bytes.NewReader(bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF})))
	dec.UseNumber()
	n, err := decodeNode(dec)
	if err != nil {
		return nil, err
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, errors.New("trailing data after the JSON value")
	}
	return n, nil
}

func decodeNode(dec *json.Decoder) (*jnode, error) {
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	switch t := tok.(type) {
	case json.Delim:
		switch t {
		case '{':
			n := &jnode{obj: true}
			for dec.More() {
				kt, err := dec.Token()
				if err != nil {
					return nil, err
				}
				k, ok := kt.(string)
				if !ok {
					return nil, errors.New("object key is not a string")
				}
				v, err := decodeNode(dec)
				if err != nil {
					return nil, err
				}
				n.keys = append(n.keys, k)
				n.vals = append(n.vals, v)
			}
			_, err := dec.Token()
			return n, err
		case '[':
			n := &jnode{arr: true}
			for dec.More() {
				v, err := decodeNode(dec)
				if err != nil {
					return nil, err
				}
				n.vals = append(n.vals, v)
			}
			_, err := dec.Token()
			return n, err
		}
		return nil, errors.New("unexpected delimiter")
	default:
		raw, err := marshalScalar(t)
		return &jnode{raw: raw}, err
	}
}

func marshalScalar(v any) (json.RawMessage, error) {
	if num, ok := v.(json.Number); ok {
		return json.RawMessage(num.String()), nil
	}
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return json.RawMessage(bytes.TrimRight(b.Bytes(), "\n")), nil
}

func scalar(v any) *jnode {
	raw, _ := marshalScalar(v)
	return &jnode{raw: raw}
}

// get returns an object's value for key, or nil.
func (n *jnode) get(key string) *jnode {
	if n == nil || !n.obj {
		return nil
	}
	for i, k := range n.keys {
		if k == key {
			return n.vals[i]
		}
	}
	return nil
}

// str is a string scalar's value, or "".
func (n *jnode) str() string {
	if n == nil || n.obj || n.arr {
		return ""
	}
	var s string
	if json.Unmarshal(n.raw, &s) != nil {
		return ""
	}
	return s
}

func (n *jnode) set(key string, v *jnode) {
	for i, k := range n.keys {
		if k == key {
			n.vals[i] = v
			return
		}
	}
	n.keys = append(n.keys, key)
	n.vals = append(n.vals, v)
}

// encode writes n with two-space indentation, keys in their order, and a final newline.
func (n *jnode) encode() []byte {
	var b strings.Builder
	n.write(&b, "")
	b.WriteString("\n")
	return []byte(b.String())
}

func (n *jnode) write(b *strings.Builder, indent string) {
	switch {
	case n.obj:
		if len(n.keys) == 0 {
			b.WriteString("{}")
			return
		}
		b.WriteString("{\n")
		for i, k := range n.keys {
			key, _ := marshalScalar(k)
			b.WriteString(indent + "  " + string(key) + ": ")
			n.vals[i].write(b, indent+"  ")
			if i < len(n.keys)-1 {
				b.WriteString(",")
			}
			b.WriteString("\n")
		}
		b.WriteString(indent + "}")
	case n.arr:
		if len(n.vals) == 0 {
			b.WriteString("[]")
			return
		}
		b.WriteString("[\n")
		for i, v := range n.vals {
			b.WriteString(indent + "  ")
			v.write(b, indent+"  ")
			if i < len(n.vals)-1 {
				b.WriteString(",")
			}
			b.WriteString("\n")
		}
		b.WriteString(indent + "]")
	default:
		b.Write(n.raw)
	}
}

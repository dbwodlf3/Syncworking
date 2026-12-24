package agentsetup

import (
	"bytes"
	"encoding/json"
	"slices"
)

// jsonFile changes single values of a settings file by their place in the
// text. The order, layout and spelling of everything else belong to the person.
type jsonFile struct {
	text []byte
	bom  bool
	root node
}

type node struct {
	from, start, end int // An object member starts from its key.
	key              string
	kind             json.Delim // '{' or '['. 0 for any other value.
	entries          []node
}

const byteOrderMark = "\uFEFF"

func openJSON(data []byte) (*jsonFile, error) {
	text, bom := bytes.CutPrefix(data, []byte(byteOrderMark))
	if len(bytes.TrimSpace(text)) == 0 {
		text = []byte("{}\n")
	}
	f := &jsonFile{text: text, bom: bom}
	if err := f.parse(); err != nil || f.root.kind != '{' {
		return nil, ErrConflict
	}
	return f, nil
}

func (f *jsonFile) bytes() []byte {
	if f.bom {
		return append([]byte(byteOrderMark), f.text...)
	}
	return f.text
}

func (f *jsonFile) parse() error {
	if !json.Valid(f.text) {
		return ErrConflict
	}
	var err error
	f.root, err = f.value(json.NewDecoder(bytes.NewReader(f.text)))
	return err
}

func (f *jsonFile) value(dec *json.Decoder) (node, error) {
	n := node{start: f.next(dec)}
	n.from = n.start
	token, err := dec.Token()
	if err != nil {
		return n, err
	}
	if kind, ok := token.(json.Delim); ok {
		n.kind = kind
		for dec.More() {
			from, key := f.next(dec), ""
			if kind == '{' {
				if token, err = dec.Token(); err != nil {
					return n, err
				}
				key, _ = token.(string)
			}
			entry, err := f.value(dec)
			if err != nil {
				return n, err
			}
			entry.from, entry.key = from, key
			n.entries = append(n.entries, entry)
		}
		if _, err = dec.Token(); err != nil {
			return n, err
		}
	}
	n.end = int(dec.InputOffset())
	return n, nil
}

// next returns the place of the next token.
func (f *jsonFile) next(dec *json.Decoder) int {
	rest := f.text[dec.InputOffset():]
	return len(f.text) - len(bytes.TrimLeft(rest, " \t\r\n,:"))
}

// index finds a member. Clients use the last one of the same name.
func (n node) index(key string) int {
	for i, entry := range slices.Backward(n.entries) {
		if n.kind == '{' && entry.key == key {
			return i
		}
	}
	return -1
}

func (f *jsonFile) decode(n node, value any) error {
	return json.Unmarshal(f.text[n.start:n.end], value)
}

type edit struct {
	start, end int
	text       string
}

func (f *jsonFile) apply(edits ...edit) error {
	slices.SortFunc(edits, func(a, b edit) int { return b.start - a.start })
	for _, e := range edits {
		f.text = slices.Concat(f.text[:e.start], []byte(e.text), f.text[e.end:])
	}
	return f.parse()
}

func (f *jsonFile) replace(n node, value any) edit {
	return edit{n.start, n.end, f.encode(value, f.indent(n.start))}
}

// insert adds the last entry of an object or array, on its own line.
func (f *jsonFile) insert(into node, key string, value any) edit {
	outer := f.indent(into.start)
	inner := outer + f.unit()
	text := f.newline() + inner
	if into.kind == '{' {
		text += f.encode(key, "") + ": "
	}
	text += f.encode(value, inner)
	if last := len(into.entries) - 1; last >= 0 {
		return edit{into.entries[last].end, into.entries[last].end, "," + text}
	}
	return edit{into.start + 1, into.end - 1, text + f.newline() + outer}
}

type place struct {
	in    node
	index int
}

// remove takes an entry out of the first container. A container that held
// nothing else goes with it, so the others follow from the inside out.
func (f *jsonFile) remove(p place, outer ...place) edit {
	for len(p.in.entries) == 1 && len(outer) > 0 {
		p, outer = outer[0], outer[1:]
	}
	entries := p.in.entries
	switch {
	case p.index+1 < len(entries):
		return edit{entries[p.index].from, entries[p.index+1].from, ""}
	case p.index > 0:
		return edit{entries[p.index-1].end, entries[p.index].end, ""}
	default:
		return edit{p.in.start + 1, p.in.end - 1, ""}
	}
}

func (f *jsonFile) encode(value any, indent string) string {
	var out bytes.Buffer
	enc := json.NewEncoder(&out)
	enc.SetEscapeHTML(false)
	enc.SetIndent(indent, f.unit())
	_ = enc.Encode(value) // Strings, lists and structures of them always encode.
	text := bytes.TrimSuffix(out.Bytes(), []byte("\n"))
	return string(bytes.ReplaceAll(text, []byte("\n"), []byte(f.newline())))
}

func (f *jsonFile) newline() string {
	if bytes.Contains(f.text, []byte("\r\n")) {
		return "\r\n"
	}
	return "\n"
}

// indent returns the white space at the start of the line around a place.
func (f *jsonFile) indent(at int) string {
	line := f.text[bytes.LastIndexByte(f.text[:at], '\n')+1:]
	return string(line[:len(line)-len(bytes.TrimLeft(line, " \t"))])
}

func (f *jsonFile) unit() string {
	if len(f.root.entries) > 0 {
		if unit := f.indent(f.root.entries[0].from); unit != "" {
			return unit
		}
	}
	return "  "
}

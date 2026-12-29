package typescript

import (
	"bytes"
	"errors"
	"io"
	"unicode/utf8"

	"go.yaml.in/yaml/v3"
)

// yamlDoc is a YAML file read for the places of its scalars, so that a scalar
// can be replaced without touching any other byte.
type yamlDoc struct {
	data  []byte
	lines []int
	top   *yaml.Node
}

// parseYAML reads the top-level mapping of the last document of data. A
// pnpm-lock.yaml can hold two: the lock of pnpm itself, then the lock of the
// workspace.
func parseYAML(data []byte) (*yamlDoc, error) {
	d := &yamlDoc{data: data, lines: []int{0}}
	for dec := yaml.NewDecoder(bytes.NewReader(data)); ; {
		var root yaml.Node
		err := dec.Decode(&root)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		d.top = root.Content[0]
	}
	for i, b := range data {
		if b == '\n' {
			d.lines = append(d.lines, i+1)
		}
	}
	return d, nil
}

// get returns the value of the entry named key of the mapping n, nil when n
// is not a mapping or has no such entry.
func get(n *yaml.Node, key string) *yaml.Node {
	if n == nil || n.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i < len(n.Content); i += 2 {
		if n.Content[i].Value == key {
			return n.Content[i+1]
		}
	}
	return nil
}

// entries returns the key and value nodes of the mapping n in order, none
// when n is not a mapping.
func entries(n *yaml.Node) (keys, vals []*yaml.Node) {
	if n == nil || n.Kind != yaml.MappingNode {
		return nil, nil
	}
	for i := 0; i < len(n.Content); i += 2 {
		keys = append(keys, n.Content[i])
		vals = append(vals, n.Content[i+1])
	}
	return keys, vals
}

// inner returns the span of the text of the scalar n in the file, the quotes
// of a quoted scalar left out.
func (d *yamlDoc) inner(n *yaml.Node) span {
	i := d.lines[n.Line-1]
	for c := 1; c < n.Column; c++ {
		_, w := utf8.DecodeRune(d.data[i:])
		i += w
	}
	// Neither a version nor a specifier nor a key of a lockfile holds a
	// quote, so a quoted scalar ends at the next quote of its own kind.
	if n.Style&(yaml.DoubleQuotedStyle|yaml.SingleQuotedStyle) != 0 {
		return span{i + 1, i + 1 + bytes.IndexByte(d.data[i+1:], d.data[i])}
	}
	return span{i, i + len(n.Value)}
}

// replace returns the edit that sets the text of the scalar n to text.
func (d *yamlDoc) replace(n *yaml.Node, text string) edit {
	return edit{at: d.inner(n), text: text}
}

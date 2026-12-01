package generate

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"reflect"

	"go.yaml.in/yaml/v3"
)

// ErrInclude is an include fragment that doesn't merge into the generated file.
var ErrInclude = errors.New("piperun-runner include")

// ReadInclude reads the config's include, a path inside the repository's root: a link out of it is
// refused as a path out of it is.
func ReadInclude(root, name string) ([]byte, error) {
	if root == "" {
		return nil, fmt.Errorf("%w: %s: no repository root to read it from", ErrInclude, name)
	}

	r, err := os.OpenRoot(root)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInclude, err)
	}

	data, err := r.ReadFile(name)
	if err = errors.Join(err, r.Close()); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInclude, err)
	}

	return data, nil
}

// merge merges a piperun.yaml fragment into the file's document: a mapping merges key by key, a key
// only the fragment sets is added after the file's own, and a key both set must hold the same value.
// The fragment's own order and comments stay.
func merge(doc *yaml.Node, fragment []byte) error {
	// decoding whole refuses a key written twice, as piperun does
	var whole map[string]any
	if err := yaml.Unmarshal(fragment, &whole); err != nil {
		return fmt.Errorf("%w: %w", ErrInclude, err)
	}

	var frag yaml.Node

	dec := yaml.NewDecoder(bytes.NewReader(fragment))
	if err := dec.Decode(&frag); err != nil {
		if errors.Is(err, io.EOF) {
			return nil
		}

		return fmt.Errorf("%w: %w", ErrInclude, err)
	}

	if len(frag.Content) == 0 {
		return nil
	}

	top := resolve(frag.Content[0])
	if top.Kind != yaml.MappingNode {
		return fmt.Errorf("%w: the fragment is no mapping", ErrInclude)
	}

	return mergeMapping(doc, top, "")
}

func mergeMapping(into, from *yaml.Node, at string) error {
	for i := 0; i+1 < len(from.Content); i += 2 {
		key, value := from.Content[i], from.Content[i+1]
		if key.Tag == "!!merge" || key.Value == "<<" {
			return fmt.Errorf("%w: %s<<: write the keys out, a merge key can't be merged", ErrInclude, at)
		}

		have := lookup(into, key.Value)
		if have == nil {
			into.Content = append(into.Content, key, value)

			continue
		}

		if have.Kind == yaml.MappingNode && value.Kind == yaml.MappingNode {
			if err := mergeMapping(have, value, at+key.Value+"."); err != nil {
				return err
			}

			continue
		}

		same, err := equal(have, value)
		if err != nil {
			return fmt.Errorf("%w: %s%s: %w", ErrInclude, at, key.Value, err)
		}

		if !same {
			return fmt.Errorf("%w: %s%s: the fragment (line %d) sets it other than the generated file does", ErrInclude, at, key.Value, key.Line)
		}
	}

	return nil
}

func lookup(m *yaml.Node, key string) *yaml.Node {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return m.Content[i+1]
		}
	}

	return nil
}

// equal compares two nodes by the values they hold, whatever their style.
func equal(a, b *yaml.Node) (bool, error) {
	var va, vb any

	if err := a.Decode(&va); err != nil {
		return false, fmt.Errorf("decode: %w", err)
	}

	if err := b.Decode(&vb); err != nil {
		return false, fmt.Errorf("decode: %w", err)
	}

	return reflect.DeepEqual(va, vb), nil
}

// resolve is a copy of the node with each alias replaced by what it names, so that a part of the
// fragment moved into the file never names an anchor left behind.
func resolve(n *yaml.Node) *yaml.Node {
	if n.Kind == yaml.AliasNode {
		return resolve(n.Alias)
	}

	c := *n
	c.Anchor = ""
	c.Content = make([]*yaml.Node, len(n.Content))

	for i, k := range n.Content {
		c.Content[i] = resolve(k)
	}

	return &c
}

// Package document bridges the JSON API and human-edited YAML files.
package document

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"gopkg.in/yaml.v3"
)

const SpecLimit = 64 << 10
const ManifestLimit = 1 << 20

// JSON accepts one mapping. Keep timestamps as strings for RFC3339 validation.
// Reject aliases and merge keys so input size bounds the expanded document.
func JSON(raw []byte) (json.RawMessage, error) {
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	var doc yaml.Node
	if err := dec.Decode(&doc); err != nil || len(doc.Content) != 1 || doc.Content[0].Kind != yaml.MappingNode {
		return nil, errors.New("expected a JSON or YAML object")
	}
	if dec.Decode(new(yaml.Node)) != io.EOF {
		return nil, errors.New("expected one document")
	}
	v, err := value(doc.Content[0], 0)
	if err != nil {
		return nil, err
	}
	if json.Valid(raw) {
		return raw, nil
	}
	return json.Marshal(v)
}

func value(n *yaml.Node, depth int) (any, error) {
	if depth > 64 {
		return nil, errors.New("document nested too deeply")
	}
	if n.Kind == yaml.AliasNode {
		return nil, fmt.Errorf("line %d: YAML aliases are unsupported", n.Line)
	}
	switch n.ShortTag() {
	case "!!map":
		if n.Kind != yaml.MappingNode {
			break
		}
		m := map[string]any{}
		for i := 0; i < len(n.Content); i += 2 {
			k := n.Content[i]
			if k.ShortTag() != "!!str" || k.Kind != yaml.ScalarNode {
				return nil, fmt.Errorf("line %d: expected a string key", k.Line)
			}
			if _, ok := m[k.Value]; ok {
				return nil, fmt.Errorf("line %d: duplicate key %q", k.Line, k.Value)
			}
			v, err := value(n.Content[i+1], depth+1)
			if err != nil {
				return nil, err
			}
			m[k.Value] = v
		}
		return m, nil
	case "!!seq":
		if n.Kind != yaml.SequenceNode {
			break
		}
		a := make([]any, len(n.Content))
		for i, c := range n.Content {
			v, err := value(c, depth+1)
			if err != nil {
				return nil, err
			}
			a[i] = v
		}
		return a, nil
	case "!!str", "!!timestamp", "!!bool", "!!int", "!!float", "!!null":
		if n.Kind != yaml.ScalarNode {
			break
		}
		if n.ShortTag() == "!!timestamp" {
			return n.Value, nil
		}
		var v any
		err := n.Decode(&v)
		return v, err
	}
	return nil, fmt.Errorf("line %d: unsupported YAML value", n.Line)
}

// YAML uses JSON field names, including those of embedded structs and raw specs.
func YAML(v any) ([]byte, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	var obj any
	if err = json.Unmarshal(raw, &obj); err != nil {
		return nil, err
	}
	var out bytes.Buffer
	enc := yaml.NewEncoder(&out)
	enc.SetIndent(2)
	if err = enc.Encode(obj); err != nil {
		return nil, err
	}
	return out.Bytes(), enc.Close()
}

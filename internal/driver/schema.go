package driver

import (
	"bytes"
	"encoding/json"
	"fmt"

	generate "github.com/invopop/jsonschema"
	validate "github.com/santhosh-tekuri/jsonschema/v6"
)

func schemaFor[T any]() json.RawMessage {
	r := generate.Reflector{Anonymous: true}
	b, err := json.Marshal(r.Reflect(new(T)))
	if err != nil {
		panic(err)
	}
	return b
}

type compiled struct{ set, spec, status, secrets *validate.Schema }

func compile(raw json.RawMessage) (*validate.Schema, error) {
	doc, err := validate.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	const uri = "https://mcm.invalid/schema"
	c := validate.NewCompiler()
	c.DefaultDraft(validate.Draft2020)
	if err = c.AddResource(uri, doc); err != nil {
		return nil, err
	}
	return c.Compile(uri)
}
func check(schema *validate.Schema, raw json.RawMessage) error {
	doc, err := validate.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil {
		return err
	}
	if _, ok := doc.(map[string]any); !ok {
		return fmt.Errorf("expected a JSON object")
	}
	return schema.Validate(doc)
}

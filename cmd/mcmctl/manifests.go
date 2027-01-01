package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"

	"github.com/vsamtuc/mcm/internal/document"
	"github.com/vsamtuc/mcm/pkg/course"
	"github.com/vsamtuc/mcm/pkg/resource"
)

func (c *cli) importManifest(path string) error {
	raw, err := readDocument(path, document.ManifestLimit)
	if err != nil {
		return err
	}
	var header struct {
		Kind string `json:"kind"`
	}
	if json.Unmarshal(raw, &header) != nil {
		return errors.New("invalid manifest kind")
	}
	switch header.Kind {
	case "Course":
		return c.request("POST", "/api/manifests", raw, &course.Course{})
	case "Provisioner":
		return c.request("POST", "/api/manifests", raw, &resource.ProvisionerInfo{})
	default:
		return errors.New("expected kind Course or Provisioner")
	}
}

func (c *cli) exportManifest(kind, ref string) error {
	if ref == "" || ref == "." || ref == ".." {
		return errors.New("expected a name or ID")
	}
	var raw json.RawMessage
	if err := c.do("GET", "/api/manifests/"+kind+"s/"+url.PathEscape(ref), nil, &raw); err != nil {
		return err
	}
	if c.json {
		return json.NewEncoder(c.out).Encode(raw)
	}
	b, err := document.YAML(raw)
	if err != nil {
		return err
	}
	_, err = fmt.Fprint(c.out, string(b))
	return err
}

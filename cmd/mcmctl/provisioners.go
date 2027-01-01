package main

import (
	"encoding/json"
	"errors"
	"io"
	"os"

	"github.com/vsamtuc/mcm/internal/document"
	"github.com/vsamtuc/mcm/pkg/resource"
)

func readSpec(path string) (json.RawMessage, error) {
	return readDocument(path, document.SpecLimit)
}

func readDocument(path string, limit int64) (json.RawMessage, error) {
	file := os.Stdin
	if path != "-" {
		var err error
		file, err = os.Open(path)
		if err != nil {
			return nil, err
		}
		defer file.Close()
	}
	raw, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(raw)) > limit {
		return nil, errors.New("document too large")
	}
	return document.JSON(raw)
}

func (c *cli) provisioners(a []string) error {
	const root = "/api/provisioners"
	if len(a) == 1 {
		switch a[0] {
		case "list":
			return c.request("GET", root, nil, &[]resource.ProvisionerInfo{})
		case "types":
			return c.request("GET", "/api/provisioner-types", nil, &[]resource.ProvisionerType{})
		}
	}
	if len(a) >= 3 && a[0] == "create" {
		in := resource.ProvisionerInput{Type: a[1], Name: a[2]}
		if len(a) != 3 {
			if len(a) != 5 || a[3] != "--spec" {
				return errors.New("expected --spec FILE|-")
			}
			raw, err := readSpec(a[4])
			if err != nil {
				return err
			}
			in.Spec = raw
		}
		return c.request("POST", root, in, &resource.ProvisionerInfo{})
	}
	if len(a) >= 2 && (a[1] == "0" || number(a[1])) {
		path := root + "/" + a[1]
		switch a[0] {
		case "get":
			if len(a) == 2 {
				return c.request("GET", path, nil, &resource.ProvisionerDetail{})
			}
		case "health":
			if len(a) == 2 {
				return c.request("POST", path+"/health", nil, &healthResult{})
			}
		case "remove":
			if len(a) != 3 || a[2] != "--yes" {
				return errors.New("use provisioner remove ID --yes")
			}
			return c.request("DELETE", path, nil, nil)
		case "update":
			var in resource.ProvisionerInput
			if len(a) < 4 || len(a)%2 != 0 {
				return errors.New("expected --name NAME or --spec FILE|-")
			}
			for i := 2; i < len(a); i += 2 {
				switch a[i] {
				case "--name":
					in.Name = a[i+1]
				case "--spec":
					raw, err := readSpec(a[i+1])
					if err != nil {
						return err
					}
					in.Spec = raw
				default:
					return errors.New("expected --name NAME or --spec FILE|-")
				}
			}
			return c.request("PUT", path, in, nil)
		}
	}
	return errors.New("expected provisioner types, list, get, create, update, health or remove (see --help)")
}

type healthResult struct {
	Healthy bool `json:"healthy"`
}

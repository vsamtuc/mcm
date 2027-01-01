package http

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"

	"github.com/invopop/jsonschema"
	validate "github.com/santhosh-tekuri/jsonschema/v6"
	"github.com/vsamtuc/mcm/internal/document"
	"github.com/vsamtuc/mcm/pkg/application"
	"github.com/vsamtuc/mcm/pkg/resource"
)

func registerManifestRoutes(mux *http.ServeMux, h *coursePageHandler) error {
	validators := map[string]*validate.Schema{}
	mux.HandleFunc("POST /api/manifests", func(w http.ResponseWriter, r *http.Request) {
		h.importManifest(w, r, validators)
	})
	mux.HandleFunc("GET /api/manifests/courses/{ref}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		out, err := h.service.ExportCourse(r.Context(), r.PathValue("ref"))
		if err != nil {
			handleCourseError(w, err)
			return
		}
		writeJSON(w, 200, out)
	})
	mux.HandleFunc("GET /api/manifests/provisioners/{ref}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		out, err := h.service.ExportProvisioner(r.Context(), r.PathValue("ref"))
		if err != nil {
			provisionerError(w, err)
			return
		}
		writeJSON(w, 200, out)
	})
	reflector := jsonschema.Reflector{Anonymous: true}
	for kind, model := range map[string]any{"Course": application.CourseManifest{}, "Provisioner": application.ProvisionerManifest{}} {
		schema := reflector.Reflect(model)
		raw, err := json.Marshal(schema)
		if err != nil {
			return err
		}
		doc, err := validate.UnmarshalJSON(bytes.NewReader(raw))
		if err != nil {
			return err
		}
		compiler := validate.NewCompiler()
		uri := "https://mcm.invalid/manifests/" + kind
		if err = compiler.AddResource(uri, doc); err != nil {
			return err
		}
		validators[kind], err = compiler.Compile(uri)
		if err != nil {
			return err
		}
		mux.HandleFunc("GET /api/manifests/schemas/"+kind, func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, 200, schema)
		})
	}
	return nil
}

func (h *coursePageHandler) importManifest(w http.ResponseWriter, r *http.Request, validators map[string]*validate.Schema) {
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, document.ManifestLimit))
	if err != nil {
		writeError(w, 413, "manifest exceeds 1 MiB")
		return
	}
	raw, err = document.JSON(raw)
	if err != nil {
		writeError(w, 400, "expected one JSON or YAML manifest with unique string keys")
		return
	}
	var header struct {
		APIVersion string `json:"apiVersion"`
		Kind       string `json:"kind"`
	}
	if json.Unmarshal(raw, &header) != nil || header.APIVersion != application.ManifestVersion {
		writeError(w, 400, "expected apiVersion "+application.ManifestVersion)
		return
	}
	schema := validators[header.Kind]
	if schema == nil {
		writeError(w, 400, "expected kind Course or Provisioner")
		return
	}
	doc, err := validate.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil {
		writeError(w, 400, "invalid manifest")
		return
	}
	if err = schema.Validate(doc); err != nil {
		if header.Kind == "Provisioner" {
			writeError(w, 400, "expected a provisioner name, type and config object")
		} else {
			writeError(w, 400, err.Error())
		}
		return
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	switch header.Kind {
	case "Course":
		var in application.CourseManifest
		if err := dec.Decode(&in); err != nil {
			writeError(w, 400, err.Error())
			return
		}
		c, err := h.service.ImportCourse(r.Context(), in.Spec)
		if err != nil {
			handleCourseError(w, err)
			return
		}
		writeJSON(w, 201, c)
	case "Provisioner":
		var in application.ProvisionerManifest
		if dec.Decode(&in) != nil || in.Spec.Config == nil {
			writeError(w, 400, "expected provisioner name, type and config")
			return
		}
		config, err := json.Marshal(in.Spec.Config)
		if err != nil {
			provisionerError(w, resource.ErrProvisionerInput)
			return
		}
		p, err := h.service.CreateProvisioner(r.Context(), resource.ProvisionerInput{Name: in.Spec.Name, Type: in.Spec.Type, Spec: config})
		if err != nil {
			provisionerError(w, err)
			return
		}
		writeJSON(w, 201, p)
	}
}

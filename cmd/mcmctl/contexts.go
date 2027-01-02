package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/gofrs/flock"
	"github.com/vsamtuc/mcm/pkg/naming"
	"gopkg.in/yaml.v3"
)

type serverConfig struct {
	Name     string `yaml:"name"`
	Server   string `yaml:"server"`
	Issuer   string `yaml:"issuer"`
	ClientID string `yaml:"client-id"`
	CA       string `yaml:"certificate-authority,omitempty"`
}

type userConfig struct {
	Name string `yaml:"name"`
}

type namedContext struct {
	Course string `yaml:"course,omitempty" json:"course,omitempty"`
	Name   string `yaml:"name" json:"name"`
	Server string `yaml:"server" json:"server"`
	User   string `yaml:"user" json:"user"`
}

type configuration struct {
	APIVersion string         `yaml:"apiVersion"`
	Kind       string         `yaml:"kind"`
	Current    string         `yaml:"current-context"`
	Servers    []serverConfig `yaml:"servers"`
	Users      []userConfig   `yaml:"users"`
	Contexts   []namedContext `yaml:"contexts"`
}

var validName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]*$`)

func (cfg *configuration) lookup(name string) (namedContext, serverConfig, error) {
	for _, item := range cfg.Contexts {
		if item.Name == name {
			for _, srv := range cfg.Servers {
				if srv.Name == item.Server {
					return item, srv, nil
				}
			}
		}
	}
	return namedContext{}, serverConfig{}, fmt.Errorf("unknown MCM context %q", name)
}

func (cfg *configuration) validate() error {
	if cfg.APIVersion != "mcm/v1" || cfg.Kind != "Config" {
		return errors.New("expected mcm/v1 Config")
	}
	servers, users, names := map[string]bool{}, map[string]string{}, map[string]bool{}
	for _, s := range cfg.Servers {
		if !validName.MatchString(s.Name) || servers[s.Name] || checkURL(s.Server) != nil || checkURL(s.Issuer) != nil || s.ClientID == "" {
			return errors.New("invalid or duplicate server in MCM config")
		}
		servers[s.Name] = true
	}
	for _, u := range cfg.Users {
		key := strings.ToLower(u.Name)
		if !validName.MatchString(u.Name) || !filepath.IsLocal(u.Name+".json") || users[key] != "" {
			return errors.New("invalid or duplicate user in MCM config")
		}
		users[key] = u.Name
	}
	bindings := map[string]string{}
	for _, item := range cfg.Contexts {
		if !validName.MatchString(item.Name) || names[item.Name] || !servers[item.Server] || item.User == "" || users[strings.ToLower(item.User)] != item.User {
			return errors.New("invalid context, duplicate name or unknown server/user in MCM config")
		}
		if item.Course != "" && !naming.ValidCourseCode(item.Course) {
			return fmt.Errorf("invalid course code in context %q", item.Name)
		}
		if other := bindings[item.User]; other != "" && other != item.Server {
			return errors.New("use separate credential names for different servers")
		}
		bindings[item.User] = item.Server
		names[item.Name] = true
	}
	if cfg.Current != "" && !names[cfg.Current] {
		return errors.New("unknown current-context in MCM config")
	}
	return nil
}

func (c *cli) configPath() (string, error) {
	if c.home != "" {
		return filepath.Join(c.home, "config.yaml"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".mcm", "config.yaml"), nil
}

func readConfig(path string) (configuration, error) {
	var cfg configuration
	b, err := readPrivateFile(path)
	if err != nil {
		return cfg, err
	}
	d := yaml.NewDecoder(bytes.NewReader(b))
	d.KnownFields(true)
	if d.Decode(&cfg) != nil || d.Decode(new(any)) != io.EOF {
		return cfg, errors.New("invalid MCM config, expected a single YAML document with known fields")
	}
	return cfg, cfg.validate()
}

func (c *cli) configCommand(args []string) error {
	path, err := c.configPath()
	if err != nil {
		return err
	}
	if len(args) == 2 && (args[0] == "use-context" || args[0] == "set-course") {
		unlock, err := lockFile(c.ctx, path)
		if err != nil {
			return err
		}
		defer unlock()
		cfg, err := readConfig(path)
		if err != nil {
			return err
		}
		if args[0] == "use-context" {
			if _, _, err := cfg.lookup(args[1]); err != nil {
				return err
			}
			cfg.Current = args[1]
		} else {
			name := c.contextName
			if name == "" {
				name = cfg.Current
			}
			if _, _, err := cfg.lookup(name); err != nil {
				return err
			}
			code := args[1]
			if code == "--clear" {
				code = ""
			} else if !naming.ValidCourseCode(code) {
				return errors.New("expected course code or --clear")
			}
			for i, item := range cfg.Contexts {
				if item.Name == name {
					cfg.Contexts[i].Course = code
				}
			}
		}
		data, err := yaml.Marshal(cfg)
		if err != nil {
			return err
		}
		if err = atomicWrite(path, data); err != nil {
			return err
		}
		return c.success()
	}
	if len(args) != 1 || args[0] != "get-contexts" {
		return errors.New("usage: mcmctl config get-contexts | use-context NAME | set-course CODE or --clear")
	}
	cfg, err := readConfig(path)
	if err != nil {
		return err
	}
	if c.json {
		return json.NewEncoder(c.out).Encode(struct {
			Current  string         `json:"current_context"`
			Contexts []namedContext `json:"contexts"`
		}{cfg.Current, cfg.Contexts})
	}
	w := tabwriter.NewWriter(c.out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "CURRENT\tNAME\tSERVER\tUSER\tCOURSE")
	for _, item := range cfg.Contexts {
		mark := ""
		if item.Name == cfg.Current {
			mark = "*"
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n", mark, item.Name, item.Server, item.User, item.Course)
	}
	return w.Flush()
}

func (c *cli) contextFlag(f *flag.FlagSet) {
	f.Func("context", "named MCM context", func(name string) error {
		if !validName.MatchString(name) || c.contextName != "" {
			return errors.New("provide a single valid context name")
		}
		c.contextName = name
		return nil
	})
}

func (c *cli) selectContext() error {
	// Environment credentials are independent of saved accounts. Never infer
	// their destination from a context.
	if c.dev != "" || c.token != "" {
		if c.contextName != "" {
			return errors.New("unset MCM_TOKEN and MCM_DEV_USER before selecting a context")
		}
		return nil
	}
	path, err := c.configPath()
	if err != nil {
		return err
	}
	cfg, err := readConfig(path)
	if errors.Is(err, os.ErrNotExist) && c.contextName == "" {
		return nil
	}
	if err != nil {
		return err
	}
	if c.contextName == "" {
		c.contextName = cfg.Current
	}
	if c.contextName == "" {
		return errors.New("select a context with --context or mcmctl config use-context NAME")
	}
	item, srv, err := cfg.lookup(c.contextName)
	if err != nil {
		return err
	}
	srv.Server = strings.TrimRight(srv.Server, "/")
	srv.Issuer = strings.TrimRight(srv.Issuer, "/")
	if c.base != "" && c.base != srv.Server {
		return errors.New("MCM_URL or --url conflicts with the selected context")
	}
	if srv.CA != "" {
		ca := srv.CA
		if !filepath.IsAbs(ca) {
			ca = filepath.Join(filepath.Dir(path), ca)
		}
		pem, err := os.ReadFile(ca)
		if err != nil {
			return err
		}
		roots, err := x509.SystemCertPool()
		if err != nil {
			return err
		}
		if !roots.AppendCertsFromPEM(pem) {
			return errors.New("invalid certificate-authority PEM")
		}
		tr := http.DefaultTransport.(*http.Transport).Clone()
		tr.TLSClientConfig = &tls.Config{RootCAs: roots}
		client := *transport
		client.Transport = tr
		c.client = &client
	}
	if c.courseCode == "" {
		c.courseCode = item.Course
	}
	c.base = srv.Server
	c.server = &srv
	c.credential = filepath.Join(filepath.Dir(path), "credentials", item.User+".json")
	return nil
}

func (c *cli) httpClient() *http.Client {
	if c.client != nil {
		return c.client
	}
	return transport
}

func readPrivateFile(path string) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || runtime.GOOS != "windows" && info.Mode().Perm()&0077 != 0 {
		return nil, fmt.Errorf("expected a private file (chmod 600 %s)", path)
	}
	if err := privateDir(filepath.Dir(path)); err != nil {
		return nil, err
	}
	return os.ReadFile(path)
}

func privateDir(dir string) error {
	info, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !info.IsDir() || runtime.GOOS != "windows" && info.Mode().Perm()&0077 != 0 {
		return fmt.Errorf("expected a private directory (chmod 700 %s)", dir)
	}
	return nil
}

// Lock a stable sidecar because atomic replacement changes the file's inode.
func lockFile(ctx context.Context, path string) (func(), error) {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	if err := privateDir(dir); err != nil {
		return nil, err
	}
	l := flock.New(path+".lock", flock.SetPermissions(0600))
	ok, err := l.TryLockContext(ctx, 50*time.Millisecond)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, errors.New("could not lock MCM file")
	}
	return func() { _ = l.Unlock() }, nil
}

func atomicWrite(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".mcmctl-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(f.Name(), path)
}

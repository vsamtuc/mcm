// Command mcmctl operates MCM through its authenticated HTTP API.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"time"
	"unicode"

	"github.com/vsamtuc/mcm/internal/version"
	"github.com/vsamtuc/mcm/pkg/course"
)

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()
	if err := run(ctx, os.Args[1:], os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, "mcmctl:", clean(err.Error()))
		os.Exit(1)
	}
}

type cli struct {
	selectedCourse                course.Course
	ctx                           context.Context
	out, diagnostics              io.Writer
	base, token, dev              string
	json                          bool
	home, contextName, credential string
	courseCode                    string
	server                        *serverConfig
	client                        *http.Client
}

func run(ctx context.Context, args []string, out, diagnostics io.Writer) error {
	c := &cli{ctx: ctx, out: out, diagnostics: diagnostics, token: os.Getenv("MCM_TOKEN"), dev: os.Getenv("MCM_DEV_USER")}
	flags := flag.NewFlagSet("mcmctl", flag.ContinueOnError)
	flags.SetOutput(diagnostics)
	flags.StringVar(&c.base, "url", os.Getenv("MCM_URL"), "MCM API base URL")
	c.home = os.Getenv("MCM_HOME")
	flags.Func("home", "directory for configuration and credentials", func(dir string) error {
		if strings.TrimSpace(dir) == "" {
			return errors.New("expected a directory for --home")
		}
		c.home = dir
		return nil
	})
	c.contextFlag(flags)
	flags.Func("course", "course code", func(code string) error {
		if code == "" || c.courseCode != "" {
			return errors.New("provide a single nonempty course code")
		}
		c.courseCode = code
		return nil
	})
	flags.BoolVar(&c.json, "json", false, "machine-readable JSON")
	showVersion := flags.Bool("version", false, "print the CLI version and exit")
	flags.Usage = func() { printHelpIndex(out) }
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if c.courseCode == "" {
		c.courseCode = os.Getenv("MCM_COURSE")
	}
	args = flags.Args()
	if *showVersion || (len(args) == 1 && args[0] == "version") {
		return c.printVersion(version.Current())
	}
	serverVersion := len(args) == 2 && args[0] == "version" && args[1] == "--server"
	if len(args) == 0 {
		printHelpIndex(out)
		return nil
	}
	if args[0] == "help" {
		return printHelp(out, args[1:])
	}
	if last := args[len(args)-1]; last == "-h" || last == "--help" {
		return printHelp(out, helpPath(args[:len(args)-1]))
	}
	if args[0] == "completion" {
		return completion(out, args[1:])
	}
	if args[0] == "config" {
		return c.configCommand(args[1:])
	}
	c.base = strings.TrimRight(c.base, "/")
	if c.base != "" {
		if err := checkURL(c.base); err != nil {
			return err
		}
	}
	if args[0] == "login" {
		return c.login(args[1:])
	}
	if args[0] == "logout" {
		if c.token != "" || c.dev != "" {
			return errors.New("unset MCM_TOKEN and MCM_DEV_USER before logout")
		}
		f := flag.NewFlagSet("logout", flag.ContinueOnError)
		f.SetOutput(io.Discard)
		c.contextFlag(f)
		if f.Parse(args[1:]) != nil || f.NArg() != 0 {
			return errors.New("usage: mcmctl logout [--context NAME]")
		}
	}
	if err := c.selectContext(); err != nil {
		return err
	}
	if args[0] == "logout" {
		return c.logout()
	}
	if args[0] == "token" {
		if len(args) != 1 {
			return errors.New("usage: mcmctl token")
		}
		if c.token != "" || c.dev != "" {
			return errors.New("unset MCM_TOKEN and MCM_DEV_USER to use the saved session")
		}
		if err := c.resume(); err != nil {
			return err
		}
		if c.json {
			return json.NewEncoder(c.out).Encode(map[string]string{"access_token": c.token})
		}
		_, err := fmt.Fprintln(c.out, c.token)
		return err
	}
	if serverVersion || (args[0] == "health" && len(args) == 1) {
		if c.base == "" {
			if _, err := c.load(); err != nil {
				return errors.New("set MCM_URL or --url")
			}
		}
		c.token, c.dev = "", ""
		if serverVersion {
			var info version.Info
			if err := c.do("GET", "/api/version", nil, &info); err != nil {
				return err
			}
			return c.printVersion(info)
		}
		return c.request("GET", "/readyz", nil, nil)
	}
	if c.token != "" && c.dev != "" {
		return errors.New("set only one of MCM_TOKEN and MCM_DEV_USER")
	}
	if c.token == "" && c.dev == "" {
		if err := c.resume(); err != nil {
			return err
		}
	}
	if c.base == "" {
		return errors.New("set MCM_URL or --url")
	}
	if c.dev != "" {
		v, err := url.ParseQuery(c.dev)
		if err != nil || v.Get("sub") == "" || v.Get("roles") == "" {
			return errors.New("MCM_DEV_USER requires sub and roles")
		}
	}
	return c.command(args)
}

func (c *cli) printVersion(info version.Info) error {
	if info.Version == "" {
		return errors.New("missing version in API response")
	}
	if c.json {
		return json.NewEncoder(c.out).Encode(info)
	}
	_, err := fmt.Fprintln(c.out, clean(info.Version))
	return err
}

func checkURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return errors.New("expected a server URL without credentials, query or fragment")
	}
	switch u.Hostname() {
	case "localhost", "127.0.0.1", "::1", "mcm.minikube", "keycloak.mcm.minikube":
		if u.Scheme == "http" {
			return nil
		}
	}
	if u.Scheme != "https" {
		return errors.New("HTTPS required outside local development")
	}
	return nil
}

var transport = &http.Client{Timeout: 20 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func (c *cli) request(method, path string, input, result any) error {
	if err := c.do(method, path, input, result); err != nil {
		return err
	}
	if result == nil {
		return c.success()
	}
	return c.print(result)
}

func (c *cli) do(method, path string, input, result any) error {
	var body bytes.Buffer
	if input != nil {
		if err := json.NewEncoder(&body).Encode(input); err != nil {
			return err
		}
	}
	req, err := http.NewRequestWithContext(c.ctx, method, c.base+path, &body)
	if err != nil {
		return err
	}
	if input != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	if c.dev != "" {
		req.Header.Set("X-MCM-Dev-User", c.dev)
	}
	resp, err := c.httpClient().Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		var msg struct {
			Code  string `json:"code"`
			Error string `json:"error"`
		}
		_ = json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&msg)
		if resp.StatusCode == 401 {
			msg.Error = "sign in with mcmctl login or supply a fresh MCM_TOKEN"
		}
		if resp.StatusCode == http.StatusForbidden && msg.Code == course.EnrollmentPasswordCode {
			return fmt.Errorf("MCM %s %w", resp.Status, course.ErrEnrollmentPassword)
		}
		if resp.StatusCode == http.StatusForbidden && path == "/api/me/available-courses" {
			msg.Error = "course available requires student access. Staff can use mcmctl course mine"
		}
		return fmt.Errorf("MCM %s %s", resp.Status, msg.Error)
	}
	if result == nil {
		return nil
	}
	if err := json.NewDecoder(resp.Body).Decode(result); err != nil {
		return fmt.Errorf("invalid API response: %w", err)
	}
	return nil
}

func (c *cli) success() error {
	if c.json {
		return json.NewEncoder(c.out).Encode(map[string]bool{"ok": true})
	}
	_, err := fmt.Fprintln(c.out, "OK")
	return err
}

// Keep control characters in user-supplied names and titles out of the terminal.
func clean(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, s)
}

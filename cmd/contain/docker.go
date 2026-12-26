package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"contain/internal/folder"
	"contain/internal/lock"
)

// With docker = true the agent uses the user's own Docker. That can reach every
// file on this Mac, so nothing here tries to limit it; the settings file and the
// start message say so.

// dockerSocket finds the user's Docker, or returns "".
func dockerSocket(home string) string {
	var try []string
	if s, ok := strings.CutPrefix(os.Getenv("DOCKER_HOST"), "unix://"); ok {
		try = append(try, s)
	}
	for _, s := range []string{".docker/run/docker.sock", ".orbstack/run/docker.sock", ".colima/default/docker.sock", ".rd/docker.sock"} {
		try = append(try, filepath.Join(home, s))
	}
	for _, s := range append(try, "/var/run/docker.sock") {
		if p, err := filepath.EvalSymlinks(s); err == nil {
			if c, err := net.DialTimeout("unix", p, time.Second); err == nil {
				c.Close()
				return p
			}
		}
	}
	return ""
}

var dockerPlugins = []string{"/Applications/Docker.app/Contents/Resources/cli-plugins", "/opt/homebrew/lib/docker/cli-plugins", "/usr/local/lib/docker/cli-plugins"}

// The usual ports of databases, which people often run in containers.
var databasePorts = []int{1433, 3306, 5432, 6379, 9200, 27017}

func (a *app) dockerSpec(s *lock.Spec) error {
	if !a.eff.Risks.Docker {
		return nil
	}
	sock := dockerSocket(a.home)
	if sock == "" {
		return nil
	}
	s.Sockets = []string{sock}

	found, _ := exec.LookPath("docker")
	dirs := slices.Clone(dockerPlugins)
	for _, p := range []string{found, "/usr/local/bin/docker", "/opt/homebrew/bin/docker"} {
		if p, err := filepath.EvalSymlinks(p); err == nil && p != "" {
			dirs = append(dirs, filepath.Dir(p))
		}
	}
	slices.Sort(dirs)
	for _, d := range slices.Compact(dirs) {
		if c, err := folder.Canonical(d); err == nil && c == d && d != "/usr/bin" {
			s.Programs = append(s.Programs, d)
		}
	}

	// Ports of containers that already run, and of databases yet to be started.
	busy, err := lock.BusyPorts()
	if err != nil {
		return err
	}
	open := publishedPorts(sock)
	for _, p := range databasePorts {
		if !slices.Contains(busy, p) {
			open = append(open, p)
		}
	}
	for _, p := range open {
		if (p < lock.FirstProxyPort || p > lock.LastProxyPort) && !slices.Contains(s.LocalPorts, p) {
			s.LocalPorts = append(s.LocalPorts, p)
		}
	}
	return nil
}

func publishedPorts(sock string) []int {
	c := http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{DisableKeepAlives: true, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", sock)
	}}}
	r, err := c.Get("http://docker/containers/json")
	if err != nil {
		return nil
	}
	defer r.Body.Close()
	var list []struct {
		Ports []struct {
			PublicPort int
			Type       string
		}
	}
	json.NewDecoder(io.LimitReader(r.Body, 16<<20)).Decode(&list)
	var out []int
	for _, c := range list {
		for _, p := range c.Ports {
			if p.Type == "tcp" && p.PublicPort > 0 && p.PublicPort < 65536 {
				out = append(out, p.PublicPort)
			}
		}
	}
	return out
}

func dockerEnv(s lock.Spec) []string {
	if len(s.Sockets) == 0 {
		return nil
	}
	return []string{"DOCKER_HOST=unix://" + s.Sockets[0]}
}

// dockerConfig tells docker where its plugins, such as compose, are.
func (a *app) dockerConfig(s lock.Spec, home *os.Root) error {
	if !a.eff.Risks.Docker {
		return nil
	}
	if len(s.Sockets) == 0 {
		say("Docker is not running, so Claude cannot use it. Start Docker, then restart Claude.")
		return nil
	}
	if _, err := home.Lstat(".docker/config.json"); err == nil {
		return nil
	}
	b, _ := json.Marshal(map[string]any{
		"cliPluginsExtraDirs": dockerPlugins,
		// With any entry here, docker keeps logins in this file instead of
		// looking for the Keychain, which is blocked.
		"auths": map[string]any{"contain.invalid": map[string]any{}},
	})
	home.Mkdir(".docker", 0o700)
	if err := home.WriteFile(".docker/config.json", b, 0o600); err != nil {
		return fmt.Errorf("could not prepare docker: %w", err)
	}
	return nil
}

// dockerSites is what "docker build" itself contacts; Docker does the rest.
func (a *app) dockerSites() []string {
	if a.eff.Risks.Docker {
		return []string{"auth.docker.io:443"}
	}
	return nil
}

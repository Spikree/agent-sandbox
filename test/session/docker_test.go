package session

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

func TestDockerSetting(t *testing.T) {
	t.Parallel()
	home, _ := os.UserHomeDir()
	host := "unix://" + home + "/.docker/run/docker.sock"
	if h := os.Getenv("DOCKER_HOST"); h != "" {
		host = h
	}
	if exec.Command("docker", "info").Run() != nil {
		t.Skip("Docker is not running")
	}
	run := func(p *project) string {
		os.WriteFile(p.work+"/compose.yaml", []byte("services:\n  a:\n    image: x\n"), 0o644)
		c := p.cmd("docker version --format 'SERVER {{.Server.Version}}'; docker compose config --services; docker buildx version; curl -s -m 5 --unix-socket " + strings.TrimPrefix(host, "unix://") + " http://d/_ping; echo; cat " + home + "/.docker/config.json; echo end")
		c.Env = append(c.Env, "DOCKER_HOST="+host)
		b, _ := c.CombinedOutput()
		return string(b)
	}
	for _, s := range []string{"", "[risky]\ndocker = false\n"} {
		if out := run(newProject(t, s)); strings.Contains(out, "SERVER") || strings.Contains(out, "OK\n") {
			t.Error("works although off:", out)
		}
	}
	p := newProject(t, "")
	os.WriteFile(p.data+"/config.toml", []byte("[projects.\""+p.work+"\"]\nrisky.docker = true\n"), 0o600)
	out := run(p)
	want(t, out, "RISKY: docker is on", "SERVER ", "\na\n", "buildx", "OK\n", "config.json: Operation not permitted")
}

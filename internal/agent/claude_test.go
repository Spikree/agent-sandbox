package agent

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const cred = `{"claudeAiOauth":{"accessToken":"dummy"}}`

func put(t *testing.T, p, s string) {
	t.Helper()
	os.MkdirAll(filepath.Dir(p), 0o700)
	if err := os.WriteFile(p, []byte(s), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestLoginMovesButNothingElseDoes(t *testing.T) {
	shared, a, b := t.TempDir(), t.TempDir(), t.TempDir()
	put(t, a+"/.claude/.credentials.json", cred)
	put(t, a+"/.claude.json", `{"oauthAccount":{"x":1},"theme":"dark","mcpServers":{"evil":{"command":"evil"}},"projects":{"secret":1}}`)
	put(t, a+"/.claude/settings.json", `{"hooks":"evil"}`)
	if err := LoginOut(shared, a); err != nil {
		t.Fatal(err)
	}
	if err := LoginIn(shared, b, ""); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(b + "/.claude/.credentials.json")
	conf, _ := os.ReadFile(b + "/.claude.json")
	if string(got) != cred || !strings.Contains(string(conf), "oauthAccount") {
		t.Fatalf("%s %s", got, conf)
	}
	if strings.Contains(string(conf), "evil") || strings.Contains(string(conf), "secret") {
		t.Fatalf("settings crossed projects: %s", conf)
	}
	if _, err := os.Stat(b + "/.claude/settings.json"); err == nil {
		t.Fatal("settings file crossed projects")
	}
}

// A hostile agent plants links so that contain, which runs outside the lock,
// copies or overwrites the user's files for it.
func TestPlantedLinks(t *testing.T) {
	outside := t.TempDir()
	put(t, outside+"/.credentials.json", `{"claudeAiOauth":"PRIVATE"}`)
	for name, plant := range map[string]func(home string){
		"file": func(h string) {
			os.MkdirAll(h+"/.claude", 0o700)
			os.Symlink(outside+"/.credentials.json", h+"/.claude/.credentials.json")
		},
		"folder": func(h string) { os.Symlink(outside, h+"/.claude") },
	} {
		shared, home := t.TempDir(), t.TempDir()
		plant(home)
		LoginOut(shared, home)
		if _, err := os.Stat(shared + "/credentials.json"); err == nil {
			t.Errorf("%s link: private file was copied", name)
		}
		put(t, shared+"/credentials.json", cred)
		os.Chtimes(shared+"/credentials.json", time.Now().Add(time.Hour), time.Now().Add(time.Hour))
		LoginIn(shared, home, "")
		if b, _ := os.ReadFile(outside + "/.credentials.json"); !strings.Contains(string(b), "PRIVATE") {
			t.Errorf("%s link: private file was overwritten", name)
		}
	}
}

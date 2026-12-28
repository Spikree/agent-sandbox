package main

import (
	"context"
	"os"
	"testing"
	"time"

	"contain/internal/config"
)

func TestWatchSettings(t *testing.T) {
	dir := t.TempDir()
	write := func(s string) {
		// in one step, as editors do
		if err := os.WriteFile(dir+"/new", []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(dir+"/new", dir+"/"+config.ProjectFile); err != nil {
			t.Fatal(err)
		}
	}
	load := func() (*config.Project, error) { return config.Defaults().LoadProject(dir, dir) }
	write(config.ProjectTemplate)
	used, err := load()
	if err != nil {
		t.Fatal(err)
	}
	told := make(chan bool, 10)
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	go watch(ctx, 10*time.Millisecond, used, load, func(broken bool) { told <- broken })

	for _, c := range []struct{ name, text, want string }{
		{"only a comment", config.ProjectTemplate + "\n# hello\n", ""},
		{"a new setting", "hide = [\"a\"]\n", "changed"},
		{"a comment after that", "hide = [\"a\"] # hello\n", ""},
		{"a mistake", "hide = [\"a\"\n", "broken"},
		{"another setting", "hide = [\"b\"]\n", "changed"},
		{"put back", config.ProjectTemplate, ""},
	} {
		write(c.text)
		got, wait := "", 3*time.Second
		if c.want == "" {
			wait = 200 * time.Millisecond
		}
		select {
		case b := <-told:
			got = map[bool]string{true: "broken", false: "changed"}[b]
		case <-time.After(wait):
		}
		if got != c.want {
			t.Errorf("%s: told %q instead of %q", c.name, got, c.want)
		}
	}
	if len(told) > 0 {
		t.Error("told more than once")
	}
}

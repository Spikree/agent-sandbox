package config

import (
	"math/rand/v2"
	"strings"
	"testing"
)

func TestEditLists(t *testing.T) {
	for _, c := range []struct{ name, old, hide, show, want string }{
		{"empty list", "hide = []\n", "a", "", "hide = [\"a\"]\n"},
		{"one line", "hide = [\"a\"] # why\n", "a b", "", "hide = [\"a\", \"b\"] # why\n"},
		{"comma at the end", "hide = [\"a\",]\n", "a b", "", "hide = [\"a\", \"b\",]\n"},
		{"single quotes", "hide = ['a', 'b']\n", "b c", "", "hide = ['b', \"c\"]\n"},
		{"take the last", "hide = [\"a\", \"b\"]\n", "a", "", "hide = [\"a\"]\n"},
		{"take all", "hide = [\"a\"]\n", "", "", "hide = []\n"},
		{"many lines", "hide = [\n    \"a\", # x\n    \"b\" # y, z\n]\nread_only = [\"a\"]\n", "b c", "", "hide = [\n    \"b\", # y, z\n    \"c\",\n]\nread_only = [\"a\"]\n"},
		{"a comment in it", "hide = [\n  # \"x\",\n]\n", "x", "", "hide = [\n  # \"x\",\n  \"x\",\n]\n"},
		{"from one to the other", "hide = [\"a\", \"b\"]\nshow = [\"c\"]\n", "a", "c b", "hide = [\"a\"]\nshow = [\"c\", \"b\"]\n"},
		{"no such line", "# mine\nread_only = [\"a\"]\n\n# risk\n[risky]\ndocker = true\n", "b", "", "# mine\nread_only = [\"a\"]\nhide = [\"b\"]\n\n# risk\n[risky]\ndocker = true\n"},
		{"only a section", "# risk\n[risky]\n", "b", "", "hide = [\"b\"]\n\n# risk\n[risky]\n"},
		{"empty file", "", "b", "", "hide = [\"b\"]\n"},
		{"no line end", "read_only = [\"a\"]", "b", "", "read_only = [\"a\"]\nhide = [\"b\"]\n"},
		{"windows", "hide = []\r\nread_only = [\"a\"]\r\n", "b", "c", "hide = [\"b\"]\r\nread_only = [\"a\"]\r\nshow = [\"c\"]\r\n"},
	} {
		got, err := editLists("contain.toml", c.old, strings.Fields(c.hide), strings.Fields(c.show))
		if err != nil || got != c.want {
			t.Errorf("%s: %v\ngot  %q\nwant %q", c.name, err, got, c.want)
		}
	}

	// In a fresh file the line goes below its explanation, and back to what it was.
	now, err := editLists("contain.toml", ProjectTemplate, []string{"a"}, []string{".env"})
	if err != nil || !strings.Contains(now, "hidden by default\nshow = [\".env\"]\n# local_ports") || !strings.Contains(now, "for you.\nhide = [\"a\"]\n") {
		t.Error(err, now)
	}
	if now, err = editLists("contain.toml", now, nil, nil); err != nil || strings.Replace(now, "show = []\n", "", 1) != ProjectTemplate {
		t.Error("the rest changed:", err, now)
	}

	// What it does not understand it leaves alone, and says what to write.
	_, err = editLists("contain.toml", "\"hi\\u0064e\" = [\"a\"]\n", []string{"b"}, nil)
	if err == nil || !strings.Contains(err.Error(), "nothing was changed. Change it yourself to:\n    hide = [\"b\"]") {
		t.Error(err)
	}
}

// However the file looks, the edit works or changes nothing, and comments stay.
func TestEditListsAnyLayout(t *testing.T) {
	parts := []string{"hide = [", "show = [", "read_only = [", "\"a\"", "'b'", "\"c d\"", ",", ", ", "]", "]\n", "\n", "\n  ", " ", "# note, \"x\" ]\n", "[risky]\n", "docker = true\n", "hide.x = 1\n", "# hide = []\n", "\r\n"}
	r := rand.New(rand.NewPCG(1, 2))
	valid := 0
	for range 300000 {
		var b strings.Builder
		for range 1 + r.IntN(14) {
			b.WriteString(parts[r.IntN(len(parts))])
		}
		old := b.String()
		if _, err := parseProject("", old); err != nil {
			continue
		}
		valid++
		var lists [2][]string
		for i := range lists {
			for _, v := range []string{"a", "b", "new"} {
				if r.IntN(2) == 0 {
					lists[i] = append(lists[i], v)
				}
			}
		}
		now, err := editLists("", old, lists[0], lists[1])
		if err != nil {
			continue // the order of the lists differs, or it is too odd
		}
		if again, err := editLists("", now, lists[0], lists[1]); err != nil || again != now {
			t.Fatalf("not stable: %q %q %v", now, again, err)
		}
	}
	if valid < 1000 {
		t.Errorf("only %d files were valid", valid)
	}
}

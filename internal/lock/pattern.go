package lock

import (
	"fmt"
	"path"
	"regexp"
	"strings"
)

// Patterns are a small subset of .gitignore:
//
//	.env          a file or folder with this name, anywhere
//	*.pem         * matches anything except /
//	config/key    a path starting at the project folder
//	**/.git/hooks a path starting anywhere
//
// Matching ignores case, because the disk usually does.
type pattern struct {
	anchored bool
	parts    []string
}

func parsePattern(s string) (pattern, error) {
	t := strings.TrimSuffix(s, "/")
	if t == "" || strings.HasPrefix(t, "!") || strings.ContainsAny(t, "\"\\?[]{}\n\r") {
		return pattern{}, fmt.Errorf("pattern %q: only plain names, /, * and a leading **/ are supported", s)
	}
	p := pattern{anchored: strings.Contains(t, "/")}
	if strings.HasPrefix(t, "**/") {
		p.anchored, t = false, t[3:]
	}
	t = strings.TrimPrefix(t, "/")
	if path.Clean(t) != t || strings.HasPrefix(t, "..") || strings.Contains(t, "**") {
		return pattern{}, fmt.Errorf("pattern %q: only plain names, /, * and a leading **/ are supported", s)
	}
	p.parts = strings.Split(t, "/")
	return p, nil
}

func CheckPattern(s string) error { _, err := parsePattern(s); return err }

func globRegex(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r == '*':
			b.WriteString("[^/]*")
		case r >= 'a' && r <= 'z':
			fmt.Fprintf(&b, "[%c%c]", r, r-32)
		case r >= 'A' && r <= 'Z':
			fmt.Fprintf(&b, "[%c%c]", r+32, r)
		default:
			b.WriteString(regexp.QuoteMeta(string(r)))
		}
	}
	return b.String()
}

func (p pattern) prefix(workdir string) string {
	if p.anchored {
		return "^" + regexp.QuoteMeta(workdir) + "/"
	}
	return "/"
}

// self matches the item and, for folders, everything in it.
func (p pattern) self(workdir string) string {
	return p.prefix(workdir) + globRegex(strings.Join(p.parts, "/")) + "(/|$)"
}

// parents matches the folders leading to the item. Moving one of those aside
// would dodge a rule that is written in terms of paths.
func (p pattern) parents(workdir string) []string {
	var out []string
	for i := 1; i < len(p.parts); i++ {
		out = append(out, p.prefix(workdir)+globRegex(strings.Join(p.parts[:i], "/"))+"$")
	}
	return out
}

// Matcher answers, outside the lock, whether a path is covered by any pattern.
func Matcher(workdir string, patterns []string) (func(string) bool, error) {
	var res []*regexp.Regexp
	for _, s := range patterns {
		p, err := parsePattern(s)
		if err != nil {
			return nil, err
		}
		re, err := regexp.Compile(p.self(workdir))
		if err != nil {
			return nil, err
		}
		res = append(res, re)
	}
	return func(f string) bool {
		for _, re := range res {
			if re.MatchString(f) {
				return true
			}
		}
		return false
	}, nil
}

// Rule hides files from the agent, or shows them again. In a list of them, the
// last one that covers a file decides.
type Rule struct {
	Pattern string
	Show    bool
}

// Decider answers which rule decides about a path, if any.
func Decider(workdir string, rules []Rule) (func(string) (Rule, bool), error) {
	var covers []func(string) bool
	for _, r := range rules {
		m, err := Matcher(workdir, []string{r.Pattern})
		if err != nil {
			return nil, err
		}
		covers = append(covers, m)
	}
	return func(f string) (Rule, bool) {
		for i := len(rules) - 1; i >= 0; i-- {
			if covers[i](f) {
				return rules[i], true
			}
		}
		return Rule{}, false
	}, nil
}

// Hidden answers, outside the lock, whether the agent cannot read a path.
func Hidden(workdir string, rules []Rule) (func(string) bool, error) {
	decide, err := Decider(workdir, rules)
	if err != nil {
		return nil, err
	}
	return func(f string) bool {
		r, ok := decide(f)
		return ok && !r.Show
	}, nil
}

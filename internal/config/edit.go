package config

import (
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
)

// "contain hide" and "contain show" change the project's file itself, so that it
// says what counts. Only the two lists change: comments and layout stay.

var firstHeader = regexp.MustCompile(`(?m)^[ \t]*\[`)

// item is one text in a list, and where it stands with its quotes.
type item struct {
	from, to int
	text     string
}

// items reads the list whose [ is right before pos. end is the place of its ].
func items(text string, pos int) (all []item, end int, ok bool) {
	for i := pos; i < len(text); i++ {
		switch c := text[i]; c {
		case ']':
			return all, i, true
		case '#':
			n := strings.IndexByte(text[i:], '\n')
			if n < 0 {
				return nil, 0, false
			}
			i += n
		case '"', '\'': // no pattern holds a quote or backslash
			n := strings.IndexByte(text[i+1:], c)
			if n < 0 {
				return nil, 0, false
			}
			all = append(all, item{i, i + n + 2, text[i+1 : i+1+n]})
			i += n + 1
		}
	}
	return nil, 0, false
}

// setList makes the list called key at the top of a project's file hold want. It
// understands the usual ways to write one; editLists checks the outcome.
func setList(text, key string, want []string) string {
	top := len(text)
	if h := firstHeader.FindStringIndex(text); h != nil {
		top = h[0]
	}
	start := regexp.MustCompile(`(?m)^[ \t]*"?` + key + `"?[ \t]*=[ \t]*\[`).FindStringIndex(text[:top])
	if start == nil {
		if len(want) == 0 {
			return text
		}
		line := key + ` = ["` + strings.Join(want, `", "`) + `"]`
		if c := regexp.MustCompile(`(?m)^#[ \t]*` + key + `[ \t]*=.*$`).FindStringIndex(text[:top]); c != nil {
			return text[:c[1]] + "\n" + line + text[c[1]:] // below its explanation
		}
		at := top
		for top < len(text) { // above the explanation of the first section
			l := strings.LastIndexByte(strings.TrimSuffix(text[:at], "\n"), '\n') + 1
			if at == 0 || !strings.HasPrefix(text[l:at], "#") {
				break
			}
			at = l
		}
		before := strings.TrimRight(text[:at], " \t\n")
		after := text[len(before):]
		if before != "" {
			line = "\n" + line
		}
		if strings.TrimSpace(after) == "" {
			return before + line + "\n"
		}
		if !strings.HasPrefix(after, "\n\n") {
			line += "\n\n"
			after = strings.TrimPrefix(after, "\n")
		}
		return before + line + after
	}

	pos := start[1]
	all, _, ok := items(text, pos)
	if !ok {
		return text
	}
	for _, it := range slices.Backward(all) {
		if !slices.Contains(want, it.text) {
			text = cut(text, pos, it)
		}
	}
	for _, w := range want {
		all, end, ok := items(text, pos)
		if !ok {
			return text
		}
		if slices.ContainsFunc(all, func(it item) bool { return it.text == w }) {
			continue
		}
		text = add(text, pos, all, end, w)
	}
	return text
}

// cut takes an item out, with its line and the comment there if it has one to itself.
func cut(text string, pos int, it item) string {
	from := strings.LastIndexByte(text[:it.from], '\n') + 1
	to := len(text)
	if n := strings.IndexByte(text[it.to:], '\n'); n >= 0 {
		to = it.to + n + 1
	}
	rest := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(text[it.to:to]), ","))
	if from >= pos && strings.TrimSpace(text[from:it.from]) == "" && (rest == "" || rest[0] == '#') {
		return text[:from] + text[to:]
	}
	after := strings.TrimLeft(text[it.to:], " \t")
	if a, ok := strings.CutPrefix(after, ","); ok {
		return text[:it.from] + strings.TrimLeft(a, " \t")
	}
	before := strings.TrimRight(text[pos:it.from], " \t\n")
	if b, ok := strings.CutSuffix(before, ","); ok {
		return text[:pos] + b + text[it.to:]
	}
	return text[:it.from] + text[it.to:]
}

// add puts an item at the end of the list.
func add(text string, pos int, all []item, end int, w string) string {
	w = `"` + w + `"`
	line := strings.LastIndexByte(text[:end], '\n') + 1
	if line > pos && strings.TrimSpace(text[line:end]) == "" { // one item to a line
		indent := "  "
		if len(all) > 0 {
			last := all[len(all)-1]
			from := strings.LastIndexByte(text[:last.from], '\n') + 1
			if s := text[from:last.from]; strings.TrimSpace(s) == "" {
				indent = s
			}
			if _, e, _ := items(text, last.to); !strings.Contains(uncommented(text[last.to:e]), ",") {
				text = text[:last.to] + "," + text[last.to:]
				line++
			}
		}
		return text[:line] + indent + w + ",\n" + text[line:]
	}
	if len(all) > 0 {
		last := all[len(all)-1]
		return text[:last.to] + ", " + w + text[last.to:]
	}
	return text[:pos] + w + text[pos:]
}

func uncommented(s string) string { return regexp.MustCompile(`#[^\n]*`).ReplaceAllString(s, "") }

// editLists returns text with these lists, and with nothing else changed.
func editLists(path, text string, hide, show []string) (string, error) {
	now := text
	windows := strings.Contains(text, "\r\n") && strings.Count(text, "\r\n") == strings.Count(text, "\n")
	if windows {
		now = strings.ReplaceAll(now, "\r\n", "\n")
	}
	now = setList(setList(now, "hide", hide), "show", show)
	if windows {
		now = strings.ReplaceAll(now, "\n", "\r\n")
	}
	was, err := parseProject(path, text)
	if err != nil {
		return "", err
	}
	is, err := parseProject(path, now)
	right := err == nil && slices.Equal(is.Hide, hide) && slices.Equal(is.Show, show)
	if is.Hide, is.Show = was.Hide, was.Show; right && reflect.DeepEqual(is, was) {
		return now, nil
	}
	lines := ""
	for _, l := range []struct {
		key       string
		have, now []string
	}{{"hide", was.Hide, hide}, {"show", was.Show, show}} {
		if !slices.Equal(l.have, l.now) {
			lines += "\n    " + l.key + " = []"
			if len(l.now) > 0 {
				lines = strings.TrimSuffix(lines, "]") + `"` + strings.Join(l.now, `", "`) + `"]`
			}
		}
	}
	return "", fmt.Errorf("%s is written in a way that contain cannot edit, so nothing was changed. Change it yourself to:%s", path, lines)
}

// SetLists changes the hide and show lists in a project's file.
func SetLists(work string, hide, show []string) error {
	path := filepath.Join(work, ProjectFile)
	old, mode, err := readProject(path)
	if err != nil {
		return err
	}
	text, err := editLists(path, old, hide, show)
	if err != nil || text == old {
		return err
	}
	if err := replaceProject(path, old, text, mode); err != nil {
		return errors.Join(err, errors.New("nothing was changed"))
	}
	return nil
}

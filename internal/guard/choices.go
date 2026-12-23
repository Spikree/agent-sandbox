package guard

import (
	"bytes"
	"encoding/json"
	"slices"
)

// Choices are the "don't ask again" answers given to Claude in one project.
type Choices struct {
	Allow []string `json:"allow,omitempty"`
	Deny  []string `json:"deny,omitempty"`
	Ask   []string `json:"ask,omitempty"`
}

func (c Choices) lists() map[string][]string {
	return map[string][]string{"allow": c.Allow, "deny": c.Deny, "ask": c.Ask}
}

type object = map[string]json.RawMessage

func parse(b []byte) (top, perms object, err error) {
	top, perms = object{}, object{}
	if len(bytes.TrimSpace(b)) == 0 {
		return
	}
	if err = json.Unmarshal(b, &top); err == nil && top["permissions"] != nil {
		err = json.Unmarshal(top["permissions"], &perms)
	}
	return
}

func same(a, b json.RawMessage) bool {
	var x, y bytes.Buffer
	return json.Compact(&x, a) == nil && json.Compact(&y, b) == nil && bytes.Equal(x.Bytes(), y.Bytes())
}

// CheckChoices accepts changes to the permission lists and nothing else. The
// same file can also hold hooks, which are commands that run by themselves.
func CheckChoices(base, now []byte) string {
	bt, bp, err := parse(base)
	if err != nil {
		return "unreadable settings"
	}
	nt, np, err := parse(now)
	if err != nil {
		return "unreadable settings"
	}
	for k, v := range nt {
		if k != "permissions" && !same(bt[k], v) {
			return k
		}
	}
	for k, v := range np {
		if k == "allow" || k == "deny" || k == "ask" {
			var l []string
			if json.Unmarshal(v, &l) != nil {
				return "permissions." + k
			}
		} else if !same(bp[k], v) {
			return "permissions." + k
		}
	}
	return ""
}

// Merge adds saved choices to a settings file.
func Merge(base []byte, c Choices) ([]byte, error) {
	if len(c.Allow)+len(c.Deny)+len(c.Ask) == 0 {
		return base, nil
	}
	top, perms, err := parse(base)
	if err != nil {
		return nil, err
	}
	for k, add := range c.lists() {
		var l []string
		if perms[k] != nil {
			if err := json.Unmarshal(perms[k], &l); err != nil {
				return nil, err
			}
		}
		for _, a := range add {
			if !slices.Contains(l, a) {
				l = append(l, a)
			}
		}
		if len(l) > 0 {
			perms[k], _ = json.Marshal(l)
		}
	}
	top["permissions"], _ = json.Marshal(perms)
	b, err := json.MarshalIndent(top, "", "  ")
	return append(b, '\n'), err
}

// Extract returns the choices in now that are not in base.
func Extract(base, now []byte) Choices {
	_, bp, _ := parse(base)
	_, np, err := parse(now)
	var c Choices
	if err != nil {
		return c
	}
	for k, dst := range map[string]*[]string{"allow": &c.Allow, "deny": &c.Deny, "ask": &c.Ask} {
		var b, n []string
		json.Unmarshal(bp[k], &b)
		json.Unmarshal(np[k], &n)
		for _, r := range n {
			if !slices.Contains(b, r) && len(*dst) < 1000 {
				*dst = append(*dst, r)
			}
		}
	}
	return c
}

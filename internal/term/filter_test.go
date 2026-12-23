package term

import (
	"bytes"
	"testing"
)

func TestFilter(t *testing.T) {
	for in, want := range map[string]string{
		"plain é 漢 ©\r\n":                          "plain é 漢 ©\r\n",
		"\x1b[1;31mred\x1b[0m\x1b[?1049h":          "\x1b[1;31mred\x1b[0m\x1b[?1049h",
		"\x1b]0;title\x07x":                        "\x1b]0;title\x1b\\x",
		"\x1b]8;;http://a\x1b\\l\x1b]8;;\x07":      "\x1b]8;;http://a\x1b\\l\x1b]8;;\x1b\\",
		"a\x1b]52;c;ZXZpbA==\x07b":                 "ab",
		"a\x1b]52;c;ZXZpbA==\x1b\\b":               "ab",
		"a\xc2\x9d52;c;ZXZpbA==\xc2\x9cb":          "ab",
		"a\x1b]1337;File=x:y\x07b":                 "ab",
		"a\x1bPtmux;\x1b\x1b]52;c;ZQ==\x07\x1b\\b": "ab",
		"a\x1b_Gt=f;L2V0Yw==\x1b\\b":               "ab",
		"a\x1b[21tb":                               "ab",
		"a\x1b]0;x\x1b]52;c;ZQ==\x07b":             "ab",
		"a\x1b]052;c;ZQ==\x07b":                    "ab",
		"a\x1b]0;x\n52\x07b":                       "ab",
	} {
		for size := 1; size <= len(in); size++ { // every way of splitting it up
			var b bytes.Buffer
			f := &Filter{W: &b}
			for i := 0; i < len(in); i += size {
				f.Write([]byte(in[i:min(i+size, len(in))]))
			}
			if b.String() != want {
				t.Fatalf("size %d: %q -> %q, want %q", size, in, b.String(), want)
			}
		}
	}
}

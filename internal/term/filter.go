// Package term gives the agent a terminal of its own and removes the few
// terminal commands that reach beyond drawing text.
package term

import "io"

// Filter passes normal terminal output through and drops:
//   - OSC commands other than titles, links, colours and prompt marks. OSC 52
//     sets the clipboard and OSC 1337 can write files.
//   - DCS, APC, PM and SOS strings. They can wrap a hidden OSC 52 (tmux) or ask
//     the terminal to open files (kitty graphics).
//   - Requests to report the title, which would type agent text as input.
//
// It works byte by byte, so splitting a command over several writes does not help.
type Filter struct {
	W     io.Writer
	state int
	buf   []byte
	big   bool // the current command is too long to be legitimate
	out   []byte
}

const (
	text = iota
	esc
	c2      // first byte of a two-byte control character
	csi     // ESC [
	osc     // ESC ]
	oscEsc  // ESC seen inside an OSC
	skip    // inside a dropped string
	skipEsc // ESC seen inside a dropped string
)

const maxOSC = 8 << 10

var okOSC = map[string]bool{"0": true, "1": true, "2": true, "4": true, "8": true, "9": true, "10": true, "11": true, "12": true,
	"104": true, "110": true, "111": true, "112": true, "133": true}

func (f *Filter) Write(p []byte) (int, error) {
	f.out = f.out[:0]
	for _, b := range p {
		f.step(b)
	}
	if len(f.out) > 0 {
		if _, err := f.W.Write(f.out); err != nil {
			return 0, err
		}
	}
	return len(p), nil
}

func (f *Filter) start(kind byte) { // kind is the 7-bit form: ESC <kind>
	f.buf, f.big = f.buf[:0], false
	switch kind {
	case '[':
		f.state = csi
	case ']':
		f.state = osc
	case 'P', '_', '^', 'X':
		f.state = skip
	}
}

func (f *Filter) step(b byte) {
	switch f.state {
	case text:
		switch b {
		case 0x1b:
			f.state = esc
		case 0xc2:
			f.state = c2
		default:
			f.out = append(f.out, b)
		}
	case c2:
		f.state = text
		if b >= 0x80 && b <= 0x9f { // C1 control: treat as ESC plus the 7-bit letter
			f.state = esc
			f.step(b - 0x40)
			return
		}
		f.out = append(f.out, 0xc2)
		f.step(b)
	case esc:
		switch b {
		case '[', ']', 'P', '_', '^', 'X':
			f.start(b)
		case 0x1b:
		case '\\': // end of a string that was dropped
			f.state = text
		default:
			f.state = text
			f.out = append(f.out, 0x1b, b)
		}
	case csi:
		switch {
		case b == 0x1b:
			f.state = esc
		case b == 0x18 || b == 0x1a: // cancel
			f.state = text
		case b < 0x20: // terminals act on control characters even here
			f.out = append(f.out, b)
		case b >= 0x40 && b <= 0x7e:
			f.state = text
			if b == 't' && (string(f.buf) == "20" || string(f.buf) == "21" || len(f.buf) > 2 && (string(f.buf[:3]) == "20;" || string(f.buf[:3]) == "21;")) {
				return
			}
			if !f.big {
				f.out = append(append(append(f.out, 0x1b, '['), f.buf...), b)
			}
		default:
			if f.big = f.big || len(f.buf) >= 256; !f.big {
				f.buf = append(f.buf, b)
			}
		}
	case osc:
		switch {
		case b == 0x07:
			f.endOSC()
		case b == 0x1b:
			f.state = oscEsc
		case b == 0x18 || b == 0x1a:
			f.state = text
		default:
			if f.big = f.big || len(f.buf) >= maxOSC; !f.big {
				f.buf = append(f.buf, b)
			}
			if n := len(f.buf); n >= 2 && f.buf[n-2] == 0xc2 && b == 0x9c { // 8-bit terminator
				f.buf = f.buf[:n-2]
				f.endOSC()
			}
		}
	case oscEsc:
		if b == '\\' {
			f.endOSC()
			return
		}
		f.state = esc
		f.step(b)
	case skip:
		switch b {
		case 0x1b:
			f.state = skipEsc
		case 0x18, 0x1a:
			f.state = text
		}
	case skipEsc:
		if b == '\\' {
			f.state = text
			return
		}
		f.state = esc
		f.step(b)
	}
}

func (f *Filter) endOSC() {
	f.state = text
	n := 0
	for n < len(f.buf) && f.buf[n] != ';' {
		n++
	}
	if f.big || !okOSC[string(f.buf[:n])] {
		return
	}
	for _, b := range f.buf {
		if b < 0x20 {
			return
		}
	}
	f.out = append(append(append(f.out, 0x1b, ']'), f.buf...), 0x1b, '\\')
}

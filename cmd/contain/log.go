package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"syscall"
	"time"
	"unicode"

	"contain/internal/proxy"
)

// A project has one log, out of the agent's reach. The proxy writes the
// connections to it, and note what contain told the user during a session.

// The messages are also in a file in the project, for reading. Both are empty for
// commands that do not start an agent.
var messageLog, messageFile string

const timeFormat = "2006-01-02 15:04:05"

type message struct {
	Time    time.Time `json:"time"`
	Message string    `json:"message"`
}

// note adds a message to the log. The user has seen it already, so a log that
// cannot be written is no reason to stop.
func note(f string, v ...any) {
	if messageLog == "" {
		return
	}
	// Short enough for one line of the scanner in showLog.
	m := message{time.Now(), fmt.Sprintf("%.4000s", fmt.Sprintf(f, v...))}
	noteInProject(m)
	l, err := proxy.OpenLog(messageLog)
	if err != nil {
		return
	}
	defer l.Close()
	b, _ := json.Marshal(m)
	l.Write(append(b, '\n'))
}

// noteInProject runs outside the lock but writes where an agent, or whoever made
// the project, can have put things. A link here could lead to any file.
func noteInProject(m message) {
	f, err := os.OpenFile(messageFile, os.O_CREATE|os.O_APPEND|os.O_WRONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0o644)
	if err != nil {
		return
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Sys().(*syscall.Stat_t).Nlink != 1 {
		return
	}
	f.WriteString(m.text(""))
}

// text gives every line the time. File names can hold characters that control
// the terminal, so those are left out.
func (m message) text(from string) string {
	var b strings.Builder
	for l := range strings.SplitSeq(strings.TrimRight(m.Message, "\n"), "\n") {
		fmt.Fprintf(&b, "%s  %s%s\n", m.Time.Local().Format(timeFormat), from, strings.Map(func(r rune) rune {
			if unicode.IsControl(r) {
				return -1
			}
			return r
		}, l))
	}
	return b.String()
}

func (a *app) showLog() error {
	f, err := os.Open(a.logPath())
	if errors.Is(err, os.ErrNotExist) {
		fmt.Println("Nothing has been logged for this folder yet.")
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		var e struct {
			proxy.Entry
			Message string `json:"message"`
		}
		if json.Unmarshal(sc.Bytes(), &e) != nil {
			continue
		}
		if e.Message != "" {
			fmt.Print(message{e.Time, e.Message}.text("contain  "))
			continue
		}
		verdict := "BLOCKED"
		if e.Allowed {
			verdict = "allowed"
		}
		// The address comes from the agent; %q keeps it from controlling the terminal.
		fmt.Printf("%s  %s  %s  (%s)\n", e.Time.Local().Format(timeFormat), verdict, strings.Trim(fmt.Sprintf("%q", e.Site), `"`), e.Reason)
	}
	return sc.Err()
}

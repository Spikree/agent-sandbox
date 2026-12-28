package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"
	"unicode"

	"contain/internal/proxy"
)

// A project has one log, out of the agent's reach. The proxy writes the
// connections to it, and note what contain told the user during a session.

// messageLog is empty for commands that do not start an agent.
var messageLog string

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
	l, err := proxy.OpenLog(messageLog)
	if err != nil {
		return
	}
	defer l.Close()
	// Short enough for one line of the scanner in showLog.
	b, _ := json.Marshal(message{time.Now(), fmt.Sprintf("%.4000s", fmt.Sprintf(f, v...))})
	l.Write(append(b, '\n'))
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
		at := e.Time.Local().Format("2006-01-02 15:04:05")
		if e.Message != "" {
			for l := range strings.SplitSeq(strings.TrimRight(e.Message, "\n"), "\n") {
				fmt.Printf("%s  contain  %s\n", at, strings.Map(func(r rune) rune {
					if unicode.IsControl(r) {
						return -1
					}
					return r
				}, l))
			}
			continue
		}
		verdict := "BLOCKED"
		if e.Allowed {
			verdict = "allowed"
		}
		// The address comes from the agent; %q keeps it from controlling the terminal.
		fmt.Printf("%s  %s  %s  (%s)\n", at, verdict, strings.Trim(fmt.Sprintf("%q", e.Site), `"`), e.Reason)
	}
	return sc.Err()
}

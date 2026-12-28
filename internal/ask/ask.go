// Package ask shows a macOS pop-up. It runs outside the lock, in a separate
// system process, so the agent can neither draw over it nor answer it.
package ask

import (
	"context"
	"os/exec"
	"strings"
	"time"
)

type Answer int

const (
	Block Answer = iota
	Once
	Always
)

const script = `on run argv
	set r to display dialog (item 1 of argv) with title "contain" buttons {"Always allow for this project", "Allow this time", "Block"} default button "Block" with icon caution giving up after 90
	if gave up of r then return "Block"
	return button returned of r
end run`

// Site asks whether the agent may connect. Anything but a clear yes is a no.
func Site(ctx context.Context, agent, site, project string, own bool) Answer {
	msg := agent + " wants to connect to:\n\n" + site + "\n\nProject: " + project +
		"\n\nIf you allow this, the agent could send anything in the project folder there. contain cannot see what is sent." +
		"\n\nIf you did not expect this, choose Block."
	if own {
		msg = "This is a device on your OWN NETWORK, such as a router, printer or storage drive.\n\n" + msg
	}
	ctx, cancel := context.WithTimeout(ctx, 100*time.Second)
	defer cancel()
	// Text is passed as an argument, never pasted into the script.
	out, err := exec.CommandContext(ctx, "/usr/bin/osascript", "-e", script, msg).Output()
	if err != nil {
		return Block
	}
	switch strings.TrimSpace(string(out)) {
	case "Allow this time":
		return Once
	case "Always allow for this project":
		return Always
	}
	return Block
}

// Confirm asks a yes or no question. Anything but a clear yes is a no.
func Confirm(ctx context.Context, msg, yes, no string) bool {
	const script = `on run argv
	set r to display dialog (item 1 of argv) with title "contain" buttons {item 2 of argv, item 3 of argv} default button 2 with icon caution giving up after 90
	if gave up of r then return ""
	return button returned of r
end run`
	ctx, cancel := context.WithTimeout(ctx, 100*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "/usr/bin/osascript", "-e", script, msg, yes, no).Output()
	return err == nil && strings.TrimSpace(string(out)) == yes
}

// Open asks whether to show a local page in the user's browser.
func Open(ctx context.Context, agent, url string) bool {
	return Confirm(ctx, agent+" wants to open this page in your browser:\n\n"+url+
		"\n\nThe page comes from a server it started. Your browser is not locked, so the page can connect to any site.", "Open", "Don't open")
}

// Notify shows a notification, which needs no answer.
func Notify(ctx context.Context, title, msg string) {
	const script = `on run argv
	display notification (item 2 of argv) with title "contain" subtitle (item 1 of argv)
end run`
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	exec.CommandContext(ctx, "/usr/bin/osascript", "-e", script, title, msg).Run()
}

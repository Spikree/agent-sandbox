// Command shell stands in for the agent: it runs a script.
package main

import (
	"os"
	"syscall"
)

func main() {
	syscall.Exec("/bin/bash", append([]string{"bash", "-c"}, os.Args[1:]...), os.Environ())
}

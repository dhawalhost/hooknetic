// Command hookento is the command-line companion to the service.
package main

import (
	"fmt"
	"os"
)

const usage = `usage:
  hookento listen     forward events to your machine (-h for options)
  hookento license    create licence keys for customers who self-host`

func main() {
	commands := map[string]func([]string) error{"listen": listen, "license": licenses}
	if len(os.Args) < 2 || commands[os.Args[1]] == nil {
		fmt.Fprintln(os.Stderr, usage)
		os.Exit(2)
	}
	if err := commands[os.Args[1]](os.Args[2:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// Command vim runs the NeoVim UI in the terminal.
package main

import (
	"flag"
	"fmt"
	"os"

	"github.com/losinggeneration/vim.rovel/app"
)

func main() {
	flag.Parse()

	if err := app.Run(app.Options{Args: flag.Args()}); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

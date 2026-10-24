// Command vim-sdl3 runs the NeoVim UI in an SDL3 window.
package main

import (
	"flag"
	"fmt"
	"os"

	"github.com/losinggeneration/rovel/backend/sdl3"
	"github.com/losinggeneration/vim.rovel/app"
)

func main() {
	flag.Parse()

	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := app.FontEnv()
	if err != nil {
		return err
	}

	opts := sdl3.DefaultOptions()
	if cfg.FontPath != "" {
		opts.FontPath = cfg.FontPath
	}
	if cfg.FontSize > 0 {
		opts.FontSize = cfg.FontSize
	}
	if cfg.CellWidth > 0 {
		opts.CellWidth = cfg.CellWidth
	}
	if cfg.CellHeight > 0 {
		opts.CellHeight = cfg.CellHeight
	}

	b, err := sdl3.New(opts)
	if err != nil {
		return err
	}

	return app.Run(app.Options{Backend: b, Args: flag.Args()})
}

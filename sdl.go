//go:build sdl

package main

import (
	"github.com/losinggeneration/rovel/backend/sdl"
)

func init() {
	opts := sdl.DefaultOptions()
	if cfg, err := sdlFontEnv(); err != nil {
		panic(err)
	} else {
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
	}

	var err error
	b, err := sdl.New(opts)
	if err != nil {
		panic(err)
	}

	appOpts.Backend = b
}

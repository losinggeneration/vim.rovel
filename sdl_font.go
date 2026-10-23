//go:build sdl || sdl3

package main

import (
	"fmt"
	"os"
	"strconv"
)

type sdlFontConfig struct {
	FontPath   string
	FontSize   int
	CellWidth  int
	CellHeight int
}

func sdlFontEnv() (sdlFontConfig, error) {
	var cfg sdlFontConfig

	if path := os.Getenv("ROVEL_FONT"); path != "" {
		cfg.FontPath = path
	}

	var err error
	if cfg.FontSize, err = positiveIntEnv("ROVEL_FONT_SIZE"); err != nil {
		return sdlFontConfig{}, err
	}

	if cfg.CellWidth, err = positiveIntEnv("ROVEL_CELL_WIDTH"); err != nil {
		return sdlFontConfig{}, err
	}

	if cfg.CellHeight, err = positiveIntEnv("ROVEL_CELL_HEIGHT"); err != nil {
		return sdlFontConfig{}, err
	}

	return cfg, nil
}

func positiveIntEnv(name string) (int, error) {
	value := os.Getenv(name)
	if value == "" {
		return 0, nil
	}

	n, err := strconv.Atoi(value)
	if err != nil || n <= 0 {
		return 0, fmt.Errorf("%s must be a positive integer", name)
	}

	return n, nil
}

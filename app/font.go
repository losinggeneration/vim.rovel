package app

import (
	"fmt"
	"os"
	"strconv"
)

// FontConfig holds font overrides for pixel backends. Zero fields mean unset.
type FontConfig struct {
	FontPath   string
	FontSize   int
	CellWidth  int
	CellHeight int
}

// FontEnv reads FontConfig from ROVEL_FONT, ROVEL_FONT_SIZE, ROVEL_CELL_WIDTH
// and ROVEL_CELL_HEIGHT.
func FontEnv() (FontConfig, error) {
	var cfg FontConfig

	if path := os.Getenv("ROVEL_FONT"); path != "" {
		cfg.FontPath = path
	}

	var err error
	if cfg.FontSize, err = positiveIntEnv("ROVEL_FONT_SIZE"); err != nil {
		return FontConfig{}, err
	}

	if cfg.CellWidth, err = positiveIntEnv("ROVEL_CELL_WIDTH"); err != nil {
		return FontConfig{}, err
	}

	if cfg.CellHeight, err = positiveIntEnv("ROVEL_CELL_HEIGHT"); err != nil {
		return FontConfig{}, err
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

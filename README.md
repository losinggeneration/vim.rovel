# vim.rovel

vim.rovel is a Neovim UI written in Go on top of
[rovel](https://github.com/losinggeneration/rovel), my terminal UI library. It
runs `nvim --embed` and draws the editor through rovel, either in the terminal
or in an SDL window.

## This is a demo

I wrote this to see how well rovel holds up against a real program with a
real protocol behind it. It's a proof of concept and isn't meant to be used as
your editor. If you want a Neovim GUI, use one of the established ones like
[Neovide](https://neovide.dev) or just run `nvim` in your terminal.

Issues and pull requests are disabled and I'm not looking for contributors.
Things get fixed when they get in the way of testing rovel, and parts of the
UI protocol are missing because rovel didn't need them yet. Feel free to fork
it if you want to take it somewhere.

## What it does

- Draws Neovim's grid with the `ext_linegrid` protocol, including highlights,
  scrolling & wide characters
- Renders the command line and popup menu as rovel widgets (`ext_cmdline`,
  `ext_popupmenu`) instead of letting Neovim draw them in the grid
- Passes mouse input & bracketed paste through to Neovim
- Builds three binaries from the same code, one per rovel backend

| Binary     | Backend                                                                 |
| ---------- | ----------------------------------------------------------------------- |
| `vim`      | Terminal (falls back to ANSI on `/dev/tty` when stdio isn't a terminal) |
| `vim-sdl`  | SDL2 window                                                             |
| `vim-sdl3` | SDL3 window                                                             |

Multigrid, external messages & external tabline aren't implemented.

## Building

You need Go 1.26+, `nvim` on your `PATH`, and a checkout of rovel. The modules
reference rovel at `v0.0.0`, so builds go through a `go.work` that points at
the local checkout. Mine looks like this, with rovel checked out at `../rovel`:

```
go 1.26.5

use (
 .
 ../rovel
 ../rovel/backend/sdl
 ../rovel/backend/sdl3
 ./cmd/vim
 ./cmd/vim-sdl
 ./cmd/vim-sdl3
)
```

Then build whichever binary you want:

```
go build ./cmd/vim
go build ./cmd/vim-sdl    # needs SDL2 development libraries
go build ./cmd/vim-sdl3   # needs SDL3 development libraries
```

## Running

Any arguments go straight to Neovim, so this works the same way `nvim` does:

```
./vim main.go
```

The SDL builds read font settings from the environment:

| Variable            | Meaning               |
| ------------------- | --------------------- |
| `ROVEL_FONT`        | Path to a font file   |
| `ROVEL_FONT_SIZE`   | Font size             |
| `ROVEL_CELL_WIDTH`  | Cell width in pixels  |
| `ROVEL_CELL_HEIGHT` | Cell height in pixels |

## License

[The Universal Permissive License (UPL), Version 1.0](LICENSE).

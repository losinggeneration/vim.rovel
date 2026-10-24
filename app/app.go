// Package app runs the NeoVim UI on a rovel backend. Each binary under cmd/
// picks its backend and calls Run.
package app

import (
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/losinggeneration/rovel"
	"github.com/losinggeneration/rovel/backend"
	"github.com/losinggeneration/rovel/backend/ansi"
	"github.com/losinggeneration/vim.rovel/ui"
	"golang.org/x/sys/unix"
)

// Options configures Run.
type Options struct {
	// Backend renders the UI. Nil uses rovel's default terminal backend, or
	// ANSI on /dev/tty when stdio isn't a terminal (for example when invoked
	// via xargs or with piped input).
	Backend backend.Backend

	// Args are passed to Neovim, typically the files to open.
	Args []string
}

// Run starts Neovim and blocks until it quits.
func Run(opts Options) (err error) {
	appOpts := rovel.AppOpts{
		Backend: opts.Backend,
		Input: rovel.InputOpts{
			Mouse:          true,
			BracketedPaste: true,
		},
	}

	var tty *os.File

	if appOpts.Backend == nil && (!isTerminal(os.Stdin) || !isTerminal(os.Stdout)) {
		tty, err = os.OpenFile("/dev/tty", os.O_RDWR, 0)
		if err != nil {
			return fmt.Errorf("failed to open /dev/tty: %w", err)
		}

		b, err := ansi.New(nil, ansi.Options{
			Input:  tty,
			Output: tty,
		})
		if err != nil {
			_ = tty.Close()

			return fmt.Errorf("failed to create ansi backend: %w", err)
		}

		appOpts.Backend = b
	}

	// Create the rovel.App first so we can reference it in callbacks
	app, err := rovel.New(appOpts)
	if err != nil {
		if tty != nil {
			_ = tty.Close()
		}

		return fmt.Errorf("failed to create TUI app: %w", err)
	}

	defer func() {
		if err := app.Restore(); err != nil {
			fmt.Fprintf(os.Stderr, "Failed to restore terminal: %v\n", err)
		}

		if tty != nil {
			_ = tty.Close()
		}

		app.Quit()
	}()

	var nv *ui.NeoVim

	// Deferred panic handler - catches any panic and ensures cleanup
	defer func() {
		app.Restore()

		if r := recover(); r != nil {
			err = fmt.Errorf("panic recovered: %v", r)
		}

		if nv != nil {
			nv.Close()
		}
	}()

	// Create NeoVim instance, passing any command-line file arguments
	nv, err = ui.New(opts.Args...)
	if err != nil {
		return fmt.Errorf("failed to create NeoVim instance: %w", err)
	}

	// Wire up overlay functions for cmdline display
	nv.SetOverlayFuncs(
		func(opts rovel.OverlayOpts) *rovel.Overlay { return app.ShowOverlay(opts) },
		func() *rovel.Overlay { return app.DismissOverlay() },
		func(id rovel.ID) *rovel.Overlay { return app.DismissOverlayByID(id) },
	)

	// Wire up app.Post so Neovim redraw events can trigger repaints
	// from the Serve goroutine in a goroutine-safe way.
	nv.SetPost(app.Post)

	// Wire up PostInvalidateAll so Neovim redraw events can trigger repaints
	// from the Serve goroutine in a goroutine-safe way.
	nv.SetPostInvalidateAll(app.PostInvalidateAll)

	// Set quit handler - App.Quit() now wakes the event loop itself
	nv.SetOnQuit(app.Quit)

	// Set the NeoVim view as the root
	app.SetRoot(nv)

	// Enable the app to get the terminal
	if err := app.Enable(); err != nil {
		return fmt.Errorf("failed to enable TUI: %w", err)
	}

	// Get actual terminal size and notify Neovim
	size := app.Size()
	nv.Resize(size.W, size.H)

	// Set up signal handling for graceful shutdown
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)

	// Run signal handler in goroutine - just trigger quit, let defer handle cleanup
	go func() {
		<-sigCh

		app.Quit()
	}()

	if err := app.Run(); err != nil {
		return fmt.Errorf("app.Run returned error: %w", err)
	}

	return nil
}

// isTerminal reports whether f is connected to a terminal.
func isTerminal(f *os.File) bool {
	var termios unix.Termios

	return unix.IoctlSetTermios(int(f.Fd()), unix.TCGETS, &termios) == nil
}

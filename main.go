// Package main is the entry point for the NeoVim TUI application.
package main

import (
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/losinggeneration/rovel"
	"github.com/losinggeneration/rovel/backend/ansi"
	"github.com/losinggeneration/vim.rovel/ui"
	"golang.org/x/sys/unix"
)

var nvimView *ui.NeoVim

func main() {
	flag.Parse()

	// Build AppOpts, overriding the backend when stdio is not attached to a tty
	// (for example when invoked via xargs or with piped input).
	appOpts := rovel.AppOpts{
		Input: rovel.InputOpts{
			Mouse:          true,
			BracketedPaste: true,
		},
	}

	var tty *os.File

	if !isTerminal(os.Stdin) || !isTerminal(os.Stdout) {
		var err error

		tty, err = os.OpenFile("/dev/tty", os.O_RDWR, 0)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Failed to open /dev/tty: %v\n", err)
			os.Exit(1)
		}

		b, err := ansi.New(nil, ansi.Options{
			Input:  tty,
			Output: tty,
		})
		if err != nil {
			_ = tty.Close()

			fmt.Fprintf(os.Stderr, "Failed to create ansi backend: %v\n", err)
			os.Exit(1)
		}

		appOpts.Backend = b
	}

	// Create the rovel.App first so we can reference it in callbacks
	app, err := rovel.New(appOpts)
	if err != nil {
		if tty != nil {
			_ = tty.Close()
		}

		fmt.Fprintf(os.Stderr, "Failed to create TUI app: %v\n", err)
		os.Exit(1)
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

	// Deferred panic handler - catches any panic and ensures cleanup
	defer func() {
		app.Restore()

		if r := recover(); r != nil {
			fmt.Fprintf(os.Stderr, "Panic recovered: %v\n", r)
			cleanupAndReraise()
		} else {
			cleanupAndReraise()
		}
	}()

	// Create NeoVim instance, passing any command-line file arguments
	nv, err := ui.New(flag.Args()...)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Failed to create NeoVim instance: %v\n", err)
		os.Exit(1)
	}

	nvimView = nv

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
		fmt.Fprintf(os.Stderr, "Failed to enable TUI: %v\n", err)
		os.Exit(1)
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

	// Run the app
	if err := app.Run(); err != nil {
		fmt.Fprintf(os.Stderr, "app.Run returned error: %v\n", err)
	}
}

// cleanupAndReraise handles all cleanup (terminal restore) and re-raises any panic.
func cleanupAndReraise() {
	// Close nvim if it exists
	if nvimView != nil {
		nvimView.Close()
	}
}

// isTerminal reports whether f is connected to a terminal.
func isTerminal(f *os.File) bool {
	var termios unix.Termios

	return unix.IoctlSetTermios(int(f.Fd()), unix.TCGETS, &termios) == nil
}

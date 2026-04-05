// Package main is the entry point for the NeoVim TUI application.
package main

import (
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/losinggeneration/tui"
	"github.com/losinggeneration/tui/backend/ansi"
	"github.com/losinggeneration/tui/geom"
	"github.com/losinggeneration/vim.rovel/debug"
	"github.com/losinggeneration/vim.rovel/ui"
	"golang.org/x/sys/unix"
)

var nvimView *ui.NeoVim

func main() {
	flag.Parse()

	// Log startup
	debug.SetFile(os.Stderr)

	// Build AppOpts, overriding the backend when stdio is not attached to a tty
	// (for example when invoked via xargs or with piped input).
	appOpts := tui.AppOpts{
		Input: tui.InputOpts{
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

	// Create the tui.App first so we can reference it in callbacks
	app, err := tui.New(appOpts)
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
			cleanupAndReraise(func(err any) {
				debug.Printf("Panic re-raised: %v", err)
			})
		} else {
			cleanupAndReraise(nil)
		}
	}()

	// Create NeoVim instance, passing any command-line file arguments
	nv, err := ui.New(flag.Args()...)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Failed to create NeoVim instance: %v\n", err)
		os.Exit(1)
	}

	nvimView = nv

	// quitApp calls app.Quit() and then posts a no-op to wake the event loop.
	// app.Quit() only sets running=false but does NOT wake the select loop.
	// Without the wake, the loop stays blocked waiting for the next input event.
	quitApp := func() {
		app.Quit()
		_ = app.Post(func(_ *tui.UpdateCtx) {}) // wake the event loop
	}

	// Set quit handler
	nv.SetOnQuit(func() {
		quitApp()
	})

	// Wire up app.Post so Neovim redraw events can trigger repaints
	// from the Serve goroutine in a goroutine-safe way.
	nv.SetPost(app.Post)

	// Create root view that wraps the NeoVim view
	root := NewRootView(nv)
	app.SetRoot(root)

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

		quitApp()
	}()

	// Run the app
	if err := app.Run(); err != nil {
		debug.Printf("app.Run returned error: %v", err)
	}
}

// cleanupAndReraise handles all cleanup (terminal restore, log flush) and re-raises any panic.
func cleanupAndReraise(reRaise func(err any)) {
	// Close nvim if it exists
	if nvimView != nil {
		nvimView.Close()
	}

	// Flush and show debug logs
	debug.Flush()

	if reRaise != nil {
		reRaise(nil)
	}
}

// RootView is the root view that contains the NeoVim editor.
type RootView struct {
	nv *ui.NeoVim
	id tui.ID
}

// NewRootView creates a new RootView with a proper ID.
func NewRootView(nv *ui.NeoVim) *RootView {
	return &RootView{
		nv: nv,
		id: tui.NewID(),
	}
}

// ID returns the unique identifier for this view.
func (r *RootView) ID() tui.ID {
	return r.id
}

// Focusable returns true so the root receives keyboard events.
func (r *RootView) Focusable() bool {
	return true
}

// MinSize returns the minimum size for the root view.
func (r *RootView) MinSize() geom.Size {
	return r.nv.MinSize()
}

// Layout positions the root view.
func (r *RootView) Layout(rect geom.Rect) {
	r.nv.Layout(rect)
}

// Size returns the current size of the nvim view.
func (r *RootView) Size() (int, int) {
	return r.nv.Size()
}

// Rect returns the current rect of the view.
func (r *RootView) Rect() geom.Rect {
	return r.nv.Rect()
}

// Paint renders the root view.
func (r *RootView) Paint(d tui.Drawer, ctx *tui.Ctx) {
	r.nv.Paint(d, ctx)
}

// Handle processes events for the root view.
func (r *RootView) Handle(e tui.Event, ctx *tui.Ctx) bool {
	// Resize events are handled in Layout() which is called before Handle.
	// This ensures neovim is notified of size changes via the layout pass.
	return r.nv.Handle(e, ctx)
}

// isTerminal reports whether f is connected to a terminal.
func isTerminal(f *os.File) bool {
	var termios unix.Termios

	return unix.IoctlSetTermios(int(f.Fd()), unix.TCGETS, &termios) == nil
}

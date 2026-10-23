// Package ui provides a TUI view for embedded Neovim using the v0.2 framework.
package ui

import (
	"fmt"
	"os"
	"sync"
	"time"

	"github.com/losinggeneration/rovel"
	"github.com/losinggeneration/rovel/geom"
	"github.com/losinggeneration/rovel/style"
	"github.com/losinggeneration/vim.rovel/debug"
	"github.com/neovim/go-client/nvim"
)

// NeoVim represents the embedded Neovim instance and its state.
type NeoVim struct {
	id rovel.ID
	nv *nvim.Nvim

	// Grid dimensions
	width  int
	height int
	grid   [][]Cell

	// Cursor position on grid 1
	cursorRow int
	cursorCol int

	// Highlight table: id -> rgb_attr
	hlTable map[int]HlAttr

	// Default colors (set by default_colors_set)
	defaultFg uint32
	defaultBg uint32
	defaultSp uint32

	// External cmdline widget
	cmdline *Cmdline

	// External popupmenu widget
	popupmenu          *PopupMenu
	popupmenuOverlay   *rovel.Overlay
	popupmenuOverlayID rovel.ID // track current popupmenu overlay ID

	// View geometry
	rect geom.Rect

	// post schedules a callback on the app's event loop (goroutine-safe).
	// Set via SetPost before the app runs.
	post func(fn func(*rovel.UpdateCtx)) error

	// postInvalidateAll schedules a full repaint on the app's event loop.
	// Set via SetPostInvalidateAll before the app runs.
	postInvalidateAll func() error

	// Overlay functions for cmdline display
	showOverlay      func(opts rovel.OverlayOpts) *rovel.Overlay
	dismissOverlay   func() *rovel.Overlay
	dismissByID      func(id rovel.ID) *rovel.Overlay
	cmdlineOverlayID rovel.ID // track current cmdline overlay ID

	// Quit callback
	onQuit func()

	// exited is closed when the nvim Serve() goroutine returns
	exited chan struct{}

	// Lifecycle
	mu        sync.Mutex
	closed    bool
	attachErr error // error from AttachUI if any
}

// Cell represents a single terminal cell on the Neovim grid.
type Cell struct {
	Char     rune
	HlID     int // highlight id from hl_attr_define
	WideCont bool
}

// HlAttr stores parsed highlight attributes from hl_attr_define.
// Missing colors use 0xffffffff as sentinel (maps to ColorDefault).
type HlAttr struct {
	Foreground    uint32
	Background    uint32
	Special       uint32
	Reverse       bool
	Italic        bool
	Bold          bool
	Underline     bool
	Undercurl     bool
	Strikethrough bool
	Dim           bool
}

// New creates a new NeoVim instance attached via --embed.
// files is an optional list of file paths to open on startup.
func New(files ...string) (*NeoVim, error) {
	args := append([]string{"--embed"}, files...)

	v, err := nvim.NewChildProcess(
		nvim.ChildProcessArgs(args...),
		nvim.ChildProcessServe(false), // we manage Serve() ourselves
	)
	if err != nil {
		return nil, fmt.Errorf("failed to spawn nvim: %w", err)
	}

	nv := &NeoVim{
		id:      rovel.NewID(),
		nv:      v,
		width:   80,
		height:  24,
		hlTable: make(map[int]HlAttr),
		exited:  make(chan struct{}),
		// Sentinel defaults; will be overridden by default_colors_set
		defaultFg: 0xffffffff,
		defaultBg: 0xffffffff,
		defaultSp: 0xffffffff,
		cmdline:   NewCmdline(),
		popupmenu: NewPopupMenu(),
	}
	nv.allocGrid(nv.height, nv.width)

	// Register redraw handler
	v.RegisterHandler("redraw", nv.handleRedraw)

	// Start Serve in a goroutine; close exited when nvim exits.
	go func() {
		err := v.Serve()
		if err != nil {
			debug.Printf("nvim Serve() exited with error: %v", err)
		}

		close(nv.exited)
		// Notify quit callback
		nv.mu.Lock()
		fn := nv.onQuit
		nv.closed = true
		nv.mu.Unlock()

		if fn != nil {
			fn()
		}
	}()

	// Run AttachUI in a goroutine to avoid potential deadlock.
	// AttachUI blocks waiting for neovim's acknowledgment, but during file loading
	// neovim may be busy processing file events. If the main thread blocks on
	// AttachUI while neovim needs to send events to unblock it, we get a deadlock.
	// By running AttachUI asynchronously, neovim can process events while we wait.
	go nv.attachUI()

	return nv, nil
}

// allocGrid allocates a fresh grid of the given dimensions, all spaces with hl 0.
func (n *NeoVim) allocGrid(h, w int) {
	n.grid = make([][]Cell, h)
	for y := range n.grid {
		n.grid[y] = make([]Cell, w)
		for x := range n.grid[y] {
			n.grid[y][x] = Cell{Char: ' ', HlID: 0}
		}
	}
}

// ─── Redraw dispatch ──────────────────────────────────────────────────────────

// handleRedraw is called by the go-client for each "redraw" notification.
// The go-client passes each event-group as a separate variadic argument.
// Each argument is []any of the form [event_name, args1, args2, ...].
func (n *NeoVim) handleRedraw(updates ...[]any) {
	for _, update := range updates {
		if len(update) == 0 {
			continue
		}

		name, ok := update[0].(string)
		if !ok {
			continue
		}
		// Each remaining element in update is one invocation's argument tuple.
		for _, rawArgs := range update[1:] {
			args, ok := rawArgs.([]any)
			if !ok {
				continue
			}

			n.dispatchEvent(name, args)
		}
	}

	// Trigger repaint via PostInvalidateAll — goroutine-safe
	if n.postInvalidateAll != nil {
		_ = n.postInvalidateAll()
	}
}

func (n *NeoVim) dispatchEvent(name string, args []any) {
	// Debug: log all events received (but only first 50 chars of name)
	eventName := name
	if len(eventName) > 50 {
		eventName = eventName[:50]
	}

	switch name {
	case "grid_resize":
		n.onGridResize(args)
	case "grid_clear":
		n.onGridClear(args)
	case "grid_line":
		n.onGridLine(args)
	case "grid_cursor_goto":
		n.onGridCursorGoto(args)
	case "grid_scroll":
		n.onGridScroll(args)
	case "hl_attr_define":
		n.onHlAttrDefine(args)
	case "default_colors_set":
		n.onDefaultColorsSet(args)
	// Cmdline events
	case "cmdline_show":
		n.onCmdlineShow(args)
	case "cmdline_pos":
		n.onCmdlinePos(args)
	case "cmdline_special_char":
		n.onCmdlineSpecialChar(args)
	case "cmdline_hide":
		n.onCmdlineHide(args)
	case "cmdline_block_show":
		n.onCmdlineBlockShow(args)
	case "cmdline_block_append":
		n.onCmdlineBlockAppend(args)
	case "cmdline_block_hide":
		n.onCmdlineBlockHide(args)
	// Popupmenu events
	case "popupmenu_show":
		n.onPopupmenuShow(args)
	case "popupmenu_select":
		n.onPopupmenuSelect(args)
	case "popupmenu_hide":
		n.onPopupmenuHide(args)
	case "option_set":
		// Already handled above for debugging
	// Events we acknowledge but don't need to handle for basic rendering:
	case "flush", "mode_change", "mode_info_set", "mouse_on", "mouse_off",
		"busy_start", "busy_stop",
		"set_title", "set_icon",
		"hl_group_set", "chdir", "win_pos", "win_float_pos", "win_external_pos",
		"win_hide", "win_close", "win_viewport", "win_viewport_margins",
		"win_extmark", "msg_set_pos", "grid_destroy", "update_menu",
		"bell", "visual_bell", "suspend", "screenshot",
		"tabline_update",
		"msg_show", "msg_clear", "msg_showmode", "msg_showcmd", "msg_ruler",
		"msg_history_show", "msg_history_clear":
		// These events are acknowledged but not handled
	default:
		// Log unknown events for debugging
		debug.Printf("unknown event: %s", name)
	}
}

// ─── Grid protocol handlers ───────────────────────────────────────────────────

// onGridResize: ["grid_resize", grid, width, height]
func (n *NeoVim) onGridResize(args []any) {
	if len(args) < 3 {
		return
	}

	grid := toInt(args[0])
	if grid != 1 {
		return // only handle the global grid for now
	}

	w := toInt(args[1])

	h := toInt(args[2])
	if w <= 0 || h <= 0 {
		return
	}

	n.mu.Lock()
	defer n.mu.Unlock()

	n.width = w
	n.height = h
	n.allocGrid(h, w)
}

// onGridClear: ["grid_clear", grid]
func (n *NeoVim) onGridClear(args []any) {
	if len(args) < 1 {
		return
	}

	if toInt(args[0]) != 1 {
		return
	}

	n.mu.Lock()
	defer n.mu.Unlock()

	for y := range n.grid {
		for x := range n.grid[y] {
			n.grid[y][x] = Cell{Char: ' ', HlID: 0}
		}
	}
}

// onGridCursorGoto: ["grid_cursor_goto", grid, row, col]
func (n *NeoVim) onGridCursorGoto(args []any) {
	if len(args) < 3 {
		return
	}

	if toInt(args[0]) != 1 {
		return
	}

	n.mu.Lock()
	n.cursorRow = toInt(args[1])
	n.cursorCol = toInt(args[2])
	n.mu.Unlock()
}

// onGridLine: ["grid_line", grid, row, col_start, cells, wrap]
// cells = [[text, hl_id?, repeat?], ...]
func (n *NeoVim) onGridLine(args []any) {
	if len(args) < 4 {
		return
	}

	if toInt(args[0]) != 1 {
		return
	}

	row := toInt(args[1])
	colStart := toInt(args[2])

	cellsRaw, ok := args[3].([]any)
	if !ok {
		return
	}

	n.mu.Lock()
	defer n.mu.Unlock()

	if row < 0 || row >= len(n.grid) {
		return
	}

	col := colStart
	lastHlID := 0

	for _, cellRaw := range cellsRaw {
		cell, ok := cellRaw.([]any)
		if !ok {
			continue
		}

		if len(cell) == 0 {
			continue
		}

		// text is always the first element
		text, ok := cell[0].(string)
		if !ok {
			continue
		}

		// hl_id is the second element if present
		if len(cell) >= 2 {
			lastHlID = toInt(cell[1])
		}

		// repeat is the third element if present
		repeat := 1
		if len(cell) >= 3 {
			repeat = toInt(cell[2])
		}

		// Decode text as rune. Empty text is the continuation cell for a
		// double-width character in Nvim's grid protocol; keep it distinct
		// from a normal space so painting does not overwrite the wide lead.
		ch := rune(0)
		wideCont := text == ""
		if !wideCont {
			for _, r := range text {
				ch = r

				break
			}
		}

		// Write cell(s) to grid
		for range repeat {
			if col >= 0 && col < len(n.grid[row]) {
				n.grid[row][col] = Cell{Char: ch, HlID: lastHlID, WideCont: wideCont}
			}

			col++
		}
	}
}

// onGridScroll: ["grid_scroll", grid, top, bot, left, right, rows, cols]
func (n *NeoVim) onGridScroll(args []any) {
	if len(args) < 7 {
		return
	}

	if toInt(args[0]) != 1 {
		return
	}

	top := toInt(args[1])
	bot := toInt(args[2])
	left := toInt(args[3])
	right := toInt(args[4])
	rows := toInt(args[5])
	// cols is always 0 in current nvim

	n.mu.Lock()
	defer n.mu.Unlock()

	if rows > 0 {
		// Scroll up: move rows upward
		for y := top; y < bot-rows; y++ {
			src := y + rows
			if src < len(n.grid) && y < len(n.grid) {
				copy(n.grid[y][left:right], n.grid[src][left:right])
			}
		}
		// Clear the revealed lines at the bottom
		for y := bot - rows; y < bot; y++ {
			if y >= 0 && y < len(n.grid) {
				for x := left; x < right && x < len(n.grid[y]); x++ {
					n.grid[y][x] = Cell{Char: ' ', HlID: 0}
				}
			}
		}
	} else if rows < 0 {
		// Scroll down: move rows downward
		for y := bot - 1; y >= top-rows; y-- {
			src := y + rows
			if src >= 0 && src < len(n.grid) && y < len(n.grid) {
				copy(n.grid[y][left:right], n.grid[src][left:right])
			}
		}
		// Clear the revealed lines at the top
		for y := top; y < top-rows; y++ {
			if y >= 0 && y < len(n.grid) {
				for x := left; x < right && x < len(n.grid[y]); x++ {
					n.grid[y][x] = Cell{Char: ' ', HlID: 0}
				}
			}
		}
	}
}

// onHlAttrDefine: ["hl_attr_define", id, rgb_attr, cterm_attr, info]
func (n *NeoVim) onHlAttrDefine(args []any) {
	if len(args) < 2 {
		return
	}

	id := toInt(args[0])

	rgbAttr, ok := args[1].(map[string]any)
	if !ok {
		return
	}

	hl := HlAttr{
		Foreground: 0xffffffff,
		Background: 0xffffffff,
		Special:    0xffffffff,
	}
	if v, ok := rgbAttr["foreground"]; ok {
		hl.Foreground = toUint32(v)
	}

	if v, ok := rgbAttr["background"]; ok {
		hl.Background = toUint32(v)
	}

	if v, ok := rgbAttr["special"]; ok {
		hl.Special = toUint32(v)
	}

	if v, ok := rgbAttr["reverse"].(bool); ok {
		hl.Reverse = v
	}

	if v, ok := rgbAttr["italic"].(bool); ok {
		hl.Italic = v
	}

	if v, ok := rgbAttr["bold"].(bool); ok {
		hl.Bold = v
	}

	if v, ok := rgbAttr["underline"].(bool); ok {
		hl.Underline = v
	}

	if v, ok := rgbAttr["undercurl"].(bool); ok {
		hl.Undercurl = v
	}

	if v, ok := rgbAttr["strikethrough"].(bool); ok {
		hl.Strikethrough = v
	}

	if v, ok := rgbAttr["dim"].(bool); ok {
		hl.Dim = v
	}

	n.mu.Lock()
	n.hlTable[id] = hl
	n.mu.Unlock()
}

// onDefaultColorsSet: ["default_colors_set", rgb_fg, rgb_bg, rgb_sp, cterm_fg, cterm_bg]
func (n *NeoVim) onDefaultColorsSet(args []any) {
	if len(args) < 3 {
		return
	}

	n.mu.Lock()
	defer n.mu.Unlock()

	n.defaultFg = toUint32(args[0])
	n.defaultBg = toUint32(args[1])
	n.defaultSp = toUint32(args[2])
}

// ─── Cmdline protocol handlers ─────────────────────────────────────────────────

// onCmdlineShow: ["cmdline_show", content, pos, firstc, prompt, indent, level, hl_id]
// content: [[attrs, string, hl_id], ...]
func (n *NeoVim) onCmdlineShow(args []any) {
	if len(args) < 7 {
		return
	}

	// Parse content: [[attrs, string, hl_id], ...]
	contentRaw, ok := args[0].([]any)
	if !ok {
		return
	}

	content := make([]CmdlineChunk, 0, len(contentRaw))
	for _, chunkRaw := range contentRaw {
		chunk, ok := chunkRaw.([]any)
		if !ok || len(chunk) < 2 {
			continue
		}

		// chunk: [attrs, string, hl_id]
		text, ok := chunk[1].(string)
		if !ok {
			continue
		}

		hlID := 0
		if len(chunk) >= 3 {
			hlID = toInt(chunk[2])
		}

		content = append(content, CmdlineChunk{
			Text: text,
			HlID: hlID,
		})
	}

	pos := toInt(args[1])
	firstc, _ := args[2].(string)
	prompt, _ := args[3].(string)
	indent := toInt(args[4])
	level := toInt(args[5])

	n.mu.Lock()
	n.cmdline.Show(content, pos, level, firstc, prompt, indent)
	show := n.showOverlay
	dismissByID := n.dismissByID
	existingID := n.cmdlineOverlayID
	n.mu.Unlock()

	// Combine dismiss and show in the same Post to avoid race conditions
	if show != nil && n.post != nil {
		n.post(func(ctx *rovel.UpdateCtx) {
			// Dismiss existing overlay first
			if dismissByID != nil && existingID != 0 {
				dismissByID(existingID)
			}
			// Show new overlay and track its ID
			o := show(rovel.OverlayOpts{
				Root:  n.cmdline,
				Place: TopCentered{},
			})
			if o != nil {
				n.mu.Lock()
				n.cmdlineOverlayID = o.ID()
				n.mu.Unlock()
			}
		})
	}
}

// onCmdlinePos: ["cmdline_pos", pos, level]
func (n *NeoVim) onCmdlinePos(args []any) {
	if len(args) < 2 {
		return
	}

	pos := toInt(args[0])
	level := toInt(args[1])

	n.mu.Lock()
	defer n.mu.Unlock()

	n.cmdline.SetCursorPos(pos, level)
}

// onCmdlineSpecialChar: ["cmdline_special_char", c, shift, level]
func (n *NeoVim) onCmdlineSpecialChar(args []any) {
	if len(args) < 3 {
		return
	}

	c, _ := args[0].(string)
	shift := toBool(args[1])
	level := toInt(args[2])

	n.mu.Lock()
	defer n.mu.Unlock()

	n.cmdline.ShowSpecialChar(c, shift, 0, level)
}

// onCmdlineHide: ["cmdline_hide", level, abort]
func (n *NeoVim) onCmdlineHide(args []any) {
	if len(args) < 2 {
		return
	}

	level := toInt(args[0])
	abort := toBool(args[1])

	n.mu.Lock()
	dismissByID := n.dismissByID
	overlayID := n.cmdlineOverlayID
	n.cmdline.Hide(level, abort)
	n.mu.Unlock()

	if dismissByID != nil && overlayID != 0 {
		n.post(func(ctx *rovel.UpdateCtx) {
			dismissByID(overlayID)
			n.mu.Lock()
			n.cmdlineOverlayID = 0
			n.mu.Unlock()
			debug.Printf("cmdline_hide: dismissed overlay ID=%d", overlayID)
		})
	}
}

// onCmdlineBlockShow: ["cmdline_block_show", lines]
// lines: [[attrs, string, hl_id], ...]
func (n *NeoVim) onCmdlineBlockShow(args []any) {
	if len(args) < 1 {
		return
	}

	linesRaw, ok := args[0].([]any)
	if !ok {
		return
	}

	lines := make([][]CmdlineChunk, 0, len(linesRaw))
	for _, lineRaw := range linesRaw {
		line, ok := lineRaw.([]any)
		if !ok {
			continue
		}

		chunks := make([]CmdlineChunk, 0, len(line))
		for _, chunkRaw := range line {
			chunk, ok := chunkRaw.([]any)
			if !ok || len(chunk) < 2 {
				continue
			}

			text, ok := chunk[1].(string)
			if !ok {
				continue
			}

			hlID := 0
			if len(chunk) >= 3 {
				hlID = toInt(chunk[2])
			}

			chunks = append(chunks, CmdlineChunk{
				Text: text,
				HlID: hlID,
			})
		}

		lines = append(lines, chunks)
	}

	n.mu.Lock()
	defer n.mu.Unlock()

	n.cmdline.BlockShow(lines)
}

// onCmdlineBlockAppend: ["cmdline_block_append", line]
func (n *NeoVim) onCmdlineBlockAppend(args []any) {
	if len(args) < 1 {
		return
	}

	lineRaw, ok := args[0].([]any)
	if !ok {
		return
	}

	chunks := make([]CmdlineChunk, 0, len(lineRaw))
	for _, chunkRaw := range lineRaw {
		chunk, ok := chunkRaw.([]any)
		if !ok || len(chunk) < 2 {
			continue
		}

		text, ok := chunk[1].(string)
		if !ok {
			continue
		}

		hlID := 0
		if len(chunk) >= 3 {
			hlID = toInt(chunk[2])
		}

		chunks = append(chunks, CmdlineChunk{
			Text: text,
			HlID: hlID,
		})
	}

	n.mu.Lock()
	defer n.mu.Unlock()

	n.cmdline.BlockAppend(chunks)
}

// onCmdlineBlockHide: ["cmdline_block_hide"]
func (n *NeoVim) onCmdlineBlockHide(_ []any) {
	n.mu.Lock()
	defer n.mu.Unlock()

	n.cmdline.BlockHide()
}

// ─── Popupmenu protocol handlers ─────────────────────────────────────────────

// onPopupmenuShow: ["popupmenu_show", items, selected, row, col, grid]
// items: [[word, kind, menu, info], ...]
// selected: zero-based index of initially selected item
// row, col: anchor position
// grid: grid number (-1 means cmdline grid)
func (n *NeoVim) onPopupmenuShow(args []any) {
	if len(args) < 5 {
		return
	}

	// Parse items: [[word, kind, menu, info], ...]
	itemsRaw, ok := args[0].([]any)
	if !ok {
		return
	}

	items := make([]PopupMenuItem, 0, len(itemsRaw))
	for _, itemRaw := range itemsRaw {
		item, ok := itemRaw.([]any)
		if !ok || len(item) < 1 {
			continue
		}

		pmi := PopupMenuItem{}

		// item[0]: word (or abbr if present)
		if word, ok := item[0].(string); ok {
			pmi.Word = word
		}

		// item[1]: kind (optional)
		if len(item) > 1 && item[1] != nil {
			if kind, ok := item[1].(string); ok {
				pmi.Kind = kind
			}
		}

		// item[2]: menu (optional)
		if len(item) > 2 && item[2] != nil {
			if menu, ok := item[2].(string); ok {
				pmi.Menu = menu
			}
		}

		// item[3]: info (optional)
		if len(item) > 3 && item[3] != nil {
			if info, ok := item[3].(string); ok {
				pmi.Info = info
			}
		}

		items = append(items, pmi)
	}

	selected := toInt(args[1])
	row := toInt(args[2])
	col := toInt(args[3])
	grid := toInt(args[4])

	n.mu.Lock()
	n.popupmenu.Show(items, selected, grid, col, row)
	show := n.showOverlay
	n.mu.Unlock()

	if show != nil {
		n.post(func(ctx *rovel.UpdateCtx) {
			// Read current overlay ID at execution time (not post time)
			// This is critical to avoid race conditions where multiple show
			// events post callbacks that all try to dismiss the same overlay
			n.mu.Lock()
			currentID := n.popupmenuOverlayID
			dismissByID := n.dismissByID
			n.mu.Unlock()

			// Dismiss the current overlay by ID if we have one
			if dismissByID != nil && currentID != 0 {
				dismissByID(currentID)
			}

			// Dismiss any additional orphaned overlays
			// (race condition can leave extra overlays that need cleaning)
			n.mu.Lock()
			dismiss := n.dismissOverlay
			n.mu.Unlock()
			if dismiss != nil {
				// Try dismissing a few more times to clean up orphaned overlays
				for i := 0; i < 3; i++ {
					dismiss()
				}
			}

			// Determine placement based on grid
			var placement rovel.Placement

			n.mu.Lock()
			cmdlineVisible := n.cmdline.Visible()
			n.mu.Unlock()

			if grid == -1 || cmdlineVisible {
				// Cmdline popup: position below the cmdline (top-center)
				placement = AnchoredBelow{
					Grid: grid,
					Col:  0, // center horizontally
					Row:  0, // cmdline is at top, so below it
				}
			} else {
				// Editor popup: position below cursor (1 row down from text)
				placement = Anchored{
					Grid:    grid,
					Col:     col,
					Row:     row,
					OffsetY: 1,
				}
			}

			// Show new overlay and track its ID
			o := show(rovel.OverlayOpts{
				Root:  n.popupmenu,
				Place: placement,
			})
			n.mu.Lock()
			n.popupmenuOverlayID = o.ID()
			n.mu.Unlock()
		})
	}
}

// onPopupmenuSelect: ["popupmenu_select", selected]
// selected: zero-based index, -1 if no item selected
func (n *NeoVim) onPopupmenuSelect(args []any) {
	if len(args) < 1 {
		return
	}

	selected := toInt(args[0])

	n.mu.Lock()
	n.popupmenu.Select(selected)
	n.mu.Unlock()
}

// onPopupmenuHide: ["popupmenu_hide"]
func (n *NeoVim) onPopupmenuHide(_ []any) {
	n.mu.Lock()
	dismissByID := n.dismissByID
	overlayID := n.popupmenuOverlayID
	dismiss := n.dismissOverlay
	n.popupmenu.Hide()
	n.mu.Unlock()

	if dismissByID != nil && overlayID != 0 {
		n.post(func(ctx *rovel.UpdateCtx) {
			// Dismiss by ID first
			dismissByID(overlayID)

			// Clean up any orphaned overlays
			if dismiss != nil {
				for i := 0; i < 3; i++ {
					dismiss()
				}
			}

			n.mu.Lock()
			n.popupmenuOverlayID = 0
			n.mu.Unlock()
		})
	} else if dismiss != nil {
		// Even if we didn't have an ID, clean up orphaned overlays
		n.post(func(ctx *rovel.UpdateCtx) {
			for i := 0; i < 3; i++ {
				dismiss()
			}
			n.mu.Lock()
			n.popupmenuOverlayID = 0
			n.mu.Unlock()
		})
	}
}

// ─── Conversion helpers ───────────────────────────────────────────────────────

func toInt(v any) int {
	switch x := v.(type) {
	case int64:
		return int(x)
	case uint64:
		return int(x)
	case int:
		return x
	case float64:
		return int(x)
	}

	return 0
}

func toUint32(v any) uint32 {
	switch x := v.(type) {
	case int64:
		if x < 0 {
			return 0xffffffff
		}

		return uint32(x)
	case uint64:
		return uint32(x)
	case int:
		if x < 0 {
			return 0xffffffff
		}

		return uint32(x)
	case float64:
		if x < 0 {
			return 0xffffffff
		}

		return uint32(x)
	}

	return 0xffffffff
}

func toBool(v any) bool {
	switch x := v.(type) {
	case bool:
		return x
	case int64:
		return x != 0
	case int:
		return x != 0
	case float64:
		return x != 0
	}

	return false
}

// ─── Color / style conversion ─────────────────────────────────────────────────

// hlAttrToStyle converts a resolved HlAttr to a tui Style.
func (n *NeoVim) hlAttrToStyle(hl HlAttr) style.Style {
	st := style.Style{}

	fg := hl.Foreground
	bg := hl.Background

	// If hl.Background is unset (0xffffffff), use Neovim's default background
	// instead of ColorDefault. Using ColorDefault would cause the ANSI flusher
	// to emit SGR 49 (terminal default background), which overrides any
	// previously set background and results in black instead of the expected gray.
	if bg == 0xffffffff {
		bg = n.defaultBg
		// If defaultBg is also unset, keep 0xffffffff so it becomes ColorDefault
	}

	if hl.Reverse {
		fg, bg = bg, fg
		// If one was default, swap to the other default
		if fg == 0xffffffff {
			fg = n.defaultBg
		}

		if bg == 0xffffffff {
			bg = n.defaultFg
		}
	}

	st.FG = nvimColorToTui(fg)
	st.BG = nvimColorToTui(bg)

	if hl.Bold {
		st.Attr |= style.AttrBold
	}

	if hl.Italic {
		st.Attr |= style.AttrItalic
	}

	if hl.Underline || hl.Undercurl {
		st.Attr |= style.AttrUnderline
	}

	if hl.Dim {
		st.Attr |= style.AttrDim
	}

	return st
}

// nvimColorToTui converts a packed 24-bit Neovim RGB color to a tui Color.
// 0xffffffff means "unset" → ColorDefault.
func nvimColorToTui(color uint32) style.Color {
	if color == 0xffffffff {
		return style.ColorDefault
	}

	r := uint8((color >> 16) & 0xFF)
	g := uint8((color >> 8) & 0xFF)
	b := uint8(color & 0xFF)

	return style.ColorRGB(r, g, b)
}

// ─── rovel.View interface ───────────────────────────────────────────────────────

func (n *NeoVim) ID() rovel.ID       { return n.id }
func (n *NeoVim) MinSize() geom.Size { return geom.Size{W: 40, H: 10} }
func (n *NeoVim) Focusable() bool    { return true }
func (n *NeoVim) Layout(r geom.Rect) {
	if n.rect != r {
		n.rect = r
		n.tryResize(r)
	}
}

func (n *NeoVim) Rect() geom.Rect { return n.rect }

// Size returns the current grid dimensions.
func (n *NeoVim) Size() (int, int) {
	n.mu.Lock()
	defer n.mu.Unlock()

	return n.width, n.height
}

// tryResize notifies neovim of a size change if the new dimensions differ from the last resize.
// It also ensures the grid buffer is large enough to hold the new dimensions.
func (n *NeoVim) tryResize(r geom.Rect) {
	n.mu.Lock()
	defer n.mu.Unlock()

	w, h := int(r.W), int(r.H)
	if w == n.width && h == n.height {
		return
	}

	// Ensure grid is large enough for new dimensions
	// The grid might already be larger (e.g., was previously larger), so only resize if needed
	if h > len(n.grid) || (h > 0 && w > len(n.grid[0])) {
		n.allocGrid(h, w)
	}

	n.width, n.height = w, h
	n.nv.TryResizeUI(w, h)
}

func (n *NeoVim) Paint(d rovel.Drawer, ctx *rovel.Ctx) {
	n.mu.Lock()
	defer n.mu.Unlock()

	// Guard against uninitialized grid
	if n.grid == nil || len(n.grid) == 0 {
		return
	}

	cd, ok := rovel.CellDrawerOf(d)
	if !ok {
		// Fallback: basic text rendering without colors
		for y := 0; y < n.height && y < len(n.grid); y++ {
			row := make([]byte, 0, n.width)
			for x := 0; x < n.width && x < len(n.grid[y]); x++ {
				ch := n.grid[y][x].Char
				if ch == 0 || n.grid[y][x].WideCont {
					ch = ' '
				}

				row = append(row, byte(ch))
			}

			d.DrawText(geom.Point{X: n.rect.X, Y: n.rect.Y + y}, string(row), style.Style{})
		}

		return
	}

	for y := 0; y < n.height && y < len(n.grid); y++ {
		for x := 0; x < n.width && x < len(n.grid[y]); x++ {
			cell := n.grid[y][x]
			if cell.WideCont {
				continue
			}

			ch := cell.Char
			if ch == 0 {
				ch = ' '
			}

			// Resolve highlight
			hl, ok := n.hlTable[cell.HlID]
			if !ok {
				hl = HlAttr{Foreground: 0xffffffff, Background: 0xffffffff}
			}
			// hl_id 0 always uses default colors
			if cell.HlID == 0 {
				hl = HlAttr{Foreground: 0xffffffff, Background: 0xffffffff}
			}

			st := n.hlAttrToStyle(hl)
			cd.SetCell(n.rect.X+x, n.rect.Y+y, ch, st)
		}
	}

	// Draw cursor with reversed highlighting
	if n.cursorRow >= 0 && n.cursorRow < n.height && n.cursorCol >= 0 && n.cursorCol < n.width {
		cell := n.grid[n.cursorRow][n.cursorCol]

		ch := cell.Char
		if ch == 0 {
			ch = ' '
		}

		hl, ok := n.hlTable[cell.HlID]
		if !ok {
			hl = HlAttr{Foreground: 0xffffffff, Background: 0xffffffff}
		}

		cst := n.hlAttrToStyle(hl)
		cst.Attr ^= style.AttrReverse // toggle reverse for cursor
		cd.SetCell(n.rect.X+n.cursorCol, n.rect.Y+n.cursorRow, ch, cst)
	}
}

// Handle processes TUI events and forwards them to Neovim.
func (n *NeoVim) Handle(e rovel.Event, ctx *rovel.Ctx) bool {
	switch evt := e.(type) {
	case rovel.KeyEvent:
		return n.handleKeyEvent(evt)
	case rovel.MouseEvent:
		return n.handleMouseEvent(evt)
	case rovel.ResizeEvent:
		return n.handleResizeEvent(evt)
	case rovel.PasteEvent:
		return n.handlePasteEvent(evt)
	}

	return false
}

func (n *NeoVim) handleKeyEvent(e rovel.KeyEvent) bool {
	input := keyEventToNvim(e)
	if input == "" {
		return false
	}

	_, err := n.nv.Input(input)

	return err == nil
}

func keyEventToNvim(e rovel.KeyEvent) string {
	// Use Neovim key notation for special keys.
	// nvim_input understands <CR>, <Esc>, <BS>, <Tab>, <Up>, etc.
	switch e.Key {
	case rovel.KeyNone:
		return ""
	case rovel.KeyEnter:
		return "<CR>"
	case rovel.KeyEsc:
		return "<Esc>"
	case rovel.KeyBackspace:
		return "<BS>"
	case rovel.KeyTab:
		return "<Tab>"
	case rovel.KeyUp:
		return "<Up>"
	case rovel.KeyDown:
		return "<Down>"
	case rovel.KeyRight:
		return "<Right>"
	case rovel.KeyLeft:
		return "<Left>"
	case rovel.KeyHome:
		return "<Home>"
	case rovel.KeyEnd:
		return "<End>"
	case rovel.KeyInsert:
		return "<Insert>"
	case rovel.KeyDelete:
		return "<Del>"
	case rovel.KeyPageUp:
		return "<PageUp>"
	case rovel.KeyPageDown:
		return "<PageDown>"
	case rovel.KeyF1:
		return "<F1>"
	case rovel.KeyF2:
		return "<F2>"
	case rovel.KeyF3:
		return "<F3>"
	case rovel.KeyF4:
		return "<F4>"
	case rovel.KeyF5:
		return "<F5>"
	case rovel.KeyF6:
		return "<F6>"
	case rovel.KeyF7:
		return "<F7>"
	case rovel.KeyF8:
		return "<F8>"
	case rovel.KeyF9:
		return "<F9>"
	case rovel.KeyF10:
		return "<F10>"
	case rovel.KeyF11:
		return "<F11>"
	case rovel.KeyF12:
		return "<F12>"
	case rovel.KeyShiftTab:
		return "<S-Tab>"
	case rovel.KeyCtrlC:
		return "<C-c>"
	}

	if e.Key == rovel.KeyRune {
		r := e.Rune
		// Handle Ctrl+key combinations
		if e.Mod&rovel.ModCtrl != 0 {
			if r >= 'a' && r <= 'z' {
				return fmt.Sprintf("<C-%c>", r)
			}

			if r >= 'A' && r <= 'Z' {
				return fmt.Sprintf("<C-%c>", r+'a'-'A')
			}
		}
		// Handle Alt+key combinations
		if e.Mod&rovel.ModAlt != 0 {
			return fmt.Sprintf("<M-%c>", r)
		}
		// Literal '<' must be encoded as <LT>
		if r == '<' {
			return "<LT>"
		}
		// Backslash must be encoded as <Bslash>
		if r == '\\' {
			return "<Bslash>"
		}

		return string(r)
	}

	return ""
}

func (n *NeoVim) handleMouseEvent(e rovel.MouseEvent) bool {
	gridX := e.X - n.rect.X
	gridY := e.Y - n.rect.Y

	// Check if mouse is outside our grid
	if gridX < 0 || gridX >= n.width || gridY < 0 || gridY >= n.height {
		return false
	}

	// Map button to nvim format
	var button string

	switch e.Button {
	case rovel.MouseButtonLeft:
		button = "left"
	case rovel.MouseButtonMiddle:
		button = "middle"
	case rovel.MouseButtonRight:
		button = "right"
	case rovel.MouseButtonWheelUp, rovel.MouseButtonWheelDown:
		button = "wheel"
	default:
		return false
	}

	// Map action to nvim format
	var action string

	switch {
	case e.Button == rovel.MouseButtonWheelUp:
		action = "up"
	case e.Button == rovel.MouseButtonWheelDown:
		action = "down"
	case e.Action == rovel.MousePress:
		action = "press"
	case e.Action == rovel.MouseRelease:
		action = "release"
	case e.Action == rovel.MouseMove:
		action = "move"
	case e.Action == rovel.MouseDrag:
		action = "drag"
	default:
		return false
	}

	// Use InputMouse API - coordinates are 0-based for neovim input_mouse
	// For non-multigrid, grid should be 0
	err := n.nv.InputMouse(button, action, "", 0, gridY, gridX)

	return err == nil
}

func (n *NeoVim) handleResizeEvent(e rovel.ResizeEvent) bool {
	// Resize is handled by RootView.Handle which uses the view's rect.
	// This is a no-op to satisfy the Handle interface.
	return false
}

func (n *NeoVim) handlePasteEvent(e rovel.PasteEvent) bool {
	return true
}

// ─── Public API ───────────────────────────────────────────────────────────────

// SetPost wires up the app's Post function so that redraw events from Neovim
// can schedule repaints on the app's event loop in a goroutine-safe way.
func (n *NeoVim) SetPost(post func(fn func(*rovel.UpdateCtx)) error) {
	n.mu.Lock()
	n.post = post
	n.mu.Unlock()
}

// SetPostInvalidateAll wires up the app's PostInvalidateAll function so that
// redraw events from Neovim can request full repaints on the app's event loop
// in a goroutine-safe way without needing to write callback boilerplate.
func (n *NeoVim) SetPostInvalidateAll(postInvalidateAll func() error) {
	n.mu.Lock()
	n.postInvalidateAll = postInvalidateAll
	n.mu.Unlock()
}

// SetOverlayFuncs wires up overlay creation/dismissal functions.
// These are used to display external widgets like the cmdline as overlays with proper z-ordering.
func (n *NeoVim) SetOverlayFuncs(show func(opts rovel.OverlayOpts) *rovel.Overlay, dismiss func() *rovel.Overlay, dismissByID func(id rovel.ID) *rovel.Overlay) {
	n.showOverlay = show
	n.dismissOverlay = dismiss
	n.dismissByID = dismissByID
}

// Cmdline returns the externalized cmdline widget.
func (n *NeoVim) Cmdline() *Cmdline {
	return n.cmdline
}

// PopupMenu returns the externalized popup menu widget.
func (n *NeoVim) PopupMenu() *PopupMenu {
	return n.popupmenu
}

// attachUI runs AttachUI asynchronously in a goroutine.
// This prevents deadlock when neovim is busy during file loading.
func (n *NeoVim) attachUI() {
	options := map[string]any{
		"rgb":           true,
		"ext_linegrid":  true,
		"ext_cmdline":   true,
		"ext_popupmenu": true,
		"ext_wildmenu":  true,
	}

	n.mu.Lock()
	nv := n.nv
	n.mu.Unlock()

	if err := nv.AttachUI(n.width, n.height, options); err != nil {
		n.mu.Lock()
		n.attachErr = fmt.Errorf("failed to attach UI: %w", err)
		n.mu.Unlock()
		nv.Close()
		return
	}

	// Enable mouse support - required for scroll wheel and mouse events to work
	if err := nv.SetOption("mouse", "a"); err != nil {
		debug.Printf("failed to enable mouse: %v", err)
	}
}

func (n *NeoVim) Resize(width, height int) error {
	// Run resize in a goroutine to avoid blocking.
	// TryResizeUI is a blocking RPC call that waits for neovim's response.
	// During initialization, neovim may be processing notifications but not
	// responding to blocking requests, causing a deadlock.
	go func() {
		if err := n.nv.TryResizeUI(width, height); err != nil {
			fmt.Fprintf(os.Stderr, "nvim TryResizeUI error: %v\n", err)
		}
	}()
	return nil
}

func (n *NeoVim) SetOnQuit(fn func()) {
	n.onQuit = fn
}

func (n *NeoVim) Quit() {
	if n.onQuit != nil {
		n.onQuit()
	}
}

func (n *NeoVim) Close() error {
	n.mu.Lock()

	if n.closed {
		n.mu.Unlock()

		return nil
	}

	n.closed = true
	n.mu.Unlock()

	if n.nv != nil {
		// Try to ask nvim to quit gracefully first
		_ = n.nv.Command("quit!")
		// Close the RPC connection (stops Serve())
		n.nv.Close()
	}
	// Wait for Serve() to exit (with a timeout)
	select {
	case <-n.exited:
	case <-time.After(3 * time.Second):
	}

	return nil
}

func (n *NeoVim) IsRunning() bool {
	n.mu.Lock()
	defer n.mu.Unlock()

	return !n.closed
}

func (n *NeoVim) Invalidate(rect geom.Rect) {}

func (n *NeoVim) StderrLines() []string { return nil }
func (n *NeoVim) ExitStatus() *int      { return nil }

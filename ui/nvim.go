// Package ui provides a TUI view for embedded Neovim using the v0.2 framework.
package ui

import (
	"fmt"
	"sync"
	"time"

	"github.com/losinggeneration/tui"
	"github.com/losinggeneration/tui/geom"
	"github.com/losinggeneration/tui/style"
	"github.com/losinggeneration/vim.rovel/debug"
	"github.com/neovim/go-client/nvim"
)

// NeoVim represents the embedded Neovim instance and its state.
type NeoVim struct {
	id tui.ID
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

	// View geometry
	rect geom.Rect

	// post schedules a callback on the app's event loop (goroutine-safe).
	// Set via SetPost before the app runs.
	post func(fn func(*tui.UpdateCtx)) error

	// Quit callback
	onQuit func()

	// exited is closed when the nvim Serve() goroutine returns
	exited chan struct{}

	// Lifecycle
	mu     sync.Mutex
	closed bool
}

// Cell represents a single terminal cell on the Neovim grid.
type Cell struct {
	Char rune
	HlID int // highlight id from hl_attr_define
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
		id:      tui.NewID(),
		nv:      v,
		width:   80,
		height:  24,
		hlTable: make(map[int]HlAttr),
		exited:  make(chan struct{}),
		// Sentinel defaults; will be overridden by default_colors_set
		defaultFg: 0xffffffff,
		defaultBg: 0xffffffff,
		defaultSp: 0xffffffff,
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

	// Attach UI with ext_linegrid enabled
	options := map[string]interface{}{
		"rgb":          true,
		"ext_linegrid": true,
	}
	if err := v.AttachUI(nv.width, nv.height, options); err != nil {
		v.Close()

		return nil, fmt.Errorf("failed to attach UI: %w", err)
	}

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
// Each argument is []interface{} of the form [event_name, args1, args2, ...].
func (n *NeoVim) handleRedraw(updates ...[]interface{}) {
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
			args, ok := rawArgs.([]interface{})
			if !ok {
				continue
			}

			n.dispatchEvent(name, args)
		}
	}

	// Trigger repaint via app.Post — goroutine-safe
	if n.post != nil {
		_ = n.post(func(ctx *tui.UpdateCtx) {
			ctx.InvalidateAll()
		})
	}
}

func (n *NeoVim) dispatchEvent(name string, args []interface{}) {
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
	// Events we acknowledge but don't need to handle for basic rendering:
	case "flush", "mode_change", "mode_info_set", "mouse_on", "mouse_off",
		"busy_start", "busy_stop", "set_title", "set_icon", "option_set",
		"hl_group_set", "chdir", "win_pos", "win_float_pos", "win_external_pos",
		"win_hide", "win_close", "win_viewport", "win_viewport_margins",
		"win_extmark", "msg_set_pos", "grid_destroy", "update_menu",
		"bell", "visual_bell", "suspend", "screenshot",
		"popupmenu_show", "popupmenu_hide", "popupmenu_select",
		"tabline_update",
		"cmdline_show", "cmdline_hide", "cmdline_pos", "cmdline_special_char",
		"cmdline_block_show", "cmdline_block_append", "cmdline_block_hide",
		"msg_show", "msg_clear", "msg_showmode", "msg_showcmd", "msg_ruler",
		"msg_history_show", "msg_history_clear",
		"wildmenu_show", "wildmenu_hide", "wildmenu_select":
		// no-op
	default:
		// Silently ignore unknown events
	}
}

// ─── Grid protocol handlers ───────────────────────────────────────────────────

// onGridResize: ["grid_resize", grid, width, height]
func (n *NeoVim) onGridResize(args []interface{}) {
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
func (n *NeoVim) onGridClear(args []interface{}) {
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
func (n *NeoVim) onGridCursorGoto(args []interface{}) {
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
func (n *NeoVim) onGridLine(args []interface{}) {
	if len(args) < 4 {
		return
	}

	if toInt(args[0]) != 1 {
		return
	}

	row := toInt(args[1])
	colStart := toInt(args[2])

	cellsRaw, ok := args[3].([]interface{})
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
		cell, ok := cellRaw.([]interface{})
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

		// Decode text as rune (may be empty string for wide-char continuation)
		ch := ' '

		if len(text) > 0 {
			for _, r := range text {
				ch = r

				break
			}
		}

		// Write cell(s) to grid
		for range repeat {
			if col >= 0 && col < len(n.grid[row]) {
				n.grid[row][col] = Cell{Char: ch, HlID: lastHlID}
			}

			col++
		}
	}
}

// onGridScroll: ["grid_scroll", grid, top, bot, left, right, rows, cols]
func (n *NeoVim) onGridScroll(args []interface{}) {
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
func (n *NeoVim) onHlAttrDefine(args []interface{}) {
	if len(args) < 2 {
		return
	}

	id := toInt(args[0])

	rgbAttr, ok := args[1].(map[string]interface{})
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
func (n *NeoVim) onDefaultColorsSet(args []interface{}) {
	if len(args) < 3 {
		return
	}

	n.mu.Lock()
	defer n.mu.Unlock()

	n.defaultFg = toUint32(args[0])
	n.defaultBg = toUint32(args[1])
	n.defaultSp = toUint32(args[2])
}

// ─── Conversion helpers ───────────────────────────────────────────────────────

func toInt(v interface{}) int {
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

func toUint32(v interface{}) uint32 {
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

// ─── tui.View interface ───────────────────────────────────────────────────────

func (n *NeoVim) ID() tui.ID         { return n.id }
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

func (n *NeoVim) Paint(d tui.Drawer, ctx *tui.Ctx) {
	n.mu.Lock()
	defer n.mu.Unlock()

	// Guard against uninitialized grid
	if n.grid == nil || len(n.grid) == 0 {
		return
	}

	p := tui.PainterFromDrawer(d)
	if p == nil {
		// Fallback: basic text rendering without colors
		for y := 0; y < n.height && y < len(n.grid); y++ {
			row := make([]byte, 0, n.width)
			for x := 0; x < n.width && x < len(n.grid[y]); x++ {
				ch := n.grid[y][x].Char
				if ch == 0 {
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
			p.SetCell(n.rect.X+x, n.rect.Y+y, ch, st)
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
		p.SetCell(n.rect.X+n.cursorCol, n.rect.Y+n.cursorRow, ch, cst)
	}
}

// Handle processes TUI events and forwards them to Neovim.
func (n *NeoVim) Handle(e tui.Event, ctx *tui.Ctx) bool {
	switch evt := e.(type) {
	case tui.KeyEvent:
		return n.handleKeyEvent(evt)
	case tui.MouseEvent:
		return n.handleMouseEvent(evt)
	case tui.ResizeEvent:
		return n.handleResizeEvent(evt)
	case tui.PasteEvent:
		return n.handlePasteEvent(evt)
	}

	return false
}

func (n *NeoVim) handleKeyEvent(e tui.KeyEvent) bool {
	input := keyEventToNvim(e)
	if input == "" {
		return false
	}

	_, err := n.nv.Input(input)

	return err == nil
}

func keyEventToNvim(e tui.KeyEvent) string {
	// Use Neovim key notation for special keys.
	// nvim_input understands <CR>, <Esc>, <BS>, <Tab>, <Up>, etc.
	switch e.Key {
	case tui.KeyNone:
		return ""
	case tui.KeyEnter:
		return "<CR>"
	case tui.KeyEsc:
		return "<Esc>"
	case tui.KeyBackspace:
		return "<BS>"
	case tui.KeyTab:
		return "<Tab>"
	case tui.KeyUp:
		return "<Up>"
	case tui.KeyDown:
		return "<Down>"
	case tui.KeyRight:
		return "<Right>"
	case tui.KeyLeft:
		return "<Left>"
	case tui.KeyHome:
		return "<Home>"
	case tui.KeyEnd:
		return "<End>"
	case tui.KeyInsert:
		return "<Insert>"
	case tui.KeyDelete:
		return "<Del>"
	case tui.KeyPageUp:
		return "<PageUp>"
	case tui.KeyPageDown:
		return "<PageDown>"
	case tui.KeyF1:
		return "<F1>"
	case tui.KeyF2:
		return "<F2>"
	case tui.KeyF3:
		return "<F3>"
	case tui.KeyF4:
		return "<F4>"
	case tui.KeyF5:
		return "<F5>"
	case tui.KeyF6:
		return "<F6>"
	case tui.KeyF7:
		return "<F7>"
	case tui.KeyF8:
		return "<F8>"
	case tui.KeyF9:
		return "<F9>"
	case tui.KeyF10:
		return "<F10>"
	case tui.KeyF11:
		return "<F11>"
	case tui.KeyF12:
		return "<F12>"
	case tui.KeyShiftTab:
		return "<S-Tab>"
	case tui.KeyCtrlC:
		return "<C-c>"
	}

	if e.Key == tui.KeyRune {
		r := e.Rune
		// Handle Ctrl+key combinations
		if e.Mod&tui.ModCtrl != 0 {
			if r >= 'a' && r <= 'z' {
				return fmt.Sprintf("<C-%c>", r)
			}

			if r >= 'A' && r <= 'Z' {
				return fmt.Sprintf("<C-%c>", r+'a'-'A')
			}
		}
		// Handle Alt+key combinations
		if e.Mod&tui.ModAlt != 0 {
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

func (n *NeoVim) handleMouseEvent(e tui.MouseEvent) bool {
	gridX := e.X - n.rect.X

	gridY := e.Y - n.rect.Y
	if gridX < 0 || gridX >= n.width || gridY < 0 || gridY >= n.height {
		return false
	}

	button := ""

	switch e.Button {
	case tui.MouseButtonLeft:
		button = "left"
	case tui.MouseButtonMiddle:
		button = "middle"
	case tui.MouseButtonRight:
		button = "right"
	case tui.MouseButtonWheelUp:
		button = "wheelup"
	case tui.MouseButtonWheelDown:
		button = "wheeldown"
	default:
		return false
	}

	action := ""

	switch e.Action {
	case tui.MousePress:
		action = "press"
	case tui.MouseRelease:
		action = "release"
	case tui.MouseMove:
		action = "move"
	case tui.MouseDrag:
		action = "drag"
	default:
		return false
	}

	mouseEvent := fmt.Sprintf("\x1b[<%s.%s;%d;%dM", button, action, gridX+1, gridY+1)
	_, _ = n.nv.Input(mouseEvent)

	return true
}

func (n *NeoVim) handleResizeEvent(e tui.ResizeEvent) bool {
	// Resize is handled by RootView.Handle which uses the view's rect.
	// This is a no-op to satisfy the Handle interface.
	return false
}

func (n *NeoVim) handlePasteEvent(e tui.PasteEvent) bool {
	return true
}

// ─── Public API ───────────────────────────────────────────────────────────────

// SetPost wires up the app's Post function so that redraw events from Neovim
// can schedule repaints on the app's event loop in a goroutine-safe way.
// Call this before app.Run().
func (n *NeoVim) SetPost(post func(fn func(*tui.UpdateCtx)) error) {
	n.post = post
}

func (n *NeoVim) Resize(width, height int) error {
	return n.nv.TryResizeUI(width, height)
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

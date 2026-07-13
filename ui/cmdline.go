// Package ui provides a TUI view for embedded Neovim using the v0.2 framework.
package ui

import (
	"github.com/losinggeneration/rovel"
	"github.com/losinggeneration/rovel/geom"
	"github.com/losinggeneration/rovel/style"
	"github.com/losinggeneration/rovel/text"
)

// Cmdline represents the externalized command line widget.
// It displays a modal overlay at the top-center of the screen (VSCode-style).
type Cmdline struct {
	id rovel.ID

	// Cmdline state
	visible     bool
	level       int
	content     []CmdlineChunk // full content with highlights
	cursorPos   int            // cursor position in the content
	firstc      string         // command prefix (:, /, ?, etc.)
	prompt      string         // input() prompt
	indent      int            // indentation spaces
	specialChar *SpecialChar   // pending special char display

	// Block context (for function definitions, etc.)
	blockLines   [][]CmdlineChunk
	blockVisible bool

	// Layout
	rect geom.Rect

	// Styling
	surfaceStyle style.Style
	borderStyle  style.Style
}

// CmdlineChunk represents a single chunk of cmdline content with highlight.
type CmdlineChunk struct {
	Text string
	HlID int
}

// SpecialChar represents a pending special character to display.
type SpecialChar struct {
	Char   string
	Shift  bool
	Cursor int // position after inserting special char
}

// NewCmdline creates a new Cmdline widget.
func NewCmdline() *Cmdline {
	return &Cmdline{
		id:      rovel.NewID(),
		visible: false,
		level:   0,
	}
}

func (c *Cmdline) ID() rovel.ID            { return c.id }
func (c *Cmdline) Rect() geom.Rect       { return c.rect }
func (c *Cmdline) Layout(r geom.Rect)    { c.rect = r }
func (c *Cmdline) Focusable() bool       { return c.visible }
func (c *Cmdline) IsTextInputMode() bool { return c.visible }

// Children returns nil as Cmdline is a leaf widget.
func (c *Cmdline) Children() []rovel.View { return nil }

// MinSize returns the minimum size for the cmdline.
func (c *Cmdline) MinSize() geom.Size {
	width := 40 // minimum width
	contentWidth := c.measureContentWidth()
	if contentWidth+4 > width {
		width = contentWidth + 4
	}

	height := 3 // minimum: top border + content line + bottom border
	if c.blockVisible {
		height += len(c.blockLines) + 1 // +1 for separator
	}

	return geom.Size{W: width, H: height}
}

// PreferredSize returns the preferred size for the cmdline.
func (c *Cmdline) PreferredSize() geom.Size {
	return c.MinSize()
}

// measureContentWidth calculates the total width of the cmdline content.
func (c *Cmdline) measureContentWidth() int {
	width := 0

	// Add firstc/prompt width
	width += len(c.firstc) + len(c.prompt) + c.indent

	// Add content width
	for _, chunk := range c.content {
		width += text.Width(chunk.Text)
	}

	// Add special char if pending
	if c.specialChar != nil {
		width += len(c.specialChar.Char)
	}

	return width
}

// Paint renders the cmdline widget.
func (c *Cmdline) Paint(d rovel.Drawer, ctx *rovel.Ctx) {
	if !c.visible || c.rect.W <= 0 {
		return
	}

	// Get styles from theme with fallbacks
	surfSt := c.resolveSurfaceStyle(ctx)
	borderSt := c.resolveBorderStyle(ctx)

	// Draw background
	d.FillRect(c.rect, surfSt)

	// Draw border (single line for VSCode-style command palette)
	innerH := c.rect.H
	if c.blockVisible {
		innerH = c.rect.H - len(c.blockLines) - 1
	}
	if innerH < 1 {
		innerH = 1
	}

	borderRect := geom.Rect{
		X: c.rect.X,
		Y: c.rect.Y,
		W: c.rect.W,
		H: innerH,
	}
	d.DrawBorder(borderRect, rovel.BoxStyle{
		Glyphs: rovel.BoxGlyphsLight,
		Edges:  rovel.BoxEdgesAll,
		Style:  borderSt,
	})

	// Draw content
	c.drawContent(d, ctx, surfSt, innerH)

	// Draw block lines if visible
	if c.blockVisible {
		c.drawBlockLines(d, ctx, surfSt, borderSt)
	}
}

// drawContent draws the main cmdline content.
func (c *Cmdline) drawContent(d rovel.Drawer, ctx *rovel.Ctx, baseStyle style.Style, height int) {
	if height < 1 {
		return
	}

	inner := geom.Rect{
		X: c.rect.X + 1,
		Y: c.rect.Y + 1,
		W: c.rect.W - 2,
		H: height - 2,
	}
	if inner.W <= 0 || inner.H <= 0 {
		return
	}

	x := inner.X
	y := inner.Y

	// Draw indent
	for i := 0; i < c.indent && x < inner.X+inner.W; i++ {
		d.DrawText(geom.Point{X: x, Y: y}, " ", baseStyle)
		x++
	}

	// Draw firstc (command prefix like :, /, ?)
	if c.firstc != "" {
		d.DrawText(geom.Point{X: x, Y: y}, c.firstc, baseStyle.WithAttr(style.AttrBold))
		x += text.Width(c.firstc)
	}

	// Draw prompt
	if c.prompt != "" {
		d.DrawText(geom.Point{X: x, Y: y}, c.prompt, baseStyle)
		x += text.Width(c.prompt)
	}

	// Draw content chunks with highlights
	for _, chunk := range c.content {
		if x >= inner.X+inner.W {
			break
		}

		st := c.getChunkStyle(chunk.HlID, ctx)
		drawText := text.Truncate(chunk.Text, inner.X+inner.W-x, false)
		if drawText != "" {
			d.DrawText(geom.Point{X: x, Y: y}, drawText, st)
			x += text.Width(drawText)
		}
	}

	// Draw special char if pending
	if c.specialChar != nil && x < inner.X+inner.W {
		d.DrawText(geom.Point{X: x, Y: y}, c.specialChar.Char, baseStyle)
		x += text.Width(c.specialChar.Char)
	}

	// Draw cursor at the correct position
	cursorX := c.calculateCursorX(inner)
	if cursorX >= inner.X && cursorX < inner.X+inner.W {
		// Get the character at cursor (if any) for cursor style
		cursorStyle := baseStyle.WithAttr(style.AttrReverse)
		d.DrawText(geom.Point{X: cursorX, Y: y}, " ", cursorStyle)
	}
}

// calculateCursorX returns the X position of the cursor.
func (c *Cmdline) calculateCursorX(inner geom.Rect) int {
	x := inner.X + c.indent + len(c.firstc) + len(c.prompt)

	// Count through content to find cursor position
	for i, chunk := range c.content {
		chunkWidth := text.Width(chunk.Text)
		if x+chunkWidth > inner.X+inner.W {
			break
		}

		if i == c.cursorPos {
			return x
		}
		x += chunkWidth
	}

	// Cursor is at the end
	return x
}

// drawBlockLines draws the context block lines (for function definitions, etc.).
func (c *Cmdline) drawBlockLines(d rovel.Drawer, ctx *rovel.Ctx, surfSt, borderSt style.Style) {
	if !c.blockVisible || len(c.blockLines) == 0 {
		return
	}

	// Draw separator line
	sepY := c.rect.Y + 1
	if c.blockVisible {
		sepY = c.rect.Y + c.rect.H - len(c.blockLines) - 1
	}

	// Draw horizontal line as separator
	for x := c.rect.X; x < c.rect.X+c.rect.W; x++ {
		d.DrawText(geom.Point{X: x, Y: sepY}, "─", borderSt)
	}

	// Draw block lines
	for i, line := range c.blockLines {
		y := sepY + 1 + i
		if y >= c.rect.Y+c.rect.H {
			break
		}

		x := c.rect.X + 1
		for _, chunk := range line {
			if x >= c.rect.X+c.rect.W-1 {
				break
			}

			st := c.getChunkStyle(chunk.HlID, ctx)
			drawText := text.Truncate(chunk.Text, c.rect.W-2, false)
			if drawText != "" {
				d.DrawText(geom.Point{X: x, Y: y}, drawText, st)
				x += text.Width(drawText)
			}
		}
	}
}

// getChunkStyle returns the style for a chunk based on its highlight ID.
func (c *Cmdline) getChunkStyle(hlID int, ctx *rovel.Ctx) style.Style {
	// Default to base style
	st := ctx.Theme.Base

	// Try to get highlight from theme palette
	switch {
	case hlID == 0:
		// Normal text - use base
	case isSearchHlID(hlID):
		// Search highlight
		st = ctx.Theme.Palette.Accent
	case isErrorHlID(hlID):
		// Error highlight
		st = ctx.Theme.Palette.Danger
	case isWarningHlID(hlID):
		// Warning highlight
		st = ctx.Theme.Palette.Warning
	default:
		// Try to get from nvim's hlTable if we had access
		// For now, use accent for custom highlights
		st = ctx.Theme.Palette.Text
	}

	return st
}

// Handle processes events for the cmdline.
func (c *Cmdline) Handle(e rovel.Event, ctx *rovel.Ctx) bool {
	if !c.visible {
		return false
	}

	switch e := e.(type) {
	case rovel.MouseEvent:
		return c.handleMouse(e, ctx)
	}

	return false
}

// handleMouse handles mouse events on the cmdline.
func (c *Cmdline) handleMouse(e rovel.MouseEvent, ctx *rovel.Ctx) bool {
	// Click on cmdline focuses it
	if e.Button == rovel.MouseButtonLeft && e.Action == rovel.MousePress {
		if ctx != nil && ctx.RequestFocus != nil {
			ctx.RequestFocus(c.id)
		}
		return true
	}

	return true // consume all mouse events when visible
}

// Show displays the cmdline with the given content.
func (c *Cmdline) Show(content []CmdlineChunk, pos, level int, firstc, prompt string, indent int) {
	c.visible = true
	c.level = level
	c.content = content
	c.cursorPos = pos
	c.firstc = firstc
	c.prompt = prompt
	c.indent = indent
	c.specialChar = nil
}

// Hide hides the cmdline.
func (c *Cmdline) Hide(level int, _ bool) {
	// Only hide if this is the current level or higher
	if level >= c.level {
		c.visible = false
		c.level = 0
		c.content = nil
		c.cursorPos = 0
		c.firstc = ""
		c.prompt = ""
		c.indent = 0
		c.specialChar = nil
		c.blockLines = nil
		c.blockVisible = false
	}
}

// SetCursorPos updates the cursor position.
func (c *Cmdline) SetCursorPos(pos, level int) {
	if level == c.level {
		c.cursorPos = pos
	}
}

// ShowSpecialChar displays a special character at the cursor position.
func (c *Cmdline) ShowSpecialChar(char string, shift bool, cursor int, level int) {
	if level == c.level {
		c.specialChar = &SpecialChar{
			Char:   char,
			Shift:  shift,
			Cursor: cursor,
		}
	}
}

// HideSpecialChar hides the special character.
func (c *Cmdline) HideSpecialChar(level int) {
	if level == c.level {
		c.specialChar = nil
	}
}

// BlockShow shows the context block.
func (c *Cmdline) BlockShow(lines [][]CmdlineChunk) {
	c.blockLines = lines
	c.blockVisible = true
}

// BlockAppend appends a line to the context block.
func (c *Cmdline) BlockAppend(line []CmdlineChunk) {
	c.blockLines = append(c.blockLines, line)
}

// BlockHide hides the context block.
func (c *Cmdline) BlockHide() {
	c.blockLines = nil
	c.blockVisible = false
}

// Visible returns whether the cmdline is visible.
func (c *Cmdline) Visible() bool {
	return c.visible
}

// resolveSurfaceStyle returns the surface style for the cmdline.
func (c *Cmdline) resolveSurfaceStyle(ctx *rovel.Ctx) style.Style {
	if c.surfaceStyle.FG != 0 || c.surfaceStyle.BG != 0 {
		return c.surfaceStyle
	}

	surf := ctx.Theme.Palette.Surface
	if surf == (style.Style{}) {
		surf = ctx.Theme.Base
	}

	return surf
}

// resolveBorderStyle returns the border style for the cmdline.
func (c *Cmdline) resolveBorderStyle(ctx *rovel.Ctx) style.Style {
	if c.borderStyle.FG != 0 || c.borderStyle.BG != 0 {
		return c.borderStyle
	}

	border := ctx.Theme.Palette.Border
	if border == (style.Style{}) {
		border = ctx.Theme.Base
	}

	return border
}

// Helper functions to check highlight IDs
// These are placeholders - in a real implementation, you'd want to
// check against neovim's actual highlight groups
func isSearchHlID(hlID int) bool {
	// Common search highlight IDs (would be configured from neovim)
	return hlID > 0 && hlID < 100
}

func isErrorHlID(hlID int) bool {
	return hlID >= 100 && hlID < 200
}

func isWarningHlID(hlID int) bool {
	return hlID >= 200 && hlID < 300
}

// TopCentered places a view at the top-center of the screen.
type TopCentered struct{}

// Resolve returns a rect centered horizontally at the top of the screen.
func (TopCentered) Resolve(root rovel.View, screenSize geom.Size) geom.Rect {
	sz := root.MinSize()

	// Check if view has PreferredSize method
	if ps, ok := root.(interface{ PreferredSize() geom.Size }); ok {
		sz = ps.PreferredSize()
	}

	// Cap at screen size
	if sz.W > screenSize.W {
		sz.W = screenSize.W
	}
	if sz.H > screenSize.H {
		sz.H = screenSize.H
	}
	return geom.Rect{
		X: (screenSize.W - sz.W) / 2,
		Y: 0,
		W: sz.W,
		H: sz.H,
	}
}

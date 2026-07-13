// Package ui provides a TUI view for embedded Neovim using the v0.2 framework.
package ui

import (
	"github.com/losinggeneration/rovel"
	"github.com/losinggeneration/rovel/geom"
	"github.com/losinggeneration/rovel/style"
	"github.com/losinggeneration/rovel/text"
)

// PopupMenu represents the externalized popup menu widget.
// It displays completion suggestions either below cmdline or below editor text.
type PopupMenu struct {
	id rovel.ID

	// Menu state
	visible  bool
	items    []PopupMenuItem
	selected int // zero-based index, -1 if none selected

	// Scroll offset - index of first visible item
	scrollOffset int

	// Position anchor (in grid cells)
	grid    int
	anchorX int // column position (grid cells from left)
	anchorY int // row position (grid cells from top)

	// Layout
	rect geom.Rect

	// Styling
	surfaceStyle   style.Style
	borderStyle    style.Style
	selectedStyle  style.Style
	scrollbarStyle style.Style
}

// PopupMenuItem represents a single completion item.
type PopupMenuItem struct {
	Word   string // the completion word (or abbr if present)
	Kind   string // kind text (e.g., "v", "f", "m")
	Menu   string // extra menu text
	Info   string // extra info text
	KindHL int    // highlight ID for kind
}

// NewPopupMenu creates a new PopupMenu widget.
func NewPopupMenu() *PopupMenu {
	return &PopupMenu{
		id:       rovel.NewID(),
		visible:  false,
		selected: -1,
	}
}

func (p *PopupMenu) ID() rovel.ID         { return p.id }
func (p *PopupMenu) Rect() geom.Rect    { return p.rect }
func (p *PopupMenu) Layout(r geom.Rect) { p.rect = r }
func (p *PopupMenu) Focusable() bool    { return p.visible }
func (p *PopupMenu) Visible() bool      { return p.visible }

// Children returns nil as PopupMenu is a leaf widget.
func (p *PopupMenu) Children() []rovel.View { return nil }

// MinSize returns the minimum size for the popup menu.
func (p *PopupMenu) MinSize() geom.Size {
	width := 40
	height := 1

	if len(p.items) > 0 {
		height = len(p.items)
		if height > 10 {
			height = 10 // cap at 10 visible items
		}
	}

	return geom.Size{W: width, H: height + 2} // +2 for borders
}

// PreferredSize returns the preferred size for the popup menu.
func (p *PopupMenu) PreferredSize() geom.Size {
	width := 0

	// Calculate width based on longest item
	for _, item := range p.items {
		itemWidth := text.Width(item.Word)
		if item.Kind != "" {
			itemWidth += text.Width(item.Kind) + 1
		}
		if item.Menu != "" {
			itemWidth += text.Width(item.Menu) + 1
		}
		if itemWidth > width {
			width = itemWidth
		}
	}

	if width < 40 {
		width = 40
	}

	height := len(p.items)
	if height > 10 {
		height = 10
	}

	return geom.Size{W: width + 4, H: height + 2} // +4 for padding, +2 for borders
}

// Paint renders the popup menu widget.
func (p *PopupMenu) Paint(d rovel.Drawer, ctx *rovel.Ctx) {
	if !p.visible || p.rect.W <= 0 || len(p.items) == 0 {
		return
	}

	// Get styles
	surfSt := p.resolveSurfaceStyle(ctx)
	borderSt := p.resolveBorderStyle(ctx)

	// Draw background
	d.FillRect(p.rect, surfSt)

	// Draw border
	d.DrawBorder(p.rect, rovel.BoxStyle{
		Glyphs: rovel.BoxGlyphsLight,
		Edges:  rovel.BoxEdgesAll,
		Style:  borderSt,
	})

	// Calculate inner area
	inner := geom.Rect{
		X: p.rect.X + 1,
		Y: p.rect.Y + 1,
		W: p.rect.W - 2,
		H: p.rect.H - 2,
	}
	if inner.W <= 0 || inner.H <= 0 {
		return
	}

	// Ensure scroll offset is valid
	maxVisible := inner.H
	if maxVisible > len(p.items) {
		maxVisible = len(p.items)
	}
	if p.scrollOffset < 0 {
		p.scrollOffset = 0
	}
	if p.scrollOffset > len(p.items)-maxVisible {
		p.scrollOffset = len(p.items) - maxVisible
		if p.scrollOffset < 0 {
			p.scrollOffset = 0
		}
	}

	// Draw items starting from scroll offset
	for i := 0; i < maxVisible; i++ {
		itemIdx := p.scrollOffset + i
		if itemIdx >= len(p.items) {
			break
		}
		item := p.items[itemIdx]
		y := inner.Y + i

		// Determine if this item is selected
		isSelected := itemIdx == p.selected

		// Resolve selected item colors from theme
		itemStyle := p.resolveSelectedColors(ctx, isSelected)

		// Draw selected background first (covers entire row)
		if isSelected {
			d.FillRect(geom.Rect{
				X: inner.X,
				Y: y,
				W: inner.W,
				H: 1,
			}, itemStyle)
		}

		// Draw item text with appropriate foreground color
		x := inner.X
		wordText := text.Truncate(item.Word, inner.W, false)
		d.DrawText(geom.Point{X: x, Y: y}, wordText, itemStyle)
		x += text.Width(wordText)

		// Draw kind (right-aligned if present) - also use selected style
		if item.Kind != "" && x < inner.X+inner.W {
			kindText := " " + item.Kind
			truncKind := text.Truncate(kindText, inner.X+inner.W-x, false)
			kindSt := p.getKindStyle(item.KindHL, itemStyle)
			d.DrawText(geom.Point{X: inner.X + inner.W - text.Width(truncKind), Y: y}, truncKind, kindSt)
		}
	}

	// Draw scrollbar if needed
	if len(p.items) > maxVisible {
		p.drawScrollbar(d, borderSt, inner)
	}
}

// drawScrollbar draws a scrollbar on the right side.
func (p *PopupMenu) drawScrollbar(d rovel.Drawer, scrollSt style.Style, inner geom.Rect) {
	// Only draw if there are more items than visible
	if len(p.items) <= inner.H {
		return
	}

	// Calculate scrollbar position based on scroll offset and selected item
	totalItems := len(p.items)
	visibleItems := inner.H
	scrollHeight := visibleItems - 2 // leave padding top/bottom

	if scrollHeight < 1 {
		return
	}

	// Calculate thumb position based on selected item
	thumbPos := 0
	if p.selected >= 0 {
		// Position the thumb based on selected item, accounting for scroll offset
		scrollableRange := totalItems - visibleItems
		if scrollableRange > 0 {
			thumbPos = (p.selected * scrollableRange) / (totalItems - 1)
		}
	}

	// Draw scrollbar track
	scrollX := inner.X + inner.W - 1
	for y := inner.Y + 1; y < inner.Y+inner.H-1; y++ {
		d.DrawText(geom.Point{X: scrollX, Y: y}, "│", scrollSt)
	}

	// Draw thumb (cursor position indicator)
	thumbY := inner.Y + 1 + thumbPos
	if thumbY < inner.Y+inner.H-1 {
		d.DrawText(geom.Point{X: scrollX, Y: thumbY}, "┃", scrollSt.WithAttr(style.AttrBold))
	}
}

// Handle processes events for the popup menu.
func (p *PopupMenu) Handle(e rovel.Event, ctx *rovel.Ctx) bool {
	if !p.visible {
		return false
	}

	switch e := e.(type) {
	case rovel.MouseEvent:
		return p.handleMouse(e, ctx)
	case rovel.KeyEvent:
		return p.handleKey(e, ctx)
	}

	return false
}

// handleMouse handles mouse events on the popup menu.
func (p *PopupMenu) handleMouse(e rovel.MouseEvent, ctx *rovel.Ctx) bool {
	// Click on an item to select it
	if e.Button == rovel.MouseButtonLeft && e.Action == rovel.MousePress {
		itemY := int(e.Y) - p.rect.Y - 1
		if itemY >= 0 && itemY < len(p.items) && itemY < int(p.rect.H-2) {
			p.selected = itemY
			if ctx != nil && ctx.RequestFocus != nil {
				ctx.RequestFocus(p.id)
			}
			return true
		}
	}
	return true
}

// handleKey handles key events.
func (p *PopupMenu) handleKey(e rovel.KeyEvent, ctx *rovel.Ctx) bool {
	// Navigation keys would be handled here
	// For now, events fall through to nvim for processing
	return false
}

// Show displays the popup menu with items at the given position.
func (p *PopupMenu) Show(items []PopupMenuItem, selected, grid, col int, row int) {
	p.visible = true
	p.items = items
	p.selected = selected
	p.scrollOffset = 0 // Reset scroll to top
	p.grid = grid
	p.anchorX = col
	p.anchorY = row
}

// Hide hides the popup menu.
func (p *PopupMenu) Hide() {
	p.visible = false
	p.items = nil
	p.selected = -1
	p.scrollOffset = 0
	p.grid = 0
	p.anchorX = 0
	p.anchorY = 0
}

// Select selects an item by index and adjusts scroll to keep it visible.
func (p *PopupMenu) Select(index int) {
	if index < -1 || index >= len(p.items) {
		return
	}

	p.selected = index

	// Adjust scroll offset to keep selected item visible
	maxVisible := p.rect.H - 2 // -2 for borders
	if maxVisible > len(p.items) {
		maxVisible = len(p.items)
	}

	// If selected is above visible area, scroll up
	if p.selected < p.scrollOffset {
		p.scrollOffset = p.selected
	}

	// If selected is below visible area, scroll down
	if p.selected >= p.scrollOffset+maxVisible {
		p.scrollOffset = p.selected - maxVisible + 1
	}

	// Clamp scroll offset to valid range
	if p.scrollOffset < 0 {
		p.scrollOffset = 0
	}
	if maxVisible < len(p.items) && p.scrollOffset > len(p.items)-maxVisible {
		p.scrollOffset = len(p.items) - maxVisible
	}
}

// Grid returns the grid number this popup is anchored to.
func (p *PopupMenu) Grid() int {
	return p.grid
}

// AnchorX returns the anchor column (grid cells).
func (p *PopupMenu) AnchorX() int {
	return p.anchorX
}

// AnchorY returns the anchor row (grid cells).
func (p *PopupMenu) AnchorY() int {
	return p.anchorY
}

// resolveSurfaceStyle returns the surface style for the popup menu.
func (p *PopupMenu) resolveSurfaceStyle(ctx *rovel.Ctx) style.Style {
	if p.surfaceStyle.FG != 0 || p.surfaceStyle.BG != 0 {
		return p.surfaceStyle
	}

	surf := ctx.Theme.Palette.Surface
	if surf == (style.Style{}) {
		surf = ctx.Theme.Base
	}

	return surf
}

// resolveBorderStyle returns the border style for the popup menu.
func (p *PopupMenu) resolveBorderStyle(ctx *rovel.Ctx) style.Style {
	if p.borderStyle.FG != 0 || p.borderStyle.BG != 0 {
		return p.borderStyle
	}

	border := ctx.Theme.Palette.Border
	if border == (style.Style{}) {
		border = ctx.Theme.Base
	}

	return border
}

// resolveSelectedStyle returns the selected item style.
func (p *PopupMenu) resolveSelectedStyle(ctx *rovel.Ctx) style.Style {
	if p.selectedStyle.FG != 0 || p.selectedStyle.BG != 0 {
		return p.selectedStyle
	}

	sel := ctx.Theme.Palette.Selection
	if sel == (style.Style{}) {
		sel = ctx.Theme.Palette.Accent
	}

	return sel
}

// resolveSelectedColors returns the foreground and background colors for
// selected items, respecting theme colors with sensible defaults.
func (p *PopupMenu) resolveSelectedColors(ctx *rovel.Ctx, isSelected bool) style.Style {
	if !isSelected {
		// Non-selected items use surface style
		return p.resolveSurfaceStyle(ctx)
	}

	// Selected item: use theme Selection colors if available
	selStyle := p.resolveSelectedStyle(ctx)

	// If theme has explicit colors, use them
	if selStyle.FG != 0 && selStyle.BG != 0 {
		return selStyle
	}

	// Fall back to high-contrast defaults: black on white
	return style.Style{FG: style.ColorDefault, BG: style.ColorWhite}
}

// getKindStyle returns the style for the kind text.
// It uses the foreground from the base style but clears background
// so kind text doesn't inherit selection highlighting.
func (p *PopupMenu) getKindStyle(kindHL int, base style.Style) style.Style {
	// Use foreground only, clear background, add italic
	return style.Style{
		FG:   base.FG,
		BG:   0, // clear background
		Attr: base.Attr | style.AttrItalic,
	}
}

// Anchored places a view anchored to a specific position with offset.
type Anchored struct {
	Grid    int // grid number (0 for default, -1 for cmdline)
	Col     int // anchor column (grid cells)
	Row     int // anchor row (grid cells)
	OffsetY int // vertical offset (positive = down)
}

// Resolve returns a rect positioned below the anchor point.
func (a Anchored) Resolve(root rovel.View, screenSize geom.Size) geom.Rect {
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

	// Calculate position - anchor at top-left, apply offset
	x := a.Col
	y := a.Row + a.OffsetY

	// Ensure within screen bounds
	if x < 0 {
		x = 0
	}
	if x+sz.W > screenSize.W {
		x = screenSize.W - sz.W
	}
	if y < 0 {
		y = 0
	}
	if y+sz.H > screenSize.H {
		y = screenSize.H - sz.H
	}

	return geom.Rect{
		X: x,
		Y: y,
		W: sz.W,
		H: sz.H,
	}
}

// AnchoredBelow places a view directly below a point (e.g., below cmdline).
type AnchoredBelow struct {
	Grid int
	Col  int // column for horizontal alignment
	Row  int // the row to position below
}

// Resolve returns a rect below the anchor point.
func (a AnchoredBelow) Resolve(root rovel.View, screenSize geom.Size) geom.Rect {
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

	// Position directly below the anchor row
	x := a.Col
	y := a.Row + 1 // +1 to be just below the anchor

	// Center horizontally if col is 0
	if x == 0 {
		x = (screenSize.W - sz.W) / 2
	}

	// Ensure within screen bounds
	if x < 0 {
		x = 0
	}
	if x+sz.W > screenSize.W {
		x = screenSize.W - sz.W
	}
	if y < 0 {
		y = 0
	}
	if y+sz.H > screenSize.H {
		y = screenSize.H - sz.H
	}

	return geom.Rect{
		X: x,
		Y: y,
		W: sz.W,
		H: sz.H,
	}
}

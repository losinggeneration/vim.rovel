package ui

import "testing"

func TestGridLinePreservesWideContinuationCells(t *testing.T) {
	n := &NeoVim{}
	n.allocGrid(1, 4)

	n.onGridLine([]any{
		int64(1),
		int64(0),
		int64(0),
		[]any{
			[]any{"⚡", int64(2)},
			[]any{"", int64(2)},
			[]any{" ", int64(2)},
			[]any{"N", int64(2)},
		},
		false,
	})

	if got := n.grid[0][0]; got.Char != '⚡' || got.WideCont {
		t.Fatalf("wide lead = %+v, want lightning lead", got)
	}

	if got := n.grid[0][1]; !got.WideCont {
		t.Fatalf("wide continuation = %+v, want WideCont", got)
	}

	if got := n.grid[0][2]; got.WideCont || got.Char != ' ' {
		t.Fatalf("space after wide glyph = %+v, want normal space", got)
	}
}

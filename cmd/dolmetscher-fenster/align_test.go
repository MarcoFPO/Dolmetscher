package main

import (
	"image"
	"testing"

	"dolmetscher/internal/clientcore"

	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"
)

// Kurze Sätze stehen links: Die Liste muss die volle Breite einnehmen, sonst rückt der Stack sie nach rechts.
func TestShortEntriesFillWidth(t *testing.T) {
	u := testUI(t)
	gtx := layout.Context{Ops: new(op.Ops), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
		Constraints: layout.Constraints{Max: image.Pt(700, 400)}}
	st := clientcore.State{Entries: []clientcore.Entry{{Seq: 1, Text: "Ja."}, {Seq: 2, Text: "Nein."}}}
	if got := u.layoutEntries(gtx, st).Size.X; got != 700 {
		t.Errorf("Breite der Satzliste = %d, erwartet 700", got)
	}
}

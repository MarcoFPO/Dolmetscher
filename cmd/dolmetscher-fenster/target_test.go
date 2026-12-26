package main

import (
	"image"
	"strings"
	"testing"

	"dolmetscher/internal/clientcore"
	"dolmetscher/proto"

	"gioui.org/io/input"
	"gioui.org/io/key"
)

func TestTargetReachableInSmallestWindow(t *testing.T) {
	const w, h = 220, 110
	u, r := testUI(t), new(input.Router)
	frame(u, r, w, h)
	tap(t, u, r, w, h, "DE")
	if !u.target {
		t.Fatal("Sprachknopf öffnet die Auswahl nicht")
	}
	for i := 0; i < 100; i++ { // blättern, bis Polnisch ganz zu sehen ist
		if b, ok := find(r, "Polnisch (nur Text)"); ok && b.In(image.Rect(0, 0, w, h)) {
			break
		}
		u.langList.Position.Offset += 10
		u.langList.Position.BeforeEnd = true
		frame(u, r, w, h)
	}
	tap(t, u, r, w, h, "Polnisch (nur Text)")
	waitSpeech(t, u, func(st clientcore.State) bool { return st.Config.TargetLang == "pl" })
	u.langList.Position.First, u.langList.Position.Offset = 0, 0
	frame(u, r, w, h)
	tap(t, u, r, w, h, "← Zurück")
	if u.target {
		t.Error("Zurück schließt die Auswahl nicht")
	}
	if b, ok := find(r, "PL"); !ok || !b.In(image.Rect(0, 0, w, h)) {
		t.Errorf("Kopfzeile zeigt die neue Sprache nicht: %v", b)
	}
}

func TestTargetKey(t *testing.T) {
	u, r := testUI(t), new(input.Router)
	u.showHeader.Value = false
	press := func(n key.Name) {
		r.Queue(key.Event{Name: n, State: key.Press})
		frame(u, r, 640, 400)
		frame(u, r, 640, 400)
	}
	frame(u, r, 640, 400)
	press(key.NameF4)
	if _, ok := find(r, "Englisch"); !ok || !u.target {
		t.Error("F4 öffnet die Auswahl nicht")
	}
	press(key.NameF3) // die Ansichten lösen sich ab
	if u.target || !u.output {
		t.Errorf("F3: Zielsprache %v, Ausgabe %v", u.target, u.output)
	}
	press(key.NameF4)
	press(key.NameF4)
	if u.target || u.output {
		t.Error("F4 schließt die Auswahl nicht")
	}
	// Übernehmen in den Einstellungen und Schließen lassen die Zielsprache stehen
	if err := u.e.SetTargetLang("en"); err != nil {
		t.Fatal(err)
	}
	if c := u.currentConfig(); c.TargetLang != "en" {
		t.Errorf("currentConfig: %q", c.TargetLang)
	}
}

func TestTargetTexts(t *testing.T) {
	st := clientcore.TargetState{Languages: proto.Languages[:1], Wanted: "en", WantedName: "Englisch", Active: "de"}
	if c := targetChoices(st); len(c) != 2 || c[1] != (choice{"en", "Englisch (kann der Server nicht)"}) {
		t.Errorf("Auswahl am alten Server: %+v", c)
	}
	if l, warn := targetLabel(st, false); l != "→ Englisch" || warn {
		t.Errorf("breit: %q %v", l, warn)
	}
	st.Hint = "nur Deutsch"
	if l, warn := targetLabel(st, true); l != "EN" || !warn || targetInfo(st) != "nur Deutsch" {
		t.Errorf("schmal: %q %v %q", l, warn, targetInfo(st))
	}
	if got := speechInfo(clientcore.State{Speech: clientcore.SpeechState{Active: true}, Target: st}); !strings.Contains(got, "nur Deutsch") {
		t.Errorf("speechInfo: %q", got)
	}
}

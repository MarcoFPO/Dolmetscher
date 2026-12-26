package main

import (
	"image"
	"strings"
	"testing"
	"time"

	"dolmetscher/internal/audio"
	"dolmetscher/internal/clientcore"

	"gioui.org/f32"
	"gioui.org/io/input"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
)

// find sucht ein Bedienelement über seine Beschriftung und liefert seine Lage im Fenster.
func find(r *input.Router, label string) (image.Rectangle, bool) {
	var walk func(input.SemanticNode, image.Rectangle) (image.Rectangle, bool)
	walk = func(n input.SemanticNode, click image.Rectangle) (image.Rectangle, bool) {
		if n.Desc.Gestures&input.ClickGesture != 0 {
			click = n.Desc.Bounds
		}
		if strings.HasPrefix(n.Desc.Label, label) {
			return click, true
		}
		for _, c := range n.Children {
			if b, ok := walk(c, click); ok {
				return b, true
			}
		}
		return image.Rectangle{}, false
	}
	return walk(r.AppendSemantics(nil)[0], image.Rectangle{})
}

// tap klickt mit der Maus auf ein Bedienelement, das vollständig im Fenster liegen muss.
func tap(t *testing.T, u *ui, r *input.Router, w, h int, label string) {
	t.Helper()
	b, ok := find(r, label)
	if !ok || b.Empty() || !b.In(image.Rect(0, 0, w, h)) {
		t.Fatalf("%q bei %d×%d nicht erreichbar: %v %v", label, w, h, b, ok)
	}
	pos := f32.Pt(float32(b.Min.X+b.Max.X)/2, float32(b.Min.Y+b.Max.Y)/2)
	r.Queue(pointer.Event{Kind: pointer.Press, Buttons: pointer.ButtonPrimary, Source: pointer.Mouse, Position: pos},
		pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Position: pos})
	frame(u, r, w, h)
	frame(u, r, w, h)
}

func waitSpeech(t *testing.T, u *ui, ok func(clientcore.State) bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for !ok(u.e.State()) {
		if time.Now().After(deadline) {
			t.Fatalf("Sprachausgabe: %+v %+v", u.e.State().Config.Speech, u.e.State().Speech)
		}
		time.Sleep(5 * time.Millisecond)
	}
	u.mu.Lock()
	u.st = u.e.State()
	u.mu.Unlock()
}

func TestOutputReachableInSmallestWindow(t *testing.T) {
	const w, h = 220, 110
	u, r := testUI(t), new(input.Router)
	u.st.Running, u.st.Notice = true, "Hinweis"
	for _, u.st.Status = range []string{"verbinde", "getrennt", "gestoppt", "fehler", "läuft"} {
		frame(u, r, w, h)
		for _, l := range []string{"DE", "♪", "⚙", "Stopp"} {
			if b, ok := find(r, l); !ok || b.Empty() || !b.In(image.Rect(0, 0, w, h)) || b.Dy() > 35 { // höher = umbrochen
				t.Errorf("%s: %q liegt nicht richtig im Fenster: %v", u.st.Status, l, b)
			}
		}
	}
	tap(t, u, r, w, h, "♪")
	if !u.output {
		t.Fatal("♪ öffnet die Auswahl nicht")
	}
	tap(t, u, r, w, h, "Übersetzung vorlesen")
	waitSpeech(t, u, func(st clientcore.State) bool { return st.Config.Speech.Enabled })
	tap(t, u, r, w, h, "← Zurück")
	if u.output {
		t.Error("Zurück schließt die Auswahl nicht")
	}
}

func TestOutputSwitch(t *testing.T) {
	u, r := testUI(t), new(input.Router)
	c := u.e.Config()
	c.Device = "mic"
	if err := u.e.SetConfig(c); err != nil {
		t.Fatal(err)
	}
	u.showHeader.Value = false // F3 geht auch ohne Kopfzeile
	frame(u, r, 640, 400)
	r.Queue(key.Event{Name: key.NameF3, State: key.Press})
	frame(u, r, 640, 400)
	frame(u, r, 640, 400)
	if _, ok := find(r, "Standardgerät: Lautsprecher"); !ok {
		t.Error("Standardgerät ist nicht erkennbar")
	}
	tap(t, u, r, 640, 400, "Kopfhörer")
	waitSpeech(t, u, func(st clientcore.State) bool { return st.Config.Speech.Device == "kh" })
	r.Queue(key.Event{Name: key.NameF3, State: key.Press})
	frame(u, r, 640, 400)
	if u.output {
		t.Error("F3 schließt die Auswahl nicht")
	}
}

func TestOutputMissingStaysVisible(t *testing.T) {
	u, r := testUI(t), new(input.Router)
	if err := u.e.SetSpeech(clientcore.SpeechConfig{Enabled: true, Device: "weg"}); err != nil {
		t.Fatal(err)
	}
	u.st = u.e.State()
	if !strings.Contains(u.st.Speech.Blocked, clientcore.OutputMissingNotice) {
		t.Errorf("Sperrgrund: %q", u.st.Speech.Blocked)
	}
	u.loadSpeech()
	u.output = true
	frame(u, r, 640, 400)
	if _, ok := find(r, "gespeichertes Gerät nicht vorhanden"); !ok {
		t.Error("fehlendes Gerät steht nicht in der Auswahl")
	}
	if u.spDevice.Value != "weg" {
		t.Errorf("Auswahl springt auf %q", u.spDevice.Value)
	}
}

func TestOutputLabel(t *testing.T) {
	devs := []audio.Device{{ID: "lsp", Name: "Lautsprecher", Default: true}, {ID: "kh", Name: "Kopfhörer"}}
	for _, c := range []struct {
		sp      clientcore.SpeechConfig
		blocked string
		narrow  bool
		want    string
		warn    bool
	}{
		{clientcore.SpeechConfig{}, "", false, "♪ aus", false},
		{clientcore.SpeechConfig{Enabled: true}, "", false, "♪ Standard", false},
		{clientcore.SpeechConfig{Enabled: true, Device: "kh"}, "", false, "♪ Kopfhörer", false},
		{clientcore.SpeechConfig{Enabled: true, Device: "kh"}, "gesperrt", false, "♪ Kopfhörer", true},
		{clientcore.SpeechConfig{Device: "weg"}, "", false, "♪ Gerät fehlt", true},
		{clientcore.SpeechConfig{Device: "weg"}, "", true, "♪", true},
	} {
		st := clientcore.State{Config: clientcore.Config{Speech: c.sp}, OutputDevices: devs, Speech: clientcore.SpeechState{Blocked: c.blocked}}
		if got, warn := outputLabel(st, c.narrow); got != c.want || warn != c.warn {
			t.Errorf("%+v: %q %v", c, got, warn)
		}
	}
}

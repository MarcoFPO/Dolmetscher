package main

import (
	"image"
	"strings"
	"testing"
	"time"

	"dolmetscher/internal/audio"
	"dolmetscher/internal/clientcore"

	"gioui.org/io/input"
	"gioui.org/io/key"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"
)

func testUI(t *testing.T) *ui {
	t.Helper()
	e := clientcore.New(clientcore.Options{Dir: t.TempDir(), Version: "test",
		NewSource: func(string) audio.Source { return stubSource{} }, // kein echtes Audiogerät (CI)
		NewOutput: func(string) audio.Output { return stubOutput{} },
		PlaybackDevices: func() ([]audio.Device, error) {
			return []audio.Device{{ID: "lsp", Name: "Lautsprecher", Default: true}, {ID: "kh", Name: "Kopfhörer"}}, nil
		},
		CaptureDevices: func() ([]audio.Device, error) {
			return []audio.Device{{ID: "mon", Name: "Monitor", Default: true}, {ID: "mic", Name: "Mikrofon"}}, nil
		}})
	c := e.Config()
	c.Server = "ws://test:8090/ws"
	if err := e.SetConfig(c); err != nil {
		t.Fatal(err)
	}
	return newUI(e, "")
}

func TestSettingsOpenWithoutServer(t *testing.T) {
	if u := testUI(t); u.settings {
		t.Error("mit Server-Adresse sollen die Einstellungen geschlossen starten")
	}
	e := clientcore.New(clientcore.Options{Dir: t.TempDir(), NewSource: func(string) audio.Source { return stubSource{} }})
	if u := newUI(e, ""); !u.settings {
		t.Error("ohne Server-Adresse sollen die Einstellungen offen starten")
	}
}

type stubOutput struct{}

func (stubOutput) Start(func([]byte)) error { return nil }
func (stubOutput) Stop()                    {}

type stubSource struct{}

func (stubSource) Start(chan<- []byte) error { return nil }
func (stubSource) Stop()                     {}

// frame zeichnet einen Frame ohne Fenster und GPU: Gio sammelt dabei nur Operationen.
func frame(u *ui, r *input.Router, w, h int) {
	u.sizeDp = [2]float32{float32(w), float32(h)}
	gtx := layout.Context{Ops: new(op.Ops), Now: time.Now(), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1},
		Constraints: layout.Exact(image.Pt(w, h)), Source: r.Source()}
	u.handleKeys(gtx)
	u.layout(gtx)
	r.Frame(gtx.Ops)
}

func TestNewUIUsesConfig(t *testing.T) {
	u := testUI(t)
	if u.font != defaultFont {
		t.Errorf("Schrift %v", u.font)
	}
	if u.device.Value != "mon" || !u.showHeader.Value {
		t.Errorf("Gerät %q, Kopfzeile %v", u.device.Value, u.showHeader.Value)
	}
	opts := u.windowOptions()
	if len(opts) < 3 {
		t.Errorf("zu wenige Fensteroptionen: %d", len(opts))
	}
}

func TestLayoutAllViews(t *testing.T) {
	u := testUI(t)
	r := new(input.Router)
	frame(u, r, 640, 300) // leer
	u.st.Entries = []clientcore.Entry{{Seq: 1, Text: "Guten Tag."}, {Seq: 2, Text: "Wie geht es?", Original: "¿Cómo estás?"}}
	u.st.Status, u.st.Running, u.st.Speaking, u.st.Level = "läuft", true, true, -20
	u.st.Notice = "Mitschrift: Schreibfehler"
	frame(u, r, 640, 300)
	u.showHeader.Value = false
	frame(u, r, 220, 110) // kleinstes Fenster, ohne Kopfzeile
	u.settings = true
	frame(u, r, 640, 300)
	u.st.ExcludeOwnAvailable = true // nur unter Windows angeboten
	frame(u, r, 640, 3000)
	u.block = "zweite Instanz"
	u.settings, u.showHeader.Value = false, true
	frame(u, r, 640, 300)
}

func TestFitWidthFollowsWindow(t *testing.T) {
	u := testUI(t)
	u.fitWidth.Value = true
	frame(u, new(input.Router), 800, 300)
	if u.font != 40 {
		t.Errorf("Schrift %v, erwartet 40", u.font)
	}
	u.setFont(20)
	if u.fitWidth.Value || u.font != 20 {
		t.Errorf("manuelle Größe soll die Anpassung abschalten: %v %v", u.fitWidth.Value, u.font)
	}
}

func TestShortcuts(t *testing.T) {
	u := testUI(t)
	r := new(input.Router)
	frame(u, r, 640, 300) // Filter anmelden
	press := func(n key.Name, m key.Modifiers) {
		r.Queue(key.Event{Name: n, Modifiers: m, State: key.Press})
		frame(u, r, 640, 300)
	}
	press("+", key.ModShortcut)
	press("+", key.ModShortcut)
	if u.font != defaultFont+4 {
		t.Errorf("nach 2× Strg + : %v", u.font)
	}
	press("-", key.ModShortcut)
	if u.font != defaultFont+2 {
		t.Errorf("nach Strg − : %v", u.font)
	}
	press("0", key.ModShortcut)
	if u.font != defaultFont {
		t.Errorf("nach Strg 0 : %v", u.font)
	}
	press(key.NameF2, 0)
	if u.showHeader.Value {
		t.Error("F2 soll die Kopfzeile ausblenden")
	}
}

func TestConfigRoundTrip(t *testing.T) {
	u := testUI(t)
	u.server.SetText("ws://beispiel:8090/ws")
	u.device.Value = "mic"
	u.excludeOwn.Value = true
	u.trOn.Value, u.trOrig.Value = true, true
	u.trDir.SetText("/tmp/x")
	u.topMost.Value, u.showHeader.Value = true, false
	u.font, u.sizeDp = 30, [2]float32{500, 250}
	c := u.currentConfig()
	if c.Server != "ws://beispiel:8090/ws" || c.Device != "mic" || !c.Transcript.Enabled || !c.Transcript.Original || c.Transcript.Dir != "/tmp/x" {
		t.Errorf("Konfiguration: %+v", c)
	}
	if !c.ExcludeOwn {
		t.Error("Aufnahme ohne eigene Sprachausgabe nicht übernommen")
	}
	if !c.Window.TopMost || !c.Window.HideHeader || c.Window.FontSize != 30 || c.Window.Width != 500 || c.Window.Height != 250 {
		t.Errorf("Fenster: %+v", c.Window)
	}
	u.saveWindow()
	got := clientcore.LoadConfig(u.e.Dir()).Window
	if got.FontSize != 30 || got.Width != 500 || got.Height != 250 {
		t.Errorf("gespeichert: %+v", got)
	}
	if err := u.e.SetConfig(c); err != nil {
		t.Fatal(err)
	}
	v := newUI(u.e, "")
	if v.server.Text() != "ws://beispiel:8090/ws" || v.device.Value != "mic" || v.showHeader.Value || v.font != 30 {
		t.Errorf("neu geladen: server %q gerät %q kopf %v schrift %v", v.server.Text(), v.device.Value, v.showHeader.Value, v.font)
	}
	if !v.excludeOwn.Value {
		t.Error("Aufnahme ohne eigene Sprachausgabe nicht geladen")
	}
	if opts := v.windowOptions(); len(opts) < 3 {
		t.Error("Fensteroptionen fehlen")
	}
}

func TestFollowUpdatesState(t *testing.T) {
	u := testUI(t)
	go u.follow()
	time.Sleep(50 * time.Millisecond) // Abo steht
	c := u.e.Config()
	c.Server = "ws://neu:1/ws"
	_ = u.e.SetConfig(c)
	u.e.Clear()
	deadline := time.Now().Add(2 * time.Second)
	for u.state().Config.Server != "ws://neu:1/ws" {
		if time.Now().After(deadline) {
			t.Fatal("Zustand wurde nicht übernommen")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestButtons(t *testing.T) {
	u := testUI(t)
	r := new(input.Router)
	click := func(c interface{ Click() }) { c.Click(); frame(u, r, 640, 300) }
	frame(u, r, 640, 300)

	click(&u.bigger)
	click(&u.bigger)
	click(&u.smaller)
	if u.font != defaultFont+2 {
		t.Errorf("A+/A−: %v", u.font)
	}

	// Einstellungen öffnen, ändern, übernehmen
	click(&u.gear)
	if !u.settings {
		t.Fatal("⚙ öffnet die Einstellungen nicht")
	}
	click(&u.refresh)
	u.server.SetText("ws://geaendert:8090/ws")
	click(&u.save)
	if u.settings || u.e.Config().Server != "ws://geaendert:8090/ws" {
		t.Errorf("Übernehmen: offen=%v server=%q", u.settings, u.e.Config().Server)
	}
	click(&u.gear)
	click(&u.back)
	if u.settings {
		t.Error("Zurück schließt die Einstellungen nicht")
	}

	// Start: verbindet (ohne Server) und wird über Stopp wieder beendet
	u.e.SetConfig(func() clientcore.Config { c := u.e.Config(); c.Server = "ws://127.0.0.1:1/ws"; return c }())
	u.server.SetText("ws://127.0.0.1:1/ws")
	click(&u.start)
	waitRunning(t, u, true)
	u.st = u.e.State()
	click(&u.start)
	waitRunning(t, u, false)

	// gesperrt (zweite Instanz): Start bewirkt nichts
	u.block = "zweite Instanz"
	u.st = u.e.State()
	click(&u.start)
	time.Sleep(100 * time.Millisecond)
	if u.e.Running() {
		t.Error("Start trotz Sperre")
	}
}

func waitRunning(t *testing.T, u *ui, want bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for u.e.Running() != want {
		if time.Now().After(deadline) {
			t.Fatalf("Running = %v erwartet", want)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestSpeechSettingsAndEntries(t *testing.T) {
	u := testUI(t)
	r := new(input.Router)
	u.st.Speech = clientcore.SpeechState{Available: true, Active: true, Voices: []string{"deutsch", "deutsch2"}, Playing: 2}
	u.st.Entries = []clientcore.Entry{{Seq: 1, Text: "Eins.", SpeechSkipped: true}, {Seq: 2, Text: "Zwei."}}
	frame(u, r, 640, 300)
	u.settings = true
	frame(u, r, 640, 300)

	u.spOn.Value, u.spDevice.Value, u.spVoice.Value, u.spVol.Value = true, "kh", "deutsch2", 0.5
	sc := u.speechConfig()
	if sc != (clientcore.SpeechConfig{Enabled: true, Device: "kh", Volume: 50, Voice: "deutsch2"}) {
		t.Errorf("speechConfig: %+v", sc)
	}
	u.spDevice.Value, u.spVoice.Value = "-", "-"
	if sc := u.speechConfig(); sc.Device != "" || sc.Voice != "" {
		t.Errorf("Standard: %+v", sc)
	}
	u.spDevice.Value = "kh"
	u.applySpeech()
	deadline := time.Now().Add(2 * time.Second)
	for u.e.Config().Speech.Device != "kh" {
		if time.Now().After(deadline) {
			t.Fatal("applySpeech speichert nicht")
		}
		time.Sleep(10 * time.Millisecond)
	}
	v := newUI(u.e, "")
	if !v.spOn.Value || v.spDevice.Value != "kh" || v.spVoice.Value != "-" || v.spVol.Value != 0.5 {
		t.Errorf("geladen: %v %q %q %v", v.spOn.Value, v.spDevice.Value, v.spVoice.Value, v.spVol.Value)
	}
	if c := u.currentConfig(); c.Speech.Device != "kh" {
		t.Errorf("currentConfig ohne Sprachausgabe: %+v", c.Speech)
	}
	click := func(c interface{ Click() }) { c.Click(); frame(u, r, 640, 300) }
	u.settings, u.output = false, true
	click(&u.spRefresh)
	if len(u.state().OutputDevices) != 2 {
		t.Error("Ausgabegeräte nicht eingelesen")
	}
}

func TestSpeechInfo(t *testing.T) {
	cases := []struct {
		st   clientcore.State
		want string
	}{
		{clientcore.State{Speech: clientcore.SpeechState{Blocked: "Rückkopplung"}}, "Rückkopplung"},
		{clientcore.State{Speech: clientcore.SpeechState{Active: true}}, "läuft"},
		{clientcore.State{Speech: clientcore.SpeechState{Active: true, OwnExcluded: true}}, "alle Ausgabegeräte"},
		{clientcore.State{Running: true, Config: clientcore.Config{Speech: clientcore.SpeechConfig{Enabled: true}}}, "keine Sprachausgabe"},
		{clientcore.State{Config: clientcore.Config{Speech: clientcore.SpeechConfig{Device: "weg"}}}, "nicht vorhanden"},
		{clientcore.State{}, "Kopfhörer"},
	}
	for _, c := range cases {
		if got := speechInfo(c.st); !strings.Contains(got, c.want) {
			t.Errorf("%+v: %q", c.st.Speech, got)
		}
	}
	if enumKey("") != "-" || enumValue("-") != "" || enumValue("x") != "x" {
		t.Error("enumKey/enumValue")
	}
}

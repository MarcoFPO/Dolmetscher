package clientcore

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"dolmetscher/internal/audio"
	"dolmetscher/proto"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

// exclEngine: Engine, deren Aufnahme ohne eigene Sprachausgabe mit exclErr startet bzw. scheitert (Fehler ≠ nil).
// Quellen: „a“ (Standard) und „b“. Ausgaben: „aout“ (Standard, = a), „bout“ (= b), „kh“.
type exclEngine struct {
	*Engine
	normal, excl atomic.Int32  // Starts je Aufnahmeart
	device       atomic.Value  // zuletzt normal aufgenommenes Gerät
	def          atomic.Value  // ID des Standardgeräts
	stopped      chan struct{} // Aufnahme ohne eigene Sprachausgabe beendet
	report       func(error)   // Meldeweg der Aufnahme an die Engine
}

type countingSource struct {
	fakeSource
	onStop func()
}

func (s *countingSource) Stop() { s.fakeSource.Stop(); s.onStop() }

func newExclEngine(t *testing.T, exclErr error) *exclEngine {
	t.Helper()
	outputs.reset()
	x := &exclEngine{stopped: make(chan struct{}, 10)}
	x.def.Store("a")
	x.Engine = New(Options{
		Dir: t.TempDir(), Name: "testclient", Version: "test", MaxBackoff: 50 * time.Millisecond,
		NewSource: func(id string) audio.Source {
			x.normal.Add(1)
			x.device.Store(id)
			return &fakeSource{}
		},
		NewOwnExcluded: func(report func(error)) audio.Source {
			x.report = report
			x.excl.Add(1)
			return &countingSource{fakeSource{err: exclErr}, func() { x.stopped <- struct{}{} }}
		},
		CaptureDevices: func() ([]audio.Device, error) {
			def := x.def.Load().(string)
			return []audio.Device{{ID: "a", Name: "Monitor of A", Default: def == "a"}, {ID: "b", Name: "Monitor of B", Default: def == "b"}}, nil
		},
		PlaybackDevices: func() ([]audio.Device, error) {
			return []audio.Device{{ID: "aout", Name: "A", Default: true}, {ID: "bout", Name: "B"}, {ID: "kh", Name: "Kopfhörer"}}, nil
		},
		NewOutput: func(string) audio.Output { return outputs.next() },
	})
	return x
}

// run startet eine Sitzung mit eingeschalteter Sprachausgabe und wartet auf die Verbindung.
func (x *exclEngine) run(t *testing.T, srv, device, output string, exclude bool) {
	t.Helper()
	c := x.Config()
	c.Server, c.Device, c.ExcludeOwn = srv, device, exclude
	c.Speech = SpeechConfig{Enabled: true, Device: output, Volume: 80}
	x.Start(c)
	t.Cleanup(func() { x.Stop(proto.StopBenutzer) })
	waitFor(t, "verbunden", func() bool { return x.State().Status == "läuft" && x.State().Speech.Available })
}

func (x *exclEngine) wantBlocked(t *testing.T, note string) {
	t.Helper()
	st := x.State()
	if !strings.HasSuffix(st.Speech.Blocked, FeedbackNotice) || !strings.HasPrefix(st.Notice, note) ||
		!strings.HasSuffix(st.Notice, FeedbackNotice) || st.Speech.Active || st.Speech.OwnExcluded {
		t.Errorf("Sperre erwartet: %+v / %q", st.Speech, st.Notice)
	}
}

func (x *exclEngine) wantActive(t *testing.T) {
	t.Helper()
	waitFor(t, "Sprachausgabe läuft", func() bool { return x.State().Speech.Active })
	if st := x.State(); st.Speech.Blocked != "" {
		t.Errorf("unerwartete Sperre: %q", st.Speech.Blocked)
	}
}

func TestExcludeOwnDefaultOff(t *testing.T) {
	if LoadConfig(t.TempDir()).ExcludeOwn {
		t.Error("Vorgabe muss aus sein")
	}
	x := newExclEngine(t, nil)
	x.run(t, speechServer(t, true, nil).url(), "a", "aout", false)
	if x.excl.Load() != 0 || x.normal.Load() != 1 {
		t.Errorf("Aufnahmen: %d ohne eigene, %d normal", x.excl.Load(), x.normal.Load())
	}
	x.wantBlocked(t, FeedbackNotice)
}

func TestExcludeOwnLiftsBlock(t *testing.T) {
	for _, device := range []string{"", "a"} { // Standardgerät: leer oder ausdrücklich gewählt
		x := newExclEngine(t, nil)
		x.run(t, speechServer(t, true, nil).url(), device, "aout", true)
		x.wantActive(t)
		if x.excl.Load() != 1 || x.normal.Load() != 0 || !x.State().Speech.OwnExcluded || x.State().Notice != "" {
			t.Errorf("Gerät %q: %+v / %q", device, x.State().Speech, x.State().Notice)
		}
		// Nach dem Ende gilt wieder die Sperre: Es läuft keine Aufnahme ohne eigene Sprachausgabe
		x.Stop(proto.StopBenutzer)
		<-x.stopped
		_ = x.SetSpeech(x.Config().Speech)
		x.wantBlocked(t, FeedbackNotice)
	}
}

func TestExcludeOwnFallsBackWithBlock(t *testing.T) {
	x := newExclEngine(t, errors.New("altes Windows"))
	x.run(t, speechServer(t, true, nil).url(), "a", "aout", true)
	if x.excl.Load() != 1 || x.normal.Load() != 1 || x.device.Load() != "a" {
		t.Errorf("Rückfall: %d/%d auf %v", x.excl.Load(), x.normal.Load(), x.device.Load())
	}
	x.wantBlocked(t, ExcludeOwnFailedNotice)
	// Kopfhörer: Sperre weg, der Hinweis auf den Rückfall bleibt; zurück: wieder gesperrt
	_ = x.SetSpeech(SpeechConfig{Enabled: true, Device: "kh", Volume: 80})
	x.wantActive(t)
	if n := x.State().Notice; n != ExcludeOwnFailedNotice {
		t.Errorf("Hinweis: %q", n)
	}
	_ = x.SetSpeech(SpeechConfig{Enabled: true, Device: "aout", Volume: 80})
	x.wantBlocked(t, ExcludeOwnFailedNotice)
}

func TestExcludeOwnKeepsChosenDevice(t *testing.T) {
	x := newExclEngine(t, nil)
	x.run(t, speechServer(t, true, nil).url(), "b", "bout", true)
	if x.excl.Load() != 0 || x.device.Load() != "b" {
		t.Errorf("anderes Gerät aufgenommen: %d, %v", x.excl.Load(), x.device.Load())
	}
	x.wantBlocked(t, ExcludeOwnDeviceNotice)
}

func TestExcludeOwnUsesCurrentDefault(t *testing.T) {
	x := newExclEngine(t, nil)
	x.def.Store("b") // Standardgerät nach dem Programmstart gewechselt
	x.run(t, speechServer(t, true, nil).url(), "a", "kh", true)
	if x.excl.Load() != 0 || x.device.Load() != "a" {
		t.Errorf("veraltetes Standardgerät benutzt: %d, %v", x.excl.Load(), x.device.Load())
	}
	if x.isDefaultSource("weg") {
		t.Error("unbekanntes Gerät gilt als Standardgerät")
	}
}

func TestExcludeOwnToggleSpeechDuringSession(t *testing.T) {
	x := newExclEngine(t, nil)
	x.run(t, speechServer(t, true, nil).url(), "a", "aout", true)
	x.wantActive(t)
	_ = x.SetSpeech(SpeechConfig{Device: "aout", Volume: 80})
	if x.State().Speech.Active {
		t.Error("Ausschalten wirkt nicht")
	}
	_ = x.SetSpeech(SpeechConfig{Enabled: true, Device: "aout", Volume: 80})
	x.wantActive(t)
}

// Maßgeblich ist die laufende Aufnahme, nicht die während der Sitzung gespeicherte Einstellung.
func TestExcludeOwnSettingChangedDuringSession(t *testing.T) {
	set := func(x *exclEngine, f func(*Config)) {
		c := x.Config()
		f(&c)
		_ = x.SetConfig(c)
		_ = x.SetSpeech(c.Speech)
	}
	x := newExclEngine(t, nil)
	x.run(t, speechServer(t, true, nil).url(), "a", "aout", false)
	set(x, func(c *Config) { c.ExcludeOwn = true })
	x.wantBlocked(t, FeedbackNotice) // eingeschaltet, aber es läuft noch die normale Aufnahme
	set(x, func(c *Config) { c.Device = "b" })
	x.wantBlocked(t, FeedbackNotice) // andere Quelle gespeichert, aufgenommen wird weiter „a“

	y := newExclEngine(t, nil)
	y.run(t, speechServer(t, true, nil).url(), "a", "aout", true)
	y.wantActive(t)
	set(y, func(c *Config) { c.ExcludeOwn = false })
	y.wantActive(t) // ausgeschaltet, die laufende Aufnahme bleibt ohne eigene Sprachausgabe
}

func TestExcludeOwnSurvivesReconnect(t *testing.T) {
	for _, exclErr := range []error{nil, errors.New("altes Windows")} {
		x := newExclEngine(t, exclErr)
		var f *fakeServer
		f = newFakeServer(t, func(n int, c *websocket.Conn, _ proto.Msg) {
			ctx := context.Background()
			_ = wsjson.Write(ctx, c, proto.Msg{Type: proto.TypeReady, Session: "s", Speech: &proto.Speech{Available: true}})
			if n == 1 {
				return // Verbindung bricht ab
			}
			f.serve(ctx, c, nil)
		})
		x.run(t, f.url(), "a", "aout", true)
		waitFor(t, "zweite Verbindung", func() bool {
			f.mu.Lock()
			defer f.mu.Unlock()
			return f.conns == 2 && x.State().Status == "läuft"
		})
		f.mu.Lock()
		on := f.hellos[1].Speech.Enabled
		f.mu.Unlock()
		if x.excl.Load() != 1 || on != (exclErr == nil) {
			t.Errorf("%v: %d Starts, Sprachausgabe angefordert: %v", exclErr, x.excl.Load(), on)
		}
		if exclErr == nil {
			x.wantActive(t)
		} else {
			x.wantBlocked(t, ExcludeOwnFailedNotice)
		}
		x.Stop(proto.StopBenutzer)
	}
}

func TestExcludeOwnNotAvailable(t *testing.T) {
	x := newExclEngine(t, nil)
	x.st.ExcludeOwnAvailable = false // andere Plattform, Einstellung aus kopierter config.json
	x.run(t, speechServer(t, true, nil).url(), "a", "aout", true)
	if x.excl.Load() != 0 {
		t.Error("nicht verfügbare Aufnahme gestartet")
	}
	x.wantBlocked(t, FeedbackNotice)
}

// Unterbrechung und Wiederaufnahme der Aufnahme erscheinen als Hinweis, ohne andere Hinweise zu verlieren.
func TestCaptureLostNotice(t *testing.T) {
	x := newExclEngine(t, nil)
	x.run(t, speechServer(t, true, nil).url(), "a", "aout", true)
	x.wantActive(t)
	want := func(notice string) {
		t.Helper()
		if n := x.State().Notice; n != notice {
			t.Errorf("Hinweis %q, erwartet %q", n, notice)
		}
	}
	lost := errors.New("Gerät verloren")
	x.setNotice("Mitschrift: Platte voll")
	x.report(lost)
	want(CaptureLostNotice + " Mitschrift: Platte voll")
	x.setNotice("Mitschrift: anderer Fehler") // währenddessen geändert
	_ = x.SetSpeech(SpeechConfig{Enabled: true, Device: "kh", Volume: 80})
	want(CaptureLostNotice + " Mitschrift: anderer Fehler")
	if x.State().Status != "läuft" || x.normal.Load() != 0 || !x.State().Speech.OwnExcluded {
		t.Errorf("kein Rückfall erwartet: %+v", x.State().Speech)
	}
	x.report(nil)
	want("Mitschrift: anderer Fehler")
	x.setNotice("")
	x.report(lost)
	want(CaptureLostNotice)
	x.Stop(proto.StopBenutzer)
	want("") // nach dem Ende bleibt nichts stehen
}

// Ein nicht vorhandenes Ausgabegerät wird benannt, auch wenn die Aufnahme keine Sperre bräuchte.
func TestMissingOutputIsReported(t *testing.T) {
	x := newExclEngine(t, nil)
	x.run(t, speechServer(t, true, nil).url(), "a", "weg", true)
	if st := x.State(); st.Speech.Blocked != OutputMissingNotice || st.Notice != OutputMissingNotice || st.Speech.Active {
		t.Errorf("Hinweis erwartet: %+v / %q", st.Speech, st.Notice)
	}
	_ = x.SetSpeech(SpeechConfig{Enabled: true, Device: "kh", Volume: 80})
	x.wantActive(t)
	if n := x.State().Notice; n != "" {
		t.Errorf("Hinweis bleibt stehen: %q", n)
	}
}

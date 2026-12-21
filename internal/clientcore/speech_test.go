package clientcore

import (
	"context"
	"encoding/binary"
	"errors"
	"strings"
	"testing"
	"time"

	"dolmetscher/proto"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

// speechServer antwortet mit ready.speech und spielt einen Satz mit Sprachausgabe ab.
func speechServer(t *testing.T, available bool, script func(ctx context.Context, c *websocket.Conn)) *fakeServer {
	var f *fakeServer
	f = newFakeServer(t, func(_ int, c *websocket.Conn, hello proto.Msg) {
		ctx := context.Background()
		ready := proto.Msg{Type: proto.TypeReady, Session: "s1"}
		if hello.Speech != nil {
			ready.Speech = &proto.Speech{Available: available, Voices: []string{"deutsch", "deutsch2"}, Default: "deutsch"}
		}
		_ = wsjson.Write(ctx, c, ready)
		if script != nil {
			script(ctx, c)
		}
		f.serve(ctx, c, nil)
	})
	return f
}

func tone(ms int, v int16) []byte {
	b := make([]byte, ms*proto.SampleRate/1000*2)
	for i := 0; i < len(b); i += 2 {
		binary.LittleEndian.PutUint16(b[i:], uint16(v))
	}
	return b
}

func speechConfig(e *Engine, srv string, sc SpeechConfig) Config {
	c := e.Config()
	c.Server, c.Device, c.Speech = srv, "a", sc
	return c
}

func TestSpeechPlaybackAndToggle(t *testing.T) {
	outputs.reset()
	f := speechServer(t, true, func(ctx context.Context, c *websocket.Conn) {
		_ = wsjson.Write(ctx, c, proto.Msg{Type: proto.TypeTranslation, Seq: 1, Text: "Hallo."})
		_ = wsjson.Write(ctx, c, proto.Msg{Type: proto.TypeSpeechStart, Seq: 1, Text: "Hallo."})
		_ = c.Write(ctx, websocket.MessageBinary, tone(300, 1000))
		_ = wsjson.Write(ctx, c, proto.Msg{Type: proto.TypeSpeechEnd, Seq: 1, AudioMs: 300})
	})
	e := newTestEngine(t, &fakeSource{})
	e.Start(speechConfig(e, f.url(), SpeechConfig{Enabled: true, Device: "kh", Volume: 100, Voice: "deutsch2"}))
	defer e.Stop(proto.StopBenutzer)

	waitFor(t, "Ausgabe läuft", func() bool { return e.State().Speech.Active })
	f.mu.Lock()
	h := f.hellos[0]
	f.mu.Unlock()
	if h.Speech == nil || !h.Speech.Enabled || h.Speech.Voice != "deutsch2" || h.Speech.SampleRate != proto.SampleRate {
		t.Fatalf("hello.speech: %+v", h.Speech)
	}
	st := e.State()
	if !st.Speech.Available || len(st.Speech.Voices) != 2 || st.Speech.Default != "deutsch" || st.Speech.Blocked != "" {
		t.Errorf("Zustand: %+v", st.Speech)
	}
	out := outputs.last()
	var got []byte
	waitFor(t, "Audio kommt an", func() bool {
		got = out.pull(20)
		return got != nil && int16(binary.LittleEndian.Uint16(got)) == 1000
	})
	waitFor(t, "spricht Satz 1", func() bool { return e.State().Speech.Playing == 1 })

	// Lautstärke wirkt sofort, Ausschalten meldet es dem Server und schließt die Ausgabe
	if err := e.SetSpeech(SpeechConfig{Enabled: true, Device: "kh", Volume: 50}); err != nil {
		t.Fatal(err)
	}
	if v := int16(binary.LittleEndian.Uint16(out.pull(20))); v != 250 {
		t.Errorf("Lautstärke 50: %d", v)
	}
	if err := e.SetSpeech(SpeechConfig{Enabled: false, Device: "kh", Volume: 50}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "speech an Server", func() bool { f.mu.Lock(); defer f.mu.Unlock(); return len(f.speech) == 2 })
	f.mu.Lock()
	last := f.speech[1]
	f.mu.Unlock()
	if last.Speech == nil || last.Speech.Enabled {
		t.Errorf("Ausschalten: %+v", last.Speech)
	}
	if e.State().Speech.Active || !out.stopped {
		t.Error("Ausgabe nicht geschlossen")
	}
	// wieder einschalten, mit anderem Gerät
	_ = e.SetSpeech(SpeechConfig{Enabled: true, Device: "kh", Volume: 80})
	waitFor(t, "wieder an", func() bool { return e.State().Speech.Active })
	if outputs.last() == out {
		t.Error("neue Ausgabe erwartet")
	}
	if c := LoadConfig(e.Dir()).Speech; !c.Enabled || c.Volume != 80 {
		t.Errorf("gespeichert: %+v", c)
	}
}

func TestSpeechBlockedOnFeedback(t *testing.T) {
	outputs.reset()
	f := speechServer(t, true, nil)
	e := newTestEngine(t, &fakeSource{})
	e.Start(speechConfig(e, f.url(), SpeechConfig{Enabled: true, Device: "", Volume: 80})) // Standard = mitgeschnittenes Gerät
	defer e.Stop(proto.StopBenutzer)
	waitFor(t, "verbunden", func() bool { return e.State().Status == "läuft" })
	f.mu.Lock()
	h := f.hellos[0]
	f.mu.Unlock()
	if h.Speech == nil || h.Speech.Enabled {
		t.Errorf("trotz Rückkopplung angefordert: %+v", h.Speech)
	}
	st := e.State()
	if !strings.Contains(st.Speech.Blocked, "mitgeschnittene Gerät") || st.Notice != st.Speech.Blocked || st.Speech.Active {
		t.Errorf("Sperre: %+v / %q", st.Speech, st.Notice)
	}
	if outputs.last() != nil {
		t.Error("Ausgabe trotz Sperre geöffnet")
	}
	// Umstellen auf Kopfhörer während der Sitzung: Sperre weg, Ausgabe an, Hinweis gelöscht
	_ = e.SetSpeech(SpeechConfig{Enabled: true, Device: "kh", Volume: 80})
	waitFor(t, "Ausgabe an", func() bool { return e.State().Speech.Active })
	if st := e.State(); st.Speech.Blocked != "" || st.Notice != "" {
		t.Errorf("nach Umstellen: %+v / %q", st.Speech, st.Notice)
	}
}

func TestSpeechUnavailableAndOutputError(t *testing.T) {
	outputs.reset()
	f := speechServer(t, false, nil)
	e := newTestEngine(t, &fakeSource{})
	e.Start(speechConfig(e, f.url(), SpeechConfig{Enabled: true, Device: "kh", Volume: 80}))
	waitFor(t, "Hinweis", func() bool { return strings.Contains(e.State().Notice, "keine Sprachausgabe") })
	if e.State().Speech.Available || outputs.last() != nil {
		t.Error("Ausgabe trotz fehlender Sprachausgabe")
	}
	e.Stop(proto.StopBenutzer)

	outputs.reset()
	outputs.fail = errors.New("Gerät weg")
	f2 := speechServer(t, true, nil)
	e2 := newTestEngine(t, &fakeSource{})
	e2.Start(speechConfig(e2, f2.url(), SpeechConfig{Enabled: true, Device: "kh", Volume: 80}))
	defer e2.Stop(proto.StopBenutzer)
	waitFor(t, "Fehlerhinweis", func() bool { return strings.Contains(e2.State().Notice, "Gerät weg") })
	if e2.State().Speech.Active {
		t.Error("aktiv trotz Fehler")
	}
	waitFor(t, "Server abgemeldet", func() bool {
		f2.mu.Lock()
		defer f2.mu.Unlock()
		return len(f2.speech) == 1 && f2.speech[0].Speech != nil && !f2.speech[0].Speech.Enabled
	})
}

func TestSpeechSkippedMarked(t *testing.T) {
	outputs.reset()
	f := speechServer(t, true, func(ctx context.Context, c *websocket.Conn) {
		_ = wsjson.Write(ctx, c, proto.Msg{Type: proto.TypeTranslation, Seq: 1, Text: "Eins."})
		_ = wsjson.Write(ctx, c, proto.Msg{Type: proto.TypeSpeechEnd, Seq: 1, Skipped: true, Message: "Sprachausgabe fehlgeschlagen: x"})
	})
	e := newTestEngine(t, &fakeSource{})
	ch, unsub := e.Subscribe()
	defer unsub()
	e.Start(speechConfig(e, f.url(), SpeechConfig{Enabled: true, Device: "kh", Volume: 80}))
	defer e.Stop(proto.StopBenutzer)
	waitFor(t, "markiert", func() bool {
		st := e.State()
		return len(st.Entries) == 1 && st.Entries[0].SpeechSkipped
	})
	if !strings.Contains(e.State().Notice, "fehlgeschlagen") {
		t.Errorf("Hinweis: %q", e.State().Notice)
	}
	deadline := time.After(2 * time.Second)
	for {
		select {
		case ev := <-ch:
			if ev.Type == EvSpeechSkipped && ev.Data.(int) == 1 {
				return
			}
		case <-deadline:
			t.Fatal("kein speech_skipped-Ereignis")
		}
	}
}

func TestSetSpeechWhileStopped(t *testing.T) {
	outputs.reset()
	e := newTestEngine(t, &fakeSource{})
	c := e.Config()
	c.Device = "a"
	_ = e.SetConfig(c)
	if err := e.SetSpeech(SpeechConfig{Enabled: true, Device: "aout", Volume: 30}); err != nil {
		t.Fatal(err)
	}
	if st := e.State(); st.Speech.Blocked == "" || st.Config.Speech.Volume != 30 {
		t.Errorf("Sperre ohne Sitzung: %+v", st.Speech)
	}
	if devs := e.OutputDevices(); len(devs) != 2 {
		t.Errorf("Ausgabegeräte: %v", devs)
	}
	if outputs.last() != nil {
		t.Error("ohne Sitzung keine Ausgabe öffnen")
	}
}

func TestDefaultSpeechConfig(t *testing.T) {
	c := LoadConfig(t.TempDir())
	if c.Speech.Enabled || c.Speech.Volume != 80 {
		t.Errorf("Vorgabe: %+v", c.Speech)
	}
}

package clientcore

import (
	"context"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"dolmetscher/proto"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

func (f *fakeServer) targets() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.target)
}

// targetServer meldet die Zielsprachen und trennt die erste Verbindung, sobald drop geschlossen wird; send wird
// der jeweiligen Verbindung geschickt.
func targetServer(t *testing.T, ready proto.Msg, drop chan struct{}, send chan proto.Msg) *fakeServer {
	f := newFakeServer(t, nil)
	f.handle = func(n int, c *websocket.Conn, h proto.Msg) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		r := ready
		r.Type, r.Session, r.Speech = proto.TypeReady, "s", &proto.Speech{Available: true, Voices: []string{"v"}}
		if r.Languages != nil && r.TargetLang == "" {
			r.TargetLang = h.TargetLang
		}
		_ = wsjson.Write(ctx, c, r)
		go func() {
			d := drop
			if n > 1 {
				d = nil
			}
			for {
				select {
				case <-d:
					c.CloseNow()
					return
				case m := <-send:
					_ = wsjson.Write(ctx, c, m)
				case <-ctx.Done():
					return
				}
			}
		}()
		f.serve(ctx, c, nil)
	}
	return f
}

func startTarget(t *testing.T, f *fakeServer, c Config) *Engine {
	t.Helper()
	e := newTestEngine(t, &fakeSource{})
	c.Server, c.Device = f.url(), "a"
	e.Start(c)
	t.Cleanup(func() { e.Stop(proto.StopBenutzer) })
	waitConnected(t, e)
	return e
}

func waitConnected(t *testing.T, e *Engine) {
	t.Helper()
	waitFor(t, "verbunden", func() bool { e.mu.Lock(); defer e.mu.Unlock(); return e.conn != nil })
}

func TestTargetDefault(t *testing.T) {
	send := make(chan proto.Msg)
	f := targetServer(t, proto.Msg{Languages: proto.Languages}, nil, send)
	e := startTarget(t, f, Config{})
	send <- proto.Msg{Type: proto.TypeTranslation, Seq: 1, Text: "Hallo", TargetLang: "de"}
	send <- proto.Msg{Type: proto.TypeTranslation, Seq: 2, Text: "Hello", TargetLang: "en"}
	waitFor(t, "Sätze", func() bool { return len(e.State().Entries) == 2 })
	st := e.State()
	if f.hellos[0].TargetLang != "de" || st.Target.Active != "de" || st.Target.Hint != "" || st.Notice != "" || st.Config.TargetLang != "de" {
		t.Errorf("hello %+v, Zustand %+v, Hinweis %q", f.hellos[0], st.Target, st.Notice)
	}
	if st.Entries[0].Lang != "de" || st.Entries[1].Lang != "en" {
		t.Errorf("Sprache je Satz: %+v", st.Entries)
	}
	if len(f.targets()) != 0 {
		t.Errorf("ungefragt umgeschaltet: %v", f.targets())
	}
}

func TestTargetSwitchAndReconnect(t *testing.T) {
	drop, send := make(chan struct{}), make(chan proto.Msg)
	list := append(slices.Clone(proto.Languages), proto.Language{Code: "fi", Name: "Finnisch"}) // neuerer Server
	f := targetServer(t, proto.Msg{Languages: list}, drop, send)
	e := startTarget(t, f, Config{TargetLang: "en"})
	if f.hellos[0].TargetLang != "en" {
		t.Errorf("hello: %+v", f.hellos[0])
	}
	if err := e.SetTargetLang("xx"); err == nil {
		t.Error("unbekannter Code angenommen")
	}
	if err := e.SetTargetLang("fi"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "Umschaltung beim Server", func() bool { return slices.Equal(f.targets(), []string{"fi"}) })
	if st := e.State().Target; st.Active != "en" || st.WantedName != "Finnisch" {
		t.Errorf("vor der Bestätigung: %+v", st)
	}
	send <- proto.Msg{Type: proto.TypeTargetLang, TargetLang: "fi"}
	waitFor(t, "Bestätigung", func() bool { return e.State().Target.Active == "fi" })
	c := e.Config() // nur gespeichert: gilt erst ab dem nächsten Start
	c.TargetLang = "fr"
	_ = e.SetConfig(c)
	close(drop)
	waitFor(t, "Wiederverbindung", func() bool { f.mu.Lock(); defer f.mu.Unlock(); return f.conns == 2 })
	waitConnected(t, e)
	if f.hellos[1].TargetLang != "fi" || e.State().Target.Active != "fi" {
		t.Errorf("hello nach der Wiederverbindung: %+v", f.hellos[1])
	}
}

// Änderung zwischen hello und ready: Der Server muss sie noch erfahren.
func TestTargetChangedDuringHandshake(t *testing.T) {
	hello, goOn := make(chan struct{}), make(chan struct{})
	f := newFakeServer(t, nil)
	f.handle = func(_ int, c *websocket.Conn, h proto.Msg) {
		close(hello)
		<-goOn
		_ = wsjson.Write(context.Background(), c, proto.Msg{Type: proto.TypeReady, TargetLang: h.TargetLang, Languages: proto.Languages})
		f.serve(context.Background(), c, nil)
	}
	e := newTestEngine(t, &fakeSource{})
	e.Start(Config{Server: f.url(), Device: "a"})
	defer e.Stop(proto.StopBenutzer)
	<-hello
	_ = e.SetTargetLang("fr")
	close(goOn)
	waitFor(t, "Umschaltung nach ready", func() bool { return slices.Equal(f.targets(), []string{"fr"}) })
}

func TestTargetOldServer(t *testing.T) {
	drop, send := make(chan struct{}), make(chan proto.Msg)
	f := targetServer(t, proto.Msg{}, drop, send)
	e := startTarget(t, f, Config{TargetLang: "en"})
	st := e.State()
	if len(st.Target.Languages) != 1 || st.Target.Active != "de" || !strings.Contains(st.Notice, "kann nur Deutsch. Englisch bleibt") {
		t.Errorf("alter Server: %+v, Hinweis %q", st.Target, st.Notice)
	}
	send <- proto.Msg{Type: proto.TypeTranslation, Seq: 1, Text: "Hallo"}
	waitFor(t, "Satz", func() bool { return len(e.State().Entries) == 1 })
	if l := e.State().Entries[0].Lang; l != "de" {
		t.Errorf("Sprache des Satzes: %q", l)
	}
	_ = e.SetTargetLang("de")
	if n := e.State().Notice; n != "" {
		t.Errorf("Hinweis bleibt bei Deutsch stehen: %q", n)
	}
	_ = e.SetTargetLang("fr")
	if n := e.State().Notice; !strings.Contains(n, "Französisch") {
		t.Errorf("Hinweis: %q", n)
	}
	e.Stop(proto.StopBenutzer)
	st = e.State()
	if len(f.targets()) != 0 {
		t.Errorf("alter Server bekam target_lang: %v", f.targets())
	}
	if st.Notice != "" || len(st.Target.Languages) != len(proto.Languages) || LoadConfig(e.Dir()).TargetLang != "fr" {
		t.Errorf("nach dem Stopp: %+v, Hinweis %q", st.Target, st.Notice)
	}
}

// Hinweise des Servers kommen und gehen, ohne andere Hinweise zu verdrängen.
func TestTargetHints(t *testing.T) {
	const textOnly = "Für Polnisch gibt es keine Sprachausgabe."
	send := make(chan proto.Msg)
	f := targetServer(t, proto.Msg{Languages: proto.Languages, Message: textOnly}, nil, send)
	e := startTarget(t, f, Config{TargetLang: "pl", Speech: SpeechConfig{Enabled: true, Device: "kh"}})
	e.captureReport(os.ErrClosed)
	e.setNotice("Mitschrift: voll")
	want := func(what, notice string) {
		t.Helper()
		waitFor(t, what, func() bool { return e.State().Notice == notice })
	}
	both := CaptureLostNotice + " Mitschrift: voll"
	want("nur Text", both+" "+textOnly)

	_ = e.SetSpeech(SpeechConfig{Device: "kh"})
	want("Vorlesen aus: Hinweis weg", both)
	_ = e.SetSpeech(SpeechConfig{Enabled: true, Device: "kh"})
	want("Vorlesen an: Hinweis wieder da", both+" "+textOnly)

	_ = e.SetTargetLang("fr")
	want("andere Sprache: Hinweis sofort weg", both)
	send <- proto.Msg{Type: proto.TypeTargetLang, TargetLang: "pl", Message: "Unbekannte Zielsprache, es bleibt bei Polnisch."}
	want("abgelehnt", both+" Unbekannte Zielsprache, es bleibt bei Polnisch.")
	_ = e.SetSpeech(SpeechConfig{Enabled: true, Device: "aout"}) // Rückkopplung: Sperre kommt dazu, Ablehnung bleibt
	want("gesperrt", CaptureLostNotice+" "+FeedbackNotice+" Unbekannte Zielsprache, es bleibt bei Polnisch.")
	_ = e.SetSpeech(SpeechConfig{Enabled: true, Device: "kh"})
	want("entsperrt", CaptureLostNotice+" Unbekannte Zielsprache, es bleibt bei Polnisch.")
	e.captureReport(nil)
	send <- proto.Msg{Type: proto.TypeTargetLang, TargetLang: "fr"}
	want("alles weg", "")
}

func TestTranscriptLanguage(t *testing.T) {
	t0 := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	tr, err := openTranscript(TranscriptConfig{Enabled: true, Text: true, JSONL: true}, t.TempDir(), TranscriptHeader{Start: t0})
	if err != nil {
		t.Fatal(err)
	}
	for _, en := range []Entry{{Time: "03:04:05", Text: "Eins.", Lang: "de"}, {Time: "03:04:06", Text: "Two.", Lang: "en"}, {Time: "03:04:07", Text: "Three.", Lang: "en"}, {Time: "03:04:08", Text: "Vier.", Lang: "de"}} {
		if err := tr.add(en, t0); err != nil {
			t.Fatal(err)
		}
	}
	tr.close()
	txt, _ := os.ReadFile(tr.paths[0])
	_, body, _ := strings.Cut(string(txt), "\n\n")
	if want := "03:04:05  Eins.\n# 03:04:06 Zielsprache Englisch (en)\n03:04:06  Two.\n03:04:07  Three.\n# 03:04:08 Zielsprache Deutsch (de)\n03:04:08  Vier.\n"; body != want {
		t.Errorf("Text:\n%s", body)
	}
	jsonl, _ := os.ReadFile(tr.paths[1])
	if s := string(jsonl); strings.Count(s, `"zielsprache":"en"`) != 2 || strings.Count(s, `"zielsprache":"de"`) != 2 {
		t.Errorf("JSONL: %s", s)
	}
}

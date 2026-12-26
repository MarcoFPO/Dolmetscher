package clientcore

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"dolmetscher/proto"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

var t0 = time.Date(2026, 12, 21, 20, 15, 25, 0, time.Local)

func TestTranscriptDisabled(t *testing.T) {
	dir := t.TempDir()
	for _, c := range []TranscriptConfig{{}, {Enabled: true}} { // aus bzw. ohne Format
		tr, err := openTranscript(c, dir, TranscriptHeader{Start: t0})
		if tr != nil || err != nil {
			t.Errorf("%+v: tr=%v err=%v", c, tr, err)
		}
	}
	var tr *transcript // nil-Empfänger sind erlaubt
	if tr.add(Entry{}, t0) != nil || tr.connected("x", t0) != nil {
		t.Error("nil-Mitschrift meldet Fehler")
	}
	tr.close()
	if _, err := os.Stat(filepath.Join(dir, "mitschriften")); !os.IsNotExist(err) {
		t.Error("Ordner angelegt, obwohl aus")
	}
}

func TestTranscriptTextAndJSONL(t *testing.T) {
	dir := t.TempDir()
	c := TranscriptConfig{Enabled: true, Text: true, JSONL: true, Dir: filepath.Join(dir, "m")}
	tr, err := openTranscript(c, dir, TranscriptHeader{Client: "pc1", Version: "0.2.0", Server: "ws://s/ws", Source: "Monitor of X", Start: t0})
	if err != nil {
		t.Fatal(err)
	}
	if err := tr.connected("sess-1", t0); err != nil {
		t.Fatal(err)
	}
	if err := tr.add(Entry{Seq: 1, Time: "20:15:30", Lang: "de", Text: "Guten  Abend.\nZweite Zeile", Original: "Bonsoir.", LatencyMs: 300, AudioMs: 1200}, t0); err != nil {
		t.Fatal(err)
	}
	if err := tr.add(Entry{Seq: 2, Time: "20:15:31", Lang: "de", Text: "Ohne Original."}, t0); err != nil {
		t.Fatal(err)
	}
	tr.close()
	tr.close()
	if len(tr.paths) != 2 || !strings.HasSuffix(tr.paths[0], "dolmetscher-20261221-201525.txt") {
		t.Fatalf("Dateien %v", tr.paths)
	}
	txt, _ := os.ReadFile(tr.paths[0])
	for _, want := range []string{"# Dolmetscher-Mitschrift · Client pc1 0.2.0 · Server ws://s/ws · Quelle Monitor of X · Beginn 2026-12-21 20:15:25",
		"# 20:15:25 verbunden, Sitzung sess-1", "20:15:30  Guten Abend. Zweite Zeile\n          [Original] Bonsoir.\n", "20:15:31  Ohne Original.\n"} {
		if !strings.Contains(string(txt), want) {
			t.Errorf("Text fehlt %q in\n%s", want, txt)
		}
	}
	lines := strings.Split(strings.TrimSpace(readFile(t, tr.paths[1])), "\n")
	if len(lines) != 2 {
		t.Fatalf("JSONL-Zeilen %d", len(lines))
	}
	var r map[string]any
	_ = json.Unmarshal([]byte(lines[0]), &r)
	if r["text"] != "Guten  Abend.\nZweite Zeile" || r["original"] != "Bonsoir." || r["sitzung"] != "sess-1" || r["latency_ms"].(float64) != 300 || r["audio_ms"].(float64) != 1200 {
		t.Errorf("JSONL %v", r)
	}
	r2 := map[string]any{}
	_ = json.Unmarshal([]byte(lines[1]), &r2)
	if _, ok := r2["original"]; ok || r2["text"] != "Ohne Original." {
		t.Errorf("leeres Original geschrieben: %v", r2)
	}
}

func TestTranscriptNameCollision(t *testing.T) {
	dir := t.TempDir()
	c := TranscriptConfig{Enabled: true, Text: true}
	a, err := openTranscript(c, dir, TranscriptHeader{Start: t0})
	if err != nil {
		t.Fatal(err)
	}
	b, err := openTranscript(c, dir, TranscriptHeader{Start: t0})
	if err != nil {
		t.Fatal(err)
	}
	a.close()
	b.close()
	if !strings.HasSuffix(b.paths[0], "dolmetscher-20261221-201525-2.txt") {
		t.Errorf("zweite Datei %v", b.paths)
	}
	if got := c.TranscriptDir(dir); got != filepath.Join(dir, "mitschriften") {
		t.Errorf("Vorgabeordner %q", got)
	}
}

func TestTranscriptUnwritable(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Dateirechte")
	}
	dir := t.TempDir()
	blocker := filepath.Join(dir, "datei")
	if err := os.WriteFile(blocker, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	// Ordner ist eine Datei: Anlegen schlägt fehl
	if _, err := openTranscript(TranscriptConfig{Enabled: true, Text: true, Dir: filepath.Join(blocker, "x")}, dir, TranscriptHeader{Start: t0}); err == nil {
		t.Error("kein Fehler bei ungültigem Ordner")
	}
	// geschlossene Datei: Schreibfehler wird gemeldet
	tr, _ := openTranscript(TranscriptConfig{Enabled: true, Text: true, JSONL: true}, dir, TranscriptHeader{Start: t0})
	tr.txt.Close()
	tr.jsonl.Close()
	if err := tr.add(Entry{Text: "x"}, t0); err == nil || !strings.Contains(err.Error(), "Mitschrift") {
		t.Errorf("Schreibfehler = %v", err)
	}
	if err := tr.connected("s", t0); err == nil {
		t.Error("Schreibfehler bei connected nicht gemeldet")
	}
}

func readFile(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestEngineWritesTranscriptAndRequestsOriginal(t *testing.T) {
	fs := newFakeServer(t, nil)
	fs.handle = func(_ int, c *websocket.Conn, h proto.Msg) {
		ctx := context.Background()
		_ = wsjson.Write(ctx, c, proto.Msg{Type: proto.TypeReady, Session: "s9"})
		m := proto.Msg{Type: proto.TypeTranslation, Seq: 1, Text: "Hallo."}
		if h.WantOriginal {
			m.Original = "Hello."
		}
		_ = wsjson.Write(ctx, c, m)
		fs.serve(ctx, c, nil)
	}
	e := newTestEngine(t, &fakeSource{})
	cfg := Config{Server: fs.url(), Transcript: TranscriptConfig{Enabled: true, Text: true, JSONL: true, Original: true}}
	e.Start(cfg)
	waitFor(t, "Übersetzung", func() bool { return len(e.State().Entries) == 1 })
	e.Stop(proto.StopBenutzer)
	st := e.State()
	if len(st.TranscriptFiles) != 2 || st.Entries[0].Original != "Hello." {
		t.Fatalf("Dateien %v, Eintrag %+v", st.TranscriptFiles, st.Entries)
	}
	txt := readFile(t, st.TranscriptFiles[0])
	if !strings.Contains(txt, "Sitzung s9") || !strings.Contains(txt, "  Hallo.\n          [Original] Hello.") {
		t.Errorf("Mitschrift:\n%s", txt)
	}
	if !fs.hellos[0].WantOriginal {
		t.Error("want_original nicht gesendet")
	}
	if st.TranscriptDir != filepath.Join(e.Dir(), "mitschriften") {
		t.Errorf("TranscriptDir %q", st.TranscriptDir)
	}
}

func TestEngineTranscriptErrorKeepsTranslating(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Dateirechte")
	}
	fs := newFakeServer(t, nil)
	fs.handle = func(_ int, c *websocket.Conn, h proto.Msg) {
		ctx := context.Background()
		_ = wsjson.Write(ctx, c, proto.Msg{Type: proto.TypeReady})
		_ = wsjson.Write(ctx, c, proto.Msg{Type: proto.TypeTranslation, Seq: 1, Text: "Trotzdem."})
		fs.serve(ctx, c, nil)
	}
	e := newTestEngine(t, &fakeSource{})
	blocker := filepath.Join(t.TempDir(), "datei")
	_ = os.WriteFile(blocker, nil, 0o644)
	e.Start(Config{Server: fs.url(), Transcript: TranscriptConfig{Enabled: true, Text: true, Dir: filepath.Join(blocker, "x")}})
	waitFor(t, "Übersetzung", func() bool { return len(e.State().Entries) == 1 })
	e.Stop(proto.StopBenutzer)
	if n := e.State().Notice; !strings.Contains(n, "ohne Mitschrift") {
		t.Errorf("Hinweis %q", n)
	}
	if fs.hellos[0].WantOriginal {
		t.Error("want_original ohne Mitschrift gesendet")
	}
}

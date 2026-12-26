package main

// Integrationstests einer ganzen Sitzung gegen Fake-Dienste: Spracherkennung (WebSocket wie gufo-asr),
// Übersetzung (Chat-API wie gufo/Qwen4) und Sprachausgabe (SSE wie gufo-tts).

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"dolmetscher/proto"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

// fakeASR erkennt beim ersten Audio „Hola mundo. Adiós“ und liefert beim Commit den Endtext.
func fakeASR(t *testing.T) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer c.CloseNow()
		ctx := r.Context()
		said := false
		for {
			var m map[string]any
			if err := wsjson.Read(ctx, c, &m); err != nil {
				return
			}
			switch m["type"] {
			case "input_audio_buffer.append":
				if !said {
					said = true
					for _, d := range []string{"Hola mundo. ", "Adiós"} {
						_ = wsjson.Write(ctx, c, map[string]any{"type": "conversation.item.input_audio_transcription.delta", "delta": d})
					}
				}
			case "input_audio_buffer.commit":
				_ = wsjson.Write(ctx, c, map[string]any{"type": "conversation.item.input_audio_transcription.completed", "transcript": "Hola mundo. Adiós"})
			}
		}
	}))
}

// fakeLLM übersetzt, indem es „DE:“ vor die letzte Zeile setzt.
func fakeLLM() *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Messages []struct{ Content string } `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		lines := strings.Split(req.Messages[len(req.Messages)-1].Content, "\n")
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": "DE:" + lines[len(lines)-1]}}}})
	}))
}

type fakeTTSServer struct {
	*httptest.Server
	mu     sync.Mutex
	voices []string // Stimmen der Anfragen
	langs  []string // Feld "language" der Anfragen, "-" = nicht gesetzt
	delay  time.Duration
	fail   bool
	failIn string // nur Sätze mit diesem Text schlagen fehl
	chunks int    // Anzahl Audiostücke je Satz (Vorgabe 2)
	size   int    // Bytes je Stück (Vorgabe 480)
}

// fakeTTS liefert je Satz zwei Audiostücke à 480 Byte (2 × 10 ms) wie gufo-tts.
func fakeTTS() *fakeTTSServer {
	f := &fakeTTSServer{}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/audio/voices":
			fmt.Fprint(w, `{"object":"list","data":[{"id":"deutsch"},{"id":"deutsch2"},{"id":"voice-clone"}]}`)
		case "/v1/audio/speech":
			var req struct {
				Voice, Input string
				Language     *string
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			lang := "-"
			if req.Language != nil {
				lang = *req.Language
			}
			f.mu.Lock()
			f.voices, f.langs = append(f.voices, req.Voice), append(f.langs, lang)
			delay, fail, chunks, size := f.delay, f.fail || (f.failIn != "" && strings.Contains(req.Input, f.failIn)), f.chunks, f.size
			f.mu.Unlock()
			if chunks == 0 {
				chunks, size = 2, 480
			}
			if fail {
				w.WriteHeader(http.StatusBadRequest)
				fmt.Fprint(w, `{"error":{"message":"unsupported Qwen3-TTS voice"}}`)
				return
			}
			w.Header().Set("Content-Type", "text/event-stream")
			chunk := base64.StdEncoding.EncodeToString(make([]byte, size))
			for i := 0; i < chunks; i++ {
				fmt.Fprintf(w, "event: speech.audio.delta\ndata: {\"type\":\"speech.audio.delta\",\"audio\":%q}\n\n", chunk)
				w.(http.Flusher).Flush()
				select {
				case <-time.After(delay):
				case <-r.Context().Done():
					return
				}
			}
			fmt.Fprint(w, "event: speech.audio.done\ndata: {\"type\":\"speech.audio.done\"}\n\n")
		default:
			http.NotFound(w, r)
		}
	}))
	return f
}

func setupServer(t *testing.T, tts string) *httptest.Server {
	t.Helper()
	waitFree(t)
	asr, llm := fakeASR(t), fakeLLM()
	t.Cleanup(func() { asr.Close(); llm.Close() })
	old := cfg
	cfg = config{asrURL: "ws" + strings.TrimPrefix(asr.URL, "http"), asrModel: "test", llmURL: llm.URL, llmModel: "test",
		idle: 300 * time.Millisecond, idlePunct: 200 * time.Millisecond, maxItem: 90000, maxChars: 300, maxSegMs: 8000, context: 3,
		ttsURL: tts, ttsModel: "qwen3-tts", ttsVoice: "deutsch", ttsQueue: 6, ttsTimeout: 10 * time.Second}
	t.Cleanup(func() { waitFree(t); cfg = old })
	srv := httptest.NewServer(http.HandlerFunc(handleWS))
	t.Cleanup(srv.Close)
	return srv
}

// waitFree wartet, bis die Sitzung eines vorherigen Tests ihre Sperre freigegeben hat.
func waitFree(t *testing.T) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for !busy.TryLock() {
		if time.Now().After(deadline) {
			t.Fatal("vorherige Sitzung endet nicht")
		}
		time.Sleep(20 * time.Millisecond)
	}
	busy.Unlock()
}

type testClient struct {
	t   *testing.T
	c   *websocket.Conn
	ctx context.Context
}

func dial(t *testing.T, srv *httptest.Server, hello proto.Msg) (*testClient, proto.Msg) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	t.Cleanup(cancel)
	c, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.CloseNow() })
	c.SetReadLimit(-1)
	hello.Type, hello.SampleRate, hello.Version, hello.Client = proto.TypeHello, proto.SampleRate, proto.Version, "test"
	if err := wsjson.Write(ctx, c, hello); err != nil {
		t.Fatal(err)
	}
	tc := &testClient{t: t, c: c, ctx: ctx}
	ready, _ := tc.next()
	if ready.Type != proto.TypeReady {
		t.Fatalf("ready erwartet, bekam %+v", ready)
	}
	return tc, ready
}

func (tc *testClient) audio(ms int) {
	if err := tc.c.Write(tc.ctx, websocket.MessageBinary, make([]byte, ms*proto.SampleRate/1000*2)); err != nil {
		tc.t.Fatal(err)
	}
}

func (tc *testClient) send(m proto.Msg) {
	if err := wsjson.Write(tc.ctx, tc.c, m); err != nil {
		tc.t.Fatal(err)
	}
}

// next liefert die nächste Textnachricht bzw. bei Audio deren Größe (Type "" und n > 0).
func (tc *testClient) next() (proto.Msg, int) {
	tc.t.Helper()
	typ, data, err := tc.c.Read(tc.ctx)
	if err != nil {
		tc.t.Fatalf("lesen: %v", err)
	}
	if typ == websocket.MessageBinary {
		return proto.Msg{}, len(data)
	}
	var m proto.Msg
	if err := json.Unmarshal(data, &m); err != nil {
		tc.t.Fatal(err)
	}
	return m, 0
}

// until liest, bis cond erfüllt ist, und gibt alles Gelesene zurück (Audio als Msg{Type:"audio", AudioMs: Bytes}).
func (tc *testClient) until(cond func(proto.Msg) bool) []proto.Msg {
	tc.t.Helper()
	var got []proto.Msg
	for {
		m, n := tc.next()
		if n > 0 {
			m = proto.Msg{Type: "audio", AudioMs: int64(n)}
		}
		got = append(got, m)
		if cond(m) {
			return got
		}
	}
}

// rest liest bis zum Ende der Verbindung (nach dem Stop) und liefert alles Gelesene.
func (tc *testClient) rest() []proto.Msg {
	var got []proto.Msg
	for {
		typ, data, err := tc.c.Read(tc.ctx)
		if err != nil {
			return got
		}
		var m proto.Msg
		if typ == websocket.MessageBinary {
			m = proto.Msg{Type: "audio", AudioMs: int64(len(data))}
		} else if json.Unmarshal(data, &m) != nil {
			continue
		}
		got = append(got, m)
	}
}

func hasSeq(ms []proto.Msg, typ string, seq int) bool {
	for _, m := range ms {
		if m.Type == typ && m.Seq == seq {
			return true
		}
	}
	return false
}

func TestSessionWithSpeech(t *testing.T) {
	tts := fakeTTS()
	defer tts.Close()
	srv := setupServer(t, tts.URL)
	tc, ready := dial(t, srv, proto.Msg{WantOriginal: true, Speech: &proto.Speech{Enabled: true, Voice: "deutsch2", SampleRate: proto.SampleRate}})
	if ready.Speech == nil || !ready.Speech.Available || strings.Join(ready.Speech.Voices, ",") != "deutsch,deutsch2" || ready.Speech.Default != "deutsch" {
		t.Fatalf("ready.speech: %+v", ready.Speech)
	}
	tc.audio(100)
	got := tc.until(func(m proto.Msg) bool { return m.Type == proto.TypeSpeechEnd })
	var tr, start, end proto.Msg
	audio := 0
	for _, m := range got {
		switch m.Type {
		case proto.TypeTranslation:
			tr = m
		case proto.TypeSpeechStart:
			start = m
			if tr.Seq == 0 {
				t.Error("speech_start vor translation")
			}
		case "audio":
			audio += int(m.AudioMs)
		case proto.TypeSpeechEnd:
			end = m
		}
	}
	if tr.Seq != 1 || tr.Text != "DE:Hola mundo." || tr.Original != "Hola mundo." {
		t.Errorf("translation: %+v", tr)
	}
	if start.Seq != 1 || start.Text != tr.Text {
		t.Errorf("speech_start: %+v", start)
	}
	if audio != 960 || end.Seq != 1 || end.AudioMs != 20 || end.Skipped {
		t.Errorf("audio %d Byte, speech_end %+v", audio, end)
	}
	tts.mu.Lock()
	if len(tts.voices) == 0 || tts.voices[0] != "deutsch2" {
		t.Errorf("Stimme: %v", tts.voices)
	}
	tts.mu.Unlock()

	// Rest „Adiós“ (ohne Satzende) wird nach der Sprechpause übersetzt und gesprochen
	got = tc.until(func(m proto.Msg) bool { return m.Type == proto.TypeSpeechEnd && m.Seq == 2 })
	if !hasSeq(got, proto.TypeTranslation, 2) || !hasSeq(got, proto.TypeSpeechStart, 2) {
		t.Errorf("Rest nach Pause: %+v", got)
	}
	tc.send(proto.Msg{Type: proto.TypeStop, Reason: proto.StopBenutzer})
	tc.rest()
}

func TestSessionWithoutSpeech(t *testing.T) {
	tts := fakeTTS()
	defer tts.Close()
	srv := setupServer(t, tts.URL)
	tc, ready := dial(t, srv, proto.Msg{}) // Client vor Protokoll 3
	if ready.Speech != nil {
		t.Errorf("ready.speech ohne Anfrage: %+v", ready.Speech)
	}
	tc.audio(100)
	got := tc.until(func(m proto.Msg) bool { return m.Type == proto.TypeTranslation && m.Seq == 2 })
	tc.send(proto.Msg{Type: proto.TypeStop, Reason: proto.StopBenutzer})
	got = append(got, tc.rest()...)
	for _, m := range got {
		if m.Type == "audio" || m.Type == proto.TypeSpeechStart || m.Original != "" {
			t.Errorf("unerwartet: %+v", m)
		}
	}
}

func TestSpeechUnavailable(t *testing.T) {
	srv := setupServer(t, "http://127.0.0.1:1")
	_, ready := dial(t, srv, proto.Msg{Speech: &proto.Speech{Enabled: true}})
	if ready.Speech == nil || ready.Speech.Available {
		t.Errorf("ready.speech: %+v", ready.Speech)
	}
}

func TestSpeechErrorAndToggle(t *testing.T) {
	tts := fakeTTS()
	defer tts.Close()
	tts.failIn, tts.delay = "Hola", 2*time.Second // Satz 1 schlägt fehl, Satz 2 („Adiós“) ist langsam
	srv := setupServer(t, tts.URL)
	tc, _ := dial(t, srv, proto.Msg{Speech: &proto.Speech{Enabled: true, Voice: "gibtsnicht"}})
	tc.audio(100)
	got := tc.until(func(m proto.Msg) bool { return m.Type == proto.TypeSpeechEnd && m.Seq == 1 })
	end := got[len(got)-1]
	if !end.Skipped || !strings.Contains(end.Message, "unsupported") {
		t.Errorf("Fehler nicht gemeldet: %+v", end)
	}
	tts.mu.Lock()
	if tts.voices[0] != "deutsch" {
		t.Errorf("unbekannte Stimme soll auf die Vorgabe fallen: %v", tts.voices)
	}
	tts.mu.Unlock()

	// Ausschalten während eines langsamen Satzes: wird abgebrochen. „Adiós“ kommt nach der Sprechpause.
	tc.until(func(m proto.Msg) bool { return m.Type == proto.TypeSpeechStart && m.Seq == 2 })
	tc.send(proto.Msg{Type: proto.TypeSpeech, Speech: &proto.Speech{Enabled: false}})
	got = tc.until(func(m proto.Msg) bool { return m.Type == proto.TypeSpeechEnd && m.Seq == 2 })
	if end := got[len(got)-1]; !end.Skipped || end.Message != "" {
		t.Errorf("Abbruch: %+v", end)
	}
}

func TestSpeakerQueueFull(t *testing.T) {
	setupServer(t, "")
	cfg.ttsQueue = 1
	var sent []proto.Msg
	var mu sync.Mutex
	s := &sess{log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	s.sendHook = func(m proto.Msg) { mu.Lock(); sent = append(sent, m); mu.Unlock() }
	sp := &speaker{s: s, voices: []string{"deutsch"}, q: make(chan speechJob, cfg.ttsQueue), voice: "deutsch"}
	sp.set(proto.Speech{Enabled: true, SampleRate: 16000}) // falsche Abtastrate: bleibt aus
	sp.enqueue(1, "a", proto.Languages[0])
	if len(sp.q) != 0 {
		t.Error("trotz falscher Abtastrate eingereiht")
	}
	sp.set(proto.Speech{Enabled: true})
	sp.enqueue(1, "a", proto.Languages[0])
	sp.enqueue(2, "b", proto.Languages[0]) // Schlange voll
	mu.Lock()
	if len(sent) != 1 || sent[0].Type != proto.TypeSpeechEnd || sent[0].Seq != 2 || !sent[0].Skipped {
		t.Errorf("gesendet: %+v", sent)
	}
	mu.Unlock()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	sp.run(ctx) // leert die Schlange und endet
	if len(sp.q) != 0 || !sp.closed.Load() {
		t.Error("Schlange nach Sitzungsende nicht geleert")
	}
	sp.enqueue(3, "c", proto.Languages[0])
	if len(sp.q) != 0 {
		t.Error("nach Sitzungsende eingereiht")
	}
}

func TestMetricsIncludeSpeech(t *testing.T) {
	rec := httptest.NewRecorder()
	handleMetrics(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	body, _ := io.ReadAll(rec.Body)
	for _, name := range []string{"dolmetscher_speech_sentences_total", "dolmetscher_speech_first_audio_seconds_bucket", "dolmetscher_speech_queue_length", "dolmetscher_build_info"} {
		if !strings.Contains(string(body), name) {
			t.Errorf("%s fehlt", name)
		}
	}
}

// Ausschalten, während der Server beim Senden von Audio blockiert: die Sitzung muss bestehen bleiben
// (coder/websocket schließt sonst die ganze Verbindung, wenn der Kontext eines laufenden Write endet).
func TestSpeechOffDuringBlockedWriteKeepsSession(t *testing.T) {
	tts := fakeTTS()
	defer tts.Close()
	tts.chunks, tts.size = 24, 1<<20 // 24 MB: mehr als die Socket-Puffer, Write blockiert
	srv := setupServer(t, tts.URL)
	tc, _ := dial(t, srv, proto.Msg{Speech: &proto.Speech{Enabled: true}})
	tc.audio(100)
	tc.until(func(m proto.Msg) bool { return m.Type == proto.TypeSpeechStart })
	time.Sleep(700 * time.Millisecond) // nicht lesen: der Server hängt im Write
	tc.send(proto.Msg{Type: proto.TypeSpeech, Speech: &proto.Speech{Enabled: false}})
	time.Sleep(300 * time.Millisecond)
	got := tc.until(func(m proto.Msg) bool { return m.Type == proto.TypeSpeechEnd && m.Seq == 1 })
	if end := got[len(got)-1]; !end.Skipped {
		t.Errorf("speech_end: %+v", end)
	}
	if hasSeq(got, proto.TypeTranslation, 2) {
		return // Rest schon während des Wartens übersetzt: Verbindung lebt, genug geprüft
	}
	got = append(got, tc.until(func(m proto.Msg) bool { return m.Type == proto.TypeTranslation && m.Seq == 2 })...)
	tc.send(proto.Msg{Type: proto.TypeStop, Reason: proto.StopBenutzer})
	tc.rest()
}

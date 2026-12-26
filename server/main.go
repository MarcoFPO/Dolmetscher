// dolmetscher-server: nimmt einen Audiostrom (Lautsprecher-Mitschnitt eines Clients) per WebSocket an,
// lässt ihn live von gufo-asr (Nemotron) erkennen, übersetzt jeden Abschnitt mit Qwen4 in die Zielsprache (Vorgabe Deutsch)
// und schickt die Übersetzung über dieselbe Verbindung zurück. Immer nur eine Sitzung gleichzeitig.
package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"dolmetscher/proto"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

type config struct {
	listen    string
	asrURL    string
	asrModel  string
	llmURL    string
	llmModel  string
	logDir    string
	idle      time.Duration
	idlePunct time.Duration
	maxItem   int64
	maxChars  int
	maxSegMs  int64
	context   int
	downloads string

	ttsURL     string
	ttsModel   string
	ttsVoice   string
	ttsQueue   int
	ttsTimeout time.Duration
}

var version = "dev" // beim Bauen gesetzt (-X main.version=…)

var (
	cfg     config
	busy    sync.Mutex
	session atomic.Int64
)

func main() {
	flag.StringVar(&cfg.listen, "listen", ":8090", "Adresse für Clients")
	flag.StringVar(&cfg.asrURL, "asr", "ws://127.0.0.1:8091/v1/realtime?intent=transcription", "Realtime-Endpunkt von gufo-asr")
	flag.StringVar(&cfg.asrModel, "asr-model", "nemotron-asr", "served-model-name des ASR-Dienstes")
	flag.StringVar(&cfg.llmURL, "llm", "http://127.0.0.1:8080/v1/chat/completions", "Chat-Endpunkt von gufo (Qwen4)")
	flag.StringVar(&cfg.llmModel, "llm-model", "qwen4", "Modellname für die Übersetzung")
	flag.StringVar(&cfg.logDir, "log-dir", "/var/lib/dolmetscher/protokolle", "Mitschriften (JSONL je Sitzung); leer = aus")
	flag.DurationVar(&cfg.idle, "idle", 1800*time.Millisecond, "Sprechpause, nach der ein Rest ohne Satzende übersetzt wird")
	flag.DurationVar(&cfg.idlePunct, "idle-punct", 600*time.Millisecond, "Sprechpause, nach der ein Rest mit Satzende übersetzt wird")
	flag.Int64Var(&cfg.maxItem, "max-item-ms", 90000, "ASR-Puffer spätestens nach so viel Audio abschließen (gufo-Grenze 120 s)")
	flag.IntVar(&cfg.maxChars, "max-chars", 300, "Text ohne Satzende spätestens nach so vielen Zeichen übersetzen")
	flag.Int64Var(&cfg.maxSegMs, "max-seg-ms", 8000, "Text ohne Satzende spätestens nach so viel Audio (ms) am letzten Wortende übersetzen; 0 = aus")
	flag.IntVar(&cfg.context, "context", 3, "Anzahl vorheriger Abschnitte als Übersetzungskontext")
	flag.StringVar(&cfg.downloads, "downloads", "/var/lib/dolmetscher/downloads", "Verzeichnis mit Client-Programmen, angeboten unter /download/")
	flag.StringVar(&cfg.ttsURL, "tts", "http://127.0.0.1:8092", "Basis-URL von gufo-tts (Sprachausgabe); leer = aus")
	flag.StringVar(&cfg.ttsModel, "tts-model", "qwen3-tts", "Modellname für die Sprachausgabe")
	flag.StringVar(&cfg.ttsVoice, "tts-voice", "deutsch", "Stimme, wenn der Client keine wählt")
	flag.IntVar(&cfg.ttsQueue, "tts-queue", 6, "höchstens so viele Sätze warten auf die Sprachausgabe, weitere werden übersprungen")
	flag.DurationVar(&cfg.ttsTimeout, "tts-timeout", 60*time.Second, "längste Dauer der Sprachausgabe eines Satzes")
	flag.Parse()
	cfg.ttsURL = strings.TrimRight(cfg.ttsURL, "/")

	http.HandleFunc("/ws", handleWS)
	http.Handle("/download/", http.StripPrefix("/download/", http.FileServer(http.Dir(cfg.downloads))))
	http.HandleFunc("/{$}", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, `<!DOCTYPE html><html lang="de"><meta charset="utf-8"><title>Dolmetscher</title>
<body style="font:16px system-ui;max-width:640px;margin:40px auto;line-height:1.5">
<h1>Dolmetscher</h1><p>Live-Übersetzung der Lautsprecher-Ausgabe, Vorgabe Deutsch; die Zielsprache ist im Client wählbar. Client herunterladen und starten.
Server-Adresse im Client: <code id="h"></code></p>
<script>document.getElementById("h").textContent="ws://"+location.host+"/ws"</script>
<h2>Fenster-Client</h2><p>Eigenes kleines Fenster, Größe frei veränderbar, Schrift mit Strg +/−.</p>
<ul><li><a href="/download/dolmetscher-fenster-windows-amd64.exe">Windows (64 bit)</a></li>
<li><a href="/download/dolmetscher-fenster-linux-amd64">Linux (64 bit)</a> – danach <code>chmod +x</code></li></ul>
<h2>Web-Client</h2><p>Oberfläche im Browser, optional zusätzliche Anzeige im LAN (Tablet, Beamer).</p>
<ul><li><a href="/download/dolmetscher-client-windows-amd64.exe">Windows (64 bit)</a></li>
<li><a href="/download/dolmetscher-client-linux-amd64">Linux (64 bit)</a> – danach <code>chmod +x</code></li></ul>
<p><a href="/download/">alle Dateien</a> · <a href="/health">Status</a> · <a href="/metrics">Kennzahlen</a></p></body></html>`)
	})
	http.HandleFunc("/metrics", handleMetrics)
	http.HandleFunc("/health", func(w http.ResponseWriter, _ *http.Request) {
		state := "frei"
		if !busy.TryLock() {
			state = "belegt"
		} else {
			busy.Unlock()
		}
		fmt.Fprintf(w, "ok %s\n", state)
	})
	slog.Info("dolmetscher-server startet", "version", version, "listen", cfg.listen, "asr", cfg.asrURL, "llm", cfg.llmURL, "tts", cfg.ttsURL)
	if err := http.ListenAndServe(cfg.listen, nil); err != nil {
		slog.Error("server beendet", "err", err)
		os.Exit(1)
	}
}

func handleWS(w http.ResponseWriter, r *http.Request) {
	c, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
	if err != nil {
		return
	}
	defer c.CloseNow()
	c.SetReadLimit(1 << 20)
	ctx := r.Context()

	var hello proto.Msg
	hctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	err = wsjson.Read(hctx, c, &hello)
	cancel()
	if err != nil || hello.Type != proto.TypeHello {
		_ = wsjson.Write(ctx, c, proto.Msg{Type: proto.TypeError, Message: "erste Nachricht muss hello sein"})
		return
	}
	if hello.SampleRate != proto.SampleRate {
		_ = wsjson.Write(ctx, c, proto.Msg{Type: proto.TypeError, Message: fmt.Sprintf("sample_rate muss %d sein", proto.SampleRate)})
		return
	}
	if !busy.TryLock() {
		slog.Info("abgewiesen: belegt", "client", hello.Client, "remote", r.RemoteAddr)
		met.rejected.Add(1)
		_ = wsjson.Write(ctx, c, proto.Msg{Type: proto.TypeBusy, Message: "Es läuft bereits eine Übersetzung eines anderen Clients."})
		c.Close(websocket.StatusTryAgainLater, "belegt")
		return
	}
	defer busy.Unlock()

	id := fmt.Sprintf("%s-%d", time.Now().Format("20060102-150405"), session.Add(1))
	log := slog.With("session", id, "client", hello.Client, "remote", r.RemoteAddr)
	log.Info("sitzung beginnt")
	met.sessions.Add(1)
	s := &sess{id: id, client: hello.Client, c: c, log: log, jobs: make(chan job, 64), wantOriginal: hello.WantOriginal, wantSpeech: hello.Speech, wantLang: hello.TargetLang}
	err = s.run(ctx)
	var disc *disconnectError
	switch {
	case s.stopReason != "":
		log.Info("client hat sitzung beendet", "grund", s.stopReason)
		countLabel(&met.stopMu, met.stops, s.stopReason)
	case errors.As(err, &disc) || (err != nil && isClose(err)):
		log.Info("verbindung ohne stop-signal getrennt", "err", err)
		met.disconnects.Add(1)
	case err != nil:
		log.Warn("sitzung mit fehler beendet", "err", err)
		met.sessionErrors.Add(1)
		_ = wsjson.Write(context.Background(), c, proto.Msg{Type: proto.TypeError, Message: err.Error()})
	}
	log.Info("sitzung endet", "abschnitte", s.seq.Load())
	c.Close(websocket.StatusNormalClosure, "")
}

// disconnectError: die Client-Verbindung endete ohne Stop-Signal (Prozess beendet, Netz weg, ...).
type disconnectError struct{ err error }

func (e *disconnectError) Error() string { return "verbindung getrennt: " + e.err.Error() }
func (e *disconnectError) Unwrap() error { return e.err }

func isClose(err error) bool {
	return websocket.CloseStatus(err) != -1 || errors.Is(err, context.Canceled)
}

type job struct {
	tFlush  time.Time
	audioMs int64
	text    string
	reason  string
	lang    proto.Language // Zielsprache beim Bilden des Abschnitts
}

type sess struct {
	id, client string
	c          *websocket.Conn
	log        *slog.Logger
	jobs       chan job
	seq        atomic.Int64
	sendHook   func(proto.Msg) // nur Tests: statt an die Verbindung senden

	wantOriginal bool          // Client möchte den Originaltext (hello.want_original)
	wantSpeech   *proto.Speech // hello.speech (nil = Client vor Protokoll 3)
	wantLang     string        // hello.target_lang (leer = Vorgabe)
	sp           *speaker      // Sprachausgabe (nil = nicht angefordert oder nicht verfügbar)

	asrMu sync.Mutex // schützt Schreiben auf die ASR-Verbindung
	asr   *websocket.Conn

	mu         sync.Mutex
	lang       proto.Language // Zielsprache für neue Abschnitte
	itemText   string         // alle Zwischentexte seit dem letzten Commit
	flushed    int            // davon bereits zur Übersetzung gegeben (Bytes)
	lastDelta  time.Time      // letzter Zwischentext
	itemAudio  int64          // Audio seit dem letzten Commit (ms)
	audioMark  int64          // Audio-Stand beim letzten Flush (ms)
	committing bool           // Commit gesendet, Endtext steht aus
	speaking   bool
	stopReason string // Grund aus dem Stop-Signal des Clients ("" = keins erhalten)
}

func (s *sess) send(m proto.Msg) {
	if s.sendHook != nil {
		s.sendHook(m)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := wsjson.Write(ctx, s.c, m); err != nil {
		s.log.Debug("senden fehlgeschlagen", "err", err)
	}
}

func (s *sess) asrSend(ctx context.Context, v any) error {
	s.asrMu.Lock()
	defer s.asrMu.Unlock()
	return wsjson.Write(ctx, s.asr, v)
}

func (s *sess) run(parent context.Context) error {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()

	asr, _, err := websocket.Dial(ctx, cfg.asrURL, nil)
	if err != nil {
		return fmt.Errorf("Spracherkennung nicht erreichbar: %w", err)
	}
	defer asr.CloseNow()
	asr.SetReadLimit(1 << 22)
	s.asr = asr
	upd := map[string]any{"type": "session.update", "session": map[string]any{"type": "transcription", "audio": map[string]any{
		"input": map[string]any{
			"format":         map[string]any{"type": "audio/pcm", "rate": proto.SampleRate},
			"transcription":  map[string]any{"model": cfg.asrModel},
			"turn_detection": nil,
		}}}}
	if err := s.asrSend(ctx, upd); err != nil {
		return fmt.Errorf("Spracherkennung: %w", err)
	}
	ready := proto.Msg{Type: proto.TypeReady, Session: s.id}
	if s.wantSpeech != nil {
		s.sp, ready.Speech = newSpeaker(ctx, s, s.wantSpeech)
	}
	s.lang, _ = proto.FindLanguage(proto.Languages, proto.DefaultLang)
	if s.wantLang == "" {
		s.wantLang = proto.DefaultLang
	}
	lang, hint := s.setLang(s.wantLang)
	ready.TargetLang, ready.Languages, ready.Message = lang.Code, proto.Languages, hint
	s.send(ready)

	trDone := make(chan struct{})
	go func() { defer close(trDone); s.translator(ctx) }()
	var wg sync.WaitGroup
	if s.sp != nil {
		wg.Add(1)
		go func() { defer wg.Done(); s.sp.run(ctx) }()
	}
	wg.Add(2)
	asrErr := make(chan error, 1)
	go func() { defer wg.Done(); asrErr <- s.readASR(ctx) }()
	go func() { defer wg.Done(); s.ticker(ctx) }()

	err = s.pump(ctx, asrErr)
	cancel()
	wg.Wait()     // readASR und ticker beendet: niemand schreibt mehr in jobs
	close(s.jobs) // Übersetzer arbeitet die Warteschlange ab und endet
	<-trDone
	return err
}

// pump liest Audio vom Client und leitet es unverändert an die Spracherkennung weiter.
func (s *sess) pump(ctx context.Context, asrErr <-chan error) error {
	// gufo-asr trennt (1009), wenn deutlich mehr als ~10 s Audio auf einmal ankommen: höchstens
	// 1 s Vorlauf weiterreichen, bei mehr als 5 s Vorlauf (z. B. Rückstau nach Netzproblem) verwerfen.
	t0 := time.Now()
	var sentMs, droppedMs int64
	for {
		select {
		case err := <-asrErr:
			return fmt.Errorf("Spracherkennung getrennt: %w", err)
		default:
		}
		typ, data, err := s.c.Read(ctx)
		if err != nil {
			s.finish(5 * time.Second)
			return &disconnectError{err}
		}
		if typ == websocket.MessageText {
			var m proto.Msg
			if json.Unmarshal(data, &m) == nil && m.Type == proto.TypeStop {
				s.stopReason = m.Reason
				if s.stopReason == "" {
					s.stopReason = "ohne_grund" // Client vor Protokoll 2
				}
				s.log.Info("stop-signal empfangen", "grund", s.stopReason)
				s.finish(15 * time.Second)
				return nil
			}
			if json.Unmarshal(data, &m) == nil && m.Type == proto.TypeSpeech && m.Speech != nil && s.sp != nil {
				was := s.sp.on.Load()
				s.sp.set(*m.Speech)
				s.mu.Lock()
				lang := s.lang
				s.mu.Unlock()
				if hint := s.speechHint(lang); hint != "" && !was {
					s.send(proto.Msg{Type: proto.TypeTargetLang, TargetLang: lang.Code, Message: hint})
				}
			}
			if json.Unmarshal(data, &m) == nil && m.Type == proto.TypeTargetLang {
				lang, hint := s.setLang(m.TargetLang)
				s.log.Info("zielsprache", "code", lang.Code)
				s.send(proto.Msg{Type: proto.TypeTargetLang, TargetLang: lang.Code, Message: hint})
			}
			continue
		}
		data = data[:len(data)&^1]
		if len(data) == 0 {
			continue
		}
		dur := int64(len(data)/2) * 1000 / proto.SampleRate
		ahead := sentMs + dur - time.Since(t0).Milliseconds()
		if ahead > 5000 {
			if droppedMs == 0 {
				s.log.Warn("client sendet schneller als echtzeit, audio wird verworfen")
			}
			droppedMs += dur
			met.droppedMs.Add(dur)
			continue
		}
		if ahead > 1000 {
			time.Sleep(time.Duration(ahead-1000) * time.Millisecond)
		}
		if sentMs+dur < time.Since(t0).Milliseconds()-5000 {
			t0 = time.Now().Add(-time.Duration(sentMs) * time.Millisecond) // nach Lücken neu ausrichten
		}
		sentMs += dur
		met.audioMs.Add(dur)
		if err := s.asrSend(ctx, map[string]string{"type": "input_audio_buffer.append", "audio": base64.StdEncoding.EncodeToString(data)}); err != nil {
			return fmt.Errorf("Spracherkennung: %w", err)
		}
		s.mu.Lock()
		s.itemAudio += dur
		s.mu.Unlock()
	}
}

// finish schließt den laufenden Abschnitt ab und wartet, bis alles übersetzt ist (höchstens d).
func (s *sess) finish(d time.Duration) {
	s.mu.Lock()
	need := !s.committing && strings.TrimSpace(s.itemText[s.flushed:]) != ""
	s.mu.Unlock()
	if need {
		s.commit(context.Background(), "ende")
	}
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		s.mu.Lock()
		busy := s.committing
		s.mu.Unlock()
		if !busy && len(s.jobs) == 0 {
			time.Sleep(300 * time.Millisecond) // laufende Übersetzung abschließen lassen
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func (s *sess) commit(ctx context.Context, reason string) {
	s.mu.Lock()
	if s.committing {
		s.mu.Unlock()
		return
	}
	s.committing = true
	s.mu.Unlock()
	s.log.Debug("commit", "grund", reason)
	if err := s.asrSend(ctx, map[string]string{"type": "input_audio_buffer.commit"}); err != nil {
		s.log.Warn("commit fehlgeschlagen", "err", err)
	}
}

// ticker schließt Abschnitte nach Sprechpausen ab und hält den ASR-Puffer klein.
func (s *sess) ticker(ctx context.Context) {
	t := time.NewTicker(100 * time.Millisecond)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		s.mu.Lock()
		idle := time.Since(s.lastDelta)
		rest := strings.TrimSpace(s.itemText[s.flushed:])
		pending := rest != ""
		wait := cfg.idle
		if endsSentence(rest) {
			wait = cfg.idlePunct
		}
		hasText := s.itemText != ""
		audio, committing := s.itemAudio, s.committing
		if s.speaking && idle > cfg.idle {
			s.speaking = false
			s.mu.Unlock()
			f := false
			s.send(proto.Msg{Type: proto.TypeActivity, Speaking: &f})
		} else {
			s.mu.Unlock()
		}
		switch {
		case committing:
		case pending && idle >= wait:
			s.commit(ctx, "pause") // Endtext liefert die Satzzeichen am Schluss
		case hasText && !pending && idle >= cfg.idle && audio >= cfg.maxItem/2:
			s.commit(ctx, "aufräumen")
		case audio >= cfg.maxItem:
			s.commit(ctx, "maximallänge")
		case !hasText && audio >= 10000:
			s.mu.Lock()
			s.itemAudio, s.audioMark = 0, 0
			s.mu.Unlock()
			_ = s.asrSend(ctx, map[string]string{"type": "input_audio_buffer.clear"}) // keine Sprache: verwerfen
		}
	}
}

var sentenceEnd = regexp.MustCompile(`[.!?…。！？]+["'»”)]*\s+`)

// readASR verarbeitet Zwischentexte (Satz für Satz übersetzen) und Endtexte (Rest übersetzen).
func (s *sess) readASR(ctx context.Context) error {
	for {
		typ, raw, err := s.asr.Read(ctx)
		if err != nil {
			if ctx.Err() == nil {
				s.log.Warn("verbindung zur spracherkennung beendet", "err", err)
			}
			return err
		}
		var ev map[string]any
		if typ != websocket.MessageText || json.Unmarshal(raw, &ev) != nil {
			s.log.Warn("unerwartete nachricht der spracherkennung", "typ", typ, "bytes", len(raw), "anfang", string(raw[:min(len(raw), 200)]))
			continue
		}
		switch ev["type"] {
		case "conversation.item.input_audio_transcription.delta":
			d, _ := ev["delta"].(string)
			s.mu.Lock()
			s.itemText += d
			s.lastDelta = time.Now()
			wasSpeaking := s.speaking
			s.speaking = true
			// vollständige Sätze (Satzzeichen + Leerzeichen danach) sofort übersetzen
			rest := s.itemText[s.flushed:]
			if loc := sentenceEnd.FindAllStringIndex(rest, -1); len(loc) > 0 {
				end := loc[len(loc)-1][1]
				s.queue(rest[:end], "satz")
				s.flushed += end
			} else if n := utf8.RuneCountInString(rest); n > cfg.maxChars {
				if i := cutPoint(rest, byteOffset(rest, cfg.maxChars), false); i > 0 {
					s.queue(rest[:i], "lang")
					s.flushed += i
				}
			} else if cfg.maxSegMs > 0 && s.itemAudio-s.audioMark >= cfg.maxSegMs {
				if i := cutPoint(rest, len(rest), true); i > 0 {
					s.queue(rest[:i], "zeit")
					s.flushed += i
				}
			}
			s.mu.Unlock()
			if !wasSpeaking {
				t := true
				s.send(proto.Msg{Type: proto.TypeActivity, Speaking: &t})
			}
		case "conversation.item.input_audio_transcription.completed":
			final, _ := ev["transcript"].(string)
			s.mu.Lock()
			done := s.itemText[:s.flushed]
			var rest string
			if strings.HasPrefix(final, done) {
				rest = final[len(done):]
			} else if r := []rune(final); len([]rune(done)) < len(r) {
				rest = string(r[len([]rune(done)):])
			}
			s.queue(rest, "ende")
			s.itemText, s.flushed, s.itemAudio, s.audioMark, s.committing = "", 0, 0, 0, false
			s.mu.Unlock()
		case "error":
			s.log.Warn("fehler der spracherkennung", "event", ev)
			met.asrErrors.Add(1)
			s.mu.Lock()
			s.committing = false
			s.mu.Unlock()
		}
	}
}

// queue gibt einen Textabschnitt zur Übersetzung (s.mu muss gehalten werden).
func (s *sess) queue(text, reason string) {
	text = strings.TrimSpace(text)
	if !hasLetter(text) {
		return
	}
	countLabel(&met.segMu, met.segments, reason)
	j := job{tFlush: time.Now(), text: text, reason: reason, audioMs: s.itemAudio - s.audioMark, lang: s.lang}
	s.audioMark = s.itemAudio
	select {
	case s.jobs <- j:
		met.queueLen.Add(1)
	default:
		s.log.Warn("übersetzungs-warteschlange voll, abschnitt verworfen")
		met.jobsLost.Add(1)
	}
}

// byteOffset liefert die Byte-Position nach n Zeichen (Runen) von t.
func byteOffset(t string, n int) int {
	for i := range t {
		if n == 0 {
			return i
		}
		n--
	}
	return len(t)
}

// cutPoint sucht in t[:limit] die letzte Wort- oder Teilsatzgrenze und liefert die Länge des
// abzuschneidenden Teils (0 = keine Grenze). Bei Texten ohne Leerzeichen (Chinesisch, Japanisch)
// darf mit whole=true der ganze bisher erkannte Text genommen werden.
func cutPoint(t string, limit int, whole bool) int {
	if i := strings.LastIndexAny(t[:limit], ",;:、， "); i > 0 {
		_, w := utf8.DecodeRuneInString(t[i:])
		return i + w
	}
	if whole && !strings.ContainsRune(strings.TrimSpace(t), ' ') && cjk(t) && utf8.RuneCountInString(t) >= 4 {
		return limit
	}
	return 0
}

// cjk: Text in Schriften ohne Wortzwischenräume (chinesisch, japanisch).
func cjk(t string) bool {
	for _, r := range t {
		if unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana) {
			return true
		}
	}
	return false
}

func endsSentence(t string) bool {
	t = strings.TrimRight(t, "\"'»”)")
	return t != "" && strings.ContainsRune(".!?…。！？", []rune(t)[len([]rune(t))-1])
}

func hasLetter(t string) bool {
	for _, r := range t {
		if unicode.IsLetter(r) {
			return true
		}
	}
	return false
}

func (s *sess) translator(ctx context.Context) {
	var hist []string
	var logf *os.File
	if cfg.logDir != "" {
		if err := os.MkdirAll(cfg.logDir, 0o750); err == nil {
			logf, _ = os.OpenFile(filepath.Join(cfg.logDir, s.id+".jsonl"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o640)
		}
	}
	if logf != nil {
		defer logf.Close()
	}
	for j := range s.jobs {
		met.queueLen.Add(-1)
		tStart := time.Now()
		met.wait.observe(tStart.Sub(j.tFlush))
		var user strings.Builder
		if len(hist) > 0 {
			user.WriteString("Vorheriger Kontext (nicht erneut übersetzen):\n")
			for _, h := range hist {
				user.WriteString(h + "\n")
			}
			user.WriteString("\nZu übersetzender Abschnitt:\n")
		}
		user.WriteString(j.text)
		text, err := translate(context.WithoutCancel(ctx), j.lang, user.String())
		met.llm.observe(time.Since(tStart))
		if err != nil {
			met.translateErrors.Add(1)
			s.log.Warn("übersetzung fehlgeschlagen", "err", err)
			s.send(proto.Msg{Type: proto.TypeError, Message: "Übersetzung fehlgeschlagen: " + err.Error()})
			continue
		}
		seq := int(s.seq.Add(1))
		lat := time.Since(j.tFlush).Milliseconds()
		out := proto.Msg{Type: proto.TypeTranslation, Seq: seq, Text: text, TargetLang: j.lang.Code, LatencyMs: lat, AudioMs: j.audioMs}
		if s.wantOriginal {
			out.Original = j.text
		}
		s.send(out)
		if s.sp != nil {
			s.sp.enqueue(seq, text, j.lang)
		}
		met.latency.observe(time.Since(j.tFlush))
		met.translations.Add(1)
		met.translatedAudioMs.Add(j.audioMs)
		met.charsIn.Add(uint64(len([]rune(j.text))))
		met.charsOut.Add(uint64(len([]rune(text))))
		s.log.Info("übersetzt", "seq", seq, "grund", j.reason, "latency_ms", lat, "audio_ms", j.audioMs, "zeichen", len([]rune(j.text)))
		if logf != nil {
			field := "deutsch" // seit jeher das Feld für deutsche Übersetzungen
			if j.lang.Code != proto.DefaultLang {
				field = "uebersetzung"
			}
			b, _ := json.Marshal(map[string]any{"ts": time.Now().Format(time.RFC3339Nano), "seq": seq, "original": j.text, field: text, "zielsprache": j.lang.Code, "latency_ms": lat, "audio_ms": j.audioMs, "grund": j.reason})
			_, _ = logf.Write(append(b, '\n'))
		}
		hist = append(hist, j.text)
		if len(hist) > cfg.context {
			hist = hist[len(hist)-cfg.context:]
		}
	}
}

var llmClient = &http.Client{Timeout: 60 * time.Second}

func translate(ctx context.Context, lang proto.Language, user string) (string, error) {
	body, _ := json.Marshal(map[string]any{
		"model": cfg.llmModel,
		"messages": []map[string]string{
			{"role": "system", "content": systemPrompt(lang)},
			{"role": "user", "content": user},
		},
		"temperature":      0,
		"max_tokens":       600,
		"reasoning_effort": "none",
	})
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, cfg.llmURL, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	resp, err := llmClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	var out struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
		Error any `json:"error"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return "", err
	}
	if resp.StatusCode != http.StatusOK || len(out.Choices) == 0 {
		return "", fmt.Errorf("HTTP %d: %v", resp.StatusCode, out.Error)
	}
	return strings.TrimSpace(out.Choices[0].Message.Content), nil
}

package main

// Sprachausgabe (Protokoll 3): jede Übersetzung wird zusätzlich von gufo-tts (Qwen3-TTS) gesprochen, sofern es die Sprache kann,
// und als PCM16 24 kHz an den Client gestreamt. Der Text geht vorher unverändert raus; die Sprachausgabe läuft
// je Sitzung in einer eigenen Goroutine hinterher und blockiert die Übersetzung nie.

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"dolmetscher/proto"

	"github.com/coder/websocket"
)

// ttsHTTP hat keinen Gesamt-Timeout: Antworten werden gestreamt; Grenzen setzt der Kontext je Satz.
var ttsHTTP = &http.Client{}

// ttsVoices fragt die Stimmen von gufo-tts ab. "voice-clone" braucht eine Referenzaufnahme und wird ausgelassen.
func ttsVoices(ctx context.Context) ([]string, error) {
	if cfg.ttsURL == "" {
		return nil, errors.New("Sprachausgabe auf dem Server abgeschaltet")
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, cfg.ttsURL+"/v1/audio/voices", nil)
	resp, err := ttsHTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var out struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, err
	}
	var v []string
	for _, d := range out.Data {
		if d.ID != "" && d.ID != "voice-clone" {
			v = append(v, d.ID)
		}
	}
	if len(v) == 0 {
		return nil, errors.New("keine Stimme verfügbar")
	}
	return v, nil
}

type speechJob struct {
	seq    int
	text   string
	lang   proto.Language
	queued time.Time
}

// speaker ist die Sprachausgabe einer Sitzung.
type speaker struct {
	s      *sess
	voices []string
	q      chan speechJob

	on     atomic.Bool
	closed atomic.Bool // Sitzung beendet: nichts mehr annehmen
	mu     sync.Mutex
	voice  string
	stop   context.CancelFunc // bricht den gerade gesprochenen Satz ab
}

// newSpeaker prüft gufo-tts und liefert die Angaben für ready.speech. sp ist nil, wenn es keine Sprachausgabe gibt.
func newSpeaker(ctx context.Context, s *sess, want *proto.Speech) (*speaker, *proto.Speech) {
	voices, err := ttsVoices(ctx)
	if err != nil {
		s.log.Warn("sprachausgabe nicht verfügbar", "err", err)
		met.speechUnavailable.Add(1)
		return nil, &proto.Speech{Available: false}
	}
	def := cfg.ttsVoice
	if !slices.Contains(voices, def) {
		def = voices[0]
	}
	info := &proto.Speech{Available: true, Voices: voices, Default: def}
	sp := &speaker{s: s, voices: voices, q: make(chan speechJob, cfg.ttsQueue), voice: def}
	sp.set(*want)
	return sp, info
}

// set schaltet die Sprachausgabe ein oder aus (hello.speech, Nachricht speech) und wählt die Stimme.
func (sp *speaker) set(w proto.Speech) {
	if w.SampleRate != 0 && w.SampleRate != proto.SampleRate {
		sp.s.log.Warn("sprachausgabe: abtastrate nicht unterstützt", "sample_rate", w.SampleRate)
		w.Enabled = false
	}
	sp.mu.Lock()
	if w.Voice != "" && slices.Contains(sp.voices, w.Voice) {
		sp.voice = w.Voice
	}
	voice := sp.voice
	if !w.Enabled && sp.stop != nil {
		sp.stop() // laufenden Satz abbrechen
	}
	sp.mu.Unlock()
	if was := sp.on.Swap(w.Enabled); was != w.Enabled {
		sp.s.log.Info("sprachausgabe", "an", w.Enabled, "stimme", voice)
		if w.Enabled {
			met.speechSessions.Add(1)
		}
	}
}

// enqueue nimmt einen übersetzten Satz zur Sprachausgabe an. Ist die Warteschlange voll, fällt der Satz weg.
// Sprachen ohne Sprachausgabe werden still übergangen; den Hinweis gibt es einmal beim Umschalten (speechHint).
func (sp *speaker) enqueue(seq int, text string, lang proto.Language) {
	if !lang.Speech || !sp.on.Load() || sp.closed.Load() {
		return
	}
	select {
	case sp.q <- speechJob{seq: seq, text: text, lang: lang, queued: time.Now()}:
		met.speechQueue.Add(1)
	default:
		met.speechSkipped.Add(1)
		sp.s.log.Warn("sprachausgabe überlastet, satz übersprungen", "seq", seq)
		sp.s.send(proto.Msg{Type: proto.TypeSpeechEnd, Seq: seq, Skipped: true, Message: "Sprachausgabe kommt nicht hinterher, Satz übersprungen"})
	}
}

// run spricht die Sätze der Reihe nach, bis die Sitzung endet.
func (sp *speaker) run(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			sp.closed.Store(true)
			for {
				select {
				case <-sp.q:
					met.speechQueue.Add(-1)
				default:
					return
				}
			}
		case j := <-sp.q:
			met.speechQueue.Add(-1)
			if !sp.on.Load() || ctx.Err() != nil {
				continue // inzwischen ausgeschaltet oder Sitzung beendet: still verwerfen
			}
			sp.speak(ctx, j)
		}
	}
}

func (sp *speaker) speak(ctx context.Context, j speechJob) {
	jctx, cancel := context.WithTimeout(ctx, cfg.ttsTimeout)
	defer cancel()
	sp.mu.Lock()
	sp.stop = cancel
	voice := sp.voice
	sp.mu.Unlock()
	defer func() { sp.mu.Lock(); sp.stop = nil; sp.mu.Unlock() }()

	sp.s.send(proto.Msg{Type: proto.TypeSpeechStart, Seq: j.seq, Text: j.text})
	t0 := time.Now()
	bytesOut, err := sp.stream(jctx, j, voice)
	ms := int64(bytesOut/2) * 1000 / proto.SampleRate
	met.speechAudioMs.Add(ms)
	end := proto.Msg{Type: proto.TypeSpeechEnd, Seq: j.seq, AudioMs: ms}
	switch {
	case err == nil:
		met.speechSentences.Add(1)
		met.speechSynth.observe(time.Since(t0))
		sp.s.log.Debug("gesprochen", "seq", j.seq, "audio_ms", ms, "dauer_ms", time.Since(t0).Milliseconds())
	case ctx.Err() != nil:
		return // Sitzung beendet: niemand hört mehr zu
	case !sp.on.Load():
		end.Skipped = true // vom Client ausgeschaltet
	default:
		met.speechErrors.Add(1)
		sp.s.log.Warn("sprachausgabe fehlgeschlagen", "seq", j.seq, "err", err)
		end.Skipped, end.Message = true, "Sprachausgabe fehlgeschlagen: "+err.Error()
	}
	sp.s.send(end)
}

// stream holt den Satz von gufo-tts (SSE, PCM16 24 kHz) und reicht die Stücke sofort als Binärnachrichten weiter.
func (sp *speaker) stream(ctx context.Context, j speechJob, voice string) (int, error) {
	speech := map[string]any{"model": cfg.ttsModel, "input": j.text, "voice": voice,
		"stream_format": "sse", "response_format": "pcm"}
	if j.lang.Code != proto.DefaultLang { // für Deutsch bleibt die Anfrage ohne dieses Feld
		speech["language"] = ttsNames[j.lang.Code]
	}
	body, _ := json.Marshal(speech)
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, cfg.ttsURL+"/v1/audio/speech", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	resp, err := ttsHTTP.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		var e struct {
			Error struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		_ = json.NewDecoder(resp.Body).Decode(&e)
		return 0, fmt.Errorf("HTTP %d %s", resp.StatusCode, e.Error.Message)
	}
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 64*1024), 8<<20)
	n, first := 0, true
	for sc.Scan() {
		line, ok := strings.CutPrefix(sc.Text(), "data:")
		if !ok {
			continue
		}
		var ev struct {
			Type  string `json:"type"`
			Audio string `json:"audio"`
			Delta string `json:"delta"`
			Error any    `json:"error"`
		}
		if json.Unmarshal([]byte(strings.TrimSpace(line)), &ev) != nil {
			continue
		}
		switch ev.Type {
		case "speech.audio.delta":
			b64 := ev.Audio
			if b64 == "" {
				b64 = ev.Delta
			}
			pcm, err := base64.StdEncoding.DecodeString(b64)
			if err != nil {
				return n, fmt.Errorf("audio: %w", err)
			}
			pcm = pcm[:len(pcm)&^1]
			if len(pcm) == 0 {
				continue
			}
			if first {
				met.speechFirst.observe(time.Since(j.queued))
				first = false
			}
			if err := ctx.Err(); err != nil {
				return n, err // abgebrochen: nicht mehr senden
			}
			// Eigener Kontext: coder/websocket schließt die ganze Verbindung, wenn der Kontext eines
			// laufenden Write abgebrochen wird – ein Abbruch des Satzes darf die Sitzung nicht beenden.
			wctx, wcancel := context.WithTimeout(context.Background(), 5*time.Second)
			err = sp.s.c.Write(wctx, websocket.MessageBinary, pcm)
			wcancel()
			if err != nil {
				return n, err
			}
			n += len(pcm)
		case "speech.audio.done":
			return n, nil
		case "error":
			return n, fmt.Errorf("gufo-tts: %v", ev.Error)
		}
	}
	if err := sc.Err(); err != nil {
		return n, err
	}
	return n, errors.New("Antwort ohne Abschluss (speech.audio.done)")
}

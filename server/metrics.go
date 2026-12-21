package main

// Kennzahlen im Prometheus-Textformat unter /metrics (für Zabbix, ohne externe Abhängigkeiten).
// Alle Zähler beginnen beim Dienststart bei 0.

import (
	"fmt"
	"net/http"
	"sort"
	"sync"
	"sync/atomic"
	"time"
)

type histogram struct {
	mu      sync.Mutex
	bounds  []float64 // obere Grenzen in Sekunden
	buckets []uint64  // nicht kumuliert
	sum     float64
	count   uint64
}

func newHistogram(bounds ...float64) *histogram {
	return &histogram{bounds: bounds, buckets: make([]uint64, len(bounds))}
}

func (h *histogram) observe(d time.Duration) {
	v := d.Seconds()
	h.mu.Lock()
	defer h.mu.Unlock()
	for i, b := range h.bounds {
		if v <= b {
			h.buckets[i]++
			break
		}
	}
	h.sum += v
	h.count++
}

func (h *histogram) write(w http.ResponseWriter, name, help string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	fmt.Fprintf(w, "# HELP %s %s\n# TYPE %s histogram\n", name, help, name)
	var cum uint64
	for i, b := range h.bounds {
		cum += h.buckets[i]
		fmt.Fprintf(w, "%s_bucket{le=\"%g\"} %d\n", name, b, cum)
	}
	fmt.Fprintf(w, "%s_bucket{le=\"+Inf\"} %d\n%s_sum %g\n%s_count %d\n", name, h.count, name, h.sum, name, h.count)
}

var met = struct {
	sessions, rejected, sessionErrors       atomic.Uint64
	translations, translateErrors, jobsLost atomic.Uint64
	asrErrors, disconnects                  atomic.Uint64
	stopMu                                  sync.Mutex
	stops                                   map[string]uint64 // sauber beendete Sitzungen je Stop-Grund
	segMu                                   sync.Mutex
	segments                                map[string]uint64 // Abschnitte je Schnittgrund (satz, ende, lang, zeit)
	audioMs, droppedMs, translatedAudioMs   atomic.Int64
	charsIn, charsOut                       atomic.Uint64
	queueLen                                atomic.Int64
	latency, llm, wait                      *histogram

	// Sprachausgabe
	speechSessions, speechSentences, speechErrors atomic.Uint64
	speechSkipped, speechUnavailable              atomic.Uint64
	speechAudioMs, speechQueue                    atomic.Int64
	speechFirst, speechSynth                      *histogram
}{
	// Satzende (Abschnitt fertig erkannt) bis Übersetzung an den Client gesendet
	stops:    map[string]uint64{},
	segments: map[string]uint64{},
	latency:  newHistogram(0.25, 0.5, 0.75, 1, 1.5, 2, 3, 5, 10, 30),
	// reine Dauer der Übersetzungsanfrage an gufo
	llm: newHistogram(0.1, 0.25, 0.5, 0.75, 1, 1.5, 2, 3, 5, 10, 30),
	// Wartezeit des Abschnitts in der Übersetzungs-Warteschlange
	wait: newHistogram(0.05, 0.1, 0.25, 0.5, 1, 2, 5, 10, 30),
	// Satz zur Sprachausgabe übergeben bis erstes Audio an den Client
	speechFirst: newHistogram(0.25, 0.5, 1, 1.5, 2, 3, 5, 10, 30),
	// Dauer der Sprachausgabe eines Satzes (Anfrage bis letztes Audio)
	speechSynth: newHistogram(0.5, 1, 2, 3, 5, 10, 20, 30, 60),
}

func handleMetrics(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	active := 0
	if !busy.TryLock() {
		active = 1
	} else {
		busy.Unlock()
	}
	g := func(name, help string, v any) {
		fmt.Fprintf(w, "# HELP %s %s\n# TYPE %s gauge\n%s %v\n", name, help, name, name, v)
	}
	c := func(name, help string, v any) {
		fmt.Fprintf(w, "# HELP %s %s\n# TYPE %s counter\n%s %v\n", name, help, name, name, v)
	}
	fmt.Fprintf(w, "# HELP dolmetscher_build_info Version des Servers\n# TYPE dolmetscher_build_info gauge\ndolmetscher_build_info{version=%q} 1\n", version)
	g("dolmetscher_session_active", "1, wenn gerade eine Sitzung läuft", active)
	g("dolmetscher_queue_length", "Abschnitte in der Übersetzungs-Warteschlange", met.queueLen.Load())
	c("dolmetscher_sessions_total", "Begonnene Sitzungen", met.sessions.Load())
	c("dolmetscher_sessions_rejected_total", "Abgewiesene Verbindungen (bereits belegt)", met.rejected.Load())
	c("dolmetscher_session_errors_total", "Sitzungen mit Fehler (Spracherkennung o. Ä.; seit 0.1.3 ohne Verbindungsabbrüche)", met.sessionErrors.Load())
	c("dolmetscher_session_disconnects_total", "Sitzungen, deren Verbindung ohne Stop-Signal des Clients endete", met.disconnects.Load())
	labeled(w, "dolmetscher_sessions_stopped_total", "Vom Client mit Stop-Signal beendete Sitzungen je Grund", "grund", &met.stopMu, met.stops)
	labeled(w, "dolmetscher_segments_total", "Übersetzte Abschnitte je Schnittgrund (satz, ende, lang, zeit)", "grund", &met.segMu, met.segments)
	c("dolmetscher_translations_total", "An den Client gesendete Übersetzungen", met.translations.Load())
	c("dolmetscher_translation_errors_total", "Fehlgeschlagene Übersetzungen", met.translateErrors.Load())
	c("dolmetscher_segments_dropped_total", "Verworfene Abschnitte (Warteschlange voll)", met.jobsLost.Load())
	c("dolmetscher_asr_errors_total", "Fehlermeldungen der Spracherkennung", met.asrErrors.Load())
	c("dolmetscher_audio_seconds_total", "Vom Client empfangenes und weitergeleitetes Audio", float64(met.audioMs.Load())/1000)
	c("dolmetscher_audio_dropped_seconds_total", "Verworfenes Audio (Client schneller als Echtzeit)", float64(met.droppedMs.Load())/1000)
	c("dolmetscher_translated_audio_seconds_total", "Audiodauer der übersetzten Abschnitte", float64(met.translatedAudioMs.Load())/1000)
	c("dolmetscher_source_chars_total", "Zeichen der erkannten Originaltexte", met.charsIn.Load())
	c("dolmetscher_translated_chars_total", "Zeichen der deutschen Übersetzungen", met.charsOut.Load())
	met.latency.write(w, "dolmetscher_latency_seconds", "Satzende bis deutscher Text an den Client gesendet")
	met.llm.write(w, "dolmetscher_translate_seconds", "Dauer der Übersetzungsanfrage an gufo")
	met.wait.write(w, "dolmetscher_queue_wait_seconds", "Wartezeit eines Abschnitts in der Übersetzungs-Warteschlange")
	g("dolmetscher_speech_queue_length", "Sätze in der Warteschlange der Sprachausgabe", met.speechQueue.Load())
	c("dolmetscher_speech_sessions_total", "Sitzungen, in denen die Sprachausgabe eingeschaltet wurde", met.speechSessions.Load())
	c("dolmetscher_speech_unavailable_total", "Sitzungen mit gewünschter, aber nicht verfügbarer Sprachausgabe (gufo-tts nicht erreichbar)", met.speechUnavailable.Load())
	c("dolmetscher_speech_sentences_total", "Vollständig gesprochene Sätze", met.speechSentences.Load())
	c("dolmetscher_speech_errors_total", "Fehlgeschlagene Sprachausgaben (gufo-tts)", met.speechErrors.Load())
	c("dolmetscher_speech_skipped_total", "Übersprungene Sätze (Warteschlange der Sprachausgabe voll)", met.speechSkipped.Load())
	c("dolmetscher_speech_audio_seconds_total", "An Clients gesendete Sprachausgabe", float64(met.speechAudioMs.Load())/1000)
	met.speechFirst.write(w, "dolmetscher_speech_first_audio_seconds", "Satz übersetzt bis erstes Audio der Sprachausgabe gesendet")
	met.speechSynth.write(w, "dolmetscher_speech_synth_seconds", "Dauer der Sprachausgabe eines Satzes bei gufo-tts")
}

func countLabel(mu *sync.Mutex, m map[string]uint64, k string) {
	mu.Lock()
	m[k]++
	mu.Unlock()
}

func labeled(w http.ResponseWriter, name, help, label string, mu *sync.Mutex, m map[string]uint64) {
	mu.Lock()
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	fmt.Fprintf(w, "# HELP %s %s\n# TYPE %s counter\n", name, help, name)
	for _, k := range keys {
		fmt.Fprintf(w, "%s{%s=%q} %d\n", name, label, k, m[k])
	}
	mu.Unlock()
}

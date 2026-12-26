package clientcore

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"dolmetscher/proto"
)

// TranscriptConfig steuert die lokale Mitschrift (eine Datei je Sitzung).
type TranscriptConfig struct {
	Enabled  bool   `json:"enabled"`
	Dir      string `json:"dir,omitempty"` // leer = <Konfigordner>/mitschriften
	Text     bool   `json:"text"`          // dolmetscher-….txt
	JSONL    bool   `json:"jsonl"`         // dolmetscher-….jsonl
	Original bool   `json:"original"`      // Originaltext mitschreiben (fordert ihn beim Server an)
}

// DefaultTranscriptConfig: aus, Textformat.
func DefaultTranscriptConfig() TranscriptConfig { return TranscriptConfig{Text: true} }

// TranscriptDir liefert den wirksamen Ordner der Mitschriften.
func (c TranscriptConfig) TranscriptDir(confDir string) string {
	if c.Dir != "" {
		return c.Dir
	}
	return filepath.Join(confDir, "mitschriften")
}

// TranscriptHeader steht am Anfang jeder Mitschrift.
type TranscriptHeader struct {
	Client, Version, Server, Source string
	Start                           time.Time
}

// transcript schreibt eine Sitzung mit. Jeder Satz wird sofort geschrieben und auf die Platte
// gebracht, damit bei einem Absturz nichts verloren geht. Nicht nebenläufig nutzen ohne mu.
type transcript struct {
	mu      sync.Mutex
	txt     *os.File
	jsonl   *os.File
	session string
	lang    string // Sprache der zuletzt geschriebenen Sätze (.txt)
	paths   []string
}

// openTranscript legt die Dateien an. Liefert nil, wenn die Mitschrift aus ist.
func openTranscript(c TranscriptConfig, confDir string, h TranscriptHeader) (*transcript, error) {
	if !c.Enabled || (!c.Text && !c.JSONL) {
		return nil, nil
	}
	dir := c.TranscriptDir(confDir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("Mitschrift: %w", err)
	}
	base := filepath.Join(dir, "dolmetscher-"+h.Start.Format("20060102-150405"))
	t := &transcript{lang: proto.DefaultLang}
	open := func(ext string) (*os.File, error) {
		p := base + ext
		for i := 2; fileExists(p); i++ { // zwei Starts in derselben Sekunde
			p = fmt.Sprintf("%s-%d%s", base, i, ext)
		}
		f, err := os.OpenFile(p, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
		if err == nil {
			t.paths = append(t.paths, p)
		}
		return f, err
	}
	var err error
	if c.Text {
		if t.txt, err = open(".txt"); err != nil {
			return nil, fmt.Errorf("Mitschrift: %w", err)
		}
		head := fmt.Sprintf("# Dolmetscher-Mitschrift · Client %s %s · Server %s · Quelle %s · Beginn %s\n\n",
			h.Client, h.Version, h.Server, h.Source, h.Start.Format("2006-01-02 15:04:05"))
		if err := t.write(t.txt, []byte(head)); err != nil {
			t.close()
			return nil, err
		}
	}
	if c.JSONL {
		if t.jsonl, err = open(".jsonl"); err != nil {
			t.close()
			return nil, fmt.Errorf("Mitschrift: %w", err)
		}
	}
	return t, nil
}

func fileExists(p string) bool { _, err := os.Stat(p); return err == nil }

func (t *transcript) write(f *os.File, b []byte) error {
	if _, err := f.Write(b); err != nil {
		return fmt.Errorf("Mitschrift: %w", err)
	}
	if err := f.Sync(); err != nil {
		return fmt.Errorf("Mitschrift: %w", err)
	}
	return nil
}

// connected vermerkt eine (neue) Verbindung zum Server, z. B. nach einer Wiederverbindung.
func (t *transcript) connected(session string, at time.Time) error {
	if t == nil {
		return nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.session = session
	if t.txt != nil {
		return t.write(t.txt, []byte(fmt.Sprintf("# %s verbunden, Sitzung %s\n", at.Format("15:04:05"), session)))
	}
	return nil
}

// add schreibt eine Übersetzung. In der .txt steht die Zielsprache in einer eigenen Zeile, sobald sie wechselt;
// ohne Angabe ist es Deutsch.
func (t *transcript) add(en Entry, at time.Time) error {
	if t == nil {
		return nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	var errs []error
	if t.txt != nil {
		line := en.Time + "  " + oneLine(en.Text) + "\n"
		if en.Lang != t.lang {
			line = fmt.Sprintf("# %s Zielsprache %s (%s)\n", en.Time, languageName(nil, en.Lang), en.Lang) + line
			t.lang = en.Lang
		}
		if en.Original != "" {
			line += "          [Original] " + oneLine(en.Original) + "\n"
		}
		errs = append(errs, t.write(t.txt, []byte(line)))
	}
	if t.jsonl != nil {
		rec := map[string]any{"ts": at.Format(time.RFC3339Nano), "seq": en.Seq, "text": en.Text,
			"latency_ms": en.LatencyMs, "audio_ms": en.AudioMs, "sitzung": t.session, "zielsprache": en.Lang}
		if en.Original != "" {
			rec["original"] = en.Original
		}
		b, _ := json.Marshal(rec)
		errs = append(errs, t.write(t.jsonl, append(b, '\n')))
	}
	return errors.Join(errs...)
}

func (t *transcript) close() {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, f := range []*os.File{t.txt, t.jsonl} {
		if f != nil {
			_ = f.Close()
		}
	}
	t.txt, t.jsonl = nil, nil
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

// Package proto beschreibt das Protokoll zwischen Dolmetscher-Client und -Server.
//
// Eine WebSocket-Verbindung pro Sitzung (ws://<server>:8090/ws):
//
//	Client -> Server  Text:   Hello (zuerst), Speech (Sprachausgabe ein/aus), Stop (am Ende, mit Grund: benutzer | beenden | signal)
//	Client -> Server  Binär:  Audio, PCM 16 bit little-endian, mono, 24 kHz, beliebige Paketgröße (empfohlen 100 ms)
//	Server -> Client  Text:   Ready | Busy | Error | Activity | Translation | SpeechStart | SpeechEnd
//	Server -> Client  Binär:  Sprachausgabe (ab Version 3), PCM 16 bit little-endian, mono, 24 kHz,
//	                          immer zwischen SpeechStart und SpeechEnd desselben Satzes
//
// Sprachausgabe (Version 3): hello.speech.enabled schaltet sie ein; ready.speech meldet, ob der Server sie anbietet
// und welche Stimmen es gibt. Clients ohne hello.speech bekommen kein Audio (abwärtskompatibel zu Version 2).
package proto

const (
	Version    = 3 // 2: Stop mit Grund (reason); 3: Sprachausgabe
	SampleRate = 24000
)

// Gründe im Stop-Signal des Clients. Ohne Stop getrennte Verbindungen erkennt der Server als Abbruch.
const (
	StopBenutzer = "benutzer" // Übertragung in der Oberfläche gestoppt
	StopBeenden  = "beenden"  // Client über die Oberfläche beendet
	StopSignal   = "signal"   // Client-Prozess durch Strg+C, SIGTERM oder SIGHUP beendet
)

// Nachrichtentypen.
const (
	TypeHello       = "hello"
	TypeStop        = "stop"
	TypeReady       = "ready"
	TypeBusy        = "busy"
	TypeError       = "error"
	TypeActivity    = "activity"
	TypeTranslation = "translation"
	TypeSpeech      = "speech"       // Client -> Server: Sprachausgabe während der Sitzung ein-/ausschalten
	TypeSpeechStart = "speech_start" // Server -> Client: Audio zu Satz seq folgt
	TypeSpeechEnd   = "speech_end"   // Server -> Client: Audio zu Satz seq vollständig (oder abgebrochen)
)

// Speech beschreibt die Sprachausgabe in hello und speech (Client) bzw. ready (Server).
type Speech struct {
	// Client: hello, speech
	Enabled    bool   `json:"enabled"`
	Voice      string `json:"voice,omitempty"`       // leer = Vorgabe des Servers
	SampleRate int    `json:"sample_rate,omitempty"` // nur SampleRate (24000) wird unterstützt

	// Server: ready
	Available bool     `json:"available,omitempty"`
	Voices    []string `json:"voices,omitempty"`
	Default   string   `json:"default,omitempty"` // Stimme, wenn der Client keine wählt
}

// Msg ist die gemeinsame Hülle aller Text-Nachrichten.
type Msg struct {
	Type string `json:"type"`

	// hello
	Client       string `json:"client,omitempty"`
	Version      int    `json:"version,omitempty"`
	SampleRate   int    `json:"sample_rate,omitempty"`
	WantOriginal bool   `json:"want_original,omitempty"` // Originaltext in translation mitschicken

	// hello, speech (Client) und ready (Server): Sprachausgabe
	Speech *Speech `json:"speech,omitempty"`

	// ready / busy / error
	Session string `json:"session,omitempty"`
	Message string `json:"message,omitempty"`

	// stop: Grund (StopBenutzer, StopBeenden, StopSignal)
	Reason string `json:"reason,omitempty"`

	// activity: true = es wird gerade gesprochen
	Speaking *bool `json:"speaking,omitempty"`

	// translation, speech_start (seq, text), speech_end (seq, audio_ms, message bei Abbruch/Fehler)
	Seq       int    `json:"seq,omitempty"`
	Text      string `json:"text,omitempty"`
	Original  string `json:"original,omitempty"`   // erkannter Originaltext, nur bei hello.want_original
	LatencyMs int64  `json:"latency_ms,omitempty"` // Satzende (Commit) bis Übersetzung fertig
	AudioMs   int64  `json:"audio_ms,omitempty"`   // Länge des übersetzten Abschnitts bzw. (speech_end) der Sprachausgabe
	Skipped   bool   `json:"skipped,omitempty"`    // speech_end: Satz nicht oder nicht vollständig gesprochen
}

package main

// Zielsprachen: feste Liste. Vom Client kommt nur ein Code, in Prompt und Sprachausgabe gelangen
// ausschließlich Werte aus dieser Liste.

import (
	"strings"

	"dolmetscher/proto"
)

type language struct {
	code string // ISO 639-1
	name string // deutscher Anzeigename; der Prompt leitet daraus „ins …e“ und „die …e Übersetzung“ ab
	tts  string // Wert für "language" bei gufo-tts; leer = keine Sprachausgabe
}

// languages: zuerst die Vorgabe Deutsch und die übrigen Sprachen von Qwen3-TTS (laut Modellbeschreibung,
// https://github.com/QwenLM/Qwen3-TTS), danach Sprachen nur als Text. Bei nicht unterstützten Sprachen antwortet
// gufo-tts mit HTTP 200 und leerem Körper, deshalb wird es dafür gar nicht erst gefragt.
var languages = []language{
	{"de", "Deutsch", "german"},
	{"en", "Englisch", "english"},
	{"fr", "Französisch", "french"},
	{"es", "Spanisch", "spanish"},
	{"it", "Italienisch", "italian"},
	{"pt", "Portugiesisch", "portuguese"},
	{"ru", "Russisch", "russian"},
	{"zh", "Chinesisch", "chinese"},
	{"ja", "Japanisch", "japanese"},
	{"ko", "Koreanisch", "korean"},

	{"nl", "Niederländisch", ""},
	{"pl", "Polnisch", ""},
	{"cs", "Tschechisch", ""},
	{"da", "Dänisch", ""},
	{"sv", "Schwedisch", ""},
	{"hu", "Ungarisch", ""},
	{"ro", "Rumänisch", ""},
	{"el", "Griechisch", ""},
	{"uk", "Ukrainisch", ""},
	{"tr", "Türkisch", ""},
}

func findLanguage(code string) (language, bool) {
	for _, l := range languages {
		if l.code == code {
			return l, true
		}
	}
	return language{}, false
}

// languageList liefert die Angaben für ready.languages.
func languageList() []proto.Language {
	out := make([]proto.Language, len(languages))
	for i, l := range languages {
		out[i] = proto.Language{Code: l.code, Name: l.name, Speech: l.tts != ""}
	}
	return out
}

// systemPrompt liefert den Übersetzungsauftrag für die Zielsprache.
func systemPrompt(l language) string {
	adj := strings.ToLower(l.name) + "e"
	return "Du bist ein Simultandolmetscher. Übersetze den Abschnitt aus einer laufenden Audio-Transkription ins " + l.name + "e. " +
		"Die Transkription kann Erkennungsfehler enthalten und mitten im Satz beginnen oder enden – übersetze sinngemäß und natürlich. " +
		"Gib ausschließlich die " + adj + " Übersetzung des Abschnitts aus, ohne Erklärungen, Anführungszeichen oder Kommentare. " +
		"Ist der Abschnitt bereits " + l.name + ", gib ihn sprachlich bereinigt aus."
}

// setLang wählt die Zielsprache für alle ab jetzt gebildeten Abschnitte und liefert die wirksame Sprache
// samt Hinweis für den Client (leer = keiner). Bei unbekanntem Code bleibt die bisherige Sprache.
func (s *sess) setLang(code string) (language, string) {
	l, ok := findLanguage(code)
	s.mu.Lock()
	if ok {
		s.lang = l
	}
	l = s.lang
	s.mu.Unlock()
	if !ok {
		s.log.Warn("unbekannte zielsprache", "code", code[:min(len(code), 20)], "bleibt", l.code)
		return l, "Unbekannte Zielsprache, es bleibt bei " + l.name + "."
	}
	return l, s.speechHint(l)
}

// speechHint: Hinweis, wenn die eingeschaltete Sprachausgabe die Sprache nicht kann.
func (s *sess) speechHint(l language) string {
	if l.tts != "" || s.sp == nil || !s.sp.on.Load() {
		return ""
	}
	return "Für " + l.name + " gibt es keine Sprachausgabe, die Übersetzung kommt nur als Text."
}

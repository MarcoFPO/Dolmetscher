package main

// Zielsprachen: Vom Client kommt nur ein Code, in Prompt und Sprachausgabe gelangen ausschließlich Werte aus
// proto.Languages und ttsNames.

import (
	"strings"

	"dolmetscher/proto"
)

// ttsNames: Wert für "language" bei gufo-tts zu jeder Sprache mit Sprachausgabe (proto.Language.Speech). Bei nicht
// unterstützten Sprachen antwortet gufo-tts mit HTTP 200 und leerem Körper, deshalb wird es dafür gar nicht erst gefragt.
var ttsNames = map[string]string{
	"de": "german", "en": "english", "fr": "french", "es": "spanish", "it": "italian",
	"pt": "portuguese", "ru": "russian", "zh": "chinese", "ja": "japanese", "ko": "korean",
}

// systemPrompt liefert den Übersetzungsauftrag für die Zielsprache.
func systemPrompt(l proto.Language) string {
	adj := strings.ToLower(l.Name) + "e"
	return "Du bist ein Simultandolmetscher. Übersetze den Abschnitt aus einer laufenden Audio-Transkription ins " + l.Name + "e. " +
		"Die Transkription kann Erkennungsfehler enthalten und mitten im Satz beginnen oder enden – übersetze sinngemäß und natürlich. " +
		"Gib ausschließlich die " + adj + " Übersetzung des Abschnitts aus, ohne Erklärungen, Anführungszeichen oder Kommentare. " +
		"Ist der Abschnitt bereits " + l.Name + ", gib ihn sprachlich bereinigt aus."
}

// setLang wählt die Zielsprache für alle ab jetzt gebildeten Abschnitte und liefert die wirksame Sprache
// samt Hinweis für den Client (leer = keiner). Bei unbekanntem Code bleibt die bisherige Sprache.
func (s *sess) setLang(code string) (proto.Language, string) {
	l, ok := proto.FindLanguage(proto.Languages, code)
	s.mu.Lock()
	if ok {
		s.lang = l
	}
	l = s.lang
	s.mu.Unlock()
	if !ok {
		s.log.Warn("unbekannte zielsprache", "code", code[:min(len(code), 20)], "bleibt", l.Code)
		return l, "Unbekannte Zielsprache, es bleibt bei " + l.Name + "."
	}
	return l, s.speechHint(l)
}

// speechHint: Hinweis, wenn die eingeschaltete Sprachausgabe die Sprache nicht kann.
func (s *sess) speechHint(l proto.Language) string {
	if l.Speech || s.sp == nil || !s.sp.on.Load() {
		return ""
	}
	return "Für " + l.Name + " gibt es keine Sprachausgabe, die Übersetzung kommt nur als Text."
}

package proto

// Language ist eine wählbare Zielsprache (ready.languages).
type Language struct {
	Code   string `json:"code"`   // ISO 639-1
	Name   string `json:"name"`   // deutscher Anzeigename; der Server leitet daraus auch den Prompt ab („ins …e“)
	Speech bool   `json:"speech"` // Sprachausgabe möglich, sofern ready.speech.available; sonst nur Text
}

// Languages sind die Zielsprachen des Servers. Der Client zeigt diese Liste, bis er die des Servers aus ready kennt.
// Zuerst die Vorgabe Deutsch und die übrigen Sprachen von Qwen3-TTS (laut Modellbeschreibung,
// https://github.com/QwenLM/Qwen3-TTS), danach Sprachen nur als Text.
var Languages = []Language{
	{"de", "Deutsch", true},
	{"en", "Englisch", true},
	{"fr", "Französisch", true},
	{"es", "Spanisch", true},
	{"it", "Italienisch", true},
	{"pt", "Portugiesisch", true},
	{"ru", "Russisch", true},
	{"zh", "Chinesisch", true},
	{"ja", "Japanisch", true},
	{"ko", "Koreanisch", true},

	{"nl", "Niederländisch", false},
	{"pl", "Polnisch", false},
	{"cs", "Tschechisch", false},
	{"da", "Dänisch", false},
	{"sv", "Schwedisch", false},
	{"hu", "Ungarisch", false},
	{"ro", "Rumänisch", false},
	{"el", "Griechisch", false},
	{"uk", "Ukrainisch", false},
	{"tr", "Türkisch", false},
}

// FindLanguage sucht eine Sprache in list.
func FindLanguage(list []Language, code string) (Language, bool) {
	for _, l := range list {
		if l.Code == code {
			return l, true
		}
	}
	return Language{}, false
}

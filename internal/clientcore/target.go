package clientcore

// Zielsprache der Übersetzung: gewählt in config.json, im hello angefordert, während der Sitzung umschaltbar.
// Server ohne ready.languages können nur Deutsch; der Wunsch bleibt dann gespeichert, wird aber nicht gesendet.

import (
	"context"
	"fmt"
	"log"
	"time"

	"dolmetscher/proto"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

// TargetState ist der Zustand der Zielsprache für die Oberflächen.
type TargetState struct {
	Languages  []proto.Language `json:"languages"`      // Auswahl: eigene Liste, während einer Verbindung die des Servers
	Wanted     string           `json:"wanted"`         // gewählter Code; kann in Languages fehlen
	WantedName string           `json:"wanted_name"`    // Anzeigename dazu
	Active     string           `json:"active"`         // vom Server bestätigter Code, leer = nicht verbunden
	Hint       string           `json:"hint,omitempty"` // Hinweis zur gewählten Sprache; steht auch in State.Notice
}

// Name ist der Anzeigename der Sprache, in der übersetzt wird bzw. nach dem Verbinden übersetzt werden soll.
func (t TargetState) Name() string {
	if l, ok := proto.FindLanguage(t.Languages, t.Active); ok {
		return l.Name
	}
	return t.WantedName
}

// languageName liefert den Anzeigenamen, für unbekannte Codes den Code.
func languageName(list []proto.Language, code string) string {
	if l, ok := proto.FindLanguage(list, code); ok {
		return l.Name
	}
	if l, ok := proto.FindLanguage(proto.Languages, code); ok {
		return l.Name
	}
	return code
}

// updateTarget ändert mit set (unter der Sperre) den Zustand der Zielsprache und leitet den Hinweis daraus ab. So
// verschwindet er von selbst, sobald er nicht mehr zutrifft.
func (e *Engine) updateTarget(set func(t *TargetState)) {
	e.updateNotice(func() {
		t := &e.st.Target
		set(t)
		t.WantedName = languageName(t.Languages, t.Wanted)
		t.Hint = ""
		switch {
		case t.Active == "":
		case e.onlyGerman:
			if t.Wanted != proto.DefaultLang {
				t.Hint = "Der Server ist älter und kann nur Deutsch. " + t.WantedName + " bleibt für neuere Server gespeichert."
			}
		case t.Active != t.Wanted || e.speechOn: // abgelehnte Sprache, oder es fehlt die eingeschaltete Sprachausgabe
			t.Hint = e.targetMsg
		}
		e.publishLocked(EvTarget, t.clone())
	})
}

func (t TargetState) clone() TargetState {
	t.Languages = append([]proto.Language(nil), t.Languages...)
	return t
}

// setSpeechOn merkt sich, ob der Server sprechen soll: Nur dann ist sein Hinweis auf fehlende Sprachausgabe von Belang.
func (e *Engine) setSpeechOn(on bool) { e.updateTarget(func(*TargetState) { e.speechOn = on }) }

func (e *Engine) wantedLang() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.st.Target.Wanted
}

func (e *Engine) setWantedLang(code string) {
	e.updateTarget(func(t *TargetState) { t.Wanted, e.targetMsg = code, "" })
}

// targetBegin übernimmt die Angaben aus ready. Hat SetTargetLang seit dem hello (sent) etwas geändert, gilt das Neue.
// Wie targetFinish nur mit gesperrtem spMu aufrufen.
func (e *Engine) targetBegin(ctx context.Context, conn *websocket.Conn, sent string, ready proto.Msg) {
	e.updateTarget(func(t *TargetState) {
		t.Active, e.targetMsg = ready.TargetLang, ready.Message
		if e.onlyGerman = len(ready.Languages) == 0; e.onlyGerman {
			t.Active = proto.DefaultLang
			t.Languages = []proto.Language{{Code: proto.DefaultLang, Name: languageName(nil, proto.DefaultLang), Speech: true}}
		} else {
			t.Languages = ready.Languages
		}
	})
	if code := e.wantedLang(); code != sent {
		e.sendTarget(ctx, conn, code)
	}
}

// targetFinish: Ohne Verbindung ist nichts mehr bestätigt. Die kurze Liste eines alten Servers gilt nur für ihn.
func (e *Engine) targetFinish() {
	e.updateTarget(func(t *TargetState) {
		t.Active, e.targetMsg = "", ""
		if e.onlyGerman {
			t.Languages, e.onlyGerman = proto.Languages, false
		}
	})
}

// sendTarget schaltet den Server um; alte Server kennen die Nachricht nicht und bekommen sie nicht.
func (e *Engine) sendTarget(ctx context.Context, conn *websocket.Conn, code string) {
	e.mu.Lock()
	skip := e.onlyGerman
	e.mu.Unlock()
	if skip {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if err := wsjson.Write(ctx, conn, proto.Msg{Type: proto.TypeTargetLang, TargetLang: code}); err != nil {
		log.Printf("Zielsprache umschalten: %v", err)
	}
}

// targetConfirmed verarbeitet die Bestätigung bzw. den Hinweis des Servers.
func (e *Engine) targetConfirmed(m proto.Msg) {
	e.updateTarget(func(t *TargetState) { t.Active, e.targetMsg = m.TargetLang, m.Message })
}

// SetTargetLang wählt die Zielsprache und speichert sie. Während einer Sitzung gilt sie ab dem nächsten Abschnitt.
func (e *Engine) SetTargetLang(code string) error {
	e.spMu.Lock()
	defer e.spMu.Unlock()
	c := e.Config()
	e.mu.Lock()
	_, ok := proto.FindLanguage(e.st.Target.Languages, code)
	conn := e.conn
	e.mu.Unlock()
	if _, own := proto.FindLanguage(proto.Languages, code); !ok && !own {
		return fmt.Errorf("unbekannte Zielsprache %q", code)
	}
	c.TargetLang = code
	err := e.SetConfig(c)
	e.setWantedLang(code)
	if conn != nil {
		e.sendTarget(context.Background(), conn, code)
	}
	return err
}

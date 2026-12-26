package main

import (
	"image/color"
	"math"
	"strings"

	"dolmetscher/internal/audio"
	"dolmetscher/internal/clientcore"
	"dolmetscher/proto"
)

// Grenzen und Vorgaben der Schriftgröße (sp).
const (
	minFont     = 12
	maxFont     = 72
	defaultFont = 22
)

// clampFont begrenzt eine Schriftgröße auf den erlaubten Bereich.
func clampFont(s float32) float32 {
	if s <= 0 {
		return defaultFont
	}
	return float32(math.Max(minFont, math.Min(maxFont, float64(s))))
}

// fitFont leitet die Schriftgröße aus der Fensterbreite (dp) ab: etwa 36 Zeichen je Zeile.
func fitFont(widthDp float32) float32 {
	return clampFont(widthDp / 20)
}

// statusColor liefert die Farbe des Status-Kennzeichens.
func statusColor(status string) color.NRGBA {
	switch status {
	case "läuft":
		return color.NRGBA{R: 0x1f, G: 0x9d, B: 0x55, A: 0xff}
	case "verbinde", "getrennt":
		return color.NRGBA{R: 0xc9, G: 0x8a, B: 0x00, A: 0xff}
	case "fehler":
		return color.NRGBA{R: 0xd2, G: 0x3f, B: 0x3f, A: 0xff}
	}
	return color.NRGBA{R: 0x68, G: 0x73, B: 0x85, A: 0xff}
}

// levelFraction rechnet dBFS (-60…0) in einen Balkenanteil 0…1 um.
func levelFraction(db float64) float32 {
	return float32(math.Max(0, math.Min(1, (db+60)/60)))
}

// shorten kürzt einen Text für die Statuszeile.
func shorten(s string, n int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) <= n {
		return string(r)
	}
	return string(r[:n-1]) + "…"
}

// selectedDevice wählt das gespeicherte Gerät oder den Vorschlag der Liste.
func selectedDevice(st clientcore.State) string {
	for _, d := range st.Devices {
		if d.ID == st.Config.Device {
			return d.ID
		}
	}
	for _, d := range st.Devices {
		if d.Default {
			return d.ID
		}
	}
	if len(st.Devices) > 0 {
		return st.Devices[0].ID
	}
	return ""
}

// choice ist ein Eintrag einer Auswahl; key ist der Schlüssel des Bedienelements (siehe enumKey).
type choice struct{ key, label string }

// outputChoices liefert die Ausgabegeräte zur Auswahl. Ein gewähltes, aber nicht vorhandenes Gerät bleibt sichtbar.
func outputChoices(devs []audio.Device, selected string) []choice {
	out := []choice{{enumKey(""), "Standardgerät"}}
	for _, d := range devs {
		label := d.Name
		if d.Default {
			out[0].label += ": " + d.Name
			label += " (Standard)"
		}
		out = append(out, choice{d.ID, label})
	}
	if clientcore.OutputMissing(selected, devs) {
		out = append(out, choice{selected, "gespeichertes Gerät nicht vorhanden"})
	}
	return out
}

// outputLabel beschriftet den Knopf der Sprachausgabe in der Kopfzeile; warn = gesperrt oder Gerät fehlt.
func outputLabel(st clientcore.State, narrow bool) (label string, warn bool) {
	sp := st.Config.Speech
	missing := clientcore.OutputMissing(sp.Device, st.OutputDevices)
	warn = st.Speech.Blocked != "" || missing
	if narrow {
		return "♪", warn
	}
	name := "Standard"
	for _, d := range st.OutputDevices {
		if d.ID == sp.Device {
			name = d.Name
		}
	}
	switch {
	case missing:
		name = "Gerät fehlt"
	case !sp.Enabled:
		name = "aus"
	}
	return "♪ " + shorten(name, 14), warn
}

// targetLabel beschriftet den Knopf der Zielsprache in der Kopfzeile; warn = es gibt einen Hinweis dazu.
func targetLabel(t clientcore.TargetState, narrow bool) (label string, warn bool) {
	if narrow {
		return strings.ToUpper(shorten(t.Wanted, 3)), t.Hint != ""
	}
	return "→ " + shorten(t.WantedName, 14), t.Hint != ""
}

// targetChoices liefert die Zielsprachen zur Auswahl. Eine gewählte, die der Server nicht kennt, bleibt sichtbar.
func targetChoices(t clientcore.TargetState) []choice {
	var out []choice
	for _, l := range t.Languages {
		label := l.Name
		if !l.Speech {
			label += " (nur Text)"
		}
		out = append(out, choice{l.Code, label})
	}
	if _, ok := proto.FindLanguage(t.Languages, t.Wanted); !ok {
		out = append(out, choice{t.Wanted, t.WantedName + " (kann der Server nicht)"})
	}
	return out
}

// targetInfo erklärt den Zustand bei der Auswahl der Zielsprache.
func targetInfo(t clientcore.TargetState) string {
	if t.Hint != "" {
		return t.Hint
	}
	return "Zielsprache, gilt ab dem nächsten Satz. „Nur Text“: wird nicht vorgelesen."
}

// speechInfo erklärt den Zustand der Sprachausgabe bei der Geräteauswahl.
func speechInfo(st clientcore.State) string {
	switch {
	case st.Speech.Blocked != "":
		return st.Speech.Blocked
	case clientcore.OutputMissing(st.Config.Speech.Device, st.OutputDevices):
		return clientcore.OutputMissingNotice
	case st.Speech.Active && st.Target.Hint != "":
		return st.Target.Hint
	case st.Speech.OwnExcluded:
		return "Aufgenommen werden alle Ausgabegeräte ohne die eigene Sprachausgabe; dasselbe Gerät ist erlaubt."
	case st.Speech.Active:
		return "Sprachausgabe läuft."
	case st.Running && st.Config.Speech.Enabled && !st.Speech.Available:
		return "Der Server bietet gerade keine Sprachausgabe an."
	}
	return "Nicht dasselbe Gerät wie die Quelle wählen (z. B. Kopfhörer), sonst wird die Ausgabe wieder übersetzt."
}

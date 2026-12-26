package main

import (
	"image/color"
	"math"
	"strings"

	"dolmetscher/internal/clientcore"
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

// speechInfo erklärt den Zustand der Sprachausgabe in den Einstellungen.
func speechInfo(st clientcore.State) string {
	switch {
	case st.Speech.Blocked != "":
		return st.Speech.Blocked
	case st.Speech.OwnExcluded:
		return "Aufgenommen werden alle Ausgabegeräte ohne die eigene Sprachausgabe; dasselbe Gerät ist erlaubt."
	case st.Speech.Active:
		return "Sprachausgabe läuft."
	case st.Running && st.Config.Speech.Enabled && !st.Speech.Available:
		return "Der Server bietet gerade keine Sprachausgabe an."
	case len(st.Speech.Voices) == 0:
		return "Stimmen zeigt der Server nach dem Verbinden an. Nicht dasselbe Gerät wie die Quelle wählen (z. B. Kopfhörer)."
	}
	return "Nicht dasselbe Gerät wie die Quelle wählen (z. B. Kopfhörer), sonst wird die Ausgabe wieder übersetzt."
}

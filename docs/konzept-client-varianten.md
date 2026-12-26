# Konzept: zwei Client-Varianten, Mitschrift und Sprachausgabe

Konzept vom 2026-12-21 · Status: **umgesetzt** (Meilensteine v0.2.0 bis v0.4.0, enthalten in v0.5.0, der ersten öffentlichen Version)

Der Text beschreibt die Planung. „Heute“, „neu“ und „Ausgangslage“ meinen den Stand 0.1.3 vor der Umsetzung.
Die getroffenen Entscheidungen stehen in Abschnitt 11, wichtige Abweichungen sind mit **Umgesetzt** vermerkt.
Den aktuellen Stand beschreibt die [README](../README.md). Den Stand zu Abschnitt 7 (Rückkopplung) verfolgt
[Issue #1](https://github.com/MarcoFPO/Dolmetscher/issues/1).

## 1. Ziel

| # | Anforderung | Kurz |
|---|---|---|
| A | **Web-Client**: Der übersetzte Text wird in einer HTML-Oberfläche angezeigt | wie heute (0.1.3), wird erweitert |
| B | **Fenster-Client (Fat-Client)**: ein kleines eigenes Fenster, frei skalierbar, zeigt den Text | neu |
| C | **Mitschrift**: den Text lokal als Log-Datei speichern | neu, in A und B |
| D | **Sprachausgabe**: den deutschen Text als Audio über ein **wählbares Ausgabegerät** ausgeben | neu, in A und B |

Unverändert gilt: eine WebSocket-Verbindung je Client, eine Sitzung gleichzeitig, Eingangssprache beliebig, Ausgabe Deutsch
(später erweitert: Die Zielsprache ist wählbar, Vorgabe Deutsch, siehe README).

## 2. Ausgangslage (geprüft am 2026-12-21)

- `client/` ist ein einziges `package main`. Aufnahme, Sitzung (Wiederverbindung, Stop-Signal), Zustand und
  HTTP-Oberfläche liegen dort zusammen (`main.go` 465 Zeilen, `audio.go` 259 Zeilen).
- Audio läuft über `github.com/gen2brain/malgo` v0.11.28 (miniaudio, cgo). Windows wird mit Zig als C-Cross-Compiler gebaut.
- Der Server schickt heute nur Text an den Client. Die Richtung Server → Client **binär** wird nicht genutzt und ist damit frei für Audio.
- gufo 0.44.0 auf dem KI-Server hat `gufo serve tts` (Qwen3-TTS 12Hz 1.7B, `POST /v1/audio/speech`,
  WebSocket `/v1/audio/speech/stream`, Option `--npu`). **Das TTS-Modell ist nicht installiert.** Unter
  `/var/lib/gufo/models` liegen nur `nemotron-3.5-asr`, `qwen3-asr` und `qwen4-35b-a3b-q4`.
- Der KI-Server hat 60 GB RAM. Davon sind 46 GB belegt, verfügbar sind etwa 13 GB (Momentaufnahme `free -g`).
- Die NPU ist für den Betrieb gesperrt (Host-Hänger, amd/xdna-driver#1605, siehe Projekt KI-Server). TTS käme also nur **auf die GPU**.
- miniaudio (`miniaudio.h` in malgo) kennt `loopbackProcessExclude` für WASAPI. malgos `WasapiDeviceConfig` reicht das Feld **nicht**
  durch (geprüft in `device_config.go`). Wichtig für Abschnitt 7.

## 3. Zielarchitektur

```
                        ┌──────────────────────── clientcore (Go, ohne UI) ───────────────────────┐
 Lautsprecher-Mitschnitt│ Aufnahme ──► Sitzung (WS, Wiederverbindung, Stop) ──► Ereignisse ──┬──►  │
                        │                    ▲      │ Text            │ Sprach-Audio      │      │
                        │                    │      ▼                 ▼                   │      │
                        │                    │  Mitschrift (Datei)  Wiedergabe (Gerät)    │      │
                        └────────────────────┼──────────────────────────────────────────────┼─────┘
                                             │ Befehle                         Ereignisse   │
                              ┌──────────────┴────────┐                   ┌──────────────┴──────┐
                              │ A: dolmetscher-client │                   │ B: dolmetscher-     │
                              │ HTTP + HTML (Browser) │                   │    fenster (Gio)    │
                              └───────────────────────┘                   └─────────────────────┘
```

### 3.1 Paketaufteilung

| Pfad | Inhalt |
|---|---|
| `proto/` | Protokoll, wird auf **Version 3** erweitert (Abschnitt 6) |
| `internal/clientcore/` | `Engine`: Start/Stop, Geräte (Ein- **und** Ausgabe), Zustand, Ereignis-Abo, Konfiguration, Mitschrift, Wiedergabe. Keine UI. |
| `internal/clientcore/audio*.go` | Aufnahme (heute `client/audio.go`) und neu die Wiedergabe. **Umgesetzt** als eigenes Paket `internal/audio/`. |
| `cmd/dolmetscher-client/` | **Variante A**: heutiger Web-Client, nur noch eine dünne Schicht über `Engine`. Der Binärname bleibt, damit Autostart und Downloads weiter funktionieren. |
| `cmd/dolmetscher-fenster/` | **Variante B**: natives Fenster |
| `server/` | Sprachausgabe je Sitzung (Abschnitt 6) |

Schnittstelle des Kerns (Skizze):

```go
type Engine interface {
    Start(cfg Config) error
    Stop(reason string)                    // proto.StopBenutzer | StopBeenden | StopSignal
    State() State                          // Status, Einträge, Pegel, Geräte …
    Subscribe() (<-chan Event, func())     // status, translation, speaking, level, speech
    InputDevices() ([]Device, error)
    OutputDevices() ([]Device, error)      // neu, für die Sprachausgabe
    SaveConfig(cfg Config) error
}
```

Beide Varianten haben denselben Funktionsumfang und unterscheiden sich nur in der Darstellung. Die Konfiguration
(`config.json`) ist **gemeinsam**. Beide Varianten belegen dieselbe Instanzsperre, damit nicht zwei Clients gleichzeitig mitschneiden.

## 4. Variante A – Web-Client (HTML)

- Der heutige Client bleibt erhalten (`http://127.0.0.1:8765/`, Browser öffnet automatisch).
- Neue Einstellungen in der Oberfläche: Mitschrift an/aus, Ordner, Format · Sprachausgabe an/aus, Ausgabegerät, Lautstärke, Stimme.
- Optional: eine **reine Anzeigeseite** `/anzeige` (nur Text, große Schrift, ohne Bedienelemente).
  Mit `-listen 0.0.0.0:8765` könnten Tablet oder Beamer im LAN mitlesen. Start und Stop bleiben dann trotzdem nur unter `127.0.0.1` erreichbar.
  **Umgesetzt** mit eigener Adresse statt über `-listen`: `-view-listen 0.0.0.0:8766` bietet nur die Anzeige an, ohne Bedienung und ohne Originaltext.

## 5. Variante B – Fenster-Client

**Toolkit-Empfehlung: Gio (`gioui.org`)**. Vor der Festlegung klärt ein Spike die offenen Punkte.
**Umgesetzt** mit Gio.

| Option | Pro | Contra |
|---|---|---|
| **Gio** (empfohlen) | reines Go mit eigener Darstellung, kleine Binärdatei, keine Laufzeit-Abhängigkeit unter Windows | weniger fertige Widgets; Linux-Build braucht X11/Wayland/EGL-Entwicklungspakete (im Spike prüfen) |
| Fyne | viele fertige Widgets, Dialoge | cgo + OpenGL auch unter Windows; Cross-Build mit Zig ungeprüft |
| Wails (WebView) | verwendet `index.html` weiter | braucht WebView2 bzw. webkit2gtk, im Grunde wieder HTML statt Fat-Client |

Funktionen:
- Fenster **frei skalierbar**. Die Schriftgröße ist einstellbar (Strg + Mausrad, Strg +/−) und optional an die Fensterbreite gekoppelt.
- Kompakte Ansicht: nur die letzten N Sätze, scrollt automatisch mit. Beim Hochscrollen hält die Ansicht an und springt per Knopf wieder ans Ende.
- Kopfzeile ein-/ausblendbar: Status, Pegel, Sprech-Anzeige, Start/Stop. Die Einstellungen liegen in einem eigenen Dialog (Quelle, Server, Mitschrift, Sprachausgabe).
- Optional „immer im Vordergrund“. Ob Gio das unter Windows, X11 und Wayland kann, ist **ungeprüft** und wird im Spike geklärt.
  **Umgesetzt** für Windows; unter Linux gibt es die Einstellung nicht.
- Fensterposition und -größe werden in `config.json` gespeichert. **Umgesetzt** nur für die Größe, eine Fensterposition kennt Gio nicht.
- Windows ohne Konsolenfenster (`-H=windowsgui`, wie heute).

## 6. Sprachausgabe (D)

### 6.1 Wo wird synthetisiert? (Empfehlung: Server)

**Umgesetzt** auf dem Server mit gufo-tts (Qwen3-TTS). Der Vergleich von damals:

| | Server (gufo `serve tts`, Qwen3-TTS) – empfohlen | Client lokal (Windows SAPI / Linux piper, espeak-ng) |
|---|---|---|
| Qualität | gleiche Stimme auf allen Clients, neuronale TTS | je Betriebssystem verschieden, espeak klingt deutlich künstlich |
| Aufwand Client | nur Wiedergabe | zwei TTS-Anbindungen, zusätzliche Pakete und Stimmen auf jedem Rechner |
| Last | GPU des KI-Servers, gleichzeitig mit Qwen4 und Nemotron | lokale CPU |
| Netz | +48 KB/s (PCM16, 24 kHz, mono) während der Ausgabe | keins |
| Offen | deutsche Stimme, Latenz, Speicherbedarf, GPU-Konkurrenz → **Spike** | Qualität der SAPI-Stimmen, piper-Verteilung |

### 6.2 Ablauf bei Synthese auf dem Server

```
Übersetzer (Satz n fertig) ──► Text an Client (wie heute)
                          └──► gufo-tts (127.0.0.1:8092, neuer Dienst im Projekt KI-Server)
                                 └──► Audio-Stücke ──► Client: speech_start n · binär PCM … · speech_end n
```

- Der Text geht **sofort** raus, die Sprachausgabe läuft hinterher. Die Anzeige wird also nicht langsamer.
- TTS läuft je Sitzung in einer eigenen Goroutine mit Warteschlange, damit die Übersetzung nicht blockiert.
- Gibt es auf der Sprachausgabe-Seite einen Fehler, wird nur ein Hinweis geschickt. Die Sitzung läuft weiter.

### 6.3 Protokoll Version 3 (abwärtskompatibel)

| Richtung | Nachricht | neu |
|---|---|---|
| C → S | `hello` | `version: 3`, `speech: {"enabled": true, "voice": "…", "sample_rate": 24000}` |
| S → C | `ready` | `speech: {"available": true/false, "voices": […]}` |
| S → C | `speech_start` | `seq` (gehört zu `translation.seq`), `text` |
| S → C | **binär** | PCM16 mono, Abtastrate aus `hello.speech` |
| S → C | `speech_end` | `seq`, `audio_ms` |
| C → S | `speech` | Sprachausgabe während der Sitzung ein-/ausschalten |

Clients mit Protokoll 2 senden kein `speech` und bekommen kein Audio. Für sie ändert sich nichts.

### 6.4 Wiedergabe im Client

- Das Ausgabegerät ist aus `OutputDevices()` wählbar (malgo `Playback`). Standard ist **nicht** das Gerät, das mitgeschnitten wird (Abschnitt 7).
- Ein Puffer von etwa 200 ms fängt Netzschwankungen ab. Lautstärke im Client einstellbar.
- **Rückstau-Regel**: Die Live-Ausgabe darf nicht immer weiter zurückfallen. Ist mehr als `max-rueckstand` (Vorschlag 15 s)
  in der Schlange, werden die ältesten noch nicht begonnenen Sätze übersprungen und in der Anzeige markiert. Diese Grenze wird im Spike gemessen und dann festgelegt.
  **Umgesetzt** mit 15 s im Client. Zusätzlich warten auf dem Server höchstens 6 Sätze (`-tts-queue`), weitere werden übersprungen.

## 7. Rückkopplung (wichtigster Fallstrick)

Der Client schneidet die **Lautsprecher-Ausgabe** mit. Gibt er die deutsche Sprachausgabe auf **demselben** Gerät aus, wird
sie wieder aufgenommen, erkannt und erneut „übersetzt“. Das ergibt Doppelungen bis hin zur Endlosschleife.

| Maßnahme | Plattform | Bewertung |
|---|---|---|
| 1. Ausgabegerät ≠ Aufnahmegerät (z. B. Headset), Warnung bzw. Sperre in der Oberfläche | alle | **Pflicht**, einfach |
| 2. WASAPI-Prozess-Loopback mit Ausschluss des eigenen Prozesses (`loopbackProcessExclude`) | Windows ab Build 20348 | sauberste Lösung, als experimentelle Einstellung umgesetzt (siehe unten), **noch nicht auf echter Windows-Hardware getestet** |
| 3. Aufnahme stummschalten, solange die Ausgabe läuft | alle | Notlösung, verliert Originalton |
| 4. Server verwirft erkannten Text, der der gerade gesprochenen Ausgabe gleicht | Server | Zusatz, unscharf |

Empfehlung: 1 sofort, 2 für Windows im Meilenstein Sprachausgabe, 3 und 4 nur, wenn 1 und 2 nicht reichen.
Unter Linux gibt es mit `module-null-sink` bzw. einem eigenen PipeWire-Sink ebenfalls eine saubere Trennung. Dafür kommt eine Anleitung in `docs/client-lubuntu.md`.

**Umsetzung von Maßnahme 2** (Einstellung „Eigene Sprachausgabe nicht aufnehmen“, Standard aus):

- **Eigener cgo-Aufruf statt malgo-Patch** (`internal/audio/loopback_windows.c`). Die Felder in malgo durchzureichen genügt nicht:
  miniaudio 0.11 öffnet Geräte im Desktop-Build über `IMMDeviceEnumerator::GetDevice()`. Das virtuelle Gerät
  `VAD\Process_Loopback` ist aber nur über `ActivateAudioInterfaceAsync()` erreichbar. Laut
  [miniaudio #484](https://github.com/mackron/miniaudio/issues/484) wird das erst in 0.12 behoben, nicht mehr in 0.11.x.
- **Windows-Version:** Microsoft nennt [Build 20348](https://learn.microsoft.com/en-us/windows/win32/api/audioclientactivationparams/ns-audioclientactivationparams-audioclient_process_loopback_params)
  (Windows Server 2022, bei Arbeitsplatzrechnern also Windows 11). OBS Studio bietet die Funktion ab Build 19041 (Windows 10 2004) an,
  weil sie dort zu funktionieren scheint. Der Client prüft keine Versionsnummer, sondern ob die Aufnahme startet.
- **Umfang:** Die Aufnahme hängt an keinem Gerät, sie enthält den Ton **aller** Ausgabegeräte ohne den eigenen Prozess und seine
  Kindprozesse. Ein Wechsel des Standardgeräts erfordert daher kein Umschalten.
- **Gerätewahl:** nur mit dem Standardgerät als Quelle. Ist ein anderes Gerät gewählt, wird genau dieses normal aufgenommen,
  mit Hinweis und Sperre.
- **Sperre:** Sie richtet sich nach der laufenden Aufnahme, nicht nach der gespeicherten Einstellung. Startet die Aufnahme nicht,
  folgt der normale Mitschnitt mit Hinweis und Sperre. Bricht sie ab, zeigt der Client einen Hinweis und
  öffnet sie nur in derselben Art neu.
- **Format:** `GetMixFormat()` und `GetBufferSize()` liefern in diesem Modus nichts Brauchbares. Der Client gibt PCM16 mono 24 kHz vor,
  Windows wandelt um (`AUTOCONVERTPCM`).

## 8. Mitschrift (C)

- Gilt für beide Varianten. Liegt im Kern, nicht in der Oberfläche.
- Einstellungen: an/aus (Standard aus), Ordner (Standard `<Konfigordner>/mitschriften/`), Format **Text**, **JSONL** oder beides.
- Eine Datei je Sitzung: `dolmetscher-YYYYMMDD-HHMMSS.txt` bzw. `.jsonl`.
  - Text: Kopfzeile (Client-Version, Server, Quelle, Sitzungs-ID, Start), danach `HH:MM:SS  <deutscher Text>`
  - JSONL: `{"ts","seq","text","latency_ms","audio_ms","sitzung"}`
- Jeder Satz wird **sofort** angehängt (append + flush), damit bei einem Absturz nichts verloren geht. Bei Wiederverbindung geht es in derselben Datei weiter.
- Schreibfehler (Platte voll, Ordner fehlt) zeigt der Client als Hinweis an. Die Übersetzung läuft trotzdem weiter.
- Es gibt keine automatische Löschung. „Mitschriften-Ordner öffnen“ gibt es in beiden Oberflächen.
- Soll der Originaltext auch in die lokale Mitschrift? Dann schickt der Server bei Protokoll 3 optional `original` mit.
  Heute steht er nur in der Mitschrift auf dem Server. **Umgesetzt** als Einstellung „mit Originaltext“ (Standard aus);
  der Client fordert ihn mit `hello.want_original` an.

## 9. Bauen, Ausliefern, Monitoring

- `build.sh` baut 6 Dateien: Server, Web-Client Linux/Windows, Fenster-Client Linux/Windows, `SHA256SUMS`.
- Die Version kommt aus dem Git-Tag (`git describe`). `deploy/install.sh` hat die Version heute fest eingetragen (`0.1.3`). Das fällt weg.
- **GitHub Actions**: `go vet`, `go test` mit Coverage-Bericht (Ziel ≥ 80 % für `internal/clientcore` und Server-Logik) und Build-Matrix bei jedem PR.
  Bei Tag `v*` wird ein **GitHub Release** mit den Binärdateien erstellt.
- Ausgerollt wird weiter lokal mit `deploy/install.sh`, weil GitHub-Runner den KI-Server im internen Netz nicht erreichen.
- Download-Seite des Servers: vier Client-Dateien mit kurzer Erklärung „Browser“ bzw. „Fenster“.
- Neue Metriken: `dolmetscher_speech_total`, `_speech_errors_total`, `_speech_seconds` (Histogramm, Satz → erstes Audio),
  `_speech_audio_seconds_total`, `_speech_sessions_active`. Die Zabbix-Items kommen ins Template des KI-Servers (separates Projekt).
  **Umgesetzt** teils unter anderen Namen, z. B. `_speech_sentences_total` und `_speech_first_audio_seconds`; vollständige Liste in der [README](../README.md).

## 10. Meilensteine

| Meilenstein | Inhalt | Ergebnis |
|---|---|---|
| **v0.2.0 – Kern & Mitschrift** | `clientcore` herauslösen, Mitschrift, Web-Client-Einstellungen, CI und Releases | A + C |
| **v0.3.0 – Fenster-Client** | Spike Gio, Fenster-Client | B |
| **v0.4.0 – Sprachausgabe** | Spike Qwen3-TTS, gufo-tts-Dienst, Protokoll 3, Wiedergabe, Rückkopplungsschutz, Metriken | D |

Sprachausgabe kommt zuletzt, weil sie am KI-Server hängt (Modell, GPU-Last) und den größten Klärungsbedarf hat.

## 11. Entscheidungen

Die fünf Punkte waren beim Schreiben des Konzepts offen und sind mit der Umsetzung entschieden:

| # | Frage | Entscheidung | Beleg |
|---|---|---|---|
| 1 | GUI-Toolkit Fenster-Client | Gio | `cmd/dolmetscher-fenster/`, `go.mod` |
| 2 | Ort der Sprachsynthese | Server (gufo-tts) | `server/speech.go` |
| 3 | Anzeigeseite `/anzeige` fürs LAN in Variante A | ja, über `-view-listen` | `cmd/dolmetscher-client/main.go` |
| 4 | Originaltext in die lokale Mitschrift | ja, wählbar, Standard aus | `internal/clientcore/transcript.go` |
| 5 | Rückstau-Grenze der Sprachausgabe | 15 s | `SpeechMaxBacklog` in `internal/clientcore/speech.go` |

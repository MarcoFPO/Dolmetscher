# Dolmetscher – Live-Übersetzung der Lautsprecher-Ausgabe

Übersetzt wird ins Deutsche (Vorgabe) oder in eine von 19 weiteren Zielsprachen, siehe [Zielsprache](#zielsprache).

```
Windows/Linux-Client                         KI-Server (GPU, gufo)   
 Lautsprecher-Mitschnitt ──WebSocket────────► dolmetscher.service (:8090)
  (WASAPI-Loopback /      Audio PCM16 24 kHz    ├─► gufo-asr (Nemotron 3.5 ASR, 127.0.0.1:8091, live)
   Pulse-/PipeWire-        ◄── Übersetzung      └─► gufo (Qwen4, :8080) → Zielsprache
   Monitor)
 Oberfläche im Browser (http://127.0.0.1:8765)
```

- **Eine** Verbindung je Client: Audio hin, übersetzter Text zurück (Protokoll: `proto/proto.go`).
- Immer nur **eine** Sitzung gleichzeitig; ein weiterer Client bekommt „belegt“ und versucht es später erneut.
- Sitzungsende (seit 0.1.3, Protokoll 2): Der Client sendet `{"type":"stop","reason":…}` mit `benutzer` (Stop-Knopf),
  `beenden` (Beenden-Knopf) oder `signal` (Strg+C, SIGTERM, SIGHUP). Der Server übersetzt den Rest und protokolliert
  „client hat sitzung beendet grund=…“. Endet die Verbindung ohne Stop (Absturz, `kill -9`, Netz weg), gilt das als
  Verbindungsabbruch, nicht als Fehler. Clients bis 0.1.2 senden kein Stop-Signal, das bei ihnen auch nie ankam.
- Sprache wird automatisch erkannt (Nemotron: 40 Sprachen). Der Originaltext landet in der Mitschrift auf dem Server
  (`/var/lib/dolmetscher/protokolle/<sitzung>.jsonl`). An den Client geht er nur auf Anforderung (`hello.want_original`, siehe Mitschrift).

## Abschnittsbildung (Server)
Die Spracherkennung liefert live Zwischentexte mit Satzzeichen, die nachträglich nicht mehr geändert werden.
- Jeder vollständige Satz (Satzzeichen + Leerzeichen danach) geht **sofort** zur Übersetzung.
- Sprechpause: Rest mit Satzende nach 0,6 s (`-idle-punct`), ohne Satzende nach 1,8 s (`-idle`) → ASR-Commit, Endtext, Rest übersetzen.
- Ohne Satzzeichen spätestens nach 8 s Audio am letzten Wortende (`-max-seg-ms`, Schnittgrund `zeit`; Chinesisch/Japanisch
  ohne Leerzeichen als Ganzes) oder nach 300 Zeichen Text (`-max-chars`, Schnittgrund `lang`; bis 0.1.2 Bytes, dadurch griff
  die Grenze bei Kyrillisch schon nach 150, bei Chinesisch nach 100 Zeichen). Anlass: schnelle russische Rede ohne Satzzeichen
  brauchte bis 17 s bis zum ersten Text (Test 2026-12-19).
- ASR-Puffer spätestens nach 90 s Audio (`-max-item-ms`, gufo-Grenze 120 s).
- Kein erkannter Text für 10 s: ASR-Puffer verwerfen (Stille/Musik).
- Übersetzung mit den letzten 3 Abschnitten als Kontext (`-context`), Qwen4 mit `reasoning_effort: none`.
- Schutz: gufo-asr trennt (WebSocket 1009), wenn mehr als ~10 s Audio auf einmal kommen. Der Server reicht höchstens 1 s Vorlauf weiter und verwirft Rückstau über 5 s.

Ein **fester Pegel** als Sprach-Erkennung funktioniert nicht: leise Quellen (getestet: FLEURS fr, RMS < 80) fallen durch.

## Aufbau des Codes
| Pfad | Inhalt |
|---|---|
| `proto/` | Protokoll zwischen Client und Server |
| `server/` | `dolmetscher-server` (KI-Server) |
| `internal/clientcore/` | gemeinsamer Client-Kern: Sitzung, Wiederverbindung, Zustand, Ereignisse, Konfiguration, Instanzsperre (127.0.0.1:8764) |
| `internal/audio/` | Aufnahme (miniaudio/malgo), Gerätelisten, WAV-Testquelle, Pegel |
| `cmd/dolmetscher-client/` | Variante A: Web-Client (lokale HTML-Oberfläche) |
| `cmd/dolmetscher-fenster/` | Variante B: Fenster-Client (eigenes Fenster, [Gio](https://gioui.org)) |

Konzept und Planung: [docs/konzept-client-varianten.md](docs/konzept-client-varianten.md). Offene Punkte: [GitHub-Issues](https://github.com/MarcoFPO/Dolmetscher/issues).

## Bauen, installieren
```sh
./build.sh                 # build/: dolmetscher-server, dolmetscher-{client,fenster}-linux-amd64, -windows-amd64.exe, SHA256SUMS
deploy/install.sh          # baut, kopiert Server + Clients auf den KI-Server, startet dolmetscher.service
```
Windows wird mit Zig (`~/.local/zig/…`, Variable `ZIG`) als C-Cross-Compiler für cgo (miniaudio/malgo, Gio) gebaut.
Zum Bauen des Fenster-Clients unter Linux (Debian/Ubuntu): `libwayland-dev libx11-xcb-dev libxkbcommon-x11-dev
libgles2-mesa-dev libegl1-mesa-dev libffi-dev libxcursor-dev libvulkan-dev`.

Clients zum Herunterladen: `http://<server>:8090/` (Startseite) bzw. `/download/`. Die Server-Adresse steht nicht im Quelltext:
`build.sh` baut sie aus `deploy/local.env` (Vorlage `deploy/local.env.example`, nicht versioniert) als Vorgabe in die Clients ein.
Ohne diese Datei – etwa in den GitHub-Releases – fragen die Clients beim ersten Start nach der Adresse (`ws://<server>:8090/ws`).

## Client
Zwei Varianten mit demselben Kern, derselben Konfiguration und derselben Mitschrift. Es läuft immer nur ein Client
gleichzeitig (Sperre auf 127.0.0.1:8764).

**Fenster-Client** (`dolmetscher-fenster-…`): eigenes, frei skalierbares Fenster (ab 220×110).
- Schriftgröße: Strg + / Strg − / Strg 0 oder A−/A+; wahlweise „folgt der Fensterbreite“. Kopfzeile ein/aus mit F2.
- Läuft automatisch mit; nach dem Hochscrollen bringt „↓ ans Ende“ zurück.
- ♪ in der Kopfzeile (oder F3) öffnet die Auswahl des Ausgabegeräts mit Ein/Aus fürs Vorlesen. Der Knopf zeigt das Gerät
  und wird gelb, wenn die Ausgabe gesperrt ist oder das Gerät fehlt. In schmalen Fenstern bleibt nur ♪; Pegel und A−/A+
  entfallen dort.
- Der Sprachknopf links daneben (oder F4) öffnet die Auswahl der Zielsprache. Er zeigt die Sprache, in schmalen Fenstern
  ihren Code (`DE`), und wird gelb, wenn es einen Hinweis dazu gibt.
- ⚙ Einstellungen: Server, Quelle, Mitschrift, Fenster; unter Windows auch „immer im Vordergrund“.
- Größe und Schrift werden beim Schließen in `config.json` gespeichert (Abschnitt `window`). Die Fensterposition
  speichert Gio nicht, die legt das Betriebssystem fest.
- Optionen: `-server ws://…/ws`, `-start`, `-file test.wav`.
- Linux braucht zur Laufzeit `libegl1 libwayland-client0 libwayland-cursor0 libwayland-egl1 libxkbcommon-x11-0 libx11-xcb1 libxcursor1`
  (auf Desktop-Systemen meist schon da). Geprüft unter X11; Wayland unterstützt Gio ebenfalls, dort noch nicht getestet.

**Sprachausgabe** (beide Varianten, seit 0.4.0): Ausgabegerät und Vorlesen stehen direkt in der Oberfläche (Web-Client:
„Ausgabe“ neben „Quelle“, Fenster-Client: ♪), Lautstärke und Stimme in den Einstellungen. Jede Änderung wirkt sofort, auch
während der Übersetzung. Ist das gespeicherte Gerät nicht mehr vorhanden, bleibt es als fehlend sichtbar, und der Client
gibt nichts aus, statt auf ein anderes Gerät zu wechseln; nach dem Anschließen mit ↻ neu einlesen. Puffer 200 ms. Liegt die Ansage mehr als 15 s
zurück, werden die ältesten noch nicht begonnenen Sätze übersprungen und als „nicht vorgelesen“ markiert. **Schutz vor
Rückkopplung:** Ist das Ausgabegerät das mitgeschnittene Gerät (auch über „Standardgerät“) oder lässt es sich nicht
eindeutig bestimmen, sperrt der Client die Sprachausgabe. Abhilfe sind Kopfhörer oder ein virtuelles Quellgerät
(Linux: [docs/client-lubuntu.md, Abschnitt 6](docs/client-lubuntu.md)).

**Eigene Sprachausgabe nicht aufnehmen** (nur Windows, experimentell, Standard aus, **noch nicht auf echter Windows-Hardware
getestet**): Der Client nimmt dann alles auf, was Windows ausgibt, außer seinem eigenen Ton. Aufnahme und Sprachausgabe
dürfen so dasselbe Gerät benutzen. Gilt ab dem nächsten Start der Übersetzung.
- Aufgenommen werden **alle** Ausgabegeräte, nicht nur das Standardgerät. Deshalb geht es nur mit dem Standardgerät als
  Quelle; bei einem anderen gewählten Gerät bleibt es bei dessen normaler Aufnahme, mit Hinweis und Sperre.
- Microsoft nennt als Voraussetzung Build 20348, praktisch also Windows 11. Startet die Aufnahme nicht, nimmt der Client
  normal auf, zeigt einen Hinweis, und die Sperre bleibt aktiv.
- Die Sperre entfällt erst, wenn die Aufnahme so läuft. Vor dem Start kann sie deshalb noch angezeigt werden.
- Windows lässt auch den Ton von Kindprozessen weg. Beim Web-Client kann das den Browser treffen, den er selbst geöffnet hat
  (ungeprüft). Abhilfe: den Browser vorher öffnen oder den Client mit `-no-browser` starten.

<a id="zielsprache"></a>**Zielsprache** (beide Varianten): Auswahl in der Kopfzeile, auch während der Übersetzung; sie gilt ab dem nächsten Satz
und wird gespeichert (`target_lang` in `config.json`, Vorgabe `de`). „(nur Text)“ heißt: Diese Sprache wird nicht vorgelesen.
Ist „vorlesen“ dabei eingeschaltet, erscheint ein Hinweis. Ein älterer Server kann nur Deutsch; der Client weist dann darauf
hin und behält die gewählte Sprache für später.

Schrift im Fenster-Client: Lateinische Sprachen, Griechisch und Kyrillisch bringt er selbst mit. Für Chinesisch, Japanisch und
Koreanisch braucht er eine passende Systemschrift, sonst erscheinen Kästchen. Unter Linux reicht `fonts-noto-cjk` (damit
geprüft). Unter Windows durchsucht er die installierten Schriften; das ist dort noch nicht getestet. Im Web-Client wählt der
Browser die Schrift, auch er braucht dafür eine auf dem System.

**Web-Client** (`dolmetscher-client-…`):
- Windows: `dolmetscher-client-windows-amd64.exe` starten (kein Konsolenfenster). Quelle = „Lautsprecher: …“ (WASAPI-Loopback).
- Linux: `chmod +x dolmetscher-client-linux-amd64 && ./dolmetscher-client-linux-amd64`. Schritt-für-Schritt-Anleitung für Lubuntu: [docs/client-lubuntu.md](docs/client-lubuntu.md). Quelle = „Monitor of …“
  (PulseAudio oder PipeWire mit pipewire-pulse; reines ALSA hat keinen Monitor).
- Die Oberfläche öffnet sich im Standardbrowser (`http://127.0.0.1:8765/`); ein zweiter Start öffnet nur die laufende Instanz.
- Optionen: `-server ws://…/ws`, `-listen`, `-no-browser`, `-start`, `-file test.wav` (WAV in Echtzeit statt Lautsprecher, zum Testen),
  `-view-listen 0.0.0.0:8766` (reine Anzeige zum Mitlesen im LAN, z. B. Tablet oder Beamer; nur lesen, ohne Originaltext).
- Einstellungen (⚙) in der Oberfläche: Mitschrift, Originaltext; `/anzeige` ist die reine Anzeige auch lokal.
- Einstellungen und Log: `%AppData%\dolmetscher\` bzw. `~/.config/dolmetscher/` (`config.json`, `client.log`).
- **Mitschrift** (seit 0.2.0, Standard aus): eine Datei je Sitzung `dolmetscher-JJJJMMTT-HHMMSS.txt` und/oder `.jsonl`
  im Ordner `mitschriften/` des Konfigordners (oder frei wählbar). Jeder Satz wird sofort geschrieben. Optional mit
  Originaltext: dann fordert der Client ihn beim Server an (`hello.want_original`, Antwort im Feld `original`).
  Die Zielsprache steht in der `.jsonl` je Satz als Code im Feld `zielsprache`, in der `.txt` in einer eigenen Zeile
  (`# HH:MM:SS Zielsprache Englisch (en)`), sobald sie wechselt; ohne diese Zeile ist es Deutsch.

## Server-Dienste auf dem KI-Server
| Dienst | Port | Konfiguration |
|---|---|---|
| `dolmetscher.service` (User `dolmetscher`) | 8090 | `/etc/default/dolmetscher` (`dolmetscher-server -h`) |
| `gufo-asr.service` (User `gufo`) | 127.0.0.1:8091 | `/etc/default/gufo-asr` |
| `gufo.service` | 8080 | `/etc/default/gufo` (`--sessions 3`) |
| `gufo-tts.service` (User `gufo`, Qwen3-TTS) | 127.0.0.1:8092 | `/etc/default/gufo-tts` (Stimmen `deutsch`, `deutsch2`; Einrichtung im Projekt KI-Server) |

**Sprachausgabe (Protokoll 3, seit 0.4.0):** Fordert ein Client sie an (`hello.speech`), spricht der Server jede
Übersetzung zusätzlich mit gufo-tts, sofern es die Zielsprache kann. Das Audio geht als PCM16 mono 24 kHz in Binärnachrichten zwischen `speech_start`
und `speech_end` (gleiche `seq` wie die `translation`). Der Text geht vorher unverändert raus, die Sprachausgabe läuft
je Sitzung in einer eigenen Warteschlange hinterher (`-tts-queue 6`, weitere Sätze werden übersprungen und mit
`speech_end.skipped` gemeldet). Ist gufo-tts nicht erreichbar, meldet `ready.speech.available=false`; die Übersetzung
läuft trotzdem. Die Nachricht `speech` schaltet die Sprachausgabe während der Sitzung um. Optionen: `-tts` (leer = aus),
`-tts-model`, `-tts-voice`, `-tts-queue`, `-tts-timeout`. Clients mit Protokoll 2 bekommen kein Audio.

**Zielsprache (Protokoll 3, optionale Felder):** Der Client wählt sie mit `hello.target_lang` (ISO 639-1, ohne Angabe `de`).
`ready` meldet die wirksame Sprache (`target_lang`) und die Auswahl (`languages` mit `code`, `name`, `speech`); fehlt
`languages`, kann der Server nur Deutsch.
- Umschalten während der Sitzung: `{"type":"target_lang","target_lang":"en"}`. Der Server bestätigt mit derselben Nachricht
  und der wirksamen Sprache. Das gilt ab dem nächsten Abschnitt; bereits gebildete Abschnitte behalten ihre Sprache, auch
  bei der Sprachausgabe. Maßgeblich ist `translation.target_lang`. Der Übersetzungskontext bleibt erhalten.
- Unbekannter Code: Die bisherige Sprache bleibt (in `hello`: Deutsch), der Hinweis steht in `message`.
- Text und Sprachausgabe: `de en fr es it pt ru zh ja ko` ([Sprachen von Qwen3-TTS](https://github.com/QwenLM/Qwen3-TTS)).
  Nur Text: `nl pl cs da sv hu ro el uk tr`. Ist die Sprachausgabe dabei eingeschaltet, kommt je Umschaltung ein Hinweis in
  `message`, auch in `ready` und beim späteren Einschalten der Sprachausgabe.
- Mitschrift auf dem Server: `zielsprache` enthält den Code. Die Übersetzung steht bei Deutsch wie bisher im Feld `deutsch`,
  bei allen anderen Sprachen in `uebersetzung`.

Endpunkte: `/ws` (Clients), `/health` (`ok frei|belegt`), `/metrics` (seit 0.1.2, Prometheus-Text, Zähler ab Dienststart):
`dolmetscher_session_active`, `_queue_length`, `_sessions_total`, `_sessions_rejected_total`, `_session_errors_total` (Fehler, seit 0.1.3 ohne Verbindungsabbrüche), `_session_disconnects_total` (Ende ohne Stop-Signal),
`_sessions_stopped_total{grund}` (sauberes Ende je Stop-Grund), `_segments_total{grund}` (Abschnitte je Schnittgrund satz/ende/lang/zeit),
`_translations_total`, `_translation_errors_total`, `_segments_dropped_total`, `_asr_errors_total`, `_audio_seconds_total`, `_audio_dropped_seconds_total`,
`_translated_audio_seconds_total`, `_source_chars_total`, `_translated_chars_total` sowie die Histogramme `_latency_seconds` (Satzende → deutscher Text gesendet),
`_translate_seconds` (gufo-Anfrage) und `_queue_wait_seconds`. Sprachausgabe (seit 0.4.0): `_speech_queue_length`, `_speech_sessions_total`,
`_speech_unavailable_total`, `_speech_sentences_total`, `_speech_errors_total`, `_speech_skipped_total`, `_speech_audio_seconds_total`
sowie die Histogramme `_speech_first_audio_seconds` (Übersetzung fertig → erstes Audio gesendet) und `_speech_synth_seconds`. Ausgewertet werden sie im Betrieb mit Zabbix (Template im separaten, nicht öffentlichen Projekt KI-Server).

Test: `tests/e2e/e2e.py` (spielt FLEURS-Aufnahmen über das Client-Protokoll ein; nutzt `asrcompare.py` und die FLEURS-Daten aus dem Projekt KI-Server).

## Lizenz

MIT, siehe [LICENSE](LICENSE). Abhängigkeiten: coder/websocket (ISC), malgo/miniaudio (Unlicense bzw. MIT-0), Gio (MIT oder Unlicense).

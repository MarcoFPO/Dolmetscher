# Dolmetscher-Client unter Lubuntu installieren

Der Client nimmt den Lautsprecher-Ton des Rechners auf, schickt ihn an den KI-Server und zeigt die
Übersetzung (Vorgabe Deutsch) im Browser an. Überblick und Server-Seite: [../README.md](../README.md).

> Stand 2026-12-21, Client 0.4.0. Auf einem echten Lubuntu-Rechner sind die Clients noch **nicht getestet**.
> Geprüft an den Programmen selbst: brauchen glibc ≥ 2.34 (Lubuntu 22.04 und 24.04 erfüllen das) und laden
> `libpulse.so.0` bzw. `libasound.so.2` erst beim Start.

## Voraussetzungen
- Lubuntu 22.04 oder neuer, 64 Bit (amd64)
- Netzwerkzugang zum KI-Server, Port 8090. Im Folgenden steht `SERVER` für dessen Adresse, z. B. `SERVER=ki-server.example`
- PulseAudio oder PipeWire mit `pipewire-pulse`. Lubuntu 24.04 nutzt PipeWire, 22.04 PulseAudio. Reines ALSA geht nicht, weil es keine Monitor-Quelle hat.

## 1. Audio-Pakete prüfen
```sh
sudo apt install libpulse0 pulseaudio-utils
pactl info | grep "Server Name"
```
In der Ausgabe muss `PulseAudio` oder `PulseAudio (on PipeWire …)` stehen.

## 2. Client herunterladen und prüfen
```sh
mkdir -p ~/.local/bin && cd ~/.local/bin
wget http://$SERVER:8090/download/dolmetscher-client-linux-amd64
wget -qO- http://$SERVER:8090/download/SHA256SUMS | grep client-linux | sha256sum -c
chmod +x dolmetscher-client-linux-amd64
```
Die Prüfsumme muss `OK` melden.

## 3. Starten
```sh
~/.local/bin/dolmetscher-client-linux-amd64
```
Im Standardbrowser öffnet sich die Oberfläche `http://127.0.0.1:8765/` (über `xdg-open`). Startest du das Programm ein
zweites Mal, öffnet sich nur die laufende Instanz erneut.

## 4. In der Oberfläche einstellen
- **Server:** Die vom KI-Server heruntergeladenen Clients bringen die Adresse als Vorgabe mit, das bleibt so. Clients aus den GitHub-Releases fragen beim ersten Start danach: `ws://SERVER:8090/ws`.
- **Quelle:** ein Eintrag **„Monitor of …“** für das Wiedergabegerät, über das der Ton läuft. Monitor-Quellen stehen oben, die erste ist vorausgewählt.
- **Zielsprache:** Vorgabe ist Deutsch. Die Auswahl gilt ab dem nächsten Satz, auch während der Übersetzung. Sprachen mit „(nur Text)“ werden nicht vorgelesen.
- **Start** klicken. Die Übersetzung erscheint satzweise. Die gesprochene Sprache erkennt der Server automatisch.

Einstellungen und Log liegen unter `~/.config/dolmetscher/` (`config.json`, `client.log`).

## 4a. Alternative: Fenster-Client statt Browser
Statt der Browser-Oberfläche gibt es ein eigenes kleines Fenster (frei skalierbar, Schrift mit Strg +/−, F2 blendet die
Kopfzeile aus). Es nutzt dieselbe `config.json` und dieselbe Mitschrift; es läuft immer nur einer der beiden Clients.
```sh
sudo apt install libegl1 libwayland-client0 libwayland-cursor0 libwayland-egl1 libxkbcommon-x11-0 libx11-xcb1 libxcursor1
cd ~/.local/bin
wget http://$SERVER:8090/download/dolmetscher-fenster-linux-amd64
wget -qO- http://$SERVER:8090/download/SHA256SUMS | grep fenster-linux | sha256sum -c
chmod +x dolmetscher-fenster-linux-amd64 && ./dolmetscher-fenster-linux-amd64
```
Quelle und Server stellt man über ⚙ ein, die Zielsprache über den Sprachknopf (`DE`) oder F4. Im Startmenü-Eintrag unten dann `dolmetscher-fenster-linux-amd64` eintragen.

## 5. Optional: Eintrag im Startmenü und Autostart
```sh
mkdir -p ~/.local/share/applications
cat > ~/.local/share/applications/dolmetscher.desktop <<EOF
[Desktop Entry]
Type=Application
Name=Dolmetscher
Comment=Lautsprecher-Ton live übersetzen
Exec=$HOME/.local/bin/dolmetscher-client-linux-amd64
Terminal=false
Categories=AudioVideo;Utility;
EOF
```
Soll der Client beim Anmelden starten:
```sh
mkdir -p ~/.config/autostart && cp ~/.local/share/applications/dolmetscher.desktop ~/.config/autostart/
```

## 6. Optional: Sprachausgabe (Übersetzung vorlesen)
Ab Client und Server 0.4.0 kann der Client die Übersetzung zusätzlich vorlesen. Eingeschaltet wird das in
der Kopfzeile neben der Auswahl **Ausgabe** mit „vorlesen“. Lautstärke und Stimme stehen in den Einstellungen unter
**Sprachausgabe**. Jede Änderung wirkt sofort.

**Wichtig – Rückkopplung:** Der Client schneidet die Lautsprecher-Ausgabe mit. Würde er die Ansage über
denselben Lautsprecher ausgeben, käme sie wieder in die Aufnahme und würde erneut „übersetzt“. Deshalb **sperrt** der
Client die Sprachausgabe, wenn das Ausgabegerät das mitgeschnittene Gerät ist. Das gilt auch, wenn
„Standardgerät“ gewählt ist und dieses das mitgeschnittene Gerät ist. Es gibt zwei saubere Wege:

**a) Kopfhörer oder zweites Ausgabegerät.** Quelle bleibt „Monitor of *Lautsprecher*“, die Ausgabe geht auf den Kopfhörer bzw. das USB-/Bluetooth-Gerät.

**b) Eigenes virtuelles Gerät für die Quelle (ein Lautsprecher reicht).** Das Programm, dessen Ton übersetzt werden
soll (Browser, Videoplayer), spielt auf ein virtuelles Gerät „Dolmetscher-Quelle“. Der Client schneidet nur dieses
Gerät mit, die Ansage läuft über den normalen Lautsprecher. Den Originalton hört man auf Wunsch über eine
Schleife trotzdem mit.
```sh
# virtuelles Gerät anlegen (PulseAudio und PipeWire mit pipewire-pulse)
pactl load-module module-null-sink sink_name=dolmetscher_quelle sink_properties=device.description=Dolmetscher-Quelle
# optional: Originalton zusätzlich auf dem Lautsprecher hören
pactl load-module module-loopback source=dolmetscher_quelle.monitor sink=@DEFAULT_SINK@ latency_msec=50
```
Danach in `pavucontrol` im Reiter **Wiedergabe** das Programm auf „Dolmetscher-Quelle“ stellen. Im Client wählt man
als Quelle „Monitor of Dolmetscher-Quelle“ und als Ausgabe den normalen Lautsprecher. Die Module gelten bis zur
nächsten Abmeldung. Damit sie dauerhaft bleiben, kommen die beiden `pactl`-Zeilen in ein Skript in
`~/.config/autostart/`, oder man legt sie unter PipeWire als Konfiguration in `~/.config/pipewire/pipewire-pulse.conf.d/` ab.

> Auf einem echten Lubuntu-Rechner noch **nicht getestet**. `module-null-sink` und `module-loopback` sind
> Standardmodule von PulseAudio und werden auch von pipewire-pulse unterstützt.

## Aufrufoptionen
| Option | Wirkung |
|---|---|
| `-server ws://…/ws` | anderer Server (sonst gespeicherter Wert) |
| `-listen 127.0.0.1:8765` | Adresse der lokalen Oberfläche |
| `-no-browser` | Browser nicht öffnen |
| `-start` | sofort mit der Übersetzung beginnen |
| `-file test.wav` | WAV-Datei in Echtzeit statt Lautsprecher-Ton senden (Test) |

## Fehlersuche
| Problem | Ursache und Lösung |
|---|---|
| Kein „Monitor of …“ in der Liste | Kein PulseAudio bzw. pipewire-pulse aktiv. `pactl list short sources` zeigt die verfügbaren Quellen. |
| Text bleibt leer | Falsche Quelle gewählt oder Wiedergabe stumm. In `pavucontrol` die Reiter „Aufnahme“ und „Eingabegeräte“ prüfen. |
| Sprachausgabe „gesperrt“ | Ausgabe- und Aufnahmegerät sind dasselbe (Rückkopplung). Ein anderes Ausgabegerät wählen, siehe Abschnitt 6. |
| Sprachausgabe stumm | `pavucontrol` → Wiedergabe: Lautstärke des Clients prüfen. Läuft sie, aber der Server bietet keine an, steht das in den Einstellungen. |
| Sätze „nicht vorgelesen“ | Die Ansage lag mehr als 15 s zurück, ältere Sätze wurden übersprungen, damit sie aktuell bleibt. |
| Kästchen statt Schrift (Chinesisch, Japanisch, Koreanisch) | Es fehlt eine passende Schrift: `sudo apt install fonts-noto-cjk`, danach den Client neu starten. |
| „Der Server ist älter und kann nur Deutsch“ | Der KI-Server kennt die Auswahl der Zielsprache noch nicht. Übersetzt wird ins Deutsche, die gewählte Sprache bleibt gespeichert. |
| „belegt“ | Ein anderer Client übersetzt gerade, es ist nur eine Sitzung gleichzeitig möglich. Der Client versucht es selbst erneut. |
| Keine Verbindung | `curl http://$SERVER:8090/health` muss `ok frei` oder `ok belegt` liefern. |
| Programm startet nicht | `~/.config/dolmetscher/client.log` lesen. Bei „GLIBC_2.34 not found“ ist das System zu alt. |

## Deinstallieren
```sh
rm -f ~/.local/bin/dolmetscher-client-linux-amd64 ~/.local/bin/dolmetscher-fenster-linux-amd64 ~/.local/share/applications/dolmetscher.desktop ~/.config/autostart/dolmetscher.desktop
rm -rf ~/.config/dolmetscher
```

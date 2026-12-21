# e2e – Ende-zu-Ende-Test des Dolmetscher-Servers

`python3 e2e.py [<run>] --url ws://server:8090/ws [--files fr_fr/1987.wav,…] [--n-per-lang 1] [--gap 1.5]` – die Adresse geht auch per `DOLMETSCHER_URL`.

Spielt FLEURS-Aufnahmen (`../KI-Server/tests/data/fleurs`, siehe `../KI-Server/tests/suites/asr-compare/fetch_fleurs.py`) mit Pausen dazwischen in Echtzeit über das
Client-Protokoll ein, gibt die Übersetzungen mit Latenz aus und schreibt sie optional nach `<run>/e2e.jsonl`.
Belegt der Test die einzige Sitzung, bekommt ein echter Client währenddessen „belegt“.

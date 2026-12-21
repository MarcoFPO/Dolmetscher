#!/usr/bin/env python3
"""Ende-zu-Ende-Test des Dolmetscher-Servers: spielt FLEURS-Aufnahmen (mit Pausen dazwischen) in Echtzeit
über das Client-Protokoll ein und misst Übersetzung + Latenz.
Aufruf: e2e.py [<run>] [--url ws://server:8090/ws (Vorgabe: $DOLMETSCHER_URL)] [--files fr_fr/1987.wav,...] [--gap 1.5] [--n-per-lang 1]"""
import argparse, json, sys, threading, time
from pathlib import Path
HERE = Path(__file__).resolve()
import os
# asrcompare und FLEURS-Daten liegen im Nachbarprojekt KI-Server (../KI-Server/tests, anders per $ASRCOMPARE_DIR)
sys.path.insert(0, os.environ.get("ASRCOMPARE_DIR") or str(HERE.parents[3] / "KI-Server" / "tests" / "suites" / "asr-compare"))
import asrcompare as ac  # noqa: E402
from websockets.sync.client import connect  # noqa: E402

ap = argparse.ArgumentParser(); ap.add_argument("run", nargs="?"); ap.add_argument("--url", default=os.environ.get("DOLMETSCHER_URL"), required=not os.environ.get("DOLMETSCHER_URL"))
ap.add_argument("--files", default=""); ap.add_argument("--gap", type=float, default=1.5); ap.add_argument("--n-per-lang", type=int, default=1)
ap.add_argument("--label", default="e2e")
a = ap.parse_args()
refs = [json.loads(l) for f in sorted(ac.DATA.glob("*/refs.jsonl")) for l in f.open()]
if a.files:
    sel = [r for f in a.files.split(",") for r in refs if r["file"] == f]
else:
    seen = {}; sel = []
    for r in refs:
        if r["lang"] != "de_de" and seen.get(r["lang"], 0) < a.n_per_lang: sel.append(r); seen[r["lang"]] = seen.get(r["lang"], 0) + 1
pcm = b""; marks = []
for r in sel:
    p, dur = ac.load_pcm24k(ac.DATA / r["file"]); pcm += p; marks.append((len(pcm) / 48000, r)); pcm += b"\0" * (int(a.gap * 48000) // 2 * 2)
msgs = []
with connect(a.url, max_size=None) as ws:
    ws.send(json.dumps({"type": "hello", "client": "e2e-test", "version": 1, "sample_rate": 24000}))
    print("<-", ws.recv(timeout=10), flush=True)
    t0 = time.perf_counter()
    def rx():
        try:
            while True:
                m = json.loads(ws.recv()); m["t"] = round(time.perf_counter() - t0, 2); msgs.append(m)
                if m["type"] != "activity": print("<-", json.dumps(m, ensure_ascii=False)[:300], flush=True)
        except Exception:
            pass
    th = threading.Thread(target=rx, daemon=True); th.start()
    step = 4800
    for i in range(0, len(pcm), step):
        ws.send(pcm[i:i + step]); d = t0 + (i + step) / 48000 - time.perf_counter()
        if d > 0: time.sleep(d)
    ws.send(json.dumps({"type": "stop", "reason": "benutzer"})); th.join(timeout=20)
tr = [m for m in msgs if m["type"] == "translation"]
print(f"\nAbschnitte gesendet {len(sel)}, Übersetzungen {len(tr)}, Fehler {sum(1 for m in msgs if m['type']=='error')}")
for m in tr: print(f"  seq {m['seq']} t={m['t']}s Latenz {m['latency_ms']} ms Audio {m.get('audio_ms', 0)} ms")
res = []
for (end_t, r) in marks:
    near = [m for m in tr if m["t"] >= end_t]
    res.append({"lang": r["lang"], "id": r["id"], "audio_end_s": round(end_t, 2)})
if a.run:
    out = Path(a.run) / "e2e.jsonl"
    with out.open("a") as f:
        f.write(json.dumps({"label": a.label, "files": [r["file"] for r in sel], "marks": res, "msgs": msgs}, ensure_ascii=False) + "\n")

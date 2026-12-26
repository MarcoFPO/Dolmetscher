// Prozess-Loopback: alles aufnehmen, was Windows ausgibt, außer dem eigenen Prozess (siehe loopback_windows.c).
#ifndef DOLMETSCHER_LOOPBACK_WINDOWS_H
#define DOLMETSCHER_LOOPBACK_WINDOWS_H

#include <stdint.h>

typedef struct pl_capture pl_capture;

// Alle Funktionen liefern ein HRESULT (negativ = Fehler) und gehören auf denselben Betriebssystem-Thread.
// pl_open startet die Aufnahme (PCM16 mono); bei Fehlern nennt *step den gescheiterten Schritt.
int32_t pl_open(uint32_t sample_rate, pl_capture **out, const char **step);
// pl_next wartet höchstens 100 ms: *frames == 0 = nichts da, *data == NULL = Stille.
// Nach *frames > 0 muss pl_release mit derselben Anzahl folgen.
int32_t pl_next(pl_capture *p, const void **data, uint32_t *frames);
int32_t pl_release(pl_capture *p, uint32_t frames);
void pl_close(pl_capture *p);

#endif

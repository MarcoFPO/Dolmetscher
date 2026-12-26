// WASAPI-Prozess-Loopback mit Ausschluss des eigenen Prozesses (samt Kindprozessen).
//
// Warum nicht über malgo/miniaudio: miniaudio 0.11 öffnet Geräte im Desktop-Build über
// IMMDeviceEnumerator::GetDevice(). Das virtuelle Gerät VAD\Process_Loopback ist dort nicht erreichbar, nur über
// ActivateAudioInterfaceAsync() – loopbackProcessExclude scheitert also immer (mackron/miniaudio#484).
//
// Ablauf wie im Microsoft-Beispiel „ApplicationLoopback“:
// https://learn.microsoft.com/en-us/samples/microsoft/windows-classic-samples/applicationloopbackaudio-sample/

#define COBJMACROS
#define INITGUID
#include <windows.h>
#include <mmdeviceapi.h>
#include <audioclient.h>
#include <stddef.h>
#include <stdlib.h>

#include "loopback_windows.h"

// Aus audioclientactivationparams.h; die Datei fehlt in den MinGW-Headern.
typedef struct {
    DWORD type;           // AUDIOCLIENT_ACTIVATION_TYPE
    DWORD target_process; // AUDIOCLIENT_PROCESS_LOOPBACK_PARAMS.TargetProcessId
    DWORD mode;           // AUDIOCLIENT_PROCESS_LOOPBACK_PARAMS.ProcessLoopbackMode
} pl_params;
#define PL_TYPE_PROCESS_LOOPBACK 1 // AUDIOCLIENT_ACTIVATION_TYPE_PROCESS_LOOPBACK
#define PL_MODE_EXCLUDE_TREE 1     // PROCESS_LOOPBACK_MODE_EXCLUDE_TARGET_PROCESS_TREE
#define PL_VIRTUAL_DEVICE L"VAD\\Process_Loopback"

_Static_assert(sizeof(pl_params) == 12 && offsetof(pl_params, target_process) == 4 && offsetof(pl_params, mode) == 8,
               "Aufbau von AUDIOCLIENT_ACTIVATION_PARAMS");

typedef HRESULT(WINAPI *activate_fn)(LPCWSTR, REFIID, PROPVARIANT *, IActivateAudioInterfaceCompletionHandler *,
                                     IActivateAudioInterfaceAsyncOperation **);

// pl_handler meldet das Ende der Aktivierung. Windows ruft ihn aus einem eigenen Thread auf und kann ihn länger
// halten als wir warten, daher mit Referenzzähler auf dem Heap.
typedef struct {
    IActivateAudioInterfaceCompletionHandler iface; // muss vorn stehen
    LONG refs;
    HANDLE done;
    // Parameter der Aktivierung: liegen hier und nicht auf dem Stack, weil Windows sie nach einer
    // Zeitüberschreitung in activate() noch lesen könnte. Es hält den Handler, bis die Aktivierung fertig ist.
    pl_params params;
    PROPVARIANT pv;
} pl_handler;

static ULONG STDMETHODCALLTYPE handler_addref(IActivateAudioInterfaceCompletionHandler *self) {
    return InterlockedIncrement(&((pl_handler *)self)->refs);
}

static ULONG STDMETHODCALLTYPE handler_release(IActivateAudioInterfaceCompletionHandler *self) {
    pl_handler *h = (pl_handler *)self;
    LONG n = InterlockedDecrement(&h->refs);
    if (n == 0) {
        CloseHandle(h->done);
        free(h);
    }
    return n;
}

static HRESULT STDMETHODCALLTYPE handler_query(IActivateAudioInterfaceCompletionHandler *self, REFIID iid, void **out) {
    // IAgileObject: Aufruf aus jedem Thread erlaubt (von ActivateAudioInterfaceAsync verlangt)
    if (IsEqualIID(iid, &IID_IUnknown) || IsEqualIID(iid, &IID_IAgileObject) ||
        IsEqualIID(iid, &IID_IActivateAudioInterfaceCompletionHandler)) {
        handler_addref(self);
        *out = self;
        return S_OK;
    }
    *out = NULL;
    return E_NOINTERFACE;
}

static HRESULT STDMETHODCALLTYPE handler_completed(IActivateAudioInterfaceCompletionHandler *self,
                                                   IActivateAudioInterfaceAsyncOperation *op) {
    (void)op;
    SetEvent(((pl_handler *)self)->done);
    return S_OK;
}

static IActivateAudioInterfaceCompletionHandlerVtbl handler_vtbl = {handler_query, handler_addref, handler_release,
                                                                    handler_completed};

struct pl_capture {
    IAudioClient *client;
    IAudioCaptureClient *capture;
    HANDLE ready;
};

// activate holt den IAudioClient des virtuellen Geräts, das alles außer dem eigenen Prozess liefert.
static HRESULT activate(IAudioClient **client) {
    HMODULE dll = LoadLibraryW(L"mmdevapi.dll"); // bleibt geladen
    activate_fn fn = dll ? (activate_fn)(void *)GetProcAddress(dll, "ActivateAudioInterfaceAsync") : NULL;
    if (fn == NULL) {
        return E_NOTIMPL;
    }
    pl_handler *h = calloc(1, sizeof(*h));
    if (h == NULL) {
        return E_OUTOFMEMORY;
    }
    h->iface.lpVtbl = &handler_vtbl;
    h->refs = 1;
    h->done = CreateEventW(NULL, FALSE, FALSE, NULL);
    if (h->done == NULL) {
        free(h);
        return E_OUTOFMEMORY;
    }
    h->params.type = PL_TYPE_PROCESS_LOOPBACK;
    h->params.target_process = GetCurrentProcessId();
    h->params.mode = PL_MODE_EXCLUDE_TREE;
    h->pv.vt = VT_BLOB;
    h->pv.blob.cbSize = sizeof(h->params);
    h->pv.blob.pBlobData = (BYTE *)&h->params;

    IActivateAudioInterfaceAsyncOperation *op = NULL;
    IUnknown *unk = NULL;
    HRESULT hr = fn(PL_VIRTUAL_DEVICE, &IID_IAudioClient, &h->pv, &h->iface, &op);
    if (SUCCEEDED(hr)) {
        HRESULT result = E_FAIL;
        if (WaitForSingleObject(h->done, 5000) != WAIT_OBJECT_0) {
            hr = HRESULT_FROM_WIN32(ERROR_TIMEOUT);
        } else {
            hr = IActivateAudioInterfaceAsyncOperation_GetActivateResult(op, &result, &unk);
            if (SUCCEEDED(hr)) {
                hr = result;
            }
            if (SUCCEEDED(hr)) {
                hr = unk ? IUnknown_QueryInterface(unk, &IID_IAudioClient, (void **)client) : E_POINTER;
            }
        }
    }
    if (unk != NULL) {
        IUnknown_Release(unk);
    }
    if (op != NULL) {
        IActivateAudioInterfaceAsyncOperation_Release(op);
    }
    handler_release(&h->iface);
    return hr;
}

int32_t pl_open(uint32_t sample_rate, pl_capture **out, const char **step) {
    *out = NULL;
    *step = "COM";
    HRESULT hr = CoInitializeEx(NULL, COINIT_MULTITHREADED);
    if (FAILED(hr)) {
        return hr;
    }
    pl_capture *p = calloc(1, sizeof(*p));
    if (p == NULL) {
        CoUninitialize();
        return E_OUTOFMEMORY;
    }
    *step = "Aktivierung";
    hr = activate(&p->client);
    if (SUCCEEDED(hr)) {
        // GetMixFormat und GetBufferSize sind in diesem Modus unbrauchbar: Format vorgeben, Windows wandelt um
        WAVEFORMATEX wf = {0};
        wf.wFormatTag = WAVE_FORMAT_PCM;
        wf.nChannels = 1;
        wf.nSamplesPerSec = sample_rate;
        wf.wBitsPerSample = 16;
        wf.nBlockAlign = 2;
        wf.nAvgBytesPerSec = sample_rate * 2;
        *step = "Initialisierung";
        hr = IAudioClient_Initialize(p->client, AUDCLNT_SHAREMODE_SHARED,
                                     AUDCLNT_STREAMFLAGS_LOOPBACK | AUDCLNT_STREAMFLAGS_EVENTCALLBACK |
                                         AUDCLNT_STREAMFLAGS_AUTOCONVERTPCM | AUDCLNT_STREAMFLAGS_SRC_DEFAULT_QUALITY,
                                     600000 /* 60 ms */, 0, &wf, NULL);
    }
    if (SUCCEEDED(hr)) {
        *step = "Ereignis";
        p->ready = CreateEventW(NULL, FALSE, FALSE, NULL);
        hr = p->ready ? IAudioClient_SetEventHandle(p->client, p->ready) : E_OUTOFMEMORY;
    }
    if (SUCCEEDED(hr)) {
        *step = "Aufnahmedienst";
        hr = IAudioClient_GetService(p->client, &IID_IAudioCaptureClient, (void **)&p->capture);
    }
    if (SUCCEEDED(hr)) {
        *step = "Start";
        hr = IAudioClient_Start(p->client);
    }
    if (FAILED(hr)) {
        pl_close(p);
        return hr;
    }
    *out = p;
    return S_OK;
}

int32_t pl_next(pl_capture *p, const void **data, uint32_t *frames) {
    *data = NULL;
    *frames = 0;
    UINT32 n = 0;
    HRESULT hr = IAudioCaptureClient_GetNextPacketSize(p->capture, &n);
    if (FAILED(hr)) {
        return hr;
    }
    if (n == 0) {
        WaitForSingleObject(p->ready, 100);
        return S_OK;
    }
    BYTE *buf = NULL;
    DWORD flags = 0;
    hr = IAudioCaptureClient_GetBuffer(p->capture, &buf, &n, &flags, NULL, NULL);
    if (FAILED(hr) || hr == AUDCLNT_S_BUFFER_EMPTY) {
        return hr;
    }
    *frames = n;
    if ((flags & AUDCLNT_BUFFERFLAGS_SILENT) == 0) {
        *data = buf;
    }
    return S_OK;
}

int32_t pl_release(pl_capture *p, uint32_t frames) { return IAudioCaptureClient_ReleaseBuffer(p->capture, frames); }

void pl_close(pl_capture *p) {
    if (p->client != NULL) {
        IAudioClient_Stop(p->client);
    }
    if (p->capture != NULL) {
        IAudioCaptureClient_Release(p->capture);
    }
    if (p->client != NULL) {
        IAudioClient_Release(p->client);
    }
    if (p->ready != NULL) {
        CloseHandle(p->ready);
    }
    free(p);
    CoUninitialize();
}

package main

import (
	"image"
	"image/color"
	"runtime"
	"sync"

	"dolmetscher/internal/clientcore"
	"dolmetscher/proto"

	"gioui.org/app"
	"gioui.org/font/gofont"
	"gioui.org/io/key"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/text"
	"gioui.org/unit"
	"gioui.org/widget"
	"gioui.org/widget/material"
)

var (
	colMuted   = color.NRGBA{R: 0x68, G: 0x73, B: 0x85, A: 0xff}
	colLine    = color.NRGBA{R: 0xdd, G: 0xe2, B: 0xea, A: 0xff}
	colPanel   = color.NRGBA{R: 0xf6, G: 0xf7, B: 0xf9, A: 0xff}
	colWarn    = color.NRGBA{R: 0xc9, G: 0x8a, B: 0x00, A: 0xff}
	colBlue    = color.NRGBA{R: 0x2f, G: 0x6f, B: 0xde, A: 0xff}
	colOK      = color.NRGBA{R: 0x1f, G: 0x9d, B: 0x55, A: 0xff}
	colPlaying = color.NRGBA{R: 0x2f, G: 0x6f, B: 0xde, A: 0x1a}
)

// ui ist der Fenster-Client: Zustand der Oberfläche und Zeichnen mit Gio.
type ui struct {
	e     *clientcore.Engine
	w     *app.Window
	th    *material.Theme
	block string // Grund, warum keine Übersetzung möglich ist (z. B. zweite Instanz)

	mu sync.Mutex
	st clientcore.State

	font    float32 // aktuelle Schriftgröße (sp)
	sizeDp  [2]float32
	list    widget.List
	start   widget.Clickable
	gear    widget.Clickable
	smaller widget.Clickable
	bigger  widget.Clickable
	toEnd   widget.Clickable

	// Auswahl des Ausgabegeräts (eigene Ansicht, über ♪ oder F3)
	output  bool
	outList widget.List
	outBtn  widget.Clickable
	outBack widget.Clickable

	// Auswahl der Zielsprache (eigene Ansicht, über den Sprachknopf oder F4)
	target   bool
	langList widget.List
	langBtn  widget.Clickable
	langBack widget.Clickable
	lang     widget.Enum

	// Einstellungen
	settings   bool
	setList    widget.List
	server     widget.Editor
	device     widget.Enum
	refresh    widget.Clickable
	excludeOwn widget.Bool
	trOn       widget.Bool
	trText     widget.Bool
	trJSONL    widget.Bool
	trOrig     widget.Bool
	trDir      widget.Editor
	openDir    widget.Clickable
	fitWidth   widget.Bool
	topMost    widget.Bool
	showHeader widget.Bool
	spOn       widget.Bool
	spDevice   widget.Enum
	spVoice    widget.Enum
	spVol      widget.Float
	spRefresh  widget.Clickable
	volDirty   bool
	save       widget.Clickable
	back       widget.Clickable
}

func newUI(e *clientcore.Engine, block string) *ui {
	th := material.NewTheme()
	th.Shaper = text.NewShaper(text.WithCollection(gofont.Collection()))
	th.Palette.ContrastBg = colBlue
	u := &ui{e: e, th: th, block: block}
	u.st = e.State()
	wc := u.st.Config.Window
	u.font = clampFont(wc.FontSize)
	u.list.Axis = layout.Vertical
	u.list.ScrollToEnd = true
	u.setList.Axis = layout.Vertical
	u.outList.Axis = layout.Vertical
	u.langList.Axis = layout.Vertical
	u.server.SingleLine = true
	u.trDir.SingleLine = true
	u.loadSettings()
	u.settings = u.st.Config.Server == "" // ohne Adresse gleich die Einstellungen zeigen
	return u
}

// windowOptions liefert die Startoptionen des Fensters aus der gespeicherten Konfiguration.
func (u *ui) windowOptions() []app.Option {
	wc := u.st.Config.Window
	w, h := wc.Width, wc.Height
	if w < 200 || h < 100 {
		w, h = 560, 360
	}
	opts := []app.Option{app.Title("Dolmetscher"), app.Size(unit.Dp(w), unit.Dp(h)), app.MinSize(unit.Dp(220), unit.Dp(110))}
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		opts = append(opts, app.TopMost(wc.TopMost))
	}
	return opts
}

// follow aktualisiert den Zustand bei jedem Ereignis der Engine und zeichnet neu.
func (u *ui) follow() {
	ch, _ := u.e.Subscribe()
	for range ch {
		st := u.e.State()
		u.mu.Lock()
		u.st = st
		u.mu.Unlock()
		if u.w != nil {
			u.w.Invalidate()
		}
	}
}

func (u *ui) state() clientcore.State {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.st
}

// loadSettings überträgt die gespeicherte Konfiguration in die Bedienelemente.
func (u *ui) loadSettings() {
	st := u.e.State()
	c := st.Config
	u.server.SetText(c.Server)
	u.device.Value = selectedDevice(st)
	u.excludeOwn.Value = c.ExcludeOwn
	u.trOn.Value, u.trText.Value, u.trJSONL.Value, u.trOrig.Value = c.Transcript.Enabled, c.Transcript.Text, c.Transcript.JSONL, c.Transcript.Original
	u.trDir.SetText(c.Transcript.Dir)
	u.fitWidth.Value, u.topMost.Value, u.showHeader.Value = c.Window.FitWidth, c.Window.TopMost, !c.Window.HideHeader
	u.loadSpeech()
}

// loadSpeech überträgt nur die Sprachausgabe; alles Übrige kann noch ungespeichert sein.
func (u *ui) loadSpeech() {
	c := u.e.Config()
	u.spOn.Value, u.spDevice.Value, u.spVoice.Value = c.Speech.Enabled, enumKey(c.Speech.Device), enumKey(c.Speech.Voice)
	u.spVol.Value = float32(c.Speech.Volume) / 100
}

// Gio-Auswahlen kennen keinen leeren Schlüssel; "-" steht für „Standard“.
func enumKey(v string) string {
	if v == "" {
		return "-"
	}
	return v
}

func enumValue(k string) string {
	if k == "-" {
		return ""
	}
	return k
}

// speechConfig liest die Sprachausgabe aus den Bedienelementen.
func (u *ui) speechConfig() clientcore.SpeechConfig {
	return clientcore.SpeechConfig{Enabled: u.spOn.Value, Device: enumValue(u.spDevice.Value),
		Volume: int(u.spVol.Value*100 + 0.5), Voice: enumValue(u.spVoice.Value)}
}

// applySpeech übernimmt die Sprachausgabe sofort (Netz und Gerät: nicht im UI-Thread).
func (u *ui) applySpeech() {
	sc := u.speechConfig()
	go func() { _ = u.e.SetSpeech(sc) }()
}

// currentConfig baut die Konfiguration aus den Bedienelementen.
func (u *ui) currentConfig() clientcore.Config {
	c := u.e.Config()
	c.Server = u.server.Text()
	c.Device = u.device.Value
	c.ExcludeOwn = u.excludeOwn.Value
	c.Transcript.Enabled, c.Transcript.Text, c.Transcript.JSONL, c.Transcript.Original = u.trOn.Value, u.trText.Value, u.trJSONL.Value, u.trOrig.Value
	c.Transcript.Dir = u.trDir.Text()
	c.Window.FitWidth, c.Window.TopMost, c.Window.HideHeader = u.fitWidth.Value, u.topMost.Value, !u.showHeader.Value
	c.Window.FontSize = u.font
	c.Window.Width, c.Window.Height = u.sizeDp[0], u.sizeDp[1]
	c.Speech = u.speechConfig()
	return c
}

// saveWindow speichert Größe und Schrift beim Schließen.
func (u *ui) saveWindow() {
	c := u.e.Config()
	c.Window.FontSize = u.font
	if u.sizeDp[0] > 0 {
		c.Window.Width, c.Window.Height = u.sizeDp[0], u.sizeDp[1]
	}
	_ = u.e.SetConfig(c)
}

// run ist die Ereignisschleife des Fensters; sie endet, wenn das Fenster geschlossen wird.
func (u *ui) run() error {
	var ops op.Ops
	for {
		switch ev := u.w.Event().(type) {
		case app.DestroyEvent:
			return ev.Err
		case app.FrameEvent:
			u.sizeDp = [2]float32{float32(ev.Size.X) / ev.Metric.PxPerDp, float32(ev.Size.Y) / ev.Metric.PxPerDp}
			gtx := app.NewContext(&ops, ev)
			u.handleKeys(gtx)
			u.layout(gtx)
			ev.Frame(gtx.Ops)
		}
	}
}

func (u *ui) handleKeys(gtx layout.Context) {
	for {
		ev, ok := gtx.Event(
			key.Filter{Name: "+", Required: key.ModShortcut, Optional: key.ModShift},
			key.Filter{Name: "=", Required: key.ModShortcut, Optional: key.ModShift},
			key.Filter{Name: "-", Required: key.ModShortcut},
			key.Filter{Name: "0", Required: key.ModShortcut},
			key.Filter{Name: key.NameF2},
			key.Filter{Name: key.NameF3},
			key.Filter{Name: key.NameF4},
		)
		if !ok {
			return
		}
		ke, ok := ev.(key.Event)
		if !ok || ke.State != key.Press {
			continue
		}
		switch ke.Name {
		case "+", "=":
			u.setFont(u.font + 2)
		case "-":
			u.setFont(u.font - 2)
		case "0":
			u.setFont(defaultFont)
		case key.NameF2:
			u.showHeader.Value = !u.showHeader.Value
		case key.NameF3:
			if u.output = !u.output && !u.settings; u.output {
				u.target = false
				u.loadSpeech()
			}
		case key.NameF4:
			if u.target = !u.target && !u.settings; u.target {
				u.output = false
			}
		}
	}
}

func (u *ui) setFont(s float32) {
	u.font = clampFont(s)
	u.fitWidth.Value = false
}

func (u *ui) layout(gtx layout.Context) layout.Dimensions {
	paint.Fill(gtx.Ops, color.NRGBA{R: 0xff, G: 0xff, B: 0xff, A: 0xff})
	if u.settings {
		return u.layoutSettings(gtx)
	}
	if u.outBtn.Clicked(gtx) {
		u.loadSpeech()
		u.output = true
	}
	if u.output {
		return u.layoutOutput(gtx)
	}
	if u.langBtn.Clicked(gtx) {
		u.target = true
	}
	if u.target {
		return u.layoutTarget(gtx)
	}
	st := u.state()
	if u.start.Clicked(gtx) && u.block == "" {
		if st.Running {
			go u.e.Stop(proto.StopBenutzer)
		} else {
			go u.e.Start(u.currentConfig())
		}
	}
	if u.gear.Clicked(gtx) {
		u.loadSettings()
		u.settings = true
	}
	if u.smaller.Clicked(gtx) {
		u.setFont(u.font - 2)
	}
	if u.bigger.Clicked(gtx) {
		u.setFont(u.font + 2)
	}
	if u.fitWidth.Value {
		u.font = fitFont(u.sizeDp[0])
	}
	children := []layout.FlexChild{}
	if u.showHeader.Value {
		children = append(children, layout.Rigid(func(gtx layout.Context) layout.Dimensions { return u.layoutHeader(gtx, st) }))
	}
	children = append(children, layout.Flexed(1, func(gtx layout.Context) layout.Dimensions { return u.layoutEntries(gtx, st) }))
	return layout.Flex{Axis: layout.Vertical}.Layout(gtx, children...)
}

func (u *ui) layoutHeader(gtx layout.Context, st clientcore.State) layout.Dimensions {
	return layout.Background{}.Layout(gtx,
		func(gtx layout.Context) layout.Dimensions {
			paint.FillShape(gtx.Ops, colPanel, clip.Rect{Max: gtx.Constraints.Min}.Op())
			return layout.Dimensions{Size: gtx.Constraints.Min}
		},
		func(gtx layout.Context) layout.Dimensions {
			return layout.UniformInset(unit.Dp(6)).Layout(gtx, func(gtx layout.Context) layout.Dimensions {
				label := "Start"
				if st.Running {
					label = "Stopp"
				}
				detail := st.Detail
				if st.Notice != "" {
					detail = st.Notice
				}
				if u.block != "" {
					detail = u.block
				}
				narrow, space, pad := gtx.Constraints.Max.X < gtx.Dp(480), unit.Dp(6), unit.Dp(8)
				if narrow {
					space, pad = 2, 4
				}
				wide := func(w layout.Widget) layout.FlexChild { // im schmalen Fenster weglassen
					if narrow {
						w = func(layout.Context) layout.Dimensions { return layout.Dimensions{} }
					}
					return layout.Rigid(w)
				}
				outLabel, outWarn := outputLabel(st, narrow)
				outColor := colMuted
				if outWarn {
					outColor = colWarn
				} else if st.Speech.Active {
					outColor = colBlue
				}
				langLabel, langWarn := targetLabel(st.Target, narrow)
				langColor := colMuted
				if langWarn {
					langColor = colWarn
				}
				gap := layout.Rigid(layout.Spacer{Width: space}.Layout)
				return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
					layout.Rigid(func(gtx layout.Context) layout.Dimensions { return u.pill(gtx, st.Status) }),
					gap,
					layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
						l := material.Caption(u.th, shorten(detail, 120))
						l.MaxLines = 1
						l.Color = colMuted
						if st.Notice != "" || u.block != "" {
							l.Color = colWarn
						}
						return l.Layout(gtx)
					}),
					gap,
					layout.Rigid(func(gtx layout.Context) layout.Dimensions { return dot(gtx, st.Speaking) }),
					gap,
					wide(func(gtx layout.Context) layout.Dimensions { return meter(gtx, levelFraction(st.Level)) }),
					wide(layout.Spacer{Width: unit.Dp(6)}.Layout),
					layout.Rigid(u.colorButton(&u.langBtn, langLabel, langColor, pad)),
					layout.Rigid(u.colorButton(&u.outBtn, outLabel, outColor, pad)),
					wide(u.smallButton(&u.smaller, "A−")),
					wide(u.smallButton(&u.bigger, "A+")),
					layout.Rigid(u.colorButton(&u.gear, "⚙", color.NRGBA{A: 0xff}, pad)),
					gap,
					layout.Rigid(func(gtx layout.Context) layout.Dimensions {
						b := material.Button(u.th, &u.start, label)
						b.Inset = layout.Inset{Top: 6, Bottom: 6, Left: pad + 4, Right: pad + 4}
						if u.block != "" {
							gtx = gtx.Disabled()
						}
						return b.Layout(gtx)
					}),
				)
			})
		})
}

func (u *ui) smallButton(c *widget.Clickable, txt string) layout.Widget {
	return u.colorButton(c, txt, color.NRGBA{A: 0xff}, 8)
}

func (u *ui) colorButton(c *widget.Clickable, txt string, fg color.NRGBA, pad unit.Dp) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		b := material.Button(u.th, c, txt)
		b.Background = colLine
		b.Color = fg
		b.Inset = layout.Inset{Top: 4, Bottom: 4, Left: pad, Right: pad}
		return layout.Inset{Left: 2}.Layout(gtx, b.Layout)
	}
}

func (u *ui) pill(gtx layout.Context, status string) layout.Dimensions {
	return layout.Background{}.Layout(gtx,
		func(gtx layout.Context) layout.Dimensions {
			r := gtx.Constraints.Min.Y / 2
			paint.FillShape(gtx.Ops, statusColor(status), clip.UniformRRect(image.Rectangle{Max: gtx.Constraints.Min}, r).Op(gtx.Ops))
			return layout.Dimensions{Size: gtx.Constraints.Min}
		},
		func(gtx layout.Context) layout.Dimensions {
			return layout.Inset{Top: 2, Bottom: 2, Left: 8, Right: 8}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
				l := material.Caption(u.th, status)
				l.Color = color.NRGBA{R: 0xff, G: 0xff, B: 0xff, A: 0xff}
				l.Font.Weight = 600
				return l.Layout(gtx)
			})
		})
}

func dot(gtx layout.Context, on bool) layout.Dimensions {
	s := gtx.Dp(10)
	c := colLine
	if on {
		c = colBlue
	}
	paint.FillShape(gtx.Ops, c, clip.UniformRRect(image.Rectangle{Max: image.Pt(s, s)}, s/2).Op(gtx.Ops))
	return layout.Dimensions{Size: image.Pt(s, s)}
}

func meter(gtx layout.Context, f float32) layout.Dimensions {
	w, h := gtx.Dp(60), gtx.Dp(6)
	paint.FillShape(gtx.Ops, colLine, clip.UniformRRect(image.Rectangle{Max: image.Pt(w, h)}, h/2).Op(gtx.Ops))
	if fw := int(f * float32(w)); fw > 0 {
		paint.FillShape(gtx.Ops, colOK, clip.UniformRRect(image.Rectangle{Max: image.Pt(fw, h)}, h/2).Op(gtx.Ops))
	}
	return layout.Dimensions{Size: image.Pt(w, h)}
}

func (u *ui) layoutEntries(gtx layout.Context, st clientcore.State) layout.Dimensions {
	if u.toEnd.Clicked(gtx) {
		u.list.Position.BeforeEnd = false
	}
	if len(st.Entries) == 0 {
		return layout.Center.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			msg := "Noch keine Übersetzung. ⚙ für Quelle und Server, dann „Start“."
			if u.block != "" {
				msg = u.block
			}
			l := material.Body1(u.th, msg)
			l.Color = colMuted
			l.Alignment = text.Middle
			return layout.UniformInset(unit.Dp(16)).Layout(gtx, l.Layout)
		})
	}
	return layout.Stack{Alignment: layout.SE}.Layout(gtx,
		layout.Expanded(func(gtx layout.Context) layout.Dimensions {
			return material.List(u.th, &u.list).Layout(gtx, len(st.Entries), func(gtx layout.Context, i int) layout.Dimensions {
				en := st.Entries[i]
				gtx.Constraints.Min.X = gtx.Constraints.Max.X // volle Breite, sonst rückt der Stack kurze Sätze nach rechts
				body := func(gtx layout.Context) layout.Dimensions {
					return layout.Inset{Top: 4, Bottom: 4, Left: 10, Right: 10}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
						return u.layoutEntry(gtx, en)
					})
				}
				if st.Speech.Playing != en.Seq {
					return body(gtx)
				}
				return layout.Background{}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
					paint.FillShape(gtx.Ops, colPlaying, clip.Rect{Max: gtx.Constraints.Min}.Op())
					return layout.Dimensions{Size: gtx.Constraints.Min}
				}, body)
			})
		}),
		layout.Stacked(func(gtx layout.Context) layout.Dimensions {
			if !u.list.Position.BeforeEnd {
				return layout.Dimensions{}
			}
			return layout.UniformInset(unit.Dp(12)).Layout(gtx, material.Button(u.th, &u.toEnd, "↓ ans Ende").Layout)
		}),
	)
}

// layoutEntry zeichnet einen Satz, darunter klein den Originaltext und ggf. „nicht vorgelesen“.
func (u *ui) layoutEntry(gtx layout.Context, en clientcore.Entry) layout.Dimensions {
	return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			gtx.Locale.Language = en.Lang // Schriften mit mehreren Glyphenformen (z. B. Chinesisch/Japanisch) wählen danach
			l := material.Label(u.th, unit.Sp(u.font), en.Text)
			return l.Layout(gtx)
		}),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			if en.Original == "" {
				return layout.Dimensions{}
			}
			l := material.Label(u.th, unit.Sp(u.font*0.6), en.Original)
			l.Color = colMuted
			return l.Layout(gtx)
		}),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			if !en.SpeechSkipped {
				return layout.Dimensions{}
			}
			l := material.Caption(u.th, "nicht vorgelesen")
			l.Color = colWarn
			return l.Layout(gtx)
		}),
	)
}

// layoutOutput ist die Auswahl des Ausgabegeräts. Sie füllt das ganze Fenster: Ein aufgeklapptes Menü hätte bei
// 220×110 keinen Platz. „Zurück“ steht oben, damit es auch dann ohne Scrollen erreichbar ist.
func (u *ui) layoutOutput(gtx layout.Context) layout.Dimensions {
	if u.outBack.Clicked(gtx) {
		u.output = false
	}
	if u.spOn.Update(gtx) || u.spDevice.Update(gtx) {
		u.applySpeech()
	}
	if u.spRefresh.Clicked(gtx) {
		u.e.OutputDevices()
		st := u.e.State()
		u.mu.Lock()
		u.st = st
		u.mu.Unlock()
		u.applySpeech() // Gerät wieder da oder weg: Sperre neu bewerten
	}
	st, th := u.state(), u.th
	_, warn := outputLabel(st, true)
	ws := []layout.Widget{
		func(gtx layout.Context) layout.Dimensions {
			return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
				layout.Rigid(u.smallButton(&u.outBack, "← Zurück")),
				layout.Rigid(u.smallButton(&u.spRefresh, "↻ neu einlesen")))
		},
		material.CheckBox(th, &u.spOn, "Übersetzung vorlesen").Layout,
		func(gtx layout.Context) layout.Dimensions {
			l := material.Caption(th, speechInfo(st))
			l.Color = colMuted
			if warn {
				l.Color = colWarn
			}
			return l.Layout(gtx)
		},
	}
	for _, c := range outputChoices(st.OutputDevices, enumValue(u.spDevice.Value)) {
		ws = append(ws, material.RadioButton(th, &u.spDevice, c.key, c.label).Layout)
	}
	return layout.UniformInset(unit.Dp(6)).Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		return material.List(th, &u.outList).Layout(gtx, len(ws), func(gtx layout.Context, i int) layout.Dimensions { return ws[i](gtx) })
	})
}

// layoutTarget ist die Auswahl der Zielsprache, aus demselben Grund wie layoutOutput über das ganze Fenster.
func (u *ui) layoutTarget(gtx layout.Context) layout.Dimensions {
	if u.langBack.Clicked(gtx) {
		u.target = false
	}
	if u.lang.Update(gtx) {
		code := u.lang.Value
		go func() { _ = u.e.SetTargetLang(code) }() // Netz: nicht im UI-Thread
	} else {
		u.lang.Value = u.state().Target.Wanted
	}
	st, th := u.state(), u.th
	ws := []layout.Widget{
		func(gtx layout.Context) layout.Dimensions {
			return layout.Flex{}.Layout(gtx, layout.Rigid(u.smallButton(&u.langBack, "← Zurück")))
		},
		func(gtx layout.Context) layout.Dimensions {
			l := material.Caption(th, targetInfo(st.Target))
			l.Color = colMuted
			if st.Target.Hint != "" {
				l.Color = colWarn
			}
			return l.Layout(gtx)
		},
	}
	for _, c := range targetChoices(st.Target) {
		ws = append(ws, material.RadioButton(th, &u.lang, c.key, c.label).Layout)
	}
	return layout.UniformInset(unit.Dp(6)).Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		return material.List(th, &u.langList).Layout(gtx, len(ws), func(gtx layout.Context, i int) layout.Dimensions { return ws[i](gtx) })
	})
}

func (u *ui) layoutSettings(gtx layout.Context) layout.Dimensions {
	if u.refresh.Clicked(gtx) {
		u.e.RefreshDevices()
		st := u.e.State()
		u.mu.Lock()
		u.st = st
		u.mu.Unlock()
	}
	if u.spVoice.Update(gtx) {
		u.applySpeech()
	}
	if u.spVol.Update(gtx) {
		u.volDirty = true
	}
	if u.volDirty && !u.spVol.Dragging() {
		u.volDirty = false
		u.applySpeech()
	}
	if u.openDir.Clicked(gtx) {
		go func() { _ = u.e.OpenTranscriptDir() }()
	}
	if u.back.Clicked(gtx) {
		u.settings = false
	}
	if u.save.Clicked(gtx) {
		c := u.currentConfig()
		_ = u.e.SetConfig(c)
		if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
			u.w.Option(app.TopMost(c.Window.TopMost))
		}
		u.settings = false
	}
	st := u.state()
	th := u.th
	section := func(t string) layout.Widget {
		return func(gtx layout.Context) layout.Dimensions {
			return layout.Inset{Top: 12, Bottom: 4}.Layout(gtx, material.Subtitle2(th, t).Layout)
		}
	}
	field := func(ed *widget.Editor, hint string) layout.Widget {
		return func(gtx layout.Context) layout.Dimensions {
			return widget.Border{Color: colLine, CornerRadius: unit.Dp(4), Width: unit.Dp(1)}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
				return layout.UniformInset(unit.Dp(6)).Layout(gtx, material.Editor(th, ed, hint).Layout)
			})
		}
	}
	ws := []layout.Widget{
		material.H6(th, "Einstellungen").Layout,
		section("Server"),
		field(&u.server, "ws://server:8090/ws"),
		section("Quelle (Lautsprecher-Mitschnitt)"),
	}
	for _, d := range st.Devices {
		ws = append(ws, material.RadioButton(th, &u.device, d.ID, d.Name).Layout)
	}
	if len(st.Devices) == 0 {
		ws = append(ws, material.Body2(th, "keine Quelle gefunden").Layout)
	}
	ws = append(ws, u.smallButton(&u.refresh, "↻ Quellen neu einlesen"))
	if st.ExcludeOwnAvailable {
		ws = append(ws,
			material.CheckBox(th, &u.excludeOwn, "Eigene Sprachausgabe nicht aufnehmen (experimentell, gilt ab dem nächsten Start)").Layout,
			func(gtx layout.Context) layout.Dimensions {
				l := material.Caption(th, "Nur mit dem Standardgerät als Quelle. Nimmt dann alle Ausgabegeräte auf, nicht nur dieses.")
				l.Color = colMuted
				return l.Layout(gtx)
			})
	}
	ws = append(ws,
		section("Mitschrift (lokale Log-Datei, gilt ab dem nächsten Start)"),
		material.CheckBox(th, &u.trOn, "mitschreiben").Layout,
		material.CheckBox(th, &u.trText, "Text (.txt)").Layout,
		material.CheckBox(th, &u.trJSONL, "JSONL").Layout,
		material.CheckBox(th, &u.trOrig, "mit Originaltext").Layout,
		field(&u.trDir, "Ordner (leer = "+st.TranscriptDir+")"),
		u.smallButton(&u.openDir, "Ordner öffnen"),
		section("Sprachausgabe (wirkt sofort, Gerät und Ein/Aus unter ♪ bzw. F3)"),
		func(gtx layout.Context) layout.Dimensions {
			return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
				layout.Rigid(material.Body2(th, "Lautstärke ").Layout),
				layout.Flexed(1, material.Slider(th, &u.spVol).Layout))
		},
		material.Body2(th, "Stimme (Auswahl nach dem Verbinden):").Layout,
		material.RadioButton(th, &u.spVoice, "-", "Vorgabe des Servers").Layout)
	for _, v := range st.Speech.Voices {
		ws = append(ws, material.RadioButton(th, &u.spVoice, v, v).Layout)
	}
	ws = append(ws,
		section("Fenster"),
		material.CheckBox(th, &u.showHeader, "Kopfzeile anzeigen (F2)").Layout,
		material.CheckBox(th, &u.fitWidth, "Schriftgröße folgt der Fensterbreite (sonst Strg +/−, A−/A+)").Layout,
	)
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		ws = append(ws, material.CheckBox(th, &u.topMost, "immer im Vordergrund").Layout)
	}
	ws = append(ws,
		layout.Spacer{Height: unit.Dp(12)}.Layout,
		func(gtx layout.Context) layout.Dimensions {
			return layout.Flex{}.Layout(gtx,
				layout.Rigid(material.Button(th, &u.save, "Übernehmen").Layout),
				layout.Rigid(layout.Spacer{Width: unit.Dp(8)}.Layout),
				layout.Rigid(u.smallButton(&u.back, "Zurück")),
			)
		},
		func(gtx layout.Context) layout.Dimensions {
			l := material.Caption(th, "Client "+st.Version+" · Konfiguration: "+u.e.Dir())
			l.Color = colMuted
			return layout.Inset{Top: 12}.Layout(gtx, l.Layout)
		},
	)
	return layout.UniformInset(unit.Dp(12)).Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		return material.List(th, &u.setList).Layout(gtx, len(ws), func(gtx layout.Context, i int) layout.Dimensions { return ws[i](gtx) })
	})
}

package main

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/textinput"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/glamour"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

const (
	cacheTTL    = 10 * time.Minute
	debounce    = 150 * time.Millisecond
	chordWindow = 600 * time.Millisecond
	dailyRows   = 5 // content rows under the Daily rule
	hourlyRows  = 4 // content rows under the Hourly rule
	hoursShown  = 24
)

// Railscasts palette on neutral dark focus (design option A): sand-yellow
// temperatures, steel-blue lows and rain, rust-orange accent, grey labels.
var (
	cAccent = lipgloss.Color("#cc7833") // rust orange: title, focus, selection, cursor
	cMuted  = lipgloss.Color("#a09a94") // grey labels
	cSubtle = lipgloss.Color("#e6e1dc") // conditions text
	cBorder = lipgloss.Color("#4b5563") // rules, empty bar track
	cBlue   = lipgloss.Color("#6d9cbe") // steel blue: lows, rain
	cCyan   = lipgloss.Color("#6d9cbe")
	cGreen  = lipgloss.Color("#a5c261")
	cYellow = lipgloss.Color("#ffc66d") // sand yellow: temperatures
	cRed    = lipgloss.Color("#da4939")
	cPurple = lipgloss.Color("#b6b3eb")
	cWhite  = lipgloss.Color("#ffffff")
	cSelBg  = lipgloss.Color("#1f1f1f") // selected day, inside the #2b2b2b focus
	cDark   = lipgloss.Color("#1f1f1f")

	sMuted   = lipgloss.NewStyle().Foreground(cMuted)
	sSubtle  = lipgloss.NewStyle().Foreground(cSubtle)
	sAccent  = lipgloss.NewStyle().Foreground(cAccent).Bold(true)
	sTitle   = lipgloss.NewStyle().Bold(true).Foreground(cAccent)
	sSection = lipgloss.NewStyle().Foreground(cMuted).Bold(true)
	sOK      = lipgloss.NewStyle().Foreground(cGreen)
	sErr     = lipgloss.NewStyle().Foreground(cRed)
	sSel     = lipgloss.NewStyle().Bold(true).Foreground(cWhite)
)

const helpText = `Moving
  j / k            pane down / up (Daily, Hourly, Chat)
  h / l            Daily: day   Hourly: hour
  gg / G           first / last (day, hour or chat)
  ctrl-d / ctrl-u  Hourly: 6 hours   Chat: half page
  [ / ]            previous / next city
  tab / ctrl-w     next pane      1 2 3  jump to pane

Actions
  i / a            ask AI          A  quick briefing
  ctrl-c           stop AI answer
  /                add city        dd delete city
  r                refresh         u  °C ⇄ °F
  :                command line    ?  help   q quit

Commands
  :add <city>   :del   :units   :refresh   :clear (chat)
  :backend aichat|deepseek      :model <name>   :q

Inputs: enter = send / run, esc = back to normal mode`

const briefingQ = "Give me a quick briefing for today and tomorrow: what to wear, umbrella or not, best time to be outside."

type pane int

const (
	paneDaily pane = iota
	paneHourly
	paneChat
)

type cacheEntry struct {
	at     time.Time
	metric bool
	f      *Forecast
}

type (
	wxMsg struct {
		key    string
		metric bool
		f      *Forecast
		err    error
	}
	geoMsg struct {
		q   string
		loc *Location
		err error
	}
	debounceMsg struct{ seq int }
	refreshMsg  struct{}
)

type model struct {
	cfg   Config
	city  int
	day   int
	hour  int // cursor within the day's hour list
	focus pane
	cache map[string]cacheEntry
	seq   int

	chatVP   viewport.Model
	aiInput  textinput.Model
	cmdInput textinput.Model
	cmdKind  string // "", "/", ":", "ai"

	pendKey string
	pendAt  time.Time

	hist       []qa
	transcript string
	aiBlock    string
	answer     string
	aiBusy     bool
	aiID       int
	aiCancel   context.CancelFunc
	aiCh       <-chan aiEvent
	aiQ        string
	lastRender time.Time

	status    string
	statusErr bool
	help      bool
	w, h      int
	mdR       *glamour.TermRenderer
	mdW       int
}

func newModel(cfg Config) model {
	ai := textinput.New()
	ai.Prompt = sAccent.Render("ask›") + " "
	ai.Placeholder = "ask about the weather…  (i)"
	ai.PlaceholderStyle = sMuted
	cmd := textinput.New()
	m := model{cfg: cfg, cache: map[string]cacheEntry{}, aiInput: ai, cmdInput: cmd, chatVP: viewport.New(0, 0)}
	m.resetTranscript()
	return m
}

func (m *model) resetTranscript() {
	m.transcript = "*Press* `i` *to ask about the weather,* `A` *for a quick briefing.*\n"
}

func refreshTick() tea.Cmd {
	return tea.Tick(cacheTTL, func(time.Time) tea.Msg { return refreshMsg{} })
}

func (m model) Init() tea.Cmd {
	cmds := []tea.Cmd{refreshTick()}
	if len(m.cfg.Locations) > 0 {
		cmds = append(cmds, fetchCmd(m.cfg.Locations[0], m.cfg.Metric))
	}
	return tea.Batch(cmds...)
}

// ───────────────────────── state helpers ─────────────────────────

func (m *model) setStatus(s string, isErr bool) { m.status, m.statusErr = s, isErr }

func (m *model) curLoc() *Location {
	if len(m.cfg.Locations) == 0 {
		return nil
	}
	m.city = max(0, min(m.city, len(m.cfg.Locations)-1))
	return &m.cfg.Locations[m.city]
}

func (m *model) curData() (*Location, *Forecast) {
	loc := m.curLoc()
	if loc == nil {
		return nil, nil
	}
	e, ok := m.cache[loc.Key()]
	if !ok || e.metric != m.cfg.Metric {
		return loc, nil
	}
	return loc, e.f
}

func fetchCmd(loc Location, metric bool) tea.Cmd {
	return func() tea.Msg {
		f, err := fetchForecast(loc, metric)
		return wxMsg{key: loc.Key(), metric: metric, f: f, err: err}
	}
}

func (m *model) ensureWeather(force bool) tea.Cmd {
	loc := m.curLoc()
	if loc == nil {
		return nil
	}
	if e, ok := m.cache[loc.Key()]; ok && !force && e.metric == m.cfg.Metric && time.Since(e.at) < cacheTTL {
		return nil
	}
	m.setStatus("fetching "+loc.Label()+"…", false)
	return fetchCmd(*loc, m.cfg.Metric)
}

// dayHours returns the hourly indices shown for the selected day:
// today starts at the current hour, other days run 00–23.
func (m *model) dayHours(f *Forecast) []int {
	s := m.day * 24
	if m.day == 0 {
		s = hourStart(f)
	}
	var idx []int
	for i := s; i < s+hoursShown && i < len(f.Hourly.Time); i++ {
		idx = append(idx, i)
	}
	return idx
}

func (m *model) setCity(c int) tea.Cmd {
	n := len(m.cfg.Locations)
	if n == 0 {
		return nil
	}
	c = (c%n + n) % n
	if c == m.city {
		return nil
	}
	m.city = c
	m.seq++
	seq := m.seq
	return tea.Tick(debounce, func(time.Time) tea.Msg { return debounceMsg{seq} })
}

func (m *model) setDay(d int) {
	m.day = max(0, min(d, 6))
	m.hour = 0
}

func (m *model) setHour(h int) {
	m.hour = max(0, min(h, hoursShown-1))
}

// ───────────────────────── update ─────────────────────────

func (m model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.w, m.h = msg.Width, msg.Height
		m.layout()
		m.renderAI()
		return m, nil

	case tea.KeyMsg:
		if m.help {
			switch msg.String() {
			case "esc", "q", "?", "enter":
				m.help = false
			}
			return m, nil
		}
		if m.cmdKind != "" {
			return m.updateInput(msg)
		}
		return m.updateNormal(msg)

	case debounceMsg:
		if msg.seq == m.seq {
			return m, m.ensureWeather(false)
		}

	case refreshMsg:
		return m, tea.Batch(m.ensureWeather(true), refreshTick())

	case wxMsg:
		if msg.err != nil {
			m.setStatus("weather fetch failed: "+msg.err.Error(), true)
			return m, nil
		}
		m.cache[msg.key] = cacheEntry{at: time.Now(), metric: msg.metric, f: msg.f}
		if loc := m.curLoc(); loc != nil && loc.Key() == msg.key && msg.metric == m.cfg.Metric {
			m.setStatus("updated "+clock(msg.f.Current.Time)+" local", false)
		}

	case geoMsg:
		return m, m.handleGeo(msg)

	case aiEvent:
		return m, m.handleAI(msg)
	}
	return m, nil
}

func (m *model) activeInput() *textinput.Model {
	if m.cmdKind == "ai" {
		return &m.aiInput
	}
	return &m.cmdInput
}

func (m model) updateNormal(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	// Fast typing can arrive as one multi-rune event ("dd", "gg"): replay it key by key.
	if msg.Type == tea.KeyRunes && len(msg.Runes) > 1 && !msg.Paste {
		var cmds []tea.Cmd
		var cur tea.Model = m
		for i, r := range msg.Runes {
			var cmd tea.Cmd
			cur, cmd = cur.(model).updateNormal(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
			cmds = append(cmds, cmd)
			if c := cur.(model); c.cmdKind != "" { // rest of the burst is typed into the input
				if rest := msg.Runes[i+1:]; len(rest) > 0 {
					in := c.activeInput()
					*in, cmd = in.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: rest})
					cmds = append(cmds, cmd)
				}
				return c, tea.Batch(cmds...)
			} else if c.help {
				break
			}
		}
		return cur, tea.Batch(cmds...)
	}

	k := msg.String()
	prevKey, prevAt := m.pendKey, m.pendAt
	m.pendKey = ""
	chord := func(key string) bool {
		if prevKey == key && time.Since(prevAt) < chordWindow {
			return true
		}
		m.pendKey, m.pendAt = key, time.Now()
		return false
	}

	switch k {
	case "j", "down":
		m.focus = min(m.focus+1, paneChat)
	case "k", "up":
		m.focus = max(m.focus-1, paneDaily)
	case "h", "left":
		m.horizontal(-1)
	case "l", "right":
		m.horizontal(1)
	case "g":
		if chord("g") {
			m.edge(-1)
		}
	case "G", "end":
		m.edge(1)
	case "home":
		m.edge(-1)
	case "ctrl+d", "pgdown":
		switch m.focus {
		case paneChat:
			m.chatVP.HalfPageDown()
		case paneHourly:
			m.setHour(m.hour + 6)
		}
	case "ctrl+u", "pgup":
		switch m.focus {
		case paneChat:
			m.chatVP.HalfPageUp()
		case paneHourly:
			m.setHour(m.hour - 6)
		}
	case "[":
		return m, m.setCity(m.city - 1)
	case "]":
		return m, m.setCity(m.city + 1)
	case "tab", "ctrl+w":
		m.focus = (m.focus + 1) % 3
	case "shift+tab":
		m.focus = (m.focus + 2) % 3
	case "1", "2", "3":
		m.focus = pane(k[0] - '1')
	case "/", ":":
		return m, m.openInput(k)
	case "i", "a":
		return m, m.openInput("ai")
	case "A":
		return m, m.ask(briefingQ)
	case "d":
		if chord("d") {
			return m, m.deleteLoc()
		}
	case "r":
		return m, m.ensureWeather(true)
	case "u":
		return m, m.toggleUnits()
	case "?":
		m.help = true
	case "q":
		m.stopAI()
		return m, tea.Quit
	case "ctrl+c":
		m.cancelAI()
	}
	return m, nil
}

// horizontal handles h/l: day in Daily, hour in Hourly, nothing in Chat.
func (m *model) horizontal(n int) {
	switch m.focus {
	case paneDaily:
		m.setDay(m.day + n)
	case paneHourly:
		m.setHour(m.hour + n)
	}
}

func (m *model) edge(n int) {
	switch m.focus {
	case paneChat:
		if n > 0 {
			m.chatVP.GotoBottom()
		} else {
			m.chatVP.GotoTop()
		}
	case paneDaily:
		if n > 0 {
			m.setDay(6)
		} else {
			m.setDay(0)
		}
	default:
		if n > 0 {
			m.setHour(hoursShown - 1)
		} else {
			m.setHour(0)
		}
	}
}

func (m model) updateInput(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc":
		m.closeInput()
		return m, nil
	case "ctrl+c":
		if m.aiBusy {
			m.cancelAI()
		} else {
			m.closeInput()
		}
		return m, nil
	case "enter":
		kind := m.cmdKind
		in := m.activeInput()
		text := strings.TrimSpace(in.Value())
		in.SetValue("")
		m.closeInput()
		if text == "" {
			return m, nil
		}
		switch kind {
		case "ai":
			return m, m.ask(text)
		case "/":
			return m, m.addCity(text)
		default:
			return m, m.runCommand(text)
		}
	}
	in := m.activeInput()
	var cmd tea.Cmd
	*in, cmd = in.Update(msg)
	return m, cmd
}

func (m *model) openInput(kind string) tea.Cmd {
	m.cmdKind = kind
	if kind == "ai" {
		m.focus = paneChat
		return m.aiInput.Focus()
	}
	m.cmdInput.SetValue("")
	if kind == "/" {
		m.cmdInput.Prompt, m.cmdInput.Placeholder = "/", "city name…"
	} else {
		m.cmdInput.Prompt, m.cmdInput.Placeholder = ":", "add, del, units, refresh, backend, model, clear, q"
	}
	m.cmdInput.Width = max(10, m.w-3)
	return m.cmdInput.Focus()
}

func (m *model) closeInput() {
	m.cmdKind = ""
	m.aiInput.Blur()
	m.cmdInput.Blur()
}

// ───────────────────────── actions ─────────────────────────

func (m *model) toggleUnits() tea.Cmd {
	m.cfg.Metric = !m.cfg.Metric
	m.save()
	return m.ensureWeather(false)
}

func (m *model) save() {
	if err := m.cfg.save(); err != nil {
		m.setStatus("config save failed: "+err.Error(), true)
	}
}

func (m *model) deleteLoc() tea.Cmd {
	loc := m.curLoc()
	if loc == nil {
		return nil
	}
	label := loc.Label()
	m.cfg.Locations = append(m.cfg.Locations[:m.city], m.cfg.Locations[m.city+1:]...)
	m.save()
	m.setStatus("deleted "+label, false)
	m.curLoc() // clamp
	return m.ensureWeather(false)
}

func (m *model) addCity(q string) tea.Cmd {
	m.setStatus("searching "+q+"…", false)
	return func() tea.Msg {
		loc, err := geocode(q)
		return geoMsg{q: q, loc: loc, err: err}
	}
}

func (m *model) handleGeo(msg geoMsg) tea.Cmd {
	switch {
	case msg.err != nil:
		m.setStatus("geocode failed: "+msg.err.Error(), true)
		return nil
	case msg.loc == nil:
		m.setStatus(fmt.Sprintf("no city found for '%s'", msg.q), true)
		return nil
	}
	for i, l := range m.cfg.Locations {
		if l.Key() == msg.loc.Key() {
			m.city = i
			cmd := m.ensureWeather(false)
			m.setStatus(l.Label()+" already saved", false)
			return cmd
		}
	}
	m.cfg.Locations = append(m.cfg.Locations, *msg.loc)
	m.save()
	m.city = len(m.cfg.Locations) - 1
	cmd := m.ensureWeather(false)
	m.setStatus("added "+msg.loc.Label(), false)
	return cmd
}

func (m *model) runCommand(text string) tea.Cmd {
	name, arg, _ := strings.Cut(text, " ")
	arg = strings.TrimSpace(arg)
	switch {
	case name == "q" || name == "q!" || name == "quit" || name == "wq" || name == "x":
		m.stopAI()
		return tea.Quit
	case (name == "add" || name == "e") && arg != "":
		return m.addCity(arg)
	case name == "del" || name == "d" || name == "delete":
		return m.deleteLoc()
	case name == "units" || name == "u":
		return m.toggleUnits()
	case name == "refresh" || name == "r":
		return m.ensureWeather(true)
	case name == "clear" || name == "c":
		m.cancelAI()
		m.hist = nil
		m.resetTranscript()
		m.renderAI()
	case name == "backend" || name == "b":
		if _, ok := backends[arg]; !ok {
			m.setStatus("backends: aichat, deepseek", true)
			return nil
		}
		m.cfg.Backend = arg
		m.save()
		m.setStatus("backend = "+arg, false)
	case (name == "model" || name == "m") && arg != "":
		m.cfg.Model = arg
		m.save()
		m.setStatus("model = "+arg, false)
	case name == "help" || name == "h":
		m.help = true
	default:
		m.setStatus("unknown command: "+text, true)
	}
	return nil
}

// ───────────────────────── AI ─────────────────────────

func waitAI(ch <-chan aiEvent) tea.Cmd {
	return func() tea.Msg {
		ev, ok := <-ch
		if !ok {
			return nil
		}
		return ev
	}
}

func (m *model) ask(q string) tea.Cmd {
	loc, f := m.curData()
	if f == nil {
		m.setStatus("no weather loaded yet", true)
		return nil
	}
	m.cancelAI()
	m.aiID++
	ctx, cancel := context.WithCancel(context.Background())
	m.aiCancel, m.aiBusy, m.aiQ, m.answer = cancel, true, q, ""
	m.aiBlock = fmt.Sprintf("\n\n**› %s** · *%s*\n\n", q, loc.Label())
	wctx := weatherContext(*loc, f)
	if m.day < len(f.Daily.Time) {
		wctx += fmt.Sprintf("\nThe user is currently looking at %s in the app.\n", f.Daily.Time[m.day])
	}
	m.aiCh = startAI(ctx, m.aiID, m.cfg.Backend, m.cfg.Model, wctx, m.hist, q)
	m.setStatus("streaming answer…  ctrl-c stops", false)
	m.renderAI()
	return waitAI(m.aiCh)
}

func (m *model) handleAI(ev aiEvent) tea.Cmd {
	if ev.id != m.aiID || !m.aiBusy {
		return nil // stale stream from a cancelled question
	}
	if !ev.done {
		m.answer += ev.chunk
		if time.Since(m.lastRender) > 80*time.Millisecond {
			m.renderAI()
		}
		return waitAI(m.aiCh)
	}
	switch {
	case errors.Is(ev.err, context.Canceled):
		m.finishAI("\n\n*[cancelled]*")
	case ev.err != nil:
		m.finishAI("\n\n**error:**\n\n```\n" + ev.err.Error() + "\n```")
		m.setStatus("AI request failed", true)
	default:
		m.hist = append(m.hist, qa{m.aiQ, strings.TrimSpace(m.answer)})
		m.finishAI("")
		m.setStatus("", false)
	}
	return nil
}

func (m *model) finishAI(suffix string) {
	if m.aiCancel != nil {
		m.aiCancel()
	}
	m.transcript += m.aiBlock + m.answer + suffix + "\n"
	m.aiBusy, m.aiBlock, m.answer, m.aiCancel = false, "", "", nil
	m.renderAI()
}

func (m *model) cancelAI() {
	if !m.aiBusy {
		return
	}
	m.finishAI("\n\n*[cancelled]*")
	m.setStatus("cancelled", false)
}

func (m *model) stopAI() {
	if m.aiCancel != nil {
		m.aiCancel()
	}
}

// ───────────────────────── layout & rendering ─────────────────────────

// chatRows is what the chat section gets: the rest of the screen after the
// top line, the Daily and Hourly sections (rules and blank lines between) and
// the footer.
func (m *model) chatRows() int { return max(3, m.h-2-(1+dailyRows)-1-(1+hourlyRows)-1-1-2) }

func (m *model) layout() {
	m.chatVP.Width = max(1, m.w-2)
	m.chatVP.Height = max(1, m.chatRows()-1) // the ask line under it
	m.aiInput.Width = max(10, m.w-10)
}

func (m *model) renderAI() {
	md := m.transcript
	if m.aiBusy {
		md += m.aiBlock + m.answer + " ▌"
	}
	w := m.chatVP.Width
	if w < 10 {
		return
	}
	if m.mdR == nil || m.mdW != w {
		r, err := glamour.NewTermRenderer(glamour.WithStandardStyle("dark"), glamour.WithWordWrap(w-4))
		if err == nil {
			m.mdR, m.mdW = r, w
		}
	}
	out := md
	if m.mdR != nil {
		if s, err := m.mdR.Render(md); err == nil {
			out = strings.Trim(s, "\n")
		}
	}
	m.chatVP.SetContent(out)
	m.chatVP.GotoBottom()
	m.lastRender = time.Now()
}

// tempColor is the widget's: every temperature in yellow.
func tempColor(float64, bool) lipgloss.Color { return cYellow }

// Rain is what matters most, so it is drawn loudest: likely rain (50%+)
// as a solid aqua block with dark text, possible rain (20–49%) bold aqua,
// unlikely rain plain grey.
var (
	sRainLikely   = lipgloss.NewStyle().Background(cBlue).Foreground(cDark).Bold(true)
	sRainPossible = lipgloss.NewStyle().Foreground(cBlue).Bold(true)
	sRainNo       = lipgloss.NewStyle().Foreground(cMuted)
)

func rainStyle(p float64) lipgloss.Style {
	switch {
	case p >= 50:
		return sRainLikely
	case p >= 20:
		return sRainPossible
	}
	return sRainNo
}

// rainChip is "☂ 80%" styled by how likely rain is (padded into a block
// when likely, so it reads as a chip).
func rainChip(p float64) seg {
	txt := fmt.Sprintf("☂ %.0f%%", p)
	if p >= 50 {
		txt = " " + txt + " "
	}
	return seg{txt, rainStyle(p)}
}

func iconColor(icon string) lipgloss.Color {
	switch icon {
	case "🌞", "⚡":
		return cYellow
	case "🌙":
		return cPurple
	case "☔", "💧":
		return cBlue
	case "⛄":
		return cCyan
	}
	return cSubtle
}

// padR pads to a display width, truncating if needed.
func padR(s string, w int) string {
	s = ansi.Truncate(s, w, "…")
	return s + strings.Repeat(" ", max(0, w-lipgloss.Width(s)))
}

func center(s string, w int) string {
	s = ansi.Truncate(s, w, "")
	gap := max(0, w-lipgloss.Width(s))
	return strings.Repeat(" ", gap/2) + s + strings.Repeat(" ", gap-gap/2)
}

// seg is one styled run of text. Cells are built from segs so the selection
// (bold, cSelBg) can be applied to every run (nested ANSI resets would drop it).
type seg struct {
	s  string
	st lipgloss.Style
}

func fgs(c lipgloss.Color, s string) seg { return seg{s, lipgloss.NewStyle().Foreground(c)} }
func plain(s string) seg                 { return seg{s, lipgloss.NewStyle()} }

func cell(segs []seg, w int, sel bool, centered bool) string {
	total := 0
	for _, s := range segs {
		total += lipgloss.Width(s.s)
	}
	gap := max(0, w-total)
	lpad := 0
	if centered {
		lpad = gap / 2
	}
	all := append([]seg{plain(strings.Repeat(" ", lpad))}, segs...)
	all = append(all, plain(strings.Repeat(" ", gap-lpad)))
	var b strings.Builder
	used := 0
	for _, s := range all {
		txt := s.s
		if used+lipgloss.Width(txt) > w {
			txt = ansi.Truncate(txt, max(0, w-used), "")
		}
		used += lipgloss.Width(txt)
		st := s.st
		if sel {
			st = st.Bold(true)
			if _, none := st.GetBackground().(lipgloss.NoColor); none {
				st = st.Background(cSelBg)
			}
		}
		if txt != "" {
			b.WriteString(st.Render(txt))
		}
	}
	return b.String()
}

// degree strips the C/F from "°C" so compact cells show just "19°".
func degree(unit string) string {
	return strings.TrimRight(unit, "CF")
}

func (m *model) dailyView(f *Forecast, W int) string {
	d := f.Daily
	n := min(7, len(d.Time))
	if n == 0 {
		return ""
	}
	lo, hi := math.Inf(1), math.Inf(-1)
	for i := 0; i < n; i++ {
		lo, hi = math.Min(lo, at(d.Min, i)), math.Max(hi, at(d.Max, i))
	}
	cw := W / n
	deg := degree(f.TempUnit())
	rows := make([]strings.Builder, 6)
	for i := 0; i < n; i++ {
		sel := i == m.day
		w := cw
		if i == n-1 {
			w = W - cw*(n-1)
		}
		inner := w - 2 // leading space + column gap
		name := "Today"
		if i > 0 {
			t, _ := time.Parse("2006-01-02", d.Time[i])
			name = t.Format("Mon 02")
		}
		mn, mx, pp := at(d.Min, i), at(d.Max, i), at(d.PrecipProb, i)
		icon, desc := wmo(at(d.Code, i), 1)
		nameSt := lipgloss.NewStyle().Bold(true)
		if sel {
			nameSt = nameSt.Foreground(cAccent)
		}
		sep := " / "
		if inner < 11 {
			sep = "/"
		}
		// range bar on a week-wide scale
		bw := max(3, inner-1)
		scale := func(t float64) int { return int(float64(bw) * (t - lo) / math.Max(hi-lo, 1e-9)) }
		a := min(scale(mn), bw-1)
		z := max(a+1, min(bw, scale(mx)))
		bar := []seg{
			fgs(cBorder, strings.Repeat("─", a)),
			fgs(tempColor((mn+mx)/2, m.cfg.Metric), strings.Repeat("━", z-a)),
			fgs(cBorder, strings.Repeat("─", bw-z)),
		}
		lines := [][]seg{
			{seg{name, nameSt}},
			{fgs(iconColor(icon), icon), plain("  "), rainChip(pp)},
			{fgs(cSubtle, ansi.Truncate(desc, inner, "…"))},
			{
				seg{fmt.Sprintf("%.0f%s", mx, deg), lipgloss.NewStyle().Foreground(tempColor(mx, m.cfg.Metric)).Bold(true)},
				fgs(cMuted, sep),
				fgs(cBlue, fmt.Sprintf("%.0f%s", mn, deg)),
			},
			bar,
		}
		for r, l := range lines {
			lead := plain(" ")
			if sel && r == 0 {
				lead = fgs(cAccent, "▸")
			}
			rows[r].WriteString(cell(append([]seg{lead}, l...), w-1, sel, false) + " ")
		}
	}
	out := make([]string, len(rows))
	for i := range rows {
		out[i] = rows[i].String()
	}
	return strings.Join(out, "\n")
}

func (m *model) hourlyView(f *Forecast, W int) string {
	h := f.Hourly
	idx := m.dayHours(f)
	if len(idx) == 0 {
		return sMuted.Render("no hourly data")
	}
	m.hour = min(m.hour, len(idx)-1)
	const labelW = 6
	cw := max(4, (W-labelW)/len(idx)) // narrower terminals scroll the hour window
	nvis := max(1, min(len(idx), (W-labelW)/cw))
	start := 0
	if m.hour >= nvis {
		start = m.hour - nvis + 1
	}
	vis := idx[start : start+nvis]
	deg := degree(f.TempUnit())
	labels := []string{"time", "sky", "temp", "rain"}
	rows := make([]strings.Builder, len(labels))
	for r, l := range labels {
		rows[r].WriteString(sMuted.Render(padR(l, labelW)))
	}
	for c, i := range vis {
		sel := start+c == m.hour
		t, pp := at(h.Temp, i), at(h.PrecipProb, i)
		col := tempColor(t, m.cfg.Metric)
		rows[2].WriteString(cell([]seg{fgs(col, fmt.Sprintf("%.0f%s", t, deg))}, cw, false, true))
		hh := clock(h.Time[i])[:2]
		if sel {
			rows[0].WriteString(lipgloss.NewStyle().Foreground(cDark).Background(cAccent).Bold(true).Render(center(hh, cw)))
		} else {
			tc := cSubtle
			if hh == "00" {
				tc = cAccent
			}
			rows[0].WriteString(cell([]seg{fgs(tc, hh)}, cw, false, true))
		}
		icon, _ := wmo(at(h.Code, i), at(h.IsDay, i))
		rows[1].WriteString(cell([]seg{fgs(iconColor(icon), icon)}, cw, false, true))
		rain := "·"
		if pp > 0 {
			rain = fmt.Sprintf("%.0f%%", pp)
		}
		rows[3].WriteString(rainStyle(pp).Render(center(rain, cw)))
	}
	out := make([]string, len(rows))
	for i := range rows {
		out[i] = rows[i].String()
	}
	return strings.Join(out, "\n")
}

// focusBg tints the focused section: a neutral step darker than the
// terminal's #393939 (design option A).
const focusBg = "\x1b[48;2;43;43;43m" // #2b2b2b

// section is mailsync's look: a " name ───" rule (bold grey, blue when
// focused) over its rows, which are padded or cut to exactly rows lines.
// The focused section's lines get the focusBg background, edge to edge.
func section(title, content string, w, rows int, focused bool) string {
	t := ansi.Truncate(title, max(0, w-4), "…")
	lines := []string{t + " " + lipgloss.NewStyle().Foreground(cBorder).Render(strings.Repeat("─", max(0, w-lipgloss.Width(t)-1)))}
	body := strings.Split(content, "\n")
	for i := 0; i < rows; i++ {
		line := ""
		if i < len(body) {
			line = body[i]
		}
		lines = append(lines, " "+padR(line, w-2))
	}
	if focused {
		for i, l := range lines {
			lines[i] = withBg(padR(l, w), focusBg)
		}
	}
	return strings.Join(lines, "\n")
}

// withBg paints bg under a whole styled line: it is set at the start and
// again after every reset the line's own styles emit (which would clear it).
func withBg(line, bg string) string {
	for _, reset := range []string{"\x1b[0m", "\x1b[m", "\x1b[49m"} {
		line = strings.ReplaceAll(line, reset, reset+bg)
	}
	return bg + line + "\x1b[0m"
}

func paneTitle(n int, name, hint string, focused bool) string {
	st := sSection
	if focused {
		st = sTitle
	}
	return st.Render(fmt.Sprintf(" %d %s", n, strings.ToLower(name))) + sMuted.Render("   "+hint)
}

func (m *model) topBar() string {
	left := sTitle.Render(" wx ") + " "
	for i, l := range m.cfg.Locations {
		if i == m.city {
			left += sOK.Render("●") + " " + sSel.Render(l.Name) + "  "
		} else {
			left += sMuted.Render(l.Name) + "  "
		}
	}
	right := ""
	if _, f := m.curData(); f != nil {
		c, d, tu := f.Current, f.Daily, f.TempUnit()
		icon, desc := wmo(c.Code, c.IsDay)
		right = icon + " " +
			lipgloss.NewStyle().Foreground(tempColor(c.Temp, m.cfg.Metric)).Bold(true).Render(fmt.Sprintf("%.0f%s", c.Temp, tu)) +
			" " + desc +
			sMuted.Render("  feels ") + fmt.Sprintf("%.0f°", c.Feels) +
			sMuted.Render("  hum ") + fmt.Sprintf("%.0f%%", c.Humidity) +
			"  " + rainNow(f) +
			sMuted.Render("  sun ") + clock(at(d.Sunrise, 0)) + "–" + clock(at(d.Sunset, 0)) +
			sMuted.Render("  "+clock(c.Time)+" "+f.TzAbbr)
	} else if len(m.cfg.Locations) > 0 {
		right = sMuted.Render("loading…")
	}
	room := m.w - 1 - lipgloss.Width(left)
	right = ansi.Truncate(right, max(0, room-1), "…")
	gap := max(1, room-lipgloss.Width(right))
	return ansi.Truncate(left+strings.Repeat(" ", gap)+right, m.w, "")
}

// footer is mailsync's two bottom lines: the flash ("» message", or the
// / and : command line) and the keys, dim.
func (m *model) footer() string {
	var flash string
	switch {
	case m.cmdKind == "/" || m.cmdKind == ":":
		flash = m.cmdInput.View()
	case m.status != "" && m.statusErr:
		flash = sErr.Render("» " + m.status)
	case m.status != "":
		flash = sOK.Render("» " + m.status)
	}
	unit := "°C"
	if !m.cfg.Metric {
		unit = "°F"
	}
	keys := " h/l day·hour  j/k pane  [ ] city  i ask  A brief  / add  dd del  u " + unit + "  r refresh  ? help  q quit"
	if m.cmdKind == "ai" {
		keys = " enter send  esc normal mode  ctrl-c stop answer"
	}
	return ansi.Truncate(flash, m.w, "…") + "\n" + sMuted.Render(ansi.Truncate(keys, m.w, "…"))
}

func (m model) View() string {
	if m.w == 0 {
		return ""
	}
	if m.help {
		hb := lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(cAccent).Padding(1, 2).Render(helpText)
		return lipgloss.Place(m.w, m.h, lipgloss.Center, lipgloss.Center, hb)
	}
	W := m.w - 2
	loc, f := m.curData()

	var daily, hourly string
	hourTitle := "Hourly"
	hourHint := "h/l hour"
	switch {
	case loc == nil:
		daily = sMuted.Render("No cities yet. Press / to add one.")
	case f == nil:
		daily, hourly = sMuted.Render("loading…"), sMuted.Render("loading…")
	default:
		daily = m.dailyView(f, W)
		hourly = m.hourlyView(f, W)
		if m.day == 0 {
			hourTitle += " · Today from " + clock(f.Current.Time)[:2] + ":00"
		} else if m.day < len(f.Daily.Time) {
			t, _ := time.Parse("2006-01-02", f.Daily.Time[m.day])
			hourTitle += " · " + t.Format("Mon 02 Jan")
		}
		if idx := m.dayHours(f); m.hour < len(idx) {
			hourHint += " · cursor " + clock(f.Hourly.Time[idx[m.hour]])
		}
	}

	chatLines := strings.Split(m.chatVP.View(), "\n")
	for len(chatLines) < m.chatVP.Height {
		chatLines = append(chatLines, "")
	}
	chat := strings.Join(chatLines[:m.chatVP.Height], "\n") + "\n" + m.aiInput.View()
	modelName := m.cfg.Model
	if i := strings.Index(modelName, ":"); i >= 0 {
		modelName = modelName[i+1:]
	}

	return strings.Join([]string{
		m.topBar(),
		"",
		section(paneTitle(1, "Daily", "7 days · h/l day ", m.focus == paneDaily), daily, m.w, dailyRows, m.focus == paneDaily),
		"",
		section(paneTitle(2, hourTitle, hourHint+" ", m.focus == paneHourly), hourly, m.w, hourlyRows, m.focus == paneHourly),
		"",
		section(paneTitle(3, "Chat", m.cfg.Backend+" / "+modelName+" · i ask · A briefing ", m.focus == paneChat), chat, m.w, m.chatRows(), m.focus == paneChat),
		m.footer(),
	}, "\n")
}

// rainNow is this hour's rain chance as a chip, for the top line.
func rainNow(f *Forecast) string {
	p := at(f.Hourly.PrecipProb, hourStart(f))
	c := rainChip(p)
	return c.st.Render(c.s)
}

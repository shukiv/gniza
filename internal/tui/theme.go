package tui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"
)

// The look of the terminal interface.
//
// One palette, adaptive: every colour has a light-terminal and a
// dark-terminal value, because an operator's terminal is whichever they
// have, and a green that reads on black is invisible on white. Slate
// neutrals, the status green as the accent, and three semantic colours
// that mean the same thing everywhere: green is fine, amber wants a look,
// red wants an act. Blue is a key that can be pressed, so a hint is never
// read as a status. The tabs, the keys and the overview's figures sit on
// a band a shade off the terminal's own background.
var (
	cAccent   = lipgloss.AdaptiveColor{Light: "#15803D", Dark: "#4ADE80"}
	cOnAccent = lipgloss.AdaptiveColor{Light: "#FFFFFF", Dark: "#052E16"}
	cMuted    = lipgloss.AdaptiveColor{Light: "#64748B", Dark: "#94A3B8"}
	cBorder   = lipgloss.AdaptiveColor{Light: "#CBD5E1", Dark: "#475569"}
	cOK       = cAccent
	cWarn     = lipgloss.AdaptiveColor{Light: "#B45309", Dark: "#FBBF24"}
	cBad      = lipgloss.AdaptiveColor{Light: "#B91C1C", Dark: "#F87171"}
	cSelected = lipgloss.AdaptiveColor{Light: "#DCFCE7", Dark: "#14532D"}
	cHint     = lipgloss.AdaptiveColor{Light: "#1D4ED8", Dark: "#60A5FA"}
	cBand     = lipgloss.AdaptiveColor{Light: "#E2E8F0", Dark: "#1E293B"}
)

var (
	sBrand    = lipgloss.NewStyle().Bold(true).Foreground(cAccent)
	sTitle    = lipgloss.NewStyle().Bold(true)
	sMuted    = lipgloss.NewStyle().Foreground(cMuted)
	sOK       = lipgloss.NewStyle().Foreground(cOK)
	sWarn     = lipgloss.NewStyle().Foreground(cWarn)
	sBad      = lipgloss.NewStyle().Foreground(cBad)
	sBadBold  = lipgloss.NewStyle().Foreground(cBad).Bold(true)
	sKey      = lipgloss.NewStyle().Bold(true).Foreground(cAccent)
	sHint     = lipgloss.NewStyle().Bold(true).Foreground(cHint)
	sBand     = lipgloss.NewStyle().Background(cBand)
	sTabOn    = lipgloss.NewStyle().Bold(true).Foreground(cOnAccent).Background(cAccent).Padding(0, 1)
	sTabOff   = lipgloss.NewStyle().Foreground(cMuted).Background(cBand).Padding(0, 1)
	sPill     = lipgloss.NewStyle().Bold(true).Foreground(cOnAccent).Background(cAccent).Padding(0, 1)
	sPillOff  = lipgloss.NewStyle().Foreground(cMuted).Padding(0, 1)
	sSelected = lipgloss.NewStyle().Bold(true).Background(cSelected)
	sHeader   = lipgloss.NewStyle().Bold(true).Foreground(cMuted)
	sBorder   = lipgloss.NewStyle().Foreground(cBorder)
	sPanel    = lipgloss.NewStyle().Padding(0, 2)
	sCard     = lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(cBorder).Padding(0, 1)
	sAlert    = lipgloss.NewStyle().Border(lipgloss.ThickBorder()).BorderForeground(cWarn).Padding(0, 1)
)

// tone is the style a status word is drawn in, so the same word is the
// same colour on every screen, and a name that happens to be a word is
// left alone by matching whole cells only.
func tone(cell string) (lipgloss.Style, bool) {
	switch strings.TrimSpace(cell) {
	case "ok", "success", "saved", "protected", "on", "yes":
		return sOK, true
	case "failed", "NOT SAVED", "never", "error", "off", "cancelled", "bad":
		return sBad, true
	case "pending", "running", "stale", "out-of-date", "partial", "copy-gap", "unscheduled",
		"working", "warn", "partial_success", "waiting":
		return sWarn, true
	}
	return lipgloss.Style{}, false
}

func toneFor(kind string) lipgloss.Style {
	switch kind {
	case "ok":
		return sOK
	case "warn":
		return sWarn
	case "error", "bad":
		return sBad
	}
	return sMuted
}

// chip is a key and what it does: "a add".
func chip(key, label string) string {
	return sHint.Render(key) + " " + sMuted.Render(label)
}

// keyBand is the keys a screen answers to, on a band as wide as the
// terminal. It wraps rather than running off the edge, where the terminal
// would cut the last keys, often the one that quits.
func keyBand(width int, pairs ...string) string {
	key := sHint.Background(cBand)
	label := sMuted.Background(cBand)
	const gap = 3
	var lines []string
	line, used := sBand.Render(" "), 1
	end := func() {
		lines = append(lines, line+sBand.Render(strings.Repeat(" ", max(0, width-used))))
		line, used = sBand.Render(" "), 1
	}
	for i := 0; i+1 < len(pairs); i += 2 {
		w := lipgloss.Width(pairs[i]) + 1 + lipgloss.Width(pairs[i+1])
		if used > 1 && used+gap+w > width-1 {
			end()
		}
		if used > 1 {
			line += sBand.Render(strings.Repeat(" ", gap))
			used += gap
		}
		line += key.Render(pairs[i]) + sBand.Render(" ") + label.Render(pairs[i+1])
		used += w
	}
	end()
	return strings.Join(lines, "\n")
}

// section is a heading in the accent with a rule running to the edge.
func section(title string, width int) string {
	head := sBrand.Render(title) + " "
	return head + sBorder.Render(strings.Repeat("─", max(0, width-lipgloss.Width(head))))
}

// chips joins several, spaced so they read as a row of buttons.
func chips(pairs ...string) string {
	out := make([]string, 0, len(pairs)/2)
	for i := 0; i+1 < len(pairs); i += 2 {
		out = append(out, chip(pairs[i], pairs[i+1]))
	}
	return strings.Join(out, "   ")
}

// banner is one line that must be noticed: a stripe in the severity
// colour, then the words, wrapped inside the width with the stripe on
// every line.
func banner(kind, text string, width int) string {
	style := toneFor(kind)
	body := lipgloss.NewStyle().Width(max(width-2, 10)).Render(text)
	lines := strings.Split(body, "\n")
	for i, line := range lines {
		lines[i] = style.Render("▌ ") + line
	}
	return strings.Join(lines, "\n")
}

// figure is one of the overview's numbers: what it is, the value in its
// tone, and a line about it.
type figure struct {
	label, value, note string
	tone               lipgloss.Style
}

// strip lays figures side by side on a band, a rule between each. Every
// piece carries the band's colour itself: a reset inside an outer style
// would end the band mid-line. Too narrow for them side by side, each
// gets a strip of its own.
func strip(width int, figures ...figure) string {
	const sep = 3
	n := len(figures)
	inner := width - 2 - sep*(n-1)
	each := inner / max(n, 1)
	if n > 1 && each < 14 {
		parts := make([]string, n)
		for i, f := range figures {
			parts[i] = strip(width, f)
		}
		return strings.Join(parts, "\n")
	}
	rule := sBorder.Background(cBand)
	lines := make([]string, 5)
	for i, f := range figures {
		w := each
		if i == n-1 {
			w = inner - each*(n-1)
		}
		cells := []string{
			sBand.Render(pad("", w)),
			sMuted.Background(cBand).Render(pad(f.label, w)),
			f.tone.Bold(true).Background(cBand).Render(pad(f.value, w)),
			sMuted.Background(cBand).Render(pad(f.note, w)),
			sBand.Render(pad("", w)),
		}
		for j, cell := range cells {
			switch {
			case i == 0:
				lines[j] = sBand.Render(" ")
			case j == 0 || j == 4:
				lines[j] += sBand.Render("   ")
			default:
				lines[j] += rule.Render(" │ ")
			}
			lines[j] += cell
		}
	}
	for j := range lines {
		lines[j] += sBand.Render(" ")
	}
	return strings.Join(lines, "\n")
}

// bar draws progress in the width given.
func bar(percent float64, width int) string {
	if width < 4 {
		return ""
	}
	filled := int(percent / 100 * float64(width))
	if filled > width {
		filled = width
	}
	if filled < 0 {
		filled = 0
	}
	return sOK.Render(strings.Repeat("█", filled)) + sBorder.Render(strings.Repeat("░", width-filled))
}

// clip cuts a string to a width with an ellipsis, by display cells.
func clip(text string, width int) string {
	text = strings.ReplaceAll(text, "\n", " ")
	if width <= 0 {
		return ""
	}
	if lipgloss.Width(text) <= width {
		return text
	}
	runes := []rune(text)
	for len(runes) > 0 && lipgloss.Width(string(runes))+1 > width {
		runes = runes[:len(runes)-1]
	}
	return string(runes) + "…"
}

// pad cuts or fills a cell to a width.
func pad(text string, width int) string {
	text = clip(text, width)
	return text + strings.Repeat(" ", max(0, width-lipgloss.Width(text)))
}

// row is a label and its value, the label in the muted column every
// screen shares.
func row(label, value string) string {
	return fmt.Sprintf("%s %s", sMuted.Render(pad(label, 18)), value)
}

// empty is what a screen with nothing on it says, with what to do.
func empty(width int, headline, key, action string) string {
	out := sTitle.Render(headline)
	if key != "" {
		out += "\n\n" + sMuted.Render("Press ") + sHint.Render(key) + sMuted.Render(" to "+action+".")
	}
	return lipgloss.NewStyle().Width(max(width, 20)).Render(out)
}

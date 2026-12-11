package ui

import (
	"github.com/charmbracelet/lipgloss"

	"github.com/arthurdaquinosilva/harbor/internal/explain"
	"github.com/arthurdaquinosilva/tuikit/style"
)

// What colours mean in harbor, in every theme, following pulse: green is
// user CPU time and a healthy state, red kernel time and failure, blue
// memory, cyan inbound and purple outbound traffic, teal reads and orange
// writes, orange also for CPU throttling, yellow for warnings. Disk usage
// categories borrow the remaining hues. Views use these names rather than
// raw hues; they follow the theme through style.OnChange.
var (
	colUser, colSystem, colMem, colThrottle    lipgloss.Color
	colRx, colTx, colRead, colWrite            lipgloss.Color
	colImages, colLayers, colVolumes, colCache lipgloss.Color
)

func init() {
	style.OnChange(func() {
		c := style.C
		colUser, colSystem, colMem, colThrottle = c.Green, c.Red, c.Blue, c.Orange
		colRx, colTx, colRead, colWrite = c.Cyan, c.Purple, c.Teal, c.Orange
		colImages, colLayers, colVolumes, colCache = c.Pink, c.Blue, c.Teal, c.Yellow
	})
}

// stateColor colours a container's state: what needs attention stands out.
func stateColor(state string, exit int) lipgloss.Color {
	switch state {
	case "running":
		return style.C.Green
	case "restarting", "dead":
		return style.C.Red
	case "paused":
		return style.C.Yellow
	case "exited":
		if exit != 0 {
			return style.C.Red
		}
	}
	return style.C.Faint
}

func levelColor(l explain.Level) lipgloss.Color {
	switch l {
	case explain.Good:
		return style.C.Green
	case explain.Warn:
		return style.C.Yellow
	case explain.Bad:
		return style.C.Red
	}
	return style.C.Accent
}

// cpuColor keeps per-container CPU calm until it nears its limit.
func cpuColor(frac float64) lipgloss.Color {
	if frac < 0.5 {
		return style.C.Accent
	}
	return style.Severity(frac)
}

// styleColor is a theme colour.
type styleColor = lipgloss.Color

package ui

import "github.com/arthurdaquinosilva/tuikit/style"

// sep is the faint dot between items of an info line.
func sep() string { return style.S.Faint.Render("  ·  ") }

const dash = "—"

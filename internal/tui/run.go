package tui

import (
	"fmt"
	"io"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

// Run opens the interface on a socket and holds the terminal until the
// operator leaves it. theme is "dark" or "light" to choose the palette,
// or empty to follow the terminal's background.
func Run(socket, theme string) error {
	switch theme {
	case "dark", "light":
		lipgloss.SetHasDarkBackground(theme == "dark")
	case "":
		// Asked before the program owns the terminal: lipgloss queries
		// the background colour once, and a query while bubbletea reads
		// the keys is answered to the wrong reader.
		_ = lipgloss.HasDarkBackground()
	default:
		return fmt.Errorf("theme %q: say dark or light, or leave it out to follow the terminal", theme)
	}
	client, err := Dial(socket)
	if err != nil {
		return err
	}
	program := tea.NewProgram(New(client), tea.WithAltScreen())
	if _, err := program.Run(); err != nil {
		return fmt.Errorf("terminal interface: %w", err)
	}
	return nil
}

// RunWithIO is Run for a test or a script: keys read from in, nothing
// drawn. It returns the last screen when the input ends or the operator
// quits.
func RunWithIO(socket string, in io.Reader) (string, error) {
	client, err := Dial(socket)
	if err != nil {
		return "", err
	}
	program := tea.NewProgram(New(client), tea.WithInput(in), tea.WithoutRenderer())
	final, err := program.Run()
	if err != nil {
		return "", err
	}
	return final.View(), nil
}

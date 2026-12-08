// wx — terminal weather with vi keys and an AI mode (aichat or DeepSeek API).
//
// Weather data: Open-Meteo (no API key).
// AI backends:
//
//	aichat   – shells out to `aichat -m <model>` (default deepseek:deepseek-chat)
//	deepseek – calls api.deepseek.com directly; needs DEEPSEEK_API_KEY
package main

import (
	"fmt"
	"os"

	tea "github.com/charmbracelet/bubbletea"
)

func main() {
	m := newModel(loadConfig())
	if _, err := tea.NewProgram(m, tea.WithAltScreen()).Run(); err != nil {
		fmt.Fprintln(os.Stderr, "wx:", err)
		os.Exit(1)
	}
}

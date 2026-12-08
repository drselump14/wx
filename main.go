// wx — terminal weather with vi keys and an AI mode (aichat or DeepSeek API).
//
// Weather data: Open-Meteo (no API key).
// AI backends:
//
//	aichat   – shells out to `aichat -m <model>` (default deepseek:deepseek-chat)
//	deepseek – calls api.deepseek.com directly; needs DEEPSEEK_API_KEY
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"

	tea "github.com/charmbracelet/bubbletea"
)

func main() {
	jsonOut := flag.Bool("json", false, "print current, hourly, and daily forecast as JSON and exit")
	flag.Parse()

	cfg := loadConfig()
	if *jsonOut {
		if len(cfg.Locations) == 0 {
			fmt.Fprintln(os.Stderr, "wx: no locations configured")
			os.Exit(1)
		}
		loc := cfg.Locations[0]
		f, err := fetchForecast(loc, cfg.Metric)
		if err != nil {
			fmt.Fprintln(os.Stderr, "wx:", err)
			os.Exit(1)
		}
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(buildJSONForecast(loc, cfg.Metric, f)); err != nil {
			fmt.Fprintln(os.Stderr, "wx:", err)
			os.Exit(1)
		}
		return
	}

	m := newModel(cfg)
	if _, err := tea.NewProgram(m, tea.WithAltScreen()).Run(); err != nil {
		fmt.Fprintln(os.Stderr, "wx:", err)
		os.Exit(1)
	}
}

package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

const (
	version = "0.4.2"

	port  = 8080
	alias = "vast-model"
	image = "ghcr.io/ggml-org/llama.cpp:server-cuda"
	base  = "http://127.0.0.1:8080"
)

var (
	home     = func() string { h, _ := os.UserHomeDir(); return h }()
	stateDir = filepath.Join(home, ".local", "state", "rayo")
	statePth = filepath.Join(stateDir, "state.json")
	sockPth  = filepath.Join(stateDir, "ssh.sock")
	ocConfig = filepath.Join(home, ".config", "opencode", "opencode.json")
)

func die(format string, a ...any) {
	fmt.Fprintf(os.Stderr, "error: "+format+"\n", a...)
	os.Exit(1)
}

// State es compatible con el state.json de la version Python.
type State struct {
	Provider string                     `json:"provider"`
	Ref      map[string]any             `json:"ref"`
	Model    string                     `json:"model"`
	Ctx      int                        `json:"ctx"`
	Price    float64                    `json:"price"`
	T0       float64                    `json:"t0"`
	Port     int                        `json:"port,omitempty"`
	Path     string                     `json:"path,omitempty"`
	App      string                     `json:"app,omitempty"`
	Client   string                     `json:"client,omitempty"`
	Idle     int                        `json:"idle,omitempty"`
	Bind     string                     `json:"bind,omitempty"`
	Extra    map[string]json.RawMessage `json:"-"`
}

func loadState() *State {
	b, err := os.ReadFile(statePth)
	if err != nil {
		return nil
	}
	var s State
	if json.Unmarshal(b, &s) != nil {
		return nil
	}
	return &s
}

func saveState(s *State) {
	os.MkdirAll(stateDir, 0o755)
	b, _ := json.Marshal(s)
	os.WriteFile(statePth, b, 0o600)
}

func elapsed(sec float64) string {
	m := int(sec / 60)
	if m >= 60 {
		return fmt.Sprintf("%d h %02d min", m/60, m%60)
	}
	return fmt.Sprintf("%d min", m)
}

func now() float64 { return float64(time.Now().UnixNano()) / 1e9 }

func sessionCost(s *State, end float64) (float64, float64) {
	if end == 0 {
		end = now()
	}
	sec := end - s.T0
	return sec, sec / 3600 * s.Price
}

type histEntry struct {
	Fecha   string  `json:"fecha"`
	Modelo  string  `json:"modelo"`
	Minutos int     `json:"minutos"`
	PrecioH float64 `json:"precio_h"`
	Costo   float64 `json:"costo"`
	Exacto  bool    `json:"exacto"`
}

func recordSession(s *State, end float64, exact bool) {
	sec, cost := sessionCost(s, end)
	os.MkdirAll(stateDir, 0o755)
	p := filepath.Join(stateDir, "history.json")
	var hist []histEntry
	if b, err := os.ReadFile(p); err == nil {
		json.Unmarshal(b, &hist)
	}
	hist = append(hist, histEntry{
		Fecha:   time.Unix(int64(s.T0), 0).Format("2006-01-02 15:04"),
		Modelo:  s.Model,
		Minutos: int(sec/60 + 0.5),
		PrecioH: s.Price,
		Costo:   float64(int(cost*1000+0.5)) / 1000,
		Exacto:  exact,
	})
	if len(hist) > 200 {
		hist = hist[len(hist)-200:]
	}
	b, _ := json.Marshal(hist)
	os.WriteFile(p, b, 0o644)
}

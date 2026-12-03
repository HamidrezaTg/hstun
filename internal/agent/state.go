package agent

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"

	"hstun/internal/diag"
	"hstun/internal/edgecheck"
	"hstun/internal/paths"
)

// State is what the agent keeps between runs (paths.json in the state directory; no secrets in it: paths are named by their keys).
type State struct {
	V     int                    `json:"v"`
	Speed map[string]paths.Speed `json:"speeds"` // by path id, reused for 48 h
	Edges edgecheck.Records      `json:"edges"`  // by network id and path id
	Best  paths.BestMap          `json:"best"`   // by network id: the path that worked well there (tried first at the next connect)
	Diag  *diag.Ledger           `json:"diag"`
	// ReportTry is when the report was last tried (unix ms, answered or not); Report says the subscription asked for reports.
	ReportTry int64  `json:"report_try"`
	Report    bool   `json:"report"`
	LastSub   int64  `json:"last_sub"` // unix ms of the last good fetch
	Title     string `json:"title,omitempty"`
}

func newState() *State {
	return &State{V: 1, Speed: map[string]paths.Speed{}, Edges: edgecheck.Records{}, Best: paths.BestMap{}, Diag: diag.NewLedger()}
}

func (s *State) fix() {
	if s.Speed == nil {
		s.Speed = map[string]paths.Speed{}
	}
	if s.Edges == nil {
		s.Edges = edgecheck.Records{}
	}
	if s.Best == nil {
		s.Best = paths.BestMap{}
	}
	if s.Diag == nil {
		s.Diag = diag.NewLedger()
	}
}

// DefaultStateDir is /var/lib/hstun, or %ProgramData%\hstun on Windows.
func DefaultStateDir() string {
	if runtime.GOOS == "windows" {
		pd := os.Getenv("ProgramData")
		if pd == "" {
			pd = `C:\ProgramData`
		}
		return filepath.Join(pd, "hstun")
	}
	return "/var/lib/hstun"
}

func loadState(dir string) *State {
	s := newState()
	if b, err := os.ReadFile(filepath.Join(dir, "paths.json")); err == nil {
		var l State
		if json.Unmarshal(b, &l) == nil && l.V == 1 {
			s = &l
		}
	}
	s.fix()
	return s
}

func writeFileAtomic(path string, b []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func saveState(dir string, s *State) error {
	b, err := json.MarshalIndent(s, "", " ")
	if err != nil {
		return err
	}
	return writeFileAtomic(filepath.Join(dir, "paths.json"), b)
}

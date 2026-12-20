package runstate

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
)

type State struct {
	ID     string `json:"run_id"`
	Status string `json:"status"`
	Passed *bool  `json:"checks_passed"`
	Ready  bool   `json:"workspace_ready"`
}

func New() State {
	var buf [16]byte
	rand.Read(buf[:])
	return State{ID: hex.EncodeToString(buf[:]), Status: "RUNNING"}
}

func Read(dir string) State {
	var s State
	b, err := os.ReadFile(filepath.Join(dir, "run.json"))
	if err != nil || json.Unmarshal(b, &s) != nil || s.ID == "" {
		return State{Status: "UNKNOWN"}
	}
	return s
}

// Replace atomically so concurrent readers never see partial JSON.
func (s State) Save(dir string) error {
	f, err := os.CreateTemp(dir, ".run-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(s)
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(f.Name(), filepath.Join(dir, "run.json"))
}

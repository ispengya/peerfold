package service

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
)

// IndexingState is local process status, never a persisted file index. PID
// matching prevents an earlier process's progress or failure being reused.
type IndexingState struct {
	PID     int
	Phase   string
	Entries int
	Total   int
	Error   string
}

func WriteIndexingState(component string, state IndexingState) error {
	path, err := PIDPath(component)
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".indexing-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(state)
	closed := f.Close()
	if err != nil {
		return err
	}
	if closed != nil {
		return closed
	}
	return os.Rename(f.Name(), filepath.Join(dir, "indexing.json"))
}

func ReadIndexingState(component string) (IndexingState, error) {
	path, err := PIDPath(component)
	if err != nil {
		return IndexingState{}, err
	}
	f, err := os.Open(filepath.Join(filepath.Dir(path), "indexing.json"))
	if err != nil {
		return IndexingState{}, err
	}
	defer f.Close()
	var state IndexingState
	err = json.NewDecoder(io.LimitReader(f, 16<<10)).Decode(&state)
	return state, err
}

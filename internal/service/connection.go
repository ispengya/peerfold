package service

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
)

type ConnectionState struct {
	PID   int
	Phase string
	Error string
}

func WriteConnectionState(component string, state ConnectionState) error {
	path, err := PIDPath(component)
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".connection-*")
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
	return os.Rename(f.Name(), filepath.Join(dir, "connection.json"))
}

func ReadConnectionState(component string) (ConnectionState, error) {
	path, err := PIDPath(component)
	if err != nil {
		return ConnectionState{}, err
	}
	f, err := os.Open(filepath.Join(filepath.Dir(path), "connection.json"))
	if err != nil {
		return ConnectionState{}, err
	}
	defer f.Close()
	var state ConnectionState
	err = json.NewDecoder(io.LimitReader(f, 16<<10)).Decode(&state)
	return state, err
}

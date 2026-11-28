package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
)

// Prefs are remembered between runs in ~/.config/kindle-sync/config.json.
type Prefs struct {
	Mode       string `json:"mode"` // "ssh" (default) or "usb"
	Host       string `json:"host"`
	Port       int    `json:"port"`
	LocalPath  string `json:"localPath"`
	RemotePath string `json:"remotePath"`    // last Kindle folder over SSH
	USBPath    string `json:"usbRemotePath"` // last Kindle folder over USB
	AllFiles   bool   `json:"allFiles"`
	ShowHidden bool   `json:"showHidden"`
}

type PrefStore struct {
	mu   sync.Mutex
	file string
	p    Prefs
}

func LoadPrefs() *PrefStore {
	dir, err := os.UserConfigDir()
	if err != nil {
		dir = os.TempDir()
	}
	ps := &PrefStore{file: filepath.Join(dir, "kindle-sync", "config.json")}
	if b, err := os.ReadFile(ps.file); err == nil {
		json.Unmarshal(b, &ps.p)
	}
	return ps
}

func (ps *PrefStore) Get() Prefs {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	return ps.p
}

// Update applies fn and writes the file atomically.
func (ps *PrefStore) Update(fn func(*Prefs)) error {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	fn(&ps.p)
	b, _ := json.MarshalIndent(ps.p, "", "  ")
	if err := os.MkdirAll(filepath.Dir(ps.file), 0o755); err != nil {
		return err
	}
	tmp := ps.file + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, ps.file)
}

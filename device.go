package main

import (
	"fmt"
	"io"
	"path"
	"sort"
	"strings"
)

// Device is a Kindle the UI can browse and copy books to. SSHDevice talks to
// KOReader's SSH server over the network; USBDevice uses MTP over a cable.
type Device interface {
	// Kind identifies the transport ("ssh", "usb") for the UI.
	Kind() string
	// Home is the folder the UI starts in.
	Home() string
	List(dir string) ([]Entry, error)
	Mkdir(dir string) error
	Delete(p string) error
	// Upload streams r into dir/name. A partial file is removed on failure.
	Upload(dir, name string, r io.Reader) (int64, error)
	Space() (Space, error)
	// Details adds transport-specific fields to the status response.
	// It is only called after Space succeeds, so the device is connected.
	Details() map[string]any
	// Close drops the connection; the next operation reconnects.
	Close()
}

type Entry struct {
	Name  string `json:"name"`
	Size  int64  `json:"size"`
	IsDir bool   `json:"isDir"`
	MTime int64  `json:"mtime"`
}

type Space struct {
	Total int64 `json:"total"`
	Used  int64 `json:"used"`
	Free  int64 `json:"free"`
}

// sortEntries puts folders first, then sorts case-insensitively by name.
func sortEntries(entries []Entry) {
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].IsDir != entries[j].IsDir {
			return entries[i].IsDir
		}
		return strings.ToLower(entries[i].Name) < strings.ToLower(entries[j].Name)
	})
}

// cleanFileName strips any directory part from an uploaded file name
// (browsers may send Windows-style paths) and rejects names that aren't files.
func cleanFileName(name string) (string, error) {
	name = path.Base(strings.ReplaceAll(name, "\\", "/"))
	if name == "." || name == "/" || name == ".." {
		return "", fmt.Errorf("bad file name %q", name)
	}
	return name, nil
}

type countReader struct {
	r io.Reader
	n int64
}

func (c *countReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += int64(n)
	return n, err
}

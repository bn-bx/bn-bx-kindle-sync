package main

import (
	"embed"
	"encoding/json"
	"flag"
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
)

//go:embed static
var staticFS embed.FS

var ebookExt = map[string]bool{
	".epub": true, ".pdf": true, ".mobi": true, ".azw": true, ".azw3": true, ".cbz": true,
	".cbr": true, ".fb2": true, ".djvu": true, ".txt": true, ".html": true, ".htm": true,
	".rtf": true, ".doc": true, ".docx": true, ".md": true, ".zip": true,
}

type server struct {
	mu        sync.RWMutex
	ssh       *SSHDevice // network transport; holds the host/port the UI configures
	usb       *USBDevice // cable transport (MTP)
	dev       Device     // the active transport, ssh or usb; guarded by mu
	localRoot string
	user      string
	prefs     *PrefStore
}

func main() {
	home, _ := os.UserHomeDir()
	host := flag.String("host", os.Getenv("KINDLE_HOST"), "Kindle IP/hostname (env KINDLE_HOST)")
	port := flag.Int("port", 0, "KOReader SSH port (default: last used, else 2222)")
	user := flag.String("user", "root", "SSH user")
	root := flag.String("root", "/mnt/us/documents", "remote folder the UI starts in")
	local := flag.String("local", home, "local folder the UI starts in")
	listen := flag.String("listen", "127.0.0.1:8642", "HTTP listen address")
	flag.Parse()

	// Flags win; otherwise use whatever was saved from the UI last time.
	prefs := LoadPrefs()
	p := prefs.Get()
	if *host == "" {
		*host = p.Host
	}
	if *port == 0 {
		*port = p.Port
	}
	if *port == 0 {
		*port = 2222
	}

	sshDev, usbDev := NewSSHDevice(*host, *port, *user, *root), NewUSBDevice()
	s := &server{ssh: sshDev, usb: usbDev, dev: sshDev, localRoot: filepath.Clean(*local), user: *user, prefs: prefs}
	if p.Mode == "usb" {
		s.dev = usbDev
	}
	sub, _ := fs.Sub(staticFS, "static")

	mux := http.NewServeMux()
	mux.Handle("GET /", http.FileServer(http.FS(sub)))
	mux.HandleFunc("GET /api/status", s.status)
	mux.HandleFunc("POST /api/config", s.config)
	mux.HandleFunc("GET /api/prefs", s.getPrefs)
	mux.HandleFunc("POST /api/prefs", s.setPrefs)
	mux.HandleFunc("GET /api/remote", s.remoteList)
	mux.HandleFunc("DELETE /api/remote", s.remoteDelete)
	mux.HandleFunc("POST /api/remote/mkdir", s.remoteMkdir)
	mux.HandleFunc("POST /api/upload", s.upload)
	mux.HandleFunc("GET /api/local", s.localList)
	mux.HandleFunc("POST /api/push", s.push)

	log.Printf("kindle-sync on http://%s  (mode=%s, kindle=%q:%d, local=%s)", *listen, s.dev.Kind(), *host, *port, s.localRoot)
	log.Fatal(http.ListenAndServe(*listen, mux))
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}

func fail(w http.ResponseWriter, code int, err error) {
	writeJSON(w, code, map[string]string{"error": err.Error()})
}

// device returns the active transport.
func (s *server) device() Device {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.dev
}

func (s *server) status(w http.ResponseWriter, r *http.Request) {
	dev := s.device()
	host, port := s.ssh.Target()
	resp := map[string]any{"host": host, "port": port, "user": s.user, "mode": dev.Kind()}
	if sp, err := dev.Space(); err != nil {
		resp["ok"], resp["error"] = false, err.Error()
	} else {
		resp["ok"], resp["space"] = true, sp
		for k, v := range dev.Details() {
			resp[k] = v
		}
	}
	writeJSON(w, 200, resp)
}

// config switches transport. In SSH mode it also sets the host/port; switching
// to USB releases the network connection and vice versa, so the cable is free
// for other apps whenever USB mode is off.
func (s *server) config(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Mode string `json:"mode"`
		Host string `json:"host"`
		Port int    `json:"port"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		fail(w, 400, err)
		return
	}
	switch req.Mode {
	case "", "ssh":
		req.Mode = "ssh"
		if req.Port == 0 {
			req.Port = 2222
		}
		req.Host = strings.TrimSpace(req.Host)
		s.ssh.SetTarget(req.Host, req.Port)
		s.usb.Close()
		s.mu.Lock()
		s.dev = s.ssh
		s.mu.Unlock()
	case "usb":
		s.ssh.Close()
		s.usb.Close() // force a fresh connection, like Reconnect does for SSH
		s.mu.Lock()
		s.dev = s.usb
		s.mu.Unlock()
	default:
		fail(w, 400, fmt.Errorf("unknown mode %q", req.Mode))
		return
	}
	err := s.prefs.Update(func(p *Prefs) {
		p.Mode = req.Mode
		if req.Mode == "ssh" {
			p.Host, p.Port = req.Host, req.Port
		}
	})
	if err != nil {
		log.Printf("save prefs: %v", err)
	}
	s.status(w, r)
}

// getPrefs answers instantly (no device I/O) so the UI can render before the Kindle responds.
func (s *server) getPrefs(w http.ResponseWriter, r *http.Request) {
	dev := s.device()
	host, port := s.ssh.Target()
	p := s.prefs.Get()
	remotePath := p.RemotePath
	if dev.Kind() == "usb" {
		remotePath = p.USBPath
	}
	writeJSON(w, 200, map[string]any{
		"mode": dev.Kind(), "host": host, "port": port, "localPath": p.LocalPath, "remotePath": remotePath,
		"allFiles": p.AllFiles, "showHidden": p.ShowHidden,
		"localHome": s.localRoot, "remoteHome": dev.Home(),
	})
}

func (s *server) setPrefs(w http.ResponseWriter, r *http.Request) {
	var patch struct {
		LocalPath  *string `json:"localPath"`
		RemotePath *string `json:"remotePath"`
		AllFiles   *bool   `json:"allFiles"`
		ShowHidden *bool   `json:"showHidden"`
	}
	if err := json.NewDecoder(r.Body).Decode(&patch); err != nil {
		fail(w, 400, err)
		return
	}
	usb := s.device().Kind() == "usb"
	err := s.prefs.Update(func(p *Prefs) {
		if patch.LocalPath != nil {
			p.LocalPath = *patch.LocalPath
		}
		if patch.RemotePath != nil && usb {
			p.USBPath = *patch.RemotePath
		} else if patch.RemotePath != nil {
			p.RemotePath = *patch.RemotePath
		}
		if patch.AllFiles != nil {
			p.AllFiles = *patch.AllFiles
		}
		if patch.ShowHidden != nil {
			p.ShowHidden = *patch.ShowHidden
		}
	})
	if err != nil {
		fail(w, 500, err)
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *server) remoteList(w http.ResponseWriter, r *http.Request) {
	entries, err := s.device().List(r.URL.Query().Get("path"))
	if err != nil {
		fail(w, 502, err)
		return
	}
	if entries == nil {
		entries = []Entry{}
	}
	writeJSON(w, 200, entries)
}

func (s *server) remoteDelete(w http.ResponseWriter, r *http.Request) {
	if err := s.device().Delete(r.URL.Query().Get("path")); err != nil {
		fail(w, 502, err)
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *server) remoteMkdir(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Path string `json:"path"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		fail(w, 400, err)
		return
	}
	if err := s.device().Mkdir(req.Path); err != nil {
		fail(w, 502, err)
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// upload streams multipart files straight to the device without buffering to disk.
func (s *server) upload(w http.ResponseWriter, r *http.Request) {
	dir := r.URL.Query().Get("dir")
	mr, err := r.MultipartReader()
	if err != nil {
		fail(w, 400, err)
		return
	}
	type result struct {
		Name  string `json:"name"`
		Bytes int64  `json:"bytes"`
		Error string `json:"error,omitempty"`
	}
	var results []result
	for {
		part, err := mr.NextPart()
		if err != nil {
			break
		}
		if part.FileName() == "" {
			continue
		}
		n, err := s.device().Upload(dir, part.FileName(), part)
		res := result{Name: part.FileName(), Bytes: n}
		if err != nil {
			res.Error = err.Error()
			log.Printf("upload %s: %v", part.FileName(), err)
		}
		results = append(results, res)
	}
	writeJSON(w, 200, results)
}

// localPath normalises any local path to a clean absolute one.
func (s *server) localPath(p string) string {
	return filepath.Clean("/" + p)
}

func (s *server) localList(w http.ResponseWriter, r *http.Request) {
	all := r.URL.Query().Get("all") == "1"
	des, err := os.ReadDir(s.localPath(r.URL.Query().Get("path")))
	if err != nil {
		fail(w, 404, err)
		return
	}
	entries := []Entry{}
	for _, de := range des {
		if !all && strings.HasPrefix(de.Name(), ".") {
			continue
		}
		fi, err := de.Info()
		if err != nil {
			continue
		}
		if all || fi.IsDir() || ebookExt[strings.ToLower(filepath.Ext(de.Name()))] {
			entries = append(entries, Entry{de.Name(), fi.Size(), fi.IsDir(), fi.ModTime().Unix()})
		}
	}
	sortEntries(entries)
	writeJSON(w, 200, entries)
}

func (s *server) push(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Files []string `json:"files"`
		Dir   string   `json:"dir"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		fail(w, 400, err)
		return
	}
	results := []map[string]string{}
	for _, rel := range req.Files {
		res := map[string]string{"name": filepath.Base(rel)}
		f, err := os.Open(s.localPath(rel))
		if err == nil {
			var n int64
			n, err = s.device().Upload(req.Dir, filepath.Base(rel), f)
			f.Close()
			res["bytes"] = strconv.FormatInt(n, 10)
		}
		if err != nil {
			res["error"] = err.Error()
			log.Printf("push %s: %v", rel, err)
		}
		results = append(results, res)
	}
	writeJSON(w, 200, results)
}

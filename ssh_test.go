package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

// startSFTPServer runs a passwordless SSH server with an SFTP subsystem on
// localhost, like KOReader's dropbear, and returns its port.
func startSFTPServer(t *testing.T) int {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &ssh.ServerConfig{NoClientAuth: true}
	cfg.AddHostKey(signer)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			nc, err := ln.Accept()
			if err != nil {
				return
			}
			go serveConn(nc, cfg)
		}
	}()
	return ln.Addr().(*net.TCPAddr).Port
}

func serveConn(nc net.Conn, cfg *ssh.ServerConfig) {
	_, chans, reqs, err := ssh.NewServerConn(nc, cfg)
	if err != nil {
		return
	}
	go ssh.DiscardRequests(reqs)
	for nch := range chans {
		if nch.ChannelType() != "session" {
			nch.Reject(ssh.UnknownChannelType, "")
			continue
		}
		ch, chReqs, err := nch.Accept()
		if err != nil {
			continue
		}
		go func() {
			for req := range chReqs {
				ok := req.Type == "subsystem" && string(req.Payload[4:]) == "sftp"
				req.Reply(ok, nil)
				if ok {
					if srv, err := sftp.NewServer(ch); err == nil {
						srv.Serve()
					}
					ch.Close()
					return
				}
			}
		}()
	}
}

func TestSSHDeviceRoundTrip(t *testing.T) {
	root := t.TempDir()
	var dev Device = NewSSHDevice("127.0.0.1", startSFTPServer(t), "root", root)

	if dev.Kind() != "ssh" || dev.Home() != filepath.Clean(root) {
		t.Fatalf("Kind/Home = %q/%q", dev.Kind(), dev.Home())
	}
	if sp, err := dev.Space(); err != nil || sp.Total <= 0 {
		t.Fatalf("Space = %+v, %v", sp, err)
	}
	if d := dev.Details(); d["sftp"] != true {
		t.Fatalf("Details = %v, want sftp=true", d)
	}

	books := filepath.Join(root, "Books")
	if err := dev.Mkdir(books); err != nil {
		t.Fatal(err)
	}
	const body = "not really an epub"
	n, err := dev.Upload(books, `C:\Users\me\novel.epub`, strings.NewReader(body))
	if err != nil || n != int64(len(body)) {
		t.Fatalf("Upload = %d, %v", n, err)
	}
	if got, _ := os.ReadFile(filepath.Join(books, "novel.epub")); string(got) != body {
		t.Fatalf("uploaded content = %q", got)
	}
	if _, err := dev.Upload(books, "..", strings.NewReader("")); err == nil {
		t.Fatal("Upload accepted file name \"..\"")
	}

	entries, err := dev.List(root)
	if err != nil || len(entries) != 1 || entries[0].Name != "Books" || !entries[0].IsDir {
		t.Fatalf("List(root) = %+v, %v", entries, err)
	}

	if err := dev.Delete(root); err == nil {
		t.Fatal("Delete allowed removing the home folder")
	}
	if err := dev.Delete(books); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(books); !os.IsNotExist(err) {
		t.Fatalf("Books still exists after Delete: %v", err)
	}
}

func TestSortEntries(t *testing.T) {
	e := []Entry{{Name: "b.epub"}, {Name: "Zed", IsDir: true}, {Name: "A.pdf"}, {Name: "apps", IsDir: true}}
	sortEntries(e)
	var got []string
	for _, x := range e {
		got = append(got, x.Name)
	}
	if strings.Join(got, ",") != "apps,Zed,A.pdf,b.epub" {
		t.Fatalf("order = %v", got)
	}
}

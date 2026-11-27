package main

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"net"
	"path"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

// Kindle manages a lazily-opened, self-healing SSH (+SFTP when available)
// connection to KOReader's dropbear server.
type Kindle struct {
	mu     sync.Mutex
	host   string
	port   int
	user   string
	root   string // remote documents root, e.g. /mnt/us/documents
	client *ssh.Client
	sftp   *sftp.Client // nil when the device has no sftp-server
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

func NewKindle(host string, port int, user, root string) *Kindle {
	return &Kindle{host: host, port: port, user: user, root: path.Clean(root)}
}

func (k *Kindle) Target() (string, int) {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.host, k.port
}

// SetTarget changes host/port and drops any existing connection.
func (k *Kindle) SetTarget(host string, port int) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.host, k.port = host, port
	k.closeLocked()
}

func (k *Kindle) closeLocked() {
	if k.sftp != nil {
		k.sftp.Close()
	}
	if k.client != nil {
		k.client.Close()
	}
	k.sftp, k.client = nil, nil
}

// conn returns a live connection, reconnecting if the old one has died
// (the Kindle's Wi-Fi drops whenever it sleeps).
func (k *Kindle) conn() (*ssh.Client, *sftp.Client, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.client != nil {
		if _, _, err := k.client.SendRequest("keepalive@openssh.com", true, nil); err == nil {
			return k.client, k.sftp, nil
		}
		k.closeLocked()
	}
	if k.host == "" {
		return nil, nil, errors.New("no Kindle host set")
	}
	cfg := &ssh.ClientConfig{
		User: k.user,
		Auth: []ssh.AuthMethod{
			ssh.Password(""),
			ssh.KeyboardInteractive(func(_, _ string, qs []string, _ []bool) ([]string, error) {
				return make([]string, len(qs)), nil
			}),
		},
		HostKeyCallback: ssh.InsecureIgnoreHostKey(), // LAN device; KOReader regenerates keys
		Timeout:         5 * time.Second,
	}
	addr := net.JoinHostPort(k.host, strconv.Itoa(k.port))
	c, err := ssh.Dial("tcp", addr, cfg)
	if err != nil {
		return nil, nil, fmt.Errorf("connect %s: %w", addr, err)
	}
	k.client = c
	if s, err := sftp.NewClient(c, sftp.UseConcurrentWrites(true)); err == nil {
		k.sftp = s
	}
	return k.client, k.sftp, nil
}

// Resolve normalises any remote path to a clean absolute one.
func (k *Kindle) Resolve(p string) string {
	return path.Clean("/" + p)
}

// Home is the folder the UI starts in.
func (k *Kindle) Home() string { return k.root }

// protected folders can be browsed into but never deleted themselves.
var protected = map[string]bool{
	"/mnt/us": true, "/mnt/us/documents": true, "/mnt/us/koreader": true, "/mnt/base-us": true,
}

func shq(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

func run(c *ssh.Client, cmd string, stdin io.Reader) (string, error) {
	sess, err := c.NewSession()
	if err != nil {
		return "", err
	}
	defer sess.Close()
	var out, errb bytes.Buffer
	sess.Stdout, sess.Stderr, sess.Stdin = &out, &errb, stdin
	if err := sess.Run(cmd); err != nil {
		msg := strings.TrimSpace(errb.String())
		if msg == "" {
			msg = err.Error()
		}
		return out.String(), errors.New(msg)
	}
	return out.String(), nil
}

func (k *Kindle) List(rel string) ([]Entry, error) {
	c, s, err := k.conn()
	if err != nil {
		return nil, err
	}
	dir := k.Resolve(rel)
	var entries []Entry
	if s != nil {
		infos, err := s.ReadDir(dir)
		if err != nil {
			return nil, err
		}
		for _, fi := range infos {
			entries = append(entries, Entry{fi.Name(), fi.Size(), fi.IsDir(), fi.ModTime().Unix()})
		}
	} else {
		script := `cd ` + shq(dir) + ` || exit 1; for f in * .[!.]*; do [ -e "$f" ] || continue; ` +
			`if [ -d "$f" ]; then t=d; else t=f; fi; set -- $(stat -c '%s %Y' "$f"); printf '%s\t%s\t%s\t%s\n' "$t" "$1" "$2" "$f"; done`
		out, err := run(c, script, nil)
		if err != nil {
			return nil, err
		}
		sc := bufio.NewScanner(strings.NewReader(out))
		for sc.Scan() {
			p := strings.SplitN(sc.Text(), "\t", 4)
			if len(p) != 4 {
				continue
			}
			size, _ := strconv.ParseInt(p[1], 10, 64)
			mt, _ := strconv.ParseInt(p[2], 10, 64)
			entries = append(entries, Entry{p[3], size, p[0] == "d", mt})
		}
	}
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].IsDir != entries[j].IsDir {
			return entries[i].IsDir
		}
		return strings.ToLower(entries[i].Name) < strings.ToLower(entries[j].Name)
	})
	return entries, nil
}

func (k *Kindle) Mkdir(rel string) error {
	c, s, err := k.conn()
	if err != nil {
		return err
	}
	dir := k.Resolve(rel)
	if s != nil {
		return s.MkdirAll(dir)
	}
	_, err = run(c, "mkdir -p "+shq(dir), nil)
	return err
}

func (k *Kindle) Delete(rel string) error {
	p := k.Resolve(rel)
	if p == k.root || protected[p] || path.Dir(p) == "/" || p == "/" {
		return fmt.Errorf("refusing to delete %s", p)
	}
	c, s, err := k.conn()
	if err != nil {
		return err
	}
	if s != nil {
		return s.RemoveAll(p)
	}
	_, err = run(c, "rm -rf "+shq(p), nil)
	return err
}

// Upload streams r into dirRel/name on the Kindle. A partial file is removed on failure.
func (k *Kindle) Upload(dirRel, name string, r io.Reader) (int64, error) {
	name = path.Base(strings.ReplaceAll(name, "\\", "/"))
	if name == "." || name == "/" || name == ".." {
		return 0, fmt.Errorf("bad file name %q", name)
	}
	c, s, err := k.conn()
	if err != nil {
		return 0, err
	}
	dst := path.Join(k.Resolve(dirRel), name)
	cr := &countReader{r: r}
	if s != nil {
		f, err := s.Create(dst)
		if err != nil {
			return 0, err
		}
		_, err = f.ReadFromWithConcurrency(cr, 16) // size unknown when streaming, so force pipelining
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			s.Remove(dst)
		}
		return cr.n, err
	}
	if _, err = run(c, "cat > "+shq(dst), cr); err != nil {
		run(c, "rm -f "+shq(dst), nil)
	}
	return cr.n, err
}

// Space reports exact byte counts for the filesystem holding the documents
// folder. Preference order: SFTP statvfs, `stat -f` (exact blocks), `df -k`.
func (k *Kindle) Space() (Space, error) {
	c, s, err := k.conn()
	if err != nil {
		return Space{}, err
	}
	if s != nil {
		if st, err := s.StatVFS(k.root); err == nil && st.Blocks > 0 {
			bs := st.Frsize
			if bs == 0 {
				bs = st.Bsize
			}
			return Space{int64(st.Blocks * bs), int64((st.Blocks - st.Bfree) * bs), int64(st.Bavail * bs)}, nil
		}
	}
	// %S fundamental block size, %b total blocks, %f free blocks, %a blocks available to users
	if out, err := run(c, "stat -f -c '%S %b %f %a' "+shq(k.root), nil); err == nil {
		var bs, blocks, bfree, bavail int64
		if n, _ := fmt.Sscan(out, &bs, &blocks, &bfree, &bavail); n == 4 && blocks > 0 {
			return Space{blocks * bs, (blocks - bfree) * bs, bavail * bs}, nil
		}
	}
	out, err := run(c, "df -k "+shq(k.root), nil)
	if err != nil {
		return Space{}, err
	}
	// Busybox may wrap long filesystem names, so join everything after the
	// header and read fields from the end: total used avail pct mount.
	lines := strings.SplitN(strings.TrimSpace(out), "\n", 2)
	if len(lines) < 2 {
		return Space{}, errors.New("unexpected df output")
	}
	f := strings.Fields(lines[1])
	if len(f) < 5 {
		return Space{}, errors.New("unexpected df output")
	}
	n := len(f)
	total, _ := strconv.ParseInt(f[n-5], 10, 64)
	used, _ := strconv.ParseInt(f[n-4], 10, 64)
	free, _ := strconv.ParseInt(f[n-3], 10, 64)
	return Space{total * 1024, used * 1024, free * 1024}, nil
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

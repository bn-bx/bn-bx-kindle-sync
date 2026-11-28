//go:build cgo

package main

import (
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/ganeshrvel/go-mtpfs/mtp"
	mtpx "github.com/ganeshrvel/go-mtpx"
)

// usbHome is where books live on a Kindle's MTP storage
// (the same folder as /mnt/us/documents over SSH).
const usbHome = "/documents"

// USBDevice talks to a Kindle plugged in by cable, using MTP. Paths are
// relative to the Kindle's user storage, so "/documents" is the books folder.
//
// MTP allows one request at a time, so every operation holds mu. The device
// is opened on first use and dropped after a transport error, so unplugging
// and replugging recovers on the next request.
type USBDevice struct {
	mu        sync.Mutex
	dev       *mtp.Device
	storageID uint32
	storage   mtp.StorageInfo
	model     string
}

func NewUSBDevice() *USBDevice { return &USBDevice{} }

func (u *USBDevice) Kind() string { return "usb" }
func (u *USBDevice) Home() string { return usbHome }

// Close releases the USB device so other apps can use it.
func (u *USBDevice) Close() {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.closeLocked()
}

func (u *USBDevice) closeLocked() {
	if u.dev != nil {
		mtpx.Dispose(u.dev)
		u.dev = nil
	}
}

func (u *USBDevice) connLocked() error {
	if u.dev != nil {
		return nil
	}
	dev, err := mtpx.Initialize(mtpx.Init{})
	if err != nil {
		return fmt.Errorf("no Kindle found over USB (%v). %s", err, usbHint())
	}
	info, err := mtpx.FetchDeviceInfo(dev)
	if err != nil {
		mtpx.Dispose(dev)
		return fmt.Errorf("read device info: %v", err)
	}
	storages, err := mtpx.FetchStorages(dev)
	if err != nil {
		mtpx.Dispose(dev)
		return fmt.Errorf("read storage: %v", err)
	}
	if len(storages) == 0 {
		mtpx.Dispose(dev)
		return errors.New("the Kindle reports no storage; unlock it and try again")
	}
	u.dev, u.storageID, u.storage = dev, storages[0].Sid, storages[0].Info
	u.model = strings.TrimSpace(info.Manufacturer + " " + info.Model)
	return nil
}

// do runs fn against an open device. If fn fails with anything other than a
// missing path, the connection is dropped so the next call reconnects.
func (u *USBDevice) do(fn func() error) error {
	u.mu.Lock()
	defer u.mu.Unlock()
	if err := u.connLocked(); err != nil {
		return err
	}
	err := fn()
	var notFound mtpx.InvalidPathError
	var noFile mtpx.FileNotFoundError
	if err != nil && !errors.As(err, &notFound) && !errors.As(err, &noFile) {
		u.closeLocked()
	}
	return err
}

func usbClean(p string) string { return path.Clean("/" + p) }

func (u *USBDevice) List(dir string) ([]Entry, error) {
	entries := []Entry{}
	err := u.do(func() error {
		_, _, _, err := mtpx.Walk(u.dev, u.storageID, usbClean(dir), false, false, false,
			func(_ uint32, fi *mtpx.FileInfo, err error) error {
				if err != nil {
					return err
				}
				entries = append(entries, Entry{fi.Name, fi.Size, fi.IsDir, fi.ModTime.Unix()})
				return nil
			})
		return err
	})
	if err != nil {
		return nil, err
	}
	// Walk on a file path returns the file itself; the UI expects a folder.
	if len(entries) == 1 && !entries[0].IsDir && entries[0].Name == path.Base(usbClean(dir)) {
		return nil, fmt.Errorf("%s is not a folder", usbClean(dir))
	}
	sortEntries(entries)
	return entries, nil
}

func (u *USBDevice) Mkdir(dir string) error {
	return u.do(func() error {
		_, err := mtpx.MakeDirectory(u.dev, u.storageID, usbClean(dir))
		return err
	})
}

// Delete refuses the storage root, the books folder and any top-level folder
// (documents, system, koreader, ...), matching the SSH side's protections.
func (u *USBDevice) Delete(p string) error {
	p = usbClean(p)
	if p == "/" || p == usbHome {
		return fmt.Errorf("refusing to delete %s", p)
	}
	return u.do(func() error {
		fi, err := mtpx.GetObjectFromPath(u.dev, u.storageID, p)
		if err != nil {
			return err
		}
		if fi.IsDir && path.Dir(p) == "/" {
			return fmt.Errorf("refusing to delete top-level folder %s", p)
		}
		return u.deleteTree(fi.ObjectId, fi.IsDir)
	})
}

// deleteTree removes a folder's contents before the folder itself, because
// not every MTP device deletes folders recursively.
func (u *USBDevice) deleteTree(id uint32, isDir bool) error {
	if isDir {
		var kids mtp.Uint32Array
		if err := u.dev.GetObjectHandles(u.storageID, mtp.GOH_ALL_ASSOCS, id, &kids); err != nil {
			return err
		}
		for _, kid := range kids.Values {
			var info mtp.ObjectInfo
			if err := u.dev.GetObjectInfo(kid, &info); err != nil {
				return err
			}
			if err := u.deleteTree(kid, info.ObjectFormat == mtp.OFC_Association); err != nil {
				return err
			}
		}
	}
	return u.dev.DeleteObject(id)
}

// Upload copies r to dir/name, replacing any existing file of that name.
// MTP needs the size before sending, so streams that aren't files (browser
// uploads) are first spooled to a temporary file.
func (u *USBDevice) Upload(dir, name string, r io.Reader) (int64, error) {
	name, err := cleanFileName(name)
	if err != nil {
		return 0, err
	}
	f, ok := r.(*os.File)
	if !ok {
		tmp, err := os.CreateTemp("", "kindle-sync-*")
		if err != nil {
			return 0, err
		}
		defer os.Remove(tmp.Name())
		defer tmp.Close()
		if _, err := io.Copy(tmp, r); err != nil {
			return 0, err
		}
		if _, err := tmp.Seek(0, io.SeekStart); err != nil {
			return 0, err
		}
		f = tmp
	}
	st, err := f.Stat()
	if err != nil {
		return 0, err
	}
	size := st.Size()
	if size >= math.MaxUint32 {
		return 0, fmt.Errorf("%s is too large for USB transfer (4 GB limit)", name)
	}

	cr := &countReader{r: f}
	err = u.do(func() error {
		parent, err := mtpx.GetObjectFromPath(u.dev, u.storageID, usbClean(dir))
		if err != nil {
			return err
		}
		if !parent.IsDir {
			return fmt.Errorf("%s is not a folder", usbClean(dir))
		}
		if old, err := mtpx.GetObjectFromParentIdAndFilename(u.dev, u.storageID, parent.ObjectId, name); err == nil {
			if old.IsDir {
				return fmt.Errorf("a folder named %s already exists", name)
			}
			if err := u.dev.DeleteObject(old.ObjectId); err != nil {
				return err
			}
		}
		info := mtp.ObjectInfo{
			StorageID:        u.storageID,
			ObjectFormat:     mtp.OFC_Undefined,
			ParentObject:     parent.ObjectId,
			Filename:         name,
			CompressedSize:   uint32(size),
			ModificationDate: time.Now(),
		}
		_, _, handle, err := u.dev.SendObjectInfo(u.storageID, parent.ObjectId, &info)
		if err != nil {
			return err
		}
		if err := u.dev.SendObject(cr, size, func(int64) error { return nil }); err != nil {
			u.dev.DeleteObject(handle) // best effort: don't leave a partial book behind
			return err
		}
		return nil
	})
	return cr.n, err
}

func (u *USBDevice) Space() (Space, error) {
	var sp Space
	err := u.do(func() error {
		// Refresh: free space changes as files are copied.
		var info mtp.StorageInfo
		if err := u.dev.GetStorageInfo(u.storageID, &info); err != nil {
			return err
		}
		u.storage = info
		total, free := int64(info.MaxCapability), int64(info.FreeSpaceInBytes)
		sp = Space{Total: total, Used: total - free, Free: free}
		return nil
	})
	return sp, err
}

func (u *USBDevice) Details() map[string]any {
	u.mu.Lock()
	defer u.mu.Unlock()
	return map[string]any{"model": u.model, "storage": u.storage.StorageDescription}
}

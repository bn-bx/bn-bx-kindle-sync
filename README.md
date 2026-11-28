# kindle-sync

Local web UI for copying books to a Kindle, either over Wi-Fi (KOReader's SSH
server) or over a USB cable (MTP).

## Build
USB support uses libusb through cgo, so install it and pkg-config first:

    brew install libusb pkgconf                    # macOS
    sudo apt install libusb-1.0-0-dev pkg-config   # Debian/Ubuntu

Then:

    go build -o kindle-sync .
    ./kindle-sync
    # open http://localhost:8642

The UI only listens on 127.0.0.1, so it isn't reachable from other machines.
`CGO_ENABLED=0 go build` needs no libusb and produces a Wi-Fi-only binary.

## Connecting over Wi-Fi
On the Kindle: KOReader → Tools (🔧) → More tools → SSH server → enable
"Login without password", then Start. Note the IP it shows (port 2222).

In the UI, pick **Wi-Fi**, enter the IP and click Connect. Books live in
`/mnt/us/documents`. Uses SFTP when the device provides it, otherwise falls
back to shell commands over SSH.

⚠️ While the SSH server runs, anyone on the same network can log in to the
Kindle as root without a password. Avoid this on public or hotel Wi-Fi (use
USB or a hotspot you control), and stop the server when you're done.

## Connecting over USB
Newer Kindles (e.g. the 12th-gen Paperwhite) connect over USB with MTP rather
than as a drive. Pick **USB**, plug the Kindle in with a data cable, unlock it
and click Connect. Paths are relative to the Kindle's storage, so books live in
`/documents`. Only one MTP device can be plugged in at a time.

If the Kindle isn't found:
- **macOS:** quit Image Capture, Photos, OpenMTP and Android File Transfer,
  then run `killall ptpcamerad` (macOS restarts it, so you may need to repeat it).
- **Linux:** eject it from the file manager first (GNOME and KDE auto-mount MTP
  devices). For permission errors, create `/etc/udev/rules.d/69-kindle.rules`
  containing `SUBSYSTEM=="usb", ATTR{idVendor}=="1949", TAG+="uaccess"`, run
  `sudo udevadm control --reload && sudo udevadm trigger` and replug.

The error message in the UI includes these steps.

## Browsing
Both sides can browse anywhere: type a path into the bar (Enter), or use ↑ / ⌂.
Your last folder on each side is remembered (separately for Wi-Fi and USB).
Deleting key Kindle folders is blocked: top-level folders, `documents` and
`koreader` (`/mnt/us/...` over Wi-Fi, `/documents` and other top-level folders
over USB).

## Development
    go test ./...

The test runs the Wi-Fi code against an in-process SSH/SFTP server. The USB
code has no automated test and needs a real Kindle.

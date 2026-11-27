# kindle-sync

Local web UI for copying books to a Kindle running KOReader's SSH server.

## On the Kindle
KOReader → Tools (🔧) → More tools → SSH server → enable "Login without password", then Start.
Note the IP it shows (port 2222).

## Run
    go build -o kindle-sync .
    ./kindle-sync
    # open http://localhost:8642, enter the Kindle's IP, click Connect

Both sides can browse anywhere: type a path into the bar (Enter), or use ↑ / ⌂.
Your last folder on each side is remembered. Deleting top-level and key Kindle
folders (/mnt/us, /mnt/us/documents, /mnt/us/koreader) is blocked.

Uses SFTP when the device provides it, otherwise falls back to shell commands over SSH.

package main

func usbHint() string {
	return "Check the Kindle is unlocked and connected with a data cable (not a charge-only one). " +
		"If your desktop auto-mounted it, eject it in the file manager first (or run `gio mount -u` on it). " +
		"If it's a permissions problem, create /etc/udev/rules.d/69-kindle.rules containing " +
		"`SUBSYSTEM==\"usb\", ATTR{idVendor}==\"1949\", TAG+=\"uaccess\"`, run " +
		"`sudo udevadm control --reload && sudo udevadm trigger`, then unplug and replug the Kindle."
}

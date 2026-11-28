package main

func usbHint() string {
	return "Check the Kindle is unlocked and connected with a data cable (not a charge-only one). " +
		"If it still isn't found, macOS may be holding it: quit Image Capture, Photos, OpenMTP and " +
		"Android File Transfer, then run `killall ptpcamerad` and try again (macOS restarts that " +
		"service, so you may need to repeat it)."
}

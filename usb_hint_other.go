//go:build !darwin && !linux

package main

func usbHint() string {
	return "Check the Kindle is unlocked and connected with a data cable, and that no other app is using it."
}

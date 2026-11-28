//go:build !cgo

package main

import (
	"errors"
	"io"
)

// Without cgo there is no libusb, so USB mode reports itself unavailable
// and SSH keeps working.
var errNoUSB = errors.New("this build has no USB support (it was built with CGO_ENABLED=0)")

type USBDevice struct{}

func NewUSBDevice() *USBDevice { return &USBDevice{} }

func (*USBDevice) Kind() string                                    { return "usb" }
func (*USBDevice) Home() string                                    { return "/documents" }
func (*USBDevice) Close()                                          {}
func (*USBDevice) List(string) ([]Entry, error)                    { return nil, errNoUSB }
func (*USBDevice) Mkdir(string) error                              { return errNoUSB }
func (*USBDevice) Delete(string) error                             { return errNoUSB }
func (*USBDevice) Upload(string, string, io.Reader) (int64, error) { return 0, errNoUSB }
func (*USBDevice) Space() (Space, error)                           { return Space{}, errNoUSB }
func (*USBDevice) Details() map[string]any                         { return nil }

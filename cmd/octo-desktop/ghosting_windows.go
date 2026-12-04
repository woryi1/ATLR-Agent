//go:build windows

package main

import "syscall"

// user32 is loaded lazily: DisableProcessWindowsGhosting exists on every
// supported Windows version (XP+), but a lazy lookup keeps a surprising
// environment from failing startup over a cosmetic call.
var (
	user32                            = syscall.NewLazyDLL("user32.dll")
	procDisableProcessWindowsGhosting = user32.NewProc("DisableProcessWindowsGhosting")
)

// disableProcessWindowsGhosting stops Windows from drawing its "Not Responding"
// ghost overlay over this process's windows. It is cosmetic: the message loop
// still has to be kept free, which is why callers also keep long work off the
// main thread.
func disableProcessWindowsGhosting() {
	_, _, _ = procDisableProcessWindowsGhosting.Call()
}

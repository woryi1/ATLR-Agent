//go:build !windows

package main

// disableProcessWindowsGhosting is a no-op outside Windows: the ghost overlay
// is a Windows-specific symptom.
func disableProcessWindowsGhosting() {}

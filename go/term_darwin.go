//go:build darwin

package main

import (
	"syscall"
	"unsafe"
)

const ioctlGet, ioctlSet = syscall.TIOCGETA, syscall.TIOCSETA

func getTermios(fd int) (*syscall.Termios, error) {
	var t syscall.Termios
	_, _, e := syscall.Syscall(syscall.SYS_IOCTL, uintptr(fd), ioctlGet, uintptr(unsafe.Pointer(&t)))
	if e != 0 {
		return nil, e
	}
	return &t, nil
}

func setTermios(fd int, t *syscall.Termios) error {
	_, _, e := syscall.Syscall(syscall.SYS_IOCTL, uintptr(fd), ioctlSet, uintptr(unsafe.Pointer(t)))
	if e != 0 {
		return e
	}
	return nil
}

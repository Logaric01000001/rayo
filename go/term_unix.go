//go:build linux || darwin

package main

import (
	"bufio"
	"os"
	"syscall"
)

// rawMode pone la terminal en modo caracter a caracter; devuelve la funcion que la restaura.
func rawMode(echo bool) (func(), bool) {
	fd := int(os.Stdin.Fd())
	old, err := getTermios(fd)
	if err != nil {
		return func() {}, false
	}
	t := *old
	t.Lflag &^= syscall.ICANON
	if !echo {
		t.Lflag &^= syscall.ECHO
	}
	t.Cc[syscall.VMIN], t.Cc[syscall.VTIME] = 1, 0
	if setTermios(fd, &t) != nil {
		return func() {}, false
	}
	return func() { setTermios(fd, old) }, true
}

var stdin = bufio.NewReader(os.Stdin)

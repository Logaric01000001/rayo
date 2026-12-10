//go:build !linux && !darwin

package main

import (
	"bufio"
	"os"
)

func rawMode(echo bool) (func(), bool) { return func() {}, false }

var stdin = bufio.NewReader(os.Stdin)

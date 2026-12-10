package main

import (
	"fmt"
	"os"
	"strings"
)

// readLine lee una linea con edicion (flechas, Inicio/Fin, Supr, Ctrl+A/E/U/K). Sin TTY, lee linea normal.
// secret=true no muestra lo que se escribe.
func readLine(prompt, initial string, secret bool) string {
	fmt.Print(prompt)
	restore, ok := rawMode(false)
	if !ok || !isTTY() {
		line, _ := stdin.ReadString('\n')
		return strings.TrimRight(line, "\r\n")
	}
	defer restore()
	buf := []rune(initial)
	pos := len(buf)
	redraw := func() {
		shown := string(buf)
		if secret {
			shown = strings.Repeat("*", len(buf))
		}
		fmt.Printf("\r\x1b[K%s%s", prompt, shown)
		if back := len(buf) - pos; back > 0 {
			fmt.Printf("\x1b[%dD", back)
		}
	}
	redraw()
	for {
		r, _, err := stdin.ReadRune()
		if err != nil {
			fmt.Println()
			return string(buf)
		}
		switch {
		case r == '\r' || r == '\n':
			fmt.Println()
			return string(buf)
		case r == 3: // Ctrl+C
			fmt.Println()
			restore()
			os.Exit(130)
		case r == 4 && len(buf) == 0: // Ctrl+D
			fmt.Println()
			return ""
		case r == 127 || r == 8:
			if pos > 0 {
				buf = append(buf[:pos-1], buf[pos:]...)
				pos--
			}
		case r == 1:
			pos = 0
		case r == 5:
			pos = len(buf)
		case r == 21:
			buf, pos = buf[pos:], 0
		case r == 11:
			buf = buf[:pos]
		case r == 27: // secuencias de escape
			b1, _, _ := stdin.ReadRune()
			if b1 != '[' && b1 != 'O' {
				continue
			}
			b2, _, _ := stdin.ReadRune()
			switch b2 {
			case 'D':
				if pos > 0 {
					pos--
				}
			case 'C':
				if pos < len(buf) {
					pos++
				}
			case 'H':
				pos = 0
			case 'F':
				pos = len(buf)
			case '1', '7':
				stdin.ReadRune()
				pos = 0
			case '4', '8':
				stdin.ReadRune()
				pos = len(buf)
			case '3':
				stdin.ReadRune()
				if pos < len(buf) {
					buf = append(buf[:pos], buf[pos+1:]...)
				}
			}
		case r >= 32:
			buf = append(buf[:pos], append([]rune{r}, buf[pos:]...)...)
			pos++
		}
		redraw()
	}
}

package color

import (
	"fmt"
	"os"
	"strings"

	"golang.org/x/term"
)

const (
	bold   = 1
	red    = 31
	green  = 32
	yellow = 33
	blue   = 34
	cyan   = 36
	white  = 37
	hiRed  = 91
	hiBlue = 94
)

var NoColor = os.Getenv("NO_COLOR") != "" || os.Getenv("TERM") == "dumb" ||
	!term.IsTerminal(int(os.Stdout.Fd())) || !enableVirtualTerminal()

// Called through a variable to avoid govet
var sprintf = fmt.Sprintf

func sprint(attr int, format string, a ...any) string {
	s := format
	if len(a) > 0 {
		s = sprintf(format, a...)
	}
	if NoColor {
		return s
	}
	return fmt.Sprintf("\x1b[%dm%s\x1b[0m", attr, s)
}

func print(attr int, format string, a ...any) {
	if !strings.HasSuffix(format, "\n") {
		format += "\n"
	}
	fmt.Fprint(os.Stdout, sprint(attr, format, a...))
}

func BoldString(format string, a ...any) string   { return sprint(bold, format, a...) }
func RedString(format string, a ...any) string    { return sprint(red, format, a...) }
func GreenString(format string, a ...any) string  { return sprint(green, format, a...) }
func YellowString(format string, a ...any) string { return sprint(yellow, format, a...) }
func CyanString(format string, a ...any) string   { return sprint(cyan, format, a...) }
func HiRedString(format string, a ...any) string  { return sprint(hiRed, format, a...) }
func HiBlueString(format string, a ...any) string { return sprint(hiBlue, format, a...) }

func Red(format string, a ...any)    { print(red, format, a...) }
func Green(format string, a ...any)  { print(green, format, a...) }
func Yellow(format string, a ...any) { print(yellow, format, a...) }
func Blue(format string, a ...any)   { print(blue, format, a...) }
func White(format string, a ...any)  { print(white, format, a...) }

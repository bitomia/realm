//go:build !windows

package color

func enableVirtualTerminal() bool {
	return true
}

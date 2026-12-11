package host

import (
	"errors"
	"io"
	"os"
	"syscall"
	"unsafe"

	"github.com/danweinerdev/podman-opencode2/internal/ui"
)

func getTermios(fd uintptr) (*syscall.Termios, error) {
	var t syscall.Termios
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, fd, syscall.TCGETS, uintptr(unsafe.Pointer(&t))); errno != 0 {
		return nil, errno
	}
	return &t, nil
}

// tcsetsf is TCSETSF (tcsetattr with TCSAFLUSH), which the syscall package
// does not export; on every Linux architecture it is TCSETS+2.
const tcsetsf = syscall.TCSETS + 2

func setTermios(fd uintptr, t *syscall.Termios) error {
	// TCSETSF (tcsetattr with TCSAFLUSH) discards input typed before the
	// change, so nothing typed ahead of the prompt lands in the secret.
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, fd, tcsetsf, uintptr(unsafe.Pointer(t))); errno != 0 {
		return errno
	}
	return nil
}

// IsTerminal reports whether fd is a terminal: whether it answers the
// terminal-attributes ioctl. /dev/null is a character device but not a
// terminal.
func IsTerminal(fd uintptr) bool {
	_, err := getTermios(fd)
	return err == nil
}

// ttyPath is the controlling terminal ReadPassword prompts on. Tests point it
// at a pseudo-terminal.
var ttyPath = "/dev/tty"

// restoreSignalPoint marks where a signal can still end the launcher on
// ReadPassword's way out, just before the restore. Tests run the exit
// cleanups there.
var restoreSignalPoint = func() {}

// ErrInputCancelled is returned by ReadPassword at end of input.
var ErrInputCancelled = errors.New("input cancelled")

// ReadPassword prompts on the controlling terminal and reads one line with
// echo turned off: the prompt goes to /dev/tty, a single trailing newline is
// dropped, and end of input before any character is ErrInputCancelled.
// Without /dev/tty it falls back to stdin and stderr.
func ReadPassword(prompt string) ([]byte, error) {
	var in io.Reader = os.Stdin
	var out io.Writer = os.Stderr
	fd := os.Stdin.Fd()
	if tty, err := os.OpenFile(ttyPath, os.O_RDWR|syscall.O_NOCTTY, 0); err == nil {
		defer func() { _ = tty.Close() }()
		in, out, fd = tty, tty, tty.Fd()
	}
	if old, err := getTermios(fd); err == nil {
		quiet := *old
		quiet.Lflag &^= syscall.ECHO
		restore := func() { _ = setTermios(fd, old) }
		// A signal during the prompt must not leave echo off: echo goes off
		// together with registering its restore.
		var quieted bool
		cancel := func() {}
		ui.Critical(func() {
			if setTermios(fd, &quiet) == nil {
				quieted = true
				cancel = ui.AtExit(restore)
			}
		})
		if quieted {
			defer func() {
				// Restore, then unregister, with exits held off: a signal
				// lands either before (the cleanup is still registered and
				// restores) or after (echo is already back).
				restoreSignalPoint()
				ui.Critical(func() {
					restore()
					cancel()
				})
				_, _ = io.WriteString(out, "\n")
			}()
		}
	}
	if _, err := io.WriteString(out, prompt); err != nil {
		return nil, err
	}
	var line []byte
	buf := make([]byte, 1)
	for {
		n, err := in.Read(buf)
		if n == 1 {
			line = append(line, buf[0])
			if buf[0] == '\n' {
				break
			}
		}
		if err == io.EOF {
			if len(line) == 0 {
				return nil, ErrInputCancelled
			}
			break
		}
		if err != nil {
			return nil, err
		}
	}
	if len(line) > 0 && line[len(line)-1] == '\n' {
		line = line[:len(line)-1]
	}
	return line, nil
}

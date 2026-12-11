package host

import (
	"bytes"
	"os"
	"strconv"
	"syscall"
	"testing"
	"unsafe"

	"github.com/danweinerdev/podman-opencode2/internal/ui"
)

// openPty returns a pseudo-terminal's controller and the path of its
// terminal end.
func openPty(t *testing.T) (*os.File, string) {
	t.Helper()
	controller, err := os.OpenFile("/dev/ptmx", os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		t.Skipf("no pseudo-terminals: %v", err)
	}
	t.Cleanup(func() { _ = controller.Close() })
	var unlock int32
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, controller.Fd(), syscall.TIOCSPTLCK, uintptr(unsafe.Pointer(&unlock))); errno != 0 {
		t.Fatalf("unlock pty: %v", errno)
	}
	var number uint32
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, controller.Fd(), syscall.TIOCGPTN, uintptr(unsafe.Pointer(&number))); errno != 0 {
		t.Fatalf("pty number: %v", errno)
	}
	return controller, "/dev/pts/" + strconv.FormatUint(uint64(number), 10)
}

func echoOn(t *testing.T, path string) bool {
	t.Helper()
	terminal, err := os.OpenFile(path, os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = terminal.Close() }()
	attrs, err := getTermios(terminal.Fd())
	if err != nil {
		t.Fatal(err)
	}
	return attrs.Lflag&syscall.ECHO != 0
}

// A signal that ends the launcher on ReadPassword's way out, after the value
// was read, still leaves echo on: the restore is either done or still
// registered with the exit cleanups.
func TestReadPasswordRestoresEchoOnSignal(t *testing.T) {
	controller, path := openPty(t)
	oldPath, oldPoint := ttyPath, restoreSignalPoint
	t.Cleanup(func() { ttyPath, restoreSignalPoint = oldPath, oldPoint })
	ttyPath = path
	if !echoOn(t, path) {
		t.Fatal("the pseudo-terminal starts with echo off")
	}

	echoAtSignal := true
	restoreSignalPoint = func() {
		ui.RunCleanups() // what a signal's exit runs
		echoAtSignal = echoOn(t, path)
	}
	// Answer once the prompt is up (echo is off by then; typing earlier
	// would be flushed by the mode change).
	go func() {
		var seen []byte
		buf := make([]byte, 64)
		for !bytes.Contains(seen, []byte("Value: ")) {
			n, err := controller.Read(buf)
			if err != nil {
				return
			}
			seen = append(seen, buf[:n]...)
		}
		_, _ = controller.Write([]byte("s3cret\n"))
	}()
	value, err := ReadPassword("Value: ")
	if err != nil || string(value) != "s3cret" {
		t.Fatalf("ReadPassword = %q, %v", value, err)
	}
	if !echoAtSignal {
		t.Error("a signal on ReadPassword's way out would leave the terminal with echo off")
	}
	if !echoOn(t, path) {
		t.Error("echo is off after ReadPassword returned")
	}
}

package config

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// A second Lock on the same config, directly or through a symlink to it,
// waits until the first is released.
func TestLockSerialises(t *testing.T) {
	shared := t.TempDir()
	target := filepath.Join(shared, FileName)
	if err := os.WriteFile(target, []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), FileName)
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	for _, second := range []string{target, link} {
		unlock, err := Lock(target)
		if err != nil {
			t.Fatal(err)
		}
		acquired := make(chan func())
		go func() {
			next, err := Lock(second)
			if err != nil {
				t.Error(err)
				close(acquired)
				return
			}
			acquired <- next
		}()
		select {
		case <-acquired:
			t.Fatalf("Lock(%s) did not wait for the held lock", second)
		case <-time.After(100 * time.Millisecond):
		}
		unlock()
		select {
		case next := <-acquired:
			if next != nil {
				next()
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("Lock(%s) did not proceed after the release", second)
		}
	}
}

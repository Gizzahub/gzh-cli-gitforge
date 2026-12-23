// Copyright (c) 2026 Gizzahub
// SPDX-License-Identifier: MIT

package cmd

import (
	"fmt"
	"os"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// openTerminal returns both ends of a pseudo-terminal: what is written to
// keyboard is read from terminal.
func openTerminal(t *testing.T) (keyboard, terminal *os.File) {
	t.Helper()
	keyboard, err := os.OpenFile("/dev/ptmx", os.O_RDWR|unix.O_NOCTTY, 0)
	if err != nil {
		t.Fatalf("open a pseudo-terminal: %v", err)
	}
	t.Cleanup(func() { _ = keyboard.Close() })
	if err := unix.IoctlSetPointerInt(int(keyboard.Fd()), unix.TIOCSPTLCK, 0); err != nil {
		t.Fatalf("unlock the pseudo-terminal: %v", err)
	}
	number, err := unix.IoctlGetInt(int(keyboard.Fd()), unix.TIOCGPTN)
	if err != nil {
		t.Fatalf("name the pseudo-terminal: %v", err)
	}
	terminal, err = os.OpenFile(fmt.Sprintf("/dev/pts/%d", number), os.O_RDWR|unix.O_NOCTTY, 0)
	if err != nil {
		t.Fatalf("open the terminal end: %v", err)
	}
	t.Cleanup(func() { _ = terminal.Close() })
	return keyboard, terminal
}

// A "y" typed before the question must not answer it.
func TestConfirmationIgnoresEarlierInput(t *testing.T) {
	keyboard, terminal := openTerminal(t)
	if _, err := keyboard.WriteString("y\n"); err != nil {
		t.Fatal(err)
	}
	// The terminal takes the input over asynchronously.
	deadline := time.Now().Add(10 * time.Second)
	for {
		pending, err := unix.IoctlGetInt(int(terminal.Fd()), unix.TIOCINQ)
		if err != nil {
			t.Fatal(err)
		}
		if pending == len("y\n") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the terminal holds %d bytes of the earlier input", pending)
		}
		time.Sleep(time.Millisecond)
	}

	question, stderr, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	prevInteractive, prevStdin, prevStderr := stdinIsInteractive, os.Stdin, os.Stderr
	stdinIsInteractive, os.Stdin, os.Stderr = func() bool { return true }, terminal, stderr
	t.Cleanup(func() {
		stdinIsInteractive, os.Stdin, os.Stderr = prevInteractive, prevStdin, prevStderr
		_ = question.Close()
		_ = stderr.Close()
	})

	// Answers "n" only once the question is on the screen.
	answered := make(chan error, 1)
	go func() {
		if _, err := question.Read(make([]byte, 1)); err != nil {
			answered <- err
			return
		}
		_, err := keyboard.WriteString("n\n")
		answered <- err
	}()

	yes, err := confirmDestructiveBulk(t.Context(), false)
	if err != nil {
		t.Fatal(err)
	}
	if err := <-answered; err != nil {
		t.Fatal(err)
	}
	if yes {
		t.Error("input typed before the question confirmed a deletion")
	}
}

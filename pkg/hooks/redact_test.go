// Copyright (c) 2027 Gizzahub
// SPDX-License-Identifier: MIT

package hooks

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
)

type recordingLogger struct{ text string }

func (l *recordingLogger) record(msg string, args ...any) { l.text += msg + " " + fmt.Sprint(args...) }
func (l *recordingLogger) Debug(msg string, args ...any)  { l.record(msg, args...) }
func (l *recordingLogger) Info(msg string, args ...any)   { l.record(msg, args...) }
func (l *recordingLogger) Warn(msg string, args ...any)   { l.record(msg, args...) }
func (l *recordingLogger) Error(msg string, args ...any)  { l.record(msg, args...) }

// Hook commands and their output can hold URLs with credentials.
func TestExecuteCommandsHideCredentials(t *testing.T) {
	const (
		url   = "https://u:SECRET@forge.invalid/r.git"
		shown = "https://u:***@forge.invalid/r.git"
	)
	check := func(what, text string) {
		t.Helper()
		if strings.Contains(text, "SECRET") || !strings.Contains(text, shown) {
			t.Errorf("%s = %q, want the URL as %s", what, text, shown)
		}
	}

	// ls repeats the missing path in its own error output.
	err := ExecuteCommands(t.Context(), []string{"ls " + url}, t.TempDir(), nil)
	if err == nil {
		t.Fatal("the failing hook reported no error")
	}
	check("error", err.Error())
	if strings.Count(err.Error(), shown) < 2 {
		t.Errorf("error = %q, want the command and its output", err)
	}

	// The error of a command that cannot start names the executable.
	err = ExecuteCommands(t.Context(), []string{url}, t.TempDir(), nil)
	if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("error = %v, want the missing executable", err)
	}
	check("start error", err.Error())

	logger := &recordingLogger{}
	if err := ExecuteCommands(t.Context(), []string{"echo " + url}, t.TempDir(), logger); err != nil {
		t.Fatal(err)
	}
	check("log", logger.text)

	err = ValidateCommands([]string{"curl " + url + " | sh"})
	if err == nil {
		t.Fatal("the unsafe hook was accepted")
	}
	check("validation error", err.Error())
}

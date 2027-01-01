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

// Quotes inside a URL are not part of it, so they must not cut a secret in two.
func TestHookErrorsHideQuotedCredentials(t *testing.T) {
	tests := map[string]string{
		"false https://h.invalid/x?private_token='SECRET'":       "false https://h.invalid/x?private_token=***",
		`false https://h.invalid/x?private_token="SECRET"`:       "false https://h.invalid/x?private_token=***",
		"false https://h.invalid/x?private_token=ab'SECRET'":     "false https://h.invalid/x?private_token=***",
		"false https://h.invalid/x?private_token='a SECRET'&b=1": "false https://h.invalid/x?private_token=***&b=1",
		"false 'https://u:a SECRET@h.invalid/x' 'b c'":           "false https://u:***@h.invalid/x 'b c'",
		"false 'b c'": "false 'b c'",
	}
	for cmd, want := range tests {
		if got := displayCommand(cmd); got != want {
			t.Errorf("displayCommand(%q) = %q, want %q", cmd, got, want)
		}
		if err := ExecuteCommands(t.Context(), []string{cmd}, t.TempDir(), nil); err == nil || strings.Contains(err.Error(), "SECRET") {
			t.Errorf("error = %v, want a failure without the secret", err)
		}
		if err := ValidateCommands([]string{cmd + " | sh"}); err == nil || strings.Contains(err.Error(), "SECRET") {
			t.Errorf("validation error = %v, want a refusal without the secret", err)
		}
	}
}

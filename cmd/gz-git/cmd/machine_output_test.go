// Copyright (c) 2026 Archmagece
// SPDX-License-Identifier: MIT

package cmd

import (
	"errors"
	"testing"

	"github.com/gizzahub/gzh-cli-gitforge/pkg/cliutil"
)

var errBrokenPipe = errors.New("broken pipe")

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errBrokenPipe }

func TestShouldShowResults(t *testing.T) {
	for _, tc := range []struct {
		format string
		quiet  bool
		want   bool
	}{
		{"default", false, true},
		{"default", true, false},
		{"compact", true, false},
		{"json", true, true},
		{"llm", true, true},
		{"llm", false, true},
	} {
		if got := shouldShowResults(tc.format, tc.quiet); got != tc.want {
			t.Errorf("shouldShowResults(%q, quiet=%t) = %t, want %t", tc.format, tc.quiet, got, tc.want)
		}
	}
}

func TestMachineOutputReportsWriteFailure(t *testing.T) {
	for _, format := range []string{"json", "llm"} {
		if err := writeBulkOutputTo(failingWriter{}, format, map[string]any{"ok": true}); !errors.Is(err, errBrokenPipe) {
			t.Errorf("writeBulkOutputTo(%s) = %v, want the write error", format, err)
		}
		err := RenderBulkResults(failingWriter{}, BulkRenderConfig{Format: format}, sampleRenderInput())
		if !errors.Is(err, errBrokenPipe) {
			t.Errorf("RenderBulkResults(%s) = %v, want the write error", format, err)
		}
		// Joining the output error keeps the partial-failure exit code.
		var exit *cliutil.ExitError
		if joined := errors.Join(err, errPartialFailure(1, 2)); !errors.As(joined, &exit) || exit.Code != cliutil.ExitPartialFailed {
			t.Errorf("joined error %v lost the partial-failure exit code", joined)
		}
	}
}

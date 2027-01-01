// Copyright (c) 2026 Gizzahub
// SPDX-License-Identifier: MIT

package reposync

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/gizzahub/gzh-cli-gitforge/internal/testutil"
)

const (
	rawRemoteURL      = "https://u:SECRET@host.invalid/o/r.git"
	redactedRemoteURL = "https://u:***@host.invalid/o/r.git"
)

func TestRemoteErrorsHideCredentials(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake git is a shell script")
	}
	// Recent git versions redact some messages themselves, so a fake git that
	// fails and repeats its arguments stands in for the others.
	const script = `#!/bin/sh
case "$*" in
*"get-url present") echo https://old.invalid/r.git; exit 0 ;;
*get-url*) exit 1 ;;
esac
echo "fatal: $*" >&2
exit 1
`
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0o755); err != nil { // #nosec G306 -- the fake git must be executable.
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	tests := map[string]func() error{
		"git remote set-url present failed": func() error {
			_, err := addAdditionalRemotes(t.Context(), t.TempDir(), map[string]string{"present": rawRemoteURL}, nopGitLogger{})
			return err
		},
		"git remote add absent failed": func() error {
			_, err := addAdditionalRemotes(t.Context(), t.TempDir(), map[string]string{"absent": rawRemoteURL}, nopGitLogger{})
			return err
		},
		`query origin branch "main" failed`: func() error {
			_, err := remoteBranchExists(t.Context(), nil, rawRemoteURL, "main", nil)
			return err
		},
	}
	for want, run := range tests {
		t.Run(want, func(t *testing.T) {
			err := run()
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Fatalf("error = %v, want %q", err, want)
			}
			assertRemoteRedacted(t, err.Error())
		})
	}
}

func TestAdditionalRemoteLogsHideCredentials(t *testing.T) {
	repoPath := testutil.TempGitRepo(t)
	for _, tt := range []struct{ want, url string }{
		{"added remote", rawRemoteURL},
		{"updated remote", rawRemoteURL + "2"},
	} {
		logger := &debugRecorder{}
		if _, err := addAdditionalRemotes(t.Context(), repoPath, map[string]string{"backup": tt.url}, logger); err != nil {
			t.Fatal(err)
		}
		got := logger.text.String()
		if !strings.Contains(got, tt.want) {
			t.Errorf("log = %q, want %q", got, tt.want)
		}
		assertRemoteRedacted(t, got)
	}
}

type debugRecorder struct {
	nopGitLogger
	text strings.Builder
}

func (r *debugRecorder) Debug(format string, args ...any) {
	fmt.Fprintf(&r.text, format+"\n", args...)
}

func assertRemoteRedacted(t *testing.T, text string) {
	t.Helper()
	if strings.Contains(text, "SECRET") || !strings.Contains(text, redactedRemoteURL) {
		t.Errorf("text = %q, want only %q", text, redactedRemoteURL)
	}
}

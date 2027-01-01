// Copyright (c) 2025 Gizzahub
// SPDX-License-Identifier: MIT

package repository

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gizzahub/gzh-cli-gitforge/internal/gitcmd"
)

// The two forms of a URL with an injected token: as a password (GitLab,
// GitHub) and as a username (Gitea).
var tokenURLs = map[string]string{
	"password": "https://oauth2:SECRET@forge.invalid/org/repo.git",
	"username": "https://SECRET@forge.invalid/org/repo.git",
}

// recordingLogger keeps every log line, arguments included.
type recordingLogger struct{ lines []string }

func (l *recordingLogger) record(msg string, args ...any) {
	l.lines = append(l.lines, msg+" "+fmt.Sprint(args...))
}
func (l *recordingLogger) Debug(msg string, args ...any) { l.record(msg, args...) }
func (l *recordingLogger) Info(msg string, args ...any)  { l.record(msg, args...) }
func (l *recordingLogger) Warn(msg string, args ...any)  { l.record(msg, args...) }
func (l *recordingLogger) Error(msg string, args ...any) { l.record(msg, args...) }

// fakeCloneGit returns an executor whose clone never reaches the network. It
// records its arguments, repeats them on stderr like a git that does not mask
// URLs, and either fails or creates an empty repository.
func fakeCloneGit(t *testing.T, fail bool) (executor *gitcmd.Executor, argvPath string) {
	t.Helper()

	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatalf("look up git: %v", err)
	}
	dir := t.TempDir()
	argvPath = filepath.Join(dir, "argv")
	wrapper := filepath.Join(dir, "git")

	result := `"` + realGit + `" init -q "$dest"`
	if fail {
		result = "exit 128"
	}
	script := "#!/bin/sh\n" +
		`if [ "$1" = clone ]; then` + "\n" +
		`printf '%s\n' "$@" > "` + argvPath + `"` + "\n" +
		`for dest; do :; done` + "\n" +
		`echo "fatal: unable to access '$*'" >&2` + "\n" +
		result + "\nexit $?\nfi\n" +
		`exec "` + realGit + `" "$@"` + "\n"
	if err := os.WriteFile(wrapper, []byte(script), 0o755); err != nil {
		t.Fatalf("write fake git: %v", err)
	}
	return gitcmd.NewExecutor(gitcmd.WithGitBinary(wrapper)), argvPath
}

func assertNoSecret(t *testing.T, what, text string) {
	t.Helper()
	if strings.Contains(text, "SECRET") {
		t.Errorf("%s contains the token: %s", what, text)
	}
}

func assertGitGotURL(t *testing.T, argvPath, url string) {
	t.Helper()
	argv, err := os.ReadFile(argvPath)
	if err != nil {
		t.Fatalf("read recorded arguments: %v", err)
	}
	if !strings.Contains(string(argv), url+"\n") {
		t.Errorf("git must receive the real URL, got arguments:\n%s", argv)
	}
}

func TestCloneFailureHidesToken(t *testing.T) {
	for name, url := range tokenURLs {
		t.Run(name, func(t *testing.T) {
			executor, argvPath := fakeCloneGit(t, true)
			logger := &recordingLogger{}
			c := NewClient(WithExecutor(executor), WithClientLogger(logger))

			_, err := c.Clone(context.Background(), CloneOptions{
				URL:         url,
				Destination: filepath.Join(t.TempDir(), "repo"),
			})

			var gitErr *gitcmd.GitError
			if !errors.As(err, &gitErr) {
				t.Fatalf("Clone error = %v, want a GitError", err)
			}
			assertGitGotURL(t, argvPath, url)
			assertNoSecret(t, "error", err.Error())
			assertNoSecret(t, "Command", gitErr.Command)
			assertNoSecret(t, "Stderr", gitErr.Stderr)
			assertNoSecret(t, "log", strings.Join(logger.lines, "\n"))
			if !strings.Contains(gitErr.Command, "***@forge.invalid/org/repo.git") {
				t.Errorf("Command no longer names the repository: %s", gitErr.Command)
			}
		})
	}
}

func TestCloneOrUpdateSuccessHidesToken(t *testing.T) {
	for name, url := range tokenURLs {
		t.Run(name, func(t *testing.T) {
			executor, argvPath := fakeCloneGit(t, false)
			logger := &recordingLogger{}
			c := NewClient(WithExecutor(executor), WithClientLogger(logger))

			result, err := c.CloneOrUpdate(context.Background(), CloneOrUpdateOptions{
				URL:         url,
				Destination: filepath.Join(t.TempDir(), "repo"),
				Strategy:    StrategyRebase,
				Logger:      logger,
			})
			if err != nil {
				t.Fatalf("CloneOrUpdate: %v", err)
			}

			assertGitGotURL(t, argvPath, url)
			assertNoSecret(t, "message", result.Message)
			assertNoSecret(t, "log", strings.Join(logger.lines, "\n"))
			if !strings.Contains(result.Message, "***@forge.invalid/org/repo.git") {
				t.Errorf("message no longer names the repository: %s", result.Message)
			}
		})
	}
}

func TestCloneRejectedURLHidesToken(t *testing.T) {
	c := NewClient()
	for _, url := range []string{
		"ftp://oauth2:SECRET@forge.invalid/repo.git",
		"https://oauth2:SECRET%zz@forge.invalid/repo.git",
		"https://oauth2:SECRET/x@forge.invalid/repo.git",
		"oauth2:SECRET@forge.invalid/repo.git",
	} {
		_, err := c.Clone(context.Background(), CloneOptions{URL: url, Destination: t.TempDir()})

		var validation *ValidationError
		if !errors.As(err, &validation) {
			t.Errorf("Clone(%q) error = %v, want a ValidationError", url, err)
			continue
		}
		assertNoSecret(t, "error", err.Error())
		assertNoSecret(t, "Value", validation.Value)
	}
}

func TestExtractRepoNameErrorHidesToken(t *testing.T) {
	for _, url := range []string{
		"https://oauth2:SECRET@forge.invalid/",
		"https://SECRET@forge.invalid/my repo",
		"https://oauth2:SECRET@forge invalid",
	} {
		_, err := ExtractRepoNameFromURL(url)
		if err == nil {
			t.Errorf("ExtractRepoNameFromURL(%q) accepted the URL", url)
			continue
		}
		assertNoSecret(t, "error", err.Error())
	}
}

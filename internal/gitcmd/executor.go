// Copyright (c) 2025 Gizzahub
// SPDX-License-Identifier: MIT

// Package gitcmd provides Git command execution and output handling.
// This package wraps the Git CLI and provides a safe, structured interface
// for executing Git commands with proper error handling and output parsing.
package gitcmd

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// cancelWaitDelay bounds how long Wait keeps copying output into a buffer
// after git exits or is canceled. Canceling kills only git itself; a process
// it spawned (an upload-pack wrapper, ssh, a credential helper) can keep the
// pipe open and would otherwise hold Wait until that process exits.
const cancelWaitDelay = 2 * time.Second

// ignoreWaitDelay drops exec.ErrWaitDelay when git itself exited 0: the
// output git wrote is complete, only a lingering child kept the pipe open.
func ignoreWaitDelay(cmd *exec.Cmd, err error) error {
	if errors.Is(err, exec.ErrWaitDelay) && cmd.ProcessState != nil && cmd.ProcessState.Success() {
		return nil
	}
	return err
}

// Executor executes Git commands and captures their output.
// It provides a safe wrapper around os/exec with input sanitization,
// timeout support, and structured result handling.
type Executor struct {
	// gitBinary is the path to the Git executable.
	// Defaults to "git" (searches PATH).
	gitBinary string

	// env contains environment variables to set for Git commands.
	// These are added to the inherited environment.
	env []string

	// timeout is the default timeout for Git commands.
	// Individual commands can override this.
	timeout time.Duration
}

// Result contains the result of a Git command execution.
type Result struct {
	// Stdout contains the command's standard output.
	Stdout string

	// Stderr contains the command's standard error output.
	Stderr string

	// ExitCode is the command's exit code.
	// 0 indicates success, non-zero indicates an error.
	ExitCode int

	// Duration is how long the command took to execute.
	Duration time.Duration

	// Error is the error returned by exec, if any.
	// This may be nil even if ExitCode is non-zero.
	Error error
}

// Option configures an Executor.
type Option func(*Executor)

// WithGitBinary sets a custom Git binary path.
func WithGitBinary(path string) Option {
	return func(e *Executor) {
		e.gitBinary = path
	}
}

// WithEnv sets environment variables for Git commands.
func WithEnv(env []string) Option {
	return func(e *Executor) {
		e.env = env
	}
}

// WithTimeout sets the default timeout for Git commands.
func WithTimeout(timeout time.Duration) Option {
	return func(e *Executor) {
		e.timeout = timeout
	}
}

// NewExecutor creates a new Git command executor.
func NewExecutor(opts ...Option) *Executor {
	e := &Executor{
		gitBinary: "git",
		timeout:   5 * time.Minute, // Default 5 minute timeout
	}

	for _, opt := range opts {
		opt(e)
	}

	return e
}

// Run executes a Git command in the specified directory.
// The args are sanitized before execution to prevent command injection.
//
// Example:
//
//	result, err := executor.Run(ctx, "/path/to/repo", "status", "--porcelain")
func (e *Executor) Run(ctx context.Context, dir string, args ...string) (*Result, error) {
	return e.RunWithEnv(ctx, dir, nil, args...)
}

// RunWithEnv executes a Git command with additional environment variables.
// The extraEnv variables are appended to the executor's base environment.
// This is useful for per-command authentication (e.g., GIT_SSH_COMMAND).
//
// Example:
//
//	env := []string{"GIT_SSH_COMMAND=ssh -i /path/to/key -o IdentitiesOnly=yes"}
//	result, err := executor.RunWithEnv(ctx, "/path/to/repo", env, "clone", url)
func (e *Executor) RunWithEnv(ctx context.Context, dir string, extraEnv []string, args ...string) (*Result, error) {
	return e.RunWithEnvInput(ctx, dir, extraEnv, "", args...)
}

// RunWithEnvInput supplies stdin to a command under the usual environment and timeout.
func (e *Executor) RunWithEnvInput(ctx context.Context, dir string, extraEnv []string, input string, args ...string) (*Result, error) {
	start := time.Now()

	// Sanitize arguments to prevent command injection
	sanitizedArgs, err := SanitizeArgs(args)
	if err != nil {
		return &Result{
			Error:    err,
			ExitCode: -1,
		}, fmt.Errorf("argument sanitization failed: %w", err)
	}

	// Create context with timeout
	cmdCtx := ctx
	if e.timeout > 0 {
		var cancel context.CancelFunc
		cmdCtx, cancel = context.WithTimeout(ctx, e.timeout)
		defer cancel()
	}

	// Build command
	cmd := exec.CommandContext(cmdCtx, e.gitBinary, sanitizedArgs...) // #nosec G204 -- arguments are validated by SanitizeArgs and executed without a shell.
	cmd.Dir = dir
	if input != "" {
		cmd.Stdin = bytes.NewBufferString(input)
	}
	cmd.WaitDelay = cancelWaitDelay

	// Build environment: inherit system env + executor env + extra env
	// This ensures system defaults (PATH, HOME, etc.) are available
	cmd.Env = os.Environ()
	cmd.Env = append(cmd.Env, e.env...)
	if len(extraEnv) > 0 {
		cmd.Env = append(cmd.Env, extraEnv...)
	}

	// Capture output
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	// Execute command
	execErr := ignoreWaitDelay(cmd, cmd.Run())

	// Calculate duration
	duration := time.Since(start)

	// Determine exit code
	exitCode := 0
	if execErr != nil {
		exitError := &exec.ExitError{}
		if errors.As(execErr, &exitError) {
			exitCode = exitError.ExitCode()
		} else {
			// Non-exit error (e.g., command not found)
			exitCode = -1
		}
	}

	result := &Result{
		Stdout:   stdout.String(),
		Stderr:   RedactText(stderr.String()),
		ExitCode: exitCode,
		Duration: duration,
		Error:    execErr,
	}

	return result, nil
}

// RunWithOutputLimit runs Git with the same binary, timeout, environment, and
// argument validation as RunWithEnv while retaining at most limit bytes of
// stdout. overflow reports that the process was canceled after crossing the
// limit; callers must treat it as a failed command.
func (e *Executor) RunWithOutputLimit(ctx context.Context, dir string, extraEnv []string, limit int64, args ...string) (*Result, bool, error) {
	env := append([]string{}, os.Environ()...)
	env = append(env, e.env...)
	env = append(env, extraEnv...)
	return e.runWithOutputLimit(ctx, dir, env, limit, args...)
}

// RunWithOutputLimitCleanEnv runs Git with exactly env, omitting the process
// and executor environments. Callers use it when a repository's local config
// must not be combined with ambient Git configuration injection.
func (e *Executor) RunWithOutputLimitCleanEnv(ctx context.Context, dir string, env []string, limit int64, args ...string) (*Result, bool, error) {
	return e.runWithOutputLimit(ctx, dir, append([]string{}, env...), limit, args...)
}

func (e *Executor) runWithOutputLimit(ctx context.Context, dir string, env []string, limit int64, args ...string) (*Result, bool, error) {
	var stdout bytes.Buffer
	result, overflow, err := e.runWithBoundedOutput(ctx, dir, env, &stdout, limit, args...)
	if result != nil {
		result.Stdout = stdout.String()
	}
	return result, overflow, err
}

// StreamWithOutputLimitCleanEnv streams bounded stdout to dst without storing it
// in Result. The caller must reject overflow and check the command result.
func (e *Executor) StreamWithOutputLimitCleanEnv(ctx context.Context, dir string, env []string, dst io.Writer, limit int64, args ...string) (*Result, bool, error) {
	return e.runWithBoundedOutput(ctx, dir, append([]string{}, env...), dst, limit, args...)
}

func (e *Executor) runWithBoundedOutput(ctx context.Context, dir string, env []string, dst io.Writer, limit int64, args ...string) (*Result, bool, error) {
	start := time.Now()
	if limit <= 0 || dst == nil {
		return &Result{ExitCode: -1}, false, fmt.Errorf("output limit must be positive")
	}
	sanitizedArgs, err := SanitizeArgs(args)
	if err != nil {
		return &Result{Error: err, ExitCode: -1}, false, fmt.Errorf("argument sanitization failed: %w", err)
	}
	commandCtx, cancelCommand := context.WithCancel(ctx)
	defer cancelCommand()
	cmdCtx := commandCtx
	if e.timeout > 0 {
		var cancelTimeout context.CancelFunc
		cmdCtx, cancelTimeout = context.WithTimeout(commandCtx, e.timeout)
		defer cancelTimeout()
	}
	cmd := exec.CommandContext(cmdCtx, e.gitBinary, sanitizedArgs...) // #nosec G204 -- arguments are validated by SanitizeArgs and executed without a shell.
	cmd.Dir = dir
	cmd.Env = env
	cmd.WaitDelay = cancelWaitDelay
	// Stdout is a writer, not StdoutPipe, so exec owns the copy and WaitDelay
	// bounds it: a child holding the pipe open cannot stall the read.
	stdout := &stdoutLimitWriter{dst: dst, remaining: limit, onOverflow: cancelCommand}
	cmd.Stdout = stdout
	var stderr bytes.Buffer
	cmd.Stderr = &outputLimitWriter{w: &stderr, remaining: 128 << 10}
	if err := cmd.Start(); err != nil {
		return &Result{Error: err, ExitCode: -1}, false, nil
	}
	waitErr := ignoreWaitDelay(cmd, cmd.Wait())
	overflow := stdout.exceeded()
	return commandResult("", stderr.String(), waitErr, start), overflow, nil
}

// stdoutLimitWriter keeps the first limit bytes. The first byte past the limit
// marks overflow and cancels git; later output is discarded so the copy drains.
type stdoutLimitWriter struct {
	mu         sync.Mutex
	dst        io.Writer
	remaining  int64
	overflow   bool
	onOverflow func()
}

func (w *stdoutLimitWriter) Write(data []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.overflow {
		return len(data), nil
	}
	if int64(len(data)) > w.remaining {
		n, err := w.dst.Write(data[:w.remaining])
		if err != nil {
			return n, err
		}
		if int64(n) != w.remaining {
			return n, io.ErrShortWrite
		}
		w.overflow = true
		w.onOverflow()
		return len(data), nil
	}
	n, err := w.dst.Write(data)
	w.remaining -= int64(n)
	return n, err
}

func (w *stdoutLimitWriter) exceeded() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.overflow
}

func commandResult(stdout, stderr string, commandErr error, started time.Time) *Result {
	exitCode := 0
	if commandErr != nil {
		var exitError *exec.ExitError
		if errors.As(commandErr, &exitError) {
			exitCode = exitError.ExitCode()
		} else {
			exitCode = -1
		}
	}
	return &Result{Stdout: stdout, Stderr: RedactText(stderr), ExitCode: exitCode, Duration: time.Since(started), Error: commandErr}
}

type outputLimitWriter struct {
	w         *bytes.Buffer
	remaining int64
}

func (w *outputLimitWriter) Write(data []byte) (int, error) {
	original := len(data)
	if w.remaining <= 0 {
		return original, nil
	}
	if int64(len(data)) > w.remaining {
		data = data[:w.remaining]
	}
	w.remaining -= int64(len(data))
	_, err := w.w.Write(data)
	return original, err
}

// RunQuiet executes a Git command and returns only success/failure.
// This is useful for commands where you only care about the exit code.
//
// Example:
//
//	success, err := executor.RunQuiet(ctx, "/path/to/repo", "rev-parse", "--git-dir")
func (e *Executor) RunQuiet(ctx context.Context, dir string, args ...string) (bool, error) {
	result, err := e.Run(ctx, dir, args...)
	if err != nil {
		return false, err
	}

	return result.ExitCode == 0, nil
}

// RunOutput executes a Git command and returns only stdout.
// This is useful for commands where you need to parse the output.
// Returns an error if the command fails (non-zero exit code).
//
// Example:
//
//	branch, err := executor.RunOutput(ctx, "/path/to/repo", "rev-parse", "--abbrev-ref", "HEAD")
func (e *Executor) RunOutput(ctx context.Context, dir string, args ...string) (string, error) {
	return e.RunOutputWithEnv(ctx, dir, nil, args...)
}

// RunOutputWithEnv applies extra environment variables to this command only.
func (e *Executor) RunOutputWithEnv(ctx context.Context, dir string, extraEnv []string, args ...string) (string, error) {
	result, err := e.RunWithEnv(ctx, dir, extraEnv, args...)
	if err != nil {
		return "", err
	}

	if result.ExitCode != 0 {
		return "", &GitError{
			Command:  RedactText("git " + strings.Join(args, " ")),
			ExitCode: result.ExitCode,
			Stderr:   result.Stderr,
			Cause:    result.Error,
		}
	}

	return strings.TrimSpace(result.Stdout), nil
}

// RunLines executes a Git command and returns stdout as a slice of lines.
// Empty lines are filtered out. Returns an error if the command fails.
//
// Example:
//
//	files, err := executor.RunLines(ctx, "/path/to/repo", "ls-files")
func (e *Executor) RunLines(ctx context.Context, dir string, args ...string) ([]string, error) {
	output, err := e.RunOutput(ctx, dir, args...)
	if err != nil {
		return nil, err
	}

	if output == "" {
		return []string{}, nil
	}

	lines := strings.Split(output, "\n")
	filtered := make([]string, 0, len(lines))
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line != "" {
			filtered = append(filtered, line)
		}
	}

	return filtered, nil
}

// IsGitRepository checks if the directory is a Git repository root.
// It verifies that the directory itself contains a .git directory or file,
// not just that it's inside a Git repository (which git rev-parse would detect).
func (e *Executor) IsGitRepository(ctx context.Context, dir string) bool {
	gitPath := filepath.Join(dir, ".git")
	_, err := os.Stat(gitPath)
	return err == nil
}

// GetGitVersion returns the Git version string.
// Example: "2.40.0".
func (e *Executor) GetGitVersion(ctx context.Context) (string, error) {
	output, err := e.RunOutput(ctx, "", "version")
	if err != nil {
		return "", err
	}

	// Parse "git version 2.40.0" -> "2.40.0"
	parts := strings.Fields(output)
	if len(parts) >= 3 {
		return parts[2], nil
	}

	return output, nil
}

// GitError represents a Git command execution error.
type GitError struct {
	// Command is the Git command that failed.
	Command string

	// ExitCode is the Git exit code.
	ExitCode int

	// Stderr is the error output from Git.
	Stderr string

	// Cause is the underlying error, if any.
	Cause error
}

// Error implements the error interface.
func (e *GitError) Error() string {
	msg := fmt.Sprintf("git command failed: %s (exit code %d)", e.Command, e.ExitCode)
	if e.ExitCode < 0 && e.Cause != nil {
		// git did not start or was killed, which only Cause explains.
		msg += ": " + e.Cause.Error()
	}
	if e.Stderr != "" {
		msg += "\n" + e.Stderr
	}
	return msg
}

// Unwrap implements error unwrapping.
func (e *GitError) Unwrap() error {
	return e.Cause
}

// Is implements error comparison.
func (e *GitError) Is(target error) bool {
	_, ok := target.(*GitError)
	return ok
}

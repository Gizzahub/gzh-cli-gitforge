// Copyright (c) 2026 Gizzahub
// SPDX-License-Identifier: MIT

package cmd

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/gizzahub/gzh-cli-gitforge/pkg/cliutil"
	"github.com/gizzahub/gzh-cli-gitforge/pkg/fetchblock"
)

// blockCmd runs one command as a block in which status reuses fetch results.
var blockCmd = &cobra.Command{
	Use:   "block -- <command> [args...]",
	Short: "Run a command as a block that reuses fetch results",
	Long: cliutil.QuickStartHelp(`  # Declare a block, use it, and end it with exit
  gz-git block -- zsh

  # Run a script as one block
  gz-git block -- ./scripts/morning.sh

  # Several commands in one line
  gz-git block -- sh -c 'gz-git status ~/work; gz-git status ~/work --format json'

Inside the block, status (also forge status and workspace status) fetches each
repository once and then reuses that result. Reuse ends when the command exits,
and at the latest 5 minutes after the block started; the command itself keeps
running and status fetches again. Only a successful fetch is reused.

Outside a block, status always fetches. pull, push, fetch, update,
status --watch and the --tui views contact the remote inside a block too.

The exit code is that of the command.`),
	Args:                  cobra.ArbitraryArgs,
	DisableFlagsInUseLine: true,
	RunE:                  runBlock,
}

func init() {
	rootCmd.AddCommand(blockCmd)
}

func runBlock(cmd *cobra.Command, args []string) error {
	if cmd.ArgsLenAtDash() != 0 || len(args) == 0 {
		return fmt.Errorf("a block needs a command after '--': use 'gz-git block -- <command> [args...]'")
	}

	block, err := fetchblock.Start()
	if err != nil {
		return err
	}
	runErr := runBlockCommand(args, block.Env())
	if err := block.End(); err != nil {
		// Without its metadata the block is over; only files are left behind.
		fmt.Fprintf(cmd.ErrOrStderr(), "Warning: %v\n", err)
	}
	return runErr
}

func runBlockCommand(args []string, env string) error {
	// #nosec G204 -- running the caller's command is the purpose; it is invoked as argv, never through a shell.
	child := exec.Command(args[0], args[1:]...) //nolint:noctx // the child decides when the block ends.
	child.Stdin, child.Stdout, child.Stderr = os.Stdin, os.Stdout, os.Stderr
	child.Env = append(os.Environ(), env)

	// gz-git must outlive the child to remove the block. Notify rather than
	// Ignore, because a child inherits ignored signals.
	signals := make(chan os.Signal, 4)
	signal.Notify(signals, os.Interrupt, syscall.SIGQUIT, syscall.SIGTERM, syscall.SIGHUP)
	defer signal.Stop(signals)

	if err := child.Start(); err != nil {
		code := 126 // as a shell reports a command it cannot execute
		if errors.Is(err, exec.ErrNotFound) || errors.Is(err, os.ErrNotExist) {
			code = 127
		}
		return cliutil.NewExitError(code, fmt.Errorf("run %s: %w", args[0], err))
	}
	done := make(chan struct{})
	go func() {
		for {
			select {
			case sig := <-signals:
				// The terminal already sends Ctrl-C and Ctrl-\ to the child.
				if sig == syscall.SIGTERM || sig == syscall.SIGHUP {
					_ = child.Process.Signal(sig)
				}
			case <-done:
				return
			}
		}
	}()
	err := child.Wait()
	close(done)

	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return &cliutil.ExitError{Code: childExitCode(exitErr)}
	}
	return err
}

// childExitCode follows the shell convention for a command ended by a signal.
func childExitCode(err *exec.ExitError) int {
	if status, ok := err.Sys().(syscall.WaitStatus); ok && status.Signaled() {
		return 128 + int(status.Signal())
	}
	return err.ExitCode()
}

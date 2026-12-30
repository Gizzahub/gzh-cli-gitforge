// Copyright (c) 2026 Gizzahub
// SPDX-License-Identifier: MIT

package cmd

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os/signal"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/gizzahub/gzh-cli-gitforge/internal/tasksync"
	"github.com/gizzahub/gzh-cli-gitforge/pkg/cliutil"
)

const (
	defaultRecoveryTimeout  = 2 * time.Minute
	recoveryDeliveryTimeout = 5 * time.Second
)

func newTaskSyncRecoveryCommand() *cobra.Command {
	var timeout time.Duration
	command := &cobra.Command{
		Use:          "task-sync-recovery",
		Short:        "Exchange one detached Git recovery request over stdio",
		Hidden:       true,
		Args:         cobra.NoArgs,
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if timeout <= 0 {
				return cliutil.NewExitError(2, fmt.Errorf("recovery timeout must be positive"))
			}
			// Preserve the delivery error when the reader closes its pipe.
			signal.Ignore(syscall.SIGPIPE)
			return runRecoveryCommand(cmd.Context(), cmd.InOrStdin(), cmd.OutOrStdout(), timeout)
		},
	}
	command.Flags().DurationVar(&timeout, "timeout", defaultRecoveryTimeout, "Deadline for request input and Git work")
	return command
}

func runRecoveryCommand(ctx context.Context, input io.Reader, output io.Writer, timeout time.Duration) error {
	operation, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	frame, err := readRecoveryFrame(operation, input)
	if err != nil {
		return cliutil.NewExitError(2, err)
	}
	response, err := tasksync.HandleRecoveryFrame(operation, frame)
	if err != nil {
		return cliutil.NewExitError(2, err)
	}
	// An expired operation can still have an uncertain result to deliver.
	delivery, cancelDelivery := context.WithTimeout(ctx, recoveryDeliveryTimeout)
	defer cancelDelivery()
	if err := writeRecoveryResponse(delivery, output, response); err != nil {
		return cliutil.NewExitError(3, fmt.Errorf("recovery result could not be delivered: %w", err))
	}
	return nil
}

type recoveryRead struct {
	frame []byte
	err   error
}

// These I/O workers belong to the one-shot command process. A caller keeping a
// pipe open cannot delay the command's exit after its deadline.
func readRecoveryFrame(ctx context.Context, input io.Reader) ([]byte, error) {
	done := make(chan recoveryRead, 1)
	go func() {
		frame, err := io.ReadAll(io.LimitReader(input, tasksync.RecoveryMaxFrame+2))
		done <- recoveryRead{frame: frame, err: err}
	}()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case result := <-done:
		if result.err != nil {
			return nil, fmt.Errorf("read Git recovery request: %w", result.err)
		}
		size := len(result.frame)
		if size < 2 || size > tasksync.RecoveryMaxFrame+1 || result.frame[size-1] != '\n' {
			return nil, fmt.Errorf("expected a bounded JSON line followed by EOF")
		}
		return result.frame[:size-1], nil
	}
}

func writeRecoveryResponse(ctx context.Context, output io.Writer, response tasksync.RecoveryResponse) error {
	frame, err := json.Marshal(response)
	if err != nil || len(frame) > tasksync.RecoveryMaxFrame {
		return fmt.Errorf("recovery response exceeds its format or size limit")
	}
	frame = append(frame, '\n')
	done := make(chan error, 1)
	go func() {
		written, err := output.Write(frame)
		if err == nil && written != len(frame) {
			err = io.ErrShortWrite
		}
		done <- err
	}()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case err := <-done:
		return err
	}
}

func init() {
	rootCmd.AddCommand(textOutput(newTaskSyncRecoveryCommand()))
}

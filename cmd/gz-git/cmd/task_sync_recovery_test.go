// Copyright (c) 2026 Gizzahub
// SPDX-License-Identifier: MIT

package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gizzahub/gzh-cli-gitforge/internal/tasksync"
	"github.com/gizzahub/gzh-cli-gitforge/pkg/cliutil"
)

func TestTaskSyncRecoveryCommandReturnsGitOutcome(t *testing.T) {
	input := recoveryCommandLine(t)
	command := newTaskSyncRecoveryCommand()
	command.SetIn(bytes.NewReader(input))
	var output bytes.Buffer
	command.SetOut(&output)
	if err := command.ExecuteContext(t.Context()); err != nil {
		t.Fatal(err)
	}
	var result tasksync.RecoveryResponse
	if err := json.Unmarshal(output.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.Protocol != tasksync.RecoveryProtocol || result.Operation != "prepare" ||
		result.Outcome != tasksync.OutcomeRefused || bytes.Count(output.Bytes(), []byte("\n")) != 1 {
		t.Fatalf("unexpected response: %s", output.String())
	}
}

func TestTaskSyncRecoveryCommandRejectsExtraInputAndPartialDelivery(t *testing.T) {
	input := recoveryCommandLine(t)
	for _, frame := range [][]byte{input[:len(input)-1], append(bytes.Clone(input), input...)} {
		var output bytes.Buffer
		err := runRecoveryCommand(t.Context(), bytes.NewReader(frame), &output, time.Minute)
		if cliutil.ExitCodeForError(err) != 2 || output.Len() != 0 {
			t.Fatalf("invalid frame exit = %v, output %q", err, output.String())
		}
	}
	err := runRecoveryCommand(t.Context(), bytes.NewReader(input), partialRecoveryWriter{}, time.Minute)
	if cliutil.ExitCodeForError(err) != 3 || !errors.Is(err, io.ErrShortWrite) {
		t.Fatalf("partial delivery exit = %v", err)
	}
}

func TestRecoveryCommandCanceledIO(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	reader, writer := io.Pipe()
	defer reader.Close()
	defer writer.Close()
	if _, err := readRecoveryFrame(ctx, reader); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled input = %v", err)
	}
	// Use a separate pipe so the input worker cannot consume written output.
	responseReader, responseWriter := io.Pipe()
	defer responseReader.Close()
	defer responseWriter.Close()
	if err := writeRecoveryResponse(ctx, responseWriter, tasksync.RecoveryResponse{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled output = %v", err)
	}
}

type partialRecoveryWriter struct{}

func (partialRecoveryWriter) Write(data []byte) (int, error) { return len(data) - 1, nil }

func recoveryCommandLine(t *testing.T) []byte {
	t.Helper()
	root := t.TempDir()
	request := tasksync.RecoveryRequest{
		Protocol: tasksync.RecoveryProtocol, Operation: "prepare",
		Binding: tasksync.RecoveryBinding{
			CanonicalWorktree: filepath.Join(root, "absent-control"),
			TaskWorktree:      filepath.Join(root, "absent-task"),
			CommonDir:         filepath.Join(root, "absent-control", ".git"),
			TaskBranch:        "task/demo", SourceRef: "main",
			ExpectedTaskHEAD: strings.Repeat("a", 40), SourceOID: strings.Repeat("b", 40),
		},
	}
	data, err := json.Marshal(request)
	if err != nil {
		t.Fatal(err)
	}
	return append(data, '\n')
}

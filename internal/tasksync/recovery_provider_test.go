// Copyright (c) 2026 Gizzahub
// SPDX-License-Identifier: MIT

package tasksync

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func recoveryFixtureRequest(binding Request) RecoveryRequest {
	return RecoveryRequest{Protocol: RecoveryProtocol, Operation: "prepare", Binding: RecoveryBinding(binding)}
}

func marshalRecovery(t *testing.T, request RecoveryRequest) []byte {
	t.Helper()
	frame, err := json.Marshal(request)
	if err != nil {
		t.Fatal(err)
	}
	return frame
}

func TestRecoveryFrameRejectsAmbiguousInputsBeforeDispatch(t *testing.T) {
	root := t.TempDir()
	request := recoveryFixtureRequest(Request{
		CanonicalWorktree: filepath.Join(root, "control"), TaskWorktree: filepath.Join(root, "task"),
		CommonDir:  filepath.Join(root, "control", ".git"),
		TaskBranch: "task/example", SourceRef: "main", ExpectedTaskHEAD: strings.Repeat("a", 40), SourceOID: strings.Repeat("b", 40),
	})
	valid := marshalRecovery(t, request)
	relative := request
	relative.Binding.TaskWorktree = "relative/task"
	for _, tc := range []struct {
		name  string
		frame []byte
	}{
		{"duplicate", bytes.Replace(valid, []byte(`"operation":"prepare"`), []byte(`"operation":"prepare","operation":"prepare"`), 1)},
		{"case alias", bytes.Replace(valid, []byte(`"source_oid"`), []byte(`"Source_Oid"`), 1)},
		{"unknown nested", bytes.Replace(valid, []byte(`"source_oid"`), []byte(`"unknown":true,"source_oid"`), 1)},
		{"extra JSON", append(bytes.Clone(valid), []byte(`{}`)...)},
		{"wrong protocol", bytes.Replace(valid, []byte(RecoveryProtocol), []byte("task-sync-recovery-v2"), 1)},
		{"caller bookkeeping", bytes.Replace(valid, []byte(`"binding":`), []byte(`"plan_id":"unrelated","binding":`), 1)},
		{"oversize", bytes.Repeat([]byte(" "), RecoveryMaxFrame+1)},
		{"incorrect shape", bytes.Replace(valid, []byte(`"operation":"prepare"`), []byte(`"operation":[[[[[[[[[[[[[1]]]]]]]]]]]]]`), 1)},
		{"relative path", marshalRecovery(t, relative)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if result, err := HandleRecoveryFrame(t.Context(), tc.frame); err == nil || result.Outcome != "" {
				t.Fatalf("recovery accepted malformed input: %+v, %v", result, err)
			}
		})
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if response, err := HandleRecoveryFrame(ctx, valid); err != nil || response.Outcome != OutcomeRefused || response.ReasonCode != "context_ended_before_dispatch" {
		t.Fatalf("recovery with canceled context = %+v, %v", response, err)
	}
}

func TestRecoveryFrameCarriesCheckpointIntoContinuation(t *testing.T) {
	f := newFixture(t, true)
	parent, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(parent, 0o700); err != nil {
		t.Fatal(err)
	}
	request := recoveryFixtureRequest(f.request())
	request.ScratchStorage, request.AllowedPaths = parent, []string{"shared.txt"}
	frame := marshalRecovery(t, request)
	paused, err := HandleRecoveryFrame(t.Context(), frame)
	if err != nil || paused.Outcome != OutcomeConflict || paused.Checkpoint == nil {
		t.Fatalf("prepare response = %+v, %v", paused, err)
	}
	scratch := paused.Checkpoint.ScratchPath
	t.Cleanup(func() { runGit(t, f.canonical, "worktree", "remove", "--force", "--", scratch) })
	write(t, filepath.Join(scratch, "shared.txt"), "resolved by provider caller\n")
	runGit(t, scratch, "add", "--", "shared.txt")
	request.Operation = "continue"
	request.Checkpoint = paused.Checkpoint
	assertRecoveryCheckpointBusy(t, request)
	final, err := HandleRecoveryFrame(t.Context(), marshalRecovery(t, request))
	if err != nil || final.Outcome != OutcomePrepared || final.Prepared == nil || !final.RetainedScratch {
		t.Fatalf("continue response = %+v, %v", final, err)
	}
	if current := gitOutput(t, f.task, "rev-parse", "HEAD"); current != f.taskHead {
		t.Fatalf("original task moved to %s", current)
	}
	if err := Release(t.Context(), f.canonical, PreparedCandidate(CandidateDescriptor(*final.Prepared))); err != nil {
		t.Fatal(err)
	}
}

func assertRecoveryCheckpointBusy(t *testing.T, request RecoveryRequest) {
	t.Helper()
	storage, err := openConflictStorage(Request(request.Binding), request.ScratchStorage)
	if err != nil {
		t.Fatal(err)
	}
	defer storage.Close()
	scratch, err := reopenConflictScratch(storage, ConflictCheckpoint{
		ScratchPath: request.Checkpoint.ScratchPath, ScratchGitDir: request.Checkpoint.ScratchGitDir,
	})
	if err != nil {
		t.Fatal(err)
	}
	lock, err := scratch.lockOperation()
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	for _, operation := range []string{"continue", "cancel"} {
		request.Operation = operation
		got, err := HandleRecoveryFrame(t.Context(), marshalRecovery(t, request))
		if err != nil || got.Outcome != OutcomeRefused || got.ReasonCode != "checkpoint_busy" || got.Preservation != nil {
			t.Fatalf("%s while checkpoint is locked = %+v, %v", operation, got, err)
		}
	}
}

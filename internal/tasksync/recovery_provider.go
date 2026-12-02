// Copyright (c) 2026 Gizzahub
// SPDX-License-Identifier: MIT

package tasksync

import (
	"context"
	"fmt"
)

// RecoveryResponse reports the Git outcome and any private local artifacts.
type RecoveryResponse struct {
	Protocol            string              `json:"protocol"`
	Operation           string              `json:"operation"`
	Outcome             Outcome             `json:"outcome"`
	ReasonCode          string              `json:"reason_code,omitempty"`
	OriginalUnchanged   bool                `json:"original_unchanged"`
	RetainedScratch     bool                `json:"retained_scratch"`
	RetainedScratchPath string              `json:"retained_scratch_path,omitempty"`
	Checkpoint          *RecoveryCheckpoint `json:"checkpoint,omitempty"`
	Prepared            *RecoveryCandidate  `json:"prepared,omitempty"`
	PossibleCandidate   *RecoveryCandidate  `json:"possible_candidate,omitempty"`
	Preservation        *RecoveryArtifact   `json:"preservation,omitempty"`
}

// RecoveryCandidate identifies a private candidate ref and its pinned input.
type RecoveryCandidate struct {
	Handle       string `json:"handle"`
	CandidateOID string `json:"candidate_oid"`
	SourceOID    string `json:"source_oid"`
	OriginalHEAD string `json:"original_head"`
	CommonDir    string `json:"common_dir"`
}

// RecoveryArtifact references preserved cancellation data.
type RecoveryArtifact struct {
	ID     string `json:"id"`
	SHA256 string `json:"sha256,omitempty"`
}

// HandleRecoveryFrame accepts one bounded JSON payload without its line
// terminator. The caller supplies the deadline. Continue and cancel take an
// exclusive operation lock on the detached checkpoint.
func HandleRecoveryFrame(ctx context.Context, frame []byte) (RecoveryResponse, error) {
	request, err := decodeRecoveryRequest(frame)
	if err != nil {
		return RecoveryResponse{}, err
	}
	response := RecoveryResponse{Protocol: RecoveryProtocol, Operation: request.Operation}
	select {
	case <-ctx.Done():
		response.Outcome, response.ReasonCode = OutcomeRefused, "context_ended_before_dispatch"
		return response, nil
	default:
	}
	response.collect(request.execute(ctx))
	if ctx.Err() != nil && response.Outcome != OutcomeRefused {
		response.Outcome, response.ReasonCode = OutcomeUncertain, "context_ended"
	}
	return response, nil
}

func (request RecoveryRequest) execute(ctx context.Context) Result {
	binding := Request(request.Binding)
	if request.Operation == "prepare" {
		if len(request.AllowedPaths) == 0 {
			return PrepareClean(ctx, binding)
		}
		return PrepareWithConflicts(ctx, binding, request.ScratchStorage, request.AllowedPaths)
	}
	saved := request.Checkpoint
	checkpoint := ConflictCheckpoint{
		Request: binding, ScratchPath: saved.ScratchPath, ScratchGitDir: saved.ScratchGitDir,
		ScratchHEAD: saved.ScratchHEAD, RebaseHEAD: saved.RebaseHEAD, IndexDigest: saved.IndexDigest,
		RebaseDigest: saved.RebaseDigest, ConflictPaths: saved.ConflictPaths, AllowedPaths: request.AllowedPaths,
	}
	switch request.Operation {
	case "continue":
		return ContinueConflict(ctx, checkpoint, request.ScratchStorage)
	case "cancel":
		return CancelConflict(ctx, checkpoint, request.ScratchStorage)
	default:
		return refused(fmt.Errorf("unsupported recovery operation"))
	}
}

func (response *RecoveryResponse) collect(result Result) {
	response.Outcome = result.Outcome
	response.OriginalUnchanged = result.OriginalUnchanged
	response.RetainedScratch = result.RetainedScratch
	response.RetainedScratchPath = result.RetainedScratchPath
	switch result.Outcome {
	case OutcomeRefused:
		response.ReasonCode = "provider_refused"
		if result.Reason == errCheckpointBusy.Error() {
			response.ReasonCode = "checkpoint_busy"
		}
	case OutcomeUncertain:
		response.ReasonCode = "provider_uncertain"
	case OutcomePrepared, OutcomeConflict, OutcomeCanceled:
	case OutcomeApplied:
		response.Outcome, response.ReasonCode = OutcomeUncertain, "unexpected_provider_outcome"
	}
	if result.Conflict != nil {
		state := result.Conflict
		response.Checkpoint = &RecoveryCheckpoint{
			ScratchPath: state.ScratchPath, ScratchGitDir: state.ScratchGitDir,
			ScratchHEAD: state.ScratchHEAD, RebaseHEAD: state.RebaseHEAD, ConflictPaths: state.ConflictPaths,
			IndexDigest: state.IndexDigest, RebaseDigest: state.RebaseDigest,
		}
	}
	if result.Prepared != nil {
		candidate := RecoveryCandidate(result.Prepared.Descriptor())
		response.Prepared = &candidate
	}
	if result.PossibleCandidate != nil {
		candidate := RecoveryCandidate(*result.PossibleCandidate)
		response.PossibleCandidate = &candidate
	}
	if result.Preservation != nil {
		artifact := RecoveryArtifact(*result.Preservation)
		response.Preservation = &artifact
	}
}

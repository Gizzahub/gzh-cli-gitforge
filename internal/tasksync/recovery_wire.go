// Copyright (c) 2026 Gizzahub
// SPDX-License-Identifier: MIT

package tasksync

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"reflect"
	"strings"
	"unicode/utf8"

	"github.com/gizzahub/gzh-cli-gitforge/internal/gitcmd"
)

const (
	// RecoveryProtocol identifies the version of detached recovery payloads.
	RecoveryProtocol = "task-sync-recovery-v1"
	recoveryMaxDepth = 12
	// RecoveryMaxFrame limits either JSON payload, excluding its terminator.
	RecoveryMaxFrame = 1 << 20
)

// RecoveryRequest describes one local Git recovery operation.
type RecoveryRequest struct {
	Protocol       string              `json:"protocol"`
	Operation      string              `json:"operation"`
	Binding        RecoveryBinding     `json:"binding"`
	ScratchStorage string              `json:"scratch_storage,omitempty"`
	AllowedPaths   []string            `json:"allowed_paths,omitempty"`
	Checkpoint     *RecoveryCheckpoint `json:"checkpoint,omitempty"`
}

// RecoveryBinding keeps wire tags separate from the persisted archive format.
type RecoveryBinding struct {
	CanonicalWorktree string `json:"canonical_worktree"`
	TaskWorktree      string `json:"task_worktree"`
	CommonDir         string `json:"common_dir"`
	TaskBranch        string `json:"task_branch"`
	ExpectedTaskHEAD  string `json:"expected_task_head"`
	SourceRef         string `json:"source_ref"`
	SourceOID         string `json:"source_oid"`
}

// RecoveryCheckpoint binds a stopped replay to its checked index and rebase state.
type RecoveryCheckpoint struct {
	ScratchPath   string   `json:"scratch_path"`
	ScratchGitDir string   `json:"scratch_git_dir"`
	ScratchHEAD   string   `json:"scratch_head"`
	RebaseHEAD    string   `json:"rebase_head"`
	ConflictPaths []string `json:"conflict_paths"`
	IndexDigest   string   `json:"index_digest"`
	RebaseDigest  string   `json:"rebase_digest"`
}

func decodeRecoveryRequest(frame []byte) (RecoveryRequest, error) {
	if len(frame) == 0 || len(frame) > RecoveryMaxFrame || !utf8.Valid(frame) || bytes.ContainsAny(frame, "\r\n") {
		return RecoveryRequest{}, fmt.Errorf("invalid recovery request frame")
	}
	check := json.NewDecoder(bytes.NewReader(frame))
	check.UseNumber()
	if err := checkRecoveryJSON(check, reflect.TypeFor[RecoveryRequest](), 0); err != nil {
		return RecoveryRequest{}, err
	}
	if _, err := check.Token(); !errors.Is(err, io.EOF) {
		return RecoveryRequest{}, fmt.Errorf("recovery frame contains trailing data")
	}
	var request RecoveryRequest
	if err := json.Unmarshal(frame, &request); err != nil {
		return RecoveryRequest{}, fmt.Errorf("invalid recovery request types")
	}
	return request, request.validate()
}

// encoding/json accepts case aliases and repeated keys. Validate the exact
// structured field names and uniqueness before decoding the typed payload.
func checkRecoveryJSON(decoder *json.Decoder, shape reflect.Type, depth int) error {
	if depth > recoveryMaxDepth {
		return fmt.Errorf("recovery request nesting exceeds the limit")
	}
	token, err := decoder.Token()
	if err != nil || token == nil {
		return fmt.Errorf("invalid recovery JSON value")
	}
	if shape.Kind() == reflect.Pointer {
		shape = shape.Elem()
	}
	switch token {
	case json.Delim('{'):
		if shape.Kind() != reflect.Struct {
			return fmt.Errorf("unexpected object in recovery request")
		}
		return checkRecoveryObject(decoder, shape, depth)
	case json.Delim('['):
		if shape.Kind() != reflect.Slice {
			return fmt.Errorf("unexpected array in recovery request")
		}
		for decoder.More() {
			if err := checkRecoveryJSON(decoder, shape.Elem(), depth+1); err != nil {
				return err
			}
		}
		_, err := decoder.Token()
		return err
	default:
		if shape.Kind() == reflect.Struct || shape.Kind() == reflect.Slice {
			return fmt.Errorf("expected structured recovery JSON")
		}
		return nil
	}
}

func checkRecoveryObject(decoder *json.Decoder, shape reflect.Type, depth int) error {
	keys := make(map[string]reflect.Type, shape.NumField())
	for i := range shape.NumField() {
		field := shape.Field(i)
		name, _, _ := strings.Cut(field.Tag.Get("json"), ",")
		keys[name] = field.Type
	}
	for decoder.More() {
		key, err := decoder.Token()
		name, ok := key.(string)
		field := keys[name]
		if err != nil || !ok || field == nil {
			return fmt.Errorf("unknown or duplicate recovery JSON field")
		}
		delete(keys, name)
		if err := checkRecoveryJSON(decoder, field, depth+1); err != nil {
			return err
		}
	}
	_, err := decoder.Token()
	return err
}

func (request RecoveryRequest) validate() error {
	if request.Protocol != RecoveryProtocol {
		return fmt.Errorf("unsupported recovery protocol")
	}
	if err := request.Binding.validate(); err != nil {
		return err
	}
	if request.ScratchStorage != "" && !recoveryPath(request.ScratchStorage) {
		return fmt.Errorf("invalid recovery storage path")
	}
	switch request.Operation {
	case "prepare":
		if request.Checkpoint != nil || (request.ScratchStorage == "") != (len(request.AllowedPaths) == 0) {
			return fmt.Errorf("invalid recovery preparation fields")
		}
		if len(request.AllowedPaths) == 0 {
			return nil
		}
	case "continue", "cancel":
		if request.ScratchStorage == "" || request.Checkpoint == nil {
			return fmt.Errorf("incomplete recovery checkpoint request")
		}
	default:
		return fmt.Errorf("unsupported recovery operation")
	}
	allowed, err := conflictPathSet(request.AllowedPaths)
	if err != nil {
		return err
	}
	if request.Checkpoint != nil {
		return request.Checkpoint.validate(allowed, len(request.Binding.ExpectedTaskHEAD))
	}
	return nil
}

func (binding RecoveryBinding) validate() error {
	if !recoveryPath(binding.CanonicalWorktree) || !recoveryPath(binding.TaskWorktree) || !recoveryPath(binding.CommonDir) ||
		binding.TaskBranch == "" || binding.SourceRef == "" ||
		!validOID(binding.ExpectedTaskHEAD) || len(binding.ExpectedTaskHEAD) != len(binding.SourceOID) || !validOID(binding.SourceOID) {
		return fmt.Errorf("incomplete recovery Git binding")
	}
	if gitcmd.SanitizeBranchName(binding.TaskBranch) != nil || gitcmd.SanitizeBranchName(binding.SourceRef) != nil {
		return fmt.Errorf("invalid recovery Git reference")
	}
	return nil
}

func (checkpoint RecoveryCheckpoint) validate(allowed map[string]bool, oidLength int) error {
	if !recoveryPath(checkpoint.ScratchPath) || !recoveryPath(checkpoint.ScratchGitDir) ||
		!validOID(checkpoint.ScratchHEAD) || len(checkpoint.ScratchHEAD) != oidLength ||
		!validOID(checkpoint.RebaseHEAD) || len(checkpoint.RebaseHEAD) != oidLength ||
		!recoveryDigest(checkpoint.IndexDigest) || !recoveryDigest(checkpoint.RebaseDigest) {
		return fmt.Errorf("invalid recovery checkpoint binding")
	}
	conflicts, err := conflictPathSet(checkpoint.ConflictPaths)
	if err != nil {
		return err
	}
	for name := range conflicts {
		if !allowed[name] {
			return fmt.Errorf("checkpoint conflict exceeds the approved path scope")
		}
	}
	return nil
}

func recoveryDigest(value string) bool {
	return len(value) == 64 && strings.ToLower(value) == value && hexOnly(value)
}

func recoveryPath(value string) bool {
	return filepath.IsAbs(value) && filepath.Clean(value) == value && gitcmd.SanitizePath(value) == nil
}

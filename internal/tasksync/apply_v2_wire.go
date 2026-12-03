// Copyright (c) 2026 Gizzahub
// SPDX-License-Identifier: MIT

package tasksync

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"reflect"
	"strings"
	"unicode/utf8"
)

// ApplyV2Protocol identifies the Git-only local apply exchange.
const ApplyV2Protocol = "task-sync-apply-v2"

const applyV2Schema = 2

type applyV2Inbound struct {
	Schema   int           `json:"schema"`
	Type     string        `json:"type"`
	Step     *string       `json:"step"`
	Sequence *uint64       `json:"sequence"`
	Begin    *applyV2Begin `json:"begin,omitempty"`
}

type applyV2Begin struct {
	Binding        RecoveryBinding    `json:"binding"`
	Candidate      coprocessCandidate `json:"candidate"`
	AllowedPaths   []string           `json:"allowed_paths"`
	ProtectedPaths []string           `json:"protected_paths,omitempty"`
}

type applyV2Message struct {
	Schema   int              `json:"schema"`
	Type     string           `json:"type"`
	Step     string           `json:"step"`
	Sequence uint64           `json:"sequence"`
	Record   *coprocessRecord `json:"record,omitempty"`
	Result   *CoprocessResult `json:"result,omitempty"`
}

func decodeApplyV2(frame []byte) (applyV2Inbound, error) {
	var message applyV2Inbound
	if len(frame) == 0 || len(frame) > coprocessMaxLine || !utf8.Valid(frame) || bytes.ContainsAny(frame, "\r\n") {
		return message, errors.New("invalid apply-v2 frame")
	}
	decoder := json.NewDecoder(bytes.NewReader(frame))
	decoder.UseNumber()
	if err := checkExactJSON(decoder, reflect.TypeFor[applyV2Inbound](), 0); err != nil {
		return message, fmt.Errorf("invalid apply-v2 JSON: %w", err)
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return message, errors.New("apply-v2 frame contains trailing data")
	}
	if err := json.Unmarshal(frame, &message); err != nil {
		return message, errors.New("invalid apply-v2 field types")
	}
	if message.Schema != applyV2Schema || message.Step == nil || message.Sequence == nil {
		return message, errors.New("apply-v2 envelope is incomplete")
	}
	switch message.Type {
	case coprocessBeginType:
		if message.Begin == nil || *message.Step != "" || *message.Sequence != 0 {
			return message, errors.New("invalid apply-v2 begin envelope")
		}
	case coprocessAckType, coprocessDenyType:
		if message.Begin != nil {
			return message, errors.New("apply-v2 reply carries a begin payload")
		}
	default:
		return message, errors.New("unsupported apply-v2 message")
	}
	return message, nil
}

func (begin applyV2Begin) scope() (candidateApplyScope, error) {
	scope := candidateApplyScope{
		Request:        Request(begin.Binding),
		AllowedPaths:   begin.AllowedPaths,
		ProtectedPaths: begin.ProtectedPaths,
	}
	if err := begin.Binding.validate(); err != nil {
		return scope, err
	}
	if err := validateRequest(scope.Request); err != nil {
		return scope, err
	}
	if err := begin.validateCandidate(); err != nil {
		return scope, err
	}
	if _, err := conflictPathSet(scope.AllowedPaths); err != nil {
		return scope, fmt.Errorf("invalid allowed paths: %w", err)
	}
	if len(scope.ProtectedPaths) > 0 {
		if _, err := conflictPathSet(scope.ProtectedPaths); err != nil {
			return scope, fmt.Errorf("invalid protected paths: %w", err)
		}
	}
	return scope, nil
}

func (begin applyV2Begin) validateCandidate() error {
	c := begin.Candidate
	b := begin.Binding
	if len(c.Handle) != 32 || strings.ToLower(c.Handle) != c.Handle || !hexOnly(c.Handle) ||
		len(c.CandidateOID) != len(b.ExpectedTaskHEAD) || !validOID(c.CandidateOID) ||
		c.SourceOID != b.SourceOID || c.OriginalHEAD != b.ExpectedTaskHEAD || c.CommonDir != b.CommonDir {
		return errors.New("candidate differs from the apply-v2 Git binding")
	}
	for _, oid := range []string{c.CandidateOID, b.ExpectedTaskHEAD, b.SourceOID} {
		if strings.ToLower(oid) != oid || strings.TrimLeft(oid, "0") == "" {
			return errors.New("apply-v2 requires canonical nonzero object IDs")
		}
	}
	return nil
}

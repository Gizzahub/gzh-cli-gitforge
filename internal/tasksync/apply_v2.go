// Copyright (c) 2026 Gizzahub
// SPDX-License-Identifier: MIT

package tasksync

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"time"
)

type applyV2Session struct {
	lines      <-chan coprocessLine
	out        io.Writer
	timeout    time.Duration
	binding    string
	sequence   uint64
	nextStep   int
	step       string
	lost       bool
	outputLost bool
}

type applyV2Func func(context.Context, candidateApplyScope, CandidateDescriptor, candidateApplyLease) ApplyResult

// RunApplyV2 serves one bounded local Git apply exchange.
func RunApplyV2(ctx context.Context, in io.Reader, out io.Writer, timeout time.Duration) error {
	return runApplyV2(ctx, in, out, timeout, applyCandidate)
}

func runApplyV2(ctx context.Context, in io.Reader, out io.Writer, timeout time.Duration, apply applyV2Func) error {
	if timeout <= 0 {
		timeout = DefaultCoprocessResponseTimeout
	}
	done := make(chan struct{})
	defer close(done)
	s := &applyV2Session{out: out, timeout: timeout, lines: scanCoprocessLines(in, done, scanApplyV2Line, coprocessMaxLine+1)}
	message, err := s.receive(ctx)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrCoprocessBegin, err)
	}
	if message.Type != coprocessBeginType {
		return fmt.Errorf("%w: first message is not begin", ErrCoprocessBegin)
	}
	scope, err := message.Begin.scope()
	if err != nil {
		return fmt.Errorf("%w: %w", ErrCoprocessBegin, err)
	}
	s.binding, err = evidenceDigest(ApplyV2Protocol+"/binding", message.Begin)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrCoprocessBegin, err)
	}
	result := s.apply(ctx, scope, CandidateDescriptor(message.Begin.Candidate), apply)
	return s.finish(ctx, scope.SourceOID, result)
}

// The v2 framing contract requires LF even for the final input frame.
func scanApplyV2Line(data []byte, atEOF bool) (advance int, token []byte, err error) {
	if i := bytes.IndexByte(data, '\n'); i >= 0 {
		return i + 1, data[:i], nil
	}
	if atEOF && len(data) != 0 {
		return 0, nil, io.ErrUnexpectedEOF
	}
	return 0, nil, nil
}

func (s *applyV2Session) receive(ctx context.Context) (applyV2Inbound, error) {
	raw, err := awaitCoprocessLine(ctx, s.lines, s.timeout)
	if err != nil {
		return applyV2Inbound{}, err
	}
	return decodeApplyV2(raw)
}

func (s *applyV2Session) envelope(kind string) applyV2Message {
	return applyV2Message{Schema: applyV2Schema, Type: kind, Step: s.step, Sequence: s.sequence + 1}
}

func (s *applyV2Session) send(ctx context.Context, message applyV2Message) error {
	if s.outputLost {
		return errors.New("apply-v2 output is no longer writable")
	}
	if err := sendCoprocessJSON(ctx, s.out, s.timeout, message, coprocessMaxLine); err != nil {
		s.outputLost = true
		return err
	}
	s.sequence = message.Sequence
	return nil
}

func (s *applyV2Session) exchange(ctx context.Context, request applyV2Message) error {
	if s.lost {
		return errLeaseLost
	}
	if err := s.exchangeOnce(ctx, request); err != nil {
		s.lost = true
		return fmt.Errorf("%w: %w", errLeaseLost, err)
	}
	return nil
}

func (s *applyV2Session) exchangeOnce(ctx context.Context, request applyV2Message) error {
	if err := s.send(ctx, request); err != nil {
		return err
	}
	response, err := s.receive(ctx)
	if err != nil {
		return err
	}
	if response.Type != coprocessAckType || *response.Step != request.Step || *response.Sequence != request.Sequence {
		return errors.New("owner did not acknowledge the current apply-v2 request")
	}
	return nil
}

func (s *applyV2Session) apply(ctx context.Context, scope candidateApplyScope, candidate CandidateDescriptor, apply applyV2Func) (result ApplyResult) {
	if err := s.exchange(ctx, s.envelope(coprocessAcquireType)); err != nil {
		return applyRefused("apply lease was denied or unavailable")
	}
	defer func() {
		if err := s.exchange(context.WithoutCancel(ctx), s.envelope(coprocessCloseType)); err != nil {
			result.Outcome, result.Applied = OutcomeUncertain, false
			result.Reason = "apply lease closure failed; retain actual effects"
		}
	}()
	return apply(ctx, scope, candidate, s)
}

func (s *applyV2Session) Check(ctx context.Context) error {
	return s.exchange(ctx, s.envelope(coprocessCheckType))
}

func (s *applyV2Session) Record(ctx context.Context, record candidateApplyRecord) error {
	if s.lost || s.nextStep == len(applySteps) || record.Step != applySteps[s.nextStep] {
		s.lost = true
		return errLeaseLost
	}
	s.step = record.Step
	s.nextStep++
	message := s.envelope(coprocessRecordType)
	message.Record = &coprocessRecord{
		CheckpointRef: record.CheckpointRef, CandidateOID: record.CandidateOID,
		OriginalHEAD: record.OriginalHEAD, ActualHead: record.ActualHEAD,
	}
	digest, err := s.digest(message)
	if err != nil {
		s.lost = true
		return err
	}
	message.Record.EvidenceDigest = digest
	return s.exchange(ctx, message)
}

func (s *applyV2Session) finish(ctx context.Context, source string, outcome ApplyResult) error {
	message := s.envelope(coprocessResultType)
	message.Result = &CoprocessResult{
		Outcome: outcome.Outcome, Applied: outcome.Applied, Reason: outcome.Reason,
		CheckpointRef: outcome.CheckpointRef, OriginalHead: outcome.OriginalHEAD, ActualHead: outcome.ActualHEAD,
	}
	if outcome.Applied {
		message.Result.SourceHead = source
	}
	digest, err := s.digest(message)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrCoprocessResult, err)
	}
	message.Result.EvidenceDigest = digest
	if err := s.send(context.WithoutCancel(ctx), message); err != nil {
		return fmt.Errorf("%w: %w", ErrCoprocessResult, err)
	}
	return nil
}

func (s *applyV2Session) digest(message applyV2Message) (string, error) {
	return evidenceDigest(ApplyV2Protocol+"/"+message.Type, struct {
		Binding string
		Message applyV2Message
	}{s.binding, message})
}

// Copyright (c) 2026 Gizzahub
// SPDX-License-Identifier: MIT

package tasksync

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"
	"time"
)

func applyV2BeginFor(request ApplyRequest) applyV2Begin {
	p := request.Plan
	return applyV2Begin{
		Binding:        RecoveryBinding(p.gitRequest()),
		Candidate:      coprocessCandidate(request.Candidate),
		AllowedPaths:   p.AllowedPaths,
		ProtectedPaths: p.ProtectedPaths,
	}
}

func applyV2Input(t *testing.T, message applyV2Inbound) string {
	t.Helper()
	raw, err := json.Marshal(message)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw) + "\n"
}

func applyV2Start(t *testing.T, begin applyV2Begin) string {
	t.Helper()
	step, sequence := "", uint64(0)
	return applyV2Input(t, applyV2Inbound{Schema: applyV2Schema, Type: coprocessBeginType, Step: &step, Sequence: &sequence, Begin: &begin})
}

func TestApplyV2RejectsInvalidBeginBeforeLease(t *testing.T) {
	_, request := preparedApply(t)
	begin := applyV2BeginFor(request)
	frame := applyV2Start(t, begin)
	for name, input := range map[string]string{
		"v1":                 wireBegin(request) + "\n",
		"missing terminator": strings.TrimSuffix(frame, "\n"),
		"duplicate sequence": strings.Replace(frame, `"sequence":0`, `"sequence":0,"sequence":0`, 1),
		"missing sequence":   strings.Replace(frame, `"sequence":0,`, "", 1),
		"plan ID":            strings.Replace(frame, `"schema":2`, `"schema":2,"plan_id":"foreign"`, 1),
		"authority":          strings.Replace(frame, `"binding":{`, `"binding":{"authority_digest":"foreign",`, 1),
		"case alias":         strings.Replace(frame, `"source_oid"`, `"Source_OID"`, 1),
		"trailing data":      strings.TrimSuffix(frame, "\n") + "{}\n",
		"invalid path":       strings.Replace(frame, `"shared.txt"`, `"../shared.txt"`, 1),
		"oversized":          strings.Repeat(" ", coprocessMaxLine+1) + frame,
	} {
		t.Run(name, func(t *testing.T) {
			var output strings.Builder
			err := runApplyV2(t.Context(), strings.NewReader(input), &output, time.Second,
				func(context.Context, candidateApplyScope, CandidateDescriptor, candidateApplyLease) ApplyResult {
					t.Error("invalid input reached apply")
					return ApplyResult{}
				})
			if !errors.Is(err, ErrCoprocessBegin) || output.Len() != 0 {
				t.Fatalf("malformed begin: err=%v output=%q", err, output.String())
			}
		})
	}
}

func driveApplyV2(t *testing.T, begin applyV2Begin, reply func(applyV2Message) applyV2Inbound) []applyV2Message {
	t.Helper()
	in, ownerIn := io.Pipe()
	ownerOut, out := io.Pipe()
	t.Cleanup(func() {
		_ = ownerIn.Close()
		_ = ownerOut.Close()
	})
	done := make(chan error, 1)
	go func() {
		defer out.Close()
		defer in.Close()
		done <- RunApplyV2(t.Context(), in, out, 5*time.Second)
	}()
	if _, err := io.WriteString(ownerIn, applyV2Start(t, begin)); err != nil {
		t.Fatal(err)
	}
	var messages []applyV2Message
	scanner := bufio.NewScanner(ownerOut)
	for scanner.Scan() {
		var message applyV2Message
		raw := scanner.Text()
		if strings.Contains(raw, `"plan_id"`) {
			t.Fatal("reply contains caller plan identity")
		}
		if err := json.Unmarshal([]byte(raw), &message); err != nil {
			t.Fatal(err)
		}
		messages = append(messages, message)
		if message.Type != coprocessResultType {
			if _, err := io.WriteString(ownerIn, applyV2Input(t, reply(message))); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := scanner.Err(); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	return messages
}

func TestApplyV2CandidateAndLeaseOutcomes(t *testing.T) {
	for _, mode := range []string{"applied", "acquire denied", "stale reply before ref update"} {
		t.Run(mode, func(t *testing.T) {
			f, request := preparedApply(t)
			begin := applyV2BeginFor(request)
			messages := driveApplyV2(t, begin, func(m applyV2Message) applyV2Inbound {
				reply := applyV2Inbound{Schema: applyV2Schema, Type: coprocessAckType, Step: &m.Step, Sequence: &m.Sequence}
				if mode == "acquire denied" && m.Type == coprocessAcquireType {
					reply.Type = coprocessDenyType
				}
				if mode == "stale reply before ref update" && m.Type == coprocessRecordType && m.Step == "branch-intent" {
					sequence := m.Sequence - 1
					reply.Sequence = &sequence
				}
				return reply
			})
			checkApplyV2Outcomes(t, mode, f, begin, messages)
		})
	}
}

func checkApplyV2Outcomes(t *testing.T, mode string, f fixture, begin applyV2Begin, messages []applyV2Message) {
	t.Helper()
	s := applyV2Session{}
	s.binding, _ = evidenceDigest(ApplyV2Protocol+"/binding", begin)
	var steps []string
	for index, message := range messages {
		if message.Schema != applyV2Schema || message.Sequence != uint64(index+1) {
			t.Fatalf("message %d is not in sequence: %+v", index, message)
		}
		if message.Record != nil {
			steps = append(steps, message.Step)
			proof := *message.Record
			message.Record = &proof
			digest := proof.EvidenceDigest
			proof.EvidenceDigest = ""
			if want, err := s.digest(message); err != nil || want != digest {
				t.Fatalf("bad record evidence for %s", message.Step)
			}
		}
	}
	if len(messages) == 0 || messages[len(messages)-1].Result == nil {
		t.Fatal("apply-v2 did not deliver the terminal result")
	}
	final := messages[len(messages)-1]
	result := *final.Result
	final.Result = &result
	digest := result.EvidenceDigest
	result.EvidenceDigest = ""
	if want, err := s.digest(final); err != nil || digest != want {
		t.Fatal("bad result evidence")
	}
	branch := gitOutput(t, f.task, "rev-parse", "refs/heads/"+begin.Binding.TaskBranch)
	switch mode {
	case "applied":
		if result.Outcome != OutcomeApplied || !result.Applied || result.SourceHead != f.source || branch != begin.Candidate.CandidateOID ||
			strings.Join(steps, ",") != strings.Join(applySteps, ",") {
			t.Fatalf("unexpected apply: result=%+v branch=%s steps=%v", result, branch, steps)
		}
	case "acquire denied":
		if result.Outcome != OutcomeRefused || result.Applied || branch != f.taskHead || len(messages) != 2 {
			t.Fatalf("acquire denial changed Git: result=%+v branch=%s messages=%v", result, branch, messages)
		}
	default:
		if result.Outcome != OutcomeUncertain || result.Applied || result.SourceHead != "" || branch != f.taskHead ||
			result.ActualHead != begin.Candidate.CandidateOID || result.CheckpointRef == "" || result.OriginalHead != f.taskHead {
			t.Fatalf("stale reply did not preserve observed effects: result=%+v branch=%s", result, branch)
		}
	}
}

type applyV2ShortWriter struct{ writes int }

func (w *applyV2ShortWriter) Write(p []byte) (int, error) {
	w.writes++
	return len(p) - 1, nil
}

func TestApplyV2ShortWriteStopsOutputAndApply(t *testing.T) {
	_, request := preparedApply(t)
	output := &applyV2ShortWriter{}
	err := runApplyV2(t.Context(), strings.NewReader(applyV2Start(t, applyV2BeginFor(request))), output, time.Second,
		func(context.Context, candidateApplyScope, CandidateDescriptor, candidateApplyLease) ApplyResult {
			t.Error("apply started without an acknowledged acquire")
			return ApplyResult{}
		})
	if !errors.Is(err, ErrCoprocessResult) || output.writes != 1 {
		t.Fatalf("partial frame was not terminal: err=%v writes=%d", err, output.writes)
	}
}

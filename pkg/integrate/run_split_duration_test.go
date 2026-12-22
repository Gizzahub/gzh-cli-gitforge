// Copyright (c) 2026 Gizzahub
// SPDX-License-Identifier: MIT

package integrate

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/gizzahub/gzh-cli-gitforge/internal/gitcmd"
)

func TestSplitDurationOmitsUnmeasured(t *testing.T) {
	t.Parallel()
	protocol := BuildRunProtocol(&RunReport{IntegrationDuration: 5 * time.Second}, nil, 0)
	document := marshalProtocol(t, protocol)
	for _, key := range []string{"check_duration_ms", "reclaim_duration_ms"} {
		if value, found := document[key]; found {
			t.Fatalf("%s = %#v, want the key omitted when that call did not run", key, value)
		}
	}
	if document["integration_duration_ms"] != float64(5000) {
		t.Fatalf("integration_duration_ms = %#v, want 5000 from its own clock", document["integration_duration_ms"])
	}
	if document["schema_version"] != float64(evidenceSchemaVersion) {
		t.Fatalf("schema_version = %#v, want %d", document["schema_version"], evidenceSchemaVersion)
	}
}

func TestSplitDurationKeepsMeasuredZero(t *testing.T) {
	t.Parallel()
	report := &RunReport{}
	report.recordCheckDuration(0)
	report.recordReclaimDuration(0)
	document := marshalProtocol(t, BuildRunProtocol(report, nil, 0))
	for _, key := range []string{"check_duration_ms", "reclaim_duration_ms"} {
		if value, found := document[key]; !found || value != float64(0) {
			t.Fatalf("%s = %#v (found=%t), want 0 for a finished call", key, value, found)
		}
	}
}

func TestSplitDurationDoesNotAddToIntegration(t *testing.T) {
	t.Parallel()
	report := &RunReport{IntegrationDuration: 7 * time.Second}
	report.recordCheckDuration(2 * time.Second)
	report.recordReclaimDuration(3 * time.Second)
	protocol := BuildRunProtocol(report, nil, 0)
	check, reclaim := protocol.CheckDurationMS, protocol.ReclaimDurationMS
	if protocol.IntegrationDurationMS != 7000 || check == nil || *check != 2000 || reclaim == nil || *reclaim != 3000 {
		t.Fatalf("durations = integration %d check %v reclaim %v, want 7000, 2000, 3000", protocol.IntegrationDurationMS, check, reclaim)
	}
	if protocol.IntegrationDurationMS == *check+*reclaim {
		t.Fatal("integration_duration_ms equals the sum of the two calls")
	}
}

func TestSplitDurationRetryStartsClean(t *testing.T) {
	t.Parallel()
	first := &RunReport{}
	first.recordCheckDuration(2 * time.Second)
	first.recordReclaimDuration(3 * time.Second)
	second := BuildRunProtocol(&RunReport{}, nil, 0)
	if second.CheckDurationMS != nil || second.ReclaimDurationMS != nil {
		t.Fatalf("later protocol inherited check %v reclaim %v", second.CheckDurationMS, second.ReclaimDurationMS)
	}
	if BuildRunProtocol(first, nil, 0).CheckDurationMS == nil {
		t.Fatal("the first protocol lost its measured check")
	}
}

func TestSplitDurationOldJSONUnmarshalsNil(t *testing.T) {
	t.Parallel()
	const old = `{"schema_version":1,"integration_duration_ms":10,"resource_wait_duration_ms":0,"validation_duration_ms":0,"plan_duration_ms":0,"preparation_duration_ms":0}`
	var protocol RunProtocol
	if err := json.Unmarshal([]byte(old), &protocol); err != nil {
		t.Fatal(err)
	}
	if protocol.SchemaVersion != 1 || protocol.IntegrationDurationMS != 10 || protocol.ResourceWaitDurationMS != 0 {
		t.Fatalf("old document = %+v", protocol)
	}
	if protocol.CheckDurationMS != nil || protocol.ReclaimDurationMS != nil {
		t.Fatalf("missing keys became check %v reclaim %v, want nil", protocol.CheckDurationMS, protocol.ReclaimDurationMS)
	}
}

func TestSplitDurationOlderReaderIgnoresNewKeys(t *testing.T) {
	t.Parallel()
	report := &RunReport{IntegrationDuration: 10 * time.Millisecond}
	report.recordCheckDuration(4 * time.Millisecond)
	report.recordReclaimDuration(6 * time.Millisecond)
	data, err := json.Marshal(BuildRunProtocol(report, nil, 0))
	if err != nil {
		t.Fatal(err)
	}
	var older struct {
		SchemaVersion         int `json:"schema_version"`
		IntegrationDurationMS int `json:"integration_duration_ms"`
	}
	if err := json.Unmarshal(data, &older); err != nil {
		t.Fatal(err)
	}
	if older.SchemaVersion != evidenceSchemaVersion || older.IntegrationDurationMS != 10 {
		t.Fatalf("older reader = %+v, want schema %d and integration 10", older, evidenceSchemaVersion)
	}
}

func TestSplitDurationRunRecordsBothCalls(t *testing.T) {
	t.Parallel()
	fx := runFixture(t, "")
	report, err := Run(context.Background(), gitcmd.NewExecutor(), RunOptions{
		CheckOptions: CheckOptions{RepoPath: fx.Worktree, Branch: "dev/actor/feat/task"},
	})
	if err != nil || report == nil || !report.Integrated {
		t.Fatalf("Run = %v, integrated %v", err, report)
	}
	protocol := BuildRunProtocol(report, nil, 0)
	if protocol.CheckDurationMS == nil || protocol.ReclaimDurationMS == nil {
		t.Fatalf("check %v reclaim %v, want both calls recorded", protocol.CheckDurationMS, protocol.ReclaimDurationMS)
	}
	checkMS := int(report.CheckDuration.Milliseconds())
	reclaimMS := int(report.ReclaimDuration.Milliseconds())
	integrationMS := int(report.IntegrationDuration.Milliseconds())
	if protocol.IntegrationDurationMS != integrationMS || *protocol.CheckDurationMS != checkMS || *protocol.ReclaimDurationMS != reclaimMS {
		t.Fatalf("protocol clocks diverged: integration %d check %d reclaim %d", protocol.IntegrationDurationMS, *protocol.CheckDurationMS, *protocol.ReclaimDurationMS)
	}
}

func TestSplitDurationMissingBranchRecordsOnlyCheck(t *testing.T) {
	t.Parallel()
	fx := runFixture(t, "")
	report, err := Run(context.Background(), gitcmd.NewExecutor(), RunOptions{
		CheckOptions: CheckOptions{RepoPath: fx.Worktree, Branch: "dev/actor/feat/missing"},
	})
	if err == nil || report == nil {
		t.Fatalf("Run err=%v report=%v, want a Check failure with a report", err, report)
	}
	protocol := BuildRunProtocol(report, err, 1)
	if protocol.CheckDurationMS == nil {
		t.Fatal("check_duration_ms omitted after Check ran")
	}
	if protocol.ReclaimDurationMS != nil {
		t.Fatalf("reclaim_duration_ms = %d, want it omitted when finishRunReclaim did not run", *protocol.ReclaimDurationMS)
	}
	if protocol.IntegrationDurationMS != 0 {
		t.Fatalf("integration_duration_ms = %d, want 0 when the integration clock did not start", protocol.IntegrationDurationMS)
	}
}

func marshalProtocol(t *testing.T, protocol *RunProtocol) map[string]any {
	t.Helper()
	data, err := json.Marshal(protocol)
	if err != nil {
		t.Fatal(err)
	}
	var document map[string]any
	if err := json.Unmarshal(data, &document); err != nil {
		t.Fatal(err)
	}
	return document
}

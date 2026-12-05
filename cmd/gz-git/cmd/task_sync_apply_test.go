// Copyright (c) 2026 Gizzahub
// SPDX-License-Identifier: MIT

package cmd

import (
	"context"
	"io"
	"testing"
	"time"

	"github.com/gizzahub/gzh-cli-gitforge/internal/tasksync"
	"github.com/gizzahub/gzh-cli-gitforge/pkg/cliutil"
)

func TestTaskSyncApplyV2HonorsCallerTimeout(t *testing.T) {
	for _, tc := range []struct {
		arg  string
		want time.Duration
		exit int
	}{
		{arg: "250ms", want: 250 * time.Millisecond},
		{arg: "0s", exit: 2},
		{arg: "-1s", exit: 2},
	} {
		t.Run(tc.arg, func(t *testing.T) {
			var received time.Duration
			run := func(_ context.Context, _ io.Reader, _ io.Writer, timeout time.Duration) error {
				received = timeout
				return nil
			}
			command := newTaskSyncApplyWireCommand(tasksync.ApplyV2Protocol, "", run)
			command.SetArgs([]string{"--timeout=" + tc.arg})
			err := command.ExecuteContext(t.Context())
			if got := cliutil.ExitCodeForError(err); got != tc.exit || received != tc.want {
				t.Fatalf("exit %d, received %s; want exit %d, timeout %s (error %v)", got, received, tc.exit, tc.want, err)
			}
		})
	}
}

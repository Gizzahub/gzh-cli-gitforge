// Copyright (c) 2025 Gizzahub
// SPDX-License-Identifier: MIT

package reposynccli

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/gizzahub/gzh-cli-gitforge/internal/testutil"
	"github.com/gizzahub/gzh-cli-gitforge/pkg/wizard"
)

// A repository that fails must fail the command, but only after the
// repositories behind it were synced.
func TestSetupSyncReportsFailedRepositories(t *testing.T) {
	origin := testutil.TempWorktreeWithBareOrigin(t).Origin

	for _, tc := range []struct {
		name, firstURL, wantErr, wantOut string
	}{
		{"one fails", origin + ".missing", "1 of 2 repositories failed to sync", "1 succeeded, 1 failed, 0 skipped"},
		{"all succeed", origin, "", "2 succeeded, 0 failed, 0 skipped"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			project := func(id int, name, url string) string {
				return fmt.Sprintf(`{"id":%[1]d,"name":%[2]q,"path":%[2]q,"path_with_namespace":"g/%[2]s","default_branch":"master","visibility":"public","http_url_to_repo":%[3]q,"ssh_url_to_repo":%[3]q}`, id, name, url)
			}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				fmt.Fprintf(w, "[%s,%s]", project(1, "first", tc.firstURL), project(2, "second", origin))
			}))
			defer server.Close()

			target := t.TempDir()
			cmd := &cobra.Command{}
			var out bytes.Buffer
			cmd.SetOut(&out)
			// One worker, so "second" runs after "first" has failed.
			err := CommandFactory{}.executeSyncFromWizard(t.Context(), cmd, &wizard.SyncSetupOptions{
				Provider:       "gitlab",
				Organization:   "g",
				BaseURL:        server.URL,
				Token:          "test-token",
				CloneProto:     "ssh",
				SubgroupMode:   "flat",
				TargetPath:     target,
				IncludePrivate: true,
				Parallel:       1,
			})

			got := ""
			if err != nil {
				got = err.Error()
			}
			if got != tc.wantErr {
				t.Errorf("error = %q, want %q\n%s", got, tc.wantErr, out.String())
			}
			if !strings.Contains(out.String(), tc.wantOut) {
				t.Errorf("output does not say %q:\n%s", tc.wantOut, out.String())
			}
			if _, err := os.Stat(filepath.Join(target, "second", ".git")); err != nil {
				t.Errorf("second repository was not cloned: %v\n%s", err, out.String())
			}
		})
	}
}

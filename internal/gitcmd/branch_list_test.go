// Copyright (c) 2026 Gizzahub
// SPDX-License-Identifier: MIT

package gitcmd

import "testing"

func TestParseBranchLine(t *testing.T) {
	tests := []struct {
		name     string
		line     string
		wantName string
		wantSHA  string
		// checked when set
		wantUpstream string
		wantHead     bool
		wantErr      bool
	}{
		{
			name:     "current branch",
			line:     "refs/heads/main\x00abc1234\x00*\x00origin/main\x00",
			wantName: "main",
			wantSHA:  "abc1234",
			wantHead: true,
			wantErr:  false,
		},
		{
			name:     "non-current branch",
			line:     "refs/heads/feature/x\x00def5678\x00 \x00\x00",
			wantName: "feature/x",
			wantSHA:  "def5678",
			wantHead: false,
			wantErr:  false,
		},
		{
			name:     "branch with upstream",
			line:     "refs/heads/feature/y\x00ghi9012\x00 \x00origin/feature/y\x00",
			wantName: "feature/y",
			wantSHA:  "ghi9012",
			wantHead: false,
			wantErr:  false,
		},
		{
			name:         "branch of another worktree",
			line:         "refs/heads/feature/z\x00abc1234\x00 \x00origin/feature/z\x00ahead 1",
			wantName:     "feature/z",
			wantSHA:      "abc1234",
			wantUpstream: "origin/feature/z",
		},
		{
			name:    "invalid line - too short",
			line:    "* main",
			wantErr: true,
		},
		{
			name:    "empty line",
			line:    "",
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			branch, err := parseBranchLine(tt.line)

			if (err != nil) != tt.wantErr {
				t.Errorf("parseBranchLine() error = %v, wantErr %v", err, tt.wantErr)
				return
			}

			if tt.wantErr {
				return
			}

			if branch.Name != tt.wantName {
				t.Errorf("Name = %q, want %q", branch.Name, tt.wantName)
			}

			if tt.wantUpstream != "" && branch.Upstream != tt.wantUpstream {
				t.Errorf("Upstream = %q, want %q", branch.Upstream, tt.wantUpstream)
			}

			if branch.SHA != tt.wantSHA {
				t.Errorf("SHA = %q, want %q", branch.SHA, tt.wantSHA)
			}

			if branch.IsHead != tt.wantHead {
				t.Errorf("IsHead = %v, want %v", branch.IsHead, tt.wantHead)
			}
		})
	}
}

func TestParseBranchList(t *testing.T) {
	output := "refs/heads/main\x00abc1234\x00*\x00origin/main\x00\n" +
		"refs/heads/feature/x\x00def5678\x00 \x00\x00\n" +
		"refs/heads/feature/y\x00ghi9012\x00 \x00origin/feature/y\x00\n"

	branches, err := ParseBranchList(output)
	if err != nil {
		t.Fatalf("parseBranchList() error = %v", err)
	}

	if len(branches) != 3 {
		t.Fatalf("len(branches) = %d, want 3", len(branches))
	}

	// Check first branch (current)
	if branches[0].Name != "main" {
		t.Errorf("branches[0].Name = %q, want %q", branches[0].Name, "main")
	}

	if !branches[0].IsHead {
		t.Error("branches[0].IsHead should be true")
	}

	// Check second branch
	if branches[1].Name != "feature/x" {
		t.Errorf("branches[1].Name = %q, want %q", branches[1].Name, "feature/x")
	}

	if branches[1].IsHead {
		t.Error("branches[1].IsHead should be false")
	}

	// Check third branch
	if branches[2].Name != "feature/y" {
		t.Errorf("branches[2].Name = %q, want %q", branches[2].Name, "feature/y")
	}

	if branches[2].Upstream != "origin/feature/y" {
		t.Errorf("branches[2].Upstream = %q, want %q", branches[2].Upstream, "origin/feature/y")
	}
}

func TestParseBranchList_Empty(t *testing.T) {
	output := ""

	branches, err := ParseBranchList(output)
	if err != nil {
		t.Fatalf("parseBranchList() error = %v", err)
	}

	if len(branches) != 0 {
		t.Errorf("len(branches) = %d, want 0", len(branches))
	}
}

func TestParseAheadBehindFromStatus(t *testing.T) {
	tests := []struct {
		name       string
		status     string
		wantAhead  int
		wantBehind int
	}{
		{
			name:       "ahead only",
			status:     "ahead 3",
			wantAhead:  3,
			wantBehind: 0,
		},
		{
			name:       "behind only",
			status:     "behind 5",
			wantAhead:  0,
			wantBehind: 5,
		},
		{
			name:       "ahead and behind",
			status:     "ahead 2, behind 3",
			wantAhead:  2,
			wantBehind: 3,
		},
		{
			name:       "empty string",
			status:     "",
			wantAhead:  0,
			wantBehind: 0,
		},
		{
			name:       "no status",
			status:     "up-to-date",
			wantAhead:  0,
			wantBehind: 0,
		},
		{
			name:       "large numbers",
			status:     "ahead 100, behind 50",
			wantAhead:  100,
			wantBehind: 50,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ahead, behind := parseAheadBehindFromStatus(tt.status)
			if ahead != tt.wantAhead {
				t.Errorf("ahead = %d, want %d", ahead, tt.wantAhead)
			}
			if behind != tt.wantBehind {
				t.Errorf("behind = %d, want %d", behind, tt.wantBehind)
			}
		})
	}
}

func TestExtractNumber(t *testing.T) {
	tests := []struct {
		name    string
		input   string
		keyword string
		want    string
	}{
		{
			name:    "simple ahead",
			input:   "ahead 5",
			keyword: "ahead",
			want:    "5",
		},
		{
			name:    "keyword not found",
			input:   "behind 3",
			keyword: "ahead",
			want:    "0",
		},
		{
			name:    "multi-digit",
			input:   "ahead 123",
			keyword: "ahead",
			want:    "123",
		},
		{
			name:    "with comma after",
			input:   "ahead 2, behind 3",
			keyword: "ahead",
			want:    "2",
		},
		{
			name:    "empty string",
			input:   "",
			keyword: "ahead",
			want:    "0",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := extractNumber(tt.input, tt.keyword)
			if got != tt.want {
				t.Errorf("extractNumber(%q, %q) = %q, want %q", tt.input, tt.keyword, got, tt.want)
			}
		})
	}
}

func TestParseBranchLine_AheadBehind(t *testing.T) {
	tests := []struct {
		name         string
		line         string
		wantName     string
		wantUpstream string
		wantAhead    int
		wantBehind   int
	}{
		{
			name:         "branch ahead of upstream",
			line:         "refs/heads/main\x00abc1234\x00*\x00origin/main\x00ahead 3",
			wantName:     "main",
			wantUpstream: "origin/main",
			wantAhead:    3,
			wantBehind:   0,
		},
		{
			name:         "branch behind upstream",
			line:         "refs/heads/feature/x\x00def5678\x00 \x00origin/feature/x\x00behind 5",
			wantName:     "feature/x",
			wantUpstream: "origin/feature/x",
			wantAhead:    0,
			wantBehind:   5,
		},
		{
			name:         "branch ahead and behind",
			line:         "refs/heads/develop\x00ghi9012\x00 \x00origin/develop\x00ahead 2, behind 4",
			wantName:     "develop",
			wantUpstream: "origin/develop",
			wantAhead:    2,
			wantBehind:   4,
		},
		{
			name:         "branch up-to-date (no status)",
			line:         "refs/heads/release/v1\x00jkl3456\x00 \x00origin/release/v1\x00",
			wantName:     "release/v1",
			wantUpstream: "origin/release/v1",
			wantAhead:    0,
			wantBehind:   0,
		},
		{
			name:         "branch without upstream",
			line:         "refs/heads/local-only\x00mno7890\x00 \x00\x00",
			wantName:     "local-only",
			wantUpstream: "",
			wantAhead:    0,
			wantBehind:   0,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			branch, err := parseBranchLine(tt.line)
			if err != nil {
				t.Fatalf("parseBranchLine() error = %v", err)
			}

			if branch.Name != tt.wantName {
				t.Errorf("Name = %q, want %q", branch.Name, tt.wantName)
			}

			if branch.Upstream != tt.wantUpstream {
				t.Errorf("Upstream = %q, want %q", branch.Upstream, tt.wantUpstream)
			}

			if branch.AheadBy != tt.wantAhead {
				t.Errorf("AheadBy = %d, want %d", branch.AheadBy, tt.wantAhead)
			}

			if branch.BehindBy != tt.wantBehind {
				t.Errorf("BehindBy = %d, want %d", branch.BehindBy, tt.wantBehind)
			}
		})
	}
}

func TestParseBranchLine_EdgeCases(t *testing.T) {
	tests := []struct {
		name    string
		line    string
		wantErr bool
	}{
		{
			name:    "whitespace only",
			line:    "   ",
			wantErr: true,
		},
		{
			name:    "just asterisk",
			line:    "*",
			wantErr: true,
		},
		{
			name:    "branch with special chars",
			line:    "refs/heads/feature/my-cool_branch\x00abc1234\x00 \x00\x00",
			wantErr: false,
		},
		{
			name:    "very long branch name",
			line:    "refs/heads/very/long/nested/branch/name/that/goes/on/and/on\x00abc1234\x00 \x00\x00",
			wantErr: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := parseBranchLine(tt.line)
			if (err != nil) != tt.wantErr {
				t.Errorf("parseBranchLine() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

func TestExtractNumber_EdgeCases(t *testing.T) {
	tests := []struct {
		name    string
		input   string
		keyword string
		want    string
	}{
		{
			name:    "number at start",
			input:   "ahead 10 behind 5",
			keyword: "ahead",
			want:    "10",
		},
		{
			name:    "number at end",
			input:   "ahead 10, behind 5",
			keyword: "behind",
			want:    "5",
		},
		{
			name:    "no number after keyword",
			input:   "ahead ",
			keyword: "ahead",
			want:    "0",
		},
		{
			name:    "keyword at end without number",
			input:   "some text ahead",
			keyword: "ahead",
			want:    "0",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := extractNumber(tt.input, tt.keyword)
			if got != tt.want {
				t.Errorf("extractNumber(%q, %q) = %q, want %q", tt.input, tt.keyword, got, tt.want)
			}
		})
	}
}

func TestBranchListRefNamespaces(t *testing.T) {
	rows, err := ParseBranchList("(no branch)\x00abc1234\x00*\x00\x00\n" +
		"refs/heads/remotes/origin/x\x00abc1234\x00 \x00\x00\n" +
		"refs/remotes/origin/x\x00abc1234\x00 \x00\x00\n")
	if err != nil || len(rows) != 2 || rows[0].IsRemote || rows[0].Name != "remotes/origin/x" || !rows[1].IsRemote || rows[1].Name != "origin/x" {
		t.Fatalf("unexpected refs: %+v, %v", rows, err)
	}
	if _, err := ParseBranchList("refs/heads/main\x00abc1234\x00*\x00\x00\nbroken\n"); err == nil {
		t.Error("accepted a partial list")
	}
}

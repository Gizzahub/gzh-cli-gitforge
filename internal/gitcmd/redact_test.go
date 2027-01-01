// Copyright (c) 2025 Gizzahub
// SPDX-License-Identifier: MIT

package gitcmd

import (
	"strings"
	"testing"
)

func TestRedactURL(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{"user and password", "https://oauth2:SECRET@host/r.git", "https://oauth2:***@host/r.git"},
		{"token as username", "https://SECRET@host/r.git", "https://***@host/r.git"},
		{"token with empty password", "https://SECRET:@host/r.git", "https://***:***@host/r.git"},
		{"token with fixed password", "https://SECRET:x-oauth-basic@host/r.git", "https://***:***@host/r.git"},
		{"empty username", "https://:SECRET@host/r.git", "https://:***@host/r.git"},
		{"colon in password", "https://u:SEC:RET@host/r.git", "https://u:***@host/r.git"},
		{"at sign in password", "https://u:SEC@RET@host/r.git", "https://u:***@host/r.git"},
		{"percent encoding", "https://u:SEC%2FRET@host/r.git", "https://u:***@host/r.git"},
		{"ssh password", "ssh://git:SECRET@host/r.git", "ssh://git:***@host/r.git"},
		{"upper case scheme", "HTTPS://SECRET@host/r.git", "HTTPS://***@host/r.git"},
		{"at sign in path", "https://u:SECRET@host/r@v1", "https://u:***@host/r@v1"},

		{"slash in password", "https://u:SEC/RET@host/r.git", "https://u:***@host/r.git"},
		{"question mark in password", "https://u:SEC?RET@host/r.git", "https://u:***@host/r.git"},
		{"bad escape in password", "https://u:SEC%zzRET@host/r.git", "https://u:***@host/r.git"},
		{"space in password", "https://u:SEC RET@host/r.git", "https://u:***@host/r.git"},
		{"missing host", "https://u:SECRET/r.git", "https://u:***/r.git"},
		{"missing scheme", "u:SECRET@host/r.git", "u:***@host/r.git"},
		{"missing scheme, token only", "SECRET@host/r.git", "***@host/r.git"},

		{"plain", "https://host/r.git", "https://host/r.git"},
		{"port", "https://host:8080/r@v1", "https://host:8080/r@v1"},
		{"ipv6", "http://[::1]:8080/r@v1", "http://[::1]:8080/r@v1"},
		{"ssh user", "ssh://git@host:22/r.git", "ssh://git@host:22/r.git"},
		{"scp", "git@host:org/r.git", "git@host:org/r.git"},
		{"scp with at sign in path", "git@host:org/r@v1", "git@host:org/r@v1"},
		{"file", "file:///srv/r@v1", "file:///srv/r@v1"},
		{"local path", "../shared/r@v1", "../shared/r@v1"},
		{"local path with colon", "/srv/a:b/r@v1", "/srv/a:b/r@v1"},
		{"scheme lost before slashes", "//u:SECRET@host/r.git", "//u:***@host/r.git"},
		{"slash before user", "org/u:SECRET@host/r.git", "org/u:***@host/r.git"},
		{"relative path with colon", "./a:b/r@v1", "./a:b/r@v1"},
		{"password starts with a slash", "https://u:/SECRET@host/r.git", "https://u:***@host/r.git"},
		{"number too large for a port", "https://u:99999/SECRET@host/r.git", "https://u:***@host/r.git"},
		{"digits and slash in password are ambiguous", "https://u:123/abc@host", "https://u:123/abc@host"},
		{"highest port", "https://host:65535/r@v1", "https://host:65535/r@v1"},
		{"empty port", "https://host:/r", "https://host:/r"},
		{"two URLs", "https://h1,https://u:SECRET@h2/x", "https://h1,https://u:***@h2/x"},
		{"scheme twice", "https://https://u:SECRET@h/x", "https://https:***@h/x"},
		{"scheme twice, missing host", "https://https://u:SECRET", "https://https://u:***"},
		{"username is a scheme name", "https://git://SEC/RET@host/r.git", "https://git:***@host/r.git"},
		{"username ends in a scheme name", "https://my-git://SEC/RET@host/r.git", "https://my-git:***@host/r.git"},
		{"URL after ipv6", "http://[::1],https://u:SECRET@h/x", "http://[::1],https://u:***@h/x"},
		{"unknown scheme after host", "https://h1,rsync://u:SECRET@h2/x", "https://h1,rsync:***@h2/x"},
		{"unknown scheme after ipv6", "https://[::1],rsync://u:SECRET@h2/x", "https://[::1],rsync:***@h2/x"},
		{"unknown scheme after host, missing host", "https://h1,rsync://u:SECRET", "https://h1,rsync:***"},
		{"unknown scheme after ipv6, missing host", "https://[::1],rsync://u:SECRET", "https://[::1],rsync:***"},
		{"empty port after ipv6", "http://[::1]:/r", "http://[::1]:/r"},
		{"ipv6 with zone", "http://[fe80::1%25en0]:8080/r@v1", "http://[fe80::1%25en0]:8080/r@v1"},
		{"password after ipv6", "https://[::1]:SEC/RET@h/x", "https://[::1]:***@h/x"},
		{"brackets in password", "https://[u:SE]C:RET@h/x", "https://[u:***@h/x"},
		{"missing scheme, token with empty password", "SECRET:@host/r.git", "***:***@host/r.git"},
		{"missing scheme, token with fixed password", "SECRET:x-oauth-basic@host/r.git", "***:***@host/r.git"},
		{"missing scheme, fixed password, at sign in path", "SECRET:x-oauth-basic@host/r@v1", "***:***@v1"},
		{"password starts with two slashes", "https://oauth2://SEC/RET@host/r.git", "https://oauth2:***@host/r.git"},
		{"query token without a scheme", "host/r.git?access_token=SECRET", "host/r.git?access_token=***"},
		{"query token in scp form", "git@host:o/r.git?private_token=SECRET", "git@host:o/r.git?private_token=***"},
		{"scheme in password", "https://u:SEChttps://RET@host", "https://u:***@host"},
		{"query tokens", "https://h/r?private_token=SECRET&ref=a@b&access_token=SECRET#x", "https://h/r?private_token=***&ref=a@b&access_token=***#x"},
		{"other query", "https://h/r?tokens=1&page_token=2", "https://h/r?tokens=1&page_token=2"},
		{"empty", "", ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := RedactURL(tt.in)
			if got != tt.want {
				t.Errorf("RedactURL(%q) = %q, want %q", tt.in, got, tt.want)
			}
			if again := RedactURL(got); again != got {
				t.Errorf("RedactURL is not idempotent: %q became %q", got, again)
			}
		})
	}
}

func TestRedactText(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{
			"git error",
			"fatal: unable to access 'https://oauth2:SECRET@host/r.git/': refused\n",
			"fatal: unable to access 'https://oauth2:***@host/r.git/': refused\n",
		},
		{
			"command line",
			"git clone --branch main https://SECRET@host/r.git /tmp/a@b",
			"git clone --branch main https://***@host/r.git /tmp/a@b",
		},
		{
			"several URLs",
			"https://a:SECRET@h1/x,https://SECRET@h2/y https://b:SECRET@h3",
			"https://a:***@h1/x,https://***@h2/y https://b:***@h3",
		},
		{"URL after a host", "tried https://h1,https://u:SECRET@h2/x now", "tried https://h1,https://u:***@h2/x now"},
		{"quoted query token", `Get "https://h/api?access_token=SECRET": EOF`, `Get "https://h/api?access_token=***": EOF`},
		{"quoted value", `curl https://h/x?private_token='SECRET'&b=1`, "curl https://h/x?private_token=***&b=1"},
		{"no value before a quote", `Get "https://h/api?access_token=": EOF`, `Get "https://h/api?access_token=": EOF`},
		{"option value", "remote.o.url=https://SECRET@host/r", "remote.o.url=https://***@host/r"},
		{"slash in password", "to https://u:SEC/RET@host/r now", "to https://u:***@host/r now"},
		{"cut off before the host", "to https://u:SECRET", "to https://u:***"},
		{
			"token parameter without a scheme",
			"git clone git@h:own/r.git?private_token=SECRET /tmp/r (exit code 128)\nfatal: 'git@h:own/r.git?private_token=SECRET' failed",
			"git clone git@h:own/r.git?private_token=*** /tmp/r (exit code 128)\nfatal: 'git@h:own/r.git?private_token=***' failed",
		},
		{"token fragment without a scheme", "clone git@h:own/r#token=SECRET now", "clone git@h:own/r#token=*** now"},
		{"nothing to hide", "a@b: see http://host:80: git@host:r, x://", "a@b: see http://host:80: git@host:r, x://"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := RedactText(tt.in); got != tt.want {
				t.Errorf("RedactText(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}

func TestSanitizeErrorsHideCredentials(t *testing.T) {
	urls := []string{
		"https://u:SEC%zzRET@host/r.git",
		"https://u:SEC/RET@host/r.git",
		"https://u:SECRET@host:port/r.git",
		"ftp://u:SECRET@host/r.git",
		"https://u:SECRET@/r.git",
		"u:SECRET@host/r.git",
		"SECRET@host/r.git",
	}
	for _, value := range urls {
		err := SanitizeURL(value)
		if err == nil {
			t.Errorf("SanitizeURL(%q) accepted the URL", value)
			continue
		}
		assertHidden(t, err.Error())
	}

	for _, arg := range []string{"https://u:SEC$RET@host/r.git", "https://u:SEC\nRET@host/r.git", "https://SEC;RET@host/r.git"} {
		_, err := SanitizeArgs([]string{"clone", arg})
		if err == nil {
			t.Errorf("SanitizeArgs accepted %q", arg)
			continue
		}
		assertHidden(t, err.Error())
	}
}

func assertHidden(t *testing.T, text string) {
	t.Helper()
	if strings.Contains(text, "SEC") || strings.Contains(text, "RET") {
		t.Errorf("credentials in %q", text)
	}
}

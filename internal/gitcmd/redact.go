// Copyright (c) 2025 Gizzahub
// SPDX-License-Identifier: MIT

package gitcmd

import (
	"regexp"
	"strings"
)

const redacted = "***"

// oauthBasicFiller is the fixed, public text GitHub accepts in place of a
// password when the username is an access token.
const oauthBasicFiller = "x-oauth-basic"

// urlInText matches a URL up to the next whitespace.
var urlInText = regexp.MustCompile(`[A-Za-z][A-Za-z0-9+.-]*://\S*`)

// RedactURL hides the credentials in a remote URL, for logs, messages and
// errors. Usernames stay readable unless they carry the secret themselves, as
// in https://TOKEN@host. Remotes without credentials, including git@host:path,
// are returned unchanged.
//
// It works on text instead of url.Parse, because a URL that fails to parse is
// the one most likely to end up in an error.
func RedactURL(value string) string {
	if strings.Contains(value, "://") {
		head, tail := redactAuthority(value)
		return head + tail
	}

	// Without a scheme: user:secret@host/path and secret@host/path. A colon
	// after the "@" is scp syntax, whose username is not a secret.
	at := strings.IndexByte(value, '@')
	colon := strings.IndexByte(value, ':')
	slash := strings.IndexByte(value, '/')
	switch {
	case at > 0 && colon >= 0 && colon < at:
		return value[:colon+1] + redacted + value[strings.LastIndexByte(value, '@'):]
	case at > 0 && colon < 0 && (slash < 0 || at < slash):
		return redacted + value[at:]
	default:
		return value
	}
}

// RedactText hides the credentials of every URL inside free text, such as the
// error output of git or a command line.
func RedactText(text string) string {
	return urlInText.ReplaceAllStringFunc(text, func(match string) string {
		head, tail := redactAuthority(match)
		// Another URL can follow without whitespace, as in "url1,url2".
		return head + RedactText(tail)
	})
}

// redactAuthority hides the credentials of the first URL in value, which must
// contain "://". It returns the part it has dealt with and the remainder.
func redactAuthority(value string) (head, tail string) {
	schemeEnd := strings.Index(value, "://")
	start := schemeEnd + len("://")
	end := len(value)
	if i := strings.IndexAny(value[start:], "/?#"); i >= 0 {
		end = start + i
	}
	authority := value[start:end]

	if at := strings.LastIndexByte(authority, '@'); at >= 0 {
		return value[:start] + redactUserInfo(value[:schemeEnd], authority[:at]), value[start+at:]
	}

	// No userinfo, so a colon must introduce a port. Anything else is an
	// unescaped password containing "/", "?" or "#", or a missing host.
	colon := strings.IndexByte(authority, ':')
	if strings.HasPrefix(authority, "[") || colon < 0 || isPort(authority[colon+1:]) {
		return value[:end], value[end:]
	}
	if at := strings.LastIndexByte(value, '@'); at > end {
		end = at
	}
	return value[:start+colon+1] + redacted, value[end:]
}

func redactUserInfo(scheme, userInfo string) string {
	user, password, hasPassword := strings.Cut(userInfo, ":")
	switch {
	case userInfo == "":
		return ""
	case hasPassword && (password == "" || password == oauthBasicFiller):
		// https://TOKEN:@host and https://TOKEN:x-oauth-basic@host
		return redacted + ":" + redacted
	case hasPassword:
		return user + ":" + redacted
	case strings.HasSuffix(strings.ToLower(scheme), "ssh"):
		return userInfo // ssh://git@host names an account
	default:
		return redacted
	}
}

// isPort reports whether text is a port, allowing for punctuation that follows
// a URL in a sentence.
func isPort(text string) bool {
	text = strings.TrimRight(text, `'").,:;>]`)
	return strings.Trim(text, "0123456789") == ""
}

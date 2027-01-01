// Copyright (c) 2025 Gizzahub
// SPDX-License-Identifier: MIT

package gitcmd

import (
	"regexp"
	"strconv"
	"strings"
)

const redacted = "***"

// oauthBasicFiller is the fixed, public text GitHub accepts in place of a
// password when the username is an access token.
const oauthBasicFiller = "x-oauth-basic"

// urlInText matches a URL up to the next whitespace.
var urlInText = regexp.MustCompile(`[A-Za-z][A-Za-z0-9+.-]*://\S*`)

// schemeAtEnd captures the scheme of a URL that directly follows a host. Only
// whole, known schemes count, because a username can precede "://" as well.
var schemeAtEnd = regexp.MustCompile(`(?i)(?:^|[^\w+.-])((?:https?|ssh|git|ftps?|file):)$`)

// sensitiveParam matches the query parameters in which GitHub, GitLab and Gitea
// take credentials. Other parameter names are not recognized.
var sensitiveParam = regexp.MustCompile(`(?i)([?&#](?:access_|private_|oauth_|job_)?token=)[^&#'"]+`)

// RedactURL hides the credentials in a remote URL, for logs, messages and
// errors. Usernames stay readable unless they carry the secret themselves, as
// in https://TOKEN@host. Remotes without credentials, including git@host:path,
// are returned unchanged.
//
// It works on text instead of url.Parse, because a URL that fails to parse is
// the one most likely to end up in an error.
//
// One form stays readable: in https://user:123/abc@host the password starts
// with digits and an unescaped "/", which is also how the valid URL
// https://host:123/abc@v1 is written.
func RedactURL(value string) string {
	if strings.Contains(value, "://") {
		return redactURLs(value)
	}

	// Without a scheme: user:secret@host/path and secret@host/path. A colon
	// after the "@" is scp syntax, whose username is not a secret.
	at := strings.IndexByte(value, '@')
	colon := strings.IndexByte(value, ':')
	slash := strings.IndexByte(value, '/')
	switch {
	case at > 0 && colon >= 0 && colon < at:
		value = value[:colon+1] + redacted + value[strings.LastIndexByte(value, '@'):]
	case at > 0 && colon < 0 && (slash < 0 || at < slash):
		value = redacted + value[at:]
	}
	return redactParams(value)
}

// RedactText hides the credentials of every URL inside free text, such as the
// error output of git or a command line.
func RedactText(text string) string {
	return urlInText.ReplaceAllStringFunc(text, redactURLs)
}

// redactURLs hides the credentials of every URL in value. Another URL can
// follow the first without whitespace, as in "url1,url2".
func redactURLs(value string) string {
	var done strings.Builder
	for strings.Contains(value, "://") {
		head, tail := redactAuthority(value)
		done.WriteString(head)
		value = tail
	}
	done.WriteString(value)
	return redactParams(done.String())
}

func redactParams(value string) string {
	return sensitiveParam.ReplaceAllString(value, "${1}"+redacted)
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
	at := strings.LastIndexByte(value, '@')
	ipv6 := strings.HasPrefix(authority, "[")
	if ipv6 || colon < 0 || isPort(authority[colon+1:]) {
		// In "h1,https://h2" the colon belongs to the scheme of the next URL.
		// In https://git://pass@host "git" is a username despite its name.
		next := schemeAtEnd.FindStringSubmatchIndex(authority)
		if next != nil && (next[2] > 0 || at < end) && strings.HasPrefix(value[end:], "//") {
			return value[:start+next[2]], value[start+next[2]:]
		}
		// An empty port before a path with "@" is valid but hardly ever
		// written. Read it as a password that starts with "/", "?" or "#". This
		// also covers a following URL whose scheme is not a known one.
		if !strings.HasSuffix(authority, ":") || at < end {
			return value[:end], value[end:]
		}
		if ipv6 {
			colon = len(authority) - 1 // earlier colons belong to the address
		}
	}
	if at > end {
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
	if text == "" {
		return true
	}
	_, err := strconv.ParseUint(text, 10, 16)
	return err == nil
}

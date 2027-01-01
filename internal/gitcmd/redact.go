// Copyright (c) 2025 Gizzahub
// SPDX-License-Identifier: MIT

package gitcmd

import (
	"net/netip"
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

// paramInText matches a token parameter up to the next whitespace. Remotes such
// as git@host:path have no scheme, so urlInText does not find theirs.
var paramInText = regexp.MustCompile(`(?i)[?&#](?:access_|private_|oauth_|job_)?token=\S+`)

// schemeAtEnd captures the scheme of a URL that directly follows a host. Only
// whole, known schemes count, because a username can precede "://" as well.
var schemeAtEnd = regexp.MustCompile(`(?i)(?:^|[^\w+.-])((?:https?|ssh|git|ftps?|file):)$`)

// sensitiveParam matches the query parameters in which GitHub, GitLab and Gitea
// take credentials. Other parameter names are not recognized. A value can be
// quoted on its own, as in a command line.
var sensitiveParam = regexp.MustCompile(`(?i)([?&#](?:access_|private_|oauth_|job_)?token=)(?:'[^']+'|"[^"]+"|[^&#'"]+)`)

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
	// A colon in a value that is clearly a local path starts no password.
	at := strings.IndexByte(value, '@')
	colon := strings.IndexByte(value, ':')
	slash := strings.IndexByte(value, '/')
	switch {
	case at > 0 && colon >= 0 && colon < at && !isLocalPath(value):
		last := strings.LastIndexByte(value, '@')
		value = redactUserInfo("", value[:last]) + value[last:]
	case at > 0 && colon < 0 && (slash < 0 || at < slash):
		value = redacted + value[at:]
	}
	return redactParams(value)
}

// RedactText hides the credentials of every URL inside free text, such as the
// error output of git or a command line. Without a scheme it recognizes only
// token parameters, because user:secret@host is ambiguous in a sentence.
func RedactText(text string) string {
	text = urlInText.ReplaceAllStringFunc(text, redactURLs)
	return paramInText.ReplaceAllStringFunc(text, redactParams)
}

// isLocalPath reports whether the value starts like a file path. "//" does not
// count: it is rather a URL that lost its scheme.
func isLocalPath(value string) bool {
	if strings.HasPrefix(value, "/") {
		return !strings.HasPrefix(value, "//")
	}
	return strings.HasPrefix(value, "./") || strings.HasPrefix(value, "../") || strings.HasPrefix(value, "~/")
}

// HasTokenParam reports whether the URL has a query parameter with a token.
func HasTokenParam(url string) bool {
	return sensitiveParam.MatchString(url)
}

// StripURLSecrets removes what RedactURL hides, for text that is derived from a
// URL and outlives it, such as a directory name. The result is not a remote.
func StripURLSecrets(url string) string {
	url = RedactURL(url)
	if end := strings.IndexAny(url, "?#"); end >= 0 {
		url = url[:end]
	}
	if at := strings.LastIndex(url, redacted+"@"); at >= 0 {
		url = url[at+len(redacted+"@"):]
	}
	return url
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
	rest := value[start:]
	credentials, next := splitAuthority(rest)
	if credentials == 0 {
		return value[:start+next], rest[next:]
	}
	return value[:start] + redactUserInfo(value[:schemeEnd], rest[:credentials]), rest[credentials:]
}

// splitAuthority reads the text after "://". It returns the length of the
// credentials at its start or, if there are none, the length of the host.
func splitAuthority(rest string) (credentials, host int) {
	end := strings.IndexAny(rest, "/?#")
	if end < 0 {
		end = len(rest)
	}
	authority := rest[:end]
	if at := strings.LastIndexByte(authority, '@'); at >= 0 {
		return at, at
	}

	// No userinfo, so a colon must introduce a port. Anything else is an
	// unescaped password containing "/", "?" or "#", or a missing host.
	at := strings.LastIndexByte(rest, '@')
	colon := passwordColon(authority)
	if colon >= 0 && !isPort(authority[colon+1:]) {
		return max(at, end), end
	}
	if !strings.HasSuffix(authority, ":") {
		return 0, end
	}

	nextURL := strings.HasPrefix(rest[end:], "//")
	if nextURL {
		// In "h1,https://h2" the colon belongs to the scheme of the next URL.
		// In https://git://pass@host "git" is a username despite its name.
		if next := schemeAtEnd.FindStringSubmatchIndex(authority); len(next) > 0 && (next[2] > 0 || at < end) {
			return 0, next[2]
		}
	}
	switch {
	case at > end:
		// An empty port before a path with "@" is valid but hardly ever
		// written. Read it as a password that starts with "/", "?" or "#".
		return at, end
	case nextURL:
		return len(rest), end // a following URL with an unknown scheme
	default:
		return 0, end
	}
}

// redactUserInfo is the only place that decides how credentials are shown, so
// that redacting its output again changes nothing.
func redactUserInfo(scheme, userInfo string) string {
	colon := passwordColon(userInfo)
	switch {
	case userInfo == "":
		return ""
	case colon >= 0:
		// Without a scheme the text can run on to an "@" in the path.
		password, _, _ := strings.Cut(userInfo[colon+1:], "@")
		if password == "" || password == oauthBasicFiller {
			// https://TOKEN:@host and https://TOKEN:x-oauth-basic@host
			return redacted + ":" + redacted
		}
		return userInfo[:colon+1] + redacted
	case strings.HasSuffix(strings.ToLower(scheme), "ssh"):
		return userInfo // ssh://git@host names an account
	default:
		return redacted
	}
}

// passwordColon returns the index of the first colon that can separate a name
// from a password or port, or -1. Colons inside a leading IPv6 address cannot.
func passwordColon(text string) int {
	skip := 0
	if end := strings.IndexByte(text, ']'); end > 0 && text[0] == '[' {
		if _, err := netip.ParseAddr(text[1:end]); err == nil {
			skip = end + 1
		}
	}
	colon := strings.IndexByte(text[skip:], ':')
	if colon < 0 {
		return -1
	}
	return skip + colon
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

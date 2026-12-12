// Package giturl reads git remote URLs as text: which carry a secret and how
// to print one, which repository one names, and which are paths on this
// machine. Beside a local path, git takes
// <scheme>://[user[:password]@]host[:port]/path and the scp-like
// [user@]host:path.
package giturl

import (
	"strings"
	"unicode"
)

// tokenSchemes are the schemes whose user name alone is a secret: a token is
// often passed as the user (https://ghp_…@github.com/…).
var tokenSchemes = map[string]bool{"http": true, "https": true, "ftp": true, "ftps": true}

// HasCredentials reports any userinfo in an http, https, ftp or ftps URL,
// and a password (user:secret@) in any URL, scp-like user:secret@host:path
// included. An ssh user name (git@host:path, ssh://git@host/…) is not a
// secret. A remote-helper address (<transport>::<address>) is judged on its
// address too. docs/json.md states the rule, and other programs apply it.
func HasCredentials(url string) bool {
	if address, ok := helperAddress(url); ok && HasCredentials(address) {
		return true
	}
	start, end, ok := userinfoRange(url)
	if !ok {
		return false
	}
	if scheme, ok := schemeOf(url); ok && tokenSchemes[strings.ToLower(scheme)] {
		return true
	}
	return strings.Contains(url[start:end], ":")
}

// Redacted is the URL without its userinfo: https://tok@github.com/o/r is
// https://github.com/o/r, git@github.com:o/r is github.com:o/r. A URL
// without userinfo comes back unchanged. docs/json.md states the rule, and
// other programs apply it.
func Redacted(url string) string {
	if address, ok := helperAddress(url); ok {
		return strings.TrimSuffix(url, address) + Redacted(address)
	}
	start, end, ok := userinfoRange(url)
	if !ok {
		return url
	}
	return url[:start] + url[end:]
}

// schemeOf is https of https://…; false for scp-like and local forms.
func schemeOf(url string) (string, bool) {
	i := strings.Index(url, "://")
	if i <= 0 {
		return "", false
	}
	scheme := url[:i]
	for _, r := range scheme {
		if !unicode.IsLetter(r) && !unicode.IsNumber(r) && !strings.ContainsRune("+-.", r) {
			return "", false
		}
	}
	return scheme, true
}

// helperAddress is the address of <transport>::<address>, git's
// remote-helper syntax, when the URL has that form.
func helperAddress(url string) (string, bool) {
	transport, address, ok := strings.Cut(url, "::")
	if !ok || transport == "" || !isASCIIAlnum(rune(transport[0])) {
		return "", false
	}
	for _, r := range transport {
		if !isASCIIAlnum(r) && !strings.ContainsRune("+.-", r) {
			return "", false
		}
	}
	return address, true
}

func isASCIIAlnum(r rune) bool {
	return r < unicode.MaxASCII && (unicode.IsLetter(r) || unicode.IsDigit(r))
}

// userinfoRange is where the userinfo and its @ are, url[start:end]. In a
// scheme:// URL the authority ends at the first /, ? or # (as git's
// credential_from_url and curl read it) and the userinfo runs to its last @.
// In any other form the userinfo is what precedes the first @ when no /
// comes before it (a local path such as /repos/a@b has none).
func userinfoRange(url string) (start, end int, ok bool) {
	if scheme, isURL := schemeOf(url); isURL {
		start = len(scheme) + len("://")
		authority := url[start:]
		if stop := strings.IndexAny(authority, "/?#"); stop >= 0 {
			authority = authority[:stop]
		}
		at := strings.LastIndex(authority, "@")
		return start, start + at + 1, at >= 0
	}
	at := strings.Index(url, "@")
	if at < 0 || strings.Contains(url[:at], "/") {
		return 0, 0, false
	}
	return 0, at + 1, true
}

// SameRepository reports two URLs that name one repository: the same text,
// or the same host and path under two transports, which is what
// pushInsteadOf makes of a remote fetched over https and pushed over ssh.
func SameRepository(a, b string) bool {
	key := repositoryKey(a)
	return a == b || (key != "" && key == repositoryKey(b))
}

// repositoryKey is host/path of a URL that names both, without scheme, user,
// port, a trailing slash or .git; "" for any other URL.
func repositoryKey(url string) string {
	host, path, _ := HostAndPath(url)
	path = strings.TrimSuffix(strings.TrimSuffix(strings.TrimSuffix(path, "/"), ".git"), "/")
	if path == "" {
		return ""
	}
	return host + "/" + path
}

// HostAndPath is the host, lowercased and without user or port, and the path
// of a URL; ok is false when it lacks either.
func HostAndPath(url string) (host, path string, ok bool) {
	authority, path, ok := cutSCPLike(url)
	if scheme, rest, isURL := strings.Cut(url, "://"); isURL && scheme != "" {
		authority, path, ok = strings.Cut(rest, "/")
	}
	host = hostOf(authority)
	if !ok || host == "" || path == "" {
		return "", "", false
	}
	return host, path, true
}

// IsLocalPath reports a URL git reads as a path on this machine.
func IsLocalPath(url string) bool {
	_, _, scpLike := cutSCPLike(url)
	return !scpLike && !strings.Contains(url, "://")
}

// cutSCPLike cuts [user@]host:path at its first colon. A slash before that
// colon makes it a path on this machine, as git reads it.
func cutSCPLike(url string) (authority, path string, ok bool) {
	authority, path, ok = strings.Cut(url, ":")
	return authority, strings.TrimPrefix(path, "/"), ok && !strings.Contains(authority, "/")
}

// hostOf is the host of [user@]host[:port], lowercased. The user runs to the
// last @, and a colon inside an IPv6 address's brackets starts no port.
func hostOf(authority string) string {
	host := authority[strings.LastIndex(authority, "@")+1:]
	if port := strings.LastIndex(host, ":"); port >= 0 && !strings.Contains(host[port:], "]") {
		host = host[:port]
	}
	return strings.ToLower(host)
}

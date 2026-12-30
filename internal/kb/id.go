package kb

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"net/url"
	"strings"
)

// idScheme leads every capture ID, so a later scheme can be told apart.
const idScheme = "a1"

const (
	// shortIDLen is the length of a capture's short hex ID (48 bits).
	shortIDLen = 12
	// minShortIDPrefix is the shortest hex prefix Show accepts when resolving
	// a capture through the index.
	minShortIDPrefix = 8
)

// captureID names one source of one version of one run: the run's path
// under the root, the SHA-256 of its bytes and the source's exact URL. The
// path lets show read one file rather than scan; the digest tells a run
// changed since from one deleted;
// the URL is exact because a run can keep two canonical aliases apart.
// Moving the whole root keeps an ID; moving the file within it does not.
func captureID(path, digest, rawURL string) string {
	enc := base64.RawURLEncoding
	return idScheme + "." + enc.EncodeToString([]byte(path)) + "." + digest + "." + enc.EncodeToString([]byte(rawURL))
}

// shortID derives a deterministic 12-char lowercase hex identifier from a full
// capture ID so humans can copy and pass it without handling ~300-char base64
// strings.
func shortID(fullID string) string {
	sum := sha256.Sum256([]byte(fullID))
	return hex.EncodeToString(sum[:])[:shortIDLen]
}

// parseShortIDPrefix validates an 8-12 character hex short ID or prefix and
// normalizes it to lowercase.
func parseShortIDPrefix(s string) (string, bool) {
	if len(s) < minShortIDPrefix || len(s) > shortIDLen {
		return "", false
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := range len(s) {
		c := s[i]
		switch {
		case c >= '0' && c <= '9', c >= 'a' && c <= 'f':
			b.WriteByte(c)
		case c >= 'A' && c <= 'F':
			b.WriteByte(c + ('a' - 'A'))
		default:
			return "", false
		}
	}
	return b.String(), true
}

// CaptureURL is the address of the source a full a1.* ID names, "" for any
// other ID. The ID carries it, so a capture that is gone can still be named.
func CaptureURL(id string) string {
	p, _ := parseID(id)
	return p.url
}

type parsedID struct{ path, digest, url string }

func parseID(id string) (parsedID, bool) {
	parts := strings.Split(id, ".")
	if len(parts) != 4 || parts[0] != idScheme || !isHexDigest(parts[2]) {
		return parsedID{}, false
	}
	enc := base64.RawURLEncoding
	path, err1 := enc.DecodeString(parts[1])
	u, err2 := enc.DecodeString(parts[3])
	if err1 != nil || err2 != nil {
		return parsedID{}, false
	}
	p := parsedID{path: string(path), digest: parts[2], url: string(u)}
	if !validPath(p.path) || !webURL(p.url) {
		return parsedID{}, false
	}
	return p, true
}

func isHexDigest(s string) bool {
	if len(s) != 64 {
		return false
	}
	for _, c := range s {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// webURL reports an absolute http(s) URL with a host: the only sources
// that get a capture ID. A model can cite "go.dev/doc" or a bare title.
func webURL(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Hostname() != ""
}

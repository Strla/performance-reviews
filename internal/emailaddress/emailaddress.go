// Package emailaddress checks email addresses and brings each to one form, so that an address compares equal
// however it was typed, and whichever browser or identity provider sent it.
package emailaddress

import (
	"net/mail"
	"strings"
	"unicode"

	"golang.org/x/net/idna"
	"golang.org/x/text/unicode/norm"
)

// MaxLength is the longest address accepted, in bytes: RFC 5321's limit on a path, less its angle brackets.
const MaxLength = 254

// Normalize returns a bare address, such as ana@example.com, in the form the app stores and compares, and false
// for anything else, such as a display name with an address.
//
// The form: surrounding spaces trimmed, in Unicode Normalization Form C, and with the domain in Unicode as IDNA
// maps it for lookup (UTS #46), which also lowercases it. So ana@Bücher.de, ana@xn--bcher-kva.de and
// ana@bücher.de are one address: Chromium sends the second from an <input type="email">, and an identity
// provider may send any of them. The local part keeps its case; the database compares its ASCII letters
// without case.
func Normalize(address string) (string, bool) {
	address = norm.NFC.String(strings.TrimSpace(address))
	if !readable(address) {
		return "", false
	}

	at := strings.LastIndexByte(address, '@')
	if at < 0 {
		return "", false
	}
	domain, err := idna.Lookup.ToUnicode(address[at+1:])
	if err != nil {
		return "", false
	}
	address = address[:at+1] + domain

	parsed, err := mail.ParseAddress(address)
	if err != nil || parsed.Name != "" || parsed.Address != address || len(address) > MaxLength {
		return "", false
	}

	return address, true
}

// readable reports whether text is free of control characters, such as NUL, which Postgres cannot store, or
// line breaks, and of bidirectional formatting characters, which can make text display as something it is not
// (Unicode Technical Report 36, "Bidirectional Text Spoofing").
func readable(text string) bool {
	return !strings.ContainsFunc(text, func(r rune) bool {
		return unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r)
	})
}

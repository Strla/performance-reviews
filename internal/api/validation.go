package api

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/strla/performance-reviews/internal/emailaddress"
)

// Details of the 401 problems, which the session middleware sends too.
const (
	NotSignedIn  = "Sign in to continue."
	SessionEnded = "Your session has ended. Sign in again."
)

// SessionChallenge is the WWW-Authenticate value of every 401, which RFC 9110 requires. "Cookie" is no HTTP
// authentication scheme that browsers know, so they show no login dialog.
const SessionChallenge = `Cookie realm="api"`

const (
	maxTokenLength       = 64
	maxNameLength        = 200
	maxPasskeyNameLength = 100

	badLinkDetail = "The link's token is missing or too long; open the link again."
)

// validateSetup returns the setup request with surrounding spaces trimmed and the address normalized, or why it
// is not valid. It checks what the contract states, and at least what the database's constraints check.
func validateSetup(body *Setup) (Setup, string) {
	if body == nil {
		return Setup{}, "The request has no body."
	}

	email, validEmail := emailaddress.Normalize(body.Email)
	setup := Setup{
		Token:            body.Token,
		OrganizationName: strings.TrimSpace(body.OrganizationName),
		Name:             strings.TrimSpace(body.Name),
		Email:            email,
	}

	switch {
	case !validToken(setup.Token):
		return Setup{}, badLinkDetail
	case !validLength(setup.OrganizationName):
		return Setup{}, fmt.Sprintf("The organization's name must have 1 to %d characters.", maxNameLength)
	case !readable(setup.OrganizationName):
		return Setup{}, "The organization's name contains a character that cannot be used, such as a control character."
	case !validLength(setup.Name):
		return Setup{}, fmt.Sprintf("Your name must have 1 to %d characters.", maxNameLength)
	case !readable(setup.Name):
		return Setup{}, "Your name contains a character that cannot be used, such as a control character."
	case !validEmail:
		return Setup{}, "Enter an email address such as name@example.com."
	}

	return setup, ""
}

func validToken(token string) bool {
	return token != "" && len(token) <= maxTokenLength
}

func validLength(name string) bool {
	return validLengthUpTo(name, maxNameLength)
}

func validLengthUpTo(text string, limit int) bool {
	return text != "" && utf8.RuneCountInString(text) <= limit
}

// readable reports whether text is free of control characters, such as NUL, which Postgres cannot store, or
// line breaks, and of bidirectional formatting characters, which can make text display as something it is not
// (Unicode Technical Report 36, "Bidirectional Text Spoofing").
func readable(text string) bool {
	return !strings.ContainsFunc(text, func(r rune) bool {
		return unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r)
	})
}

package api

import (
	"fmt"
	"net/mail"
	"strings"
	"unicode/utf8"
)

// Details of the 401 problems, which the session middleware sends too.
const (
	NotSignedIn  = "Sign in to continue."
	SessionEnded = "Your session has ended. Sign in again."
)

const (
	maxTokenLength = 64
	maxNameLength  = 200
	maxEmailLength = 254

	badLinkDetail = "The link's token is missing or too long; open the link again."
)

// validateSetup returns the setup request with surrounding spaces trimmed, or why it is not valid. It checks
// what the contract states, and at least what the database's constraints check.
func validateSetup(body *Setup) (Setup, string) {
	if body == nil {
		return Setup{}, "The request has no body."
	}

	setup := Setup{
		Token:            body.Token,
		OrganizationName: strings.TrimSpace(body.OrganizationName),
		Name:             strings.TrimSpace(body.Name),
		Email:            strings.TrimSpace(body.Email),
	}

	switch {
	case !validToken(setup.Token):
		return Setup{}, badLinkDetail
	case !validName(setup.OrganizationName):
		return Setup{}, fmt.Sprintf("The organization's name must have 1 to %d characters.", maxNameLength)
	case !validName(setup.Name):
		return Setup{}, fmt.Sprintf("Your name must have 1 to %d characters.", maxNameLength)
	case !validEmail(setup.Email):
		return Setup{}, "Enter an email address such as name@example.com."
	}

	return setup, ""
}

func validToken(token string) bool {
	return token != "" && len(token) <= maxTokenLength
}

func validName(name string) bool {
	return name != "" && utf8.RuneCountInString(name) <= maxNameLength
}

// validEmail accepts a bare address, such as ana@example.com, and not a display name with an address.
func validEmail(email string) bool {
	if len(email) > maxEmailLength {
		return false
	}

	address, err := mail.ParseAddress(email)
	return err == nil && address.Name == "" && address.Address == email
}

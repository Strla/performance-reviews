// Package mail sends the app's email over SMTP.
package mail

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"
	"time"

	gomail "github.com/wneessen/go-mail"

	"github.com/strla/performance-reviews/internal/config"
)

// sendTimeout bounds each step of talking to the mail server.
const sendTimeout = 15 * time.Second

// Message is one plain-text email.
type Message struct {
	To      string
	Subject string
	Body    string
}

// Sender sends email through one SMTP server. It is safe to use from several goroutines: each Send opens its
// own connection.
type Sender struct {
	client     *gomail.Client
	from       string
	fromName   string
	fromDomain string
}

// NewSender returns a Sender for the server settings sends through. It greets the server as appURL's host.
func NewSender(settings config.SMTP, appURL *url.URL) (*Sender, error) {
	options := []gomail.Option{
		gomail.WithPort(settings.Port),
		gomail.WithTimeout(sendTimeout),
		gomail.WithHELO(appURL.Hostname()),
	}
	switch settings.Security {
	case config.SMTPTLS:
		options = append(options, gomail.WithSSL())
	case config.SMTPStartTLS:
		options = append(options, gomail.WithTLSPolicy(gomail.TLSMandatory))
	case config.SMTPNone:
		options = append(options, gomail.WithTLSPolicy(gomail.NoTLS))
	default:
		return nil, fmt.Errorf("unknown SMTP security %q", settings.Security)
	}
	if settings.Username != "" {
		options = append(options,
			gomail.WithSMTPAuth(gomail.SMTPAuthAutoDiscover),
			gomail.WithUsername(settings.Username),
			gomail.WithPassword(settings.Password))
	}

	client, err := gomail.NewClient(settings.Host, options...)
	if err != nil {
		return nil, fmt.Errorf("prepare the mail client: %w", err)
	}

	_, domain, _ := strings.Cut(settings.From, "@")

	return &Sender{client: client, from: settings.From, fromName: settings.FromName, fromDomain: domain}, nil
}

// Send sends message. An error that IsTemporary says may pass is worth trying again later.
func (s *Sender) Send(ctx context.Context, message Message) error {
	m := gomail.NewMsg(gomail.WithNoDefaultUserAgent())
	if err := m.FromFormat(s.fromName, s.from); err != nil {
		return fmt.Errorf("set the sender: %w", err)
	}
	if err := m.To(message.To); err != nil {
		return fmt.Errorf("set the recipient: %w", err)
	}
	m.Subject(message.Subject)
	// A Message-ID in the sender's own domain, as Gmail asks of every message; go-mail would use the
	// container's host name.
	m.SetMessageIDWithValue(rand.Text() + "@" + s.fromDomain)
	// Mail written by a program, not a person: out-of-office replies and other automatic answers skip it
	// (RFC 3834; X-Auto-Response-Suppress for Exchange).
	m.SetGenHeader("Auto-Submitted", "auto-generated")
	m.SetGenHeader(gomail.HeaderXAutoResponseSuppress, "OOF, AutoReply")
	m.SetBodyString(gomail.TypeTextPlain, message.Body)

	if err := s.client.DialAndSendWithContext(ctx, m); err != nil {
		if m.IsDelivered() {
			// The server took the message; only saying goodbye failed. Sending it again would deliver a second
			// email, and for a sign-in code a second code that replaces the first.
			return nil
		}
		return fmt.Errorf("send email: %w", err)
	}

	return nil
}

// IsTemporary reports whether err, from Send, may pass if the email is sent again later: the server could not
// be reached, or answered with a temporary (4xx) failure. A refused recipient or sign-in is not temporary.
func IsTemporary(err error) bool {
	if sendErr, ok := errors.AsType[*gomail.SendError](err); ok {
		return sendErr.IsTemp() || sendErr.Reason == gomail.ErrConnCheck || sendErr.Reason == gomail.ErrSMTPReset
	}

	_, isNetErr := errors.AsType[net.Error](err)
	return isNetErr || errors.Is(err, context.DeadlineExceeded)
}

// CodeLifetime is how long a sign-in code works; the email says so.
const CodeLifetime = 10 * time.Minute

// SignInCode returns the email that carries a sign-in code. The code leads the first line, where mail apps show
// it in a notification, but stays out of the subject; the text names the app's address, the only place to enter
// it, and says how long it works.
func SignInCode(to, code string, appURL *url.URL) Message {
	host := appURL.Host

	return Message{
		To:      to,
		Subject: "Your sign-in code for " + host,
		Body: fmt.Sprintf(`%s is your sign-in code for %s.

Enter it on the sign-in page at %s, in the browser where you asked for it. It works once, for %d minutes.

If you did not ask to sign in, ignore this email: no one can sign in without the code. Never tell it to anyone, even someone who says they are from %s.
`, code, host, appURL.String(), int(CodeLifetime/time.Minute), host),
	}
}

// PasskeyNotice tells a person that a passkey was added to or removed from their account, at appURL.
func PasskeyNotice(to string, added bool, passkeyName string, at time.Time, appURL *url.URL) Message {
	subject, what := "A passkey was removed from your account", "removed from"
	if added {
		subject, what = "A passkey was added to your account", "added to"
	}

	return Message{
		To:      to,
		Subject: subject,
		Body: fmt.Sprintf(`A passkey named "%s" was %s your account at %s, on %s.

If you did this, there is nothing to do. If you did not, someone else may be signed in as you: ask an administrator right away to sign you out everywhere.

Your passkeys are listed under Security in your account menu: %s
`, passkeyName, what, appURL.Host, noticeTime(at), appURL.JoinPath("settings", "security").String()),
	}
}

// EmailChangedNotice tells a person, at the address they used to sign in with, that an admin changed it, so that
// someone whose account was pointed at another address hears of it.
func EmailChangedNotice(to string, at time.Time, appURL *url.URL) Message {
	return Message{
		To:      to,
		Subject: "The email address of your account was changed",
		Body: fmt.Sprintf(`An administrator changed the email address of your account at %s, on %s. Sign-in codes now go to the new address, and this one no longer signs you in.

If you expected this, there is nothing to do. If you did not, tell an administrator right away: someone may be trying to sign in as you.
`, appURL.Host, noticeTime(at)),
	}
}

// AdminNotice tells a person that they were made an admin at appURL.
func AdminNotice(to string, at time.Time, appURL *url.URL) Message {
	return Message{
		To:      to,
		Subject: "You are now an admin",
		Body: fmt.Sprintf(`You were made an admin at %s, on %s. Admins add people and change their details, managers and roles.

If you did not expect this, tell another administrator.
`, appURL.Host, noticeTime(at)),
	}
}

func noticeTime(at time.Time) string {
	return at.UTC().Format("2 January 2006 at 15:04 UTC")
}

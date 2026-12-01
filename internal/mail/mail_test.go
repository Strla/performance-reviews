package mail

import (
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/network"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/modules/mailpit"

	"github.com/strla/performance-reviews/internal/config"
	"github.com/strla/performance-reviews/internal/database/databasetest"
)

func startMailpit(t *testing.T) (smtp config.SMTP, api string) {
	t.Helper()
	if os.Getenv("CI") == "" {
		testcontainers.SkipIfProviderIsNotHealthy(t)
	}

	// The Mailpit that compose runs for development.
	image, err := databasetest.ComposeImage("mailpit")
	if err != nil {
		t.Fatal(err)
	}

	ctr, err := mailpit.Run(t.Context(), image,
		testcontainers.WithHostConfigModifier(func(hostConfig *container.HostConfig) {
			loopback := []network.PortBinding{{HostIP: netip.MustParseAddr("127.0.0.1"), HostPort: "0"}}
			hostConfig.PortBindings = network.PortMap{
				network.MustParsePort("1025/tcp"): loopback,
				network.MustParsePort("8025/tcp"): loopback,
			}
		}))
	testcontainers.CleanupContainer(t, ctr)
	if err != nil {
		t.Fatal(err)
	}

	endpoint, err := ctr.SMTPEndpoint(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	host, portText, err := net.SplitHostPort(endpoint)
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(portText)
	if err != nil {
		t.Fatal(err)
	}

	api, err = ctr.HTTPURL(t.Context())
	if err != nil {
		t.Fatal(err)
	}

	return config.SMTP{Host: host, Port: port, Security: config.SMTPNone, From: "reviews@example.com", FromName: "Performance Reviews"}, api
}

func getJSON(t *testing.T, address string, into any) {
	t.Helper()

	request, err := http.NewRequestWithContext(t.Context(), http.MethodGet, address, nil)
	if err != nil {
		t.Fatal(err)
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = response.Body.Close() }()

	if response.StatusCode != http.StatusOK {
		t.Fatalf("GET %s: %s", address, response.Status)
	}
	if err := json.NewDecoder(response.Body).Decode(into); err != nil {
		t.Fatal(err)
	}
}

func TestSendSignInCode(t *testing.T) {
	t.Parallel()
	smtp, api := startMailpit(t)
	appURL := &url.URL{Scheme: "https", Host: "reviews.example.com"}

	sender, err := NewSender(smtp, appURL)
	if err != nil {
		t.Fatal(err)
	}
	if err := sender.Send(t.Context(), SignInCode("ana@example.com", "482913", appURL)); err != nil {
		t.Fatal(err)
	}

	var message struct {
		From      struct{ Name, Address string }
		To        []struct{ Address string }
		Subject   string
		Text      string
		MessageID string
	}
	getJSON(t, api+"/api/v1/message/latest", &message)

	if message.From.Name != "Performance Reviews" || message.From.Address != "reviews@example.com" {
		t.Errorf("From = %+v", message.From)
	}
	if len(message.To) != 1 || message.To[0].Address != "ana@example.com" {
		t.Errorf("To = %+v", message.To)
	}
	if message.Subject != "Your sign-in code for reviews.example.com" || strings.Contains(message.Subject, "482913") {
		t.Errorf("Subject = %q, want it to name the app and leave the code out", message.Subject)
	}
	for _, want := range []string{"482913 is your sign-in code for reviews.example.com.", "https://reviews.example.com", "It works once, for 10 minutes."} {
		if !strings.Contains(message.Text, want) {
			t.Errorf("Text = %q, want it to contain %q", message.Text, want)
		}
	}
	if !strings.HasSuffix(message.MessageID, "@example.com") {
		t.Errorf("Message-ID = %q, want one in the sender's domain", message.MessageID)
	}

	var headers map[string][]string
	getJSON(t, api+"/api/v1/message/latest/headers", &headers)
	if got := headers["Auto-Submitted"]; len(got) != 1 || got[0] != "auto-generated" {
		t.Errorf("Auto-Submitted = %q, want auto-generated", got)
	}
	for _, name := range []string{"User-Agent", "X-Mailer"} {
		if got, ok := headers[name]; ok {
			t.Errorf("%s = %q, want none", name, got)
		}
	}
}

func TestIsTemporary(t *testing.T) {
	t.Parallel()
	smtp := config.SMTP{Host: "127.0.0.1", Port: 1, Security: config.SMTPNone, From: "reviews@example.com", FromName: "Reviews"}

	sender, err := NewSender(smtp, &url.URL{Scheme: "http", Host: "localhost:8080"})
	if err != nil {
		t.Fatal(err)
	}

	// Nothing listens on port 1: the server cannot be reached, which may pass.
	err = sender.Send(t.Context(), Message{To: "ana@example.com", Subject: "Test", Body: "Test"})
	if err == nil || !IsTemporary(err) {
		t.Errorf("Send to a closed port: err = %v, IsTemporary = %v; want a temporary error", err, IsTemporary(err))
	}

	if IsTemporary(errors.New("550 mailbox unavailable")) {
		t.Error("a plain error counts as temporary")
	}
}

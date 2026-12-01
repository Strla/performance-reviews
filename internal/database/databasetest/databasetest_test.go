package databasetest

import (
	"regexp"
	"testing"
)

func TestComposeImage(t *testing.T) {
	t.Parallel()

	tests := []struct {
		service string
		want    *regexp.Regexp
	}{
		{"db", regexp.MustCompile(`^postgres:\d+-alpine@sha256:[0-9a-f]{64}$`)},
		{"mailpit", regexp.MustCompile(`^axllent/mailpit:v[0-9.]+@sha256:[0-9a-f]{64}$`)},
	}
	for _, test := range tests {
		t.Run(test.service, func(t *testing.T) {
			t.Parallel()

			image, err := ComposeImage(test.service)
			if err != nil || !test.want.MatchString(image) {
				t.Errorf("ComposeImage(%q) = %q, %v; want an image matching %s", test.service, image, err, test.want)
			}
		})
	}

	if image, err := ComposeImage("nowhere"); err == nil {
		t.Errorf("ComposeImage(%q) = %q, want an error", "nowhere", image)
	}
}

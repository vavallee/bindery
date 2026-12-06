package httpsec

import (
	"errors"
	"testing"
)

func TestValidateOutboundURL_PolicyRefusalsMatchErrNotAllowed(t *testing.T) {
	for _, raw := range []string{
		"ftp://example.com/",
		"http:///path",
		"http://metadata.google.internal/",
		"http://127.0.0.1/",
		"http://10.0.0.1/",
		"http://169.254.169.254/",
	} {
		if err := ValidateOutboundURL(raw, PolicyStrict); !errors.Is(err, ErrNotAllowed) {
			t.Errorf("%s: %v does not match ErrNotAllowed", raw, err)
		}
	}
}

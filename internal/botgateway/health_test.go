package botgateway

import (
	"testing"

	"github.com/tgdrive/teldrive/v2/internal/telegramstore"
)

func TestSessionVerifierUsesSuppliedRunner(t *testing.T) {
	runner := &UploadAwareRunner{}
	verifier, err := NewSessionVerifier(&telegramstore.Factory{}, runner)
	if err != nil {
		t.Fatal(err)
	}
	if verifier.runner != runner {
		t.Fatal("health verifier created a separate runner")
	}
	if _, err := NewSessionVerifier(&telegramstore.Factory{}, nil); err == nil {
		t.Fatal("missing shared runner accepted")
	}
}

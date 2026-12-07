//go:build integration

package bots

import (
	"bytes"
	"context"
	"crypto/rand"
	"testing"

	"github.com/tgdrive/teldrive/v2/internal/db/sqlcgen"
	"github.com/tgdrive/teldrive/v2/internal/secureblob"
	testpostgres "github.com/tgdrive/teldrive/v2/internal/testutil/postgres"
)

type savedSessionVerifier struct {
	fakeVerifier
	session []byte
}

func (v *savedSessionVerifier) VerifyHealth(_ context.Context, bot *sqlcgen.Bot) (Identity, error) {
	v.session = bot.Session
	return Identity{ID: bot.BotID}, nil
}

func TestBotHealthPrefersSessionVerifier(t *testing.T) {
	db := testpostgres.New(t)
	ctx := context.Background()
	if _, err := db.Pool.Exec(ctx, `INSERT INTO users (user_id) VALUES (1001);
		INSERT INTO bots (user_id,bot_id,enabled,token_ciphertext,session)
		VALUES (1001,777,true,'not-a-decryptable-token','saved-session')`); err != nil {
		t.Fatal(err)
	}
	cipher, err := secureblob.NewWithKey(bytes.Repeat([]byte{2}, 32), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	verifier := &savedSessionVerifier{}
	svc, err := NewService(db.Pool, cipher, verifier)
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.CheckHealth(ctx, 1001, 777); err != nil {
		t.Fatal(err)
	}
	if verifier.calls != 0 || string(verifier.session) != "saved-session" {
		t.Fatal("health check did not use the saved session instead of fresh token verification")
	}
}

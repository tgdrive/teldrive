//go:build integration

package bots

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/gotd/td/tgerr"

	"github.com/tgdrive/teldrive/v2/internal/secureblob"
	testpostgres "github.com/tgdrive/teldrive/v2/internal/testutil/postgres"
)

type healthVerifierFunc func(context.Context, string) (Identity, error)

func (f healthVerifierFunc) Verify(ctx context.Context, token string) (Identity, error) {
	return f(ctx, token)
}

func TestBotHealthDisablesOnlyPermanentFailures(t *testing.T) {
	db := testpostgres.New(t)
	ctx := context.Background()
	if _, err := db.Pool.Exec(ctx, "INSERT INTO users (user_id) VALUES (1001)"); err != nil {
		t.Fatal(err)
	}
	cipher, err := secureblob.NewWithKey(bytes.Repeat([]byte{2}, 32), bytes.NewReader(bytes.Repeat([]byte{4}, 24*100)))
	if err != nil {
		t.Fatal(err)
	}
	for index, tc := range []struct {
		name    string
		err     error
		disable bool
	}{
		{"healthy", nil, false},
		{"revoked", tgerr.New(400, "ACCESS_TOKEN_INVALID"), true},
		{"expired", tgerr.New(400, "ACCESS_TOKEN_EXPIRED"), true},
		{"banned", tgerr.New(401, "USER_DEACTIVATED_BAN"), true},
		{"deleted", tgerr.New(401, "USER_DEACTIVATED"), true},
		{"session", tgerr.New(401, "AUTH_KEY_UNREGISTERED"), false},
		{"flood", tgerr.New(420, "FLOOD_WAIT_30"), false},
		{"network", errors.New("network failure containing secret-token"), false},
		{"timeout", context.DeadlineExceeded, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			botID := int64(index + 100)
			verifier := &fakeVerifier{identity: Identity{ID: botID}, err: fmt.Errorf("wrapped: %w", tc.err)}
			if tc.err == nil {
				verifier.err = nil
			}
			svc, err := NewService(db.Pool, cipher, verifier)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := svc.InsertPending(ctx, 1001, []string{fmt.Sprintf("%d:secret-token", botID)}); err != nil {
				t.Fatal(err)
			}
			if _, err := svc.Activate(ctx, 1001, botID, "test_bot"); err != nil {
				t.Fatal(err)
			}
			err = svc.CheckHealth(ctx, 1001, botID)
			if (err != nil) != (tc.err != nil && !tc.disable) {
				t.Fatalf("health error = %v", err)
			}
			if err != nil && strings.Contains(err.Error(), "secret-token") {
				t.Fatal("health error exposed token")
			}
			row, err := svc.Get(ctx, 1001, botID)
			if err != nil {
				t.Fatal(err)
			}
			if row.Enabled == tc.disable {
				t.Fatalf("enabled = %v", row.Enabled)
			}
			if row.LastError.Valid && strings.Contains(row.LastError.String, "secret-token") {
				t.Fatal("stored error exposed token")
			}
			if tc.disable {
				if err := svc.CheckHealth(ctx, 1001, botID); err != nil {
					t.Fatal(err)
				}
				if verifier.calls != 1 {
					t.Fatal("disabled bot was checked again")
				}
			}
		})
	}
}

func TestBotHealthDoesNotDisableUpdatedToken(t *testing.T) {
	db := testpostgres.New(t)
	ctx := context.Background()
	if _, err := db.Pool.Exec(ctx, "INSERT INTO users (user_id) VALUES (1001)"); err != nil {
		t.Fatal(err)
	}
	cipher, err := secureblob.NewWithKey(bytes.Repeat([]byte{2}, 32), bytes.NewReader(bytes.Repeat([]byte{4}, 24*10)))
	if err != nil {
		t.Fatal(err)
	}
	replacement, err := cipher.Seal("bot-token", []byte("777:replacement"))
	if err != nil {
		t.Fatal(err)
	}
	svc, err := NewService(db.Pool, cipher, healthVerifierFunc(func(ctx context.Context, _ string) (Identity, error) {
		if _, err := db.Pool.Exec(ctx, "UPDATE bots SET token_ciphertext=$1 WHERE user_id=1001 AND bot_id=777", replacement); err != nil {
			t.Fatal(err)
		}
		return Identity{}, tgerr.New(400, "ACCESS_TOKEN_INVALID")
	}))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.InsertPending(ctx, 1001, []string{"777:old"}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Activate(ctx, 1001, 777, "test_bot"); err != nil {
		t.Fatal(err)
	}
	if err := svc.CheckHealth(ctx, 1001, 777); err != nil {
		t.Fatal(err)
	}
	row, err := svc.Get(ctx, 1001, 777)
	if err != nil || !row.Enabled {
		t.Fatalf("updated bot disabled: %v", err)
	}
}

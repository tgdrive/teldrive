package bots

import (
	"context"
	"errors"
	"fmt"

	"github.com/gotd/td/tgerr"

	"github.com/tgdrive/teldrive/v2/internal/db/sqlcgen"
)

type HealthVerifier interface {
	VerifyHealth(context.Context, *sqlcgen.Bot) (Identity, error)
}

// CheckHealth checks the bot without activating or reprovisioning it.
// Session-aware gateways reuse saved authorization before trying the token.
func (s *Service) CheckHealth(ctx context.Context, userID, botID int64) error {
	row, err := s.Get(ctx, userID, botID)
	if errors.Is(err, ErrNotFound) {
		return nil // Deleted after the sweep listed it.
	}
	if err != nil {
		return err
	}
	if !row.Enabled {
		return nil
	}
	var identity Identity
	var verifyErr error
	if verifier, ok := s.verifier.(HealthVerifier); ok {
		identity, verifyErr = verifier.VerifyHealth(ctx, row)
	} else {
		token, err := s.cipher.Open("bot-token", row.TokenCiphertext)
		if err != nil {
			return errors.New("bot health check could not decrypt token")
		}
		identity, verifyErr = s.verifier.Verify(ctx, string(token))
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if verifyErr == nil {
		if identity.ID != botID {
			return ErrNotBot
		}
		return nil
	}
	if !tgerr.Is(verifyErr, "ACCESS_TOKEN_INVALID", "ACCESS_TOKEN_EXPIRED", "USER_DEACTIVATED", "USER_DEACTIVATED_BAN") {
		// Do not persist or propagate verifier messages: they may contain tokens.
		return errors.New("bot health check inconclusive")
	}
	_, err = s.queries.DisableUnhealthyBot(ctx, sqlcgen.DisableUnhealthyBotParams{
		UserID: userID, BotID: botID, TokenCiphertext: row.TokenCiphertext,
	})
	if err != nil {
		return fmt.Errorf("disable unhealthy bot: %w", err)
	}
	return nil
}

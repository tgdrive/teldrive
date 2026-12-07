package botgateway

import (
	"context"

	"github.com/gotd/td/tg"

	"github.com/tgdrive/teldrive/v2/internal/bots"
	"github.com/tgdrive/teldrive/v2/internal/db/sqlcgen"
	"github.com/tgdrive/teldrive/v2/internal/telegramstore"
)

// SessionVerifier retains fresh-token verification for adding/provisioning bots,
// while routine health checks use the same session handling as file transfers.
type SessionVerifier struct {
	*GotdVerifier
	runner *UploadAwareRunner
}

func NewSessionVerifier(factory *telegramstore.Factory, runner *UploadAwareRunner) (*SessionVerifier, error) {
	if runner == nil {
		return nil, bots.ErrInvalidInput
	}
	verifier, err := NewGotdVerifier(factory)
	if err != nil {
		return nil, err
	}
	return &SessionVerifier{
		GotdVerifier: verifier,
		runner:       runner,
	}, nil
}

func (v *SessionVerifier) VerifyHealth(ctx context.Context, bot *sqlcgen.Bot) (bots.Identity, error) {
	var identity bots.Identity
	err := v.runner.runBot(ctx, bot.UserID, bot, 1, true, func(ctx context.Context, api *tg.Client) error {
		users, err := api.UsersGetUsers(ctx, []tg.InputUserClass{&tg.InputUserSelf{}})
		if err != nil {
			return err
		}
		if len(users) != 1 {
			return bots.ErrNotBot
		}
		self, ok := users[0].(*tg.User)
		if !ok || !self.Bot || self.ID != bot.BotID {
			return bots.ErrNotBot
		}
		identity = bots.Identity{ID: self.ID, Username: self.Username}
		return nil
	})
	return identity, err
}

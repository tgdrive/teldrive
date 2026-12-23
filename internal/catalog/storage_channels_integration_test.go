//go:build integration

package catalog_test

import (
	"context"
	"testing"

	"github.com/tgdrive/teldrive/v2/internal/catalog"
	testpostgres "github.com/tgdrive/teldrive/v2/internal/testutil/postgres"
)

func TestStorageChannelStatisticsCountOnlyActivePartsOfOwner(t *testing.T) {
	db := testpostgres.New(t)
	ctx := context.Background()
	if _, err := db.Pool.Exec(ctx, `
INSERT INTO users (user_id) VALUES (1001), (1002);
INSERT INTO channels (channel_id, user_id, name, selected) VALUES
    (9001, 1001, 'small', false),
    (9002, 1001, 'large', false),
    (9003, 1001, 'selected-empty', true),
    (9004, 1002, 'other-user', true);
INSERT INTO files (id, user_id, name, kind, size, status, mod_time, deleted_at) VALUES
    ('00000000-0000-0000-0000-000000000001', 1001, 'two-channels', 'file', 60, 'active', now(), NULL),
    ('00000000-0000-0000-0000-000000000002', 1001, 'trashed', 'file', 500, 'trashed', now(), now()),
    ('00000000-0000-0000-0000-000000000003', 1002, 'other-user', 'file', 700, 'active', now(), NULL);
INSERT INTO file_parts (file_id, part_no, channel_id, message_id, stored_size) VALUES
    ('00000000-0000-0000-0000-000000000001', 1, 9001, 1, 10),
    ('00000000-0000-0000-0000-000000000001', 2, 9002, 1, 20),
    ('00000000-0000-0000-0000-000000000001', 3, 9002, 2, 30),
    ('00000000-0000-0000-0000-000000000002', 1, 9001, 2, 500),
    ('00000000-0000-0000-0000-000000000003', 1, 9004, 1, 700);`); err != nil {
		t.Fatal(err)
	}

	dashboard, err := catalog.NewService(db.Pool, nil).StorageDashboard(ctx, 1001)
	if err != nil {
		t.Fatal(err)
	}
	want := []struct{ id, parts, bytes int64 }{{9003, 0, 0}, {9002, 2, 50}, {9001, 1, 10}}
	if len(dashboard.Channels) != len(want) {
		t.Fatalf("got %d channels, want %d: %#v", len(dashboard.Channels), len(want), dashboard.Channels)
	}
	for i, w := range want {
		got := dashboard.Channels[i]
		if got.ChannelID != w.id || got.PartCount != w.parts || got.StoredBytes != w.bytes {
			t.Errorf("channel %d = %#v, want id %d with %d parts and %d bytes", i, got, w.id, w.parts, w.bytes)
		}
	}
}

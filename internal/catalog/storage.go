package catalog

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/tgdrive/teldrive/v2/internal/db/sqlcgen"
)

type StorageDashboard struct {
	Summary    StorageSummary
	Growth     []StorageGrowthPoint
	Categories []CategoryStatistic
	Channels   []StorageChannelStatistic
	Cleanup    StorageCleanupStatistics
	Activity   []StorageActivity
}

type StorageSummary struct {
	LogicalBytes  int64
	ActiveFiles   int64
	ActiveFolders int64
	TrashedFiles  int64
	TrashBytes    int64
}

type StorageGrowthPoint struct {
	Day          time.Time
	AddedBytes   int64
	LogicalBytes int64
}

type StorageChannelStatistic struct {
	ChannelID     int64
	Name          string
	Selected      bool
	Health        string
	LastCheckedAt *time.Time
	PartCount     int64
	StoredBytes   int64
}

type StorageCleanupStatistics struct {
	TrashBytes            int64
	StaleUploadBytes      int64
	StaleUploads          int64
	TotalReclaimableBytes int64
}

type StorageActivity struct {
	ID           int64
	Type         string
	ResourceType string
	ResourceID   string
	Label        string
	OccurredAt   time.Time
}

type dashboardGrowthJSON struct {
	Day          string `json:"day"`
	AddedBytes   int64  `json:"added_bytes"`
	LogicalBytes int64  `json:"logical_bytes"`
}

type dashboardCategoryJSON struct {
	Category   string `json:"category"`
	TotalFiles int64  `json:"total_files"`
	TotalSize  int64  `json:"total_size"`
}

type dashboardChannelJSON struct {
	ChannelID     int64      `json:"channel_id"`
	Name          string     `json:"name"`
	Selected      bool       `json:"selected"`
	Health        string     `json:"health"`
	LastCheckedAt *time.Time `json:"last_checked_at"`
	PartCount     int64      `json:"part_count"`
	StoredBytes   int64      `json:"stored_bytes"`
}

type dashboardActivityJSON struct {
	ID           int64           `json:"id"`
	EventType    string          `json:"event_type"`
	ResourceType string          `json:"resource_type"`
	ResourceID   *string         `json:"resource_id"`
	Payload      json.RawMessage `json:"payload"`
	OccurredAt   time.Time       `json:"occurred_at"`
}

func (s *Service) StorageDashboard(ctx context.Context, userID int64) (StorageDashboard, error) {
	if userID <= 0 {
		return StorageDashboard{}, ErrInvalidOwner
	}
	row, err := s.queries.GetStorageDashboard(ctx, sqlcgen.GetStorageDashboardParams{
		UserID: userID, ActivityLimit: 8,
	})
	if err != nil {
		return StorageDashboard{}, fmt.Errorf("get storage dashboard: %w", err)
	}

	var (
		growthRows   []dashboardGrowthJSON
		categoryRows []dashboardCategoryJSON
		channelRows  []dashboardChannelJSON
		activityRows []dashboardActivityJSON
	)
	if err := json.Unmarshal(row.Growth, &growthRows); err != nil {
		return StorageDashboard{}, fmt.Errorf("decode storage growth: %w", err)
	}
	if err := json.Unmarshal(row.Categories, &categoryRows); err != nil {
		return StorageDashboard{}, fmt.Errorf("decode storage categories: %w", err)
	}
	if err := json.Unmarshal(row.Channels, &channelRows); err != nil {
		return StorageDashboard{}, fmt.Errorf("decode storage channels: %w", err)
	}
	if err := json.Unmarshal(row.Activity, &activityRows); err != nil {
		return StorageDashboard{}, fmt.Errorf("decode storage activity: %w", err)
	}

	result := StorageDashboard{
		Summary: StorageSummary{
			LogicalBytes: row.LogicalBytes,
			ActiveFiles:  row.ActiveFiles, ActiveFolders: row.ActiveFolders,
			TrashedFiles: row.TrashedFiles, TrashBytes: row.TrashBytes,
		},
		Categories: make([]CategoryStatistic, 0, len(categoryRows)),
		Cleanup: StorageCleanupStatistics{
			TrashBytes: row.CleanupTrashBytes, StaleUploadBytes: row.StaleUploadBytes,
			StaleUploads:          row.StaleUploads,
			TotalReclaimableBytes: row.CleanupTrashBytes + row.StaleUploadBytes,
		},
		Growth:   make([]StorageGrowthPoint, 0, len(growthRows)),
		Channels: make([]StorageChannelStatistic, 0, len(channelRows)),
		Activity: make([]StorageActivity, 0, len(activityRows)),
	}
	for _, item := range categoryRows {
		result.Categories = append(result.Categories, CategoryStatistic{
			Category: item.Category, TotalFiles: item.TotalFiles, TotalSize: item.TotalSize,
		})
	}
	for _, item := range growthRows {
		day, err := time.Parse(time.DateOnly, item.Day)
		if err != nil {
			return StorageDashboard{}, fmt.Errorf("parse storage growth day %q: %w", item.Day, err)
		}
		result.Growth = append(result.Growth, StorageGrowthPoint{
			Day: day.UTC(), AddedBytes: item.AddedBytes, LogicalBytes: item.LogicalBytes,
		})
	}
	for _, item := range channelRows {
		entry := StorageChannelStatistic{
			ChannelID: item.ChannelID, Name: item.Name, Selected: item.Selected, Health: item.Health,
			PartCount: item.PartCount, StoredBytes: item.StoredBytes,
		}
		if item.LastCheckedAt != nil {
			value := item.LastCheckedAt.UTC()
			entry.LastCheckedAt = &value
		}
		result.Channels = append(result.Channels, entry)
	}
	for _, item := range activityRows {
		entry := StorageActivity{
			ID: item.ID, Type: item.EventType, ResourceType: item.ResourceType,
			OccurredAt: item.OccurredAt.UTC(), Label: storageActivityLabel(item.EventType, item.Payload),
		}
		if item.ResourceID != nil {
			entry.ResourceID = *item.ResourceID
		}
		result.Activity = append(result.Activity, entry)
	}
	return result, nil
}

func storageActivityLabel(eventType string, payload []byte) string {
	var values map[string]any
	if json.Unmarshal(payload, &values) == nil {
		if name, ok := values["name"].(string); ok && name != "" {
			return name
		}
	}
	return eventType
}

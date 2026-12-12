package alert

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/hegdemanu/hackathon-backend/internal/store"
	bolt "go.etcd.io/bbolt"
)

func TestSinceSeeksByDetectionTime(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "db"), Bucket)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	base := time.Date(2026, 12, 12, 15, 0, 0, 0, time.UTC)
	err = db.Update(func(tx *bolt.Tx) error {
		for _, a := range []*Alert{
			{UserID: "u1", RuleID: "r1", DetectedAt: base},
			{UserID: "u1", RuleID: "r2", DetectedAt: base.Add(time.Second)},
			{UserID: "u1", RuleID: "r3", DetectedAt: base.Add(time.Second)},   // same instant: both kept
			{UserID: "u10", RuleID: "other", DetectedAt: base.Add(time.Hour)}, // a user whose id extends u1
		} {
			if err := Insert(tx, a); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	repo := NewRepository(db)
	tests := []struct {
		name  string
		since time.Time
		limit int
		want  []string
	}{
		{"zero time returns all", time.Time{}, 10, []string{"r1", "r2", "r3"}},
		{"since is inclusive", base.Add(time.Second), 10, []string{"r2", "r3"}},
		{"after the last", base.Add(time.Minute), 10, nil},
		{"limit", time.Time{}, 2, []string{"r1", "r2"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := repo.Since("u1", tt.since, tt.limit)
			if err != nil {
				t.Fatal(err)
			}
			if len(got) != len(tt.want) {
				t.Fatalf("got %d alerts, want %v", len(got), tt.want)
			}
			for i, a := range got {
				if a.RuleID != tt.want[i] {
					t.Fatalf("alert %d = %s, want %s", i, a.RuleID, tt.want[i])
				}
			}
		})
	}
}

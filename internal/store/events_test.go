package store

import (
	"context"
	"testing"

	"github.com/jfortner8/archive-api/internal/domain"
)

// TestEventLifecycleUnlinksItems needs DynamoDB: an event round-trips, items
// filter by it, and deleting it leaves no item still naming it.
func TestEventLifecycleUnlinksItems(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	archive := domain.NewArchiveID()

	wedding := &domain.Event{
		ID: domain.NewEventID(), ArchiveID: archive,
		Type: domain.EventMarriage, Title: "  Hale wedding ",
		Date: &domain.ArchiveDate{Kind: domain.DateExact, Date: "1962-06-02"},
	}
	if err := s.CreateEvent(ctx, wedding); err != nil {
		t.Fatalf("create event: %v", err)
	}
	got, err := s.GetEvent(ctx, archive, wedding.ID)
	if err != nil {
		t.Fatalf("get event: %v", err)
	}
	if got.Title != "Hale wedding" || got.DateNorm == nil {
		t.Errorf("event = %+v", got)
	}

	invite := newPhoto("Invitation", nil)
	invite.EventIDs = []domain.EventID{wedding.ID}
	mustCreate(t, s, archive, invite)
	mustCreate(t, s, archive, newPhoto("Unrelated", nil))

	linked, err := s.FilterSpine(ctx, archive, domain.Filter{EventIDs: []domain.EventID{wedding.ID}}, true)
	if err != nil {
		t.Fatalf("filter: %v", err)
	}
	if len(linked) != 1 || linked[0].ID != invite.ID {
		t.Fatalf("eventId filter returned %d cards", len(linked))
	}

	if err := s.DeleteEvent(ctx, archive, wedding.ID, nil); err != nil {
		t.Fatalf("delete event: %v", err)
	}
	if _, err := s.GetEvent(ctx, archive, wedding.ID); err != ErrNotFound {
		t.Errorf("event still readable after delete: %v", err)
	}
	after, err := s.GetItem(ctx, archive, invite.ID)
	if err != nil {
		t.Fatalf("get item: %v", err)
	}
	if len(after.EventIDs) != 0 {
		t.Errorf("item still names the deleted event: %v", after.EventIDs)
	}
}

func TestSortEventsPutsUndatedLast(t *testing.T) {
	events := []domain.Event{
		{ID: "evt_c", Title: "Undated"},
		{ID: "evt_b", Title: "Later", DateNorm: &domain.Normalized{Sort: "1970"}},
		{ID: "evt_a", Title: "Earlier", DateNorm: &domain.Normalized{Sort: "1960"}},
	}
	SortEvents(events)
	if events[0].ID != "evt_a" || events[1].ID != "evt_b" || events[2].ID != "evt_c" {
		t.Errorf("order = %s, %s, %s", events[0].ID, events[1].ID, events[2].ID)
	}
}

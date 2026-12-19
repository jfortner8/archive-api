package store

import (
	"context"
	"testing"

	"github.com/jfortner8/archive-api/internal/domain"
)

// TestRegionsArePrunedWithWhatTheyPointAt needs DynamoDB: spot tags survive
// a round trip, and go when their subject, file or event does.
func TestRegionsArePrunedWithWhatTheyPointAt(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	archive := domain.NewArchiveID()

	reunion := &domain.Event{ID: domain.NewEventID(), ArchiveID: archive, Type: domain.EventOther, Title: "Reunion"}
	if err := s.CreateEvent(ctx, reunion); err != nil {
		t.Fatalf("create event: %v", err)
	}

	item := newPhoto("Picnic", nil)
	item.Subjects = []domain.SubjectRef{{ID: "sub_ruth", Kind: "person", Name: "Ruth"}}
	item.EventIDs = []domain.EventID{reunion.ID}
	mustCreate(t, s, archive, item)

	var files []domain.FileID
	for _, name := range []string{"colour", "bw"} {
		got, err := s.AppendFile(ctx, archive, item.ID, domain.File{
			Role: "photo", Key: "originals/" + name + ".jpg", ContentType: "image/jpeg",
		})
		if err != nil {
			t.Fatalf("append %s: %v", name, err)
		}
		files = append(files, got.Files[len(got.Files)-1].ID)
	}

	spot := func(file domain.FileID, target domain.RegionTarget) domain.Region {
		return domain.Region{FileID: file, X: 0.5, Y: 0.5, Target: target}
	}
	patched, err := s.PatchItem(ctx, archive, item.ID, domain.ItemPatch{Regions: domain.SetTo([]domain.Region{
		spot(files[0], domain.RegionTarget{Kind: domain.RegionSubject, SubjectID: "sub_ruth"}),
		spot(files[1], domain.RegionTarget{Kind: domain.RegionEvent, EventID: reunion.ID}),
		spot(files[1], domain.RegionTarget{Kind: domain.RegionLocation, Location: &domain.Location{Label: "the lake"}}),
		spot(files[0], domain.RegionTarget{Kind: domain.RegionLocation, Location: &domain.Location{Label: "the porch"}}),
	})}, nil)
	if err != nil {
		t.Fatalf("patch regions: %v", err)
	}
	if len(patched.Regions) != 4 || patched.Regions[0].ID == "" {
		t.Fatalf("regions = %+v", patched.Regions)
	}

	reread, err := s.GetItem(ctx, archive, item.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(reread.Regions) != 4 || reread.Regions[0].ID != patched.Regions[0].ID {
		t.Fatalf("regions did not round-trip: %+v", reread.Regions)
	}

	// Untagging Ruth without mentioning regions drops her spot.
	after, err := s.PatchItem(ctx, archive, item.ID, domain.ItemPatch{Subjects: domain.SetTo([]domain.SubjectRef{})}, nil)
	if err != nil {
		t.Fatalf("untag: %v", err)
	}
	if len(after.Regions) != 3 {
		t.Fatalf("after untag: %d regions, want 3", len(after.Regions))
	}

	// Deleting the colour version drops the porch spot drawn on it.
	after, err = s.DeleteFile(ctx, archive, item.ID, files[0], nil)
	if err != nil {
		t.Fatalf("delete file: %v", err)
	}
	if len(after.Regions) != 2 {
		t.Fatalf("after file delete: %d regions, want 2", len(after.Regions))
	}

	// Deleting the event drops its spot; the lake stays.
	if err := s.DeleteEvent(ctx, archive, reunion.ID, nil); err != nil {
		t.Fatalf("delete event: %v", err)
	}
	final, err := s.GetItem(ctx, archive, item.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(final.Regions) != 1 || final.Regions[0].Target.Kind != domain.RegionLocation ||
		final.Regions[0].Target.Location.Label != "the lake" {
		t.Errorf("after event delete: %+v", final.Regions)
	}
}

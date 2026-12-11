package store

import (
	"context"
	"testing"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"

	"github.com/jfortner8/archive-api/internal/domain"
	"github.com/jfortner8/archive-api/internal/store/dynamo"
)

// putWithoutCard writes an item the way a binary from before the card map
// did: flat attributes only.
func putWithoutCard(t *testing.T, s *Store, archive domain.ArchiveID, item *domain.Item) {
	t.Helper()
	item.ArchiveID = archive
	item.Version = 1
	if err := item.Normalize(s.types); err != nil {
		t.Fatalf("normalize: %v", err)
	}
	av, err := marshalItem(item)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	// Spread the card back out flat, as the old layout stored it.
	for name, value := range av[cardAttr].(*types.AttributeValueMemberM).Value {
		av[name] = value
	}
	delete(av, cardAttr)
	if _, err := s.client.PutItem(context.Background(), &dynamodb.PutItemInput{TableName: &s.table, Item: av}); err != nil {
		t.Fatalf("put: %v", err)
	}
}

func TestSpineReadsTheWholeCardFromTheIndex(t *testing.T) {
	s := newTestStore(t)
	archive := domain.NewArchiveID()

	item := newPhoto("IMG_2041", &domain.ArchiveDate{Kind: domain.DateExact, Date: "1952"})
	item.Tags = []string{"box-3"}
	item.NeedsReview = true
	mustCreate(t, s, archive, item)

	cards, err := s.Spine(context.Background(), archive, false)
	if err != nil {
		t.Fatalf("spine: %v", err)
	}
	if len(cards) != 1 {
		t.Fatalf("got %d cards, want 1", len(cards))
	}
	got := cards[0]
	if got.ID != item.ID || got.Title != "IMG_2041" || !got.NeedsReview || got.DateNorm == nil {
		t.Errorf("card = %+v, want the full card including needsReview and the date", got)
	}
	if len(got.Tags) != 1 || got.Tags[0] != "box-3" {
		t.Errorf("tags = %v, want [box-3]", got.Tags)
	}
	if got.Version != 1 {
		t.Errorf("version = %d, want 1", got.Version)
	}
}

// An item written before the card map has only its keys in gsi2. The spine
// must still return it whole, or every old item would vanish from the
// gallery the moment the code switched indexes.
func TestSpineRecoversItemsWithoutACard(t *testing.T) {
	s := newTestStore(t)
	archive := domain.NewArchiveID()

	mustCreate(t, s, archive, newPhoto("New", &domain.ArchiveDate{Kind: domain.DateExact, Date: "1960"}))
	old := newPhoto("Old", &domain.ArchiveDate{Kind: domain.DateExact, Date: "1950"})
	old.Tags = []string{"legacy"}
	putWithoutCard(t, s, archive, old)

	cards, err := s.Spine(context.Background(), archive, true)
	if err != nil {
		t.Fatalf("spine: %v", err)
	}
	if len(cards) != 2 {
		t.Fatalf("got %d cards, want 2", len(cards))
	}
	// Ascending, so the 1950 item first - the fallback must keep its place.
	if cards[0].Title != "Old" || cards[0].ID != old.ID || len(cards[0].Tags) != 1 {
		t.Errorf("first card = %+v, want the recovered 1950 item", cards[0])
	}
	if cards[1].Title != "New" {
		t.Errorf("second card = %q, want New", cards[1].Title)
	}
}

func TestBackfillCards(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	archive := domain.NewArchiveID()

	old := newPhoto("Old", nil)
	putWithoutCard(t, s, archive, old)
	mustCreate(t, s, archive, newPhoto("Already has one", nil))

	dry, err := s.BackfillCards(ctx, true)
	if err != nil {
		t.Fatalf("dry run: %v", err)
	}
	if dry.Scanned != 1 || dry.Rewritten != 1 {
		t.Errorf("dry run = %+v, want 1 found", dry)
	}

	result, err := s.BackfillCards(ctx, false)
	if err != nil {
		t.Fatalf("backfill: %v", err)
	}
	if result.Rewritten != 1 {
		t.Errorf("backfill = %+v, want 1 rewritten", result)
	}

	got, err := s.GetItem(ctx, archive, old.ID)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	// Layout, not content: the version an ETag is built from must not move.
	if got.Version != 1 || got.Title != "Old" {
		t.Errorf("after backfill: version %d title %q, want 1 / Old", got.Version, got.Title)
	}

	again, err := s.BackfillCards(ctx, false)
	if err != nil {
		t.Fatalf("second backfill: %v", err)
	}
	if again.Scanned != 0 {
		t.Errorf("second backfill found %d items, want 0", again.Scanned)
	}
}

// The card is stored once, inside the map. Only `version` is also kept
// top-level, because the conditional writes test it there.
func TestCardFieldsAreStoredOnlyInTheMap(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	archive := domain.NewArchiveID()
	item := mustCreate(t, s, archive, newPhoto("Blue Ridge", nil))

	out, err := s.client.GetItem(ctx, &dynamodb.GetItemInput{
		TableName: &s.table,
		Key:       keyToAV(dynamo.ItemKey(archive, item.ID)),
	})
	if err != nil {
		t.Fatalf("get raw: %v", err)
	}
	for _, flat := range []string{"title", "typeId", "tags", "createdAt", "fileCount"} {
		if _, ok := out.Item[flat]; ok {
			t.Errorf("%q is stored top-level; it belongs only in the card map", flat)
		}
	}
	if _, ok := out.Item[cardAttr]; !ok {
		t.Error("no card map stored")
	}
	if _, ok := out.Item[versionAttr]; !ok {
		t.Error("no top-level version; conditional writes need it")
	}

	// And the conditional write path still works against that layout.
	if _, err := s.PatchItem(ctx, archive, item.ID, domain.ItemPatch{Title: domain.SetTo("Renamed")}, &item.Version); err != nil {
		t.Fatalf("patch with If-Match: %v", err)
	}
	got, err := s.GetItem(ctx, archive, item.ID)
	if err != nil || got.Title != "Renamed" || got.Version != 2 {
		t.Fatalf("after patch: %+v, %v", got.ItemCard, err)
	}
}

// An item written while both layouts were stored keeps its old flat fields
// until its next write. The map must win, or an edit made since would read
// back as the stale value.
func TestTheCardMapWinsOverStaleFlatFields(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	archive := domain.NewArchiveID()
	item := mustCreate(t, s, archive, newPhoto("Current", nil))

	key := keyToAV(dynamo.ItemKey(archive, item.ID))
	if _, err := s.client.UpdateItem(ctx, &dynamodb.UpdateItemInput{
		TableName:                 &s.table,
		Key:                       key,
		UpdateExpression:          strPtr("SET title = :stale"),
		ExpressionAttributeValues: map[string]types.AttributeValue{":stale": &types.AttributeValueMemberS{Value: "Stale"}},
	}); err != nil {
		t.Fatalf("plant stale field: %v", err)
	}

	got, err := s.GetItem(ctx, archive, item.ID)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if got.Title != "Current" {
		t.Errorf("title = %q, want the card map's %q", got.Title, "Current")
	}
}

func strPtr(s string) *string { return &s }

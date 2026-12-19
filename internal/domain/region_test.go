package domain

import (
	"strings"
	"testing"

	"github.com/jfortner8/archive-api/internal/domain/itemtypes"
)

// spotItem is a photo with two image versions and a voice memo, tagged with
// one person, one tag and one event - everything a spot can point at.
func spotItem() Item {
	return Item{
		ItemCard: ItemCard{
			TypeID: "photo", Title: "Picnic",
			Tags:     []string{"picnic"},
			Subjects: []SubjectRef{{ID: "sub_ruth", Kind: "person", Name: "Ruth"}},
			EventIDs: []EventID{"evt_reunion"},
		},
		Files: []File{
			{ID: "fil_colour", Role: "photo", ContentType: "image/jpeg"},
			{ID: "fil_bw", Role: "photo", ContentType: "image/png"},
			{ID: "fil_memo", Role: "voice-memo", ContentType: "audio/mp4"},
		},
	}
}

func subjectSpot(file FileID, subject SubjectID) Region {
	return Region{FileID: file, X: 0.5, Y: 0.5, Target: RegionTarget{Kind: RegionSubject, SubjectID: subject}}
}

func TestValidateRegions(t *testing.T) {
	lat, lon := 35.6, -82.5

	cases := []struct {
		name   string
		region Region
		field  string // "" means valid
		code   string
	}{
		{name: "subject dot", region: subjectSpot("fil_colour", "sub_ruth")},
		{name: "box on another version", region: Region{
			FileID: "fil_bw", X: 0.5, Y: 0.5, W: 1, H: 1,
			Target: RegionTarget{Kind: RegionTag, Tag: "picnic"},
		}},
		{name: "box against the edges", region: Region{
			FileID: "fil_colour", X: 0.1, Y: 0.9, W: 0.2, H: 0.2,
			Target: RegionTarget{Kind: RegionEvent, EventID: "evt_reunion"},
		}},
		{name: "location with a point", region: Region{
			FileID: "fil_colour", X: 0, Y: 1,
			Target: RegionTarget{Kind: RegionLocation, Location: &Location{Label: "Mount Pisgah", Lat: &lat, Lon: &lon}},
		}},
		{name: "location label only", region: Region{
			FileID: "fil_colour", X: 1, Y: 0,
			Target: RegionTarget{Kind: RegionLocation, Location: &Location{Label: "the old house"}},
		}},

		{name: "no file", region: subjectSpot("", "sub_ruth"), field: "regions[0].fileId", code: "required"},
		{name: "file not on the item", region: subjectSpot("fil_gone", "sub_ruth"), field: "regions[0].fileId", code: "unknown_file"},
		{name: "not an image", region: subjectSpot("fil_memo", "sub_ruth"), field: "regions[0].fileId", code: "not_an_image"},

		{name: "x below 0", region: Region{FileID: "fil_colour", X: -0.01, Y: 0.5, Target: RegionTarget{Kind: RegionTag, Tag: "picnic"}},
			field: "regions[0].x", code: "out_of_range"},
		{name: "y above 1", region: Region{FileID: "fil_colour", X: 0.5, Y: 1.2, Target: RegionTarget{Kind: RegionTag, Tag: "picnic"}},
			field: "regions[0].y", code: "out_of_range"},
		{name: "width without height", region: Region{FileID: "fil_colour", X: 0.5, Y: 0.5, W: 0.2, Target: RegionTarget{Kind: RegionTag, Tag: "picnic"}},
			field: "regions[0].h", code: "out_of_range"},
		{name: "negative width", region: Region{FileID: "fil_colour", X: 0.5, Y: 0.5, W: -0.2, H: 0.2, Target: RegionTarget{Kind: RegionTag, Tag: "picnic"}},
			field: "regions[0].w", code: "out_of_range"},
		{name: "box off the right edge", region: Region{FileID: "fil_colour", X: 0.95, Y: 0.5, W: 0.2, H: 0.2, Target: RegionTarget{Kind: RegionTag, Tag: "picnic"}},
			field: "regions[0]", code: "out_of_bounds"},
		{name: "box off the top", region: Region{FileID: "fil_colour", X: 0.5, Y: 0.05, W: 0.2, H: 0.2, Target: RegionTarget{Kind: RegionTag, Tag: "picnic"}},
			field: "regions[0]", code: "out_of_bounds"},

		{name: "unknown kind", region: Region{FileID: "fil_colour", X: 0.5, Y: 0.5, Target: RegionTarget{Kind: "place"}},
			field: "regions[0].target.kind", code: "invalid"},
		{name: "subject missing its id", region: Region{FileID: "fil_colour", X: 0.5, Y: 0.5, Target: RegionTarget{Kind: RegionSubject}},
			field: "regions[0].target.subjectId", code: "required"},
		{name: "subject not on the item", region: subjectSpot("fil_colour", "sub_stranger"),
			field: "regions[0].target.subjectId", code: "not_on_item"},
		{name: "tag not on the item", region: Region{FileID: "fil_colour", X: 0.5, Y: 0.5, Target: RegionTarget{Kind: RegionTag, Tag: "Picnic"}},
			field: "regions[0].target.tag", code: "not_on_item"},
		{name: "event not on the item", region: Region{FileID: "fil_colour", X: 0.5, Y: 0.5, Target: RegionTarget{Kind: RegionEvent, EventID: "evt_other"}},
			field: "regions[0].target.eventId", code: "not_on_item"},
		{name: "two targets", region: Region{FileID: "fil_colour", X: 0.5, Y: 0.5, Target: RegionTarget{Kind: RegionSubject, SubjectID: "sub_ruth", Tag: "picnic"}},
			field: "regions[0].target.tag", code: "unexpected"},
		{name: "location missing", region: Region{FileID: "fil_colour", X: 0.5, Y: 0.5, Target: RegionTarget{Kind: RegionLocation}},
			field: "regions[0].target.location", code: "required"},
		{name: "location without a label", region: Region{FileID: "fil_colour", X: 0.5, Y: 0.5, Target: RegionTarget{Kind: RegionLocation, Location: &Location{Lat: &lat, Lon: &lon}}},
			field: "regions[0].target.location", code: "invalid"},
		{name: "location with half a point", region: Region{FileID: "fil_colour", X: 0.5, Y: 0.5, Target: RegionTarget{Kind: RegionLocation, Location: &Location{Label: "x", Lat: &lat}}},
			field: "regions[0].target.location", code: "invalid"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			item := spotItem()
			item.Regions = []Region{tc.region}
			err := item.Validate(itemtypes.Default)

			if tc.field == "" {
				if err != nil {
					t.Fatalf("valid spot refused: %v", err)
				}
				return
			}
			errs, ok := err.(ValidationErrors)
			if !ok {
				t.Fatalf("want validation errors, got %v", err)
			}
			for _, e := range errs {
				if e.Field == tc.field && e.Code == tc.code {
					return
				}
			}
			t.Errorf("want %s/%s, got %v", tc.field, tc.code, errs)
		})
	}
}

func TestRegionLimitAndDuplicateIDs(t *testing.T) {
	item := spotItem()
	for i := 0; i < MaxRegions; i++ {
		item.Regions = append(item.Regions, subjectSpot("fil_colour", "sub_ruth"))
	}
	if err := item.Validate(itemtypes.Default); err != nil {
		t.Fatalf("%d spots refused: %v", MaxRegions, err)
	}

	item.Regions = append(item.Regions, subjectSpot("fil_colour", "sub_ruth"))
	if !hasError(item.Validate(itemtypes.Default), "regions", "too_many") {
		t.Errorf("%d spots accepted", MaxRegions+1)
	}

	item = spotItem()
	a, b := subjectSpot("fil_colour", "sub_ruth"), subjectSpot("fil_bw", "sub_ruth")
	a.ID, b.ID = "rgn_1", "rgn_1"
	item.Regions = []Region{a, b}
	if !hasError(item.Validate(itemtypes.Default), "regions[1].id", "duplicate") {
		t.Error("a duplicate region id was accepted")
	}
}

func hasError(err error, field, code string) bool {
	errs, _ := err.(ValidationErrors)
	for _, e := range errs {
		if e.Field == field && e.Code == code {
			return true
		}
	}
	return false
}

func TestNormalizeAssignsRegionIDs(t *testing.T) {
	item := spotItem()
	kept := subjectSpot("fil_colour", "sub_ruth")
	kept.ID = "rgn_existing"
	lat, lon := 35.6, -82.5
	item.Regions = []Region{kept, {
		FileID: "fil_bw", X: 0.2, Y: 0.2,
		Target: RegionTarget{Kind: RegionLocation, Location: &Location{Label: "x", Lat: &lat, Lon: &lon}},
	}}

	if err := item.Normalize(itemtypes.Default); err != nil {
		t.Fatal(err)
	}
	if item.Regions[0].ID != "rgn_existing" {
		t.Errorf("an existing id was replaced: %q", item.Regions[0].ID)
	}
	if !strings.HasPrefix(string(item.Regions[1].ID), "rgn_") {
		t.Errorf("assigned id = %q, want an rgn_ id", item.Regions[1].ID)
	}
	if item.Regions[1].Target.Location.RadiusMeters == 0 {
		t.Error("a spot's location did not get its derived radius")
	}

	item.Regions = []Region{}
	_ = item.Normalize(itemtypes.Default)
	if item.Regions != nil {
		t.Error("an empty region list should normalize to nil, so it is omitted")
	}
}

func TestPatchPrunesRegionsWhenAbsent(t *testing.T) {
	base := func() Item {
		item := spotItem()
		item.Regions = []Region{
			{ID: "rgn_ruth", FileID: "fil_colour", X: 0.1, Y: 0.1, Target: RegionTarget{Kind: RegionSubject, SubjectID: "sub_ruth"}},
			{ID: "rgn_tag", FileID: "fil_colour", X: 0.2, Y: 0.2, Target: RegionTarget{Kind: RegionTag, Tag: "picnic"}},
			{ID: "rgn_event", FileID: "fil_bw", X: 0.3, Y: 0.3, Target: RegionTarget{Kind: RegionEvent, EventID: "evt_reunion"}},
			{ID: "rgn_place", FileID: "fil_bw", X: 0.4, Y: 0.4, Target: RegionTarget{Kind: RegionLocation, Location: &Location{Label: "the lake"}}},
		}
		return item
	}
	ids := func(item Item) []string {
		var out []string
		for _, r := range item.Regions {
			out = append(out, string(r.ID))
		}
		return out
	}

	t.Run("untagging a subject drops their spot", func(t *testing.T) {
		item := base()
		ItemPatch{Subjects: SetTo([]SubjectRef{})}.Apply(&item)
		if got := strings.Join(ids(item), ","); got != "rgn_tag,rgn_event,rgn_place" {
			t.Errorf("regions = %s", got)
		}
	})

	t.Run("dropping a tag and an event drops theirs", func(t *testing.T) {
		item := base()
		ItemPatch{Tags: SetTo([]string{"other"}), EventIDs: Clear[[]EventID]()}.Apply(&item)
		if got := strings.Join(ids(item), ","); got != "rgn_ruth,rgn_place" {
			t.Errorf("regions = %s", got)
		}
	})

	t.Run("an unrelated patch keeps everything", func(t *testing.T) {
		item := base()
		ItemPatch{Title: SetTo("Renamed")}.Apply(&item)
		if len(item.Regions) != 4 {
			t.Errorf("regions = %v", ids(item))
		}
	})

	t.Run("a patch with regions replaces them", func(t *testing.T) {
		item := base()
		ItemPatch{
			Subjects: SetTo([]SubjectRef{}),
			Regions:  SetTo([]Region{subjectSpot("fil_colour", "sub_ruth")}),
		}.Apply(&item)
		// Not pruned: an explicit list is validated instead, so the client
		// learns its spot points at someone no longer tagged.
		if len(item.Regions) != 1 {
			t.Fatalf("regions = %v", ids(item))
		}
		if !hasError(item.Validate(itemtypes.Default), "regions[0].target.subjectId", "not_on_item") {
			t.Error("an explicit spot on an untagged subject was accepted")
		}
	})

	t.Run("null clears them", func(t *testing.T) {
		item := base()
		ItemPatch{Regions: Clear[[]Region]()}.Apply(&item)
		if item.Regions != nil {
			t.Errorf("regions = %v", ids(item))
		}
	})
}

func TestPruneRegionsDropsSpotsOnMissingFiles(t *testing.T) {
	item := spotItem()
	item.Regions = []Region{subjectSpot("fil_colour", "sub_ruth"), subjectSpot("fil_bw", "sub_ruth")}

	item.Files = item.Files[1:] // the colour version is deleted
	item.PruneRegions()
	if len(item.Regions) != 1 || item.Regions[0].FileID != "fil_bw" {
		t.Errorf("regions = %+v", item.Regions)
	}

	item.Files = nil
	item.PruneRegions()
	if item.Regions != nil {
		t.Errorf("regions = %+v, want none", item.Regions)
	}
}

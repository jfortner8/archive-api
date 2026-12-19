package httpapi

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/jfortner8/archive-api/internal/domain"
	"github.com/jfortner8/archive-api/internal/httpapi/gen"
)

// seedSpotPhoto is a photo with two versions, tagged with one person and
// one event, ready for spot tags.
func seedSpotPhoto(data *fakeStore) domain.Item {
	return data.seedItem(testArchive, domain.Item{
		ItemCard: domain.ItemCard{
			TypeID: "photo", TypeVersion: 1, Title: "Picnic",
			Tags:     []string{"picnic"},
			Subjects: []domain.SubjectRef{{ID: "sub_ruth", Kind: "person", Name: "Ruth"}},
			EventIDs: []domain.EventID{"evt_reunion"},
		},
		Files: []domain.File{
			{ID: "fil_colour", Role: "photo", Key: "originals/colour.jpg", ContentType: "image/jpeg", Status: domain.FileStatusReady},
			{ID: "fil_bw", Role: "photo", Key: "originals/bw.jpg", ContentType: "image/jpeg", Status: domain.FileStatusReady},
		},
	})
}

func TestRegionsRoundTrip(t *testing.T) {
	s, data := newTestServer(t)
	item := seedSpotPhoto(data)

	rec := do(t, s, "PATCH", itemPath(string(item.ID)), requestOpts{
		token: ownerToken,
		body: map[string]any{
			"regions": []map[string]any{
				{"fileId": "fil_colour", "x": 0.42, "y": 0.31,
					"target": map[string]any{"kind": "subject", "subjectId": "sub_ruth"}},
				{"fileId": "fil_bw", "x": 0.5, "y": 0.5, "w": 0.2, "h": 0.4,
					"target": map[string]any{"kind": "event", "eventId": "evt_reunion"}},
				{"fileId": "fil_colour", "x": 0.9, "y": 0.1,
					"target": map[string]any{"kind": "location", "location": map[string]any{"label": "Mount Pisgah", "lat": 35.4, "lon": -82.7}}},
			},
		},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	patched := decode[gen.Item](t, rec)
	if patched.Regions == nil || len(*patched.Regions) != 3 {
		t.Fatalf("regions = %v", patched.Regions)
	}
	regions := *patched.Regions
	for _, r := range regions {
		if r.Id == nil || !strings.HasPrefix(*r.Id, "rgn_") {
			t.Errorf("region has no server-assigned id: %+v", r)
		}
	}
	if regions[0].W != nil || regions[0].H != nil {
		t.Error("a dot came back with a size")
	}
	if regions[1].W == nil || *regions[1].W != 0.2 || *regions[1].H != 0.4 {
		t.Errorf("box size = %v x %v", regions[1].W, regions[1].H)
	}
	if loc := regions[2].Target.Location; loc == nil || loc.Label != "Mount Pisgah" || loc.RadiusMeters == nil {
		t.Errorf("location target = %+v", loc)
	}

	// GET serves the same, ids included, so a client can send them back.
	got := decode[gen.Item](t, do(t, s, "GET", itemPath(string(item.ID)), requestOpts{token: ownerToken}))
	if got.Regions == nil || len(*got.Regions) != 3 || *(*got.Regions)[0].Id != *regions[0].Id {
		t.Fatalf("GET regions = %v", got.Regions)
	}

	// Sending the list back with an id keeps that id.
	keep := do(t, s, "PATCH", itemPath(string(item.ID)), requestOpts{
		token: ownerToken,
		body: map[string]any{"regions": []map[string]any{
			{"id": *regions[0].Id, "fileId": "fil_colour", "x": 0.4, "y": 0.3,
				"target": map[string]any{"kind": "subject", "subjectId": "sub_ruth"}},
		}},
	})
	kept := decode[gen.Item](t, keep)
	if kept.Regions == nil || len(*kept.Regions) != 1 || *(*kept.Regions)[0].Id != *regions[0].Id {
		t.Fatalf("after replace: %v", kept.Regions)
	}

	// The card the gallery lists carries no regions: gsi2 is unchanged.
	list := do(t, s, "GET", itemsPath(), requestOpts{token: ownerToken})
	if strings.Contains(list.Body.String(), "regions") {
		t.Error("regions leaked onto the item card")
	}

	// null clears them, and an item with none omits the field.
	cleared := do(t, s, "PATCH", itemPath(string(item.ID)), requestOpts{
		token: ownerToken, body: map[string]any{"regions": nil},
	})
	if cleared.Code != http.StatusOK || strings.Contains(cleared.Body.String(), `"regions"`) {
		t.Errorf("after null: status = %d, body = %s", cleared.Code, cleared.Body.String())
	}
}

func TestRegionsAreValidated(t *testing.T) {
	s, data := newTestServer(t)
	item := seedSpotPhoto(data)

	rec := do(t, s, "PATCH", itemPath(string(item.ID)), requestOpts{
		token: ownerToken,
		body: map[string]any{"regions": []map[string]any{
			{"fileId": "fil_colour", "x": 0.5, "y": 0.5,
				"target": map[string]any{"kind": "subject", "subjectId": "sub_ruth"}},
			{"fileId": "fil_colour", "x": 0.5, "y": 0.5,
				"target": map[string]any{"kind": "subject", "subjectId": "sub_stranger"}},
		}},
	})
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	body := decode[gen.Error](t, rec)
	if body.Error.Details == nil || len(*body.Error.Details) != 1 {
		t.Fatalf("details = %+v", body.Error.Details)
	}
	if d := (*body.Error.Details)[0]; d.Field != "regions[1].target.subjectId" || d.Code != "not_on_item" {
		t.Errorf("detail = %+v", d)
	}

	// Adding the subject in the same PATCH is how a client tags someone new.
	ok := do(t, s, "PATCH", itemPath(string(item.ID)), requestOpts{
		token: ownerToken,
		body: map[string]any{
			"subjects": []map[string]any{
				{"id": "sub_ruth", "kind": "person", "name": "Ruth"},
				{"id": "sub_stranger", "kind": "person", "name": "Walt"},
			},
			"regions": []map[string]any{
				{"fileId": "fil_colour", "x": 0.5, "y": 0.5,
					"target": map[string]any{"kind": "subject", "subjectId": "sub_stranger"}},
			},
		},
	})
	if ok.Code != http.StatusOK {
		t.Errorf("subject and spot together: status = %d, body = %s", ok.Code, ok.Body.String())
	}

	// A body that does not even decode is a 400, like any other field.
	bad := do(t, s, "PATCH", itemPath(string(item.ID)), requestOpts{
		token: ownerToken, body: map[string]any{"regions": "nope"},
	})
	if bad.Code != http.StatusBadRequest {
		t.Errorf("malformed regions: status = %d", bad.Code)
	}

	// Regions are not accepted on create: they need file ids.
	create := do(t, s, "POST", itemsPath(), requestOpts{
		token: ownerToken,
		body:  map[string]any{"typeId": "photo", "title": "x", "regions": []any{}},
	})
	if create.Code != http.StatusBadRequest {
		t.Errorf("regions on create: status = %d", create.Code)
	}
}

// spottedPhoto seeds a photo already carrying spots on both versions.
func spottedPhoto(data *fakeStore) domain.Item {
	item := seedSpotPhoto(data)
	item.Regions = []domain.Region{
		{ID: "rgn_ruth", FileID: "fil_colour", X: 0.1, Y: 0.1, Target: domain.RegionTarget{Kind: domain.RegionSubject, SubjectID: "sub_ruth"}},
		{ID: "rgn_picnic", FileID: "fil_colour", X: 0.2, Y: 0.2, Target: domain.RegionTarget{Kind: domain.RegionTag, Tag: "picnic"}},
		{ID: "rgn_reunion", FileID: "fil_bw", X: 0.3, Y: 0.3, Target: domain.RegionTarget{Kind: domain.RegionEvent, EventID: "evt_reunion"}},
	}
	data.mu.Lock()
	data.items[testArchive][item.ID] = item
	data.mu.Unlock()
	return item
}

func regionIDs(item gen.Item) string {
	if item.Regions == nil {
		return ""
	}
	var ids []string
	for _, r := range *item.Regions {
		ids = append(ids, *r.Id)
	}
	return strings.Join(ids, ",")
}

func TestPatchWithoutRegionsPrunesThem(t *testing.T) {
	s, data := newTestServer(t)
	item := spottedPhoto(data)

	// An edit form that has never heard of spots removes Ruth's chip.
	rec := do(t, s, "PATCH", itemPath(string(item.ID)), requestOpts{
		token: ownerToken, body: map[string]any{"subjects": []any{}},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if got := regionIDs(decode[gen.Item](t, rec)); got != "rgn_picnic,rgn_reunion" {
		t.Errorf("regions = %q, want Ruth's spot gone", got)
	}
}

func TestDeletingAFileDropsItsRegions(t *testing.T) {
	s, data := newTestServer(t)
	item := spottedPhoto(data)

	rec := do(t, s, "DELETE", fmt.Sprintf("%s/files/fil_colour", itemPath(string(item.ID))), requestOpts{token: ownerToken})
	if rec.Code != http.StatusOK && rec.Code != http.StatusNoContent {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	got := decode[gen.Item](t, do(t, s, "GET", itemPath(string(item.ID)), requestOpts{token: ownerToken}))
	if ids := regionIDs(got); ids != "rgn_reunion" {
		t.Errorf("regions = %q, want only the black-and-white version's", ids)
	}
}

func TestDeletingAnEventDropsItsRegions(t *testing.T) {
	s, data := newTestServer(t)
	item := spottedPhoto(data)

	data.mu.Lock()
	data.events[testArchive] = map[domain.EventID]domain.Event{
		"evt_reunion": {ID: "evt_reunion", ArchiveID: testArchive, Type: domain.EventOther, Title: "Reunion", Version: 1},
	}
	data.mu.Unlock()

	rec := do(t, s, "DELETE", eventsPath()+"/evt_reunion", requestOpts{token: ownerToken})
	if rec.Code != http.StatusNoContent {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	got := decode[gen.Item](t, do(t, s, "GET", itemPath(string(item.ID)), requestOpts{token: ownerToken}))
	if ids := regionIDs(got); ids != "rgn_ruth,rgn_picnic" {
		t.Errorf("regions = %q, want the event's spot gone", ids)
	}
}

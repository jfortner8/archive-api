package httpapi

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/jfortner8/archive-api/internal/httpapi/gen"
)

func eventsPath() string { return fmt.Sprintf("/v1/archives/%s/events", testArchive) }

// TestEventLifecycle: create, read with an ETag, patch under If-Match, link
// from an item, filter items by it, and delete it - which unlinks the item.
func TestEventLifecycle(t *testing.T) {
	s, _ := newTestServer(t)

	createdRec := do(t, s, "POST", eventsPath(), requestOpts{
		token: ownerToken,
		body: map[string]any{
			"type": "marriage", "title": "Hale wedding",
			"date":       map[string]any{"kind": "exact", "date": "1962-06-02"},
			"location":   map[string]any{"label": "Knoxville, TN"},
			"subjectIds": []string{"sub_mimi", "sub_ray", "sub_mimi"},
		},
	})
	if createdRec.Code != http.StatusCreated {
		t.Fatalf("create = %d: %s", createdRec.Code, createdRec.Body)
	}
	if createdRec.Header().Get("ETag") == "" {
		t.Error("create carried no ETag")
	}
	created := decode[gen.Event](t, createdRec)
	if created.DateNormalized == nil || len(created.SubjectIds) != 2 {
		t.Errorf("created = %+v", created)
	}

	path := eventsPath() + "/" + created.Id
	got := do(t, s, "GET", path, requestOpts{token: ownerToken})
	etag := got.Header().Get("ETag")
	if got.Code != http.StatusOK || etag == "" {
		t.Fatalf("get = %d, etag %q", got.Code, etag)
	}

	patched := do(t, s, "PATCH", path, requestOpts{
		token: ownerToken, ifMatch: etag,
		body: map[string]any{"title": "Hale-Ross wedding", "location": nil, "notes": "Rained."},
	})
	if patched.Code != http.StatusOK {
		t.Fatalf("patch = %d: %s", patched.Code, patched.Body)
	}
	if ev := decode[gen.Event](t, patched); ev.Title != "Hale-Ross wedding" || ev.Location != nil || ev.Notes == nil {
		t.Errorf("patched = %+v", ev)
	}
	if stale := do(t, s, "PATCH", path, requestOpts{
		token: ownerToken, ifMatch: etag, body: map[string]any{"notes": "x"},
	}); stale.Code != http.StatusPreconditionFailed {
		t.Errorf("stale If-Match = %d, want 412", stale.Code)
	}
	if bad := do(t, s, "PATCH", path, requestOpts{
		token: ownerToken, body: map[string]any{"title": nil},
	}); bad.Code != http.StatusBadRequest {
		t.Errorf("clearing the title = %d, want 400", bad.Code)
	}
	if bad := do(t, s, "PATCH", path, requestOpts{
		token: ownerToken, body: map[string]any{"type": "picnic"},
	}); bad.Code != http.StatusUnprocessableEntity {
		t.Errorf("unknown type = %d, want 422", bad.Code)
	}

	item := decode[gen.Item](t, do(t, s, "POST", itemsPath(), requestOpts{
		token: ownerToken,
		body:  map[string]any{"typeId": "photo", "title": "Cutting the cake", "eventIds": []string{created.Id}},
	}))
	if item.EventIds == nil || (*item.EventIds)[0] != created.Id {
		t.Fatalf("item eventIds = %v", item.EventIds)
	}
	_ = decode[gen.Item](t, do(t, s, "POST", itemsPath(), requestOpts{
		token: ownerToken, body: map[string]any{"typeId": "photo", "title": "Unrelated"},
	}))

	index := decode[struct {
		Data []gen.ItemCard `json:"data"`
	}](t, do(t, s, "GET", itemsPath()+"/index?eventId="+created.Id, requestOpts{token: ownerToken}))
	if len(index.Data) != 1 || index.Data[0].Id != item.Id {
		t.Errorf("eventId filter returned %d cards", len(index.Data))
	}

	list := decode[struct {
		Data []gen.Event `json:"data"`
	}](t, do(t, s, "GET", eventsPath(), requestOpts{token: ownerToken}))
	if len(list.Data) != 1 {
		t.Errorf("list = %d events", len(list.Data))
	}

	if del := do(t, s, "DELETE", path, requestOpts{token: ownerToken}); del.Code != http.StatusNoContent {
		t.Fatalf("delete = %d", del.Code)
	}
	if gone := do(t, s, "GET", path, requestOpts{token: ownerToken}); gone.Code != http.StatusNotFound {
		t.Errorf("get after delete = %d", gone.Code)
	}
	after := decode[gen.Item](t, do(t, s, "GET", itemPath(item.Id), requestOpts{token: ownerToken}))
	if after.EventIds != nil {
		t.Errorf("item still links the deleted event: %v", *after.EventIds)
	}
}

func TestEventsAreScopedAndPatchable(t *testing.T) {
	s, _ := newTestServer(t)

	if rec := do(t, s, "POST", eventsPath(), requestOpts{
		token: viewerToken, body: map[string]any{"type": "other", "title": "x"},
	}); rec.Code != http.StatusForbidden {
		t.Errorf("viewer create = %d, want 403", rec.Code)
	}
	created := decode[gen.Event](t, do(t, s, "POST", eventsPath(), requestOpts{
		token: ownerToken, body: map[string]any{"type": "other", "title": "x"},
	}))
	other := fmt.Sprintf("/v1/archives/%s/events/%s", otherArchive, created.Id)
	if rec := do(t, s, "GET", other, requestOpts{token: strangerToken}); rec.Code != http.StatusNotFound {
		t.Errorf("another archive read the event: %d", rec.Code)
	}
	if rec := do(t, s, "PATCH", eventsPath()+"/"+created.Id, requestOpts{
		token: ownerToken, body: map[string]any{"colour": "red"},
	}); rec.Code != http.StatusBadRequest {
		t.Errorf("unknown patch field = %d, want 400", rec.Code)
	}
	cleared := decode[gen.Item](t, do(t, s, "POST", itemsPath(), requestOpts{
		token: ownerToken, body: map[string]any{"typeId": "photo", "title": "y", "eventIds": []string{created.Id}},
	}))
	unlinked := decode[gen.Item](t, do(t, s, "PATCH", itemPath(cleared.Id), requestOpts{
		token: ownerToken, body: map[string]any{"eventIds": nil},
	}))
	if unlinked.EventIds != nil {
		t.Errorf("eventIds after null = %v", *unlinked.EventIds)
	}
}

// TestPartnerDetailsAreReplacedByPut: posting an edge again replaces its
// dates, notes and partner details, so the client edits by re-sending.
func TestPartnerDetailsAreReplacedByPut(t *testing.T) {
	s, data := newTestServer(t)
	mimi := data.seedSubject(testArchive, "person", "Mimi")
	ray := data.seedSubject(testArchive, "person", "Ray")
	rels := fmt.Sprintf("/v1/archives/%s/relationships", testArchive)

	first := decode[gen.Relationship](t, do(t, s, "POST", rels, requestOpts{
		token: ownerToken,
		body: map[string]any{
			"type": "partner", "fromSubjectId": mimi.ID, "toSubjectId": ray.ID,
			"start": map[string]any{"kind": "exact", "date": "1962-06-02"},
			"partnerType": "married", "eventId": "evt_w", "notes": "first",
		},
	}))
	if first.PartnerType == nil || *first.PartnerType != gen.PartnerTypeMarried || first.EventId == nil {
		t.Fatalf("first = %+v", first)
	}

	second := decode[gen.Relationship](t, do(t, s, "POST", rels, requestOpts{
		token: ownerToken,
		body: map[string]any{
			"type": "partner", "fromSubjectId": mimi.ID, "toSubjectId": ray.ID,
			"start":       map[string]any{"kind": "exact", "date": "1962-06-02"},
			"end":         map[string]any{"kind": "circa", "date": "1975"},
			"partnerType": "married", "endReason": "divorced",
		},
	}))
	if second.EndReason == nil || *second.EndReason != gen.Divorced || second.End == nil {
		t.Errorf("second = %+v", second)
	}
	if second.EventId != nil || second.Notes != nil {
		t.Errorf("re-sending without eventId and notes left them: %+v", second)
	}

	list := decode[struct {
		Data []gen.Relationship `json:"data"`
	}](t, do(t, s, "GET", rels, requestOpts{token: ownerToken}))
	if len(list.Data) != 1 {
		t.Errorf("PUT created %d edges, want 1", len(list.Data))
	}

	if rec := do(t, s, "POST", rels, requestOpts{
		token: ownerToken,
		body:  map[string]any{"type": "parent", "fromSubjectId": mimi.ID, "toSubjectId": ray.ID, "endReason": "widowed"},
	}); rec.Code != http.StatusUnprocessableEntity {
		t.Errorf("endReason on a parent edge = %d, want 422", rec.Code)
	}
	if rec := do(t, s, "POST", rels, requestOpts{
		token: ownerToken,
		body:  map[string]any{"type": "partner", "fromSubjectId": mimi.ID, "toSubjectId": ray.ID, "endReason": "moved"},
	}); rec.Code != http.StatusBadRequest && rec.Code != http.StatusUnprocessableEntity {
		t.Errorf("unknown endReason = %d, want 400 or 422", rec.Code)
	}
}

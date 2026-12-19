package httpapi

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/jfortner8/archive-api/internal/domain"
	"github.com/jfortner8/archive-api/internal/httpapi/gen"
)

func familiesPath() string { return fmt.Sprintf("/v1/archives/%s/families", testArchive) }

func familyNamePath(subject domain.SubjectID) string {
	return fmt.Sprintf("%s/%s/name", familiesPath(), subject)
}

func listFamilies(t *testing.T, s *Server) []gen.Family {
	t.Helper()
	rec := do(t, s, "GET", familiesPath(), requestOpts{token: viewerToken})
	if rec.Code != http.StatusOK {
		t.Fatalf("list families = %d: %s", rec.Code, rec.Body)
	}
	return decode[struct {
		Data []gen.Family `json:"data"`
	}](t, rec).Data
}

func familyContaining(t *testing.T, families []gen.Family, id domain.SubjectID) gen.Family {
	t.Helper()
	for _, f := range families {
		for _, m := range f.MemberIds {
			if m == string(id) {
				return f
			}
		}
	}
	t.Fatalf("no family contains %s", id)
	return gen.Family{}
}

func link(t *testing.T, s *Server, relType string, from, to domain.SubjectID) string {
	t.Helper()
	rec := do(t, s, "POST", fmt.Sprintf("/v1/archives/%s/relationships", testArchive), requestOpts{
		token: ownerToken,
		body:  map[string]any{"type": relType, "fromSubjectId": from, "toSubjectId": to},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("link %s %s->%s = %d: %s", relType, from, to, rec.Code, rec.Body)
	}
	return decode[gen.Relationship](t, rec).Id
}

func nameFamily(t *testing.T, s *Server, subject domain.SubjectID, name string) gen.Family {
	t.Helper()
	rec := do(t, s, "PUT", familyNamePath(subject), requestOpts{token: ownerToken, body: map[string]any{"name": name}})
	if rec.Code != http.StatusOK {
		t.Fatalf("name family = %d: %s", rec.Code, rec.Body)
	}
	return decode[gen.Family](t, rec)
}

// TestFamiliesAreConnectedComponents: two parents and a child with a dog are
// one family, a loner is a family of one, and nothing is named.
func TestFamiliesAreConnectedComponents(t *testing.T) {
	s, data := newTestServer(t)
	walter := data.seedSubject(testArchive, "person", "Walter")
	june := data.seedSubject(testArchive, "person", "June")
	kid := data.seedSubject(testArchive, "person", "Kid")
	rex := data.seedSubject(testArchive, "pet", "Rex")
	loner := data.seedSubject(testArchive, "person", "Loner")
	data.seedSubject(otherArchive, "person", "Elsewhere")

	link(t, s, "partner", walter.ID, june.ID)
	link(t, s, "parent", walter.ID, kid.ID)
	link(t, s, "owner", kid.ID, rex.ID)

	families := listFamilies(t, s)
	if len(families) != 2 {
		t.Fatalf("got %d families, want 2: %+v", len(families), families)
	}
	big := familyContaining(t, families, june.ID)
	if len(big.MemberIds) != 4 {
		t.Errorf("family = %v, want Walter, June, Kid and Rex", big.MemberIds)
	}
	if big.Name != nil || big.NameId != nil || big.OtherNames != nil {
		t.Errorf("an unnamed family reports a name: %+v", big)
	}
	small := familyContaining(t, families, loner.ID)
	if small.Id != string(loner.ID) || len(small.MemberIds) != 1 {
		t.Errorf("loner's family = %+v", small)
	}

	if bad := do(t, s, "GET", familiesPath()+"?size=2", requestOpts{token: ownerToken}); bad.Code != http.StatusBadRequest {
		t.Errorf("unknown query parameter = %d, want 400", bad.Code)
	}
}

// TestFamilyNameLifecycle: name, rename in place, unname, and the error
// cases.
func TestFamilyNameLifecycle(t *testing.T) {
	s, data := newTestServer(t)
	a := data.seedSubject(testArchive, "person", "A")
	b := data.seedSubject(testArchive, "person", "B")
	link(t, s, "parent", a.ID, b.ID)

	named := nameFamily(t, s, b.ID, "  Hale family ")
	if named.Name == nil || *named.Name != "Hale family" || named.Id != string(b.ID) || named.NameId == nil {
		t.Fatalf("named = %+v; want Hale family, anchored on B", named)
	}

	// Renaming through another member keeps the same record and anchor.
	renamed := nameFamily(t, s, a.ID, "Hales")
	if *renamed.NameId != *named.NameId || renamed.Id != string(b.ID) {
		t.Errorf("rename moved the name: %+v, was %+v", renamed, named)
	}
	if got := familyContaining(t, listFamilies(t, s), a.ID); got.Name == nil || *got.Name != "Hales" {
		t.Errorf("listed after rename = %+v", got)
	}

	for _, bad := range []string{"", "   ", strings.Repeat("x", 201)} {
		rec := do(t, s, "PUT", familyNamePath(a.ID), requestOpts{token: ownerToken, body: map[string]any{"name": bad}})
		if rec.Code != http.StatusUnprocessableEntity {
			t.Errorf("name %.12q = %d, want 422", bad, rec.Code)
		}
	}
	if rec := do(t, s, "PUT", familyNamePath(a.ID), requestOpts{
		token: ownerToken, body: map[string]any{"name": "X", "anchor": "sub_x"},
	}); rec.Code != http.StatusBadRequest {
		t.Errorf("unknown field = %d, want 400", rec.Code)
	}
	if rec := do(t, s, "PUT", familyNamePath("sub_missing"), requestOpts{
		token: ownerToken, body: map[string]any{"name": "X"},
	}); rec.Code != http.StatusNotFound {
		t.Errorf("unknown subject = %d, want 404", rec.Code)
	}

	if rec := do(t, s, "DELETE", familyNamePath(a.ID), requestOpts{token: ownerToken}); rec.Code != http.StatusNoContent {
		t.Fatalf("delete name = %d: %s", rec.Code, rec.Body)
	}
	smallest := min(a.ID, b.ID)
	if got := familyContaining(t, listFamilies(t, s), a.ID); got.Name != nil || got.Id != string(smallest) {
		t.Errorf("after unnaming = %+v; want unnamed, id the smallest member", got)
	}
	if rec := do(t, s, "DELETE", familyNamePath(a.ID), requestOpts{token: ownerToken}); rec.Code != http.StatusNoContent {
		t.Errorf("deleting an absent name = %d, want 204", rec.Code)
	}
	if rec := do(t, s, "DELETE", familyNamePath("sub_missing"), requestOpts{token: ownerToken}); rec.Code != http.StatusNotFound {
		t.Errorf("delete for an unknown subject = %d, want 404", rec.Code)
	}
}

// TestFamilyNamesAreScopedToTheirArchive: a subject in another archive is
// not found, even by an owner of this one.
func TestFamilyNamesAreScopedToTheirArchive(t *testing.T) {
	s, data := newTestServer(t)
	elsewhere := data.seedSubject(otherArchive, "person", "Elsewhere")

	if rec := do(t, s, "PUT", familyNamePath(elsewhere.ID), requestOpts{
		token: ownerToken, body: map[string]any{"name": "Stolen"},
	}); rec.Code != http.StatusNotFound {
		t.Errorf("naming another archive's subject = %d, want 404", rec.Code)
	}
}

// TestMergeShowsBothNamesUntilAPutCollapsesThem.
func TestMergeShowsBothNamesUntilAPutCollapsesThem(t *testing.T) {
	s, data := newTestServer(t)
	a := data.seedSubject(testArchive, "person", "A")
	b := data.seedSubject(testArchive, "person", "B")
	c := data.seedSubject(testArchive, "person", "C")
	d := data.seedSubject(testArchive, "person", "D")
	link(t, s, "parent", a.ID, b.ID)
	link(t, s, "parent", c.ID, d.ID)
	hale := nameFamily(t, s, a.ID, "Hale")
	ross := nameFamily(t, s, c.ID, "Ross")

	link(t, s, "partner", b.ID, d.ID)

	merged := familyContaining(t, listFamilies(t, s), a.ID)
	if merged.Name == nil || *merged.Name != "Hale" || merged.Id != string(a.ID) {
		t.Errorf("primary = %+v; want the older Hale", merged)
	}
	if merged.OtherNames == nil || len(*merged.OtherNames) != 1 || (*merged.OtherNames)[0].Id != *ross.NameId {
		t.Fatalf("otherNames = %+v; want [Ross]", merged.OtherNames)
	}

	collapsed := nameFamily(t, s, d.ID, "Ross")
	if collapsed.OtherNames != nil || *collapsed.Name != "Ross" || *collapsed.NameId != *hale.NameId {
		t.Errorf("collapsed = %+v; want one name, Ross, on the older record", collapsed)
	}
	if got := familyContaining(t, listFamilies(t, s), b.ID); got.OtherNames != nil || *got.Name != "Ross" {
		t.Errorf("listed after collapse = %+v", got)
	}
}

// TestSplitKeepsTheNameWithTheAnchorAndTheUICanMoveIt: removing the edge that
// held a named family together leaves the name with its anchor's half; the
// split dialog's DELETE then PUT moves it to the other half.
func TestSplitKeepsTheNameWithTheAnchorAndTheUICanMoveIt(t *testing.T) {
	s, data := newTestServer(t)
	a := data.seedSubject(testArchive, "person", "A")
	b := data.seedSubject(testArchive, "person", "B")
	c := data.seedSubject(testArchive, "person", "C")
	link(t, s, "parent", a.ID, b.ID)
	middle := link(t, s, "partner", b.ID, c.ID)
	nameFamily(t, s, a.ID, "Hale")

	if rec := do(t, s, "DELETE", fmt.Sprintf("/v1/archives/%s/relationships/%s", testArchive, middle), requestOpts{
		token: ownerToken,
	}); rec.Code != http.StatusNoContent {
		t.Fatalf("unlink = %d", rec.Code)
	}

	families := listFamilies(t, s)
	if got := familyContaining(t, families, b.ID); got.Name == nil || *got.Name != "Hale" {
		t.Errorf("anchor's half = %+v; want Hale", got)
	}
	if got := familyContaining(t, families, c.ID); got.Name != nil {
		t.Errorf("other half = %+v; want unnamed", got)
	}

	// The UI decided C's half keeps the name and A's half becomes Smith.
	do(t, s, "DELETE", familyNamePath(a.ID), requestOpts{token: ownerToken})
	nameFamily(t, s, c.ID, "Hale")
	nameFamily(t, s, a.ID, "Smith")

	families = listFamilies(t, s)
	if got := familyContaining(t, families, c.ID); got.Name == nil || *got.Name != "Hale" {
		t.Errorf("C's half = %+v; want Hale", got)
	}
	if got := familyContaining(t, families, b.ID); got.Name == nil || *got.Name != "Smith" {
		t.Errorf("A's half = %+v; want Smith", got)
	}
}

// TestDeletingTheAnchorMovesTheName: the name moves to a neighbour in the
// largest part left behind, and goes with a subject that had no edges.
func TestDeletingTheAnchorMovesTheName(t *testing.T) {
	s, data := newTestServer(t)
	a := data.seedSubject(testArchive, "person", "A")
	m := data.seedSubject(testArchive, "person", "M")
	x := data.seedSubject(testArchive, "person", "X")
	y := data.seedSubject(testArchive, "person", "Y")
	loner := data.seedSubject(testArchive, "person", "Loner")
	link(t, s, "partner", a.ID, m.ID)
	link(t, s, "parent", m.ID, x.ID)
	link(t, s, "parent", x.ID, y.ID)
	nameFamily(t, s, m.ID, "Hale")
	nameFamily(t, s, loner.ID, "Solo")

	subjectPath := func(id domain.SubjectID) string {
		return fmt.Sprintf("/v1/archives/%s/subjects/%s", testArchive, id)
	}
	if rec := do(t, s, "DELETE", subjectPath(m.ID), requestOpts{token: ownerToken}); rec.Code != http.StatusNoContent {
		t.Fatalf("delete M = %d", rec.Code)
	}

	families := listFamilies(t, s)
	if got := familyContaining(t, families, y.ID); got.Name == nil || *got.Name != "Hale" || got.Id != string(x.ID) {
		t.Errorf("X and Y = %+v; want Hale re-anchored on X", got)
	}
	if got := familyContaining(t, families, a.ID); got.Name != nil {
		t.Errorf("A alone = %+v; want unnamed", got)
	}

	if rec := do(t, s, "DELETE", subjectPath(loner.ID), requestOpts{token: ownerToken}); rec.Code != http.StatusNoContent {
		t.Fatalf("delete loner = %d", rec.Code)
	}
	for _, f := range listFamilies(t, s) {
		if f.Name != nil && *f.Name == "Solo" {
			t.Errorf("the loner's name outlived them: %+v", f)
		}
	}
	if n := len(data.famNames[testArchive]); n != 1 {
		t.Errorf("%d names stored, want only Hale", n)
	}
}

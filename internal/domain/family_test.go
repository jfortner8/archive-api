package domain

import (
	"reflect"
	"strings"
	"testing"
	"time"
)

func famEdge(t RelType, from, to SubjectID) Relationship {
	return Relationship{Type: t, FromID: from, ToID: to, ID: RelIDFor(from, t, to)}
}

func familyName(id FamilyNameID, anchor SubjectID, name string, created time.Time) FamilyName {
	return FamilyName{ID: id, AnchorSubjectID: anchor, Name: name, CreatedAt: created, UpdatedAt: created}
}

var t0 = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

// TestBuildFamiliesUsesEveryEdgeType: parent, partner, owner and littermate
// all join families, and a subject with no edges is a family of one.
func TestBuildFamiliesUsesEveryEdgeType(t *testing.T) {
	subjects := []SubjectID{"sub_a", "sub_b", "sub_c", "sub_dog", "sub_pup", "sub_loner", "sub_x", "sub_y"}
	rels := []Relationship{
		famEdge(RelPartner, "sub_a", "sub_b"),
		famEdge(RelParent, "sub_a", "sub_c"),
		famEdge(RelOwner, "sub_c", "sub_dog"),
		famEdge(RelLittermate, "sub_dog", "sub_pup"),
		famEdge(RelParent, "sub_x", "sub_y"),
	}

	got := BuildFamilies(subjects, rels, nil)

	want := [][]SubjectID{
		{"sub_a", "sub_b", "sub_c", "sub_dog", "sub_pup"},
		{"sub_loner"},
		{"sub_x", "sub_y"},
	}
	if len(got) != len(want) {
		t.Fatalf("got %d families, want %d: %+v", len(got), len(want), got)
	}
	for i, family := range got {
		if !reflect.DeepEqual(family.MemberIDs, want[i]) {
			t.Errorf("family %d members = %v, want %v", i, family.MemberIDs, want[i])
		}
		if family.ID != want[i][0] {
			t.Errorf("unnamed family %d id = %q, want its smallest member %q", i, family.ID, want[i][0])
		}
		if family.Name != nil || family.OtherNames != nil {
			t.Errorf("family %d has names it was never given: %+v", i, family)
		}
	}
}

// TestNamedFamilyIsIdentifiedByItsAnchor.
func TestNamedFamilyIsIdentifiedByItsAnchor(t *testing.T) {
	subjects := []SubjectID{"sub_a", "sub_b", "sub_c"}
	rels := []Relationship{famEdge(RelParent, "sub_a", "sub_b"), famEdge(RelParent, "sub_b", "sub_c")}
	names := []FamilyName{familyName("fnm_1", "sub_c", "Hale", t0)}

	got := BuildFamilies(subjects, rels, names)
	if len(got) != 1 {
		t.Fatalf("got %d families", len(got))
	}
	if got[0].ID != "sub_c" || got[0].Name == nil || got[0].Name.Name != "Hale" {
		t.Errorf("family = %+v, want id sub_c named Hale", got[0])
	}
}

// TestMergeKeepsTheOldestNameAsPrimary: joining two named families leaves
// both names on one family until somebody picks.
func TestMergeKeepsTheOldestNameAsPrimary(t *testing.T) {
	subjects := []SubjectID{"sub_a", "sub_b", "sub_c", "sub_d"}
	names := []FamilyName{
		familyName("fnm_new", "sub_c", "Ross", t0.Add(time.Hour)),
		familyName("fnm_old", "sub_a", "Hale", t0),
	}
	before := []Relationship{famEdge(RelParent, "sub_a", "sub_b"), famEdge(RelParent, "sub_c", "sub_d")}
	if got := BuildFamilies(subjects, before, names); len(got) != 2 || got[0].OtherNames != nil || got[1].OtherNames != nil {
		t.Fatalf("before the merge: %+v", got)
	}

	after := append(before, famEdge(RelPartner, "sub_b", "sub_d"))
	got := BuildFamilies(subjects, after, names)
	if len(got) != 1 {
		t.Fatalf("got %d families after the merge", len(got))
	}
	family := got[0]
	if family.Name == nil || family.Name.ID != "fnm_old" || family.ID != "sub_a" {
		t.Errorf("primary = %+v, id %q; want the older Hale on sub_a", family.Name, family.ID)
	}
	if len(family.OtherNames) != 1 || family.OtherNames[0].ID != "fnm_new" {
		t.Errorf("otherNames = %+v, want [Ross]", family.OtherNames)
	}
	if names := family.Names(); len(names) != 2 || names[0].ID != "fnm_old" {
		t.Errorf("Names() = %+v", names)
	}
}

// TestSplitLeavesTheNameWithItsAnchor.
func TestSplitLeavesTheNameWithItsAnchor(t *testing.T) {
	subjects := []SubjectID{"sub_a", "sub_b", "sub_c", "sub_d"}
	names := []FamilyName{familyName("fnm_1", "sub_d", "Hale", t0)}
	rels := []Relationship{
		famEdge(RelParent, "sub_a", "sub_b"),
		famEdge(RelPartner, "sub_c", "sub_d"),
	}

	got := BuildFamilies(subjects, rels, names)
	if len(got) != 2 {
		t.Fatalf("got %d families", len(got))
	}
	ab, _ := FamilyOf(got, "sub_a")
	cd, _ := FamilyOf(got, "sub_c")
	if ab.Name != nil {
		t.Errorf("the half without the anchor is named: %+v", ab)
	}
	if cd.Name == nil || cd.ID != "sub_d" {
		t.Errorf("the anchor's half lost the name: %+v", cd)
	}
}

// TestDanglingReferencesAreIgnored: an edge or a name naming a subject that
// does not exist neither joins anything nor fails the read.
func TestDanglingReferencesAreIgnored(t *testing.T) {
	subjects := []SubjectID{"sub_a", "sub_b"}
	rels := []Relationship{famEdge(RelParent, "sub_a", "sub_gone"), famEdge(RelParent, "sub_gone", "sub_b")}
	names := []FamilyName{familyName("fnm_1", "sub_gone", "Ghost", t0)}

	got := BuildFamilies(subjects, rels, names)
	if len(got) != 2 || got[0].Name != nil || got[1].Name != nil {
		t.Errorf("families = %+v", got)
	}
}

func TestFamilyOf(t *testing.T) {
	got := BuildFamilies([]SubjectID{"sub_a", "sub_b"}, nil, nil)
	if f, ok := FamilyOf(got, "sub_b"); !ok || f.ID != "sub_b" {
		t.Errorf("FamilyOf(sub_b) = %+v, %v", f, ok)
	}
	if _, ok := FamilyOf(got, "sub_none"); ok {
		t.Error("found a family for a subject that does not exist")
	}
}

// TestReanchorTargetPrefersTheLargestPart: deleting the subject in the middle
// moves its name onto its neighbour in the biggest part left behind.
func TestReanchorTargetPrefersTheLargestPart(t *testing.T) {
	// sub_m joins a pair (sub_a, sub_b) to a trio (sub_x, sub_y, sub_z).
	subjects := []SubjectID{"sub_a", "sub_b", "sub_m", "sub_x", "sub_y", "sub_z"}
	rels := []Relationship{
		famEdge(RelParent, "sub_a", "sub_b"),
		famEdge(RelPartner, "sub_b", "sub_m"),
		famEdge(RelParent, "sub_m", "sub_y"),
		famEdge(RelParent, "sub_y", "sub_x"),
		famEdge(RelParent, "sub_y", "sub_z"),
	}

	got, ok := ReanchorTarget("sub_m", subjects, rels)
	if !ok || got != "sub_y" {
		t.Errorf("ReanchorTarget = %q, %v; want sub_y, the neighbour in the trio", got, ok)
	}
}

func TestReanchorTargetBreaksTiesOnID(t *testing.T) {
	subjects := []SubjectID{"sub_m", "sub_b", "sub_a"}
	rels := []Relationship{famEdge(RelParent, "sub_m", "sub_b"), famEdge(RelParent, "sub_m", "sub_a")}

	if got, ok := ReanchorTarget("sub_m", subjects, rels); !ok || got != "sub_a" {
		t.Errorf("ReanchorTarget = %q, %v; want sub_a", got, ok)
	}
}

func TestReanchorTargetWithNoNeighbours(t *testing.T) {
	if got, ok := ReanchorTarget("sub_m", []SubjectID{"sub_m", "sub_a"}, nil); ok {
		t.Errorf("ReanchorTarget = %q for a subject with no edges", got)
	}
}

func TestNormalizeFamilyName(t *testing.T) {
	if got, err := NormalizeFamilyName("  Hale family "); err != nil || got != "Hale family" {
		t.Errorf("= %q, %v", got, err)
	}
	for _, bad := range []string{"", "   ", strings.Repeat("é", MaxFamilyNameLength+1)} {
		if _, err := NormalizeFamilyName(bad); err == nil {
			t.Errorf("NormalizeFamilyName(%.10q...) accepted", bad)
		}
	}
	if _, err := NormalizeFamilyName(strings.Repeat("é", MaxFamilyNameLength)); err != nil {
		t.Errorf("a name of exactly the limit was refused: %v", err)
	}
}

package store

import (
	"context"
	"testing"
	"time"

	"github.com/jfortner8/archive-api/internal/domain"
)

func mustLink(t *testing.T, s *Store, archive domain.ArchiveID, relType domain.RelType, from, to domain.SubjectID) *domain.Relationship {
	t.Helper()
	rel := &domain.Relationship{ArchiveID: archive, Type: relType, FromID: from, ToID: to}
	if err := s.PutRelationship(context.Background(), rel); err != nil {
		t.Fatalf("link %s: %v", relType, err)
	}
	return rel
}

func familyFor(t *testing.T, s *Store, archive domain.ArchiveID, id domain.SubjectID) domain.Family {
	t.Helper()
	families, err := s.ListFamilies(context.Background(), archive)
	if err != nil {
		t.Fatalf("list families: %v", err)
	}
	family, ok := domain.FamilyOf(families, id)
	if !ok {
		t.Fatalf("no family contains %s", id)
	}
	return family
}

// TestFamiliesComeFromTheGraph: components over every edge type, scoped to
// their archive.
func TestFamiliesComeFromTheGraph(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	archive := domain.NewArchiveID()

	mom := mustCreateSubject(t, s, archive, newSubject("person", "Mom"))
	kid := mustCreateSubject(t, s, archive, newSubject("person", "Kid"))
	rufus := mustCreateSubject(t, s, archive, newSubject("pet", "Rufus"))
	loner := mustCreateSubject(t, s, archive, newSubject("person", "Loner"))
	mustCreateSubject(t, s, domain.NewArchiveID(), newSubject("person", "Elsewhere"))

	mustLink(t, s, archive, domain.RelParent, mom.ID, kid.ID)
	mustLink(t, s, archive, domain.RelOwner, kid.ID, rufus.ID)

	families, err := s.ListFamilies(ctx, archive)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(families) != 2 {
		t.Fatalf("got %d families, want 2: %+v", len(families), families)
	}
	if f := familyFor(t, s, archive, rufus.ID); len(f.MemberIDs) != 3 || f.Name != nil {
		t.Errorf("family = %+v, want Mom, Kid and Rufus, unnamed", f)
	}
	if f := familyFor(t, s, archive, loner.ID); len(f.MemberIDs) != 1 || f.ID != loner.ID {
		t.Errorf("loner = %+v", f)
	}
}

// TestFamilyNamesRoundTripAndCollapse: a name is stored, renamed in place,
// shared after a merge, collapsed by a set, and removed.
func TestFamilyNamesRoundTripAndCollapse(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	archive := domain.NewArchiveID()

	a := mustCreateSubject(t, s, archive, newSubject("person", "A"))
	b := mustCreateSubject(t, s, archive, newSubject("person", "B"))
	c := mustCreateSubject(t, s, archive, newSubject("person", "C"))

	hale, err := s.SetFamilyName(ctx, archive, a.ID, " Hale ")
	if err != nil {
		t.Fatalf("set: %v", err)
	}
	if hale.Name == nil || hale.Name.Name != "Hale" || hale.ID != a.ID {
		t.Fatalf("set = %+v", hale)
	}
	// Creation times must differ for "oldest" to mean something.
	time.Sleep(5 * time.Millisecond)
	if _, err := s.SetFamilyName(ctx, archive, c.ID, "Ross"); err != nil {
		t.Fatalf("set ross: %v", err)
	}

	mustLink(t, s, archive, domain.RelParent, a.ID, b.ID)
	mustLink(t, s, archive, domain.RelPartner, b.ID, c.ID)

	merged := familyFor(t, s, archive, b.ID)
	if merged.Name == nil || merged.Name.ID != hale.Name.ID || len(merged.OtherNames) != 1 {
		t.Fatalf("merged = %+v; want Hale primary with Ross in otherNames", merged)
	}

	collapsed, err := s.SetFamilyName(ctx, archive, c.ID, "Hale-Ross")
	if err != nil {
		t.Fatalf("collapse: %v", err)
	}
	if collapsed.Name.ID != hale.Name.ID || collapsed.OtherNames != nil || collapsed.ID != a.ID {
		t.Errorf("collapsed = %+v", collapsed)
	}
	names, err := s.ListFamilyNames(ctx, archive)
	if err != nil {
		t.Fatalf("list names: %v", err)
	}
	if len(names) != 1 || names[0].Name != "Hale-Ross" || names[0].AnchorSubjectID != a.ID {
		t.Errorf("stored names = %+v", names)
	}

	if err := s.DeleteFamilyName(ctx, archive, b.ID); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if f := familyFor(t, s, archive, a.ID); f.Name != nil {
		t.Errorf("still named after delete: %+v", f)
	}
	if err := s.DeleteFamilyName(ctx, archive, b.ID); err != nil {
		t.Errorf("deleting an absent name: %v", err)
	}

	if _, err := s.SetFamilyName(ctx, archive, "sub_missing", "X"); err != ErrNotFound {
		t.Errorf("unknown subject = %v, want ErrNotFound", err)
	}
	if _, err := s.SetFamilyName(ctx, archive, a.ID, "  "); err == nil {
		t.Error("a blank name was accepted")
	}
}

// TestSplitLeavesTheNameWithItsAnchor, against real storage.
func TestStoredNameStaysWithItsAnchorOnSplit(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	archive := domain.NewArchiveID()

	a := mustCreateSubject(t, s, archive, newSubject("person", "A"))
	b := mustCreateSubject(t, s, archive, newSubject("person", "B"))
	mustLink(t, s, archive, domain.RelParent, a.ID, b.ID)
	rel := mustLink(t, s, archive, domain.RelPartner, b.ID, mustCreateSubject(t, s, archive, newSubject("person", "C")).ID)
	if _, err := s.SetFamilyName(ctx, archive, a.ID, "Hale"); err != nil {
		t.Fatalf("set: %v", err)
	}

	if err := s.DeleteRelationship(ctx, archive, rel.ID); err != nil {
		t.Fatalf("unlink: %v", err)
	}
	if f := familyFor(t, s, archive, b.ID); f.Name == nil || f.Name.Name != "Hale" {
		t.Errorf("anchor's half = %+v", f)
	}
	if f := familyFor(t, s, archive, rel.ToID); f.Name != nil {
		t.Errorf("other half = %+v", f)
	}
}

// TestDeletingAnAnchorReanchorsItsName: the name moves, in the same
// transaction as the delete, to a neighbour in the largest part left; a
// subject with no edges takes its name with it.
func TestDeletingAnAnchorReanchorsItsName(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	archive := domain.NewArchiveID()

	a := mustCreateSubject(t, s, archive, newSubject("person", "A"))
	m := mustCreateSubject(t, s, archive, newSubject("person", "M"))
	x := mustCreateSubject(t, s, archive, newSubject("person", "X"))
	y := mustCreateSubject(t, s, archive, newSubject("person", "Y"))
	loner := mustCreateSubject(t, s, archive, newSubject("person", "Loner"))
	mustLink(t, s, archive, domain.RelPartner, a.ID, m.ID)
	mustLink(t, s, archive, domain.RelParent, m.ID, x.ID)
	mustLink(t, s, archive, domain.RelParent, x.ID, y.ID)
	if _, err := s.SetFamilyName(ctx, archive, m.ID, "Hale"); err != nil {
		t.Fatalf("set: %v", err)
	}
	if _, err := s.SetFamilyName(ctx, archive, loner.ID, "Solo"); err != nil {
		t.Fatalf("set solo: %v", err)
	}

	if err := s.DeleteSubject(ctx, archive, m.ID, nil); err != nil {
		t.Fatalf("delete m: %v", err)
	}
	if f := familyFor(t, s, archive, y.ID); f.Name == nil || f.Name.Name != "Hale" || f.ID != x.ID {
		t.Errorf("X and Y = %+v; want Hale anchored on X", f)
	}
	if f := familyFor(t, s, archive, a.ID); f.Name != nil {
		t.Errorf("A = %+v; want unnamed", f)
	}

	if err := s.DeleteSubject(ctx, archive, loner.ID, nil); err != nil {
		t.Fatalf("delete loner: %v", err)
	}
	names, err := s.ListFamilyNames(ctx, archive)
	if err != nil {
		t.Fatalf("list names: %v", err)
	}
	if len(names) != 1 || names[0].Name != "Hale" {
		t.Errorf("stored names = %+v; want only Hale", names)
	}

	// A failed delete must not move the name either.
	if err := s.DeleteSubject(ctx, archive, x.ID, ptr(int64(99))); err != ErrVersionConflict {
		t.Fatalf("stale delete = %v, want ErrVersionConflict", err)
	}
	if names, _ := s.ListFamilyNames(ctx, archive); names[0].AnchorSubjectID != x.ID {
		t.Errorf("a refused delete moved the name to %s", names[0].AnchorSubjectID)
	}
}

func ptr[T any](v T) *T { return &v }

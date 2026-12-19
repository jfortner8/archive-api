package domain

import (
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

// MaxFamilyNameLength bounds a family name, in characters.
const MaxFamilyNameLength = 200

// FamilyName is the one thing about a family that is stored: what somebody
// called it.
//
// A family itself is a connected component of the subject graph and is
// worked out on every read (BuildFamilies), so it can never disagree with the
// relationships it comes from. A name cannot be computed, so it has to live
// somewhere - and it cannot be keyed by the family, because a family has no
// identity that survives an edge being added or removed. Instead it hangs off
// one member subject, its anchor. Whichever component contains the anchor has
// the name, which gives sensible behaviour for free: on a split the name
// stays with the anchor's half, and on a merge both names land on one family
// until somebody picks.
//
// The anchor is a bookmark, not a head of family. Nobody sees it.
type FamilyName struct {
	ID        FamilyNameID `json:"id" dynamodbav:"-"`
	ArchiveID ArchiveID    `json:"archiveId" dynamodbav:"-"`

	AnchorSubjectID SubjectID `json:"anchorSubjectId" dynamodbav:"anchorSubjectId"`
	Name            string    `json:"name" dynamodbav:"name"`

	CreatedAt time.Time `json:"createdAt" dynamodbav:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt" dynamodbav:"updatedAt"`
}

// NormalizeFamilyName trims a proposed name and checks it.
func NormalizeFamilyName(name string) (string, error) {
	name = strings.TrimSpace(name)
	switch {
	case name == "":
		return "", ValidationErrors{{Field: "name", Code: "required", Message: "name is required"}}
	case utf8.RuneCountInString(name) > MaxFamilyNameLength:
		return "", ValidationErrors{{
			Field: "name", Code: "too_long",
			Message: fmt.Sprintf("name must be at most %d characters", MaxFamilyNameLength),
		}}
	}
	return name, nil
}

// Family is one connected component of the subject graph.
type Family struct {
	// ID is the anchor of the primary name when there is one, otherwise the
	// smallest member id. Either way it is a member, so it resolves the
	// family the same way any member id does.
	ID        SubjectID
	MemberIDs []SubjectID

	// Name is the primary name: the oldest of the names anchored inside
	// this family. Nil when the family is unnamed.
	Name *FamilyName

	// OtherNames are the rest, oldest first. Non-empty only after two named
	// families were joined and nobody has chosen between their names.
	OtherNames []FamilyName
}

// Names returns every name the family has, primary first.
func (f *Family) Names() []FamilyName {
	if f.Name == nil {
		return nil
	}
	return append([]FamilyName{*f.Name}, f.OtherNames...)
}

// HasMember reports whether id is in the family.
func (f *Family) HasMember(id SubjectID) bool {
	i := sort.Search(len(f.MemberIDs), func(i int) bool { return f.MemberIDs[i] >= id })
	return i < len(f.MemberIDs) && f.MemberIDs[i] == id
}

// BuildFamilies partitions subjects into connected components over every
// relationship, whatever its type, and attaches each name to the component
// containing its anchor.
//
// Edges naming a subject that is not in the list are ignored, as are names
// anchored on one - neither should exist, since deleting a subject removes
// its edges and moves its names, but a read should not fail because a write
// once stopped halfway.
//
// The result is ordered by family id and each member list is sorted, so the
// same graph always produces byte-identical output.
func BuildFamilies(subjects []SubjectID, relationships []Relationship, names []FamilyName) []Family {
	uf := newUnionFind(subjects)
	for _, rel := range relationships {
		uf.union(rel.FromID, rel.ToID)
	}

	members := map[SubjectID][]SubjectID{}
	for _, id := range subjects {
		root := uf.find(id)
		members[root] = append(members[root], id)
	}

	named := map[SubjectID][]FamilyName{}
	for _, name := range names {
		if !uf.has(name.AnchorSubjectID) {
			continue
		}
		root := uf.find(name.AnchorSubjectID)
		named[root] = append(named[root], name)
	}

	families := make([]Family, 0, len(members))
	for root, ids := range members {
		sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
		family := Family{ID: ids[0], MemberIDs: ids}

		if ns := named[root]; len(ns) > 0 {
			sortNamesOldestFirst(ns)
			primary := ns[0]
			family.Name = &primary
			family.ID = primary.AnchorSubjectID
			if len(ns) > 1 {
				family.OtherNames = ns[1:]
			}
		}
		families = append(families, family)
	}

	sort.Slice(families, func(i, j int) bool { return families[i].ID < families[j].ID })
	return families
}

// FamilyOf returns the family containing id.
func FamilyOf(families []Family, id SubjectID) (Family, bool) {
	for _, family := range families {
		if family.HasMember(id) {
			return family, true
		}
	}
	return Family{}, false
}

// ReanchorTarget picks where a name anchored on a subject that is about to
// be deleted should move.
//
// Deleting a subject can split its family into several parts. The name goes
// to the largest of them, on one of the deleted subject's own neighbours in
// it (the smallest id, for determinism), so it stays with most of the people
// it was naming. ok is false when the subject has no neighbours at all: it
// was a family of one, and the name goes with it.
func ReanchorTarget(deleted SubjectID, subjects []SubjectID, relationships []Relationship) (SubjectID, bool) {
	remaining := make([]SubjectID, 0, len(subjects))
	for _, id := range subjects {
		if id != deleted {
			remaining = append(remaining, id)
		}
	}

	uf := newUnionFind(remaining)
	var neighbours []SubjectID
	for _, rel := range relationships {
		switch deleted {
		case rel.FromID:
			neighbours = append(neighbours, rel.ToID)
			continue
		case rel.ToID:
			neighbours = append(neighbours, rel.FromID)
			continue
		}
		uf.union(rel.FromID, rel.ToID)
	}

	size := map[SubjectID]int{}
	for _, id := range remaining {
		size[uf.find(id)]++
	}

	var best SubjectID
	bestSize := 0
	for _, n := range neighbours {
		if !uf.has(n) {
			continue
		}
		s := size[uf.find(n)]
		if s > bestSize || (s == bestSize && n < best) {
			best, bestSize = n, s
		}
	}
	return best, bestSize > 0
}

// sortNamesOldestFirst orders names by creation, then id so that two names
// written in the same instant still have a stable primary.
func sortNamesOldestFirst(names []FamilyName) {
	sort.Slice(names, func(i, j int) bool {
		if !names[i].CreatedAt.Equal(names[j].CreatedAt) {
			return names[i].CreatedAt.Before(names[j].CreatedAt)
		}
		return names[i].ID < names[j].ID
	})
}

// unionFind is a disjoint-set forest over subject ids, with path halving and
// union by size. Ids it was not built with are left out of every set.
type unionFind struct {
	parent map[SubjectID]SubjectID
	size   map[SubjectID]int
}

func newUnionFind(ids []SubjectID) *unionFind {
	uf := &unionFind{parent: make(map[SubjectID]SubjectID, len(ids)), size: make(map[SubjectID]int, len(ids))}
	for _, id := range ids {
		uf.parent[id] = id
		uf.size[id] = 1
	}
	return uf
}

func (uf *unionFind) has(id SubjectID) bool {
	_, ok := uf.parent[id]
	return ok
}

func (uf *unionFind) find(id SubjectID) SubjectID {
	for uf.parent[id] != id {
		uf.parent[id] = uf.parent[uf.parent[id]]
		id = uf.parent[id]
	}
	return id
}

func (uf *unionFind) union(a, b SubjectID) {
	if !uf.has(a) || !uf.has(b) {
		return
	}
	ra, rb := uf.find(a), uf.find(b)
	if ra == rb {
		return
	}
	if uf.size[ra] < uf.size[rb] {
		ra, rb = rb, ra
	}
	uf.parent[rb] = ra
	uf.size[ra] += uf.size[rb]
}

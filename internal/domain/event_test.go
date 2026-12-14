package domain

import (
	"errors"
	"testing"
)

func TestEventValidation(t *testing.T) {
	ok := Event{Type: EventReunion, Title: "Hale reunion"}
	if err := ok.Validate(); err != nil {
		t.Errorf("valid event rejected: %v", err)
	}

	bad := Event{Type: "picnic", Title: " ", Location: &Location{}}
	err := bad.Validate()
	var verrs ValidationErrors
	if !errors.As(err, &verrs) {
		t.Fatalf("err = %v, want ValidationErrors", err)
	}
	fields := map[string]bool{}
	for _, e := range verrs {
		fields[e.Field] = true
	}
	for _, want := range []string{"type", "title", "location"} {
		if !fields[want] {
			t.Errorf("no error for %s in %v", want, verrs)
		}
	}
}

func TestEventNormalizeDedupesPeople(t *testing.T) {
	e := Event{Type: EventOther, Title: "x", SubjectIDs: []SubjectID{"sub_a", "sub_b", "sub_a", " "}}
	if err := e.Normalize(); err != nil {
		t.Fatal(err)
	}
	if len(e.SubjectIDs) != 2 {
		t.Errorf("subjectIds = %v", e.SubjectIDs)
	}

	empty := Event{Type: EventOther, Title: "x"}
	_ = empty.Normalize()
	if empty.SubjectIDs == nil {
		t.Error("nil subjectIds should normalize to empty")
	}
}

func TestEventFilterMatchesLinkedItems(t *testing.T) {
	f := Filter{EventIDs: []EventID{"evt_w"}, TagMode: MatchAny, SubjectMode: MatchAny, DateOverlap: true}
	if !f.Matches(&ItemCard{EventIDs: []EventID{"evt_x", "evt_w"}}) {
		t.Error("a linked item did not match")
	}
	if f.Matches(&ItemCard{}) {
		t.Error("an unlinked item matched")
	}
	if f.Hash() == (Filter{}).Hash() {
		t.Error("the event filter does not change the cursor hash")
	}
}

func TestPartnerFieldsOnlyOnPartnerEdges(t *testing.T) {
	a := &Subject{ID: "sub_a", Kind: "person"}
	b := &Subject{ID: "sub_b", Kind: "person"}

	partner := &Relationship{
		Type: RelPartner, FromID: a.ID, ToID: b.ID,
		PartnerType: PartnerMarried, EndReason: EndDivorced, EventID: "evt_w",
	}
	if err := ValidateRelationship(partner, a, b); err != nil {
		t.Errorf("partner fields on a partner edge rejected: %v", err)
	}

	parent := &Relationship{Type: RelParent, FromID: a.ID, ToID: b.ID, EndReason: EndWidowed}
	if err := ValidateRelationship(parent, a, b); err == nil {
		t.Error("endReason on a parent edge was accepted")
	}

	unknown := &Relationship{Type: RelPartner, FromID: a.ID, ToID: b.ID, PartnerType: "situationship", EndReason: "moved"}
	err := ValidateRelationship(unknown, a, b)
	var verrs ValidationErrors
	if !errors.As(err, &verrs) || len(verrs) != 2 {
		t.Errorf("unknown partner type and end reason: %v", err)
	}
}

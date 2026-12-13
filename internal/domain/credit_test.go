package domain

import (
	"testing"

	"github.com/jfortner8/archive-api/internal/domain/itemtypes"
)

// Manifests can't import this package, so their creditRoles are checked
// against the real role list here.
func TestManifestCreditRolesAreKnown(t *testing.T) {
	for _, typ := range itemtypes.Default.All() {
		for _, role := range typ.CreditRoles {
			if !validCreditRole(CreditRole(role)) {
				t.Errorf("type %q lists unknown credit role %q", typ.ID, role)
			}
		}
	}
}

func TestCreditsAndCustodyValidate(t *testing.T) {
	item := Item{ItemCard: ItemCard{TypeID: "postcard", Title: "From Asheville"}}
	item.Credits = []Credit{
		{Role: RoleSender, SubjectID: "sub_1", Name: "Mimi"},
		{Role: RoleRecipient, Name: "Olan Mills Studio"},
	}
	item.Custody = &Custody{HolderName: "Aunt Bea", Location: &Location{Label: "Knoxville"}}
	if err := item.Validate(itemtypes.Default); err != nil {
		t.Fatalf("valid credits and custody refused: %v", err)
	}

	item.Credits = []Credit{{Role: "muse", Name: "x"}, {Role: RoleSender}}
	item.Custody = &Custody{HolderSubjectID: "sub_1", Location: &Location{}}
	errs, ok := item.Validate(itemtypes.Default).(ValidationErrors)
	if !ok {
		t.Fatal("expected validation errors")
	}
	want := map[string]bool{
		"credits[0].role": true, "credits[1].name": true,
		"custody.holderName": true, "custody.location": true,
	}
	for _, e := range errs {
		delete(want, e.Field)
	}
	if len(want) > 0 {
		t.Errorf("missing errors for %v (got %v)", want, errs)
	}
}

func TestNormalizeDropsEmptyCustodyAndCollectsLabels(t *testing.T) {
	item := Item{ItemCard: ItemCard{TypeID: "set", Title: "Pier", Custody: &Custody{}}}
	item.Files = []File{
		{ID: "a", Role: "variant", Label: "Colour"},
		{ID: "b", Role: "variant", Label: "Black & white"},
		{ID: "c", Role: "variant"},
		{ID: "d", Role: "variant", Label: "Colour"},
	}
	if err := item.Normalize(itemtypes.Default); err != nil {
		t.Fatal(err)
	}
	if item.Custody != nil {
		t.Error("an empty custody was kept")
	}
	if got := item.VariantLabels; len(got) != 2 || got[0] != "Colour" || got[1] != "Black & white" {
		t.Errorf("variant labels = %v, want [Colour, Black & white]", got)
	}
}

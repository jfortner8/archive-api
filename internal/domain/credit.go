package domain

import (
	"fmt"
	"strings"
)

// CreditRole is how someone is connected to an item other than by appearing
// in it: who took the photograph, who sent the postcard and to whom.
type CreditRole string

const (
	RolePhotographer CreditRole = "photographer"
	RoleCreator      CreditRole = "creator"
	RoleAuthor       CreditRole = "author"
	RoleSender       CreditRole = "sender"
	RoleRecipient    CreditRole = "recipient"
	RolePublisher    CreditRole = "publisher"
)

// CreditRoles is every role, in the order a form offers them. Type
// manifests list which of these suit them (creditRoles), but that is a hint
// for the form, not a rule: a photo's "author" is odd, not wrong.
var CreditRoles = []CreditRole{
	RolePhotographer, RoleCreator, RoleAuthor, RoleSender, RoleRecipient, RolePublisher,
}

func validCreditRole(r CreditRole) bool {
	for _, known := range CreditRoles {
		if known == r {
			return true
		}
	}
	return false
}

// Credit names someone with a role. Name is always set, so a caption needs
// no lookup; SubjectID is set when they are someone in the archive, and left
// empty for a stranger - "Olan Mills Studio" is a perfectly good
// photographer. As with SubjectRef, Name is a copy the client refreshes.
type Credit struct {
	Role      CreditRole `json:"role" dynamodbav:"role"`
	SubjectID SubjectID  `json:"subjectId,omitempty" dynamodbav:"subjectId,omitempty"`
	Name      string     `json:"name" dynamodbav:"name"`
}

// Custody is where the physical original is now and who has it - a different
// question from where the photograph was taken (Location). Every part is
// optional, but an empty custody is cleared rather than stored.
type Custody struct {
	HolderSubjectID SubjectID `json:"holderSubjectId,omitempty" dynamodbav:"holderSubjectId,omitempty"`
	HolderName      string    `json:"holderName,omitempty" dynamodbav:"holderName,omitempty"`
	Location        *Location `json:"location,omitempty" dynamodbav:"location,omitempty"`
	Notes           string    `json:"notes,omitempty" dynamodbav:"notes,omitempty"`
}

// IsEmpty reports whether there is nothing worth storing.
func (c *Custody) IsEmpty() bool {
	return c == nil || (c.HolderSubjectID == "" && strings.TrimSpace(c.HolderName) == "" &&
		c.Location == nil && strings.TrimSpace(c.Notes) == "")
}

func validateCredits(credits []Credit) ValidationErrors {
	var errs ValidationErrors
	for idx, c := range credits {
		field := fmt.Sprintf("credits[%d]", idx)
		if !validCreditRole(c.Role) {
			errs = append(errs, FieldError{
				Field: field + ".role", Code: "invalid",
				Message: fmt.Sprintf("%q is not a known credit role", c.Role),
			})
		}
		if strings.TrimSpace(c.Name) == "" {
			errs = append(errs, FieldError{Field: field + ".name", Code: "required", Message: "a credit needs a name"})
		}
	}
	return errs
}

func validateCustody(c *Custody) ValidationErrors {
	if c == nil {
		return nil
	}
	var errs ValidationErrors
	if c.HolderSubjectID != "" && strings.TrimSpace(c.HolderName) == "" {
		errs = append(errs, FieldError{
			Field: "custody.holderName", Code: "required",
			Message: "a holder linked to a subject still needs their name",
		})
	}
	if err := c.Location.Validate(); err != nil {
		errs = append(errs, FieldError{Field: "custody.location", Code: "invalid", Message: err.Error()})
	}
	return errs
}

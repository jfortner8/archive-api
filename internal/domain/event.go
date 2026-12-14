package domain

import (
	"fmt"
	"strings"
	"time"
)

// EventType names what kind of happening an event is.
type EventType string

const (
	EventBirth      EventType = "birth"
	EventDeath      EventType = "death"
	EventMarriage   EventType = "marriage"
	EventDivorce    EventType = "divorce"
	EventGraduation EventType = "graduation"
	EventMove       EventType = "move"
	EventHoliday    EventType = "holiday"
	EventReunion    EventType = "reunion"
	EventOther      EventType = "other"
)

var eventTypes = map[EventType]bool{
	EventBirth: true, EventDeath: true, EventMarriage: true, EventDivorce: true,
	EventGraduation: true, EventMove: true, EventHoliday: true, EventReunion: true,
	EventOther: true,
}

// Event is something that happened - a wedding, a reunion, a move - which
// items can be linked to and people took part in.
//
// It is its own entity rather than a tag because it has a date, a place and a
// cast of its own. An invitation, the photographs and the guest book from the
// same wedding all point at one event, so the timeline can draw it once and
// cluster them under it.
type Event struct {
	ID        EventID   `json:"id" dynamodbav:"-"`
	ArchiveID ArchiveID `json:"archiveId" dynamodbav:"-"`

	Type  EventType `json:"type" dynamodbav:"type"`
	Title string    `json:"title" dynamodbav:"title"`

	Date     *ArchiveDate `json:"date,omitempty" dynamodbav:"date,omitempty"`
	DateNorm *Normalized  `json:"dateNormalized,omitempty" dynamodbav:"dateNormalized,omitempty"`

	Location *Location `json:"location,omitempty" dynamodbav:"location,omitempty"`

	// SubjectIDs are the people (or pets) who took part. Ids only: names
	// come from the live subject list, so a rename never leaves a stale copy
	// here the way item tags can.
	SubjectIDs []SubjectID `json:"subjectIds" dynamodbav:"subjectIds"`

	Notes string `json:"notes,omitempty" dynamodbav:"notes,omitempty"`

	CreatedAt time.Time `json:"createdAt" dynamodbav:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt" dynamodbav:"updatedAt"`
	Version   int64     `json:"-" dynamodbav:"version"`
}

// IsEventType reports whether t is a known event type.
func IsEventType(t string) bool { return eventTypes[EventType(t)] }

// Validate checks an event's own fields.
func (e *Event) Validate() error {
	var errs ValidationErrors

	if !eventTypes[e.Type] {
		errs = append(errs, FieldError{
			Field: "type", Code: "unknown_type",
			Message: fmt.Sprintf("%q is not a known event type", e.Type),
		})
	}
	if strings.TrimSpace(e.Title) == "" {
		errs = append(errs, FieldError{Field: "title", Code: "required", Message: "title is required"})
	}
	if e.Date != nil {
		if err := e.Date.Validate(); err != nil {
			errs = append(errs, FieldError{Field: "date", Code: "invalid", Message: err.Error()})
		}
	}
	if err := e.Location.Validate(); err != nil {
		errs = append(errs, FieldError{Field: "location", Code: "invalid", Message: err.Error()})
	}
	for i, id := range e.SubjectIDs {
		if strings.TrimSpace(string(id)) == "" {
			errs = append(errs, FieldError{
				Field: fmt.Sprintf("subjectIds[%d]", i), Code: "required",
				Message: "a subject id cannot be empty",
			})
		}
	}
	return errs.OrNil()
}

// Normalize recomputes the derived fields.
func (e *Event) Normalize() error {
	e.Title = strings.TrimSpace(e.Title)
	if e.Date != nil {
		e.Date.Resolve()
		n, err := e.Date.Normalize()
		if err != nil {
			return err
		}
		e.DateNorm = &n
	} else {
		e.DateNorm = nil
	}
	e.Location.Normalize()
	e.SubjectIDs = dedupe(e.SubjectIDs)
	if e.SubjectIDs == nil {
		e.SubjectIDs = []SubjectID{}
	}
	return nil
}

// EventPatch is a partial update, with the same absent-versus-null
// distinction as ItemPatch.
type EventPatch struct {
	Type       Opt[EventType]
	Title      Opt[string]
	Date       Opt[ArchiveDate]
	Location   Opt[Location]
	SubjectIDs Opt[[]SubjectID]
	Notes      Opt[string]
}

func (p EventPatch) Apply(e *Event) {
	if v, ok := p.Type.Get(); ok {
		e.Type = v
	}
	if v, ok := p.Title.Get(); ok {
		e.Title = v
	}
	switch {
	case p.Date.Present():
		v, _ := p.Date.Get()
		e.Date = &v
	case p.Date.Clears():
		e.Date = nil
	}
	switch {
	case p.Location.Present():
		v, _ := p.Location.Get()
		e.Location = &v
	case p.Location.Clears():
		e.Location = nil
	}
	if p.SubjectIDs.Set {
		v, _ := p.SubjectIDs.Get()
		e.SubjectIDs = v
	}
	if p.Notes.Set {
		v, _ := p.Notes.Get()
		e.Notes = v
	}
}

// dedupe drops repeats and blanks, keeping first-seen order.
func dedupe[T ~string](ids []T) []T {
	if ids == nil {
		return nil
	}
	seen := make(map[T]bool, len(ids))
	out := make([]T, 0, len(ids))
	for _, id := range ids {
		id = T(strings.TrimSpace(string(id)))
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, id)
	}
	return out
}

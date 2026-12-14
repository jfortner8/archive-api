package httpapi

import (
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/jfortner8/archive-api/internal/domain"
	"github.com/jfortner8/archive-api/internal/httpapi/gen"
)

func (s *Server) listEvents(w http.ResponseWriter, r *http.Request) error {
	member, _ := memberFrom(r.Context())

	for name := range r.URL.Query() {
		return errBadRequest(fmt.Sprintf("unknown query parameter %q", name))
	}

	events, err := s.Store.ListEvents(r.Context(), member.ArchiveID)
	if err != nil {
		return err
	}
	out := make([]gen.Event, 0, len(events))
	for i := range events {
		out = append(out, toGenEvent(&events[i]))
	}
	return writeJSON(w, http.StatusOK, struct {
		Data []gen.Event `json:"data"`
	}{Data: out})
}

func (s *Server) getEvent(w http.ResponseWriter, r *http.Request) error {
	member, _ := memberFrom(r.Context())

	event, err := s.Store.GetEvent(r.Context(), member.ArchiveID, domain.EventID(r.PathValue("eventId")))
	if err != nil {
		return err
	}
	return writeEvent(w, http.StatusOK, &event)
}

func (s *Server) createEvent(w http.ResponseWriter, r *http.Request) error {
	member, _ := memberFrom(r.Context())

	var body gen.EventCreate
	if err := readJSON(r, &body); err != nil {
		return err
	}

	event := &domain.Event{
		ID:        domain.NewEventID(),
		ArchiveID: member.ArchiveID,
		Type:      domain.EventType(body.Type),
		Title:     body.Title,
		Date:      fromGenDate(body.Date),
		Location:  fromGenLocation(body.Location),
	}
	if body.SubjectIds != nil {
		event.SubjectIDs = toSubjectIDs(*body.SubjectIds)
	}
	if body.Notes != nil {
		event.Notes = *body.Notes
	}

	if err := s.Store.CreateEvent(r.Context(), event); err != nil {
		return err
	}
	return writeEvent(w, http.StatusCreated, event)
}

var eventPatchFields = map[string]bool{
	"type": true, "title": true, "date": true, "location": true, "subjectIds": true, "notes": true,
}

func (s *Server) patchEvent(w http.ResponseWriter, r *http.Request) error {
	member, _ := memberFrom(r.Context())

	ifVersion, err := parseIfMatch(r)
	if err != nil {
		return err
	}

	raw := map[string]json.RawMessage{}
	if err := readJSON(r, &raw); err != nil {
		return err
	}
	for name := range raw {
		if !eventPatchFields[name] {
			return errBadRequest(fmt.Sprintf("unknown field %q", name))
		}
	}

	patch, err := buildEventPatch(raw)
	if err != nil {
		return err
	}

	event, err := s.Store.PatchEvent(r.Context(), member.ArchiveID, domain.EventID(r.PathValue("eventId")), patch, ifVersion)
	if err != nil {
		return err
	}
	return writeEvent(w, http.StatusOK, &event)
}

func buildEventPatch(raw map[string]json.RawMessage) (domain.EventPatch, error) {
	var patch domain.EventPatch

	decode := func(field string, into any) (bool, error) {
		value, ok := raw[field]
		if !ok {
			return false, nil
		}
		if string(value) == "null" {
			return true, nil
		}
		if err := json.Unmarshal(value, into); err != nil {
			return false, errBadRequest(fmt.Sprintf("%s is not valid", field))
		}
		return true, nil
	}

	// Type and title have no empty state, so null is refused rather than
	// read as a clear.
	if value, ok := raw["type"]; ok {
		var t *string
		if err := json.Unmarshal(value, &t); err != nil || t == nil {
			return patch, errBadRequest("type is not valid")
		}
		patch.Type = domain.SetTo(domain.EventType(*t))
	}
	if value, ok := raw["title"]; ok {
		var title *string
		if err := json.Unmarshal(value, &title); err != nil || title == nil {
			return patch, errBadRequest("title is not valid")
		}
		patch.Title = domain.SetTo(*title)
	}

	var date gen.ArchiveDate
	if present, err := decode("date", &date); err != nil {
		return patch, err
	} else if present {
		if d := fromGenDate(&date); d != nil && date.Kind != "" {
			patch.Date = domain.SetTo(*d)
		} else {
			patch.Date = domain.Clear[domain.ArchiveDate]()
		}
	}

	var location gen.ArchiveLocation
	if present, err := decode("location", &location); err != nil {
		return patch, err
	} else if present {
		if location.Label != "" {
			patch.Location = domain.SetTo(*fromGenLocation(&location))
		} else {
			patch.Location = domain.Clear[domain.Location]()
		}
	}

	var subjectIDs []string
	if present, err := decode("subjectIds", &subjectIDs); err != nil {
		return patch, err
	} else if present {
		patch.SubjectIDs = domain.SetTo(toSubjectIDs(subjectIDs))
	}

	var notes string
	if present, err := decode("notes", &notes); err != nil {
		return patch, err
	} else if present {
		patch.Notes = domain.SetTo(notes)
	}

	return patch, nil
}

func (s *Server) deleteEvent(w http.ResponseWriter, r *http.Request) error {
	member, _ := memberFrom(r.Context())

	ifVersion, err := parseIfMatch(r)
	if err != nil {
		return err
	}
	if err := s.Store.DeleteEvent(r.Context(), member.ArchiveID, domain.EventID(r.PathValue("eventId")), ifVersion); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func writeEvent(w http.ResponseWriter, status int, event *domain.Event) error {
	w.Header().Set("ETag", etagFor(event.Version))
	return writeJSON(w, status, toGenEvent(event))
}

func toSubjectIDs(ids []string) []domain.SubjectID {
	out := make([]domain.SubjectID, 0, len(ids))
	for _, id := range ids {
		out = append(out, domain.SubjectID(id))
	}
	return out
}

func toEventIDs(ids []string) []domain.EventID {
	out := make([]domain.EventID, 0, len(ids))
	for _, id := range ids {
		out = append(out, domain.EventID(id))
	}
	return out
}

func fromEventIDs(ids []domain.EventID) *[]string {
	if len(ids) == 0 {
		return nil
	}
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		out = append(out, string(id))
	}
	return &out
}

func toGenEvent(e *domain.Event) gen.Event {
	subjects := make([]string, 0, len(e.SubjectIDs))
	for _, id := range e.SubjectIDs {
		subjects = append(subjects, string(id))
	}
	return gen.Event{
		Id:             string(e.ID),
		ArchiveId:      string(e.ArchiveID),
		Type:           gen.EventType(e.Type),
		Title:          e.Title,
		Date:           toGenDate(e.Date),
		DateNormalized: toGenDateNormalized(e.DateNorm),
		Location:       toGenLocation(e.Location),
		SubjectIds:     subjects,
		Notes:          optional(e.Notes),
		CreatedAt:      e.CreatedAt,
		UpdatedAt:      e.UpdatedAt,
	}
}

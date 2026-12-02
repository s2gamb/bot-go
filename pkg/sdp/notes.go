package sdp

import (
	"context"
	"fmt"
	"net/url"
)

// Note represents an internal or public note attached to an SDP request.
type Note struct {
	ID                  string       `json:"id,omitempty"`
	Description         *string      `json:"description,omitempty"`
	ShowToRequester     bool         `json:"show_to_requester,omitempty"`
	NotifyTechnician    bool         `json:"notify_technician,omitempty"`
	MarkFirstResponse   bool         `json:"mark_first_response,omitempty"`
	AddToLinkedRequests bool         `json:"add_to_linked_requests,omitempty"`
	HasAttachments      bool         `json:"has_attachments,omitempty"`
	AddedBy             *UserRef     `json:"added_by,omitempty"`
	AddedTime           *SDPTime     `json:"added_time,omitempty"`
	CreatedBy           *UserRef     `json:"created_by,omitempty"`
	CreatedTime         *SDPTime     `json:"created_time,omitempty"`
	LastUpdatedBy       *UserRef     `json:"last_updated_by,omitempty"`
	LastUpdatedTime     *SDPTime     `json:"last_updated_time,omitempty"`
	Attachments         []Attachment `json:"attachments,omitempty"`
}

// SingleNoteResponse wraps GET/POST /api/v3/requests/{request_id}/notes/{id}.
type SingleNoteResponse struct {
	ResponseStatus FlexibleResponseStatus `json:"response_status"`
	Note           Note                   `json:"note"`
}

// NoteListResponse wraps GET /api/v3/requests/{request_id}/notes.
type NoteListResponse struct {
	ResponseStatus FlexibleResponseStatus `json:"response_status"`
	ListInfo       ListInfo               `json:"list_info"`
	Notes          []Note                 `json:"notes"`
}

// ListNotes fetches the notes associated with a request via GET /api/v3/requests/{request_id}/notes.
func (s *RequestsService) ListNotes(ctx context.Context, requestID string, opts *ListOptions) (*NoteListResponse, error) {
	queryParams, err := encodeListOptions(opts)
	if err != nil {
		return nil, err
	}

	path := fmt.Sprintf("/api/v3/requests/%s/notes", url.PathEscape(requestID))
	var resp NoteListResponse
	if err := s.client.get(ctx, path, queryParams, &resp); err != nil {
		return nil, err
	}

	return &resp, nil
}

// GetNote fetches a single note (including full HTML description and attachments) via
// GET /api/v3/requests/{request_id}/notes/{note_id}.
func (s *RequestsService) GetNote(ctx context.Context, requestID, noteID string) (*Note, error) {
	path := fmt.Sprintf("/api/v3/requests/%s/notes/%s", url.PathEscape(requestID), url.PathEscape(noteID))
	var resp SingleNoteResponse
	if err := s.client.get(ctx, path, nil, &resp); err != nil {
		return nil, err
	}

	return &resp.Note, nil
}

// AddNote creates a new note on a request via POST /api/v3/requests/{request_id}/notes.
func (s *RequestsService) AddNote(ctx context.Context, requestID string, note any) (*Note, error) {
	path := fmt.Sprintf("/api/v3/requests/%s/notes", url.PathEscape(requestID))
	payload := map[string]any{
		"note": note,
	}

	var resp SingleNoteResponse
	if err := s.client.post(ctx, path, payload, &resp); err != nil {
		return nil, err
	}

	return &resp.Note, nil
}

package sdp

import (
	"context"
	"fmt"
	"net/url"
)

// Status represents a request status returned by SDP /api/v3/statuses endpoints.
type Status struct {
	ID           string `json:"id,omitempty"`
	Name         string `json:"name,omitempty"`
	InternalName string `json:"internal_name,omitempty"`
	Description  string `json:"description,omitempty"`
	Color        string `json:"color,omitempty"`
	InProgress   bool   `json:"in_progress,omitempty"`
	Deleted      bool   `json:"deleted,omitempty"`
	StopTimer    bool   `json:"stop_timer,omitempty"`
	Prominent    bool   `json:"prominent,omitempty"`
}

// SingleStatusResponse wraps GET /api/v3/statuses/{id}.
type SingleStatusResponse struct {
	ResponseStatus FlexibleResponseStatus `json:"response_status"`
	Status         Status                 `json:"status"`
}

// StatusListResponse wraps GET /api/v3/statuses.
type StatusListResponse struct {
	ResponseStatus FlexibleResponseStatus `json:"response_status"`
	ListInfo       ListInfo               `json:"list_info"`
	Statuses       []Status               `json:"statuses"`
}

// StatusesService handles communication with the statuses-related methods of the SDP API.
type StatusesService struct {
	client *Client
}

// NewStatusesService creates a new StatusesService.
func NewStatusesService(client *Client) *StatusesService {
	return &StatusesService{client: client}
}

// List fetches request statuses matching ListOptions.
func (s *StatusesService) List(ctx context.Context, opts *ListOptions) (*StatusListResponse, error) {
	queryParams, err := encodeListOptions(opts)
	if err != nil {
		return nil, err
	}

	var resp StatusListResponse
	if err := s.client.get(ctx, "/api/v3/statuses", queryParams, &resp); err != nil {
		return nil, err
	}

	return &resp, nil
}

// Get fetches a single request status by ID.
func (s *StatusesService) Get(ctx context.Context, id string) (*Status, error) {
	path := fmt.Sprintf("/api/v3/statuses/%s", url.PathEscape(id))
	var resp SingleStatusResponse
	if err := s.client.get(ctx, path, nil, &resp); err != nil {
		return nil, err
	}
	return &resp.Status, nil
}

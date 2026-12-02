package sdp

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

// ResponseStatus represents a status item returned by SDP APIs.
type ResponseStatus struct {
	StatusCode int               `json:"status_code"`
	Status     string            `json:"status"`
	Messages   []ResponseMessage `json:"messages,omitempty"`
}

// UnmarshalJSON decodes ResponseStatus while tolerating status_code returned as either
// a JSON integer (2000) or string ("2000").
func (s *ResponseStatus) UnmarshalJSON(data []byte) error {
	var raw struct {
		StatusCode json.RawMessage   `json:"status_code"`
		Status     string            `json:"status"`
		Messages   []ResponseMessage `json:"messages,omitempty"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	s.StatusCode = unmarshalFlexibleInt(raw.StatusCode)
	s.Status = raw.Status
	s.Messages = raw.Messages
	return nil
}

// ResponseMessage represents error or info messages in ResponseStatus.
type ResponseMessage struct {
	StatusCode int    `json:"status_code,omitempty"`
	Field      string `json:"field,omitempty"`
	Type       string `json:"type,omitempty"`
	Message    string `json:"message,omitempty"`
}

// UnmarshalJSON decodes ResponseMessage while tolerating status_code returned as either
// a JSON integer (4001) or string ("4001").
func (m *ResponseMessage) UnmarshalJSON(data []byte) error {
	var raw struct {
		StatusCode json.RawMessage `json:"status_code"`
		Field      json.RawMessage `json:"field"`
		Type       string          `json:"type"`
		Message    string          `json:"message"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	m.StatusCode = unmarshalFlexibleInt(raw.StatusCode)
	m.Field = unmarshalFlexibleString(raw.Field)
	m.Type = raw.Type
	m.Message = raw.Message
	return nil
}

func unmarshalFlexibleInt(raw json.RawMessage) int {
	s := strings.TrimSpace(unmarshalFlexibleString(raw))
	if s == "" {
		return 0
	}
	n, err := strconv.Atoi(s)
	if err != nil {
		return 0
	}
	return n
}

// FlexibleResponseStatus unmarshals both a single status object {"status_code": ...}
// and an array of status objects [{"status_code": ...}], which SDP alternates between.
type FlexibleResponseStatus []ResponseStatus

func (f *FlexibleResponseStatus) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		*f = nil
		return nil
	}

	// Case 1: JSON array e.g. [{"status_code": 2000, ...}]
	if trimmed[0] == '[' {
		var list []ResponseStatus
		if err := json.Unmarshal(trimmed, &list); err != nil {
			return fmt.Errorf("failed to unmarshal status array: %w", err)
		}
		*f = list
		return nil
	}

	// Case 2: Single JSON object e.g. {"status_code": 2000, ...}
	var single ResponseStatus
	if err := json.Unmarshal(trimmed, &single); err != nil {
		return fmt.Errorf("failed to unmarshal single status: %w", err)
	}
	*f = []ResponseStatus{single}
	return nil
}

// IsSuccess returns true if the status indicates success (status_code 2000).
func (f FlexibleResponseStatus) IsSuccess() bool {
	if len(f) == 0 {
		return false
	}
	for _, s := range f {
		if s.StatusCode != 2000 && s.Status != "success" {
			return false
		}
	}
	return true
}

// ListInfo holds pagination metadata returned by list endpoints.
type ListInfo struct {
	HasMoreRows bool `json:"has_more_rows"`
	StartIndex  int  `json:"start_index"`
	Page        int  `json:"page"`
	RowCount    int  `json:"row_count"`
}

// UnmarshalJSON decodes ListInfo while tolerating numeric/boolean fields returned as JSON strings
// (e.g. "start_index": "1", "row_count": "100", "has_more_rows": "false").
func (l *ListInfo) UnmarshalJSON(data []byte) error {
	var raw struct {
		HasMoreRows json.RawMessage `json:"has_more_rows"`
		StartIndex  json.RawMessage `json:"start_index"`
		Page        json.RawMessage `json:"page"`
		RowCount    json.RawMessage `json:"row_count"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	l.HasMoreRows = unmarshalFlexibleBool(raw.HasMoreRows)
	l.StartIndex = unmarshalFlexibleInt(raw.StartIndex)
	l.Page = unmarshalFlexibleInt(raw.Page)
	l.RowCount = unmarshalFlexibleInt(raw.RowCount)
	return nil
}

func unmarshalFlexibleBool(raw json.RawMessage) bool {
	s := strings.ToLower(strings.TrimSpace(unmarshalFlexibleString(raw)))
	return s == "true" || s == "1"
}

// SDPTime captures SDP's timestamp structure where epoch millis is returned as a string or number.
type SDPTime struct {
	DisplayValue string `json:"display_value"`
	Value        string `json:"value"` // Unix timestamp in milliseconds as string
}

// UnmarshalJSON decodes SDPTime while tolerating both string and numeric epoch values.
func (t *SDPTime) UnmarshalJSON(data []byte) error {
	var raw struct {
		DisplayValue string          `json:"display_value"`
		Value        json.RawMessage `json:"value"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	t.DisplayValue = raw.DisplayValue
	t.Value = unmarshalFlexibleString(raw.Value)
	return nil
}

func unmarshalFlexibleString(raw json.RawMessage) string {
	s := strings.TrimSpace(string(raw))
	if s == "" || s == "null" {
		return ""
	}
	if len(s) >= 2 && s[0] == '"' && s[len(s)-1] == '"' {
		var str string
		if err := json.Unmarshal(raw, &str); err == nil {
			return str
		}
	}
	return s
}

// Ref represents a common {id, name} reference object in SDP.
type Ref struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// StatusRef represents the ticket status along with UI color.
type StatusRef struct {
	Ref
	Color string `json:"color,omitempty"`
}

// TemplateRef represents ticket template metadata.
type TemplateRef struct {
	Ref
	IsServiceTemplate bool `json:"is_service_template"`
}

// ProfilePic represents user profile picture info.
type ProfilePic struct {
	ContentURL string `json:"content-url"`
}

// Department represents department details.
type Department struct {
	Ref
	Deleted bool `json:"deleted"`
	Site    *Ref `json:"site,omitempty"`
}

// UserRef represents requester, technician, or creator details.
type UserRef struct {
	Ref
	EmailID    *string     `json:"email_id,omitempty"`
	Mobile     *string     `json:"mobile,omitempty"`
	Phone      *string     `json:"phone,omitempty"`
	IsVIPUser  bool        `json:"is_vipuser"`
	Site       *Ref        `json:"site,omitempty"`
	Department *Department `json:"department,omitempty"`
	ProfilePic *ProfilePic `json:"profile_pic,omitempty"`
}

// Resolution represents resolution content and attachments.
type Resolution struct {
	Content               *string      `json:"content"`
	ResolutionAttachments []Attachment `json:"resolution_attachments,omitempty"`
}

// AttachmentSize captures SDP's attachment size, which may be returned as a
// {display_value, value} object, a string, or a number.
type AttachmentSize struct {
	DisplayValue string `json:"display_value,omitempty"`
	Value        string `json:"value,omitempty"`
}

// String returns the human-readable size if available, falling back to the raw value.
func (s AttachmentSize) String() string {
	if s.DisplayValue != "" {
		return s.DisplayValue
	}
	return s.Value
}

// UnmarshalJSON decodes AttachmentSize from an object, string, or number.
func (s *AttachmentSize) UnmarshalJSON(data []byte) error {
	trimmed := strings.TrimSpace(string(data))
	if trimmed == "" || trimmed == "null" {
		*s = AttachmentSize{}
		return nil
	}

	if trimmed[0] == '{' {
		var raw struct {
			DisplayValue string          `json:"display_value"`
			Value        json.RawMessage `json:"value"`
		}
		if err := json.Unmarshal(data, &raw); err != nil {
			return err
		}
		s.DisplayValue = raw.DisplayValue
		s.Value = unmarshalFlexibleString(raw.Value)
		return nil
	}

	s.DisplayValue = ""
	s.Value = unmarshalFlexibleString(data)
	return nil
}

// Attachment represents an attached file.
type Attachment struct {
	ID           string          `json:"id"`
	Name         string          `json:"name"`
	Size         *AttachmentSize `json:"size,omitempty"`
	ContentType  string          `json:"content_type,omitempty"`
	ContentURL   string          `json:"content_url,omitempty"`
	Module       string          `json:"module,omitempty"`
	AttachedBy   *UserRef        `json:"attached_by,omitempty"`
	AttachedTime *SDPTime        `json:"attached_time,omitempty"`
}

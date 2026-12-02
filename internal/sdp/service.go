package sdp

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/s2gamb/bot-go/pkg/sdp"
)

// Service wraps sdp-go clients for identity lookup (via service token) and per-technician ticket queries.
type Service struct {
	baseURL        string
	telegramField  string
	httpClient     *http.Client
	downloadClient *http.Client
	serviceClient  *sdp.Client
	statuses       *StatusRegistry
}

// NewService creates a new SupportCenter Plus service wrapper.
func NewService(baseURL, serviceToken, telegramField string, insecureTLS bool) (*Service, error) {
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if baseURL == "" {
		return nil, errors.New("sdp: baseURL is required")
	}
	if serviceToken == "" {
		return nil, errors.New("sdp: serviceToken is required")
	}
	if telegramField == "" {
		return nil, errors.New("sdp: telegramField is required")
	}

	transport := http.DefaultTransport.(*http.Transport).Clone()
	if insecureTLS {
		transport.TLSClientConfig = &tls.Config{InsecureSkipVerify: true} //nolint:gosec // Explicitly requested via SDP_INSECURE_TLS for on-prem self-signed certs
	}

	httpClient := &http.Client{
		Timeout:   15 * time.Second,
		Transport: transport,
	}

	downloadClient := &http.Client{
		Timeout: downloadTimeout,
		Transport: &maxBytesRoundTripper{
			base:     transport,
			maxBytes: MaxTelegramDocumentBytes,
		},
	}

	svcClient, err := sdp.NewClient(
		baseURL,
		sdp.WithAuthToken(serviceToken),
		sdp.WithHTTPClient(httpClient),
	)
	if err != nil {
		return nil, fmt.Errorf("sdp: init service client: %w", err)
	}

	return &Service{
		baseURL:        baseURL,
		telegramField:  telegramField,
		httpClient:     httpClient,
		downloadClient: downloadClient,
		serviceClient:  svcClient,
	}, nil
}

// BaseURL returns the configured SupportCenter Plus base URL (without trailing slash).
func (s *Service) BaseURL() string {
	if s == nil {
		return ""
	}
	return s.baseURL
}

// SetStatusRegistry attaches instance-specific ticket and task status definitions to the service.
func (s *Service) SetStatusRegistry(reg *StatusRegistry) {
	s.statuses = reg
}

// Statuses returns the configured StatusRegistry (may be nil if not configured).
func (s *Service) Statuses() *StatusRegistry {
	if s == nil {
		return nil
	}
	return s.statuses
}

// ClientForToken creates an sdp.Client authenticated with a specific technician's authtoken.
func (s *Service) ClientForToken(userToken string) (*sdp.Client, error) {
	return sdp.NewClient(
		s.baseURL,
		sdp.WithAuthToken(userToken),
		sdp.WithHTTPClient(s.httpClient),
	)
}

// FindTechnicianByTelegramID looks up a technician in SupportCenter Plus whose configured
// Telegram User ID field matches telegramUserID. Uses the service token.
func (s *Service) FindTechnicianByTelegramID(ctx context.Context, telegramUserID int64) (*sdp.DefaultTechnician, error) {
	val := strconv.FormatInt(telegramUserID, 10)
	return s.serviceClient.Technicians.FindByField(ctx, s.telegramField, val)
}

// ValidateTechnicianToken verifies that a technician's authtoken is valid by executing
// a minimal read request against SupportCenter Plus.
func (s *Service) ValidateTechnicianToken(ctx context.Context, userToken string) error {
	cli, err := s.ClientForToken(userToken)
	if err != nil {
		return err
	}
	_, err = cli.Requests.List(ctx, &sdp.ListOptions{
		Page:     1,
		RowCount: 1,
	})
	return err
}

// TechnicianGroupMapping represents a technician's membership in a support group.
type TechnicianGroupMapping struct {
	SDPTechnicianID  string
	SupportGroupID   string
	SupportGroupName string
}

// FetchTechnicianGroups fetches all non-deleted support groups via the service token
// and returns the technician-to-group memberships.
func (s *Service) FetchTechnicianGroups(ctx context.Context) ([]TechnicianGroupMapping, error) {
	var mappings []TechnicianGroupMapping
	page := 1
	const rowCount = 100

	for {
		listResp, err := s.serviceClient.SupportGroups.List(ctx, &sdp.ListOptions{
			Page:     page,
			RowCount: rowCount,
		})
		if err != nil {
			return nil, fmt.Errorf("list support groups (page %d): %w", page, err)
		}

		for _, g := range listResp.SupportGroups {
			if g.Deleted || g.ID == "" {
				continue
			}
			detail, err := s.serviceClient.SupportGroups.Get(ctx, g.ID)
			if err != nil {
				return nil, fmt.Errorf("get support group %s (%s): %w", g.ID, g.Name, err)
			}
			if detail.Deleted {
				continue
			}
			for _, tech := range detail.Technicians {
				if tech.ID == "" {
					continue
				}
				mappings = append(mappings, TechnicianGroupMapping{
					SDPTechnicianID:  tech.ID,
					SupportGroupID:   detail.ID,
					SupportGroupName: detail.Name,
				})
			}
		}

		if !listResp.ListInfo.HasMoreRows {
			break
		}
		page++
	}

	return mappings, nil
}

// ListRequests queries tickets using the technician's own authtoken so SupportCenter enforces effective RBAC.
func (s *Service) ListRequests(
	ctx context.Context,
	userToken string,
	filter FilterKind,
	techID string,
	groupIDs []string,
	page, perPage int,
) (*sdp.RequestListResponse[map[string]any], error) {
	if filter == FilterMyGroups && len(groupIDs) == 0 {
		return &sdp.RequestListResponse[map[string]any]{}, nil
	}

	cli, err := s.ClientForToken(userToken)
	if err != nil {
		return nil, err
	}

	opts := BuildListOptions(filter, techID, groupIDs, s.statuses.ExcludedOpenTicketStatuses(), page, perPage)
	return cli.Requests.List(ctx, opts)
}

// GetRequest fetches a single ticket by ID using the technician's own authtoken.
func (s *Service) GetRequest(ctx context.Context, userToken string, ticketID string) (*sdp.DefaultRequest, error) {
	cli, err := s.ClientForToken(userToken)
	if err != nil {
		return nil, err
	}

	return cli.Requests.Get(ctx, ticketID)
}

// ListTasks fetches tasks associated with a ticket using the technician's own authtoken.
func (s *Service) ListTasks(
	ctx context.Context,
	userToken string,
	ticketID string,
	page, perPage int,
) (*sdp.TaskListResponse[map[string]any], error) {
	if page < 1 {
		page = 1
	}
	if perPage < 1 {
		perPage = 8
	}

	cli, err := s.ClientForToken(userToken)
	if err != nil {
		return nil, err
	}

	return cli.Requests.ListTasks(ctx, ticketID, &sdp.ListOptions{
		Page:     page,
		RowCount: perPage,
	})
}

// GetTask fetches a single task associated with a ticket using the technician's own authtoken.
func (s *Service) GetTask(ctx context.Context, userToken, ticketID, taskID string) (*sdp.DefaultTask, error) {
	cli, err := s.ClientForToken(userToken)
	if err != nil {
		return nil, err
	}

	return cli.Requests.GetTask(ctx, ticketID, taskID)
}

// SupportRepInfo represents an active SupportCenter Plus technician with a non-empty login_name.
type SupportRepInfo struct {
	SDPTechnicianID string
	Name            string
	LoginName       string
}

// FetchSupportReps fetches all active SupportCenter Plus technicians with a non-empty login_name
// via the service token.
func (s *Service) FetchSupportReps(ctx context.Context) ([]SupportRepInfo, error) {
	var reps []SupportRepInfo
	page := 1
	const rowCount = 100

	for {
		listResp, err := s.serviceClient.Technicians.List(ctx, &sdp.ListOptions{
			Page:     page,
			RowCount: rowCount,
		})
		if err != nil {
			return nil, fmt.Errorf("list technicians (page %d): %w", page, err)
		}

		for _, tech := range listResp.Technicians {
			id := strings.TrimSpace(tech.ID)
			login := strings.TrimSpace(tech.LoginName)
			if id == "" || login == "" {
				continue
			}
			if status := strings.TrimSpace(tech.Status); status != "" && !strings.EqualFold(status, "ACTIVE") {
				continue
			}
			name := strings.TrimSpace(tech.Name)
			if name == "" {
				name = login
			}
			reps = append(reps, SupportRepInfo{
				SDPTechnicianID: id,
				Name:            name,
				LoginName:       login,
			})
		}

		if !listResp.ListInfo.HasMoreRows {
			break
		}
		page++
	}

	return reps, nil
}

// FetchStatuses fetches all non-deleted request statuses via sdp-go's StatusesService using the service token.
func (s *Service) FetchStatuses(ctx context.Context) ([]SyncedStatus, error) {
	var (
		result     []SyncedStatus
		seenIDs    = make(map[string]struct{})
		startIndex = 1
	)
	const rowCount = 100

	for {
		listResp, err := s.serviceClient.Statuses.List(ctx, &sdp.ListOptions{
			StartIndex: startIndex,
			RowCount:   rowCount,
		})
		if err != nil {
			return nil, fmt.Errorf("list statuses (start_index %d): %w", startIndex, err)
		}

		for _, st := range listResp.Statuses {
			if st.Deleted {
				continue
			}
			id := strings.TrimSpace(st.ID)
			name := strings.TrimSpace(st.Name)
			if id == "" || name == "" {
				continue
			}
			if _, dup := seenIDs[id]; dup {
				continue
			}
			seenIDs[id] = struct{}{}
			result = append(result, SyncedStatus{
				ID:           id,
				Name:         name,
				InternalName: strings.TrimSpace(st.InternalName),
				Description:  strings.TrimSpace(st.Description),
				Color:        strings.TrimSpace(st.Color),
				InProgress:   st.InProgress,
				StopTimer:    st.StopTimer,
				Prominent:    st.Prominent,
			})
		}

		if !listResp.ListInfo.HasMoreRows || len(listResp.Statuses) == 0 {
			break
		}
		startIndex += len(listResp.Statuses)
	}

	return result, nil
}

// CreateTask creates a new task under a ticket using the technician's own authtoken,
// assigning it to ownerTechID with the configured initial task status (if any).
// Note: SupportCenter Plus inherits the account from the parent request and rejects "account" as read-only.
func (s *Service) CreateTask(
	ctx context.Context,
	userToken string,
	ticketID string,
	title string,
	ownerTechID string,
) (*sdp.DefaultTask, error) {
	cli, err := s.ClientForToken(userToken)
	if err != nil {
		return nil, err
	}

	payload := map[string]any{
		"title": title,
	}
	if initialStatus := s.statuses.TaskInitialStatus(); initialStatus != "" {
		payload["status"] = map[string]any{
			"name": initialStatus,
		}
	}
	if ownerTechID != "" {
		payload["owner"] = map[string]any{
			"id": ownerTechID,
		}
	}

	return cli.Requests.CreateTask(ctx, ticketID, payload)
}

// UpdateTaskOwner updates (or clears, when ownerTechID == "") the owner of a request task
// using the technician's own authtoken.
func (s *Service) UpdateTaskOwner(
	ctx context.Context,
	userToken string,
	ticketID string,
	taskID string,
	ownerTechID string,
) (*sdp.DefaultTask, error) {
	cli, err := s.ClientForToken(userToken)
	if err != nil {
		return nil, err
	}

	var ownerVal any
	if strings.TrimSpace(ownerTechID) != "" {
		ownerVal = map[string]any{"id": strings.TrimSpace(ownerTechID)}
	}
	payload := map[string]any{
		"owner": ownerVal,
	}

	return cli.Requests.UpdateTask(ctx, ticketID, taskID, payload)
}

// UpdateTaskStatus updates the status of a request task using the technician's own authtoken.
func (s *Service) UpdateTaskStatus(
	ctx context.Context,
	userToken string,
	ticketID string,
	taskID string,
	statusName string,
) (*sdp.DefaultTask, error) {
	cli, err := s.ClientForToken(userToken)
	if err != nil {
		return nil, err
	}

	payload := map[string]any{
		"status": map[string]any{
			"name": statusName,
		},
	}

	return cli.Requests.UpdateTask(ctx, ticketID, taskID, payload)
}

// UpdateTaskDescription updates the description of a request task using the technician's own authtoken.
func (s *Service) UpdateTaskDescription(
	ctx context.Context,
	userToken string,
	ticketID string,
	taskID string,
	description string,
) (*sdp.DefaultTask, error) {
	cli, err := s.ClientForToken(userToken)
	if err != nil {
		return nil, err
	}

	payload := map[string]any{
		"description": description,
	}

	return cli.Requests.UpdateTask(ctx, ticketID, taskID, payload)
}

// CompleteTaskWithDescription sets a task's description and marks its status as the configured completed status
// in a single PUT request using the technician's own authtoken.
func (s *Service) CompleteTaskWithDescription(
	ctx context.Context,
	userToken string,
	ticketID string,
	taskID string,
	description string,
) (*sdp.DefaultTask, error) {
	completedStatus := s.statuses.TaskCompletedStatus()
	if completedStatus == "" {
		return nil, errors.New("sdp: completed task status is not configured")
	}

	cli, err := s.ClientForToken(userToken)
	if err != nil {
		return nil, err
	}

	payload := map[string]any{
		"description": description,
		"status": map[string]any{
			"name": completedStatus,
		},
	}

	return cli.Requests.UpdateTask(ctx, ticketID, taskID, payload)
}

// DeleteTask deletes a request task using the technician's own authtoken.
func (s *Service) DeleteTask(ctx context.Context, userToken, ticketID, taskID string) error {
	cli, err := s.ClientForToken(userToken)
	if err != nil {
		return err
	}

	return cli.Requests.DeleteTask(ctx, ticketID, taskID)
}

// TicketWebURL returns the direct SupportCenter Plus web UI URL for a ticket ID.
func (s *Service) TicketWebURL(ticketID string) string {
	return fmt.Sprintf("%s/WorkOrder.do?woMode=viewWO&woID=%s", s.baseURL, url.QueryEscape(ticketID))
}

// IsAuthError reports whether err is a SupportCenter authentication or authorization error.
func IsAuthError(err error) bool {
	var apiErr *sdp.APIError
	if !errors.As(err, &apiErr) {
		return false
	}
	if apiErr.HTTPStatusCode == http.StatusUnauthorized || apiErr.HTTPStatusCode == http.StatusForbidden {
		return true
	}
	for _, st := range apiErr.ResponseStatus {
		for _, m := range st.Messages {
			msg := strings.ToLower(m.Message)
			if strings.Contains(msg, "unable to authenticate") ||
				strings.Contains(msg, "support rep key") ||
				strings.Contains(msg, "invalid authtoken") ||
				strings.Contains(msg, "authentication failed") {
				return true
			}
		}
	}
	return false
}

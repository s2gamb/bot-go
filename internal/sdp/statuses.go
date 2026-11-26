package sdp

import "strings"

// Ticket status names as configured in the SupportCenter Plus instance.
const (
	StatusOpen             = "Открыта"
	StatusAssigned         = "Назначена"
	StatusInProgress       = "В работе"
	StatusTesting          = "Тестирование"
	StatusScheduled        = "Запланирована"
	StatusOnHold           = "Приостановлена"
	StatusWaitingInfo      = "Ожидание информации"
	StatusPendingApproval  = "На согласовании"
	StatusDeveloperRequest = "Запрос разработчикам"
	StatusResolved         = "Решена"
	StatusCompleted        = "Выполнена"
	StatusClosed           = "Закрыта"
	StatusCancelled        = "Отменена"
)

// TaskStatusOption represents a selectable task status and its compact callback code.
type TaskStatusOption struct {
	Code string
	Name string
}

// TaskStatuses returns the ordered list of assignable SupportCenter Plus task statuses.
func TaskStatuses() []TaskStatusOption {
	return []TaskStatusOption{
		{Code: "op", Name: StatusOpen},
		{Code: "ip", Name: StatusInProgress},
		{Code: "oh", Name: StatusOnHold},
		{Code: "cm", Name: StatusCompleted},
		{Code: "cl", Name: StatusClosed},
		{Code: "cn", Name: StatusCancelled},
	}
}

// ParseTaskStatusCode resolves a compact status code to its SupportCenter Plus status name.
func ParseTaskStatusCode(code string) (string, bool) {
	for _, opt := range TaskStatuses() {
		if opt.Code == code {
			return opt.Name, true
		}
	}
	return "", false
}

// IsTaskTerminalStatus reports whether statusName represents a completed, closed, or cancelled task.
func IsTaskTerminalStatus(statusName string) bool {
	name := strings.TrimSpace(statusName)
	return strings.EqualFold(name, StatusCompleted) ||
		strings.EqualFold(name, StatusClosed) ||
		strings.EqualFold(name, StatusCancelled)
}

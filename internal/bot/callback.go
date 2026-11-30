package bot

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/s2gamb/bot-go/internal/sdp"
)

const (
	CallbackNoop         = "noop"
	CallbackMediaClose   = "mc"
	PrefixList           = "l:"
	PrefixListAction     = "c:"
	PrefixFilterPicker   = "fp:"
	PrefixDetail         = "d:"
	PrefixDetailAction   = "a:"
	listRefreshSuffix    = "r"
	maxCallbackDataBytes = 64
)

// EncodeListCallback builds callback_data for displaying a paginated request list.
func EncodeListCallback(filter sdp.FilterKind, page int) string {
	return EncodeListCallbackWithReturn(filter, page, 0)
}

// EncodeListRefreshCallback builds callback_data for explicitly refreshing a paginated request list ("l:<filter>:<page>:r").
func EncodeListRefreshCallback(filter sdp.FilterKind, page int) string {
	if page < 1 {
		page = 1
	}
	return truncateCallback(fmt.Sprintf("%s%s:%d:%s", PrefixList, sdp.ParseFilterKind(string(filter)), page, listRefreshSuffix))
}

// EncodeListCallbackWithReturn builds callback_data for displaying a paginated request list
// with an optional returnPage ("l:<filter>:<page>:<returnPage>" when returnPage > 1).
func EncodeListCallbackWithReturn(filter sdp.FilterKind, page, returnPage int) string {
	if page < 1 {
		page = 1
	}
	if returnPage > 1 {
		return truncateCallback(fmt.Sprintf("%s%s:%d:%d", PrefixList, sdp.ParseFilterKind(string(filter)), page, returnPage))
	}
	return truncateCallback(fmt.Sprintf("%s%s:%d", PrefixList, sdp.ParseFilterKind(string(filter)), page))
}

// DecodeListCallback parses "l:<filter>:<page>[:<returnPage>|r]".
func DecodeListCallback(data string) (sdp.FilterKind, int, bool) {
	filter, page, _, _, ok := DecodeListCallbackFull(data)
	return filter, page, ok
}

// DecodeListCallbackWithReturn parses "l:<filter>:<page>[:<returnPage>]".
func DecodeListCallbackWithReturn(data string) (sdp.FilterKind, int, int, bool) {
	filter, page, returnPage, refresh, ok := DecodeListCallbackFull(data)
	if !ok || refresh {
		return "", 0, 0, false
	}
	return filter, page, returnPage, true
}

// DecodeListCallbackFull parses "l:<filter>:<page>[:<returnPage>|r]".
func DecodeListCallbackFull(data string) (sdp.FilterKind, int, int, bool, bool) {
	if !strings.HasPrefix(data, PrefixList) {
		return "", 0, 0, false, false
	}
	parts := strings.Split(strings.TrimPrefix(data, PrefixList), ":")
	if len(parts) != 2 && len(parts) != 3 {
		return "", 0, 0, false, false
	}
	page, err := strconv.Atoi(parts[1])
	if err != nil || page < 1 {
		return "", 0, 0, false, false
	}
	var (
		returnPage int
		refresh    bool
	)
	if len(parts) == 3 {
		if parts[2] == listRefreshSuffix {
			refresh = true
		} else {
			rp, err := strconv.Atoi(parts[2])
			if err != nil || rp < 2 {
				return "", 0, 0, false, false
			}
			returnPage = rp
		}
	}
	return sdp.ParseFilterKind(parts[0]), page, returnPage, refresh, true
}

// EncodeFilterPickerCallback builds callback_data for opening the inline Filter Picker dialog.
func EncodeFilterPickerCallback(currentFilter sdp.FilterKind, page int) string {
	if page < 1 {
		page = 1
	}
	return truncateCallback(fmt.Sprintf("%s%s:%d", PrefixFilterPicker, sdp.ParseFilterKind(string(currentFilter)), page))
}

// DecodeFilterPickerCallback parses "fp:<filter>:<page>".
func DecodeFilterPickerCallback(data string) (sdp.FilterKind, int, bool) {
	if !strings.HasPrefix(data, PrefixFilterPicker) {
		return "", 0, false
	}
	parts := strings.Split(strings.TrimPrefix(data, PrefixFilterPicker), ":")
	if len(parts) != 2 {
		return "", 0, false
	}
	page, err := strconv.Atoi(parts[1])
	if err != nil || page < 1 {
		return "", 0, false
	}
	return sdp.ParseFilterKind(parts[0]), page, true
}

// EncodeDetailCallback builds callback_data for opening a ticket detail view.
func EncodeDetailCallback(ticketID string, filter sdp.FilterKind, page int) string {
	if page < 1 {
		page = 1
	}
	return truncateCallback(fmt.Sprintf("%s%s:%s:%d", PrefixDetail, ticketID, sdp.ParseFilterKind(string(filter)), page))
}

// DecodeDetailCallback parses "d:<ticketID>:<filter>:<page>".
func DecodeDetailCallback(data string) (string, sdp.FilterKind, int, bool) {
	if !strings.HasPrefix(data, PrefixDetail) {
		return "", "", 0, false
	}
	parts := strings.Split(strings.TrimPrefix(data, PrefixDetail), ":")
	if len(parts) != 3 || parts[0] == "" {
		return "", "", 0, false
	}
	page, err := strconv.Atoi(parts[2])
	if err != nil || page < 1 {
		return "", "", 0, false
	}
	return parts[0], sdp.ParseFilterKind(parts[1]), page, true
}

// EncodeActionCallback builds callback_data for a pluggable v2 detail sub-dialog action.
func EncodeActionCallback(actionID, ticketID string, filter sdp.FilterKind, page int) string {
	return EncodeActionSubCallback(actionID, ticketID, filter, page, "")
}

// EncodeActionSubCallback builds callback_data for a pluggable v2 detail sub-dialog action
// with an optional provider-specific sub-payload: "a:<actionID>:<ticketID>:<filter>:<page>[:<sub>]".
func EncodeActionSubCallback(actionID, ticketID string, filter sdp.FilterKind, page int, sub string) string {
	if page < 1 {
		page = 1
	}
	base := fmt.Sprintf("%s%s:%s:%s:%d", PrefixDetailAction, actionID, ticketID, sdp.ParseFilterKind(string(filter)), page)
	if sub != "" {
		base += ":" + sub
	}
	return truncateCallback(base)
}

// DecodeActionCallback parses "a:<actionID>:<ticketID>:<filter>:<page>[:<sub>]".
func DecodeActionCallback(data string) (actionID, ticketID string, filter sdp.FilterKind, page int, sub string, valid bool) {
	if !strings.HasPrefix(data, PrefixDetailAction) {
		return "", "", "", 0, "", false
	}
	parts := strings.SplitN(strings.TrimPrefix(data, PrefixDetailAction), ":", 5)
	if len(parts) < 4 || parts[0] == "" || parts[1] == "" {
		return "", "", "", 0, "", false
	}
	p, err := strconv.Atoi(parts[3])
	if err != nil || p < 1 {
		return "", "", "", 0, "", false
	}
	if len(parts) == 5 {
		sub = parts[4]
	}
	return parts[0], parts[1], sdp.ParseFilterKind(parts[2]), p, sub, true
}

// EncodeListActionCallback builds callback_data for a pluggable v2 ticket-list action
// (e.g., Create Ticket): "c:<actionID>:<filter>:<page>[:<sub>]".
func EncodeListActionCallback(actionID string, filter sdp.FilterKind, page int, sub string) string {
	if page < 1 {
		page = 1
	}
	base := fmt.Sprintf("%s%s:%s:%d", PrefixListAction, actionID, sdp.ParseFilterKind(string(filter)), page)
	if sub != "" {
		base += ":" + sub
	}
	return truncateCallback(base)
}

// DecodeListActionCallback parses "c:<actionID>:<filter>:<page>[:<sub>]".
func DecodeListActionCallback(data string) (actionID string, filter sdp.FilterKind, page int, sub string, valid bool) {
	if !strings.HasPrefix(data, PrefixListAction) {
		return "", "", 0, "", false
	}
	parts := strings.SplitN(strings.TrimPrefix(data, PrefixListAction), ":", 4)
	if len(parts) < 3 || parts[0] == "" {
		return "", "", 0, "", false
	}
	p, err := strconv.Atoi(parts[2])
	if err != nil || p < 1 {
		return "", "", 0, "", false
	}
	if len(parts) == 4 {
		sub = parts[3]
	}
	return parts[0], sdp.ParseFilterKind(parts[1]), p, sub, true
}

func truncateCallback(s string) string {
	if len(s) <= maxCallbackDataBytes {
		return s
	}
	return s[:maxCallbackDataBytes]
}

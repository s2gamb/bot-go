package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/s2gamb/bot-go/internal/sdp"
	"github.com/s2gamb/bot-go/internal/store"
)

func main() {
	baseURL := strings.TrimRight(strings.TrimSpace(os.Getenv("SDP_BASE_URL")), "/")
	serviceToken := strings.TrimSpace(os.Getenv("SDP_SERVICE_TOKEN"))
	dbPath := strings.TrimSpace(os.Getenv("DB_PATH"))
	if dbPath == "" {
		dbPath = "./data/bot.db"
	}

	var insecureTLS bool
	if raw := strings.TrimSpace(os.Getenv("SDP_INSECURE_TLS")); raw != "" {
		v, err := strconv.ParseBool(raw)
		if err != nil {
			log.Fatalf("invalid SDP_INSECURE_TLS %q: %v", raw, err)
		}
		insecureTLS = v
	}

	if baseURL == "" {
		log.Fatal("SDP_BASE_URL is required")
	}
	if serviceToken == "" {
		log.Fatal("SDP_SERVICE_TOKEN is required")
	}

	telegramField := strings.TrimSpace(os.Getenv("SDP_TELEGRAM_FIELD"))
	if telegramField == "" {
		telegramField = "udf_tg_id"
	}

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	sdpSvc, err := sdp.NewService(baseURL, serviceToken, telegramField, insecureTLS)
	if err != nil {
		log.Fatalf("init sdp service: %v", err)
	}

	mappings, err := sdpSvc.FetchTechnicianGroups(ctx)
	if err != nil {
		log.Fatalf("fetch technician groups: %v", err)
	}

	db, err := store.OpenSQLite(ctx, dbPath)
	if err != nil {
		log.Fatalf("open sqlite %q: %v", dbPath, err)
	}
	defer func() {
		_ = db.Close()
	}()

	rows := make([]store.TechnicianGroup, 0, len(mappings))
	groupsSeen := make(map[string]struct{})
	techsSeen := make(map[string]struct{})
	for _, m := range mappings {
		rows = append(rows, store.TechnicianGroup{
			SDPTechnicianID:  m.SDPTechnicianID,
			SupportGroupID:   m.SupportGroupID,
			SupportGroupName: m.SupportGroupName,
		})
		groupsSeen[m.SupportGroupID] = struct{}{}
		techsSeen[m.SDPTechnicianID] = struct{}{}
	}

	if err := store.NewGroupStore(db).ReplaceAll(ctx, rows); err != nil {
		log.Fatalf("save technician groups: %v", err)
	}

	fmt.Printf("Synced %d technician-group memberships (%d technicians across %d support groups) into %s\n",
		len(rows), len(techsSeen), len(groupsSeen), dbPath)

	reps, err := sdpSvc.FetchSupportReps(ctx)
	if err != nil {
		log.Fatalf("fetch support reps: %v", err)
	}
	repRows := make([]store.SupportRep, 0, len(reps))
	for _, r := range reps {
		repRows = append(repRows, store.SupportRep{
			SDPTechnicianID: r.SDPTechnicianID,
			Name:            r.Name,
			LoginName:       r.LoginName,
		})
	}
	if err := store.NewSupportRepStore(db).ReplaceAll(ctx, repRows); err != nil {
		log.Fatalf("save support reps: %v", err)
	}

	fmt.Printf("Synced %d support reps (with non-empty login_name) into %s\n", len(repRows), dbPath)

	statuses, err := sdpSvc.FetchStatuses(ctx)
	if err != nil {
		log.Fatalf("fetch request statuses: %v", err)
	}
	statusRows := make([]store.RequestStatus, 0, len(statuses))
	for _, st := range statuses {
		statusRows = append(statusRows, store.RequestStatus{
			SDPStatusID:  st.ID,
			Name:         st.Name,
			InternalName: st.InternalName,
			Description:  st.Description,
			Color:        st.Color,
			InProgress:   st.InProgress,
			StopTimer:    st.StopTimer,
			Prominent:    st.Prominent,
		})
	}
	if err := store.NewStatusStore(db).ReplaceAll(ctx, statusRows); err != nil {
		log.Fatalf("save request statuses: %v", err)
	}

	fmt.Printf("Synced %d request statuses into %s\n", len(statusRows), dbPath)
}

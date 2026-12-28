package ui

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/punt-labs/ethos/v4/internal/hook"
	"github.com/punt-labs/ethos/v4/internal/mission"
	"github.com/punt-labs/ethos/v4/internal/resolve"
)

type dashboardData struct {
	Title    string
	Counts   []countCard
	Missions []missionRow
	Notices  []string // what could not be read, shown on the page
}

type countCard struct {
	Label string
	N     int
}

type missionRow struct {
	ID        string
	Status    string
	Worker    string
	Evaluator string
	CreatedAt string
	Verdict   string
	Ticket    string
}

func (s *Server) handleDashboard(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}

	rows, notices := s.readMissionsJSONL()

	counts := map[string]int{}
	for _, row := range rows {
		counts[row.Status]++
	}

	cards := []countCard{
		{Label: "Total", N: len(rows)},
		{Label: "Closed", N: counts["closed"]},
		{Label: "Open", N: counts["open"]},
		{Label: "Failed", N: counts["failed"]},
	}
	if counts["escalated"] > 0 {
		cards = append(cards, countCard{Label: "Escalated", N: counts["escalated"]})
	}

	recent := rows
	if len(recent) > 30 {
		recent = recent[len(recent)-30:]
	}
	// Reverse so most recent is first.
	for i, j := 0, len(recent)-1; i < j; i, j = i+1, j-1 {
		recent[i], recent[j] = recent[j], recent[i]
	}

	data := dashboardData{
		Title:    "Dashboard",
		Counts:   cards,
		Missions: recent,
		Notices:  notices,
	}
	if err := s.tmpl.ExecuteTemplate(w, "dashboard.html", data); err != nil {
		http.Error(w, err.Error(), 500)
	}
}

// readMissionsJSONL returns the mission rows in missions.jsonl and a notice
// for everything it could not read: a file that cannot be opened, lines that
// do not parse (counted, the first named by number), and a scan that stopped
// early (a line longer than the scanner's buffer). A file that does not exist
// yet is not a problem. The rows read before a failure are kept.
func (s *Server) readMissionsJSONL() ([]missionRow, []string) {
	path := mission.RepoStatePath(s.storeRoot, "missions.jsonl")
	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, []string{fmt.Sprintf("could not read %s: %v", path, err)}
	}
	defer f.Close()

	var rows []missionRow
	var notices []string
	bad, firstBad, n := 0, 0, 0
	var firstErr error
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		n++
		var entry struct {
			ID        string `json:"id"`
			Status    string `json:"status"`
			Worker    string `json:"worker"`
			Evaluator string `json:"evaluator"`
			CreatedAt string `json:"created_at"`
			Verdict   string `json:"verdict"`
			Ticket    string `json:"ticket"`
		}
		if err := json.Unmarshal(sc.Bytes(), &entry); err != nil {
			if bad == 0 {
				firstBad, firstErr = n, err
			}
			bad++
			continue
		}
		rows = append(rows, missionRow{
			ID:        entry.ID,
			Status:    entry.Status,
			Worker:    entry.Worker,
			Evaluator: entry.Evaluator,
			CreatedAt: entry.CreatedAt,
			Verdict:   entry.Verdict,
			Ticket:    entry.Ticket,
		})
	}
	if bad > 0 {
		notices = append(notices, fmt.Sprintf("%s: %d line(s) did not parse and are not shown; the first is line %d: %v", path, bad, firstBad, firstErr))
	}
	if err := sc.Err(); err != nil {
		notices = append(notices, fmt.Sprintf("%s: reading stopped after line %d: %v; later missions are not shown", path, n, err))
	}
	return rows, notices
}

type missionData struct {
	Title               string
	Contract            *mission.Contract
	Delegations         []*mission.Delegation
	Results             []mission.Result
	ResultsError        string
	Reflections         []mission.ReflectionRead
	ReflectionsError    string
	Corrections         []mission.Correction
	CorrectionsError    string
	CorrectionsWarnings []string
	Events              []mission.Event
	EventsError         string
	EventsWarnings      []string
	AuditEntries        []hook.AuditView
	AuditCount          int
	Notices             []string // what could not be read, shown on the page
}

// missionStore validates configuration once for this request, with canonical
// local history at S and optional publication reads in the invoking checkout C.
func (s *Server) missionStore() (*mission.Store, error) {
	cfg, err := resolve.ConfigOf(s.storeRoot)
	if err != nil {
		return nil, err
	}
	p, err := (resolve.Located{Store: s.storeRoot, Checkout: s.repoRoot, Config: cfg}).Layout()
	if err != nil {
		return nil, err
	}
	return mission.NewRepositoryStore(p, s.globalRoot).WithArchetypeStore(hook.ArchetypeStore(s.storeRoot, s.globalRoot)), nil
}

func (s *Server) handleMission(w http.ResponseWriter, r *http.Request) {
	id := filepath.Base(strings.TrimPrefix(r.URL.Path, "/missions/"))
	if !mission.IsMissionID(id) {
		http.NotFound(w, r)
		return
	}

	store, err := s.missionStore()
	if err != nil {
		http.Error(w, fmt.Sprintf("mission policy: %v", err), http.StatusInternalServerError)
		return
	}
	policy, ok := store.RepositoryPolicy()
	if !ok {
		http.Error(w, "mission policy: repository policy unavailable", http.StatusInternalServerError)
		return
	}
	c, err := store.Load(id)
	if err != nil {
		http.Error(w, fmt.Sprintf("mission %q: %v", id, err), loadStatus(err))
		return
	}

	delegations, notices := s.loadDelegations(id)
	results, resultsErr := s.loadResults(store, id)
	events, warnings, eventsErr := s.loadEvents(store, id)

	corrections, correctionWarnings, correctionsErr := store.LoadCorrections(id)
	reflections, reflectionsErr := store.ReadReflections(id)

	// Aggregate audit entries across all delegations under this mission.
	var allAudit []hook.AuditView
	for _, d := range delegations {
		entries, aerr := hook.QueryAuditByDelegationWithPolicy(policy, s.globalSessionsDir, d.ID)
		if aerr != nil {
			notices = append(notices, fmt.Sprintf("audit entries for delegation %s could not be queried: %v", d.ID, aerr))
		}
		allAudit = append(allAudit, entries...)
	}
	sort.Slice(allAudit, func(i, j int) bool { return allAudit[i].Ts < allAudit[j].Ts })

	data := missionData{
		Title:               id,
		Contract:            c,
		Delegations:         delegations,
		Results:             results,
		Reflections:         reflections,
		Corrections:         corrections,
		CorrectionsWarnings: correctionWarnings,
		Events:              events,
		EventsWarnings:      warnings,
		AuditEntries:        allAudit,
		AuditCount:          len(allAudit),
		Notices:             notices,
	}
	if resultsErr != nil {
		data.ResultsError = resultsErr.Error()
	}
	if reflectionsErr != nil {
		data.ReflectionsError = reflectionsErr.Error()
	}
	if correctionsErr != nil {
		data.CorrectionsError = correctionsErr.Error()
	}
	if eventsErr != nil {
		data.EventsError = eventsErr.Error()
	}
	if err := s.tmpl.ExecuteTemplate(w, "mission.html", data); err != nil {
		http.Error(w, err.Error(), 500)
	}
}

// loadDelegations reads the delegation records of a mission, and returns a
// notice for each thing it could not read: the directory (a mission with no
// delegations yet is not one) and each record that would not load.
func (s *Server) loadDelegations(missionID string) ([]*mission.Delegation, []string) {
	// missionID reaches here from the URL. Only the m-YYYY-MM-DD-NNN form
	// names a mission directory; anything else cannot select another path.
	if !mission.IsMissionID(missionID) {
		return nil, []string{fmt.Sprintf("%q is not a mission id; its delegations were not read", missionID)}
	}
	dir := mission.RepoStatePath(s.storeRoot, "missions", missionID, "delegations")
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, []string{fmt.Sprintf("could not read the delegations of %s: %v", missionID, err)}
	}
	var delegations []*mission.Delegation
	var notices []string
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		recordPath := filepath.Join(dir, e.Name(), "record.yaml")
		d, loadErr := mission.LoadDelegation(recordPath)
		if loadErr != nil {
			notices = append(notices, fmt.Sprintf("delegation %s of %s is not shown: %v", e.Name(), missionID, loadErr))
			continue
		}
		d.Mission = missionID
		delegations = append(delegations, d)
	}
	return delegations, notices
}

// loadResults reads the mission's result log. The error return is
// surfaced to the caller rather than swallowed: a failure here means
// the dashboard cannot prove the mission has no results, which is
// exactly the kind of integrity signal this page exists to show.
func (s *Server) loadResults(store *mission.Store, id string) ([]mission.Result, error) {
	results, err := store.LoadResults(id)
	if err != nil {
		return nil, fmt.Errorf("loading results for mission %q: %w", id, err)
	}
	return results, nil
}

// loadEvents reads the DES-058 event union for id. The error return is
// surfaced to the caller rather than swallowed: a failure here means
// the dashboard cannot prove the mission has no events, which is
// exactly the kind of integrity signal this page exists to show. The
// warnings return is likewise surfaced rather than discarded: some
// JSONL lines can fail to decode without the whole load failing, and a
// mission log that is partially unreadable is not the same as one that
// is fully healthy — see EventsWarnings on missionData.
func (s *Server) loadEvents(store *mission.Store, id string) ([]mission.Event, []string, error) {
	events, warnings, err := store.LoadEvents(id)
	if err != nil {
		return nil, nil, fmt.Errorf("loading events for mission %q: %w", id, err)
	}
	return events, warnings, nil
}

type delegationData struct {
	Title        string
	MissionID    string
	Delegation   *mission.Delegation
	Prompt       string
	AuditEntries []hook.AuditView
	AuditCount   int
	Notices      []string // what could not be read, shown on the page
}

func (s *Server) handleDelegation(w http.ResponseWriter, r *http.Request) {
	// URL: /delegations/{missionID}/{delegationID}
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/delegations/"), "/")
	if len(parts) < 2 {
		http.NotFound(w, r)
		return
	}
	missionID, delegationID := filepath.Base(parts[0]), filepath.Base(parts[1])
	if !mission.IsMissionID(missionID) || !mission.IsDelegationID(delegationID) {
		http.NotFound(w, r)
		return
	}

	dir := mission.RepoStatePath(s.storeRoot, "missions", missionID, "delegations", delegationID)
	d, err := mission.LoadDelegation(filepath.Join(dir, "record.yaml"))
	if err != nil {
		http.Error(w, fmt.Sprintf("delegation %q: %v", delegationID, err), loadStatus(err))
		return
	}
	d.Mission = missionID

	var notices []string
	prompt := ""
	store, err := s.missionStore()
	if err != nil {
		http.Error(w, fmt.Sprintf("mission policy: %v", err), http.StatusInternalServerError)
		return
	}
	policy, ok := store.RepositoryPolicy()
	if !ok {
		http.Error(w, "mission policy: repository policy unavailable", http.StatusInternalServerError)
		return
	}
	promptData, readErr := store.LoadDelegationPrompt(missionID, delegationID)
	switch {
	case readErr == nil:
		prompt = string(promptData)
	case errors.Is(readErr, fs.ErrNotExist) && d.PromptHash != "":
		notices = append(notices, fmt.Sprintf("the prompt of %s was recorded but detail is unavailable here", delegationID))
	case !errors.Is(readErr, fs.ErrNotExist): // no hash and no prompt is not a failure
		notices = append(notices, fmt.Sprintf("the prompt of %s could not be read: %v", delegationID, readErr))
	}

	auditEntries, aerr := hook.QueryAuditByDelegationWithPolicy(policy, s.globalSessionsDir, delegationID)
	if aerr != nil {
		notices = append(notices, fmt.Sprintf("audit entries for delegation %s could not be queried: %v", delegationID, aerr))
	}
	sort.Slice(auditEntries, func(i, j int) bool { return auditEntries[i].Ts < auditEntries[j].Ts })

	data := delegationData{
		Title:        delegationID,
		MissionID:    missionID,
		Delegation:   d,
		Prompt:       prompt,
		AuditEntries: auditEntries,
		AuditCount:   len(auditEntries),
		Notices:      notices,
	}
	if err := s.tmpl.ExecuteTemplate(w, "delegation.html", data); err != nil {
		http.Error(w, err.Error(), 500)
	}
}

// loadStatus is the HTTP status for a failed load: 404 when the record is not
// there, 500 when it is there and could not be read or parsed. The message is
// the page: it says which.
func loadStatus(err error) int {
	if errors.Is(err, fs.ErrNotExist) {
		return http.StatusNotFound
	}
	return http.StatusInternalServerError
}

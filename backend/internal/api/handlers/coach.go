package handlers

import (
	"encoding/json"
	"net/http"
	"strconv"
	"time"

	"sadbot/internal/domain"
	"sadbot/internal/repository/postgres"
	"sadbot/pkg/respond"

	"github.com/google/uuid"
)

// CoachHandler serves the coach template's per-user admin panel: the profile
// the user filled, the plans/revisions they got, their training history and
// their paid quota.
type CoachHandler struct {
	users    *postgres.BotUserRepo
	events   *postgres.EventRepo
	payments *postgres.PaymentRepo
	configs  *postgres.ConfigRepo
}

func NewCoachHandler(users *postgres.BotUserRepo, events *postgres.EventRepo, payments *postgres.PaymentRepo, configs *postgres.ConfigRepo) *CoachHandler {
	return &CoachHandler{users: users, events: events, payments: payments, configs: configs}
}

// CoachPlanEntry is one generated plan (new or revision).
type CoachPlanEntry struct {
	At   string `json:"at"`
	Kind string `json:"kind"` // "new" | "revision"
	Note string `json:"note,omitempty"`
	Plan string `json:"plan"`
}

// CoachProgramEntry is one analysed old program (photo/PDF).
type CoachProgramEntry struct {
	Name    string `json:"name,omitempty"`
	At      string `json:"at,omitempty"`
	Summary string `json:"summary"`
}

// CoachUserSummary is the row shown in the coach users table.
type CoachUserSummary struct {
	UserID           int64        `json:"user_id"`
	TelegramID       int64        `json:"telegram_id"`
	Platform         string       `json:"platform"`
	Username         *string      `json:"username,omitempty"`
	FirstName        *string      `json:"first_name,omitempty"`
	LastName         *string      `json:"last_name,omitempty"`
	IsBlocked        bool         `json:"is_blocked"`
	FirstSeenAt      time.Time    `json:"first_seen_at"`
	LastSeenAt       time.Time    `json:"last_seen_at"`
	Step             string       `json:"step"`
	Profile          coachProfile `json:"profile"`
	HasPlan          bool         `json:"has_plan"`
	PlanCount        int          `json:"plan_count"`
	RevisionCount    int          `json:"revision_count"`
	FreePlansUsed    int          `json:"free_plans_used"`
	FreePlanLimit    int          `json:"free_plan_limit"`
	PlanCredits      int          `json:"plan_credits"`
	RevisionsUsed    int          `json:"revisions_used"`
	RevisionLimit    int          `json:"revision_limit"`
	RevisionCredits  int          `json:"revision_credits"`
	PrevProgramCount int          `json:"prev_program_count"`
	LastPlanAt       string       `json:"last_plan_at,omitempty"`
	LastPlanKind     string       `json:"last_plan_kind,omitempty"`
	// MemberCount is how many people this user manages (1 for the classic
	// single-person row, including rows written before multi-person support).
	MemberCount  int    `json:"member_count"`
	ActiveMember string `json:"active_member,omitempty"`
}

// coachProfile mirrors state.data.profile.
type coachProfile struct {
	Gender    string  `json:"gender,omitempty"`
	Age       int     `json:"age,omitempty"`
	Height    int     `json:"height,omitempty"`
	Weight    float64 `json:"weight,omitempty"`
	Goal      string  `json:"goal,omitempty"`
	Activity  string  `json:"activity,omitempty"`
	Days      int     `json:"days,omitempty"`
	Equipment string  `json:"equipment,omitempty"`
	Sport     string  `json:"sport,omitempty"`
	Level     string  `json:"level,omitempty"`
	Health    string  `json:"health,omitempty"`
}

// CoachMember is one person the user manages (themselves, a spouse, a child).
// Only the active member's data is mirrored in the flat summary fields; the
// rest live in state.data.members.
type CoachMember struct {
	ID               string              `json:"id"`
	Name             string              `json:"name"`
	Active           bool                `json:"active"`
	Status           string              `json:"status"` // "plan" | "ready" | "empty"
	Profile          coachProfile        `json:"profile"`
	HasPlan          bool                `json:"has_plan"`
	CurrentPlan      string              `json:"current_plan,omitempty"`
	PlanHistory      []CoachPlanEntry    `json:"plan_history"`
	PreviousPrograms []CoachProgramEntry `json:"previous_programs"`
	PlanCount        int                 `json:"plan_count"`
	RevisionCount    int                 `json:"revision_count"`
	RevisionsUsed    int                 `json:"revisions_used"`
	RevisionLimit    int                 `json:"revision_limit"`
	PrevProgramCount int                 `json:"prev_program_count"`
	LastPlanAt       string              `json:"last_plan_at,omitempty"`
	LastPlanKind     string              `json:"last_plan_kind,omitempty"`
}

// CoachUserDetail is the drawer payload.
type CoachUserDetail struct {
	CoachUserSummary
	CurrentPlan      string                `json:"current_plan"`
	PlanHistory      []CoachPlanEntry      `json:"plan_history"`
	PreviousPrograms []CoachProgramEntry   `json:"previous_programs"`
	Members          []CoachMember         `json:"members"`
	Payments         []domain.Payment      `json:"payments"`
	Events           []domain.BotUserEvent `json:"events"`
}

// Users lists the coach users with a compact summary.
func (h *CoachHandler) Users(w http.ResponseWriter, r *http.Request) {
	botID, ok := botIDParam(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	page, _ := strconv.Atoi(q.Get("page"))
	size, _ := strconv.Atoi(q.Get("size"))
	f := postgres.UserFilter{Query: q.Get("q"), Page: page, Size: size}
	if v := q.Get("from"); v != "" {
		f.From = &v
	}
	if v := q.Get("to"); v != "" {
		f.To = &v
	}
	res, err := h.users.List(r.Context(), botID, f)
	if err != nil {
		respond.Error(w, http.StatusInternalServerError, err.Error())
		return
	}
	free, maxRev, _ := h.limits(r, botID)
	rows := make([]CoachUserSummary, 0, len(res.Users))
	for i := range res.Users {
		rows = append(rows, coachSummary(&res.Users[i], free, maxRev))
	}
	respond.JSON(w, http.StatusOK, map[string]any{"users": rows, "total": res.Total})
}

// UserDetail returns the full per-user coach view.
func (h *CoachHandler) UserDetail(w http.ResponseWriter, r *http.Request) {
	botID, userID, ok := adminUserID(w, r)
	if !ok {
		return
	}
	u, err := h.users.GetByID(r.Context(), botID, userID)
	if err != nil {
		respond.Error(w, http.StatusNotFound, "کاربر یافت نشد")
		return
	}
	free, maxRev, _ := h.limits(r, botID)
	summary, detail := coachParse(u, free, maxRev)
	if h.events != nil {
		if events, err := h.events.ListByUser(r.Context(), botID, userID, 60); err == nil {
			detail.Events = events
		}
	}
	if h.payments != nil {
		if payments, err := h.payments.ListByUser(r.Context(), botID, userID, 20); err == nil {
			detail.Payments = payments
		}
	}
	detail.CoachUserSummary = summary
	respond.JSON(w, http.StatusOK, detail)
}

// GrantCredits comps a plan or a revision pack to one user.
func (h *CoachHandler) GrantCredits(w http.ResponseWriter, r *http.Request) {
	botID, userID, ok := adminUserID(w, r)
	if !ok {
		return
	}
	var in struct {
		Kind string `json:"kind"`
		N    int    `json:"n"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		respond.Error(w, http.StatusBadRequest, "درخواست نامعتبر است")
		return
	}
	if in.Kind != "plan" && in.Kind != "revisions" {
		respond.Error(w, http.StatusBadRequest, "نوع اعتبار نامعتبر است")
		return
	}
	if in.N == 0 {
		in.N = 1
	}
	if in.N < -1000 || in.N > 1000 {
		respond.Error(w, http.StatusBadRequest, "تعداد نامعتبر است")
		return
	}
	total, err := h.users.AddCoachCredits(r.Context(), botID, userID, in.Kind, in.N)
	if err != nil {
		respond.Error(w, http.StatusBadRequest, err.Error())
		return
	}
	respond.JSON(w, http.StatusOK, map[string]any{"total": total})
}

// limits reads the bot's effective quota settings (fallbacks match the
// template defaults).
func (h *CoachHandler) limits(r *http.Request, botID uuid.UUID) (free, maxRev, pack int) {
	free, maxRev, pack = 2, 2, 10
	if h.configs == nil {
		return
	}
	cfg, err := h.configs.Get(r.Context(), botID)
	if err != nil || cfg == nil {
		return
	}
	var m map[string]any
	if json.Unmarshal(cfg.Prices, &m) != nil {
		return
	}
	get := func(key string, def int) int {
		switch v := m[key].(type) {
		case float64:
			return int(v)
		case int:
			return v
		}
		return def
	}
	free = get("coach_free_plans", free)
	maxRev = get("coach_max_revisions", maxRev)
	pack = get("coach_revision_pack_size", pack)
	return
}

func coachSummary(u *domain.BotEndUser, freeLimit, maxRev int) CoachUserSummary {
	s, _ := coachParse(u, freeLimit, maxRev)
	return s
}

func coachParse(u *domain.BotEndUser, freeLimit, maxRev int) (CoachUserSummary, CoachUserDetail) {
	s := CoachUserSummary{
		UserID:        u.ID,
		TelegramID:    u.TelegramID,
		Platform:      u.Platform,
		Username:      u.Username,
		FirstName:     u.FirstName,
		LastName:      u.LastName,
		IsBlocked:     u.IsBlocked,
		FirstSeenAt:   u.FirstSeenAt,
		LastSeenAt:    u.LastSeenAt,
		FreePlanLimit: freeLimit,
		MemberCount:   1,
	}
	d := CoachUserDetail{
		PlanHistory:      []CoachPlanEntry{},
		PreviousPrograms: []CoachProgramEntry{},
		Members:          []CoachMember{},
		Payments:         []domain.Payment{},
		Events:           []domain.BotUserEvent{},
	}

	var root map[string]any
	if len(u.State) > 0 {
		_ = json.Unmarshal(u.State, &root)
	}
	data, _ := root["data"].(map[string]any)
	if data == nil {
		return s, d
	}
	if step, _ := data["step"].(string); step != "" {
		s.Step = step
	}

	// Active member: the flat fields are authoritative. The stored snapshot in
	// members is only written on switch/save, so a plan generated a minute ago
	// may not be in it yet — never show a stale copy for the live person.
	active := coachReadMember(data, maxRev)
	activeID := coachStr(data["active_member"])

	// Parked members. A row written before multi-person support has no list;
	// it still behaves as a single person (the bot migrates it on next use).
	parked := coachMemberList(data)
	if len(parked) > 0 {
		s.MemberCount = len(parked)
		for _, m := range parked {
			id := coachStr(m["id"])
			isActive := id == activeID
			view := coachReadMember(m, maxRev)
			if isActive {
				view = active
			}
			cm := CoachMember{
				ID:               id,
				Name:             coachStr(m["name"]),
				Active:           isActive,
				Status:           view.status,
				Profile:          view.profile,
				HasPlan:          view.hasPlan,
				CurrentPlan:      view.plan,
				PlanHistory:      view.planHistory,
				PreviousPrograms: view.previousPrograms,
				PlanCount:        len(view.plans()),
				RevisionCount:    view.revisions(),
				RevisionsUsed:    view.revisionsUsed,
				RevisionLimit:    view.revisionLimit,
				PrevProgramCount: len(view.previousPrograms),
				LastPlanAt:       view.lastPlanAt,
				LastPlanKind:     view.lastPlanKind,
			}
			if cm.Profile.Gender == "" && cm.Profile.Age == 0 {
				cm.Status = "empty"
			}
			if isActive {
				s.ActiveMember = cm.Name
			}
			d.Members = append(d.Members, cm)
		}
	}

	// The summary row describes the active member.
	s.Profile = active.profile
	s.HasPlan = active.hasPlan
	s.RevisionLimit = active.revisionLimit
	s.PlanCount = len(active.planHistory)
	s.RevisionCount = 0
	for _, e := range active.planHistory {
		if e.Kind == "revision" {
			s.RevisionCount++
		}
	}
	s.PlanCount -= s.RevisionCount
	s.PrevProgramCount = len(active.previousPrograms)
	s.LastPlanAt, s.LastPlanKind = active.lastPlanAt, active.lastPlanKind
	d.CurrentPlan = active.plan
	d.PlanHistory = active.planHistory
	d.PreviousPrograms = active.previousPrograms

	// Quotas belong to the Telegram user and are shared by every member.
	quotas, _ := data["quotas"].(map[string]any)
	s.FreePlansUsed = coachInt(quotas["free_plans_used"])
	s.PlanCredits = coachInt(quotas["plan_credits"])
	s.RevisionCredits = coachInt(quotas["revision_credits"])
	s.RevisionLimit = maxRev + s.RevisionCredits

	// The revision counter moved from the shared quota map to the member.
	s.RevisionsUsed = active.revisionsUsed
	if s.RevisionsUsed == 0 {
		if legacy := coachInt(quotas["revisions_used"]); legacy > 0 {
			s.RevisionsUsed = legacy
		}
	}
	// Lifetime counters are exact; the per-plan history is capped.
	if n := coachInt(quotas["total_plans"]); n > s.PlanCount {
		s.PlanCount = n
	}
	if n := coachInt(quotas["total_revisions"]); n > s.RevisionCount {
		s.RevisionCount = n
	}
	return s, d
}

// coachMemberView is one member as the panel shows them.
type coachMemberView struct {
	profile          coachProfile
	status           string
	hasPlan          bool
	plan             string
	planHistory      []CoachPlanEntry
	previousPrograms []CoachProgramEntry
	revisionsUsed    int
	revisionLimit    int
	lastPlanAt       string
	lastPlanKind     string
}

func (v coachMemberView) plans() []CoachPlanEntry {
	out := []CoachPlanEntry{}
	for _, e := range v.planHistory {
		if e.Kind != "revision" {
			out = append(out, e)
		}
	}
	return out
}

func (v coachMemberView) revisions() int {
	n := 0
	for _, e := range v.planHistory {
		if e.Kind == "revision" {
			n++
		}
	}
	return n
}

// coachMemberList reads state.data.members in either JSON shape.
func coachMemberList(data map[string]any) []map[string]any {
	out := []map[string]any{}
	switch list := data["members"].(type) {
	case []any:
		for _, item := range list {
			if m, ok := item.(map[string]any); ok && coachStr(m["id"]) != "" {
				out = append(out, m)
			}
		}
	case []map[string]any:
		for _, m := range list {
			if coachStr(m["id"]) != "" {
				out = append(out, m)
			}
		}
	}
	return out
}

// coachReadMember extracts one person's panel view from their state fields.
func coachReadMember(m map[string]any, maxRev int) coachMemberView {
	v := coachMemberView{
		planHistory:      []CoachPlanEntry{},
		previousPrograms: []CoachProgramEntry{},
		revisionLimit:    maxRev,
	}
	if m == nil {
		v.status = "empty"
		return v
	}
	if profile, ok := m["profile"].(map[string]any); ok {
		v.profile = coachProfile{
			Gender:    coachStr(profile["gender"]),
			Age:       coachInt(profile["age"]),
			Height:    coachInt(profile["height"]),
			Weight:    coachFloat(profile["weight"]),
			Goal:      coachStr(profile["goal"]),
			Activity:  coachStr(profile["activity"]),
			Days:      coachInt(profile["days"]),
			Equipment: coachStr(profile["equipment"]),
			Sport:     coachStr(profile["sport"]),
			Level:     coachStr(profile["level"]),
			Health:    coachStr(profile["health"]),
		}
	}
	if plan, _ := m["plan"].(string); plan != "" {
		v.hasPlan = true
		v.plan = plan
	}
	v.revisionsUsed = coachInt(m["revisions_used"])

	// previous programs: legacy []string or []{name,at,summary}
	if list, ok := m["previous_programs"].([]any); ok {
		for _, item := range list {
			switch item := item.(type) {
			case string:
				v.previousPrograms = append(v.previousPrograms, CoachProgramEntry{Summary: item})
			case map[string]any:
				summary := coachStr(item["summary"])
				if summary == "" {
					continue
				}
				v.previousPrograms = append(v.previousPrograms, CoachProgramEntry{
					Name: coachStr(item["name"]), At: coachStr(item["at"]), Summary: summary,
				})
			}
		}
	}
	if list, ok := m["plan_history"].([]any); ok {
		for _, item := range list {
			e, ok := item.(map[string]any)
			if !ok {
				continue
			}
			v.planHistory = append(v.planHistory, CoachPlanEntry{
				At:   coachStr(e["at"]),
				Kind: coachStr(e["kind"]),
				Note: coachStr(e["note"]),
				Plan: coachStr(e["plan"]),
			})
		}
	}
	if n := len(v.planHistory); n > 0 {
		v.lastPlanAt, v.lastPlanKind = v.planHistory[n-1].At, v.planHistory[n-1].Kind
	}

	p := v.profile
	complete := p.Gender != "" && p.Age > 0 && p.Height > 0 && p.Weight > 0 &&
		p.Goal != "" && p.Activity != "" && p.Days > 0 && p.Equipment != "" &&
		p.Sport != "" && p.Level != "" && p.Health != ""
	switch {
	case v.hasPlan:
		v.status = "plan"
	case complete:
		v.status = "ready"
	default:
		v.status = "empty"
	}
	return v
}

func coachStr(v any) string {
	s, _ := v.(string)
	return s
}

func coachInt(v any) int {
	switch n := v.(type) {
	case float64:
		return int(n)
	case int:
		return n
	case int64:
		return int(n)
	}
	return 0
}

func coachFloat(v any) float64 {
	switch n := v.(type) {
	case float64:
		return n
	case int:
		return float64(n)
	case int64:
		return float64(n)
	}
	return 0
}

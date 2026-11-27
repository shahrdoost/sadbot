package handlers

import (
	"encoding/json"
	"testing"

	"sadbot/internal/domain"
)

// coachState builds a BotEndUser whose state.data is the decoded map.
func coachState(t *testing.T, data map[string]any) *domain.BotEndUser {
	t.Helper()
	raw, err := json.Marshal(map[string]any{"scene": "coach", "data": data})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return &domain.BotEndUser{State: raw}
}

func TestCoachParseSingleLegacyUser(t *testing.T) {
	// A row written before multi-person support: no members list at all.
	u := coachState(t, map[string]any{
		"step": "main",
		"plan": "برنامهٔ تست",
		"profile": map[string]any{
			"gender": "مرد", "age": float64(28), "height": float64(175),
			"weight": 72.5, "goal": "عضله‌سازی", "activity": "فعال",
			"days": float64(4), "equipment": "باشگاه", "sport": "بدنسازی",
			"level": "متوسط", "health": "سالم",
		},
		"plan_history": []any{
			map[string]any{"kind": "new", "at": "2026-11-26T08:00:00Z", "plan": "قدیمی"},
			map[string]any{"kind": "revision", "at": "2026-11-26T09:00:00Z", "plan": "برنامهٔ تست"},
		},
		"quotas": map[string]any{
			"free_plans_used": float64(1), "plan_credits": float64(0),
			"revision_credits": float64(5), "revisions_used": float64(1),
			"total_plans": float64(3), "total_revisions": float64(4),
		},
	})

	s, d := coachParse(u, 2, 2)

	if s.MemberCount != 1 {
		t.Fatalf("member_count = %d, want 1 for a legacy row", s.MemberCount)
	}
	if len(d.Members) != 0 {
		t.Fatalf("legacy row should not invent members, got %d", len(d.Members))
	}
	if !s.HasPlan || d.CurrentPlan != "برنامهٔ تست" {
		t.Fatalf("active plan = %q", d.CurrentPlan)
	}
	// the counter moved to the member but old rows still keep it in quotas
	if s.RevisionsUsed != 1 {
		t.Errorf("revisions_used = %d, want 1 (legacy fallback)", s.RevisionsUsed)
	}
	if s.RevisionLimit != 2+5 {
		t.Errorf("revision_limit = %d, want 7", s.RevisionLimit)
	}
	// lifetime counters win over the capped history
	if s.PlanCount != 3 {
		t.Errorf("plan_count = %d, want 3", s.PlanCount)
	}
	if s.RevisionCount != 4 {
		t.Errorf("revision_count = %d, want 4", s.RevisionCount)
	}
}

func TestCoachParseMultiMember(t *testing.T) {
	u := coachState(t, map[string]any{
		"step":           "main",
		"active_member":  "bbb",
		"plan":           "برنامهٔ مریم",
		"revisions_used": float64(1),
		"profile": map[string]any{
			"gender": "زن", "age": float64(34), "height": float64(165),
			"weight": 60.0, "goal": "کاهش وزن", "activity": "کم‌تحرک",
			"days": float64(3), "equipment": "وزن بدن", "sport": "یوگا",
			"level": "مبتدی", "health": "ندارم",
		},
		"members": []any{
			map[string]any{
				"id": "aaa", "name": "خودم",
				"plan":    "برنامهٔ خودم",
				"profile": map[string]any{"gender": "مرد", "age": float64(28), "height": float64(175), "weight": 72.5, "goal": "عضله‌سازی", "activity": "فعال", "days": float64(4), "equipment": "باشگاه", "sport": "بدنسازی", "level": "متوسط", "health": "سالم"},
				"plan_history": []any{
					map[string]any{"kind": "new", "at": "2026-11-26T08:00:00Z", "plan": "برنامهٔ خودم"},
				},
				"revisions_used": float64(2),
			},
			map[string]any{
				"id": "bbb", "name": "مریم",
				// stale snapshot: the live flat fields must win
				"plan": "",
			},
		},
		"quotas": map[string]any{
			"free_plans_used": float64(2), "plan_credits": float64(1),
			"revision_credits": float64(0), "total_plans": float64(2),
		},
	})

	s, d := coachParse(u, 2, 2)

	if s.MemberCount != 2 {
		t.Fatalf("member_count = %d, want 2", s.MemberCount)
	}
	if len(d.Members) != 2 {
		t.Fatalf("members = %d, want 2", len(d.Members))
	}
	if s.ActiveMember != "مریم" {
		t.Errorf("active_member = %q, want مریم", s.ActiveMember)
	}
	// the summary row describes the active person, using the live flat plan
	if s.Profile.Gender != "زن" || s.Profile.Age != 34 {
		t.Errorf("summary profile = %+v", s.Profile)
	}
	if !s.HasPlan || d.CurrentPlan != "برنامهٔ مریم" {
		t.Errorf("active plan = %q, want the live flat plan", d.CurrentPlan)
	}
	if s.RevisionsUsed != 1 {
		t.Errorf("revisions_used = %d, want the active member's 1", s.RevisionsUsed)
	}

	// first member keeps its own plan, profile and revision counter
	var self, mariam *CoachMember
	for i := range d.Members {
		switch d.Members[i].ID {
		case "aaa":
			self = &d.Members[i]
		case "bbb":
			mariam = &d.Members[i]
		}
	}
	if self == nil || mariam == nil {
		t.Fatalf("members missing: %+v", d.Members)
	}
	if self.Active || !mariam.Active {
		t.Errorf("active flags: self=%v mariam=%v", self.Active, mariam.Active)
	}
	if self.CurrentPlan != "برنامهٔ خودم" {
		t.Errorf("self plan = %q", self.CurrentPlan)
	}
	if self.RevisionsUsed != 2 {
		t.Errorf("self revisions_used = %d, want 2", self.RevisionsUsed)
	}
	if self.Status != "plan" || mariam.Status != "plan" {
		t.Errorf("statuses: self=%q mariam=%q", self.Status, mariam.Status)
	}
	// shared quota remains per Telegram user
	if s.FreePlansUsed != 2 || s.PlanCredits != 1 {
		t.Errorf("quotas = %d/%d", s.FreePlansUsed, s.PlanCredits)
	}
}

func TestCoachParseMemberStatuses(t *testing.T) {
	u := coachState(t, map[string]any{
		"members": []any{
			map[string]any{"id": "a", "name": "کامل", "profile": map[string]any{
				"gender": "مرد", "age": float64(30), "height": float64(180),
				"weight": 80.0, "goal": "عضله‌سازی", "activity": "فعال",
				"days": float64(4), "equipment": "باشگاه", "sport": "بدنسازی",
				"level": "متوسط", "health": "سالم",
			}},
			map[string]any{"id": "b", "name": "ناقص", "profile": map[string]any{
				"gender": "زن", "age": float64(20),
			}},
		},
	})
	_, d := coachParse(u, 2, 2)
	if len(d.Members) != 2 {
		t.Fatalf("members = %d", len(d.Members))
	}
	if d.Members[0].Status != "ready" {
		t.Errorf("complete profile status = %q, want ready", d.Members[0].Status)
	}
	if d.Members[1].Status != "empty" {
		t.Errorf("partial profile status = %q, want empty", d.Members[1].Status)
	}
}

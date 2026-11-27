package coach

import (
	"encoding/json"
	"strings"
	"testing"

	"sadbot/internal/domain"
	"sadbot/internal/engine"
)

// --- multi-member helpers --------------------------------------------------

func membersState(t *testing.T, users *memUsers) []map[string]any {
	t.Helper()
	out := []map[string]any{}
	list, _ := stateDataOf(t, users)["members"].([]any)
	for _, item := range list {
		if m, ok := item.(map[string]any); ok {
			out = append(out, m)
		}
	}
	return out
}

func memberIDAt(t *testing.T, users *memUsers, i int) string {
	t.Helper()
	list := membersState(t, users)
	if i >= len(list) {
		t.Fatalf("member %d missing (have %d)", i, len(list))
	}
	id, _ := list[i]["id"].(string)
	return id
}

func addMemberUI(t *testing.T, eng *engine.Engine, sender *recSender, bot *domain.Bot, name string) {
	t.Helper()
	sendUpdate(eng, sender, bot, cbUpdate("act:coach:member:add"))
	send(eng, sender, bot, name)
}

// answerRest fills the remaining onboarding fields for the active member,
// assuming gender was not answered yet.
func answerRest(t *testing.T, eng *engine.Engine, sender *recSender, bot *domain.Bot) {
	t.Helper()
	send(eng, sender, bot, "👩 زن")
	send(eng, sender, bot, "۳۴")
	send(eng, sender, bot, "۱۶۵")
	send(eng, sender, bot, "۶۰")
	send(eng, sender, bot, "🔥 کاهش وزن")
	send(eng, sender, bot, "🪑 کم‌تحرک (پشت میز)")
	send(eng, sender, bot, "۳ روز")
	send(eng, sender, bot, "🤸 فقط وزن بدن")
	send(eng, sender, bot, "🧘 یوگا / پیلاتس")
	send(eng, sender, bot, "🟢 مبتدی")
	send(eng, sender, bot, labelProgramsSkip)
	send(eng, sender, bot, "ندارم")
	send(eng, sender, bot, labelConfirm)
}

// --- tests ----------------------------------------------------------------

// A row written before members existed must keep working: the first read
// migrates it into a single member called «خودم» without losing the plan.
func TestLegacyStateMigratesToSingleMember(t *testing.T) {
	stub := &llmStub{reply: func(int, string) string { return "برنامهٔ تست" }}
	eng, sender, users, bot := newFixture(t, stub)

	onboard(t, eng, sender, bot, "ندارم")

	// Simulate a pre-members row: the member list did not exist yet.
	mutateData(t, users, func(d map[string]any) {
		delete(d, "members")
		delete(d, "active_member")
	})

	send(eng, sender, bot, "/start")

	members := membersState(t, users)
	if len(members) != 1 {
		t.Fatalf("members = %d, want 1 after migration", len(members))
	}
	if name, _ := members[0]["name"].(string); name != selfMemberName {
		t.Fatalf("migrated member name = %q, want %q", name, selfMemberName)
	}
	if plan, _ := members[0]["plan"].(string); !strings.Contains(plan, "برنامهٔ تست") {
		t.Fatalf("plan lost during migration: %q", plan)
	}
	// One member keeps the single-user behavior: no chooser, no prefix.
	if !strings.Contains(sender.last().Text, "منوی اصلی") {
		t.Fatalf("start menu = %q", sender.last().Text)
	}
	if strings.Contains(sender.last().Text, "عضو فعال") {
		t.Fatalf("single member should not show an active-member line: %q", sender.last().Text)
	}
}

func TestAddMemberStartsItsOwnOnboarding(t *testing.T) {
	stub := &llmStub{reply: func(int, string) string { return "برنامهٔ اول" }}
	eng, sender, users, bot := newFixture(t, stub)

	onboard(t, eng, sender, bot, "ندارم")
	selfPlan := pStr(stateDataOf(t, users), "plan")

	addMemberUI(t, eng, sender, bot, "مریم")

	// The new person is active and starts from gender, not from the old plan.
	if !strings.Contains(sender.allText(), "اضافه شد") {
		t.Fatalf("add confirmation missing:\n%s", sender.allText())
	}
	if !strings.Contains(sender.last().Text, "جنسیتت چیه") {
		t.Fatalf("new member onboarding = %q", sender.last().Text)
	}
	if got := pStr(stateDataOf(t, users), "plan"); got != "" {
		t.Fatalf("new member inherited a plan: %q", got)
	}
	if got := pStr(profileOf(&engine.BotContext{State: map[string]any{"data": stateDataOf(t, users)}}), "gender"); got != "" {
		t.Fatalf("new member inherited a profile: %q", got)
	}
	// The old member's plan is parked, not deleted.
	members := membersState(t, users)
	if len(members) != 2 {
		t.Fatalf("members = %d, want 2", len(members))
	}
	if plan, _ := members[0]["plan"].(string); plan != selfPlan {
		t.Fatalf("self plan after add = %q, want %q", plan, selfPlan)
	}
}

func TestMyPlanAsksWhosePlan(t *testing.T) {
	stub := &llmStub{reply: func(int, string) string { return "برنامهٔ تست" }}
	eng, sender, users, bot := newFixture(t, stub)

	onboard(t, eng, sender, bot, "ندارم")
	addMemberUI(t, eng, sender, bot, "مریم")

	send(eng, sender, bot, labelMyPlan)

	out := sender.last().Text
	if !strings.Contains(out, "برنامهٔ کی رو می‌خوای") {
		t.Fatalf("plan chooser missing its question:\n%s", out)
	}
	for _, want := range []string{"خودم", "مریم"} {
		if !strings.Contains(out, want) {
			t.Errorf("chooser missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "برنامهٔ تست") {
		t.Fatalf("chooser must not dump a plan:\n%s", out)
	}
	kbd := string(sender.last().KBD)
	if !strings.Contains(kbd, "act:coach:member:plan:") {
		t.Fatalf("chooser buttons missing:\n%s", kbd)
	}

	// Picking a person opens that person's screen.
	sendUpdate(eng, sender, bot, cbUpdate("act:coach:member:plan:"+memberIDAt(t, users, 0)))
	if !strings.Contains(sender.allText(), "برنامهٔ تست") {
		t.Fatalf("self plan not shown after choosing:\n%s", sender.allText())
	}
	if got := activeName(t, users); got != selfMemberName {
		t.Fatalf("active member = %q, want %q", got, selfMemberName)
	}
}

func activeName(t *testing.T, users *memUsers) string {
	t.Helper()
	id, _ := stateDataOf(t, users)["active_member"].(string)
	for _, m := range membersState(t, users) {
		if mid, _ := m["id"].(string); mid == id {
			name, _ := m["name"].(string)
			return name
		}
	}
	return ""
}

// Each member has its own plan and its own revision allowance; the free-plan
// quota stays per Telegram user (that is what they pay for).
func TestMemberPlansAndRevisionsAreIndependent(t *testing.T) {
	calls := 0
	stub := &llmStub{reply: func(int, string) string {
		calls++
		switch calls {
		case 1:
			return "برنامهٔ خودم"
		case 2:
			return "برنامهٔ مریم"
		default:
			return "برنامهٔ اصلاح‌شدهٔ خودم"
		}
	}}
	eng, sender, users, bot := newFixture(t, stub)

	onboard(t, eng, sender, bot, "ندارم")

	addMemberUI(t, eng, sender, bot, "مریم")
	answerRest(t, eng, sender, bot)
	if !strings.Contains(sender.allText(), "برنامهٔ مریم") {
		t.Fatalf("second member plan not generated:\n%s", sender.allText())
	}

	// Both plans exist side by side.
	members := membersState(t, users)
	if len(members) != 2 {
		t.Fatalf("members = %d, want 2", len(members))
	}
	// The active member (مریم) lives in the flat fields.
	if plan, _ := stateDataOf(t, users)["plan"].(string); plan != "برنامهٔ مریم" {
		t.Fatalf("active plan = %q", plan)
	}
	if plan, _ := members[0]["plan"].(string); plan != "برنامهٔ خودم" {
		t.Fatalf("self plan = %q", plan)
	}
	// Free plans are shared: two onboardings used both.
	if got := quotaOf(t, users, "free_plans_used"); got != 2 {
		t.Fatalf("free_plans_used = %d, want 2 (shared quota)", got)
	}

	// Revision on the second member must not touch the first one's budget.
	send(eng, sender, bot, labelEditPlan)
	send(eng, sender, bot, "زانو درد دارم")
	if got := revisionsOf(t, users); got != 1 {
		t.Fatalf("second member revisions_used = %d, want 1", got)
	}

	sendUpdate(eng, sender, bot, cbUpdate("act:coach:member:use:"+memberIDAt(t, users, 0)))
	if got := revisionsOf(t, users); got != 0 {
		t.Fatalf("self revisions_used = %d, want 0 after the other member revised", got)
	}
	if got := pStr(stateDataOf(t, users), "plan"); got != "برنامهٔ خودم" {
		t.Fatalf("self plan after switching back = %q", got)
	}

	// A revision made while self is active stays on self.
	send(eng, sender, bot, "فشار خون دارم")
	if !strings.Contains(sender.allText(), "برنامهٔ اصلاح‌شدهٔ خودم") {
		t.Fatalf("self revision not applied:\n%s", sender.allText())
	}
	if got := revisionsOf(t, users); got != 1 {
		t.Fatalf("self revisions_used = %d, want 1", got)
	}
}

func TestMemberNameValidation(t *testing.T) {
	eng, sender, users, bot := newFixture(t, &llmStub{})
	onboard(t, eng, sender, bot, "ندارم")

	// too long
	sendUpdate(eng, sender, bot, cbUpdate("act:coach:member:add"))
	send(eng, sender, bot, strings.Repeat("م", 31))
	if !strings.Contains(sender.last().Text, "۱ تا ۳۰") {
		t.Fatalf("long name reply = %q", sender.last().Text)
	}
	if len(membersState(t, users)) != 1 {
		t.Fatalf("long name created a member")
	}

	// duplicate (the first member is «خودم»)
	send(eng, sender, bot, "خودم")
	if !strings.Contains(sender.last().Text, "قبلاً اضافه شده") {
		t.Fatalf("duplicate name reply = %q", sender.last().Text)
	}
	if len(membersState(t, users)) != 1 {
		t.Fatalf("duplicate name created a member")
	}

	// a valid name goes through
	send(eng, sender, bot, "علی")
	if len(membersState(t, users)) != 2 {
		t.Fatalf("valid name not added")
	}
}

func TestDeleteMemberSwitchesToNeighbour(t *testing.T) {
	eng, sender, users, bot := newFixture(t, &llmStub{})
	onboard(t, eng, sender, bot, "ندارم")
	addMemberUI(t, eng, sender, bot, "مریم")

	// deleting the active member falls back to the first one
	sendUpdate(eng, sender, bot, cbUpdate("act:coach:member:delok:"+memberIDAt(t, users, 1)))
	if len(membersState(t, users)) != 1 {
		t.Fatalf("member not deleted")
	}
	if got := activeName(t, users); got != selfMemberName {
		t.Fatalf("active member after delete = %q, want %q", got, selfMemberName)
	}
	if !strings.Contains(sender.allText(), "حذف شد") {
		t.Fatalf("delete confirmation missing:\n%s", sender.allText())
	}

	// the screens still work and the last member cannot be deleted
	send(eng, sender, bot, labelMembers)
	if !strings.Contains(sender.last().Text, "فقط «خودم»") {
		t.Fatalf("members screen = %q", sender.last().Text)
	}
	sendUpdate(eng, sender, bot, cbUpdate("act:coach:member:delok:"+memberIDAt(t, users, 0)))
	if len(membersState(t, users)) != 1 {
		t.Fatalf("last member was deleted")
	}
}

func TestDeleteConfirmAsksFirst(t *testing.T) {
	eng, sender, users, bot := newFixture(t, &llmStub{})
	onboard(t, eng, sender, bot, "ندارم")
	addMemberUI(t, eng, sender, bot, "مریم")

	sendUpdate(eng, sender, bot, cbUpdate("act:coach:member:del:"+memberIDAt(t, users, 1)))
	if !strings.Contains(sender.last().Text, "مطمئنی") {
		t.Fatalf("delete confirmation text = %q", sender.last().Text)
	}
	if len(membersState(t, users)) != 2 {
		t.Fatalf("delete happened without confirmation")
	}
}

// The whole members screen must survive a JSON round-trip, because production
// stores it in bot_end_users.state.
func TestMembersSurviveJSONRoundTrip(t *testing.T) {
	eng, sender, users, bot := newFixture(t, &llmStub{})
	onboard(t, eng, sender, bot, "ندارم")
	addMemberUI(t, eng, sender, bot, "مریم")

	var state map[string]any
	if err := json.Unmarshal(users.states[700], &state); err != nil {
		t.Fatalf("state: %v", err)
	}
	raw, err := json.Marshal(state)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	users.states[700] = raw

	send(eng, sender, bot, labelMembers)
	if !strings.Contains(sender.last().Text, "مریم") {
		t.Fatalf("member list after round-trip = %q", sender.last().Text)
	}
	if !strings.Contains(sender.last().Text, "فعال") {
		t.Fatalf("active marker missing after round-trip = %q", sender.last().Text)
	}
}

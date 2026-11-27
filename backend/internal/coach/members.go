package coach

import (
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"

	"sadbot/internal/engine"

	"github.com/google/uuid"
)

// Multi-person support: one Telegram user can keep a separate profile, plan
// and history for several people (themselves, a spouse, a child, a client).
//
// Only the *active* member lives in the flat state.data fields that the rest of
// the coach reads and writes; the other members are parked in
// state.data.members. Switching snapshots the flat fields into the outgoing
// member and loads the incoming one, so no existing flow (onboarding, prompt,
// revision, history) needs to know that members exist.
//
// Billing stays per Telegram user: free plans and purchased credits are shared,
// while the revision allowance belongs to each member's own plan.

const (
	labelMembers   = "👥 افراد"
	stepMemberName = "member_name"
	maxMembers     = 6
	selfMemberName = "خودم"
)

// memberFields are the state.data keys that belong to one member. "step" is
// deliberately absent: switching always lands on the main menu.
var memberFields = []string{
	"profile",
	"plan",
	"plan_history",
	"previous_programs",
	"revision",
	"revision_note",
	"revision_media",
	"pending",
	"editing",
	"programs_asked",
	"plan_prev_count",
	"revisions_used",
}

var (
	defaultMembersTitle     = textDefaults["coach.members.title"]
	defaultMembersAskPlan   = textDefaults["coach.members.ask_plan"]
	defaultMembersOnlySelf  = textDefaults["coach.members.only_self"]
	defaultMembersAskName   = textDefaults["coach.members.ask_name"]
	defaultMembersAdded     = textDefaults["coach.members.added"]
	defaultMembersSwitched  = textDefaults["coach.members.switched"]
	defaultMembersDeleted   = textDefaults["coach.members.deleted"]
	defaultMembersConfirm   = textDefaults["coach.members.confirm_del"]
	defaultMembersBadName   = textDefaults["coach.members.bad_name"]
	defaultMembersDup       = textDefaults["coach.members.dup"]
	defaultMembersMax       = textDefaults["coach.members.max"]
	defaultMembersStatusOK  = textDefaults["coach.members.status.plan"]
	defaultMembersStatusNew = textDefaults["coach.members.status.ready"]
	defaultMembersStatusRaw = textDefaults["coach.members.status.empty"]
)

func memberID(m map[string]any) string {
	id, _ := m["id"].(string)
	return id
}

func memberName(m map[string]any) string {
	name, _ := m["name"].(string)
	name = strings.TrimSpace(name)
	if name == "" {
		return selfMemberName
	}
	return name
}

// storeMembers keeps the list in the []any shape a JSON round-trip produces,
// so readers see the same data before and after the row is written.
func storeMembers(bc *engine.BotContext, list []map[string]any) {
	out := make([]any, len(list))
	for i := range list {
		out[i] = list[i]
	}
	stateData(bc)["members"] = out
}

// membersOf reads the list without creating it (may be empty for a legacy
// single-user row). The active member's stored copy is overlaid with the live
// flat fields first, so a list rendered right after a plan was generated never
// shows a stale status for the person you are currently managing.
func membersOf(bc *engine.BotContext) []map[string]any {
	out := []map[string]any{}
	switch v := stateData(bc)["members"].(type) {
	case []any:
		for _, item := range v {
			if m, ok := item.(map[string]any); ok && memberID(m) != "" {
				out = append(out, m)
			}
		}
	case []map[string]any:
		for _, m := range v {
			if memberID(m) != "" {
				out = append(out, m)
			}
		}
	}
	if len(out) > 0 {
		if id, _ := stateData(bc)["active_member"].(string); id != "" {
			for _, m := range out {
				if memberID(m) == id {
					overlayActiveFields(bc, m)
					break
				}
			}
		}
	}
	return out
}

// overlayActiveFields copies the live flat fields onto m in memory.
func overlayActiveFields(bc *engine.BotContext, m map[string]any) {
	d := stateData(bc)
	for _, f := range memberFields {
		if v, ok := d[f]; ok {
			m[f] = v
		} else {
			delete(m, f)
		}
	}
}

// ensureMembers lazily turns a pre-multi-member row into a one-member list
// named «خودم», carrying the existing profile/plan/history into it. This is the
// migration path for every user who was already using the coach.
func ensureMembers(bc *engine.BotContext) []map[string]any {
	list := membersOf(bc)
	if len(list) > 0 {
		d := stateData(bc)
		if _, ok := d["active_member"].(string); !ok {
			d["active_member"] = memberID(list[0])
		}
		return list
	}

	d := stateData(bc)
	m := map[string]any{"id": newMemberID(), "name": selfMemberName}
	for _, f := range memberFields {
		if v, ok := d[f]; ok {
			m[f] = v
		}
	}
	// The revision counter used to live in the shared quota map.
	if _, ok := m["revisions_used"]; !ok {
		if n := quotaInt(bc, "revisions_used"); n > 0 {
			m["revisions_used"] = n
		}
	}
	if q := quotasOf(bc); q != nil {
		delete(q, "revisions_used")
	}
	list = []map[string]any{m}
	storeMembers(bc, list)
	d["active_member"] = memberID(m)
	bc.SaveState()
	return list
}

func activeMember(bc *engine.BotContext) map[string]any {
	list := ensureMembers(bc)
	id, _ := stateData(bc)["active_member"].(string)
	for _, m := range list {
		if memberID(m) == id {
			return m
		}
	}
	stateData(bc)["active_member"] = memberID(list[0])
	return list[0]
}

func activeMemberName(bc *engine.BotContext) string {
	return memberName(activeMember(bc))
}

func newMemberID() string {
	return uuid.NewString()[:8]
}

// saveActiveMember copies the live flat fields into the active member. Keys
// that no longer exist flat are dropped from the member (that is how a reset
// clears one member without touching the others).
func saveActiveMember(bc *engine.BotContext) {
	overlayActiveFields(bc, activeMember(bc))
}

// syncActiveMember keeps the persisted snapshot in step with the flat fields
// whenever the state is about to be written, so the member list stored in the
// DB is accurate even for the person currently active.
func syncActiveMember(bc *engine.BotContext) {
	if len(membersOf(bc)) == 0 {
		return
	}
	saveActiveMember(bc)
}

// loadMemberFields makes m the live member: its fields replace the flat ones
// and anything the member does not have is cleared, so plans never leak
// between people.
func loadMemberFields(bc *engine.BotContext, m map[string]any) {
	d := stateData(bc)
	for _, f := range memberFields {
		if v, ok := m[f]; ok {
			d[f] = v
		} else {
			delete(d, f)
		}
	}
}

func findMember(bc *engine.BotContext, id string) map[string]any {
	for _, m := range ensureMembers(bc) {
		if memberID(m) == id {
			return m
		}
	}
	return nil
}

// switchMember activates another person and lands on the main menu. Reports
// false when the id is unknown (e.g. an old inline button after a deletion).
func switchMember(bc *engine.BotContext, id string) bool {
	m := findMember(bc, id)
	if m == nil {
		return false
	}
	if memberID(activeMember(bc)) != id {
		saveActiveMember(bc)
		loadMemberFields(bc, m)
		stateData(bc)["active_member"] = id
	}
	stateData(bc)["step"] = stepMain
	bc.State["scene"] = "coach"
	bc.SaveState()
	return true
}

func memberHasPlan(m map[string]any) bool {
	plan, _ := m["plan"].(string)
	return strings.TrimSpace(plan) != ""
}

func memberStatusKey(m map[string]any) string {
	if memberHasPlan(m) {
		return "plan"
	}
	p, _ := m["profile"].(map[string]any)
	if profileComplete(p) {
		return "ready"
	}
	return "empty"
}

func memberStatusText(bc *engine.BotContext, m map[string]any) string {
	switch memberStatusKey(m) {
	case "plan":
		return ttext(bc, "coach.members.status.plan", defaultMembersStatusOK)
	case "ready":
		return ttext(bc, "coach.members.status.ready", defaultMembersStatusNew)
	}
	return ttext(bc, "coach.members.status.empty", defaultMembersStatusRaw)
}

// memberListText renders the numbered list shared by the «افراد» screen and
// the «برنامهٔ کی؟» chooser.
func memberListText(bc *engine.BotContext, header string) string {
	members := ensureMembers(bc)
	active := memberID(activeMember(bc))
	var b strings.Builder
	b.WriteString(header)
	for i, m := range members {
		name := memberName(m)
		if memberID(m) == active {
			name += " " + ttext(bc, "coach.members.active", "(فعال)")
		}
		fmt.Fprintf(&b, "\n\n%s) %s — %s",
			faDigitsStr(strconv.Itoa(i+1)), name, memberStatusText(bc, m))
	}
	if len(members) == 1 {
		b.WriteString("\n\n" + fill(ttext(bc, "coach.members.only_self", defaultMembersOnlySelf),
			"name", memberName(members[0]),
			"max", faDigits(maxMembers)))
	}
	return strings.TrimSpace(b.String())
}

func (t *Template) showMembers(bc *engine.BotContext) {
	setStep(bc, stepMain)
	text := memberListText(bc, ttext(bc, "coach.members.title", defaultMembersTitle))
	members := ensureMembers(bc)
	rows := [][]engine.InlineButton{}
	for _, m := range members {
		name := memberName(m)
		label := name
		if memberID(m) == memberID(activeMember(bc)) {
			label = "✅ " + name
		}
		row := []engine.InlineButton{{Label: label, Callback: "act:coach:member:use:" + memberID(m)}}
		// Deleting is only offered once someone else exists: the last member
		// cannot be removed (the user would be left with no identity at all).
		if len(members) > 1 {
			row = append(row, engine.InlineButton{Label: "🗑", Callback: "act:coach:member:del:" + memberID(m)})
		}
		rows = append(rows, row)
	}
	if len(members) < maxMembers {
		rows = append(rows, []engine.InlineButton{{
			Label:    ttext(bc, "coach.members.add", "➕ افزودن نفر"),
			Callback: "act:coach:member:add",
		}})
	}
	rows = append(rows, []engine.InlineButton{{Label: labelHome, Callback: "act:coach:home"}})
	bc.ReplyInline(text, rows)
}

// showPlanChooser is what «📋 برنامه من» opens once more than one person
// exists: the user picks whose plan they want instead of getting a silent
// default.
func (t *Template) showPlanChooser(bc *engine.BotContext) {
	setStep(bc, stepMain)
	text := memberListText(bc, ttext(bc, "coach.members.ask_plan", defaultMembersAskPlan))
	members := ensureMembers(bc)
	rows := [][]engine.InlineButton{}
	for _, m := range members {
		name := memberName(m)
		if memberHasPlan(m) {
			name = "📋 " + name
		} else {
			name = "📝 " + name
		}
		rows = append(rows, []engine.InlineButton{{
			Label:    name,
			Callback: "act:coach:member:plan:" + memberID(m),
		}})
	}
	if len(members) < maxMembers {
		rows = append(rows, []engine.InlineButton{{
			Label:    ttext(bc, "coach.members.add", "➕ افزودن نفر"),
			Callback: "act:coach:member:add",
		}})
	}
	rows = append(rows, []engine.InlineButton{{Label: labelHome, Callback: "act:coach:home"}})
	bc.ReplyInline(text, rows)
}

// askMemberName starts the add-person flow; the name arrives as the next text.
func (t *Template) askMemberName(bc *engine.BotContext) {
	if len(ensureMembers(bc)) >= maxMembers {
		bc.ReplyKBD(fill(ttext(bc, "coach.members.max", defaultMembersMax),
			"max", faDigits(maxMembers)), mainRows(bc))
		return
	}
	setStep(bc, stepMemberName)
	bc.ReplyKBD(ttext(bc, "coach.members.ask_name", defaultMembersAskName),
		[][]string{{labelBack}})
}

// addMemberByName validates the typed name, parks the current member, creates
// the new one and immediately starts its own onboarding.
func (t *Template) addMemberByName(bc *engine.BotContext, raw string) {
	members := ensureMembers(bc)
	if len(members) >= maxMembers {
		bc.ReplyKBD(fill(ttext(bc, "coach.members.max", defaultMembersMax),
			"max", faDigits(maxMembers)), mainRows(bc))
		setStep(bc, stepMain)
		return
	}
	name := strings.Join(strings.Fields(raw), " ")
	if name == "" || utf8.RuneCountInString(name) > 30 || strings.HasPrefix(name, "/") || memberNameTakenLabel(name) {
		bc.ReplyKBD(ttext(bc, "coach.members.bad_name", defaultMembersBadName), [][]string{{labelBack}})
		return
	}
	for _, m := range members {
		if strings.EqualFold(memberName(m), name) {
			bc.ReplyKBD(fill(ttext(bc, "coach.members.dup", defaultMembersDup),
				"name", name), [][]string{{labelBack}})
			return
		}
	}

	saveActiveMember(bc)
	m := map[string]any{"id": newMemberID(), "name": name}
	members = append(members, m)
	storeMembers(bc, members)
	stateData(bc)["active_member"] = memberID(m)
	loadMemberFields(bc, m)
	stateData(bc)["step"] = stepGender
	bc.State["scene"] = "coach"
	bc.SaveState()

	bc.Reply(fill(ttext(bc, "coach.members.added", defaultMembersAdded), "name", name))
	t.prompt(bc, stepGender)
}

func memberNameTakenLabel(name string) bool {
	// A member called «🏠 منوی اصلی» would be swallowed by the navigation
	// handler, so those labels are not valid names.
	for _, label := range []string{labelHome, labelBack, labelMembers, labelMyPlan, labelEditPlan,
		labelNewPlan, labelRestart, labelHelp, labelProfile, labelAccount, labelHistory,
		labelImages, labelBuildPlan, labelStartAnswers, labelEditProfile} {
		if name == label {
			return true
		}
	}
	return false
}

// confirmDeleteMember asks before dropping someone's plan and history.
func (t *Template) confirmDeleteMember(bc *engine.BotContext, id string) {
	m := findMember(bc, id)
	if m == nil || len(ensureMembers(bc)) <= 1 {
		t.showMembers(bc)
		return
	}
	text := fill(ttext(bc, "coach.members.confirm_del", defaultMembersConfirm), "name", memberName(m))
	bc.ReplyInline(text, [][]engine.InlineButton{
		{{Label: "🗑 بله، حذف کن", Callback: "act:coach:member:delok:" + id}},
		{{Label: "🔙 انصراف", Callback: "act:coach:members"}},
	})
}

// deleteMemberNow removes the member and, if it was the active one, activates
// the first remaining member.
func (t *Template) deleteMemberNow(bc *engine.BotContext, id string) {
	members := ensureMembers(bc)
	if len(members) <= 1 {
		t.showMembers(bc)
		return
	}
	idx := -1
	for i, m := range members {
		if memberID(m) == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		t.showMembers(bc)
		return
	}
	name := memberName(members[idx])
	wasActive := memberID(activeMember(bc)) == id
	members = append(members[:idx], members[idx+1:]...)
	storeMembers(bc, members)
	if wasActive {
		loadMemberFields(bc, members[0])
		stateData(bc)["active_member"] = memberID(members[0])
		stateData(bc)["step"] = stepMain
	}
	bc.SaveState()
	bc.Reply(fill(ttext(bc, "coach.members.deleted", defaultMembersDeleted), "name", name))
	t.showMembers(bc)
}

// handleMemberAction serves every «👥» inline button.
func (t *Template) handleMemberAction(bc *engine.BotContext, action string) bool {
	const (
		prefixUse    = "coach:member:use:"
		prefixPlan   = "coach:member:plan:"
		prefixDel    = "coach:member:del:"
		prefixDelOK  = "coach:member:delok:"
		actionAdd    = "coach:member:add"
		actionMember = "coach:members"
	)
	switch {
	case action == actionMember:
		t.showMembers(bc)
	case action == actionAdd:
		t.askMemberName(bc)
	case strings.HasPrefix(action, prefixUse):
		t.switchAndReply(bc, strings.TrimPrefix(action, prefixUse))
	case strings.HasPrefix(action, prefixPlan):
		t.switchAndShowPlan(bc, strings.TrimPrefix(action, prefixPlan))
	case strings.HasPrefix(action, prefixDelOK):
		t.deleteMemberNow(bc, strings.TrimPrefix(action, prefixDelOK))
	case strings.HasPrefix(action, prefixDel):
		t.confirmDeleteMember(bc, strings.TrimPrefix(action, prefixDel))
	default:
		return false
	}
	return true
}

func (t *Template) switchAndReply(bc *engine.BotContext, id string) {
	if !switchMember(bc, id) {
		t.showMembers(bc)
		return
	}
	bc.Reply(fill(ttext(bc, "coach.members.switched", defaultMembersSwitched),
		"name", activeMemberName(bc)))
	t.showMain(bc)
}

func (t *Template) switchAndShowPlan(bc *engine.BotContext, id string) {
	if !switchMember(bc, id) {
		t.showPlanChooser(bc)
		return
	}
	t.showPlanOrPrompt(bc)
}

// memberPlanTitle prefixes a plan with the person it belongs to, but only when
// there is more than one member (single-user chats stay unchanged).
func memberPlanTitle(bc *engine.BotContext, title string) string {
	if len(membersOf(bc)) <= 1 {
		return title
	}
	return "👤 " + activeMemberName(bc) + "\n" + title
}

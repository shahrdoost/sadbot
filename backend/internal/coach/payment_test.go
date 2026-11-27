package coach

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"sadbot/internal/domain"
	"sadbot/internal/engine"
	"sadbot/internal/llm"
	"sadbot/internal/payment"

	"github.com/google/uuid"
)

// --- payment fakes ---------------------------------------------------------
//
// These reproduce the production wiring: the payment service writes the
// purchased credit straight into the user's row (AddCoachCredits), which is a
// different write than the update's in-memory state snapshot.

type memPayStore struct {
	mu    sync.Mutex
	byID  map[uuid.UUID]*domain.Payment
	order []uuid.UUID
}

func newMemPayStore() *memPayStore {
	return &memPayStore{byID: map[uuid.UUID]*domain.Payment{}}
}

func (m *memPayStore) Create(_ context.Context, p *domain.Payment) (*domain.Payment, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	cp := *p
	cp.ID = uuid.New()
	if cp.Status == "" {
		cp.Status = "pending"
	}
	m.byID[cp.ID] = &cp
	m.order = append(m.order, cp.ID)
	return &cp, nil
}

func (m *memPayStore) GetByID(_ context.Context, id uuid.UUID) (*domain.Payment, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p, ok := m.byID[id]
	if !ok {
		return nil, fmt.Errorf("payment %s not found", id)
	}
	cp := *p
	return &cp, nil
}

func (m *memPayStore) ListPending(context.Context, time.Duration) ([]domain.Payment, error) {
	return nil, nil
}

func (m *memPayStore) LatestPendingForUser(_ context.Context, botID uuid.UUID, userID int64) (*domain.Payment, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := len(m.order) - 1; i >= 0; i-- {
		p := m.byID[m.order[i]]
		if p.BotID == botID && p.UserID != nil && *p.UserID == userID && p.Status == "pending" {
			cp := *p
			return &cp, nil
		}
	}
	return nil, nil
}

func (m *memPayStore) MarkVerified(_ context.Context, id uuid.UUID) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p, ok := m.byID[id]
	if !ok || p.Status != "pending" {
		return false, nil
	}
	p.Status = "verified"
	return true, nil
}

func (m *memPayStore) MarkFailed(_ context.Context, id uuid.UUID, status string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p, ok := m.byID[id]
	if !ok {
		return false, nil
	}
	p.Status = status
	return true, nil
}

func (m *memPayStore) ActivateSubscription(context.Context, uuid.UUID, int64, uuid.UUID, int64, int) (*domain.Subscription, error) {
	return nil, nil
}

func (m *memPayStore) ExpireSubscriptions(context.Context) (int64, error) { return 0, nil }

// memCoachCredits adds the credit to the user's stored state, exactly like
// BotUserRepo.AddCoachCredits does in Postgres.
type memCoachCredits struct{ users *memUsers }

func (c *memCoachCredits) AddCoachCredits(ctx context.Context, botID uuid.UUID, userID int64, kind string, n int) (int, error) {
	raw, err := c.users.GetState(ctx, botID.String(), userID)
	if err != nil {
		return 0, err
	}
	state := map[string]any{}
	if err := json.Unmarshal(raw, &state); err != nil {
		return 0, err
	}
	data, _ := state["data"].(map[string]any)
	if data == nil {
		data = map[string]any{}
		state["data"] = data
	}
	quotas, _ := data["quotas"].(map[string]any)
	if quotas == nil {
		quotas = map[string]any{}
		data["quotas"] = quotas
	}
	key := "plan_credits"
	if kind == "revisions" {
		key = "revision_credits"
	}
	cur, _ := quotas[key].(float64)
	quotas[key] = int(cur) + n
	out, err := json.Marshal(state)
	if err != nil {
		return 0, err
	}
	if err := c.users.SetState(ctx, botID.String(), userID, out); err != nil {
		return 0, err
	}
	return int(cur) + n, nil
}

func newPayFixture(t *testing.T, stub *llmStub) (*engine.Engine, *recSender, *memUsers, *domain.Bot) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(stub.handler))
	t.Cleanup(srv.Close)
	t.Setenv("LLM_BASE_URL", srv.URL)
	t.Setenv("LLM_API_KEY", "test-key")
	t.Setenv("LLM_MODEL", "test-model")
	t.Setenv("LLM_TEMPERATURE", "0")

	t.Setenv("PAYMENT_DEV_MODE", "true")
	t.Setenv("PAYMENT_DEV_USERS", "700")

	reg := engine.NewRegistry()
	reg.Register(&Template{})
	users := newMemUsers()
	eng := engine.New(reg, users, memEvents{}, memConfigs{})
	eng.SetData("llm", llm.NewFromEnv())
	eng.SetData("coach_llm", llm.NewWithModel("test-model"))

	svc := payment.NewService(newMemPayStore(), nil, payment.NewGateway(), nil, "")
	svc.SetCoachCreditor(&memCoachCredits{users: users})
	eng.SetData("payments", svc)

	bot := &domain.Bot{ID: uuid.New(), TemplateKey: domain.TemplateCoach}
	return eng, &recSender{}, users, bot
}

// TestPurchasedPlanCreditIsNotWipedByTheReply is the regression test for a
// production bug: the dev/gateway payment credited plan_credits on the row,
// then the paywall reply's replace-view SaveState wrote the stale snapshot
// back and the credit vanished, so the very next attempt hit the paywall again.
func TestPurchasedPlanCreditIsNotWipedByTheReply(t *testing.T) {
	stub := &llmStub{reply: func(int, string) string { return "برنامهٔ تست" }}
	eng, sender, users, bot := newPayFixture(t, stub)

	onboard(t, eng, sender, bot, "ندارم")
	mutateData(t, users, func(d map[string]any) {
		q, _ := d["quotas"].(map[string]any)
		if q == nil {
			q = map[string]any{}
			d["quotas"] = q
		}
		q["free_plans_used"] = 2
	})

	// free plans used up: the paywall purchases a plan instantly (dev mode)
	send(eng, sender, bot, labelNewPlan)
	if !strings.Contains(sender.allText(), "پرداخت آزمایشی تایید شد") {
		t.Fatalf("dev purchase not confirmed:\n%s", sender.allText())
	}
	if got := quotaOf(t, users, "plan_credits"); got != 1 {
		t.Fatalf("plan_credits = %d, want 1 after the purchase", got)
	}

	// the credit must survive the paywall reply's state write
	send(eng, sender, bot, labelNewPlan)
	if got := quotaOf(t, users, "plan_credits"); got != 0 {
		t.Fatalf("plan_credits = %d, want 0 after use", got)
	}
	if !strings.Contains(sender.allText(), "برنامهٔ تمرینی") {
		t.Fatalf("plan was not generated after purchase:\n%s", sender.allText())
	}
}

// TestPurchasedRevisionCreditIsNotWipedByTheReply covers the same bug for the
// revision pack purchase.
func TestPurchasedRevisionCreditIsNotWipedByTheReply(t *testing.T) {
	stub := &llmStub{reply: func(int, string) string { return "برنامهٔ اصلاح‌شده" }}
	eng, sender, users, bot := newPayFixture(t, stub)

	onboard(t, eng, sender, bot, "ندارم")
	mutateData(t, users, func(d map[string]any) {
		q, _ := d["quotas"].(map[string]any)
		if q == nil {
			q = map[string]any{}
			d["quotas"] = q
		}
		q["revisions_used"] = 10
	})

	send(eng, sender, bot, labelEditPlan)
	send(eng, sender, bot, "فشار خون دارم")
	if !strings.Contains(sender.allText(), "پرداخت آزمایشی تایید شد") {
		t.Fatalf("dev revision purchase not confirmed:\n%s", sender.allText())
	}
	if got := quotaOf(t, users, "revision_credits"); got != 10 {
		t.Fatalf("revision_credits = %d, want 10 after the purchase", got)
	}
	// the paywall must quote the configured limits, not a stale hardcoded 10
	// (the «بستهٔ ۱۰ اصلاح» title only rides on the real gateway message)
	for _, want := range []string{"۲ اصلاح این برنامه تموم شده", "۱۵۰٬۰۰۰"} {
		if !strings.Contains(sender.allText(), want) {
			t.Fatalf("revision paywall missing %q:\n%s", want, sender.allText())
		}
	}

	send(eng, sender, bot, labelEditPlan)
	send(eng, sender, bot, "فشار خون دارم")
	if !strings.Contains(sender.allText(), "برنامهٔ اصلاح‌شده") {
		t.Fatalf("revision was not applied after purchase:\n%s", sender.allText())
	}
	if got := quotaOf(t, users, "revisions_used"); got != 11 {
		t.Fatalf("revisions_used = %d, want 11", got)
	}
}

// TestAccountUpgradePurchasesCredits: the two buttons on «اشتراک من» must
// actually create the credit, without waiting for a quota wall.
func TestAccountUpgradePurchasesCredits(t *testing.T) {
	stub := &llmStub{reply: func(int, string) string { return "برنامهٔ تست" }}
	eng, sender, users, bot := newPayFixture(t, stub)
	onboard(t, eng, sender, bot, "ندارم")

	send(eng, sender, bot, labelAccount)

	sendUpdate(eng, sender, bot, cbUpdate("act:coach:buy:plan"))
	if !strings.Contains(sender.allText(), "پرداخت آزمایشی تایید شد") {
		t.Fatalf("account plan purchase not confirmed:\n%s", sender.allText())
	}
	if got := quotaOf(t, users, "plan_credits"); got != 1 {
		t.Fatalf("plan_credits = %d, want 1 after the account purchase", got)
	}

	sendUpdate(eng, sender, bot, cbUpdate("act:coach:buy:revisions"))
	if got := quotaOf(t, users, "revision_credits"); got != 10 {
		t.Fatalf("revision_credits = %d, want 10 after the account purchase", got)
	}
}

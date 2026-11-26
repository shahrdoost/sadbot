package payment

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"sadbot/internal/domain"
	"sadbot/internal/repository/postgres"
)

// TestCoachPaymentKindsAccepted guards migration 0018: payments.kind only
// allowed coin_package/subscription/manual, so creating a coach purchase
// failed in production with SQLSTATE 23514 and the bot told the user the
// payment service was unavailable.
func TestCoachPaymentKindsAccepted(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL not set")
	}
	ctx := context.Background()
	pool, err := postgres.Connect(ctx, dsn)
	if err != nil {
		t.Fatalf("db: %v", err)
	}
	t.Cleanup(pool.Close)

	adminRepo := postgres.NewAdminRepo(pool)
	botRepo := postgres.NewBotRepo(pool)
	userRepo := postgres.NewBotUserRepo(pool)
	payRepo := postgres.NewPaymentRepo(pool)

	admin, err := adminRepo.Create(ctx, fmt.Sprintf("pay-kinds-%d@example.com", time.Now().UnixNano()), "x", "test", domain.RoleAdmin)
	if err != nil {
		t.Fatalf("admin: %v", err)
	}
	bot, err := botRepo.Create(ctx, "test-pay-kinds-bot", nil, []byte("x"), domain.TemplateCoach, admin.ID)
	if err != nil {
		t.Fatalf("bot: %v", err)
	}
	t.Cleanup(func() { _ = botRepo.Delete(ctx, bot.ID) })

	user, err := userRepo.Upsert(ctx, bot.ID, "telegram", 777000112, nil, strPtr("Payer"), nil)
	if err != nil {
		t.Fatalf("user: %v", err)
	}
	uid := user.ID
	for _, kind := range []string{KindCoachPlan, KindCoachRevisions} {
		p, err := payRepo.Create(ctx, &domain.Payment{
			BotID: bot.ID, UserID: &uid, AmountRials: 2500000,
			Kind: kind, Gateway: "test", Status: "pending", Coins: 1,
		})
		if err != nil {
			t.Fatalf("create %s payment: %v", kind, err)
		}
		// the row must be visible with the coach kind, not silently rewritten
		got, err := payRepo.GetByID(ctx, p.ID)
		if err != nil {
			t.Fatalf("get %s: %v", kind, err)
		}
		if got.Kind != kind {
			t.Fatalf("kind = %q, want %q", got.Kind, kind)
		}
	}
}

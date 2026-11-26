package payment

import (
	"context"
	"fmt"
	"log"
	"strconv"
	"strings"
	"time"

	"sadbot/internal/domain"

	"github.com/google/uuid"
)

// PaymentStore is the payments/subscriptions persistence the service needs.
type PaymentStore interface {
	Create(ctx context.Context, p *domain.Payment) (*domain.Payment, error)
	GetByID(ctx context.Context, id uuid.UUID) (*domain.Payment, error)
	ListPending(ctx context.Context, maxAge time.Duration) ([]domain.Payment, error)
	LatestPendingForUser(ctx context.Context, botID uuid.UUID, userID int64) (*domain.Payment, error)
	MarkVerified(ctx context.Context, id uuid.UUID) (bool, error)
	MarkFailed(ctx context.Context, id uuid.UUID, status string) (bool, error)
	ActivateSubscription(ctx context.Context, botID uuid.UUID, userID int64, paymentID uuid.UUID, amountRials int64, days int) (*domain.Subscription, error)
	ExpireSubscriptions(ctx context.Context) (int64, error)
}

// CoinCreditor adds coins to a user's wallet (dating template).
type CoinCreditor interface {
	AddCoins(ctx context.Context, botID uuid.UUID, userID int64, n int) (int, error)
}

// CoachCreditor adds paid quota to a coach user: kind "plan" grants a new
// plan, "revisions" grants n extra revisions. Returns the new total.
type CoachCreditor interface {
	AddCoachCredits(ctx context.Context, botID uuid.UUID, userID int64, kind string, n int) (int, error)
}

// Notifier tells the user their payment result via their bot.
type Notifier interface {
	NotifyUser(botID uuid.UUID, userID int64, text string)
}

const (
	KindCoinPackage  = "coin_package"
	KindSubscription = "subscription"
	// Coach products (price is per item; Coins carries the number of credits).
	KindCoachPlan      = "coach_plan"
	KindCoachRevisions = "coach_revisions"
)

// IsCoachKind reports whether a payment kind belongs to the coach template.
func IsCoachKind(kind string) bool {
	return kind == KindCoachPlan || kind == KindCoachRevisions
}

// Service ties gateway + store + wallet together for both the bot UX and
// the public callback / auto-verify sweeper.
type Service struct {
	store       PaymentStore
	coins       CoinCreditor
	coach       CoachCreditor
	gateway     *Gateway
	notifier    Notifier
	callbackURL string
	notifyURL   string
	ops         *OpsChannel
	users       UserLookup
}

// UserLookup resolves who paid, for the ops channel post. The operator needs
// a human handle, not a numeric id, plus the ids needed to trace the row.
type UserLookup interface {
	WhoPaid(ctx context.Context, botID uuid.UUID, userID int64) Payer
}

// Payer is what the channel shows about the buyer. Every field is optional:
// a Kat user has no @username, and a Telegram user may have hidden theirs.
type Payer struct {
	Platform   string
	TelegramID int64
	Username   string // without the leading @
	FirstName  string
	LastName   string
	ProfileID  string // the readable identity the operator sees in the bot
}

// DisplayName falls back from a full name to @username to the numeric id, so
// a post never shows a blank user.
func (p Payer) DisplayName() string {
	if name := strings.TrimSpace(p.FirstName + " " + p.LastName); name != "" {
		return name
	}
	if p.ProfileID != "" {
		return p.ProfileID
	}
	if p.Username != "" {
		return "@" + p.Username
	}
	if p.TelegramID != 0 {
		return fmt.Sprintf("%d", p.TelegramID)
	}
	return ""
}

// Reference is the id part shown next to the name, so a bare name can still
// be traced back to a row.
func (p Payer) Reference() string {
	switch {
	case p.Username != "" && p.TelegramID != 0:
		return fmt.Sprintf("@%s — %d", p.Username, p.TelegramID)
	case p.Username != "":
		return "@" + p.Username
	case p.TelegramID != 0:
		return fmt.Sprintf("%d", p.TelegramID)
	}
	return ""
}

// SetOpsChannel attaches the operator notification channel. Optional: when
// unset, settlement is silent outside the buyer's own chat.
func (s *Service) SetOpsChannel(ops *OpsChannel, users UserLookup) {
	s.ops = ops
	s.users = users
}

// SetCoachCreditor wires the coach quota store (plan/revision credits).
func (s *Service) SetCoachCreditor(c CoachCreditor) { s.coach = c }

// deriveNotifyURL is where the gateway POSTs verified/failed events, so
// settlement does not depend on the buyer's browser landing back on the
// callback. It is the callback URL with /callback swapped for /gateway-hook.
func deriveNotifyURL(callbackURL string) string {
	if strings.HasSuffix(callbackURL, "/callback") {
		return strings.TrimSuffix(callbackURL, "/callback") + "/gateway-hook"
	}
	return ""
}

func NewService(store PaymentStore, coins CoinCreditor, gateway *Gateway, notifier Notifier, callbackURL string) *Service {
	return &Service{store: store, coins: coins, gateway: gateway, notifier: notifier, callbackURL: callbackURL, notifyURL: deriveNotifyURL(callbackURL)}
}

// BuyPackage creates a pending coin_package payment and returns the pay URL.
// Dev users skip the gateway: the payment is completed immediately.
func (s *Service) BuyPackage(ctx context.Context, botID uuid.UUID, userID int64, telegramID int64, packageID string, coins, priceTomans int64) (payURL string, err error) {
	p, err := s.store.Create(ctx, &domain.Payment{
		BotID:       botID,
		UserID:      &userID,
		AmountRials: priceTomans * 10,
		Kind:        KindCoinPackage,
		Gateway:     s.gateway.host,
		Status:      "pending",
		Coins:       int(coins),
		PackageID:   &packageID,
	})
	if err != nil {
		return "", err
	}
	if s.gateway.DevAllowed(telegramID) {
		return "dev://payment-success", s.fulfill(ctx, p.ID)
	}
	res, err := s.gateway.CreatePayment(ctx, p.ID.String(), priceTomans, s.callbackURL, s.notifyURL)
	if err != nil {
		_, _ = s.store.MarkFailed(ctx, p.ID, "failed")
		return "", err
	}
	return res.PayURL, nil
}

// BuySubscription creates a pending subscription payment (30 days on verify).
func (s *Service) BuySubscription(ctx context.Context, botID uuid.UUID, userID int64, telegramID int64, priceTomans int64) (payURL string, err error) {
	p, err := s.store.Create(ctx, &domain.Payment{
		BotID:       botID,
		UserID:      &userID,
		AmountRials: priceTomans * 10,
		Kind:        KindSubscription,
		Gateway:     s.gateway.host,
		Status:      "pending",
	})
	if err != nil {
		return "", err
	}
	if s.gateway.DevAllowed(telegramID) {
		return "dev://payment-success", s.fulfill(ctx, p.ID)
	}
	res, err := s.gateway.CreatePayment(ctx, p.ID.String(), priceTomans, s.callbackURL, s.notifyURL)
	if err != nil {
		_, _ = s.store.MarkFailed(ctx, p.ID, "failed")
		return "", err
	}
	return res.PayURL, nil
}

// BuyCoachPlan creates a pending payment that grants one new coach plan.
func (s *Service) BuyCoachPlan(ctx context.Context, botID uuid.UUID, userID int64, telegramID int64, priceTomans int64) (string, error) {
	return s.buyCoach(ctx, botID, userID, telegramID, priceTomans, KindCoachPlan, 1)
}

// BuyCoachRevisions creates a pending payment that grants `packSize` extra
// revisions to the user's current coach plan.
func (s *Service) BuyCoachRevisions(ctx context.Context, botID uuid.UUID, userID int64, telegramID int64, priceTomans int64, packSize int) (string, error) {
	if packSize <= 0 {
		packSize = 10
	}
	return s.buyCoach(ctx, botID, userID, telegramID, priceTomans, KindCoachRevisions, packSize)
}

func (s *Service) buyCoach(ctx context.Context, botID uuid.UUID, userID int64, telegramID int64, priceTomans int64, kind string, credits int) (string, error) {
	p, err := s.store.Create(ctx, &domain.Payment{
		BotID:       botID,
		UserID:      &userID,
		AmountRials: priceTomans * 10,
		Kind:        kind,
		Gateway:     s.gateway.host,
		Status:      "pending",
		Coins:       credits,
	})
	if err != nil {
		return "", err
	}
	if s.gateway.DevAllowed(telegramID) {
		return "dev://payment-success", s.fulfill(ctx, p.ID)
	}
	res, err := s.gateway.CreatePayment(ctx, p.ID.String(), priceTomans, s.callbackURL, s.notifyURL)
	if err != nil {
		_, _ = s.store.MarkFailed(ctx, p.ID, "failed")
		return "", err
	}
	return res.PayURL, nil
}

// Complete verifies with the gateway and fulfills the payment exactly once
// (CAS pending→verified). Unknown gateway state leaves it pending for retry.
func (s *Service) Complete(ctx context.Context, paymentID uuid.UUID) error {
	p, err := s.store.GetByID(ctx, paymentID)
	if err != nil {
		return err
	}
	if p.Status == "verified" {
		return nil // already fulfilled
	}
	if p.Status != "pending" && p.Status != "failed" {
		// refunded etc. must not read as success on a late callback
		return fmt.Errorf("payment %s is %s", paymentID, p.Status)
	}
	// A "failed" row can still be genuinely paid: the buyer may retry the same
	// pay link after the sweeper expired it. The gateway re-verifies either
	// way, so only real money gets through.
	ok, err := s.gateway.Verify(ctx, paymentID.String())
	if err != nil {
		return err // retryable — stays pending
	}
	if !ok {
		return fmt.Errorf("payment %s not verified yet", paymentID)
	}
	return s.fulfill(ctx, paymentID)
}

// Hook handles the gateway's server-to-server push (verified/failed events).
// The payload is never trusted: "verified" re-runs Complete (gateway re-check
// + fulfill), and "failed" is honored only when the gateway's own status
// agrees — a spoofed push cannot fail a payment we might still collect.
func (s *Service) Hook(ctx context.Context, paymentID uuid.UUID, event string) error {
	p, err := s.store.GetByID(ctx, paymentID)
	if err != nil {
		return err
	}
	switch event {
	case "verified", "success":
		return s.Complete(ctx, paymentID)
	case "failed":
		if p.Status != "pending" {
			return nil
		}
		st, err := s.gateway.Status(ctx, p.ID.String())
		if err != nil {
			return err // retryable — sweeper is the safety net
		}
		if st != "failed" {
			return nil // uncorroborated cancel — keep pending
		}
		ok, err := s.store.MarkFailed(ctx, p.ID, "failed")
		if err != nil {
			return err
		}
		if ok {
			s.reportFailure(ctx, p, "درگاه پرداخت را رد کرد", false)
		}
		return nil
	}
	return nil
}

// reportFailure tells the buyer and the operator that a payment did not go
// through. The buyer message is optional (a panel-initiated refund has no
// chat to reach); the operator post is what makes failures auditable.
func (s *Service) reportFailure(ctx context.Context, p *domain.Payment, reason string, expired bool) {
	if s.notifier != nil && p.UserID != nil {
		text := "❌ پرداخت ناموفق بود.\nاز بخش خرید سکه دوباره اقدام کن."
		if IsCoachKind(p.Kind) {
			text = "❌ پرداخت ناموفق بود.\nاز دکمهٔ خرید دوباره اقدام کن."
		}
		if expired {
			text = "⏰ مهلت پرداخت شما تمام شد.\nاز بخش خرید سکه دوباره اقدام کن."
			if IsCoachKind(p.Kind) {
				text = "⏰ مهلت پرداخت شما تمام شد.\nاز دکمهٔ خرید دوباره اقدام کن."
			}
		}
		s.notifier.NotifyUser(p.BotID, *p.UserID, text)
	}
	if s.ops == nil {
		return
	}
	var who Payer
	if s.users != nil && p.UserID != nil {
		who = s.users.WhoPaid(ctx, p.BotID, *p.UserID)
	}
	s.ops.PaymentFailed(ctx, p, who, reason)
}

// fulfill credits the user exactly once (CAS on pending→verified).
func (s *Service) fulfill(ctx context.Context, paymentID uuid.UUID) error {
	p, err := s.store.GetByID(ctx, paymentID)
	if err != nil {
		return err
	}
	if p.Status != "pending" && p.Status != "failed" {
		return nil
	}
	if p.UserID == nil {
		return fmt.Errorf("payment %s has no user", paymentID)
	}
	fulfilled, err := s.store.MarkVerified(ctx, paymentID)
	if err != nil {
		return err
	}
	if !fulfilled {
		return nil // another sweeper beat us — do not double-credit
	}
	switch p.Kind {
	case KindCoinPackage:
		if p.Coins > 0 {
			_, err = s.coins.AddCoins(ctx, p.BotID, *p.UserID, p.Coins)
		}
	case KindSubscription:
		_, err = s.store.ActivateSubscription(ctx, p.BotID, *p.UserID, p.ID, p.AmountRials, 30)
	case KindCoachPlan, KindCoachRevisions:
		if s.coach != nil {
			creditKind, n := "plan", p.Coins
			if p.Kind == KindCoachRevisions {
				creditKind = "revisions"
			}
			if n <= 0 {
				n = 1
			}
			_, err = s.coach.AddCoachCredits(ctx, p.BotID, *p.UserID, creditKind, n)
		}
	}
	if err != nil {
		log.Printf("[payment] fulfill %s kind=%s: %v", paymentID, p.Kind, err)
		return err
	}
	if s.ops != nil {
		var who Payer
		if s.users != nil {
			who = s.users.WhoPaid(ctx, p.BotID, *p.UserID)
		}
		s.ops.PaymentSettled(ctx, p, who)
	}
	if s.notifier != nil {
		text := fmt.Sprintf("✅ پرداخت تایید شد!\n+%s سکه به حسابت اضافه شد.", faDigits(p.Coins))
		switch p.Kind {
		case KindSubscription:
			text = "✅ اشتراک پریموم فعال شد!\nتا ۳۰ روز جستجوی رایگان و ۳۰٪ تخفیف خرید سکه داری."
		case KindCoachPlan:
			text = "✅ پرداخت تایید شد!\n۱ برنامهٔ جدید به سهمیه‌ات اضافه شد. برای ساخت، «🔄 برنامه جدید» را بزن."
		case KindCoachRevisions:
			text = fmt.Sprintf("✅ پرداخت تایید شد!\n%s اصلاح جدید به این برنامه اضافه شد. حالا می‌تونی «✏️ اصلاح برنامه» رو بزنی.", faDigits(p.Coins))
		}
		s.notifier.NotifyUser(p.BotID, *p.UserID, text)
	}
	return nil
}

// VerifyUserPayment checks the user's latest pending payment (manual button).
func (s *Service) VerifyUserPayment(ctx context.Context, p *domain.Payment) error {
	return s.Complete(ctx, p.ID)
}

// VerifyLatestPending finds the user's newest pending payment and completes it.
func (s *Service) VerifyLatestPending(ctx context.Context, botID uuid.UUID, userID int64) error {
	latest, err := s.store.LatestPendingForUser(ctx, botID, userID)
	if err != nil || latest == nil {
		return fmt.Errorf("no pending payment")
	}
	return s.Complete(ctx, latest.ID)
}

// faDigits renders a number with Persian digits, matching the bot copy.
func faDigits(n int) string {
	digits := "۰۱۲۳۴۵۶۷۸۹"
	out := []rune(strconv.Itoa(n))
	for i, r := range out {
		if r >= '0' && r <= '9' {
			out[i] = []rune(digits)[r-'0']
		}
	}
	return string(out)
}

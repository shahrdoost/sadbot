package dating

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"sadbot/internal/domain"
)

// countPrompts returns how many «someone liked you» prompts reached chatID
// across the given senders (same-platform sends land on the acting sender).
func countPrompts(env *browseEnv, chatID int64) int {
	n := 0
	for _, s := range []*fakeSender{env.sendA, env.sendB, env.sendC} {
		for _, m := range s.sent {
			if m.ChatID == chatID && strings.Contains(m.Text, "شمارو لایک کرده") {
				n++
			}
		}
	}
	return n
}

// TestLikeNotificationAndPaidChat: A likes B from the deck — B gets an
// anonymous prompt (the liker's name must not leak) with a paid direct-chat
// button. Pressing it charges 3 coins, connects both, records the reciprocal
// like and removes the prompt; a repeat press never charges again.
func TestLikeNotificationAndPaidChat(t *testing.T) {
	e := newBrowseEnv(t)
	ctx := context.Background()

	e.onboard(t, e.sendA, "امیر", "25", "آقام")
	e.feed(t, e.sendA, "⏭ رد شد")
	e.onboard(t, e.sendB, "سارا", "22", "خانومم")
	e.feed(t, e.sendB, "⏭ رد شد")

	e.feed(t, e.sendA, "💘 مرور پروفایل‌ها")
	e.feedCB(t, e.sendA, "act:browse:like")

	pA, _ := e.store.ProfileByTelegram(ctx, e.botID, "", 111)
	pB, _ := e.store.ProfileByTelegram(ctx, e.botID, "", 222)
	if pA.Status != domain.DatingJoined || pB.Status != domain.DatingJoined {
		t.Fatalf("one-sided like must not connect: A=%s B=%s", pA.Status, pB.Status)
	}

	prompt := e.sendA.lastTo(222)
	if prompt == nil {
		t.Fatalf("recipient never got a like prompt: %+v", e.sendA.sent)
	}
	if !contains(prompt.Text, "یکی شمارو لایک کرده") {
		t.Fatalf("prompt text wrong: %q", prompt.Text)
	}
	if contains(prompt.Text, "امیر") {
		t.Fatalf("prompt leaked the liker's name: %q", prompt.Text)
	}
	wantCB := fmt.Sprintf("act:likeback:chat:%d", pA.UserID)
	if !strings.Contains(string(prompt.ReplyMark), wantCB) {
		t.Fatalf("prompt must carry %q, markup=%s", wantCB, prompt.ReplyMark)
	}
	if !contains(string(prompt.ReplyMark), "3 سکه") {
		t.Fatalf("button must show the 3-coin price: %s", prompt.ReplyMark)
	}

	// B pays and lands in the chat with A
	coinsB := pB.Coins
	e.feedCB(t, e.sendB, wantCB)
	pA, _ = e.store.ProfileByTelegram(ctx, e.botID, "", 111)
	pB, _ = e.store.ProfileByTelegram(ctx, e.botID, "", 222)
	if pB.Coins != coinsB-3 {
		t.Fatalf("like-back chat must cost 3 coins: before=%d after=%d", coinsB, pB.Coins)
	}
	if pA.Status != domain.DatingChatting || pB.Status != domain.DatingChatting {
		t.Fatalf("like-back must connect: A=%s B=%s", pA.Status, pB.Status)
	}
	if pA.PartnerUserID == nil || *pA.PartnerUserID != pB.UserID {
		t.Fatalf("A partner wrong: %+v", pA.PartnerUserID)
	}
	if liked, _ := e.store.Repo().HasLiked(ctx, e.botID, pB.UserID, pA.UserID); !liked {
		t.Fatal("reciprocal like not recorded (card would come back)")
	}
	if msg := e.sendB.lastTo(222); msg == nil || !contains(msg.Text, "وصل شدید") {
		t.Fatalf("B did not get the connect message: %+v", e.sendB.sent)
	}
	if msg := e.sendB.lastTo(111); msg == nil || !contains(msg.Text, "وصل شدید") {
		t.Fatalf("A did not get the partner connect message: %+v", e.sendB.sent)
	}

	// the stale prompt is removed once it is consumed (callback message id = 99
	// in the fake update)
	foundDelete := false
	for _, d := range e.sendB.deletes {
		if d.ToChatID == 222 && d.MessageID == 99 {
			foundDelete = true
		}
	}
	if !foundDelete {
		t.Fatalf("consumed prompt must be deleted: %+v", e.sendB.deletes)
	}

	// a second press on the same (stale) prompt must not charge again
	e.feedCB(t, e.sendB, wantCB)
	pB, _ = e.store.ProfileByTelegram(ctx, e.botID, "", 222)
	if pB.Coins != coinsB-3 {
		t.Fatalf("repeat press charged again: %d", pB.Coins)
	}
	if msg := e.sendB.lastTo(222); msg == nil || !contains(msg.Text, "توی یک چت هستی") {
		t.Fatalf("repeat press must explain the active chat: %+v", e.sendB.sent)
	}
}

// TestLikeNotificationThrottle: a second like inside like_notify_gap_sec must
// not produce another prompt, and the pending like stays unnotified so it can
// ride a later prompt.
func TestLikeNotificationThrottle(t *testing.T) {
	e := newBrowseEnv(t)
	ctx := context.Background()
	e.prices["like_notify_gap_sec"] = float64(3600)

	e.onboard(t, e.sendA, "امیر", "25", "آقام")
	e.feed(t, e.sendA, "⏭ رد شد")
	e.onboard(t, e.sendB, "سارا", "22", "خانومم")
	e.feed(t, e.sendB, "⏭ رد شد")
	e.onboard(t, e.sendC, "رضا", "27", "آقام")
	e.feed(t, e.sendC, "⏭ رد شد")

	e.feed(t, e.sendA, "💘 مرور پروفایل‌ها")
	e.feedCB(t, e.sendA, "act:browse:like")
	if got := countPrompts(e, 222); got != 1 {
		t.Fatalf("first like must prompt once, got %d", got)
	}

	// C likes B right after — inside the gap → no second prompt
	e.feed(t, e.sendC, "💘 مرور پروفایل‌ها")
	e.feedCB(t, e.sendC, "act:browse:like")
	if got := countPrompts(e, 222); got != 1 {
		t.Fatalf("throttled like must not prompt again, got %d", got)
	}

	pB, _ := e.store.ProfileByTelegram(ctx, e.botID, "", 222)
	pending, latest, lastAt, err := e.store.Repo().PendingLikeStats(ctx, e.botID, pB.UserID)
	if err != nil {
		t.Fatalf("pending stats: %v", err)
	}
	if pending != 1 || latest != pCUserID(t, e) {
		t.Fatalf("throttled like must stay pending: pending=%d latest=%d", pending, latest)
	}
	if lastAt == nil {
		t.Fatal("prompt send must anchor the throttle timestamp")
	}
}

func pCUserID(t *testing.T, e *browseEnv) int64 {
	t.Helper()
	p, err := e.store.ProfileByTelegram(context.Background(), e.botID, "", 333)
	if err != nil {
		t.Fatalf("profile C: %v", err)
	}
	return p.UserID
}

// TestLikeNotifyTextAggregates: a burst announced in one prompt counts the
// people, never their names.
func TestLikeNotifyTextAggregates(t *testing.T) {
	if got := likeNotifyText(1); !strings.Contains(got, "یکی") || strings.Contains(got, "1 نفر") {
		t.Fatalf("single-like text = %q", got)
	}
	if got := likeNotifyText(4); !strings.Contains(got, "4 نفر") {
		t.Fatalf("aggregated text = %q", got)
	}
	if strings.Contains(likeNotifyText(4), "@") {
		t.Fatal("aggregated text must never carry an identity")
	}
}

// TestLikeNotifyParksWhenSendFails: an endpoint outage must not swallow the
// prompt — it is parked on the outbound retry queue and the pending likes stay
// unnotified so the whole batch rides the retry.
func TestLikeNotifyParksWhenSendFails(t *testing.T) {
	e := newBrowseEnv(t)
	ctx := context.Background()
	resetPending()
	t.Cleanup(resetPending)

	e.onboard(t, e.sendA, "امیر", "25", "آقام")
	e.feed(t, e.sendA, "⏭ رد شد")
	e.onboard(t, e.sendB, "سارا", "22", "خانومم")
	e.feed(t, e.sendB, "⏭ رد شد")

	// A's like runs on A's sender, which is the delivery side for B → make it
	// flake, like a dead endpoint does
	e.sendA.sendErr = errors.New("platform down")
	e.feed(t, e.sendA, "💘 مرور پروفایل‌ها")
	e.feedCB(t, e.sendA, "act:browse:like")

	if got := pendingCount(); got != 1 {
		t.Fatalf("failed prompt must be parked for retry, queued=%d", got)
	}
	pB, _ := e.store.ProfileByTelegram(ctx, e.botID, "", 222)
	pending, _, _, err := e.store.Repo().PendingLikeStats(ctx, e.botID, pB.UserID)
	if err != nil || pending != 1 {
		t.Fatalf("parked prompt must leave the like pending: pending=%d err=%v", pending, err)
	}

	// endpoint recovers → the queued prompt lands and marks the likes. Flush
	// with a future clock: the background runner may already have spent one
	// attempt (and pushed the retry a few seconds out).
	e.sendA.sendErr = nil
	flushPending(time.Now().Add(2 * time.Minute))
	if got := pendingCount(); got != 0 {
		t.Fatalf("queue must drain, left=%d", got)
	}
	if msg := e.sendA.lastTo(222); msg == nil || !contains(msg.Text, "شمارو لایک کرده") {
		t.Fatalf("retried prompt never landed: %+v", e.sendA.sent)
	}
	pending, _, _, err = e.store.Repo().PendingLikeStats(ctx, e.botID, pB.UserID)
	if err != nil || pending != 0 {
		t.Fatalf("landed prompt must mark the likes notified: pending=%d err=%v", pending, err)
	}
}

// TestLikeNotifyCrossPlatform: the prompt must reach a Kat recipient through
// the router with its inline keyboard intact (same bot, two platforms).
func TestLikeNotifyCrossPlatform(t *testing.T) {
	e := newBrowseEnv(t)
	e.platB = domain.PlatformKat
	router := &fakeRouter{tg: e.sendA, kat: e.sendB}
	e.eng.SetRouter(router)

	e.onboard(t, e.sendA, "امیر", "25", "آقام")
	e.feed(t, e.sendA, "⏭ رد شد")
	e.onboard(t, e.sendB, "سارا", "22", "خانومم")
	e.feed(t, e.sendB, "⏭ رد شد")

	e.feed(t, e.sendA, "💘 مرور پروفایل‌ها")
	e.feedCB(t, e.sendA, "act:browse:like")

	if got := router.lastTo(domain.PlatformKat, 222); got == nil || !contains(got.Text, "شمارو لایک کرده") {
		t.Fatalf("prompt did not route to kat: %+v", router.sends)
	}
	prompt := e.sendB.lastTo(222)
	if prompt == nil || !strings.Contains(string(prompt.ReplyMark), "act:likeback:chat:") {
		t.Fatalf("kat prompt lost its inline button: %+v", prompt)
	}
	for _, m := range e.sendA.sent {
		if m.ChatID == 222 {
			t.Fatalf("prompt leaked onto the telegram sender: %+v", m)
		}
	}
}

// TestLikePanelQueries: the panel feed lists who liked whom (passes excluded
// by default) and the leaderboard ranks the most-liked profile first.
func TestLikePanelQueries(t *testing.T) {
	e := newBrowseEnv(t)
	ctx := context.Background()

	e.onboard(t, e.sendA, "امیر", "25", "آقام")
	e.feed(t, e.sendA, "⏭ رد شد")
	e.onboard(t, e.sendB, "سارا", "22", "خانومم")
	e.feed(t, e.sendB, "⏭ رد شد")
	e.onboard(t, e.sendC, "رضا", "27", "آقام")
	e.feed(t, e.sendC, "⏭ رد شد")

	pA, _ := e.store.ProfileByTelegram(ctx, e.botID, "", 111)
	pB, _ := e.store.ProfileByTelegram(ctx, e.botID, "", 222)
	pC, _ := e.store.ProfileByTelegram(ctx, e.botID, "", 333)

	repo := e.store.Repo()
	if _, err := repo.InsertLike(ctx, e.botID, pA.UserID, pB.UserID, "like"); err != nil {
		t.Fatalf("insert like: %v", err)
	}
	if _, err := repo.InsertLike(ctx, e.botID, pC.UserID, pB.UserID, "super"); err != nil {
		t.Fatalf("insert super: %v", err)
	}
	if _, err := repo.InsertLike(ctx, e.botID, pA.UserID, pC.UserID, "pass"); err != nil {
		t.Fatalf("insert pass: %v", err)
	}

	rows, total, err := repo.LikeActivity(ctx, e.botID, "", 1, 20)
	if err != nil {
		t.Fatalf("like activity: %v", err)
	}
	if total != 2 || len(rows) != 2 {
		t.Fatalf("default feed must be like+super only: total=%d rows=%d", total, len(rows))
	}
	names := map[int64]string{}
	for _, r := range rows {
		names[r.FromUserID] = r.FromName
		if r.ToUserID != pB.UserID {
			t.Fatalf("feed row points at the wrong recipient: %+v", r)
		}
	}
	if names[pA.UserID] != "امیر" || names[pC.UserID] != "رضا" {
		t.Fatalf("feed must carry both display names: %+v", names)
	}

	passRows, passTotal, err := repo.LikeActivity(ctx, e.botID, "pass", 1, 20)
	if err != nil || passTotal != 1 || len(passRows) != 1 {
		t.Fatalf("pass filter: total=%d rows=%d err=%v", passTotal, len(passRows), err)
	}

	top, err := repo.TopLiked(ctx, e.botID, 10)
	if err != nil {
		t.Fatalf("top liked: %v", err)
	}
	if len(top) != 1 || top[0].UserID != pB.UserID {
		t.Fatalf("leaderboard must rank B first: %+v", top)
	}
	if top[0].LikesReceived != 2 || top[0].SuperReceived != 1 {
		t.Fatalf("leaderboard counts wrong: %+v", top[0])
	}
	if top[0].Name != "سارا" {
		t.Fatalf("leaderboard name wrong: %q", top[0].Name)
	}
}

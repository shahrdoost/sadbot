package content

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"sadbot/internal/domain"
	"sadbot/internal/llm"
	"sadbot/internal/tgsidecar"
)

// ---- fakes ----

type fakeStore struct {
	lastID  map[int64]int64
	posts   []domain.ContentPost
	seenKey map[string]bool
}

func newFakeStore() *fakeStore {
	return &fakeStore{lastID: map[int64]int64{}, seenKey: map[string]bool{}}
}

func (f *fakeStore) LastMessageID(_ context.Context, _ uuid.UUID, chatID int64) (int64, error) {
	return f.lastID[chatID], nil
}

func (f *fakeStore) InsertPost(_ context.Context, p domain.ContentPost) error {
	key := fmt.Sprintf("%d_%d", p.SourceChatID, p.MessageID)
	if !f.seenKey[key] {
		f.seenKey[key] = true
		f.posts = append(f.posts, p)
	}
	return nil
}

type fakeBots struct{ ids []uuid.UUID }

func (f *fakeBots) ListRunningByTemplate(_ context.Context, _ string) ([]uuid.UUID, error) {
	return f.ids, nil
}

type fakeSidecar struct {
	folders   []tgsidecar.Folder
	messages  map[string][]tgsidecar.Message // chatID → msgs (oldest→newest)
	photoData []byte
	folderErr error
	sentMeta  []publishCall // SendPhotoMeta captures (MTProto publish path)
}

func (f *fakeSidecar) ListFolders(_ context.Context, _ string) ([]tgsidecar.Folder, error) {
	return f.folders, f.folderErr
}

func (f *fakeSidecar) ListChats(_ context.Context, _ string) ([]tgsidecar.Chat, error) {
	return nil, nil
}

func (f *fakeSidecar) ListMessages(_ context.Context, _, chatID string, _, _ int) ([]tgsidecar.Message, int, error) {
	return f.messages[chatID], 0, nil
}

func (f *fakeSidecar) GetPhoto(_ context.Context, _, _ string, _ int) (io.ReadCloser, string, error) {
	return io.NopCloser(strings.NewReader(string(f.photoData))), "image/jpeg", nil
}

// SendPhotoMeta is only wired in sidecar-publish tests; each call here is one
// photo (the collector ships exactly one post card).
func (f *fakeSidecar) SendPhotoMeta(_ context.Context, _, chatID, _, _, caption string) (*tgsidecar.Message, error) {
	f.sentMeta = append(f.sentMeta, publishCall{channel: chatID, caption: caption, numPngs: 1})
	return &tgsidecar.Message{ID: 99}, nil
}

type fakeLLM struct {
	replies  []string
	calls    int
	replyErr error
}

func (f *fakeLLM) Chat(_ context.Context, _ string, _ []llm.Message) (string, error) {
	if f.replyErr != nil {
		return "", f.replyErr
	}
	if f.calls < len(f.replies) {
		r := f.replies[f.calls]
		f.calls++
		return r, nil
	}
	return "متن پاک‌سازی‌شدهٔ آزمایشی از خبر بازار.", nil
}

type fakeRenderer struct {
	calls []RenderRequest
	err   error
}

func (f *fakeRenderer) Render(_ context.Context, req RenderRequest) ([]byte, error) {
	if f.err != nil {
		return nil, f.err
	}
	f.calls = append(f.calls, req)
	return []byte("png-" + req.Fmt), nil
}

type publishCall struct {
	channel string
	caption string
	numPngs int
}

type fakePublisher struct {
	calls []publishCall
	err   error
}

func (f *fakePublisher) publish(_ context.Context, _ uuid.UUID, channel, caption string, photos [][]byte, _ string) error {
	f.calls = append(f.calls, publishCall{channel: channel, caption: caption, numPngs: len(photos)})
	return f.err
}

// ---- helpers ----

func longPersianNews() string {
	return "بیت‌کوین امروز با رشد ۴ درصدی به ۶۸۵۰۰ دلار رسید. تحلیل‌گران مقاومت ۷۰ هزار دلار را هدف بعدی می‌دانند. حجم معاملات نسبت به دیروز ۲۰ درصد افزایش یافته است."
}

func newTestCollector(t *testing.T) (*Collector, *fakeStore, *fakeSidecar, *fakeLLM, *fakeRenderer, *fakePublisher, uuid.UUID) {
	t.Helper()
	botID := uuid.New()
	store := newFakeStore()
	side := &fakeSidecar{
		folders: []tgsidecar.Folder{
			{Name: "Crypto", Peers: []tgsidecar.FolderPeer{
				{ChatID: "-100111", Title: "اخبار کریپتو", Username: "cryptonews", Type: "channel"},
				{ChatID: "-100999", Title: "Crypto-Content", Username: "Crypto-Content", Type: "channel"}, // destination — excluded
				{ChatID: "42", Title: "Somebody", Username: "user", Type: "user"},                         // not a channel
			}},
		},
		messages: map[string][]tgsidecar.Message{
			"-100111": {{ID: 10, Text: longPersianNews()}},
		},
	}
	l := &fakeLLM{}
	r := &fakeRenderer{}
	p := &fakePublisher{}
	c := NewCollector(store, &fakeBots{ids: []uuid.UUID{botID}}, side, l, r, p.publish)
	c.pacing = 0 // no sleep in tests
	prices := map[string]any{
		"content_account_id":  "acc1",
		"content_channel":     "@Crypto-Content",
		"content_folder":      "Crypto",
		"content_min_length":  40,
		"render_card_summary": true,
		"brand_key":           "trader",
		"brand_name_en":       "mr.trade.ai",
		"brand_accent":        "#FFA070",
	}
	texts := map[string]any{}
	c.SetPricesFunc(func(id uuid.UUID) map[string]any {
		if id == botID {
			return prices
		}
		return map[string]any{}
	})
	c.SetTextsFunc(func(uuid.UUID) map[string]any { return texts })
	return c, store, side, l, r, p, botID
}

// ---- tests ----

func TestCollectorHappyPathPublishesRenderedCards(t *testing.T) {
	c, store, _, l, r, p, botID := newTestCollector(t)
	c.Tick(context.Background())

	if len(p.calls) != 1 {
		t.Fatalf("want 1 publish, got %d (%+v)", len(p.calls), p.calls)
	}
	call := p.calls[0]
	if call.channel != "@Crypto-Content" {
		t.Errorf("channel = %q", call.channel)
	}
	if call.numPngs != 1 { // one post card per post (no story duplicate)
		t.Errorf("want 1 png, got %d", call.numPngs)
	}
	if len(r.calls) != 1 {
		t.Errorf("want 1 render call, got %d", len(r.calls))
	}
	// caption = cleaned text (from LLM), card = summary (LLM second call returns default)
	if call.caption == "" {
		t.Error("empty caption")
	}
	if len(store.posts) != 1 || store.posts[0].Status != domain.ContentStatusPublished {
		t.Errorf("posts = %+v", store.posts)
	}
	if store.posts[0].BotID != botID {
		t.Errorf("wrong bot id on post")
	}
	_ = l
}

func TestCollectorSkipsDestinationChannel(t *testing.T) {
	c, store, side, _, _, p, _ := newTestCollector(t)
	// only the destination has messages — must NOT be collected
	side.messages["-100111"] = nil
	side.messages["-100999"] = []tgsidecar.Message{{ID: 5, Text: longPersianNews()}}
	c.Tick(context.Background())

	if len(p.calls) != 0 {
		t.Fatalf("destination channel must be excluded, got %d publishes", len(p.calls))
	}
	if len(store.posts) != 0 {
		t.Fatalf("no posts expected, got %d", len(store.posts))
	}
}

func TestCollectorNoContentDropsAd(t *testing.T) {
	c, store, _, l, _, p, _ := newTestCollector(t)
	l.replies = []string{"NO_CONTENT"}
	c.Tick(context.Background())

	if len(p.calls) != 0 {
		t.Fatalf("ad must not be published")
	}
	if len(store.posts) != 1 || store.posts[0].Status != domain.ContentStatusNoContent {
		t.Errorf("want no_content record, got %+v", store.posts)
	}
}

func TestCollectorLLMErrorFallsBackToRawText(t *testing.T) {
	c, store, _, l, r, p, _ := newTestCollector(t)
	l.replyErr = context.DeadlineExceeded
	c.Tick(context.Background())

	if len(p.calls) != 1 {
		t.Fatalf("raw text should still be published, got %d publishes", len(p.calls))
	}
	if p.calls[0].caption != longPersianNews() {
		t.Errorf("caption should be raw text, got %q", p.calls[0].caption)
	}
	if store.posts[0].Status != domain.ContentStatusPublished {
		t.Errorf("status = %s", store.posts[0].Status)
	}
	_ = r
}

func TestCollectorConversationalReplyDropped(t *testing.T) {
	c, store, _, l, _, p, _ := newTestCollector(t)
	l.replies = []string{"لطفاً متنی که می‌خواهید را برایم بفرستید"}
	c.Tick(context.Background())

	if len(p.calls) != 0 {
		t.Fatal("conversational reply must be dropped")
	}
	if store.posts[0].Status != domain.ContentStatusNoContent {
		t.Errorf("status = %s", store.posts[0].Status)
	}
}

func TestCollectorRenderFailureFallsBackToText(t *testing.T) {
	c, store, _, _, r, p, _ := newTestCollector(t)
	r.err = io.ErrUnexpectedEOF
	c.Tick(context.Background())

	if len(p.calls) != 1 {
		t.Fatalf("text fallback expected, got %d", len(p.calls))
	}
	if p.calls[0].numPngs != 0 {
		t.Errorf("fallback must send no photos, got %d", p.calls[0].numPngs)
	}
	if store.posts[0].Status != domain.ContentStatusRenderFailed {
		t.Errorf("status = %s", store.posts[0].Status)
	}
}

func TestCollectorDedupSkipsSeenMessages(t *testing.T) {
	c, store, _, _, _, p, botID := newTestCollector(t)
	c.Tick(context.Background())
	if len(p.calls) != 1 {
		t.Fatalf("setup: want 1 publish, got %d", len(p.calls))
	}

	// message already recorded → next tick must not re-publish
	store.lastID[-100111] = 10
	c.Tick(context.Background())
	if len(p.calls) != 1 {
		t.Errorf("dedup failed: %d publishes", len(p.calls))
	}
	_ = botID
}

func TestCollectorBackfillLimit(t *testing.T) {
	c, store, side, _, _, p, _ := newTestCollector(t)
	// 30 old messages, default backfill limit 20 → only newest 20 processed
	var msgs []tgsidecar.Message
	for i := 1; i <= 30; i++ {
		msgs = append(msgs, tgsidecar.Message{ID: i, Text: longPersianNews()})
	}
	side.messages["-100111"] = msgs
	c.Tick(context.Background())

	if len(p.calls) != 20 {
		t.Errorf("backfill should process 20, got %d", len(p.calls))
	}
	if len(store.posts) != 20 {
		t.Errorf("want 20 records, got %d", len(store.posts))
	}
	// oldest processed first
	if store.posts[0].MessageID != 11 {
		t.Errorf("first processed id = %d, want 11", store.posts[0].MessageID)
	}
}

func TestCollectorFolderMissingFailClosed(t *testing.T) {
	c, store, side, _, _, p, _ := newTestCollector(t)
	side.folders = []tgsidecar.Folder{{Name: "Something else", Peers: nil}}
	c.Tick(context.Background())

	if len(p.calls) != 0 || len(store.posts) != 0 {
		t.Error("missing folder must fail closed — nothing collected")
	}
}

func TestCollectorFilterShortText(t *testing.T) {
	c, store, side, _, _, p, _ := newTestCollector(t)
	side.messages["-100111"] = []tgsidecar.Message{{ID: 10, Text: "کوتاه"}}
	c.Tick(context.Background())

	if len(p.calls) != 0 {
		t.Error("short text must be filtered (min_length=40)")
	}
	if len(store.posts) != 0 {
		t.Error("filtered messages are not recorded")
	}
}

func TestCollectorFilterForwarded(t *testing.T) {
	c, _, side, _, _, p, _ := newTestCollector(t)
	c.SetPricesFunc(func(uuid.UUID) map[string]any {
		return map[string]any{
			"content_account_id":     "acc1",
			"content_channel":        "@Crypto-Content",
			"content_folder":         "Crypto",
			"content_min_length":     40,
			"content_skip_forwarded": true,
		}
	})
	side.messages["-100111"] = []tgsidecar.Message{{ID: 10, Text: longPersianNews(), Forwarded: true}}
	c.Tick(context.Background())

	if len(p.calls) != 0 {
		t.Error("forwarded messages must be skipped when skip_forwarded=true")
	}
}

func TestPassesFilterKeywords(t *testing.T) {
	prices := map[string]any{
		"content_min_length": 10,
		"content_keywords":   []any{"بیت‌کوین", "طلا"},
	}
	m := tgsidecar.Message{ID: 1}
	if !passesFilter(m, "تحلیل طلا و سکه امروز", prices) {
		t.Error("matching keyword should pass")
	}
	if passesFilter(m, "خبر ورزشی امروز", prices) {
		t.Error("non-matching keyword should fail")
	}
}

func TestAiCleanGuards(t *testing.T) {
	c, _, _, l, _, _, _ := newTestCollector(t)

	// short text: never hits the model
	out, drop := c.aiClean(context.Background(), uuid.New(), "کوتاه", map[string]any{})
	if drop || out != "کوتاه" {
		t.Errorf("short text: out=%q drop=%v", out, drop)
	}

	// < 30 chars also bypasses the model (never send short text)
	out, drop = c.aiClean(context.Background(), uuid.New(), strings.Repeat("x", 29), map[string]any{})
	if drop {
		t.Error("29-char text must not be dropped")
	}
	if l.calls != 0 {
		t.Error("short text must not reach the model")
	}

	// ai_enabled=false → raw passthrough
	l.calls = 0
	out, _ = c.aiClean(context.Background(), uuid.New(), longPersianNews(), map[string]any{"ai_enabled": false})
	if out != longPersianNews() || l.calls != 0 {
		t.Error("ai_enabled=false must skip the model")
	}

	// the panel writes this flag as a NUMBER (settings service bool → 0/1), so
	// 0 must switch the model off just like false — reading bool only meant the
	// panel's off switch never reached content bots
	for _, off := range []any{float64(0), 0} {
		l.calls = 0
		out, _ = c.aiClean(context.Background(), uuid.New(), longPersianNews(), map[string]any{"ai_enabled": off})
		if out != longPersianNews() || l.calls != 0 {
			t.Errorf("ai_enabled=%v must skip the model (numeric form)", off)
		}
	}
	// and 1 must leave it on: the model's reply replaces the raw text
	l.calls = 0
	onOut, _ := c.aiClean(context.Background(), uuid.New(), longPersianNews(), map[string]any{"ai_enabled": float64(1)})
	if onOut == longPersianNews() {
		t.Error("ai_enabled=1 must let the model rewrite the text")
	}

	// NO_CONTENT followed by an explanation is still a refusal
	l.calls = 0
	l.replies = []string{"NO_CONTENT\n\n(این متن یک یادداشت فنی/توسعه است — برای انتشار مناسب نیست.)"}
	out, drop = c.aiClean(context.Background(), uuid.New(), longPersianNews(), map[string]any{})
	if !drop || out != "" {
		t.Errorf("NO_CONTENT+explanation: out=%q drop=%v", out, drop)
	}

	// markdown-wrapped refusal (**NO_CONTENT**) is still a refusal
	l.calls = 0
	l.replies = []string{"**NO_CONTENT**\n\nاین پیام یک مکالمهٔ فنی خصوصی هست که برای انتشار مناسب نیست."}
	out, drop = c.aiClean(context.Background(), uuid.New(), longPersianNews(), map[string]any{})
	if !drop || out != "" {
		t.Errorf("bold NO_CONTENT: out=%q drop=%v", out, drop)
	}

	// meta commentary about the task is not cleaned content
	l.calls = 0
	l.replies = []string{"متوجه شدم — این یک باگ در پردازش خروجی بوده. برای رفع مشکل، لایه پردازش را اصلاح کنید."}
	out, drop = c.aiClean(context.Background(), uuid.New(), longPersianNews(), map[string]any{})
	if !drop {
		t.Errorf("meta commentary must be dropped, got %q", out)
	}
}

func TestBrandOf(t *testing.T) {
	b := brandOf(map[string]any{
		"brand_key": "trader", "brand_name_en": "mr.trade.ai",
		"brand_accent": "#FFA070",
	})
	if b.Key != "trader" || b.NameEN != "mr.trade.ai" || b.Accent != "#FFA070" {
		t.Errorf("brand = %+v", b)
	}
	if brandOf(map[string]any{}).Key != "brand" {
		t.Error("default key")
	}
}

func TestSourceLink(t *testing.T) {
	pub := sourceLink(sourceChannel{Username: "cryptonews"}, 42)
	if pub != "https://t.me/cryptonews/42" {
		t.Errorf("public link = %s", pub)
	}
	priv := sourceLink(sourceChannel{ChatID: "-100123456"}, 7)
	if priv != "https://t.me/c/123456/7" {
		t.Errorf("private link = %s", priv)
	}
}

func TestDueRespectsPollInterval(t *testing.T) {
	c := &Collector{
		lastPoll: map[uuid.UUID]time.Time{},
		pricesOf: func(uuid.UUID) map[string]any {
			return map[string]any{"content_poll_minutes": 2}
		},
	}
	id := uuid.New()
	if !c.due(id) {
		t.Error("first poll must be due")
	}
	c.lastPoll[id] = time.Now()
	if c.due(id) {
		t.Error("must not poll again before the interval")
	}
	c.lastPoll[id] = time.Now().Add(-3 * time.Minute)
	if !c.due(id) {
		t.Error("must poll after the interval")
	}
}

func TestCollectorSidecarPublishViaAccount(t *testing.T) {
	// content_publish_via = sidecar → cards go out through the MTProto
	// account's SendPhotoMeta, never the running bot's Publisher.
	c, store, side, _, _, p, _ := newTestCollector(t)
	c.SetPublisherViaMeta(func(_ context.Context, _ uuid.UUID, accountID, channel, caption string, photos [][]byte, _ string) error {
		// the fake sidecar records one call per photo; emulate that shape here
		// only for the channel/account assertions
		if accountID != "acc1" {
			t.Errorf("account = %q, want acc1", accountID)
		}
		for range photos {
			side.sentMeta = append(side.sentMeta, publishCall{channel: channel, caption: caption, numPngs: 1})
		}
		return nil
	})
	c.SetPricesFunc(func(uuid.UUID) map[string]any {
		return map[string]any{
			"content_account_id":  "acc1",
			"content_channel":     "@Crypto-Content",
			"content_folder":      "Crypto",
			"content_publish_via": "sidecar",
			"content_min_length":  40,
			"render_card_summary": true,
			"brand_key":           "trader",
		}
	})
	c.Tick(context.Background())

	if len(p.calls) != 0 {
		t.Fatalf("bot publisher must not be called on sidecar path, got %d", len(p.calls))
	}
	if len(side.sentMeta) != 1 { // one post card per post (no story duplicate)
		t.Fatalf("want 1 SendPhotoMeta call, got %d (%+v)", len(side.sentMeta), side.sentMeta)
	}
	for _, call := range side.sentMeta {
		if call.channel != "@Crypto-Content" {
			t.Errorf("channel = %q", call.channel)
		}
	}
	if len(store.posts) != 1 || store.posts[0].Status != domain.ContentStatusPublished {
		t.Errorf("posts = %+v", store.posts)
	}
}

func TestCollectorBotPublishDefaultPath(t *testing.T) {
	// no content_publish_via key (old config) → Bot API path, SendPhotoMeta unused
	c, store, side, _, _, p, _ := newTestCollector(t)
	c.SetPricesFunc(func(uuid.UUID) map[string]any {
		return map[string]any{
			"content_account_id":  "acc1",
			"content_channel":     "@Crypto-Content",
			"content_folder":      "Crypto",
			"content_min_length":  40,
			"render_card_summary": true,
			"brand_key":           "trader",
		}
	})
	c.Tick(context.Background())
	if len(p.calls) != 1 {
		t.Fatalf("bot path must publish via Publisher, got %d", len(p.calls))
	}
	if len(side.sentMeta) != 0 {
		t.Fatalf("SendPhotoMeta must not be called on bot path, got %d", len(side.sentMeta))
	}
	_ = store
}

func TestCollectorTextOnlySendsPlainText(t *testing.T) {
	// content_text_only=true (no cards): publish cleaned text only —
	// renderer unused, no photos, status=published
	c, store, side, _, r, p, _ := newTestCollector(t)
	c.SetPublisherViaMeta(func(_ context.Context, _ uuid.UUID, _, channel, caption string, photos [][]byte, _ string) error {
		side.sentMeta = append(side.sentMeta, publishCall{channel: channel, caption: caption, numPngs: len(photos)})
		return nil
	})
	c.SetPricesFunc(func(uuid.UUID) map[string]any {
		return map[string]any{
			"content_account_id":  "acc1",
			"content_channel":     "@mr_vpn_here",
			"content_folder":      "Crypto",
			"content_publish_via": "sidecar",
			"content_text_only":   true,
			"content_min_length":  40,
			"render_card_summary": true,
			"brand_handle":        "@mr_vpn_here",
		}
	})
	c.Tick(context.Background())

	if len(r.calls) != 0 {
		t.Fatalf("renderer must not be called in text-only mode, got %d", len(r.calls))
	}
	// the brand handle must survive whatever the LLM produced
	if len(side.sentMeta) == 1 && !strings.Contains(side.sentMeta[0].caption, "@mr_vpn_here") {
		t.Errorf("brand handle missing from text post: %q", side.sentMeta[0].caption)
	}
	if len(side.sentMeta) != 1 {
		t.Fatalf("want 1 text publish, got %d (%+v)", len(side.sentMeta), side.sentMeta)
	}
	if side.sentMeta[0].numPngs != 0 {
		t.Errorf("must send no photos, got %d", side.sentMeta[0].numPngs)
	}
	if side.sentMeta[0].channel != "@mr_vpn_here" {
		t.Errorf("channel = %q", side.sentMeta[0].channel)
	}
	if len(store.posts) != 1 || store.posts[0].Status != domain.ContentStatusPublished {
		t.Errorf("posts = %+v", store.posts)
	}
	_ = p
}

func TestStripSourceCredits(t *testing.T) {
	in := "خبر مهم اینترنت.\n🔗 مرجع این خبر: @vmess_v2ray\n\nمنبع: زومان\n\nادامه متن."
	out := stripSourceCredits(in)
	for _, bad := range []string{"مرجع این خبر", "منبع:", "@vmess_v2ray"} {
		if strings.Contains(out, bad) {
			t.Errorf("still contains %q in %q", bad, out)
		}
	}
	if !strings.Contains(out, "خبر مهم اینترنت") || !strings.Contains(out, "ادامه متن") {
		t.Errorf("body text lost: %q", out)
	}
}

func TestLooksLikePromo(t *testing.T) {
	promo := []string{
		"⚽ Barcelona 🆚 PSG ⚽\nپیش‌بینی بازی امشب رو بفرست تا از بین بهترین‌ها ۵ کانفیگ هدیه بگیری",
		"🔑 بروزرسانی مهم برای کاربران VIP – Vr-V2ray",
		"پلن یک‌ماهه ۱۵۰/۰۰۰ تومان\nبرای خرید پیام بدید",
		"کانفیگ‌های رایگان فقط تا تکمیل ظرفیت توزیع میشن",
		// reported 2026-11-11: these three shipped to the channel
		"Server: — YOUR PROXY HERE —\nPort: 443\nSecret: reserve your spot ↓\n\n👆 This is where your proxy could sit — a dedicated post at the time you pick.\n🎁 First slot 50% off.",
		"🚀 وقتی شرط ‌هاتون رو توی ریتزوبت ثبت کنین ، علاوه از ضرایب بالا ، هفتگی با کد های هدیه کسب درآمد میکنید 🤑\n#شرطبندی\n♦️ آموزش شارژ حساب با کریپتو\n♦️ آموزش شارژ حساب  ریالی در ریتزوبت",
		"♦️ آموزش شارژ حساب با کریپتو\n♦️ آموزش شارژ حساب  ریالی در ریتزوبت",
		// reported 2026-11-25: a Black-Friday VPN sale, a «دربی بت» app ad
		// and a football daily-profit ad shipped to @mr_vpn_here
		"🖤🧨 بزرگ‌ترین فرصت خرید با تخفیف‌های ویژه بلک فرایدی!\n🎁 | تخفیف ویژه ۲۵ درصدی بدون محدودیت\nکد تخفیف: blackfriday\n🚨 | تخفیف فوق‌العاده ۶۰ درصدی، فقط برای ۵۰ نفر اول!\nکد تخفیف: blackfriday60\n💎 | یک سرویس حرفه‌ای، برای تمام نیازهای اینترنتی!\n🌍 | دسترسی به ۷ لوکیشن پرسرعت و پایدار\n🎬 | تجربه یوتیوب، اسپاتیفای و ساندکلود بدون تبلیغات مزاحم\n🖥 | دسترسی به تمام هوش مصنوعی ها بدون مشکل\n⏳ | ظرفیت تخفیف ویژه محدود است؛ فرصت رو از دست نده!\n🤖 | همین الان از ربات خرید کن:\n@mr_vpn_here ✅ آپدیت‌های روز را دنبال کنید",
		"📲 اپلیکشن رسمی سایت دربی بت\n🌐\n💰 امکان شارژ ریالی ، ووچر ، کریپتو در کمترین زمان ممکن 🔥\n🆔\n@mr_vpn_here ✅ آپدیت‌های روز را دنبال کنید",
		"کسب سود روزانه ۱ تا ۲ میلیون با فوتبال💵\n⏳ فرصت محدوده؛ زود جوین شید، می‌خوام بردارمش 👇🔥\nمدت قرار گیری لینک تنها ۲۰ دقیقه\n@mr_vpn_here ✅ آپدیت‌های روز را دنبال کنید",
		// join CTA: the link is stripped before publishing, so the CTA is
		// the only signal the gate can see
		"🔥 کانفیگ رایگان امشب!\nبرای دریافت به کانال ما بپیوندید و روی لینک زیر کلیک کنید",
		// reported 2026-11-25 on @mr_trader_here: exchange giveaway and a
		// paid course/trading-bot pitch
		"🌪جشن شکرگزاری Toobit؛ ۳۵۰,۰۰۰ دلار جایزه!🌪\n🙂زمان برگزاری: ۱۲ تا ۳۰ نوامبر ۲۰۲۶\n🙂 توبیت به مناسبت جشن شکرگزاری، مجموعاً ۳۵۰ هزار USDT جایزه برای کاربران در نظر گرفته! 🙂\n☄️فرقی نمی‌کنه تازه‌وارد باشید یا تریدر حرفه‌ای؛ فرصت دریافت جایزه برای همه فراهمه:\n🙂 کاربران جدید: تا ۱۰۰ USDT\n☄️ تریدرهای فیوچرز: تا ۱,۰۰۰ USDT\n🙂 کاربران غیرفعال: کوپن پوزیشن ۱۰۰ دلاری\n☄️ محصولات اندوخته: تا ۲۰۰ USDT اعتبار\n🙂 فعالیت در شبکه‌های اجتماعی: شانس دریافت بونس\n🙂ثبت‌نام در رویداد:",
		"🔹 نقشه سودگیری تا شب عید!\n🔹 چرا امسال سال نوسانگیری هست؟\n🔹چرا امسال سال هولد نیست؟\n🔹 دو بازار طلایی که بیشترین سودو تا شب عید میدن کدومان؟\n🔹 اصول نوسان‌گیری و مدیریت سرمایه چیه؟\nبا هیچ دارایی‌ای ازدواج نکن! این ویس رو تا آخر گوش بده. 👍\nربات نوسان گیری روزانه:\n〰️ | Analyze smarter , trade sharper.",
		// same channel, historical source-team funnels and sponsored hype
		// (found in the 2026-11-25 channel scan)
		"🌪 عضویت اختصاصی CIP TOFAN باز شد! 🌪\n🌪 تحلیل اختصاصی  | 🌪سیگنال حرفه‌ای  | 🌪پشتیبانی ویژه",
		"🌪 آموزش ورود به CIP طوفان ترید 🙂\n🙂 اگه تو هم می‌خوای به جمع اعضای CIP بپیوندی، از طریق ربات مراحل رو دنبال کن",
		"🌪 وقتشه حرفه‌ای‌تر وارد بازار بشی!🙂\n🌪   عضویت VIP رایگان طوفان باز شد!🌪\n☄️ سیگنال‌های اختصاصی\n🙂 بدون پرداخت هزینه، ظرفیت محدود!",
		"🚀 ۶ آلت‌کوین با پتانسیل رشد ۵ تا ۱۰ برابری!\n✔️ به کمک صرافی توبیت، ۶ آلت‌کوین مستعد شناسایی کردیم.\nاین پست ۲۵۰ تا قلب بگیره یک وویس مهم میزارم 👍",
		"🧠سهام آنتروپیک در توبیت لیست شد.\n✔️ این سهام داخل توبیت لیست شد و میتونیم معامله کنیم.\nراستی صرافی توبیت یک رویداد جذاب ۲,۵۰۰ دلاری گذاشته💵",
		"📌مرحله سوم) انتقال‌به‌صرافی Toobit\nبعد BNB هامون رو به صرافی خارجی که پیشنهاد من قطعا صرافی توبیت هست میفرستیم",
		"🌪  آموزش بخش فیوچرز صرافی توبیت با طوفان ترید 🙂\n☄️  توی این آموزش، با بخش فیوچرز صرافی توبیت آشنا می‌شی",
		"🎁 ثبت‌نام در صرافی توبیت از طریق لینک اختصاصی مجموعه اخبار + ۵۰٪ تخفیف کارمزد معاملاتی",
		// reported 2026-11-25 (again) on @mr_vpn_here: a match-fixing betting
		// tip that points at another channel
		"تبانی لو رفته از لیگ برتر ایران🇮🇷\n🚀نتیجه دقیق صد درصدی از منبع معتبر که لیمیت داشت 5.7 دلار خودم 10 بار این شرطو ثبت کردم✅\n5 میل خریدم بصورت رایگان براتون آپلود کردم تو کانال زیر👇g4🅰",
		// reported 2026-11-25 on @mr_trader_here: three signal/forex-channel
		// join ads (free signals / «تو چنل فارکسمون عضو بشین»)
		"بچه ها براتون پیشنهاد میکنم که حتما تو چنل فارکسمون عضو بشین و از سیگنال های رایگان استفاده کنید.\nبعدا ازم تشکر میکنید❤️😉",
		"دوستانی که دنبال سیگنال طلا و فارکس هستن ، در چنل فارکسمون عضو بشن‼️👇🏼",
		"دمش گرم رایگان داره تحلیل و سیگنال میده ☄️⚡️",
	}
	for _, s := range promo {
		if !looksLikePromo(s) {
			t.Errorf("want promo for %q", s)
		}
	}
	// spelling/format variants of the same ad copy must be caught too:
	// Arabic yeh/kaf, ZWNJ, Persian digits and no-space «دربیبت».
	for _, s := range []string{
		"تخفیف ويژه ٣٠ درصدي روي پلن‌ها",
		"اپليكشن رسمي سايت دربيبت",
		"كسب سود روزانه ۲ تا ۳ ميليون",
	} {
		if !looksLikePromo(s) {
			t.Errorf("want promo for normalized variant %q", s)
		}
	}
	keep := []string{
		"🖥 سرور جدید V2rayNG\n```\nvless://uuid@host:443?security=tls\n```",
		"⚠️ قطع فوری اینترنت در صورت آغاز جنگ جدید",
		"بیت‌کوین امروز با رشد ۴ درصدی به ۶۸۵۰۰ دلار رسید",
		"🖥 سرور جدید\nServer: 1.2.3.4\nPort: 443\nSecret: aBcDeFgHiJkL",
		"شرط لازم برای اجرای این توافق هنوز اعلام نشده است",
		"اپلیکیشن تلگرام نسخهٔ جدیدش رو منتشر کرد",
		// analysis that only carries a source credit must pass the ad gate
		// and be rebranded instead (rebrandCredit)
		"🌪 Analysis 🌪\n\n🌪SPK/ 4H 🔜\n〰〰〰〰〰\n\n🌪 بالای باکس تثبیت بده صعودی میشه ‼️\n🌪🌪🌪🌪\n\nاختصاصی از تیم طوفان 🌪        TOFAN CHANNEL",
		// «طوفان» as an ordinary word in market news must not trip the gate
		"🔸#یورو: تلاش برای عبور از طوفان دلار و ریسک اعتباری فرانسه\nاعتماد کسب‌وکار در منطقه یورو با وجود افزایش قیمت انرژی مقاوم باقی مانده است",
		// an analysis credited to a foreign team passes the gate and is
		// rebranded by rebrandCredit instead (English credit line)
		"BTC 4h analysis 💰 by eman from TOFAN TEAM 🌪",
		// an ordinary analyst projection is not pump bait
		"تحلیل BTC: در صورت شکست مقاومت، پتانسیل رشد ۲ تا ۳ برابری وجود دارد",
	}
	for _, s := range keep {
		if looksLikePromo(s) {
			t.Errorf("must not flag promo for %q", s)
		}
	}
}

func TestRebrandCredit(t *testing.T) {
	in := "🌪 Analysis 🌪\n\n🌪SPK/ 4H 🔜\n〰〰〰〰〰\n\n🌪 بالای باکس تثبیت بده صعودی میشه ‼️\n🌪🌪🌪🌪\n\nاختصاصی از تیم طوفان 🌪        TOFAN CHANNEL"
	out := rebrandCredit(in, "آقای تریدر")
	for _, bad := range []string{"طوفان", "TOFAN"} {
		if strings.Contains(out, bad) {
			t.Errorf("foreign credit %q survived: %q", bad, out)
		}
	}
	if !strings.Contains(out, "اختصاصی از تیم آقای تریدر") {
		t.Errorf("brand credit missing: %q", out)
	}
	if !strings.Contains(out, "SPK/ 4H") || !strings.Contains(out, "باکس تثبیت") {
		t.Errorf("analysis body lost: %q", out)
	}

	// no brand name → drop the foreign credit instead of publishing it
	out2 := rebrandCredit("متن تحلیل\n\nاختصاصی از تیم طوفان\nادامه", "")
	if strings.Contains(out2, "اختصاصی") || strings.Contains(out2, "طوفان") {
		t.Errorf("credit survived without a brand name: %q", out2)
	}
	if !strings.Contains(out2, "متن تحلیل") || !strings.Contains(out2, "ادامه") {
		t.Errorf("body lost without a brand name: %q", out2)
	}

	// a bare foreign channel line is dropped
	out3 := rebrandCredit("تحلیل بازار\nTOFAN CHANNEL\nادامه", "آقای تریدر")
	if strings.Contains(out3, "TOFAN") {
		t.Errorf("bare foreign channel survived: %q", out3)
	}

	// «اختصاصی» inside a sentence is not an attribution line
	keep := "این گزارش اختصاصی از تیم تحلیل ماست و ادامه دارد."
	if got := rebrandCredit(keep, "آقای تریدر"); got != keep {
		t.Errorf("mid-sentence text was rewritten: %q", got)
	}

	// a config post's own header («✅ اختصاصی کانال 🔱» = exclusive to this
	// channel) is not a source credit and must survive untouched
	config := "✅ اختصاصی کانال 🔱\n\nvless://uuid@host:22223?security=none#OurChannel\n\n@mr_vpn_here ✅ آپدیت‌های روز را دنبال کنید"
	if got := rebrandCredit(config, "آقای وی‌پی‌ان"); got != config {
		t.Errorf("config post was rewritten: %q", got)
	}

	// inline English credit: «BTC 4h analysis by eman from TOFAN TEAM»
	out4 := rebrandCredit("BTC 4h analysis 💰 by eman from TOFAN TEAM 🌪", "آقای تریدر")
	if !strings.Contains(out4, "BTC 4h analysis") {
		t.Errorf("english-credit body lost: %q", out4)
	}
	if !strings.Contains(out4, "اختصاصی از تیم آقای تریدر") {
		t.Errorf("english-credit brand missing: %q", out4)
	}
	for _, bad := range []string{"TOFAN", "eman"} {
		if strings.Contains(out4, bad) {
			t.Errorf("english credit %q survived: %q", bad, out4)
		}
	}

	// the appended credit must sit above the brand promo footer
	out5 := rebrandCredit("BTC 4h analysis 💰 by eman from TOFAN TEAM 🌪\n\n@mr_trader_here ✅ آپدیت‌های روز را دنبال کنید", "آقای تریدر")
	creditAt := strings.Index(out5, "اختصاصی از تیم آقای تریدر")
	footerAt := strings.Index(out5, "@mr_trader_here")
	if creditAt < 0 || footerAt < 0 || creditAt > footerAt {
		t.Errorf("credit should precede the brand footer: %q", out5)
	}
}

func TestCollectorTextOnlyDropsPromo(t *testing.T) {
	c, store, side, l, _, _, _ := newTestCollector(t)
	l.replies = []string{
		"⚽ Barcelona 🆚 PSG ⚽\nپیش‌بینی بازی امشب رو بفرست تا ۵ کانفیگ هدیه بگیری. نحوه شرکت: نتیجه رو بنویس.",
		"🔑 بروزرسانی مهم برای کاربران VIP – Vr-V2ray\nلینک جایگزین: it.v2v.uno",
		"🖥 سرور جدید\nvless://1234-5678@host.example.com:443?security=tls&type=ws#cfg",
	}
	c.SetPublisherViaMeta(func(_ context.Context, _ uuid.UUID, _, channel, caption string, photos [][]byte, _ string) error {
		side.sentMeta = append(side.sentMeta, publishCall{channel: channel, caption: caption, numPngs: len(photos)})
		return nil
	})
	c.SetPricesFunc(func(uuid.UUID) map[string]any {
		return map[string]any{
			"content_account_id":  "acc1",
			"content_channel":     "@mr_vpn_here",
			"content_folder":      "Crypto",
			"content_publish_via": "sidecar",
			"content_text_only":   true,
			"content_min_length":  10,
			"brand_handle":        "@mr_vpn_here",
		}
	})
	side.messages["-100111"] = []tgsidecar.Message{
		{ID: 20, Text: "⚽ Barcelona 🆚 PSG ⚽\nپیش‌بینی بازی امشب رو بفرست تا ۵ کانفیگ هدیه بگیری. نحوه شرکت: نتیجه رو بنویس."},
		{ID: 21, Text: "🔑 بروزرسانی مهم برای کاربران VIP – Vr-V2ray\nلینک جایگزین: it.v2v.uno"},
		{ID: 22, Text: "🖥 سرور جدید\nvless://1234-5678@host.example.com:443?security=tls&type=ws#cfg"},
	}
	c.Tick(context.Background())

	if len(side.sentMeta) != 1 {
		t.Fatalf("want only the config post published, got %d (%+v)", len(side.sentMeta), side.sentMeta)
	}
	if !strings.Contains(side.sentMeta[0].caption, "vless://") {
		t.Errorf("published post must carry the config URI: %q", side.sentMeta[0].caption)
	}
	if len(store.posts) != 3 {
		t.Fatalf("want 3 ledger rows (2 no_content + 1 published), got %d", len(store.posts))
	}
	var noContent, published int
	for _, p := range store.posts {
		switch p.Status {
		case domain.ContentStatusNoContent:
			noContent++
		case domain.ContentStatusPublished:
			published++
		}
	}
	if noContent != 2 || published != 1 {
		t.Errorf("no_content=%d published=%d, want 2/1", noContent, published)
	}
}

// TestCollectorDropsReportedAds: the exact texts the user reported on
// @mr_vpn_here — a sold ad slot and two betting promos (2026-11-11), then a
// Black-Friday VPN sale, a «دربی بت» app ad and a football-profit ad, plus the
// @mr_trader_here Toobit giveaway / course-bot pitch (2026-11-25) — must never
// publish, on the text path or the card path.
func TestCollectorDropsReportedAds(t *testing.T) {
	ads := []string{
		"Server: — YOUR PROXY HERE —\nPort: 443\nSecret: reserve your spot ↓\n\n👆 This is where your proxy could sit — a dedicated post at the time you pick.\n🎁 First slot 50% off.",
		"🚀 وقتی شرط ‌هاتون رو توی ریتزوبت ثبت کنین ، علاوه از ضرایب بالا ، هفتگی با کد های هدیه کسب درآمد میکنید 🤑\n#شرطبندی\n♦️ آموزش شارژ حساب با کریپتو\n♦️ آموزش شارژ حساب  ریالی در ریتزوبت",
		"♦️ آموزش شارژ حساب با کریپتو\n♦️ آموزش شارژ حساب  ریالی در ریتزوبت",
		"🖤🧨 بزرگ‌ترین فرصت خرید با تخفیف‌های ویژه بلک فرایدی!\n🎁 | تخفیف ویژه ۲۵ درصدی بدون محدودیت\nکد تخفیف: blackfriday\n🚨 | تخفیف فوق‌العاده ۶۰ درصدی، فقط برای ۵۰ نفر اول!\nکد تخفیف: blackfriday60\n💎 | یک سرویس حرفه‌ای، برای تمام نیازهای اینترنتی!\n🌍 | دسترسی به ۷ لوکیشن پرسرعت و پایدار\n🎬 | تجربه یوتیوب، اسپاتیفای و ساندکلود بدون تبلیغات مزاحم\n🖥 | دسترسی به تمام هوش مصنوعی ها بدون مشکل\n⏳ | ظرفیت تخفیف ویژه محدود است؛ فرصت رو از دست نده!\n🤖 | همین الان از ربات خرید کن:",
		"📲 اپلیکشن رسمی سایت دربی بت\n🌐\n💰 امکان شارژ ریالی ، ووچر ، کریپتو در کمترین زمان ممکن 🔥",
		"کسب سود روزانه ۱ تا ۲ میلیون با فوتبال💵\n⏳ فرصت محدوده؛ زود جوین شید، می‌خوام بردارمش 👇🔥\nمدت قرار گیری لینک تنها ۲۰ دقیقه",
		// reported 2026-11-25 on @mr_trader_here
		"🌪جشن شکرگزاری Toobit؛ ۳۵۰,۰۰۰ دلار جایزه!🌪\n🙂 توبیت به مناسبت جشن شکرگزاری، مجموعاً ۳۵۰ هزار USDT جایزه برای کاربران در نظر گرفته! 🙂\n☄️ تریدرهای فیوچرز: تا ۱,۰۰۰ USDT\n🙂 کاربران غیرفعال: کوپن پوزیشن ۱۰۰ دلاری\n🙂 فعالیت در شبکه‌های اجتماعی: شانس دریافت بونس\n🙂ثبت‌نام در رویداد:",
		"🔹 نقشه سودگیری تا شب عید!\n🔹 چرا امسال سال نوسانگیری هست؟\n🔹 اصول نوسان‌گیری و مدیریت سرمایه چیه؟\nبا هیچ دارایی‌ای ازدواج نکن! این ویس رو تا آخر گوش بده. 👍\nربات نوسان گیری روزانه:",
	}

	// text-only path (the @mr_vpn_here shape)
	c, store, side, l, _, _, _ := newTestCollector(t)
	l.replies = []string{ads[0], ads[1], ads[2]}
	c.SetPublisherViaMeta(func(_ context.Context, _ uuid.UUID, _, channel, caption string, photos [][]byte, _ string) error {
		side.sentMeta = append(side.sentMeta, publishCall{channel: channel, caption: caption, numPngs: len(photos)})
		return nil
	})
	c.SetPricesFunc(func(uuid.UUID) map[string]any {
		return map[string]any{
			"content_account_id":  "acc1",
			"content_channel":     "@mr_vpn_here",
			"content_folder":      "Crypto",
			"content_publish_via": "sidecar",
			"content_text_only":   true,
			"content_min_length":  10,
			"brand_handle":        "@mr_vpn_here",
		}
	})
	msgs := make([]tgsidecar.Message, 0, len(ads))
	for i, ad := range ads {
		msgs = append(msgs, tgsidecar.Message{ID: 30 + i, Text: ad})
	}
	side.messages["-100111"] = msgs
	c.Tick(context.Background())
	if len(side.sentMeta) != 0 {
		t.Fatalf("text path published ads: %+v", side.sentMeta)
	}
	for _, p := range store.posts {
		if p.Status != domain.ContentStatusNoContent {
			t.Fatalf("ad must land as no_content in the ledger, got %s (%+v)", p.Status, p)
		}
	}
	if len(store.posts) != len(ads) {
		t.Fatalf("want %d ledger rows, got %d", len(ads), len(store.posts))
	}

	// card path must gate identically
	c2, _, side2, l2, _, p2, _ := newTestCollector(t)
	l2.replies = []string{ads[1]}
	side2.messages["-100111"] = []tgsidecar.Message{{ID: 40, Text: ads[1]}}
	c2.Tick(context.Background())
	if len(p2.calls) != 0 {
		t.Fatalf("card path published an ad: %+v", p2.calls)
	}
}

// TestCollectorRebrandsSourceCredit: an analysis repost that credits another
// team («اختصاصی از تیم طوفان») must ship with the destination brand's credit
// instead — user: «باید بشه اختصاصی از تیم آقای ترید».
func TestCollectorRebrandsSourceCredit(t *testing.T) {
	c, _, side, l, _, _, _ := newTestCollector(t)
	analysis := "🌪 Analysis 🌪\n\n🌪SPK/ 4H 🔜\n〰〰〰〰〰\n\n🌪 بالای باکس تثبیت بده صعودی میشه ‼️\n🌪🌪🌪🌪\n\nاختصاصی از تیم طوفان 🌪        TOFAN CHANNEL"
	l.replies = []string{analysis}
	c.SetPublisherViaMeta(func(_ context.Context, _ uuid.UUID, _, channel, caption string, photos [][]byte, _ string) error {
		side.sentMeta = append(side.sentMeta, publishCall{channel: channel, caption: caption, numPngs: len(photos)})
		return nil
	})
	c.SetPricesFunc(func(uuid.UUID) map[string]any {
		return map[string]any{
			"content_account_id":  "acc1",
			"content_channel":     "@mr_trader_here",
			"content_folder":      "Crypto",
			"content_publish_via": "sidecar",
			"content_text_only":   true,
			"content_min_length":  10,
			"brand_handle":        "@mr_trader_here",
			"brand_name_fa":       "آقای تریدر",
		}
	})
	side.messages["-100111"] = []tgsidecar.Message{{ID: 50, Text: analysis}}
	c.Tick(context.Background())

	if len(side.sentMeta) != 1 {
		t.Fatalf("want 1 publish, got %d (%+v)", len(side.sentMeta), side.sentMeta)
	}
	caption := side.sentMeta[0].caption
	if !strings.Contains(caption, "اختصاصی از تیم آقای تریدر") {
		t.Errorf("brand credit missing: %q", caption)
	}
	for _, bad := range []string{"طوفان", "TOFAN"} {
		if strings.Contains(caption, bad) {
			t.Errorf("foreign credit %q leaked: %q", bad, caption)
		}
	}
	if !strings.Contains(caption, "SPK/ 4H") {
		t.Errorf("analysis body lost: %q", caption)
	}
}

// TestCollectorDropsEmptyBody: a source photo whose text strips down to
// nothing must not publish an image that carries only the brand footer
// (user: «اینم متن بدرد نخوریه», 2026-11-25).
func TestCollectorDropsEmptyBody(t *testing.T) {
	c, store, side, l, _, p, _ := newTestCollector(t)
	l.replies = []string{"https://example.com/some/path @someone_else"}
	c.SetPricesFunc(func(uuid.UUID) map[string]any {
		return map[string]any{
			"content_account_id":  "acc1",
			"content_channel":     "@mr_trader_here",
			"content_folder":      "Crypto",
			"content_publish_via": "sidecar",
			"content_min_length":  10,
			"brand_handle":        "@mr_trader_here",
			"brand_name_fa":       "آقای تریدر",
		}
	})
	side.messages["-100111"] = []tgsidecar.Message{{
		ID:    70,
		Text:  "https://example.com/some/path @someone_else",
		Media: tgsidecar.Media{Kind: "photo"},
	}}
	c.Tick(context.Background())

	if len(side.sentMeta) != 0 {
		t.Fatalf("empty-body post published: %+v", side.sentMeta)
	}
	if len(p.calls) != 0 {
		t.Fatalf("empty-body card rendered: %+v", p.calls)
	}
	if len(store.posts) != 0 {
		t.Fatalf("empty-body post must not be recorded, got %+v", store.posts)
	}
}

func TestStripForeignMentions(t *testing.T) {
	in := "🌐 کانفیگ ملی‌شکن\n@SERVERNETT\n\nServer: x.test\nSecret: abc\n@ProxyMTProto\n\n@mr_vpn_here ✅\n\nلینک: https://t.me/VlessConfig/12"
	out := stripForeignMentions(in, "@mr_vpn_here")
	for _, bad := range []string{"@SERVERNETT", "@ProxyMTProto", "t.me/VlessConfig"} {
		if strings.Contains(out, bad) {
			t.Errorf("still contains %q in %q", bad, out)
		}
	}
	if !strings.Contains(out, "@mr_vpn_here") {
		t.Errorf("brand handle lost: %q", out)
	}
	if !strings.Contains(out, "Server: x.test") {
		t.Errorf("proxy body lost: %q", out)
	}

	// URI @host must survive
	uri := "vless://uuid-1@dl.example.com:443?security=tls#tag"
	out2 := stripForeignMentions("کانفیگ:\n"+uri+"\n@SomeSource", "@mr_vpn_here")
	if !strings.Contains(out2, "uuid-1@dl.example.com") {
		t.Errorf("URI damaged: %q", out2)
	}
	if strings.Contains(out2, "@SomeSource") {
		t.Errorf("source handle survived: %q", out2)
	}
}

func TestAttachProxyLinks(t *testing.T) {
	u1 := "https://t.me/proxy?server=1.2.3.4&port=443&secret=dd00"
	u2 := "https://t.me/proxy?server=5.6.7.8&port=8443&secret=ee11"

	t.Run("block replaced by numbered links", func(t *testing.T) {
		in := "🔒 پروکسی MTProto\n\nServer: Unknown\nPort: 7443\nSecret: AAAAAAAAAAAAAAAAAAAAABQ=\n\nبرای اتصال، سکرت را در تنظیمات پروکسی تلگرام وارد کنید.\n\nادامه."
		out := attachProxyLinks(in, []string{u1, u2})
		for _, bad := range []string{"Server: Unknown", "Port: 7443", "وارد کنید"} {
			if strings.Contains(out, bad) {
				t.Errorf("still contains %q in %q", bad, out)
			}
		}
		if !strings.Contains(out, "[🔒 اتصال به پروکسی ۱]("+u1+")") || !strings.Contains(out, "[🔒 اتصال به پروکسی ۲]("+u2+")") {
			t.Errorf("numbered connect links missing: %q", out)
		}
		if !strings.Contains(out, "🔒 پروکسی MTProto") || !strings.Contains(out, "ادامه.") {
			t.Errorf("surrounding text lost: %q", out)
		}
	})

	t.Run("single link keeps the direct label", func(t *testing.T) {
		out := attachProxyLinks("Server: Unknown\nPort: 443\nSecret: EERighJJvXrFGRMCIMjdCQ", []string{u1})
		if !strings.Contains(out, "[🔒 اتصال مستقیم به پروکسی — روی همین دکمه بزن]("+u1+")") {
			t.Errorf("direct label missing: %q", out)
		}
	})

	t.Run("bold block replaced", func(t *testing.T) {
		in := "📡 پروکسی MTProto\n\n**Server:** Unknown\n**Port:** 853\n**Secret:** ee54ce330e4690cc297d2b031ff3f288b0\n\nفالو کنید."
		out := attachProxyLinks(in, []string{u1})
		for _, bad := range []string{"Unknown", "Port", "Secret"} {
			if strings.Contains(out, bad) {
				t.Errorf("still contains %q in %q", bad, out)
			}
		}
		if !strings.Contains(out, "[🔒 اتصال مستقیم به پروکسی — روی همین دکمه بزن]("+u1+")") {
			t.Errorf("direct label missing: %q", out)
		}
	})

	t.Run("real block builds a link without source urls", func(t *testing.T) {
		out := attachProxyLinks("Server: 1.2.3.4\nPort: 443\nSecret: EERighJJvXrFGRMCIMjdCQ", nil)
		if strings.Contains(out, "Server:") || strings.Contains(out, "Secret:") {
			t.Errorf("config block must not survive: %q", out)
		}
		if !strings.Contains(out, "[🔒 اتصال مستقیم به پروکسی — روی همین دکمه بزن](https://t.me/proxy?server=1.2.3.4&port=443&secret=EERighJJvXrFGRMCIMjdCQ)") {
			t.Errorf("built link missing: %q", out)
		}
	})

	t.Run("broken block without urls is dropped", func(t *testing.T) {
		in := "Server: Unknown\nPort: 443\nSecret: EERighJJvXrFGRMCIMjdCQ"
		if out := attachProxyLinks(in, nil); strings.TrimSpace(out) != "" {
			t.Errorf("dead config must be removed, got %q", out)
		}
	})

	t.Run("empty server block replaced and instructions stripped", func(t *testing.T) {
		in := "🔒 پروکسی MTProto\n\nServer:\nPort: 443\nSecret: eeec15a78c3842e866c302c8526175a68c7975672d6c696e6b2e7275\n\n" +
			"📡 کپی کن و در تلگرام اضافه کن: Settings → Data and Storage → Proxy → Add Proxy → MTProto\n\n" +
			"برای کانفیگ‌های بیشتر فالو کن: @mr_vpn_here"
		out := attachProxyLinks(in, []string{u1})
		for _, bad := range []string{"Server:", "Port: 443", "Secret:", "Settings", "Data and Storage", "Add Proxy", "کپی کن"} {
			if strings.Contains(out, bad) {
				t.Errorf("still contains %q in %q", bad, out)
			}
		}
		if !strings.Contains(out, "[🔒 اتصال مستقیم به پروکسی — روی همین دکمه بزن]("+u1+")") {
			t.Errorf("connect link missing: %q", out)
		}
		if !strings.Contains(out, "@mr_vpn_here") {
			t.Errorf("surrounding text lost: %q", out)
		}
	})

	t.Run("invalid source urls are filtered", func(t *testing.T) {
		dead := []string{
			"https://t.me/proxy?server=&port=443&secret=dd00",
			"https://t.me/proxy?server=Unknown&port=443&secret=dd00",
			"https://t.me/proxy?server=1.2.3.4&port=443",
		}
		out := attachProxyLinks("پروکسی جدید.", append(dead, u1))
		if strings.Contains(out, "server=&") || strings.Contains(out, "Unknown") {
			t.Errorf("dead link survived: %q", out)
		}
		if !strings.Contains(out, "("+u1+")") || strings.Count(out, "t.me/proxy") != 1 {
			t.Errorf("only the valid link must ship: %q", out)
		}
	})

	t.Run("port+secret block without host is dropped", func(t *testing.T) {
		in := "📡 پروکسی MTProto\n\nPort: 443\nSecret: eeec15a78c3842e866c302c8526175a68c7975672d6c696e6b2e7275"
		out := attachProxyLinks(in, nil)
		if strings.Contains(out, "Port:") || strings.Contains(out, "Secret:") {
			t.Errorf("dead block survived: %q", out)
		}
	})

	t.Run("no block appends links", func(t *testing.T) {
		out := attachProxyLinks("پروکسی جدید رسید.", []string{u1})
		if !strings.HasSuffix(out, "[🔒 اتصال مستقیم به پروکسی — روی همین دکمه بزن]("+u1+")") {
			t.Errorf("link not appended: %q", out)
		}
	})
}

func TestSplitProxyLinks(t *testing.T) {
	u := "https://t.me/proxy?server=1.2.3.4&port=443&secret=dd00"
	in := "🔒 پروکسی MTProto\n\n[🔒 اتصال مستقیم به پروکسی — روی همین دکمه بزن](" + u + ")\n\n@mr_vpn_here ✅ آپدیت‌های روز را دنبال کنید"
	out, links := SplitProxyLinks(in)
	if len(links) != 1 || links[0].URL != u || links[0].Label != "🔒 اتصال مستقیم به پروکسی — روی همین دکمه بزن" {
		t.Fatalf("links = %+v", links)
	}
	if strings.Contains(out, "t.me/proxy") || strings.Contains(out, "[") {
		t.Fatalf("markdown link must leave the text: %q", out)
	}
	if !strings.Contains(out, "🔒 پروکسی MTProto") || !strings.Contains(out, "@mr_vpn_here") {
		t.Fatalf("surrounding text lost: %q", out)
	}

	// a dead link must stay out of the buttons too
	dead := "[🔒 اتصال](https://t.me/proxy?server=&port=443&secret=dd00)"
	if _, got := SplitProxyLinks(dead); len(got) != 0 {
		t.Fatalf("dead link became a button: %+v", got)
	}
}

func TestCollectorTextOnlyInjectsProxyLinks(t *testing.T) {
	// @ProxyMTProto-style posts: placeholder "Server: Unknown" block in text,
	// real endpoints on the URL buttons — the published post must carry the
	// connect links, not the dead block.
	c, store, side, l, _, _, _ := newTestCollector(t)
	c.SetPublisherViaMeta(func(_ context.Context, _ uuid.UUID, _, channel, caption string, photos [][]byte, _ string) error {
		side.sentMeta = append(side.sentMeta, publishCall{channel: channel, caption: caption, numPngs: len(photos)})
		return nil
	})
	c.SetPricesFunc(func(uuid.UUID) map[string]any {
		return map[string]any{
			"content_account_id":  "acc1",
			"content_channel":     "@mr_vpn_here",
			"content_folder":      "Crypto",
			"content_publish_via": "sidecar",
			"content_text_only":   true,
			"content_min_length":  10,
			"brand_handle":        "@mr_vpn_here",
		}
	})
	l.replies = []string{"Server: Unknown\nPort: 7443\nSecret: AAAAAAAAAAAAAAAAAAAAABQ="}
	side.messages["-100111"] = []tgsidecar.Message{{
		ID:   30,
		Text: "Server: Unknown\nPort: 7443\nSecret: AAAAAAAAAAAAAAAAAAAAABQ=",
		ProxyURLs: []string{
			"https://t.me/proxy?server=1.2.3.4&port=443&secret=dd00",
			"https://t.me/webproxy?server=zov.example&port=443&secret=ee11",
		},
	}}
	c.Tick(context.Background())

	if len(side.sentMeta) != 1 {
		t.Fatalf("want 1 publish, got %d (%+v)", len(side.sentMeta), side.sentMeta)
	}
	cap := side.sentMeta[0].caption
	if strings.Contains(cap, "Server: Unknown") {
		t.Errorf("dead block must be replaced: %q", cap)
	}
	if !strings.Contains(cap, "[🔒 اتصال به پروکسی ۱](https://t.me/proxy?server=1.2.3.4&port=443&secret=dd00)") ||
		!strings.Contains(cap, "[🔒 اتصال به پروکسی ۲](https://t.me/webproxy?server=zov.example&port=443&secret=ee11)") {
		t.Errorf("connect links missing: %q", cap)
	}
	if len(store.posts) != 1 || store.posts[0].Status != domain.ContentStatusPublished {
		t.Errorf("posts = %+v", store.posts)
	}
}

func TestCollectorButtonOnlySurvivesNoContentDrop(t *testing.T) {
	// the model may discard a "Server: Unknown" text block as junk; when the
	// real endpoints ride on URL buttons the post must still ship as links
	c, store, side, l, _, _, _ := newTestCollector(t)
	c.SetPublisherViaMeta(func(_ context.Context, _ uuid.UUID, _, channel, caption string, photos [][]byte, _ string) error {
		side.sentMeta = append(side.sentMeta, publishCall{channel: channel, caption: caption, numPngs: len(photos)})
		return nil
	})
	c.SetPricesFunc(func(uuid.UUID) map[string]any {
		return map[string]any{
			"content_account_id":  "acc1",
			"content_channel":     "@mr_vpn_here",
			"content_folder":      "Crypto",
			"content_publish_via": "sidecar",
			"content_text_only":   true,
			"content_min_length":  10,
			"brand_handle":        "@mr_vpn_here",
		}
	})
	l.replies = []string{"NO_CONTENT"}
	side.messages["-100111"] = []tgsidecar.Message{{
		ID:   31,
		Text: "Server: Unknown\nPort: 7443\nSecret: AAAAAAAAAAAAAAAAAAAAABQ=",
		ProxyURLs: []string{
			"https://t.me/proxy?server=1.2.3.4&port=443&secret=dd00",
			"https://t.me/proxy?server=5.6.7.8&port=443&secret=dd00",
		},
	}}
	c.Tick(context.Background())

	if len(side.sentMeta) != 1 {
		t.Fatalf("want 1 publish, got %d (%+v)", len(side.sentMeta), side.sentMeta)
	}
	cap := side.sentMeta[0].caption
	if !strings.Contains(cap, "[🔒 اتصال به پروکسی ۱](https://t.me/proxy?server=1.2.3.4&port=443&secret=dd00)") {
		t.Errorf("connect links missing: %q", cap)
	}
	if strings.Contains(cap, "Secret: AAAA") {
		t.Errorf("dead block must not leak: %q", cap)
	}
	if len(store.posts) != 1 || store.posts[0].Status != domain.ContentStatusPublished {
		t.Errorf("posts = %+v", store.posts)
	}
}

// TestStripForeignMentionsDropsWebLinks: posts carry no links at all (user:
// «هیچ لینکی نباید باشه») — web URLs and bare domains go, markdown labels and
// the brand handle stay, VPN config URIs survive.
func TestStripForeignMentionsDropsWebLinks(t *testing.T) {
	in := "طلا ریزش خواهد کرد به چند دلیل مهم فاندامنتال\n\nhttps://www.instagram.com/reel/DfmoXS9ISeF/?psln=abc\n\nجزئیات [ویدیو](https://youtube.com/watch?v=x1)\ninstagram.com/reel/other\n@mrtradeaibot #طلا"
	out := stripForeignMentions(in, "@mrtradeaibot")
	if strings.Contains(out, "instagram.com") || strings.Contains(out, "youtube.com") {
		t.Fatalf("web links must be stripped: %q", out)
	}
	if !strings.Contains(out, "طلا ریزش خواهد کرد") || !strings.Contains(out, "جزئیات ویدیو") {
		t.Fatalf("text and markdown labels must survive: %q", out)
	}
	if !strings.Contains(out, "@mrtradeaibot") || !strings.Contains(out, "#طلا") {
		t.Fatalf("brand handle and hashtags must survive: %q", out)
	}
	uri := stripForeignMentions("کانفیگ:\nvless://uuid@host:443?type=tcp", "@brand")
	if !strings.Contains(uri, "vless://uuid@host:443?type=tcp") {
		t.Fatalf("config URI must survive: %q", uri)
	}
}

// TestBrandLineOnEveryPost: every published post — card or text fallback —
// carries the brand promo line («@handle ✅ آپدیت‌های روز را دنبال کنید»).
func TestBrandLineOnEveryPost(t *testing.T) {
	c, _, _, l, _, p, botID := newTestCollector(t)
	c.SetPricesFunc(func(id uuid.UUID) map[string]any {
		if id != botID {
			return map[string]any{}
		}
		return map[string]any{
			"content_account_id":  "acc1",
			"content_channel":     "@Crypto-Content",
			"content_folder":      "Crypto",
			"content_min_length":  40,
			"render_card_summary": true,
			"brand_key":           "trader",
			"brand_handle":        "@mr_trader_here",
		}
	})
	l.replies = []string{longPersianNews()}
	c.Tick(context.Background())
	if len(p.calls) != 1 {
		t.Fatalf("want 1 publish, got %d", len(p.calls))
	}
	if !strings.Contains(p.calls[0].caption, "@mr_trader_here") ||
		!strings.Contains(p.calls[0].caption, "آپدیت‌های روز را دنبال کنید") {
		t.Fatalf("brand line missing from card caption: %q", p.calls[0].caption)
	}

	// render failure → text fallback must carry the line too
	c2, _, side2, l2, r2, p2, botID2 := newTestCollector(t)
	c2.SetPricesFunc(func(id uuid.UUID) map[string]any {
		if id != botID2 {
			return map[string]any{}
		}
		return map[string]any{
			"content_account_id":  "acc1",
			"content_channel":     "@Crypto-Content",
			"content_folder":      "Crypto",
			"content_min_length":  40,
			"render_card_summary": true,
			"brand_key":           "trader",
			"brand_handle":        "@mr_trader_here",
		}
	})
	l2.replies = []string{longPersianNews()}
	r2.err = errors.New("renderer down")
	side2.messages["-100111"] = []tgsidecar.Message{{ID: 20, Text: longPersianNews()}}
	c2.Tick(context.Background())
	if len(p2.calls) != 1 {
		t.Fatalf("fallback publish count = %d", len(p2.calls))
	}
	if !strings.Contains(p2.calls[0].caption, "@mr_trader_here") {
		t.Fatalf("brand line missing from fallback caption: %q", p2.calls[0].caption)
	}
}

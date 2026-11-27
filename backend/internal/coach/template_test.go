package coach

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"

	"sadbot/internal/domain"
	"sadbot/internal/engine"
	"sadbot/internal/llm"
	"sadbot/internal/telegram"

	"github.com/google/uuid"
)

// --- engine fakes ---

type recMsg struct {
	ChatID int64
	Text   string
	KBD    json.RawMessage
}

type recPhoto struct {
	ChatID  int64
	URL     string
	Caption string
}

type recSender struct {
	mu      sync.Mutex
	sent    []recMsg
	deleted []int64
	photos  []recPhoto
	albums  [][]engine.PhotoItem
}

func (r *recSender) Send(ctx context.Context, chatID int64, text string, kbd json.RawMessage, replyTo int64) (*telegram.Message, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.sent = append(r.sent, recMsg{ChatID: chatID, Text: text, KBD: kbd})
	return &telegram.Message{MessageID: int64(len(r.sent)), Chat: telegram.Chat{ID: chatID}}, nil
}

func (r *recSender) Edit(ctx context.Context, chatID, msgID int64, text string, kbd json.RawMessage) error {
	return nil
}

func (r *recSender) AnswerCallback(ctx context.Context, callbackID, text string) error { return nil }

func (r *recSender) SendPhoto(ctx context.Context, chatID int64, fileID, caption string, kbd json.RawMessage) (*telegram.Message, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.photos = append(r.photos, recPhoto{ChatID: chatID, URL: fileID, Caption: caption})
	return &telegram.Message{MessageID: int64(2000 + len(r.photos)), Chat: telegram.Chat{ID: chatID}}, nil
}

func (r *recSender) SendPhotoAlbum(ctx context.Context, chatID int64, items []engine.PhotoItem) ([]*telegram.Message, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.albums = append(r.albums, items)
	out := make([]*telegram.Message, len(items))
	for i := range items {
		out[i] = &telegram.Message{MessageID: int64(1000 + i), Chat: telegram.Chat{ID: chatID}}
	}
	return out, nil
}

func (r *recSender) Delete(ctx context.Context, chatID, msgID int64) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.deleted = append(r.deleted, msgID)
	return nil
}

func (r *recSender) last() recMsg {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.sent) == 0 {
		return recMsg{}
	}
	return r.sent[len(r.sent)-1]
}

func (r *recSender) allText() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var b strings.Builder
	for _, m := range r.sent {
		b.WriteString(m.Text)
		b.WriteString("\n")
	}
	return b.String()
}

type memUsers struct {
	states map[int64]json.RawMessage
}

func newMemUsers() *memUsers { return &memUsers{states: map[int64]json.RawMessage{}} }

func (m *memUsers) Upsert(ctx context.Context, botID, platform string, telegramID int64, username, firstName, lastName *string) (int64, error) {
	return telegramID, nil
}

func (m *memUsers) GetState(ctx context.Context, botID string, userID int64) (json.RawMessage, error) {
	if raw, ok := m.states[userID]; ok {
		return raw, nil
	}
	return json.RawMessage(`{"scene":"home","data":{}}`), nil
}

func (m *memUsers) SetState(ctx context.Context, botID string, userID int64, state json.RawMessage) error {
	m.states[userID] = state
	return nil
}

type memEvents struct{}

func (memEvents) Insert(ctx context.Context, botID string, userID int64, kind string, text *string, meta []byte) error {
	return nil
}

type memConfigs struct{}

func (memConfigs) GetMerged(ctx context.Context, botID string, tpl engine.Template) (map[string]any, map[string]any, map[string]any, error) {
	var texts map[string]any
	if err := json.Unmarshal(tpl.DefaultTexts(), &texts); err != nil {
		return nil, nil, nil, err
	}
	var menus struct {
		Scenes map[string]any `json:"scenes"`
	}
	if err := json.Unmarshal(tpl.DefaultMenus(), &menus); err != nil {
		return nil, nil, nil, err
	}
	prices := map[string]any{}
	if priced, ok := tpl.(engine.Priced); ok {
		_ = json.Unmarshal(priced.DefaultPrices(), &prices)
	}
	return texts, menus.Scenes, prices, nil
}

// llmStub records request bodies and returns a scripted reply per call.
type llmStub struct {
	mu     sync.Mutex
	calls  int
	bodies []string
	reply  func(call int, body string) string
	status func(call int) int
}

func (s *llmStub) handler(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	s.mu.Lock()
	s.calls++
	call := s.calls
	s.bodies = append(s.bodies, string(body))
	status := 200
	if s.status != nil {
		status = s.status(call)
	}
	reply := "برنامهٔ تست"
	if s.reply != nil {
		reply = s.reply(call, string(body))
	}
	s.mu.Unlock()

	if status != http.StatusOK {
		w.WriteHeader(status)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = fmt.Fprintf(w, `{"choices":[{"message":{"role":"assistant","content":%q}}]}`, reply)
}

func (s *llmStub) callCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls
}

func (s *llmStub) body(i int) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if i < 0 || i >= len(s.bodies) {
		return ""
	}
	return s.bodies[i]
}

func newFixture(t *testing.T, stub *llmStub) (*engine.Engine, *recSender, *memUsers, *domain.Bot) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(stub.handler))
	t.Cleanup(srv.Close)
	t.Setenv("LLM_BASE_URL", srv.URL)
	t.Setenv("LLM_API_KEY", "test-key")
	t.Setenv("LLM_MODEL", "test-model")
	t.Setenv("LLM_TEMPERATURE", "0")

	reg := engine.NewRegistry()
	reg.Register(&Template{})
	users := newMemUsers()
	eng := engine.New(reg, users, memEvents{}, memConfigs{})
	eng.SetData("llm", llm.NewFromEnv())
	eng.SetData("fileFetcher", engine.FileFetcher(func(_ context.Context, _ uuid.UUID, _, _ string) ([]byte, string, error) {
		return []byte("%PDF-1.4 test"), "application/pdf", nil
	}))
	bot := &domain.Bot{ID: uuid.New(), TemplateKey: domain.TemplateCoach}
	return eng, &recSender{}, users, bot
}

func msgUpdate(text string) *telegram.Update {
	return &telegram.Update{
		UpdateID: 1,
		Message: &telegram.Message{
			MessageID: 100,
			Text:      text,
			Chat:      telegram.Chat{ID: 500, Type: "private"},
			From:      &telegram.User{ID: 700, FirstName: "کاربر"},
		},
	}
}

func send(eng *engine.Engine, sender *recSender, bot *domain.Bot, text string) {
	eng.HandleUpdate(context.Background(), "telegram", bot, sender, msgUpdate(text))
}

func photoUpdate() *telegram.Update {
	return &telegram.Update{
		UpdateID: 3,
		Message: &telegram.Message{
			MessageID: 101,
			Photo:     []telegram.PhotoSize{{FileID: "photo-1", Width: 800, Height: 600}},
			Chat:      telegram.Chat{ID: 500, Type: "private"},
			From:      &telegram.User{ID: 700, FirstName: "کاربر"},
		},
	}
}

func documentUpdate(fileID, name, mime string, size int64) *telegram.Update {
	doc, _ := json.Marshal(map[string]any{
		"file_id": fileID, "file_name": name, "mime_type": mime, "file_size": size,
	})
	return &telegram.Update{
		UpdateID: 4,
		Message: &telegram.Message{
			MessageID: 102,
			Document:  doc,
			Chat:      telegram.Chat{ID: 500, Type: "private"},
			From:      &telegram.User{ID: 700, FirstName: "کاربر"},
		},
	}
}

func sendUpdate(eng *engine.Engine, sender *recSender, bot *domain.Bot, upd *telegram.Update) {
	eng.HandleUpdate(context.Background(), "telegram", bot, sender, upd)
}

func cbUpdate(data string) *telegram.Update {
	return &telegram.Update{
		UpdateID: 5,
		CallbackQuery: &telegram.CallbackQuery{
			ID:   "cb-coach",
			Data: data,
			From: telegram.User{ID: 700, FirstName: "کاربر"},
			Message: &telegram.Message{
				MessageID: 50,
				Chat:      telegram.Chat{ID: 500, Type: "private"},
			},
		},
	}
}

func onboard(t *testing.T, eng *engine.Engine, sender *recSender, bot *domain.Bot, health string) {
	t.Helper()
	send(eng, sender, bot, "/start")
	send(eng, sender, bot, "👨 مرد")
	send(eng, sender, bot, "۲۸")
	send(eng, sender, bot, "۱۷۵")
	send(eng, sender, bot, "۷۲.۵")
	send(eng, sender, bot, "💪 عضله‌سازی")
	send(eng, sender, bot, "🏃 فعال (ورزش ۳ بار در هفته)")
	send(eng, sender, bot, "۴ روز")
	send(eng, sender, bot, "🏋️ باشگاه کامل")
	send(eng, sender, bot, "🏋️ بدنسازی / فیتنس")
	send(eng, sender, bot, "🟡 متوسط")
	send(eng, sender, bot, labelProgramsDone)
	send(eng, sender, bot, health)
	send(eng, sender, bot, labelConfirm)
}

func stateDataOf(t *testing.T, users *memUsers) map[string]any {
	t.Helper()
	var state map[string]any
	if err := json.Unmarshal(users.states[700], &state); err != nil {
		t.Fatalf("state: %v", err)
	}
	data, _ := state["data"].(map[string]any)
	return data
}

// --- tests ---

func TestOnboardingHappyPathBuildsPlan(t *testing.T) {
	stub := &llmStub{reply: func(call int, body string) string {
		return "🔥 برنامهٔ تست\n\nروز ۱: اسکات ۳×۱۰، استراحت ۶۰ ثانیه"
	}}
	eng, sender, users, bot := newFixture(t, stub)

	onboard(t, eng, sender, bot, "فشار خون دارم")

	if stub.callCount() != 1 {
		t.Fatalf("llm calls = %d, want 1", stub.callCount())
	}
	body := stub.body(0)
	for _, want := range []string{"فشار خون دارم", "175", "72.5", "بدنسازی", "متوسط"} {
		if !strings.Contains(body, want) {
			t.Errorf("llm prompt missing %q:\n%s", want, body)
		}
	}
	if !strings.Contains(sender.allText(), "روز ۱: اسکات") {
		t.Fatalf("plan not sent:\n%s", sender.allText())
	}
	data := stateDataOf(t, users)
	if data["step"] != stepMain {
		t.Fatalf("step = %v, want %s", data["step"], stepMain)
	}
	if plan, _ := data["plan"].(string); !strings.Contains(plan, "اسکات") {
		t.Fatalf("plan not stored: %q", plan)
	}
	profile, _ := data["profile"].(map[string]any)
	if pStr(profile, "health") != "فشار خون دارم" {
		t.Fatalf("health = %q", pStr(profile, "health"))
	}
	if pInt(profile, "days") != 4 {
		t.Fatalf("days = %d", pInt(profile, "days"))
	}
}

func TestInvalidAgeKeepsStepAndRejects(t *testing.T) {
	stub := &llmStub{}
	eng, sender, users, bot := newFixture(t, stub)

	send(eng, sender, bot, "/start")
	send(eng, sender, bot, "👨 مرد")
	send(eng, sender, bot, "۹۹۹")

	if !strings.Contains(sender.last().Text, "10") || !strings.Contains(sender.last().Text, "100") {
		t.Fatalf("invalid age reply = %q", sender.last().Text)
	}
	data := stateDataOf(t, users)
	if data["step"] != stepAge {
		t.Fatalf("step = %v, want %s", data["step"], stepAge)
	}
	profile, _ := data["profile"].(map[string]any)
	if pInt(profile, "age") != 0 {
		t.Fatalf("invalid age was stored: %d", pInt(profile, "age"))
	}
	if stub.callCount() != 0 {
		t.Fatalf("llm should not be called")
	}
}

func TestRevisionUsesPreviousPlanAndRequest(t *testing.T) {
	stub := &llmStub{reply: func(call int, body string) string {
		if call == 1 {
			return "برنامهٔ اولیه: دوی سریع"
		}
		return "برنامهٔ اصلاح‌شده: دوی آرام + کنترل فشار خون"
	}}
	eng, sender, users, bot := newFixture(t, stub)

	onboard(t, eng, sender, bot, "ندارم")
	send(eng, sender, bot, "فشار خون دارم")

	if stub.callCount() != 2 {
		t.Fatalf("llm calls = %d, want 2", stub.callCount())
	}
	body := stub.body(1)
	for _, want := range []string{"برنامهٔ فعلی", "برنامهٔ اولیه", "فشار خون دارم", "اصلاح"} {
		if !strings.Contains(body, want) {
			t.Errorf("revision prompt missing %q:\n%s", want, body)
		}
	}
	if !strings.Contains(sender.allText(), "برنامهٔ اصلاح‌شده") {
		t.Fatalf("revised plan not sent:\n%s", sender.allText())
	}
	data := stateDataOf(t, users)
	plan, _ := data["plan"].(string)
	if !strings.Contains(plan, "اصلاح‌شده") {
		t.Fatalf("revised plan not stored: %q", plan)
	}
}

func TestLLMErrorOffersRetryThenSucceeds(t *testing.T) {
	// The llm client retries transient 5xx three times, so the first coach
	// attempt has to fail all three requests before the error UI appears.
	stub := &llmStub{
		status: func(call int) int {
			if call <= 3 {
				return http.StatusInternalServerError
			}
			return http.StatusOK
		},
		reply: func(call int, body string) string {
			return "برنامهٔ نهایی بعد از تلاش دوباره"
		},
	}
	eng, sender, users, bot := newFixture(t, stub)

	onboard(t, eng, sender, bot, "ندارم")

	if !strings.Contains(sender.last().Text, "ناموفق") {
		t.Fatalf("error reply = %q", sender.last().Text)
	}
	data := stateDataOf(t, users)
	if data["step"] != stepError {
		t.Fatalf("step = %v, want %s", data["step"], stepError)
	}
	if _, ok := data["plan"]; ok {
		t.Fatalf("failed plan must not be stored")
	}

	send(eng, sender, bot, labelRetry)

	if stub.callCount() != 4 {
		t.Fatalf("llm calls = %d, want 4 (3 retries + manual retry)", stub.callCount())
	}
	if !strings.Contains(sender.allText(), "برنامهٔ نهایی") {
		t.Fatalf("retry plan not sent:\n%s", sender.allText())
	}
	if got := stateDataOf(t, users)["step"]; got != stepMain {
		t.Fatalf("step = %v, want %s", got, stepMain)
	}
}

func TestEditProfileFieldReturnsToSummary(t *testing.T) {
	stub := &llmStub{}
	eng, sender, users, bot := newFixture(t, stub)

	send(eng, sender, bot, "/start")
	send(eng, sender, bot, "👨 مرد")
	send(eng, sender, bot, "۲۸")
	send(eng, sender, bot, "۱۷۵")
	send(eng, sender, bot, "۷۲.۵")
	send(eng, sender, bot, "💪 عضله‌سازی")
	send(eng, sender, bot, "🏃 فعال (ورزش ۳ بار در هفته)")
	send(eng, sender, bot, "۴ روز")
	send(eng, sender, bot, "🏋️ باشگاه کامل")
	send(eng, sender, bot, "🏋️ بدنسازی / فیتنس")
	send(eng, sender, bot, "🟡 متوسط")
	send(eng, sender, bot, labelProgramsDone)
	send(eng, sender, bot, "ندارم")

	send(eng, sender, bot, labelEditProfile)
	send(eng, sender, bot, "📏 قد")
	send(eng, sender, bot, "۱۸۰")

	profile := profileOf(&engine.BotContext{State: map[string]any{"data": stateDataOf(t, users)}})
	if pInt(profile, "height") != 180 {
		t.Fatalf("height = %d, want 180", pInt(profile, "height"))
	}
	if got := stateDataOf(t, users)["step"]; got != stepSummary {
		t.Fatalf("step = %v, want %s", got, stepSummary)
	}
	if stub.callCount() != 0 {
		t.Fatalf("llm should not be called before confirmation")
	}
}

// answerUntilLevel walks the onboarding up to the level question.
func answerUntilLevel(t *testing.T, eng *engine.Engine, sender *recSender, bot *domain.Bot, level string) {
	t.Helper()
	send(eng, sender, bot, "/start")
	send(eng, sender, bot, "👨 مرد")
	send(eng, sender, bot, "۲۸")
	send(eng, sender, bot, "۱۷۵")
	send(eng, sender, bot, "۷۲.۵")
	send(eng, sender, bot, "💪 عضله‌سازی")
	send(eng, sender, bot, "🏃 فعال (ورزش ۳ بار در هفته)")
	send(eng, sender, bot, "۴ روز")
	send(eng, sender, bot, "🏋️ باشگاه کامل")
	send(eng, sender, bot, "🏋️ بدنسازی / فیتنس")
	send(eng, sender, bot, level)
}

func TestIntermediateAsksForPreviousPrograms(t *testing.T) {
	stub := &llmStub{}
	eng, sender, users, bot := newFixture(t, stub)

	answerUntilLevel(t, eng, sender, bot, "🟡 متوسط")

	if !strings.Contains(sender.last().Text, "عکس یا PDF") {
		t.Fatalf("programs prompt = %q", sender.last().Text)
	}
	if got := stateDataOf(t, users)["step"]; got != stepPrograms {
		t.Fatalf("step = %v, want %s", got, stepPrograms)
	}
	if !programsAsked(&engine.BotContext{State: map[string]any{"data": stateDataOf(t, users)}}) {
		t.Fatalf("programs_asked not stored")
	}
	if stub.callCount() != 0 {
		t.Fatalf("llm should not be called before a file/plan")
	}
}

func TestBeginnerSkipsProgramsStep(t *testing.T) {
	stub := &llmStub{}
	eng, sender, users, bot := newFixture(t, stub)

	answerUntilLevel(t, eng, sender, bot, "🟢 مبتدی")

	if got := stateDataOf(t, users)["step"]; got != stepHealth {
		t.Fatalf("step = %v, want %s", got, stepHealth)
	}
	if strings.Contains(sender.last().Text, "عکس یا PDF") {
		t.Fatalf("beginner should not be asked for old programs: %q", sender.last().Text)
	}
}

func TestProgramFileIsAnalyzedAndUsedInPlan(t *testing.T) {
	stub := &llmStub{reply: func(call int, body string) string {
		if strings.Contains(body, "image_url") || strings.Contains(body, "file_data") {
			return "برنامهٔ قبلی: اسکات ۳×۱۰، پرس سینه ۳×۸، ددلیفت ۳×۵"
		}
		return "برنامهٔ جدید: اسکات ۴×۸ با تمرکز روی فرم"
	}}
	eng, sender, users, bot := newFixture(t, stub)

	answerUntilLevel(t, eng, sender, bot, "🟡 متوسط")
	sendUpdate(eng, sender, bot, photoUpdate())

	if stub.callCount() != 1 {
		t.Fatalf("llm calls = %d, want 1 extraction call", stub.callCount())
	}
	if body := stub.body(0); !strings.Contains(body, "data:image/jpeg;base64") {
		t.Fatalf("extraction request is not multimodal: %s", body)
	}
	if !strings.Contains(sender.last().Text, "دریافت و تحلیل شد") {
		t.Fatalf("upload ack = %q", sender.last().Text)
	}
	if !strings.Contains(sender.last().Text, "۱ فایل تحلیل شد") {
		t.Fatalf("upload ack must report the in-session count: %q", sender.last().Text)
	}
	if got := len(prevPrograms(&engine.BotContext{State: map[string]any{"data": stateDataOf(t, users)}})); got != 1 {
		t.Fatalf("stored programs = %d, want 1", got)
	}

	send(eng, sender, bot, labelProgramsDone)
	send(eng, sender, bot, "ندارم")
	if !strings.Contains(sender.last().Text, "۱ فایل تحلیل شد") {
		t.Fatalf("summary missing program count: %q", sender.last().Text)
	}
	send(eng, sender, bot, labelConfirm)

	if stub.callCount() != 2 {
		t.Fatalf("llm calls = %d, want 2 (extraction + plan)", stub.callCount())
	}
	planBody := stub.body(1)
	for _, want := range []string{"اسکات ۳×۱۰", "برنامه‌های قبلی"} {
		if !strings.Contains(planBody, want) {
			t.Errorf("plan prompt missing %q:\n%s", want, planBody)
		}
	}
}

func TestProgramRejectsUnsupportedFile(t *testing.T) {
	stub := &llmStub{}
	eng, sender, users, bot := newFixture(t, stub)

	answerUntilLevel(t, eng, sender, bot, "🔴 پیشرفته")
	sendUpdate(eng, sender, bot, documentUpdate("doc-1", "plan.zip", "application/zip", 2048))

	if !strings.Contains(sender.last().Text, "فقط عکس") {
		t.Fatalf("bad type reply = %q", sender.last().Text)
	}
	if got := stateDataOf(t, users)["step"]; got != stepPrograms {
		t.Fatalf("step = %v, want %s", got, stepPrograms)
	}
	if stub.callCount() != 0 {
		t.Fatalf("llm should not be called for an unsupported file")
	}
}

func TestProgramAcceptsOctetStreamWithPDFName(t *testing.T) {
	stub := &llmStub{reply: func(int, string) string { return "برنامهٔ قبلی: دویدن ۳ روز" }}
	eng, sender, _, bot := newFixture(t, stub)

	answerUntilLevel(t, eng, sender, bot, "🟡 متوسط")
	sendUpdate(eng, sender, bot, documentUpdate("doc-pdf", "program.pdf", "application/octet-stream", 1024))

	if !strings.Contains(sender.last().Text, "دریافت و تحلیل شد") {
		t.Fatalf("octet-stream PDF was not accepted: %q", sender.last().Text)
	}
	if stub.callCount() != 1 {
		t.Fatalf("llm calls = %d, want 1", stub.callCount())
	}
	if body := stub.body(0); !strings.Contains(body, "data:application/pdf;base64") {
		t.Fatalf("PDF not sent as a file block: %s", body)
	}
}

func TestProgramSniffsPDFWhenNameIsGeneric(t *testing.T) {
	stub := &llmStub{reply: func(int, string) string { return "برنامهٔ قبلی: اسکات ۳×۱۰" }}
	eng, sender, _, bot := newFixture(t, stub)

	answerUntilLevel(t, eng, sender, bot, "🟡 متوسط")
	// Telegram clients may send the file as octet-stream with a generic name.
	sendUpdate(eng, sender, bot, documentUpdate("doc-generic", "unnamed", "application/octet-stream", 740))

	if !strings.Contains(sender.last().Text, "دریافت و تحلیل شد") {
		t.Fatalf("generic PDF was not accepted: %q", sender.last().Text)
	}
	if body := stub.body(0); !strings.Contains(body, "data:application/pdf;base64") {
		t.Fatalf("PDF not sent as a file block: %s", body)
	}
}

func TestPDFUploadsUseTheDocumentModel(t *testing.T) {
	// The coach model (DeepSeek) rejects the document block on the gateway, so
	// PDFs must go to the separately configured document model while photos
	// keep using the coach model.
	coachStub := &llmStub{reply: func(int, string) string { return "برنامهٔ قبلی از عکس" }}
	eng, sender, _, bot := newFixture(t, coachStub)
	docStub := &llmStub{reply: func(int, string) string { return "برنامهٔ قبلی از PDF" }}
	srv := httptest.NewServer(http.HandlerFunc(docStub.handler))
	t.Cleanup(srv.Close)
	coachURL := os.Getenv("LLM_BASE_URL")
	t.Setenv("LLM_BASE_URL", srv.URL)
	doc := llm.NewWithModel("doc-model")
	t.Setenv("LLM_BASE_URL", coachURL)
	eng.SetData("coach_file_llm", doc)

	answerUntilLevel(t, eng, sender, bot, "🟡 متوسط")
	sendUpdate(eng, sender, bot, documentUpdate("doc-pdf", "program.pdf", "application/pdf", 1024))

	if docStub.callCount() != 1 {
		t.Fatalf("document model calls = %d, want 1", docStub.callCount())
	}
	if coachStub.callCount() != 0 {
		t.Fatalf("coach model must not receive the PDF (calls = %d)", coachStub.callCount())
	}
	if !strings.Contains(sender.last().Text, "دریافت و تحلیل شد") {
		t.Fatalf("PDF reply = %q", sender.last().Text)
	}
}

func TestProgramsCanBeSkipped(t *testing.T) {
	stub := &llmStub{}
	eng, sender, users, bot := newFixture(t, stub)

	answerUntilLevel(t, eng, sender, bot, "🔴 پیشرفته")
	send(eng, sender, bot, labelProgramsSkip)

	if got := stateDataOf(t, users)["step"]; got != stepHealth {
		t.Fatalf("step = %v, want %s", got, stepHealth)
	}
	if !strings.Contains(sender.last().Text, "۱۱ از ۱۱") {
		t.Fatalf("health prompt = %q", sender.last().Text)
	}
}

func TestParseActivityDistinguishesLevels(t *testing.T) {
	cases := map[string]string{
		"🪑 کم‌تحرک (پشت میز)":                "کم‌تحرک",
		"🚶 نسبتاً فعال (پیاده‌روی روزانه)":   "نسبتاً فعال",
		"🏃 فعال (ورزش ۳ بار در هفته)":        "فعال",
		"🏋️ خیلی فعال (کار یدی/ورزش روزانه)": "خیلی فعال",
	}
	for input, want := range cases {
		got, ok := parseActivity(input)
		if !ok || got != want {
			t.Errorf("parseActivity(%q) = %q,%v want %q", input, got, ok, want)
		}
	}
}

func TestParseNumberPersianFormats(t *testing.T) {
	cases := map[string]float64{
		"۱۷۵":       175,
		"٧٢٫٥":      72.5,
		"۷۲/۵":      72.5,
		"۷۲.۵ کیلو": 72.5,
	}
	for input, want := range cases {
		got, ok := parseNumber(input)
		if !ok || got != want {
			t.Errorf("parseNumber(%q) = %v,%v want %v", input, got, ok, want)
		}
	}
}

func TestParseHealthKeepsConditions(t *testing.T) {
	cases := map[string]string{
		"ندارم":            "ندارد",
		"هیچ موردی ندارم.": "ندارد",
		"فشار خون ندارم ولی زانو درد دارم": "فشار خون ندارم ولی زانو درد دارم",
		"دیسک کمر دارم":                    "دیسک کمر دارم",
	}
	for input, want := range cases {
		got, ok := parseHealth(input)
		if !ok || got != want {
			t.Errorf("parseHealth(%q) = %q,%v want %q", input, got, ok, want)
		}
	}
}

func TestUnknownCommandAfterPlanDoesNotCallLLM(t *testing.T) {
	stub := &llmStub{}
	eng, sender, _, bot := newFixture(t, stub)

	onboard(t, eng, sender, bot, "ندارم")
	send(eng, sender, bot, "/does-not-exist")

	if stub.callCount() != 1 {
		t.Fatalf("llm calls = %d, want 1 (only the initial plan)", stub.callCount())
	}
	if !strings.Contains(sender.last().Text, "متوجه نشدم") {
		t.Fatalf("unknown command reply = %q", sender.last().Text)
	}
}

func TestSplitMessagePreservesPersianText(t *testing.T) {
	var b strings.Builder
	for i := 0; i < 200; i++ {
		b.WriteString("روز تمرین با حرکات کششی و استراحت کافی\n")
	}
	chunks := splitMessage(b.String(), 300)
	if len(chunks) < 2 {
		t.Fatalf("chunks = %d, want > 1", len(chunks))
	}
	for _, c := range chunks {
		if n := len([]rune(c)); n > 300 {
			t.Fatalf("chunk too long: %d", n)
		}
	}
	joined := strings.Join(chunks, "\n")
	for _, want := range []string{"روز تمرین", "استراحت کافی"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("lost %q", want)
		}
	}
}

// mutateData rewrites the stored state.data through fn, emulating a payment
// callback or panel grant that credits quotas outside the conversation.
func mutateData(t *testing.T, users *memUsers, fn func(data map[string]any)) {
	t.Helper()
	var state map[string]any
	if err := json.Unmarshal(users.states[700], &state); err != nil {
		t.Fatalf("state: %v", err)
	}
	data, _ := state["data"].(map[string]any)
	if data == nil {
		data = map[string]any{}
		state["data"] = data
	}
	fn(data)
	raw, err := json.Marshal(state)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	users.states[700] = raw
}

func quotaOf(t *testing.T, users *memUsers, key string) int {
	t.Helper()
	q, _ := stateDataOf(t, users)["quotas"].(map[string]any)
	switch v := q[key].(type) {
	case float64:
		return int(v)
	case int:
		return v
	}
	return 0
}

// revisionsOf reads the active member's revision counter. It is per member,
// not a shared quota, so the test helper follows the same fallback as the code.
func revisionsOf(t *testing.T, users *memUsers) int {
	t.Helper()
	data := stateDataOf(t, users)
	if v, ok := data["revisions_used"]; ok {
		return stateIntFrom(v)
	}
	return quotaOf(t, users, "revisions_used")
}

func TestTwoFreePlansThenPaywall(t *testing.T) {
	stub := &llmStub{reply: func(int, string) string { return "برنامهٔ تست" }}
	eng, sender, users, bot := newFixture(t, stub)

	onboard(t, eng, sender, bot, "ندارم")
	if got := quotaOf(t, users, "free_plans_used"); got != 1 {
		t.Fatalf("free_plans_used = %d, want 1 after onboarding", got)
	}

	// second free plan
	send(eng, sender, bot, labelNewPlan)
	if got := quotaOf(t, users, "free_plans_used"); got != 2 {
		t.Fatalf("free_plans_used = %d, want 2", got)
	}
	if got := stub.callCount(); got != 2 {
		t.Fatalf("llm calls = %d, want 2", got)
	}

	// third plan is paid: the model must not be called again
	send(eng, sender, bot, labelNewPlan)
	if got := stub.callCount(); got != 2 {
		t.Fatalf("llm calls = %d, want 2 (paywall must block)", got)
	}
	if got := quotaOf(t, users, "free_plans_used"); got != 2 {
		t.Fatalf("free_plans_used = %d (must not be consumed at the gate)", got)
	}
	if !strings.Contains(sender.allText(), "در دسترس نیست") {
		t.Fatalf("expected paywall/unavailable message:\n%s", sender.allText())
	}

	// a purchased plan credit lets one more plan through, then blocks again
	mutateData(t, users, func(d map[string]any) {
		q, _ := d["quotas"].(map[string]any)
		if q == nil {
			q = map[string]any{}
			d["quotas"] = q
		}
		q["plan_credits"] = 1
	})
	send(eng, sender, bot, labelNewPlan)
	if got := stub.callCount(); got != 3 {
		t.Fatalf("llm calls = %d, want 3 after plan credit", got)
	}
	if got := quotaOf(t, users, "plan_credits"); got != 0 {
		t.Fatalf("plan_credits = %d, want 0 (consumed)", got)
	}
	if got := quotaOf(t, users, "total_plans"); got != 3 {
		t.Fatalf("total_plans = %d, want 3", got)
	}
}

func TestRevisionCapBlocksThenPackUnlocks(t *testing.T) {
	stub := &llmStub{reply: func(int, string) string { return "برنامهٔ تست" }}
	eng, sender, users, bot := newFixture(t, stub)

	onboard(t, eng, sender, bot, "ندارم")
	if got := stub.callCount(); got != 1 {
		t.Fatalf("llm calls = %d, want 1", got)
	}

	const free = 2 // coach_max_revisions default
	for i := 0; i < free; i++ {
		send(eng, sender, bot, fmt.Sprintf("اصلاح شمارهٔ %d", i+1))
	}
	if got := stub.callCount(); got != free+1 {
		t.Fatalf("llm calls = %d, want %d (%d free revisions)", got, free+1, free)
	}
	if got := revisionsOf(t, users); got != free {
		t.Fatalf("revisions_used = %d, want %d", got, free)
	}
	if got := quotaOf(t, users, "total_revisions"); got != free {
		t.Fatalf("total_revisions = %d, want %d", got, free)
	}

	// the next revision is refused and no model call is made
	send(eng, sender, bot, "اصلاح اضافه")
	if got := stub.callCount(); got != free+1 {
		t.Fatalf("llm calls = %d, want %d (cap must block)", got, free+1)
	}
	if got := revisionsOf(t, users); got != free {
		t.Fatalf("revisions_used = %d, want %d", got, free)
	}

	// a purchased revision pack (10 more) unlocks the next revision
	mutateData(t, users, func(d map[string]any) {
		q, _ := d["quotas"].(map[string]any)
		if q == nil {
			q = map[string]any{}
			d["quotas"] = q
		}
		q["revision_credits"] = 10
	})
	send(eng, sender, bot, "اصلاح بعد از خرید بسته")
	if got := stub.callCount(); got != free+2 {
		t.Fatalf("llm calls = %d, want %d after pack", got, free+2)
	}
	if got := revisionsOf(t, users); got != free+1 {
		t.Fatalf("revisions_used = %d, want %d", got, free+1)
	}
	if got := quotaOf(t, users, "revision_credits"); got != 10 {
		t.Fatalf("revision_credits = %d, want 10 (persistent)", got)
	}
}

func TestNewPlanResetsRevisionBudget(t *testing.T) {
	stub := &llmStub{reply: func(int, string) string { return "برنامهٔ تست" }}
	eng, sender, users, bot := newFixture(t, stub)

	onboard(t, eng, sender, bot, "ندارم")
	for i := 0; i < 2; i++ {
		send(eng, sender, bot, "اصلاح")
	}
	if got := revisionsOf(t, users); got != 2 {
		t.Fatalf("revisions_used = %d, want 2", got)
	}
	send(eng, sender, bot, labelNewPlan)
	if got := revisionsOf(t, users); got != 0 {
		t.Fatalf("revisions_used = %d, want 0 after a new plan", got)
	}
}

func TestHistoryCommandShowsProgramsAndPlans(t *testing.T) {
	stub := &llmStub{reply: func(_ int, body string) string {
		if strings.Contains(body, "data:image/jpeg;base64") {
			return "برنامهٔ قبلی: اسکات ۳×۱۰"
		}
		return "برنامهٔ جدید: اسکات ۴×۸"
	}}
	eng, sender, users, bot := newFixture(t, stub)

	answerUntilLevel(t, eng, sender, bot, "🟡 متوسط")
	sendUpdate(eng, sender, bot, photoUpdate())
	send(eng, sender, bot, labelProgramsDone)
	send(eng, sender, bot, "ندارم")
	send(eng, sender, bot, labelConfirm)

	send(eng, sender, bot, "/history")

	out := sender.allText()
	for _, want := range []string{"تاریخچهٔ تمرین", "برنامه‌های قبلی", "برنامه‌های ساخته‌شده", "اسکات ۳×۱۰", "برنامهٔ جدید"} {
		if !strings.Contains(out, want) {
			t.Errorf("history missing %q:\n%s", want, out)
		}
	}
	if got := len(planEntries(&engine.BotContext{State: map[string]any{"data": stateDataOf(t, users)}})); got != 1 {
		t.Fatalf("plan_history = %d, want 1", got)
	}
}

func TestMainMenuShowsProfileAndSubscriptionStatus(t *testing.T) {
	stub := &llmStub{reply: func(int, string) string { return "برنامهٔ تست" }}
	eng, sender, users, bot := newFixture(t, stub)

	onboard(t, eng, sender, bot, "ندارم")

	// both screens are on the main keyboard, not only reachable via commands
	if kbd := string(sender.last().KBD); !strings.Contains(kbd, labelProfile) || !strings.Contains(kbd, labelAccount) {
		t.Fatalf("main keyboard missing profile/account:\n%s", kbd)
	}

	send(eng, sender, bot, labelProfile)
	out := sender.last().Text
	for _, want := range []string{"پروفایل من", "مرد", "۲۸ سال", "۱۷۵ سانتی‌متر", "عضله‌سازی", "بدنسازی / فیتنس", "سطح: متوسط"} {
		if !strings.Contains(out, want) {
			t.Errorf("profile missing %q:\n%s", want, out)
		}
	}

	send(eng, sender, bot, labelAccount)
	out = sender.last().Text
	for _, want := range []string{
		"وضعیت اشتراک",
		"برنامه‌های رایگان باقی‌مانده: ۱",
		"اعتبار برنامهٔ خریداری‌شده: ۰",
		"اصلاح‌های این برنامه: ۰ از ۲ (۲ باقی‌مانده)",
		"اعتبار اصلاح خریداری‌شده: ۰",
		"مجموع برنامه‌های ساخته‌شده: ۱",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("account missing %q:\n%s", want, out)
		}
	}

	// purchased credits and extra revisions show up in the same screen
	mutateData(t, users, func(d map[string]any) {
		q, _ := d["quotas"].(map[string]any)
		if q == nil {
			q = map[string]any{}
			d["quotas"] = q
		}
		q["plan_credits"] = 1
		q["revision_credits"] = 5
	})
	send(eng, sender, bot, "/account")
	out = sender.last().Text
	for _, want := range []string{
		"اعتبار برنامهٔ خریداری‌شده: ۱",
		"اصلاح‌های این برنامه: ۰ از ۷ (۷ باقی‌مانده)",
		"اعتبار اصلاح خریداری‌شده: ۵",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("account credits missing %q:\n%s", want, out)
		}
	}
}

// The subscription screen is also the upgrade screen: status, live prices and
// a payment button must all be there, before any quota runs out.
func TestAccountScreenOffersUpgradeWithLivePrices(t *testing.T) {
	eng, sender, users, bot := newPayFixture(t, &llmStub{})

	onboard(t, eng, sender, bot, "ندارم")
	send(eng, sender, bot, labelAccount)

	out := sender.last().Text
	for _, want := range []string{
		"وضعیت اشتراک",
		"ارتقا اشتراک",
		"برنامهٔ جدید — ۲۵۰٬۰۰۰ تومان",
		"بستهٔ ۱۰ اصلاح — ۱۵۰٬۰۰۰ تومان",
		"سهمیهٔ رایگان باقی‌مانده: ۱ برنامه",
		"برای خرید، دکمهٔ زیر رو بزن",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("account upgrade missing %q:\n%s", want, out)
		}
	}

	kbd := string(sender.last().KBD)
	for _, want := range []string{"act:coach:buy:plan", "act:coach:buy:revisions", "act:coach:home"} {
		if !strings.Contains(kbd, want) {
			t.Errorf("account keyboard missing %q:\n%s", want, kbd)
		}
	}

	// opening the screen must not create a payment on its own
	if got := quotaOf(t, users, "plan_credits"); got != 0 {
		t.Fatalf("plan_credits = %d after viewing, want 0", got)
	}
}

func TestProfileScreenBeforeOnboarding(t *testing.T) {
	stub := &llmStub{}
	eng, sender, _, bot := newFixture(t, stub)

	// the start menu offers the subscription status; the profile screen says
	// there is nothing saved yet instead of showing empty fields
	send(eng, sender, bot, labelHome)
	if kbd := string(sender.last().KBD); !strings.Contains(kbd, labelAccount) {
		t.Fatalf("start keyboard missing account:\n%s", kbd)
	}
	send(eng, sender, bot, labelProfile)
	if !strings.Contains(sender.last().Text, "هنوز اطلاعاتی ازت ثبت نشده") {
		t.Fatalf("empty profile reply = %q", sender.last().Text)
	}

	send(eng, sender, bot, labelAccount)
	if !strings.Contains(sender.last().Text, "برنامه‌های رایگان باقی‌مانده: ۲") {
		t.Fatalf("account before onboarding = %q", sender.last().Text)
	}
	if !strings.Contains(sender.last().Text, "مجموع برنامه‌های ساخته‌شده: ۰") {
		t.Fatalf("account before onboarding = %q", sender.last().Text)
	}
	// upgrade is offered even before the first plan, but only for a plan: a
	// revision pack without a plan would do nothing.
	if !strings.Contains(sender.last().Text, "ارتقا اشتراک") {
		t.Fatalf("account before onboarding missing upgrade = %q", sender.last().Text)
	}
	kbd := string(sender.last().KBD)
	if !strings.Contains(kbd, "act:coach:buy:plan") {
		t.Fatalf("account before onboarding missing plan purchase:\n%s", kbd)
	}
	if strings.Contains(kbd, "act:coach:buy:revisions") {
		t.Fatalf("revision pack offered before any plan:\n%s", kbd)
	}
}

func TestHelpUsesConfiguredQuotas(t *testing.T) {
	// The help copy used to hardcode "۱۰ اصلاح رایگان" and 250k/150k, so every
	// quota change left the help lying. It now renders the live settings.
	stub := &llmStub{reply: func(int, string) string { return "برنامهٔ تست" }}
	eng, sender, _, bot := newFixture(t, stub)
	onboard(t, eng, sender, bot, "ندارم")

	for _, cmd := range []string{labelHelp, "/help"} {
		send(eng, sender, bot, cmd)
		out := sender.last().Text
		for _, want := range []string{
			"۲ برنامهٔ اول رایگانه",
			"هر برنامه ۲ اصلاح رایگان",
			"بستهٔ ۱۰ اصلاح",
			"۲۵۰٬۰۰۰ تومان",
			"۱۵۰٬۰۰۰ تومان",
		} {
			if !strings.Contains(out, want) {
				t.Fatalf("%s missing %q:\n%s", cmd, want, out)
			}
		}
	}
}

func TestRevisionMediaIsSavedToHistoryAndApplied(t *testing.T) {
	stub := &llmStub{reply: func(call int, body string) string {
		if strings.Contains(body, "data:image/jpeg;base64") {
			return "برنامهٔ قبلی: ددلیفت ۳×۵"
		}
		return "برنامهٔ اصلاح‌شده بر اساس سابقه"
	}}
	eng, sender, users, bot := newFixture(t, stub)

	onboard(t, eng, sender, bot, "ندارم")
	if got := stub.callCount(); got != 1 {
		t.Fatalf("llm calls = %d, want 1", got)
	}

	send(eng, sender, bot, labelEditPlan)
	sendUpdate(eng, sender, bot, photoUpdate())

	if got := stub.callCount(); got != 2 {
		t.Fatalf("llm calls = %d, want 2 (extraction)", got)
	}
	if !strings.Contains(sender.last().Text, "تاریخچهٔ تمرین") {
		t.Fatalf("revision upload ack = %q", sender.last().Text)
	}
	data := stateDataOf(t, users)
	list, _ := data["previous_programs"].([]any)
	if len(list) != 1 {
		t.Fatalf("previous_programs = %d, want 1", len(list))
	}
	entry, _ := list[0].(map[string]any)
	if entry["name"] != "photo.jpg" {
		t.Fatalf("entry name = %v", entry["name"])
	}

	// «اعمال روی برنامه» triggers a revision that references the new history
	send(eng, sender, bot, labelApplyHistory)
	if got := stub.callCount(); got != 3 {
		t.Fatalf("llm calls = %d, want 3 (applied revision)", got)
	}
	body := stub.body(2)
	for _, want := range []string{"ددلیفت ۳×۵", "سابقه"} {
		if !strings.Contains(body, want) {
			t.Errorf("revision prompt missing %q:\n%s", want, body)
		}
	}
	if !strings.Contains(sender.allText(), "برنامهٔ اصلاح‌شده بر اساس سابقه") {
		t.Fatalf("revised plan not sent:\n%s", sender.allText())
	}
}

func TestQuotaRefundedWhenLLMFails(t *testing.T) {
	stub := &llmStub{status: func(call int) int { return http.StatusInternalServerError }}
	eng, sender, users, bot := newFixture(t, stub)

	onboard(t, eng, sender, bot, "ندارم")
	// failed plan must not consume the single free plan
	if got := quotaOf(t, users, "free_plans_used"); got != 0 {
		t.Fatalf("free_plans_used = %d, want 0 after refund", got)
	}
}

func TestRevisionMediaThenTextWaitsForApply(t *testing.T) {
	stub := &llmStub{reply: func(_ int, body string) string {
		if strings.Contains(body, "data:image/jpeg;base64") {
			return "برنامهٔ قبلی: پرس سینه ۳×۸"
		}
		return "برنامهٔ به‌روزشده"
	}}
	eng, sender, users, bot := newFixture(t, stub)

	onboard(t, eng, sender, bot, "ندارم")
	send(eng, sender, bot, labelEditPlan)
	sendUpdate(eng, sender, bot, photoUpdate())

	// A description of the uploaded files must not burn a revision by itself.
	send(eng, sender, bot, "ببین اینا آخرین برنامه‌های تمرینی بود که گرفته بودم")
	if got := stub.callCount(); got != 2 {
		t.Fatalf("llm calls = %d, want 2 (analysis only, no revision yet)", got)
	}
	if !strings.Contains(sender.last().Text, "ثبت شد") {
		t.Fatalf("note ack = %q", sender.last().Text)
	}
	if got := revisionsOf(t, users); got != 0 {
		t.Fatalf("revisions_used = %d, want 0 before apply", got)
	}
	if note := revisionNote(&engine.BotContext{State: map[string]any{"data": stateDataOf(t, users)}}); !strings.Contains(note, "آخرین برنامه") {
		t.Fatalf("note not stored: %q", note)
	}

	// Pressing apply uses that note as the revision request.
	send(eng, sender, bot, labelApplyHistory)
	if got := stub.callCount(); got != 3 {
		t.Fatalf("llm calls = %d, want 3 after apply", got)
	}
	body := stub.body(2)
	for _, want := range []string{"پرس سینه ۳×۸", "آخرین برنامه‌های تمرینی"} {
		if !strings.Contains(body, want) {
			t.Errorf("revision prompt missing %q:\n%s", want, body)
		}
	}
	if got := revisionsOf(t, users); got != 1 {
		t.Fatalf("revisions_used = %d, want 1 after apply", got)
	}
}

// --- prompt budget ---

func promptContext(data map[string]any) *engine.BotContext {
	return &engine.BotContext{State: map[string]any{"data": data}}
}

func historyData(summaries ...string) map[string]any {
	list := make([]any, 0, len(summaries))
	for i, s := range summaries {
		list = append(list, map[string]any{
			"name":    fmt.Sprintf("f%d", i+1),
			"summary": s,
		})
	}
	return map[string]any{
		"profile":           map[string]any{},
		"plan":              "برنامهٔ فعلی: اسکات ۳×۱۰",
		"previous_programs": list,
	}
}

func TestNewPlanPromptSendsOnlyNewestFourFiles(t *testing.T) {
	data := historyData("خلاصه ۱", "خلاصه ۲", "خلاصه ۳", "خلاصه ۴", "خلاصه ۵", "خلاصه ۶")
	got := buildPrompt(promptContext(data), "", false)

	for _, absent := range []string{"خلاصه ۱", "خلاصه ۲"} {
		if strings.Contains(got, absent) {
			t.Errorf("new-plan prompt should drop old analysis %q:\n%s", absent, got)
		}
	}
	for _, want := range []string{"خلاصه ۳", "خلاصه ۴", "خلاصه ۵", "خلاصه ۶"} {
		if !strings.Contains(got, want) {
			t.Errorf("new-plan prompt missing newest analysis %q:\n%s", want, got)
		}
	}
}

func TestNewPlanPromptRespectsCharacterBudget(t *testing.T) {
	long := strings.Repeat("تمرین سخت و منظم ", 400) // ≈6800 chars each
	data := historyData(long, long, long, long)
	got := buildPrompt(promptContext(data), "", false)

	var prev strings.Builder
	for _, s := range promptPrevious(promptContext(data), false) {
		prev.WriteString(s)
	}
	if n := utf8.RuneCountInString(prev.String()); n > promptPrevBudget {
		t.Fatalf("previous-programs context = %d runes, want <= %d", n, promptPrevBudget)
	}
	if len(promptPrevious(promptContext(data), false)) > promptPrevEntries {
		t.Fatalf("too many analyses kept")
	}
	if !strings.Contains(got, "…") {
		t.Fatalf("long analysis was not truncated:\n%s", got)
	}
}

func TestRevisionPromptOnlySendsFilesAfterCurrentPlan(t *testing.T) {
	data := historyData("خلاصه قدیمی", "خلاصه دوم")
	data["plan_prev_count"] = 2

	got := buildPrompt(promptContext(data), "کمرم درد می‌کند", true)
	if strings.Contains(got, "خلاصه قدیمی") || strings.Contains(got, "خلاصه دوم") {
		t.Fatalf("revision resent already-applied history:\n%s", got)
	}
	if strings.Contains(got, "برنامه‌های قبلی کاربر") || strings.Contains(got, "فایل‌های جدیدی") {
		t.Fatalf("revision with no new files should omit the history block:\n%s", got)
	}

	// A file uploaded after the current plan is the only thing worth resending.
	data["previous_programs"] = append(data["previous_programs"].([]any), map[string]any{
		"name": "new.pdf", "summary": "فایل تازه: ددلیفت ۳×۵",
	})
	got = buildPrompt(promptContext(data), "کمرم درد می‌کند", true)
	if !strings.Contains(got, "فایل تازه") {
		t.Fatalf("revision missing newly uploaded file:\n%s", got)
	}
	if strings.Contains(got, "خلاصه قدیمی") || strings.Contains(got, "خلاصه دوم") {
		t.Fatalf("revision resent old history:\n%s", got)
	}
}

func TestCompactTextTruncates(t *testing.T) {
	long := strings.Repeat("ا", promptPrevPerFile+50)
	got := compactText(long, promptPrevPerFile)
	if n := utf8.RuneCountInString(got); n > promptPrevPerFile+1 {
		t.Fatalf("compacted length = %d, want <= %d", n, promptPrevPerFile+1)
	}
	if !strings.HasSuffix(got, "…") {
		t.Fatalf("truncated text must end with an ellipsis")
	}
	short := compactText("  اسکات   ۳×۱۰\nپرس سینه ", 100)
	if short != "اسکات ۳×۱۰ پرس سینه" {
		t.Fatalf("compactText whitespace = %q", short)
	}
}

func TestSuccessfulPlanSetsRevisionBaseline(t *testing.T) {
	stub := &llmStub{reply: func(call int, body string) string {
		if strings.Contains(body, "image_url") {
			return "برنامهٔ قبلی: اسکات ۳×۱۰"
		}
		return "برنامهٔ جدید"
	}}
	eng, sender, users, bot := newFixture(t, stub)

	onboard(t, eng, sender, bot, "ندارم")
	if got := stateInt(promptContext(stateDataOf(t, users)), "plan_prev_count"); got != 0 {
		t.Fatalf("baseline = %d, want 0 before any upload", got)
	}

	send(eng, sender, bot, labelEditPlan)
	sendUpdate(eng, sender, bot, photoUpdate())
	send(eng, sender, bot, labelApplyHistory)

	if got := stateInt(promptContext(stateDataOf(t, users)), "plan_prev_count"); got != 1 {
		t.Fatalf("baseline = %d, want 1 after the revision absorbed the file", got)
	}
}

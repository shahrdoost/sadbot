package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	anonychatpkg "sadbot/internal/anonychat"
	"sadbot/internal/api"
	"sadbot/internal/api/handlers"
	bomblandpkg "sadbot/internal/bombland"
	coachpkg "sadbot/internal/coach"
	"sadbot/internal/config"
	contentpkg "sadbot/internal/content"
	datingpkg "sadbot/internal/dating"
	"sadbot/internal/domain"
	duelpkg "sadbot/internal/duel"
	"sadbot/internal/engine"
	"sadbot/internal/engine/templates"
	faalpkg "sadbot/internal/faal"
	favaanipkg "sadbot/internal/favaani"
	"sadbot/internal/llm"
	"sadbot/internal/payment"
	"sadbot/internal/repository/postgres"
	"sadbot/internal/runtime"
	"sadbot/internal/service"
	shlinkspkg "sadbot/internal/shlinks"
	tapearnpkg "sadbot/internal/tapearn"
	"sadbot/internal/telegram"
	"sadbot/internal/tgsidecar"
	whoseemepkg "sadbot/internal/whoseeme"
	pgcrypto "sadbot/pkg/crypto"

	"github.com/google/uuid"
)

func main() {
	seedOnly := flag.Bool("seed-only", false, "create the seed superadmin and exit")
	flag.Parse()

	config.LoadDotEnv(".env")
	cfg, err := config.Load()
	if err != nil {
		log.Fatalf("config: %v", err)
	}

	ctx := context.Background()
	pool, err := postgres.Connect(ctx, cfg.DatabaseURL)
	if err != nil {
		log.Fatalf("db: %v", err)
	}
	defer pool.Close()

	// repos
	adminRepo := postgres.NewAdminRepo(pool)
	botRepo := postgres.NewBotRepo(pool)
	configRepo := postgres.NewConfigRepo(pool)
	userRepo := postgres.NewBotUserRepo(pool)
	eventRepo := postgres.NewEventRepo(pool)
	paymentRepo := postgres.NewPaymentRepo(pool)
	financeRepo := postgres.NewFinanceRepo(pool)
	auditRepo := postgres.NewAuditRepo(pool)

	// services
	authSvc := service.NewAuthService(adminRepo, cfg.JWTSecret)
	adminSvc := service.NewAdminService(adminRepo, auditRepo)

	// seed admin
	if cfg.SeedAdminEmail != "" && cfg.SeedAdminPassword != "" {
		if n, _ := adminRepo.Count(ctx); n == 0 {
			hash, err := service.HashPassword(cfg.SeedAdminPassword)
			if err != nil {
				log.Fatalf("seed password: %v", err)
			}
			if _, err := adminRepo.Create(ctx, cfg.SeedAdminEmail, hash, "مدیر اصلی", domain.RoleSuperAdmin); err != nil {
				log.Fatalf("seed admin: %v", err)
			}
			log.Printf("seeded superadmin %s", cfg.SeedAdminEmail)
		}
	}
	if *seedOnly {
		return
	}

	// engine + runtime
	registry := engine.NewRegistry()
	registry.Register(&templates.WelcomeMenu{})
	datingTemplate := &datingpkg.Template{}
	registry.Register(datingTemplate)
	contentTemplate := &contentpkg.Template{}
	registry.Register(contentTemplate)
	bomblandTemplate := &bomblandpkg.Template{}
	registry.Register(bomblandTemplate)
	duelTemplate := &duelpkg.Template{}
	registry.Register(duelTemplate)
	favaaniTemplate := &favaanipkg.Template{}
	registry.Register(favaaniTemplate)
	shlinksTemplate := &shlinkspkg.Template{}
	registry.Register(shlinksTemplate)
	whoseemeTemplate := &whoseemepkg.Template{}
	registry.Register(whoseemeTemplate)
	faalTemplate := &faalpkg.Template{}
	registry.Register(faalTemplate)
	anonychatTemplate := &anonychatpkg.Template{}
	registry.Register(anonychatTemplate)
	tapearnTemplate := &tapearnpkg.Template{}
	registry.Register(tapearnTemplate)
	coachTemplate := &coachpkg.Template{}
	registry.Register(coachTemplate)

	userStore := runtime.NewUserStoreAdapter(userRepo)
	eventStore := runtime.NewEventStoreAdapter(eventRepo)
	configStore := runtime.NewConfigStoreAdapter(configRepo)
	eng := engine.New(registry, userStore, eventStore, configStore)

	datingRepo := postgres.NewDatingRepo(pool)
	datingStore := datingpkg.NewStore(datingRepo, userRepo)
	eng.SetData("dating", datingStore)

	bomblandRepo := postgres.NewBombLandRepo(pool)
	eng.SetData("bombland", bomblandRepo)
	duelRepo := postgres.NewDuelRepo(pool)
	eng.SetData("duel", duelRepo)

	favaaniRepo := postgres.NewFavaaniRepo(pool)
	eng.SetData("favaani", favaaniRepo)
	shlinksRepo := postgres.NewShlinksRepo(pool)
	eng.SetData("shlinks", shlinksRepo)
	whoseemeRepo := postgres.NewWhoseemeRepo(pool)
	eng.SetData("whoseeme", whoseemeRepo)
	faalRepo := postgres.NewFaalRepo(pool)
	eng.SetData("faal", faalRepo)
	anonychatRepo := postgres.NewAnonyChatRepo(pool)
	eng.SetData("anonychat", anonychatRepo)
	tapearnRepo := postgres.NewTapEarnRepo(pool)
	eng.SetData("tapearn", tapearnRepo)

	// per-bot merged prices for services outside the engine (matcher ghosts,
	// notification sweep, moderation channel posts)
	pricesOf := func(botID uuid.UUID) map[string]any {
		_, _, prices, err := configStore.GetMerged(ctx, botID.String(), datingTemplate)
		if err != nil {
			return map[string]any{}
		}
		return prices
	}
	eng.SetData("pricesof", func(botID string) map[string]any {
		id, err := uuid.Parse(botID)
		if err != nil {
			return map[string]any{}
		}
		return pricesOf(id)
	})

	// LLM companion (disabled without LLM_API_KEY; scripted fallback in template)
	llmClient := llm.NewFromEnv()
	eng.SetData("llm", llmClient)
	// The coach runs on a stronger (vision-capable) model than bulk content
	// cleaning; COACH_LLM_MODEL overrides LLM_MODEL for it only.
	eng.SetData("coach_llm", llm.NewWithModel(os.Getenv("COACH_LLM_MODEL")))
	// PDFs need a model that accepts the document block; the coach model may
	// only read inline images. Empty = use the coach model for PDFs too.
	if docModel := os.Getenv("COACH_FILE_LLM_MODEL"); docModel != "" {
		eng.SetData("coach_file_llm", llm.NewWithModel(docModel))
	}

	moderationRepo := postgres.NewModerationRepo(pool)
	eng.SetData("moderationRepo", moderationRepo)

	runtimeMgr := runtime.NewManager(eng, botRepo, userRepo, botRepo)

	// cross-platform photo relay: resolve the file_id on the side that owns it,
	// so the partner's endpoint can receive a fresh upload (Kat has no
	// forwardMessage and cannot resolve a Telegram file_id).
	fetchFile := engine.FileFetcher(
		func(c context.Context, botID uuid.UUID, platform, fileID string) ([]byte, string, error) {
			client, ok := runtimeMgr.ClientForPlatform(botID, platform)
			if !ok {
				return nil, "", fmt.Errorf("%w: bot %s on %s", engine.ErrPlatformDown, botID, platform)
			}
			return client.DownloadFileByFileID(c, fileID)
		})
	eng.SetData("photoFetcher", datingpkg.PhotoFetcher(fetchFile))
	// coach reads user-uploaded program photos/PDFs with the same downloader.
	eng.SetData("fileFetcher", fetchFile)
	runtime.ConfigureTokenDecryptor(func(b *domain.Bot, platform string) (string, error) {
		if platform == domain.PlatformKat {
			return pgcrypto.DecryptToken(cfg.TokenEncryptionKey, b.KatTokenEncrypted)
		}
		return pgcrypto.DecryptToken(cfg.TokenEncryptionKey, b.TokenEncrypted)
	})
	eng.SetRouter(runtimeMgr)

	// global matcher (5s tick + search timeout sweep + ghost injection)
	matcher := datingpkg.NewMatcher(datingStore, botRepo,
		func(botID uuid.UUID, platform string, chatID int64, text string, kbd json.RawMessage) error {
			// a half-dead side parks the notification with the retry schedule
			// instead of swallowing it (the matcher parks the pair for it);
			// a fully live side with a failed send parks too — a lost
			// «وصلت انجام شد» must not strand a matched couple.
			send := func(c context.Context) (*telegram.Message, error) {
				client, ok := runtimeMgr.ClientForPlatform(botID, platform)
				if !ok {
					return nil, engine.ErrPlatformDown
				}
				return client.SendMessage(c, telegram.SendMessagePayload{
					ChatID: chatID, Text: text, ReplyMarkup: kbd,
				})
			}
			if _, err := send(ctx); err != nil {
				datingpkg.EnqueueMatcherNotify(botID, platform, chatID, text, kbd, send)
				return err
			}
			return nil
		})
	matcher.SetPricesFunc(pricesOf)
	// platform reachability: a cross-platform pair is only committed when
	// both sides are live, and parked pairs drain when they come back.
	matcher.SetReachFunc(runtimeMgr.PlatformRunning)
	textsOf := func(botID uuid.UUID) map[string]any {
		texts, _, _, err := configStore.GetMerged(ctx, botID.String(), datingTemplate)
		if err != nil {
			return map[string]any{}
		}
		return texts
	}
	matcher.SetTextsFunc(textsOf)
	go matcher.Run(ctx)

	// durable cross-platform retry queue: survives a redeploy, so a relay that
	// failed because a platform side was down is redelivered afterwards
	outboundRepo := postgres.NewOutboundRetryRepo(pool)
	durableQueue := datingpkg.NewDurableQueue(outboundRepo, durableSender{mgr: runtimeMgr})
	eng.SetData("durableQueue", durableQueue)
	go durableQueue.Run(ctx)

	// re-engagement notifications (30m tick, hard caps 2/day + 8h gap + night quiet)
	go datingpkg.NewNotificationService(datingStore, botRepo,
		func(botID uuid.UUID, platform string, chatID int64, text string, kbd json.RawMessage) error {
			client, ok := runtimeMgr.ClientForPlatform(botID, platform)
			if !ok {
				return nil
			}
			_, err := client.SendMessage(ctx, telegram.SendMessagePayload{
				ChatID: chatID, Text: text, ReplyMarkup: kbd,
			})
			return err
		}, pricesOf).Run(ctx)

	// payment economy: gateway + service + auto-verify sweeper
	gateway := payment.NewGateway()
	notifier := &runtimeNotifier{users: userRepo, mgr: runtimeMgr}
	gameCreditor := payment.NewGameCreditor(pool, datingRepo)
	paySvc := payment.NewService(paymentRepo, gameCreditor, gateway, notifier, cfg.PaymentCallbackURL)
	opsChannel := payment.NewOpsChannel(cfg.OpsBotToken, cfg.OpsChannelID, &botNamer{repo: botRepo})
	paySvc.SetOpsChannel(opsChannel, &userLookup{repo: userRepo, dating: datingRepo})
	// coach plan/revision purchases credit the user's state.data.quotas.
	paySvc.SetCoachCreditor(userRepo)
	go payment.NewSweeper(paySvc).Run(ctx)
	eng.SetData("payments", paySvc)
	eng.SetData("paymentRepo", paymentRepo)
	eng.SetData("channelcheck", func(botID uuid.UUID, channelID string, userID int64) (string, error) {
		client, ok := runtimeMgr.ClientFor(botID)
		if !ok {
			return "", nil
		}
		// numeric id or @username — Bot API accepts both
		return client.GetChatMemberStatus(ctx, strings.TrimSpace(channelID), userID)
	})
	eng.SetData("botusername", func(botID uuid.UUID) string {
		b, err := botRepo.GetByID(ctx, botID)
		if err != nil || b == nil || b.TelegramUsername == nil {
			return ""
		}
		return strings.TrimPrefix(*b.TelegramUsername, "@")
	})

	// panel extras: discount codes (bot UX) + broadcast service
	discountRepo := postgres.NewDiscountRepo(pool)
	eng.SetData("discountRepo", discountRepo)
	broadcastRepo := postgres.NewBroadcastRepo(pool)
	broadcastSvc := service.NewBroadcastService(broadcastRepo,
		func(c context.Context, botID uuid.UUID, platform string, chatID int64, text, photo, footer string) error {
			client, ok := runtimeMgr.ClientForPlatform(botID, platform)
			if !ok {
				return nil
			}
			if photo != "" {
				caption := text
				if footer != "" {
					caption = text + "\n\n" + footer
				}
				_, err := client.SendPhoto(c, telegram.SendPhotoPayload{ChatID: chatID, Photo: photo, Caption: caption})
				return err
			}
			_, err := client.SendMessage(c, telegram.SendMessagePayload{ChatID: chatID, Text: text})
			return err
		})

	botSvc := service.NewBotService(botRepo, configRepo, registry, service.NewTelegramValidator(), runtimeMgr, auditRepo, adminRepo, cfg.TokenEncryptionKey)

	// telegram accounts (MTProto via sidecar; nil client = feature disabled)
	var tgSidecar *tgsidecar.Client
	if cfg.TGSidecarURL != "" {
		tgSidecar = tgsidecar.New(cfg.TGSidecarURL, cfg.TGSidecarKey)
	}
	tgAccountRepo := postgres.NewTelegramAccountRepo(pool)
	tgAccountSvc := service.NewTelegramAccountService(tgAccountRepo, tgSidecar, auditRepo, botSvc)

	// content template: collect news from a Telegram folder (MTProto sidecar),
	// LLM-clean, render branded cards (renderer microservice) and publish to
	// the bot's destination channel
	contentRepo := postgres.NewContentRepo(pool)
	contentPricesOf := func(botID uuid.UUID) map[string]any {
		_, _, prices, err := configStore.GetMerged(ctx, botID.String(), contentTemplate)
		if err != nil {
			return map[string]any{}
		}
		return prices
	}
	contentTextsOf := func(botID uuid.UUID) map[string]any {
		texts, _, _, err := configStore.GetMerged(ctx, botID.String(), contentTemplate)
		if err != nil {
			return map[string]any{}
		}
		return texts
	}
	contentPublisher := func(c context.Context, botID uuid.UUID, channel, caption string, photos [][]byte, filenameBase string) error {
		client, ok := runtimeMgr.ClientFor(botID)
		if !ok {
			return errors.New("bot not running")
		}
		// proxy connect links render as inline URL buttons, never as a text
		// line the user has to copy («روی همین دکمه بزن»)
		caption, markup := proxyButtonMarkup(caption)
		if len(photos) == 0 {
			_, err := client.SendMessage(c, telegram.SendMessagePayload{ChatID: channel, Text: caption, ReplyMarkup: markup})
			return err
		}
		for i, png := range photos {
			if i > 0 {
				time.Sleep(time.Second) // pacing between card uploads
			}
			name := filenameBase + ".png"
			if _, err := client.SendPhotoUpload(c, channel, name, png, caption, markup); err != nil {
				return err
			}
		}
		return nil
	}
	collector := contentpkg.NewCollector(contentRepo, botRepo, tgSidecar, llmClient,
		contentpkg.NewRenderer(cfg.RendererURL), contentPublisher)
	collector.SetPricesFunc(contentPricesOf)
	collector.SetTextsFunc(contentTextsOf)
	collector.SetPublisherViaMeta(func(c context.Context, botID uuid.UUID, accountID, channel, caption string, photos [][]byte, filenameBase string) error {
		if tgSidecar == nil {
			return errors.New("sidecar unmapped: cannot publish via account")
		}
		if len(photos) == 0 {
			// text-only fallback: MTProto send_message does not serve caption restarts
			_, err := tgSidecar.SendMessage(c, accountID, channel, caption)
			return err
		}
		for i, png := range photos {
			if i > 0 {
				time.Sleep(time.Second) // pacing between card uploads
			}
			if _, err := tgSidecar.SendPhotoMeta(c, accountID, channel,
				base64.StdEncoding.EncodeToString(png), filenameBase+".png", caption); err != nil {
				return err
			}
		}
		return nil
	})
	go collector.Run(ctx)

	// handlers
	authH := handlers.NewAuthHandler(authSvc)
	adminsH := handlers.NewAdminsHandler(adminSvc)
	botsH := handlers.NewBotsHandler(botSvc, adminSvc, userRepo, eventRepo, paymentRepo, financeRepo)
	financeH := handlers.NewFinanceHandler(financeRepo, auditRepo)
	tgAccountsH := handlers.NewTelegramAccountsHandler(tgAccountSvc)
	paymentsH := handlers.NewPaymentsHandler(paySvc)

	// moderation (confessions + support tickets)
	sendToUser := func(c context.Context, botID uuid.UUID, userID int64, text string) error {
		u, err := userRepo.GetByID(c, botID, userID)
		if err != nil || u == nil {
			return err
		}
		client, ok := runtimeMgr.ClientForPlatform(botID, u.Platform)
		if !ok {
			return nil
		}
		_, err = client.SendMessage(c, telegram.SendMessagePayload{ChatID: u.TelegramID, Text: text})
		return err
	}
	postToChannel := func(c context.Context, botID uuid.UUID, text string) (int64, error) {
		channelID := ""
		if v, ok := pricesOf(botID)["channel_id"].(string); ok {
			channelID = strings.TrimSpace(v)
		}
		if channelID == "" {
			return 0, nil
		}
		client, ok := runtimeMgr.ClientFor(botID)
		if !ok {
			return 0, nil
		}
		chatID := any(channelID) // "@username" or numeric string
		if n, err := strconv.ParseInt(channelID, 10, 64); err == nil {
			chatID = n
		}
		msg, err := client.SendMessage(c, telegram.SendMessagePayload{ChatID: chatID, Text: text})
		if err != nil {
			return 0, err
		}
		return msg.MessageID, nil
	}
	moderationSvc := service.NewModerationService(moderationRepo, sendToUser, postToChannel)
	// support replies carry the conversation buttons, so the user answers in
	// the same ticket (or closes it / opens a new one) right from the message
	moderationSvc.SetTicketNotifier(func(c context.Context, botID uuid.UUID, userID int64, text string, ticketID int64) error {
		u, err := userRepo.GetByID(c, botID, userID)
		if err != nil || u == nil {
			return err
		}
		client, ok := runtimeMgr.ClientForPlatform(botID, u.Platform)
		if !ok {
			return nil
		}
		markup, _ := json.Marshal(map[string]any{
			"inline_keyboard": [][]map[string]string{
				{{"text": "✍️ ادامهٔ گفتگو", "callback_data": fmt.Sprintf("act:support:continue:%d", ticketID)}},
				{{"text": "🔒 بستن تیکت", "callback_data": fmt.Sprintf("act:support:close:%d", ticketID)}},
			},
		})
		_, err = client.SendMessage(c, telegram.SendMessagePayload{
			ChatID: u.TelegramID, Text: text, ReplyMarkup: markup,
		})
		return err
	})
	moderationH := handlers.NewModerationHandler(moderationSvc)
	panelH := handlers.NewPanelHandler(datingRepo, broadcastSvc, discountRepo, userRepo, moderationRepo)

	// panel-driven per-user admin actions (coins, reset, block, stuck scan)
	adminOpsSvc := service.NewAdminOpsService(datingRepo, userRepo, auditRepo, configRepo,
		func(c context.Context, botID uuid.UUID, platform string, telegramID int64, text string) error {
			client, ok := runtimeMgr.ClientForPlatform(botID, platform)
			if !ok {
				return errors.New("bot not running")
			}
			_, err := client.SendMessage(c, telegram.SendMessagePayload{ChatID: telegramID, Text: text})
			return err
		})
	adminOpsH := handlers.NewAdminOpsHandler(adminOpsSvc)
	adminOpsSvc.SetPhotoFetcher(func(c context.Context, botID uuid.UUID, platform, fileID string) ([]byte, string, error) {
		client, ok := runtimeMgr.ClientForPlatform(botID, platform)
		if !ok {
			return nil, "", errors.New("bot not running")
		}
		return client.DownloadFileByFileID(c, fileID)
	})
	contentSvc := service.NewContentService(botSvc, tgAccountSvc, contentRepo)
	contentH := handlers.NewContentHandler(contentSvc)
	coachH := handlers.NewCoachHandler(userRepo, eventRepo, paymentRepo, configRepo)

	router := api.NewRouter(api.Deps{
		Auth: authSvc, Admins: adminSvc,
		AuthH: authH, AdminsH: adminsH, BotsH: botsH, FinanceH: financeH,
		TgAccountsH: tgAccountsH,
		PaymentsH:   paymentsH,
		OpsReportH:  handlers.NewOpsReportHandler(opsChannel, cfg.OpsReportToken),
		ModerationH: moderationH,
		PanelH:      panelH,
		AdminOpsH:   adminOpsH,
		ContentH:    contentH,
		CoachH:      coachH,
	})

	// boot existing running bots
	if err := runtimeMgr.StartRunningBots(ctx); err != nil {
		log.Printf("start running bots: %v", err)
	}
	// dead sides (endpoint down at boot, transient GetMe failure) keep
	// retrying for the life of the process — see runtime.Manager.Reconcile
	go runtimeMgr.Run(ctx)

	// daily retention purge
	go retentionLoop(ctx, eventRepo, cfg.EventRetentionDays)

	srv := &http.Server{Addr: cfg.Addr, Handler: router}
	go func() {
		log.Printf("sadbot listening on %s", cfg.Addr)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("http: %v", err)
		}
	}()

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)
	<-stop

	log.Println("shutting down...")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	runtimeMgr.StopAll(shutdownCtx)
	if err := srv.Shutdown(shutdownCtx); err != nil {
		log.Printf("shutdown: %v", err)
	}
}

// durableSender adapts the runtime manager to the dating retry queue: deliver
// text/photo on a platform, and fetch a photo's bytes on the side that owns it.
type durableSender struct{ mgr *runtime.Manager }

func (d durableSender) SendPlatform(ctx context.Context, botID uuid.UUID, platform string, chatID int64, text string, kbd []byte, _ int64) (*telegram.Message, error) {
	client, ok := d.mgr.ClientForPlatform(botID, platform)
	if !ok {
		return nil, fmt.Errorf("%w: bot %s on %s", engine.ErrPlatformDown, botID, platform)
	}
	return client.SendMessage(ctx, telegram.SendMessagePayload{
		ChatID: chatID, Text: text, ReplyMarkup: json.RawMessage(kbd),
	})
}

func (d durableSender) SendPhotoPlatform(ctx context.Context, botID uuid.UUID, platform string, chatID int64, fileID, caption string, image []byte) (*telegram.Message, error) {
	client, ok := d.mgr.ClientForPlatform(botID, platform)
	if !ok {
		return nil, fmt.Errorf("%w: bot %s on %s", engine.ErrPlatformDown, botID, platform)
	}
	if len(image) > 0 {
		return client.SendPhotoUpload(ctx, chatID, "photo.jpg", image, caption)
	}
	return client.SendPhoto(ctx, telegram.SendPhotoPayload{ChatID: chatID, Photo: fileID, Caption: caption})
}

func (d durableSender) FetchPhoto(ctx context.Context, botID uuid.UUID, platform, fileID string) ([]byte, error) {
	client, ok := d.mgr.ClientForPlatform(botID, platform)
	if !ok {
		return nil, fmt.Errorf("%w: bot %s on %s", engine.ErrPlatformDown, botID, platform)
	}
	img, _, err := client.DownloadFileByFileID(ctx, fileID)
	return img, err
}

// botNamer feeds the operator payment channel a readable bot name.
type botNamer struct{ repo *postgres.BotRepo }

func (b *botNamer) BotName(ctx context.Context, botID uuid.UUID) string {
	bot, err := b.repo.GetByID(ctx, botID)
	if err != nil || bot == nil {
		return ""
	}
	if bot.TelegramUsername != nil && *bot.TelegramUsername != "" {
		return "@" + strings.TrimPrefix(*bot.TelegramUsername, "@")
	}
	return bot.Name
}

// userLookup gives the operator channel a human name for the buyer, plus the
// ids needed to trace the payment back to a row.
type userLookup struct {
	repo   *postgres.BotUserRepo
	dating *postgres.DatingRepo
}

func (u *userLookup) WhoPaid(ctx context.Context, botID uuid.UUID, userID int64) payment.Payer {
	user, err := u.repo.GetByID(ctx, botID, userID)
	if err != nil || user == nil {
		return payment.Payer{}
	}
	p := payment.Payer{Platform: user.Platform, TelegramID: user.TelegramID}
	if user.Username != nil {
		p.Username = strings.TrimPrefix(*user.Username, "@")
	}
	if user.FirstName != nil {
		p.FirstName = *user.FirstName
	}
	if user.LastName != nil {
		p.LastName = *user.LastName
	}
	// A dating bot asks for a name the operator actually recognises; the
	// Telegram profile name is often a phone number or an emoji.
	if u.dating != nil {
		if prof, err := u.dating.GetProfile(ctx, botID, userID); err == nil && prof != nil && prof.Name != nil {
			if name := strings.TrimSpace(*prof.Name); name != "" && p.FirstName == "" {
				p.ProfileID = name
			}
		}
	}
	return p
}

// runtimeNotifier sends payment-result messages via a running bot.
type runtimeNotifier struct {
	users *postgres.BotUserRepo
	mgr   *runtime.Manager
}

func (n *runtimeNotifier) NotifyUser(botID uuid.UUID, userID int64, text string) {
	u, err := n.users.GetByID(context.Background(), botID, userID)
	if err != nil || u == nil {
		return
	}
	client, ok := n.mgr.ClientForPlatform(botID, u.Platform)
	if !ok {
		return
	}
	_, _ = client.SendMessage(context.Background(), telegram.SendMessagePayload{
		ChatID: u.TelegramID, Text: text,
	})
}

func retentionLoop(ctx context.Context, events *postgres.EventRepo, retentionDays int) {
	ticker := time.NewTicker(24 * time.Hour)
	defer ticker.Stop()
	purge := func() {
		n, err := events.Purge(ctx, time.Duration(retentionDays)*24*time.Hour, 365*24*time.Hour)
		if err != nil {
			log.Printf("retention purge: %v", err)
			return
		}
		if n > 0 {
			log.Printf("retention: deleted %d old events", n)
		}
	}
	purge()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			purge()
		}
	}
}

// proxyButtonMarkup moves proxy connect links out of the caption and into an
// inline URL keyboard, so the post has a real one-tap button.
func proxyButtonMarkup(caption string) (string, json.RawMessage) {
	text, links := contentpkg.SplitProxyLinks(caption)
	if len(links) == 0 {
		return text, nil
	}
	rows := make([][]telegram.InlineKeyboardButton, 0, len(links))
	for _, l := range links {
		rows = append(rows, []telegram.InlineKeyboardButton{{Text: l.Label, URL: l.URL}})
	}
	raw, err := json.Marshal(telegram.InlineKeyboardMarkup{InlineKeyboard: rows})
	if err != nil {
		return caption, nil
	}
	return text, raw
}

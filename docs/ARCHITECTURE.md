# معماری صدبات

> تاریخ: ۲۰۲۶-۱۰-۲۹ — مطابق کد پیاده‌سازی‌شده در این مخزن

صدبات یک پردازهٔ Go واحد است که چند بات تلگرامی را همزمان اجرا می‌کند، داده‌های همه را در یک Postgres نگه می‌دارد و یک REST API برای پنل مدیریت ارائه می‌دهد.

## نمای کلی

```
تلگرام ──long-polling──▶ runtime.Manager ──▶ engine.Engine ──▶ Template
                              │                    │               │
                              │                    │               ├─ dating
                              │                    │               ├─ content
                              │                    │               ├─ bombland / duel
                              │                    │               ├─ favaani / shlinks
                              │                    │               ├─ whoseeme / faal / anonychat / tapearn
                              │                    │               └─ coach
                              │                    │
                              │                    ├─ repository (Postgres)
                              │                    ├─ payment.Service (یکپارچه)
                              │                    └─ Sender (پاسخ به چت)
                              └─ مچر dating / کلکتور content / سوییپر payment

مرورگر ──HTTP──▶ api.Server (chi + JWT + RBAC) ──▶ service‌ها ──▶ repository ──▶ Postgres
```

## ساختار backend

```
backend/
├── cmd/sadbot/main.go        # wire: config → db → repos → services → engine → runtime → HTTP
├── cmd/migrate/main.go       # اعمال migrations هنگام بوت کانتینر
├── internal/
│   ├── config/               # خواندن env + .env
│   ├── domain/               # استراکت‌های خالص (Bot, Game, Payment, ...)
│   ├── repository/postgres/  # repo ها: admin, bot, user, payment, game, dating, content
│   ├── service/              # auth, bot, adminops, payment, settings
│   ├── engine/               # هستهٔ config-driven: HandleUpdate + Template registry
│   ├── engine/templates/     # WelcomeMenu
│   ├── dating/               # تمپلیت دوستیابی + مچر
│   ├── content/              # تمپلیت محتوا (جمع‌آوری، AI، رندر، انتشار)
│   ├── bombland/             # بازی کارخانه (idle factory)
│   ├── duel/                 # سنگ‌کاغذ‌قیچی نفر‌به‌نفر
│   ├── favaani/              # بازی فراوانی
│   ├── shlinks/              # لینک‌ساز
│   ├── whoseeme/             # کی منو دیده
│   ├── faal/                 # فال روزانه
│   ├── anonychat/            # چت ناشناس
│   ├── tapearn/              # تپ‌کلیک
│   ├── coach/                # مربی هوشمند (پرسش‌نامه + برنامهٔ AI)
│   ├── payment/              # درگاه یکپارچه + GameCreditor
│   ├── telegram/             # کلاینت Bot API
│   ├── runtime/              # چرخهٔ حیات بات‌ها
│   └── api/                  # chi router، middleware، handlers
└── pkg/{crypto,respond}/
```

## Template interface

```go
type Template interface {
    Key() string
    DefaultTexts() []byte   // JSON متن‌ها
    DefaultMenus() []byte   // JSON صحنه‌ها و دکمه‌ها
}

// interface های اختیاری:
type Starter        interface { Start(bc *BotContext, payload string) bool }
type MessageHandler interface { HandleMessage(bc *BotContext, text string) bool }
type ActionHandler  interface { HandleAction(bc *BotContext, action string) bool }
type Priced         interface { DefaultPrices() []byte }  // قیمت‌ها/تنظیمات
```

> **قرارداد `HandleAction`**: callback data با پیشوند `act:` ساخته میشود ولی موتور قبل از dispatch آن را میبرد (`strings.TrimPrefix(action, "act:")`) — پس handler مقدار را *بدون* پیشوند میگیرد. تمپلیت‌ها باید نرمال‌سازی کنند (`if !strings.HasPrefix(action, "act:") { action = "act:" + action }`) — بدون آن switch روی `act:*` هرگز match نمیشود. جزئیات: [GAME_TEMPLATES.md](./GAME_TEMPLATES.md).

## ران‌تایم (`internal/runtime`)

`Manager` به‌ازای هر باتِ running یک `botRuntime` **در هر پلتفرم** با سه goroutine میسازد (migration 0013):

| goroutine | وظیفه |
|---|---|
| **poller** | `getUpdates` با offset و long-poll ۳۰ ثانیه‌ای (کت: short-poll ۲ ثانیه‌ای — بیدارشدن poll در cr0.ir کند است) |
| **worker** | پردازش ترتیبی آپدیت‌ها → `engine.HandleUpdate` |
| **outloop** | صف خروجی با rate limit ۲۰ msg/s؛ retry با `retry_after` |

**دو پلتفرم، دادهٔ مشترک**: هر بات میتواند قلوهٔ کت (`kat_token`) هم داشته باشد — دو runtime مستقل (تلگرام + کت) روی همان data کار میکنند و `engine.Router` ارسال/فوروارد بین‌پلتفرمی را به کلاینت درست مسیر میدهد. هویت کاربر `(bot_id, platform, telegram_id)` است. کت `forwardMessage` ندارد و file_id تلگرام را حل نمی‌کند، پس **عکس با مقدار** منتقل می‌شود و بقیهٔ رسانه‌ها (استیکر/ویدیو/فایل/ویس) با پیام degrade زنده می‌مانند. کت reply keyboard ندارد (خاموش میشود) — کلاینت آنها را به inline تبدیل میکند و موتور callback های label را مثل متن تایپ‌شده route میکند.

**مقاومت در برابر قطعی یک سمت** (چون بات‌های دوپلتفرمی نباید با قطعِ cr0.ir یا تلگرام از پا بیفتند):

- **وراثت وضعیت**: خطای یک سمت (توکن باطل = 401) فقط همان سمت را میکُشد؛ `bots.status=error` فقط وقتی **هیچ سمتی** در کار نیست ثبت میشود تا بوت بعدی باتِ نیمه‌سالم را دوباره بالا بیاورد (`running` باقی میماند). خطای تک‌پلتفرمی = degraded، نه error.
- **حلقهٔ تعمیر** (`runtime.Manager.Run` — هر ۶۰ ثانیه): سمت‌های رهاشده با خطای گذرا را دوباره استارت میکند؛ سمت‌های با توکن باطل (`m.failed`) تا استارت دستی از پنل (که همان لحظه توکن جدید میگیرد) skip میشوند.
- **مچینگ امن**: جفت بین‌پلتفرمی فقط وقتی commit میشود که هر دو سمت زنده باشند (`Matcher.SetReachFunc` = `Manager.PlatformRunning`)؛ وگرنه در `parked` میماند و با برگشت سمت، drain اتمیک claim + اطلاع‌رسانی میکند. دیگر چتِ فانتوم (status=chatting، یک طرف بی‌خبر) ساخته نمیشود.
- **ارسال‌های در راه** (`dating/outbound.go`): خطای گذرای relay متن/رسانه/اعلان‌ها به صف retry با backoff (۵ تا ۱۲۰ ثانیه، سقف ۵ تلاش و ۵۰۰ مورد) میرود و چت زنده میماند؛ فقط 403 (کاربر بات را بلاک کرده) دائمی است و چت را با منطق قبلی تمام میکند.
- **صف ماندگار بین‌پلتفرمی** (`dating/durable.go` + جدول `outbound_retries`، migration 0016): صف داخل‌حافظه‌ای با ری‌استارت پاک می‌شد — و ری‌استارت همان چیزی است که قطعی یک سمت شبیه آن است. هر ارسال ناموفق (متن/عکس/اعلان مچ) در دیتابیس پارک می‌شود و runner هر ۵ ثانیه با backoff (۵ تا ۱۲۰ ثانیه، سقف ۵ تلاش) دوباره تلاش می‌کند؛ فقط 403 حذف فوری است.
- **عکس بین‌پلتفرمی** (`relayCrossPlatformPhoto`): کت `forwardMessage` ندارد و file_id تلگرام روی کت حل نمی‌شود، پس عکس **با مقدار** منتقل می‌شود — دانلود بایت‌ها از سمت فرستنده (`photoFetcher` → `DownloadFileByFileID`، با ۳ تلاش کوتاه) و آپلود مجدد در سمت گیرنده (`SendPhotoPlatform` → `SendPhotoUpload`). استیکر/ویدیو/فایل همچنان degrade می‌شوند (متد ارسالشان روی کت نیست).

## موتور config-driven (`internal/engine`)

هر بات یک instance از یک **Template** است. رفتار از `DefaultTexts()`/`DefaultMenus()`/`DefaultPrices()` می‌آید و با JSON ذخیره‌شده در `bot_configs` (عمیق merge) بازنویسی می‌شود.

### pipeline هر آپدیت

1. استخراج کاربر/چت
2. Upsert کاربر در `bot_end_users`
3. Decode state از JSONB
4. Merge تنظیمات
5. لاگ رویداد
6. روت: `/start` → Starter | callback → ActionHandler (داده با پیشوند `act:`/`scene:`/`url:`) یا label callback (مثل متن تایپ‌شده) | متن → MessageHandler → دکمه‌ها → unknown

### BotContext

`Reply`/`ReplyKBD`/`ReplyKBDStyled`/`ReplyInline`/`SendPhotoKBD`/`SendTo`/`ForwardMediaTo`/`RecordInbound`/`StillInScene`/`SendIfStillInScene`/`State`/`Data`/`Prices`/`MsgID`/`IsCallback`

- **replace-view** (opt-in با `ViewReplaceable.ReplaceViews()` → `BotContext.AutoView`): صفحه‌های کیبورد/کارت یکدیگر را جایگزین میکنند — **send-then-delete** (پیام قبلی فقط بعد از فرودِ جایگزین حذف میشود؛ ارسال ناموفق = صفحهٔ قبلی میماند). tracking با `view_msg` در state؛ `UntrackView` برای پیام‌هایی که باید بمانند. `SendPhotoKBD` روی خطا به پیام متنی fallback میکند.
- **دکمهٔ URL**: `engine.InlineButton{Label, Callback, URL}` — دکمه با `URL` بدون callback کار میکند (مثل لینک پرداخت).
- **گارد صحنه برای ارسال تأخیری**: `StillInScene(name)` / `SendIfStillInScene(name, text, kbd)` صحنهٔ **ذخیره‌شده** را می‌خوانند. هر ارسال تأخیری (پاسخ دستیار AI، حباب‌های گوست) باید قبل از Send این را چک کند — وگرنه پیام روی منوی اصلی می‌نشیند و حس «چت هنوز ادامه دارد» می‌دهد. `IsCallback` هم مشخص می‌کند آپدیت پرس دکمه است نه متن تایپ‌شده (کت کیبورد reply را به inline با callback_data = برچسب تبدیل می‌کند).

## سیستم پرداخت یکپارچه

**همهٔ بات‌ها** از یک `payment.Service` استفاده می‌کنند:

```
خرید پکیج → payment.BuyPackage → درگاه catroom.ir → هوک سرور-به-سرور/Sweeper → payment.Complete
                                                              ↓
                                                     GameCreditor.AddCoins(botID, userID, n)
                                                              ↓
                                            ┌─────────────────┼─────────────────┐
                                            ↓                 ↓                 ↓
                                      bombland: money   duel: energy   dating: coins
```

- **GameCreditor**: روتینگ اعتبار بر اساس `template_key` بات
- **CoachCreditor**: خرید برنامه/بستهٔ اصلاح مربی (`coach_plan` / `coach_revisions`) → `AddCoachCredits` روی `state.data.quotas` با قفل ردیف
- **Gateway**: سازگار Zibal، مبلغ تومان×۱۰ = ریال
- **Sweeper**: auto-verify هر دقیقه + انقضای pending + انقضای اشتراک

## مچر dating (`internal/dating/matcher.go`)

- حلقهٔ سراسری هر **۵ ثانیه**
- جفت‌گیری حریصانه با `similarityScore`
- **timeout**: جستجوهای >۴۰ ثانیه (یا `timeout_sec` پیشرفته)
- **گوست‌ها**: کاربران `is_ghost` با موتور پاسخ (پرسونای LLM از پروفایل خودشان؛ fallback اسکریپتی) — **پیش‌فرض `ghost_enabled=0`**؛ فقط با فعال‌سازی per-bot در prices

## کلکتور محتوا (`internal/content`)

- حلقهٔ ۳۰ ثانیه‌ای → هر بات content
- منبع: فولدر تلگرام → AI clean → رندر → انتشار کانال
- fallback: خطای رندر/LLM → متن خام

## بازی‌ها

| بازی | Repo | مکانیک اصلی |
|---|---|---|
| bombland | `BombLandRepo` | تولید/فروش/ارتقا/دعوت + خرید پول |
| duel | `DuelRepo` | RPS + انرژی + اپال + برداشت |
| favaani | `FavaaniRepo` | چالش روزانه + لاگ اسپند |
| shlinks | `ShlinksRepo` | لینک کوتاه + درآمد کلیک + برداشت |
| whoseeme | `WhoseemeRepo` | لینک طعمه + ردیابی + وظایف |
| faal | `FaalRepo` | فال روزانه + cooldown |
| anonychat | `AnonyChatRepo` | جستجو/مچ/رله/پایان |
| tapearn | `TapEarnRepo` | tap-to-earn + انرژی + ارتقا |

## مربی هوشمند (`internal/coach`)

- پرسش‌نامهٔ ۱۱ مرحله‌ای: جنسیت، سن، قد، وزن، هدف، فعالیت روزانه، روزهای تمرین، تجهیزات، ورزش، سطح و سلامت
- برای سطح متوسط/پیشرفته یک مرحلهٔ اضافه: دریافت عکس/PDF برنامهٔ قبلی و تحلیل آن با مدل بینایی‌دار؛ همان مسیر در «اصلاح برنامه» و منوی اصلی هم فعال است
- همهٔ پاسخ‌ها در `bot_end_users.state.data.profile`، تاریخچهٔ فایل‌ها در `previous_programs` (حداکثر ۱۰ مورد `{name,at,summary}`)، تاریخچهٔ برنامه‌ها در `plan_history` و آخرین برنامه در `state.data.plan` نگه‌داری می‌شود
- سهمیه و پرداخت در `state.data.quotas`: ۲ برنامهٔ رایگان، سپس ۲۵۰٬۰۰۰ تومان برای هر برنامه؛ ۲ اصلاح رایگان per plan و بستهٔ ۱۰ اصلاح = ۱۵۰٬۰۰۰ تومان (`coach_plan` / `coach_revisions` در همان `payment.Service` و درگاه catroom)
- تولید و اصلاح برنامه با `internal/llm` (OpenAI-compatible، env `LLM_*`) و پرامپت ایمنی‌محور؛ مدل مربی با `COACH_LLM_MODEL` جدا قابل تنظیم است
- بودجهٔ context برای کاهش هزینه: در برنامهٔ جدید فقط ۴ تحلیل آخر (هرکدام ≤۷۰۰ کاراکتر، سقف ~۳۰۰۰) و در اصلاح فقط فایل‌های بعد از برنامهٔ فعلی (`plan_prev_count`) به مدل می‌رود؛ تاریخچهٔ کامل در state/پنل می‌ماند
- تصاویر حرکات: نگاشت محلی از دیتاست public-domain free-exercise-db (`data/exercises.json`) و ارسال هر حرکت به‌صورت یک عکس جدا با کپشن شماره‌دار با دکمهٔ «🖼 عکس حرکات»؛ فقط بخش «حرکات اصلی» (اگر علامت‌گذاری شده باشد)؛ بدون مصرف توکن LLM
- پنل ادمین اختصاصی: `GET /bots/{id}/coach/users`، `GET /bots/{id}/coach/users/{userID}` و `POST .../credits` (اعطای دستی برنامه/بستهٔ اصلاح) — داده‌ها از state همان کاربر خوانده می‌شوند
- جزئیات: [COACH_TEMPLATE.md](./COACH_TEMPLATE.md)

## لایهٔ API (`internal/api`)

- **chi** + JWT + RBAC
- `RequireSuper` / `RequireBotPerm(perm)`
- جزئیات: [API.md](./API.md)

## فرانت‌اند (`frontend/`)

- Vite + React 18 + TypeScript + Redux Toolkit + Tailwind
- RTL کامل، فونت Vazirmatn
- صفحات: داشبورد، بات‌ها (با تب‌های بازی/بازیکنان/برداشت‌ها)، پرداخت، اکانت‌ها، ادمین‌ها

## سایدکار تلگرام (`tgsidecar/`)

FastAPI + Telethon:
- اکانت‌های MTProto (شماره/کد/2FA)
- لیست چت/پیام/عکس، ارسال پیام
- **گفتگوی خودکار BotFather** برای ساخت بات
- جلسات در ولوم `tg_sessions`
- **فرمت‌بندی ارسال** (`_copyable`): URIهای کانفیگ (`vless://` و…) → بلاک Pre (قابل کپی با یک لمس)؛ **بلوک‌های پروکسی MTProto** (Server/Port/Secret — با برچسب فارسی/انگلیسی و ایموجی) → یک **دکمهٔ URL واقعی** «🔒 اتصال مستقیم به پروکسی — روی همین دکمه بزن» (لینک از متن حذف و به `buttons` تلگرام می‌رود؛ مسیر Bot API هم `reply_markup` می‌گیرد)؛ بلوک با Server خالی/`Unknown` **کاملاً حذف** می‌شود (پست با کانفیگ نیمه‌کاره یا لینک بدون پارامتر که خطای کانفیگ می‌دهد منتشر نمی‌شود)؛ خطوط دستور دستی فارسی/انگلیسی (`در تنظیمات پروکسی …`، `Settings → Data and Storage → Proxy → Add Proxy → MTProto`، `کپی کن و در تلگرام اضافه کن`) حذف می‌شوند؛ سرور URL-مانند (`host/path`) به host تقلیل می‌یابد؛ اگر پیام منبع لینک اتصال داشته باشد (`proxy_urls` در `serialize_message`) collector آن را جایگزین بلوک می‌کند و لینک‌های مرده فیلتر می‌شوند.

## فایل‌های کلیدی

| فایل | نقش |
|---|---|
| `backend/cmd/sadbot/main.go` | تمام wiring |
| `backend/internal/engine/engine.go` | pipeline آپدیت‌ها |
| `backend/internal/payment/service.go` | سیستم پرداخت یکپارچه |
| `backend/internal/payment/game_creditor.go` | روتینگ اعتبار بازی‌ها |
| `backend/internal/api/server.go` | مسیرها و RBAC |
| `frontend/src/features/bots/botsApi.ts` | قرارداد API در فرانت |

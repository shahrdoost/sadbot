# دیپلوی و عملیات

> تاریخ: ۲۰۲۶-۱۰-۲۶ — production واقعی: سرور `212.87.199.140`

## ۱. دیپلوی production (سرور صدبات)

### مشخصات سرور

| آیتم | مقدار |
|---|---|
| هاست | `212.87.199.140` (نام: ULBIX، Ubuntu 24.04) |
| کاربر | `root` |
| دسترسی از ایران | **فقط از پشت SOCKS5** سیستم‌کاربر: `127.0.0.1:10808` |
| منابع | ۲ CPU / ۷.۷GB RAM |
| همزیست | سرویس ایمیل **Mailu** + nginx روی پورت‌های **80/443** — **هرگز دست نزنید** |

دستور SSH از طریق ساکس:

```bash
sshpass -p '<PASSWORD>' ssh \
  -o PreferredAuthentications=password -o PubkeyAuthentication=no \
  -o 'ProxyCommand nc -X 5 -x 127.0.0.1:10808 %h %p' \
  root@212.87.199.140
```

انتقال فایل: `rsync -a -e 'sshpass -p ... ssh -o ... ProxyCommand ...' ./ root@212.87.199.140:/opt/sadbot/`

### چیدمان استک (Docker Compose)

مسیر: `/opt/sadbot` — فایل: `docker-compose.prod.yml`

| کانتینر | تصویر | پورت میزبان | توضیح |
|---|---|---|---|
| `sadbot-db` | postgres:16-alpine | — (فقط شبکهٔ compose) | ولوم `sadbot_sadbot_pgdata` |
| `sadbot-backend` | build از `backend/` | — | مایگریشن خودکار در بوت + seed ادمین |
| `sadbot-frontend` | build از `frontend/` (nginx) | **8085 → 80** | پنل + proxy مسیر `/api/` به backend |
| `sadbot-tgsidecar` | build از `tgsidecar/` (FastAPI+Telethon) | — | اکانت‌های MTProto؛ ولوم `tg_sessions`؛ فقط با `X-Sidecar-Key` قابل دسترسی |
| `sadbot-renderer` | build از `renderer/` (FastAPI+Playwright) | — | رندر کارت PNG (HTML→PNG)؛ فقط از backend (`http://renderer:8788`) |

**پورت 8085 به‌جای 80**: پورت 80 متعلق به nginx موجود (Mailu) است.

### اسرار (`.env`)

`/opt/sadbot/.env` — تولیدشده توسط `deploy/server.env.sh` با `openssl rand`:

```
POSTGRES_PASSWORD=...
JWT_SECRET=...                 # 32 بایت hex
TOKEN_ENCRYPTION_KEY=...       # 32 بایت hex (AES-GCM توکن بات‌ها)
SEED_ADMIN_EMAIL=admin@sadbot.local
SEED_ADMIN_PASSWORD=...        # رمز ادمین پنل
TGSIDECAR_KEY=...              # کلید بک‌اند ↔ tgsidecar
TG_API_ID / TG_API_HASH        # اپلیکیشن تلگرام (MTProto)
PAYMENT_*                      # درگاه (PAYMENT_DEV_MODE برای تست)
LLM_BASE_URL / LLM_API_KEY / LLM_MODEL          # مدل مشترک (پاک‌سازی محتوا)
COACH_LLM_MODEL                                 # مدل مربی/برنامه (deepseek/deepseek-v4.1-flash-1017)
COACH_FILE_LLM_MODEL                            # مدل تحلیل PDF (google/gemini-2.5-flash-lite؛ DeepSeek بلوک file را نمی‌پذیرد)
OPS_BOT_TOKEN / OPS_CHANNEL_ID # کانال گزارش پرداخت (خالی = خاموش)
OPS_REPORT_TOKEN               # توکن روت /api/v1/ops/payment-report (خالی = خاموش)
```

هیچ‌کدام از این اسرار در مخزن نیستند و نباید باشند.

### استقرار / به‌روزرسانی

**جریان رسمی (تست‌ها اجباری‌اند):**

```bash
# از ماشین محلی — همهٔ تست‌ها، بعد ارسال، بعد deploy سرور
SSHPASS='<PASSWORD>' bash deploy/release.sh
```

دو گیت تست وجود دارد:

1. **گیت محلی** — `deploy/preflight.sh` (که release.sh اجرا می‌کند):
   - بک‌اند: `go vet ./...` + `go test ./...` (اگر `DATABASE_URL` تنظیم باشد، تست‌های integration دیتینگ هم اجرا می‌شوند)
   - فرانت: `vitest run` + `tsc -b` + `oxlint`
2. **گیت سرور** — داخل `docker build`: مرحلهٔ build در هر دو Dockerfile اول `go test` / `npm test` را اجرا می‌کند و فقط اگر پاس شود باینری/dist می‌سازد. پس حتی دستی `deploy.sh` هم بدون رد شدن تست‌ها تصویر نمی‌سازد.

در حالت اضطراری فقط: `SADBOT_SKIP_PREFLIGHT=1 SSHPASS=... bash deploy/release.sh` (گیت سرور همچنان اجباری است).

**دستی (بدون release.sh):**

```bash
# ۰) تست‌ها (الزامی)
bash deploy/preflight.sh

# ۱) ارسال تغییرات (ساکس ۱۰۸۰۸ اگر بالاست، وگرنه SSH مستقیم)
rsync -a -e '<ssh wrapper>' --exclude .git --exclude node_modules \
  --exclude dist --exclude kpkchat --exclude .env \
  ./ root@212.87.199.140:/opt/sadbot/

# ۲) build + up + health (روی سرور)
cd /opt/sadbot && bash deploy/deploy.sh
```

اگر `nc -z 127.0.0.1 10808` جواب نداد (ساکس خاموش)، `release.sh` را دور بزنید: rsync و ssh را با wrapper بدون ProxyCommand اجرا کنید؛ مسیر مستقیم در تست‌های ۲۰۲۶-۱۱-۱۶ و ۲۰۲۶-۱۱-۲۵ کار کرد (در ۲۵ نوامبر پورت ۲۲ مستقیم باز بود و `sshpass -e ssh …` بدون هیچ ProxyCommand دیپلوی را انجام داد). ترتیب «preflight → rsync → `deploy.sh` روی سرور» همان است و گیت تست داخل build دست‌نخورده می‌ماند.

`deploy.sh`: `docker compose build` (تست‌ها داخل build اجرا می‌شوند) → `up -d` → انتظار health از `http://127.0.0.1:8085/api/health` → نمایش وضعیت کانتینرها.

### مایگریشن‌ها

باینری `cmd/migrate` داخل ایمیج backend هست و در `entrypoint.sh` قبل از استارت اپ اجرا می‌شود (`RUN_MIGRATIONS=1`). اولین بوت: ساخت جدول‌ها + seed superadmin از env.

آخرین مایگریشن اعمال‌شده در production: `0019_like_notify` (۲۰۲۶-۱۱-۲۷ — ستون `dating_likes.notified_at` برای اعلان بی‌نام لایک؛ اعمال خودکار در بوت).

### راستی‌آزمایی بعد از deploy

```bash
# wrapper آماده (رمز + SOCKS):  /tmp/sb-ssh — استفاده روی سرور:
/tmp/sb-ssh root@212.87.199.140 'curl -fsS http://127.0.0.1:8085/api/health'
```

**آدرس پنل**: `http://212.87.199.140:8085` — قبلاً: `https://sadbot.tfess.co.ir`

**بات‌ها بعد از deploy** (از ۲۰۲۶-۱۰-۱۸): دیگر استارت دستی لازم نیست — `StopAll` هنگام shutdown فقط context را کنسل میکند و `status` دیتابیس را دست نمیزند؛ پس بوت بعدی `StartRunningBots` همهٔ بات‌های `running` را خودش بالا میآورد. اگر بعد از deploy باتی مرده بود: `docker logs sadbot-backend | grep runtime` و `SELECT telegram_username, status FROM bots;` را چک کنید؛ در صورت نیاز `UPDATE bots SET status='running'` + ری‌استارت backend.

**بات‌های فعال در production** (۲۰۲۶-۱۰-۲۵؛ وضعیت @ashnadbot ۲۰۲۶-۱۱-۱۳؛ اعلان لایک ۲۰۲۶-۱۱-۲۷؛ مربی هوشمند ۲۰۲۶-۱۱-۲۶):

| بات | یوزرنیم | قالب |
|---|---|---|
| آشنا | @ashnadbot (+ دوقلوی کت @ashna_bot) | dating — `ai_enabled=0` |
| آقای تریدر | @mrtradeaibot_bot | content |
| بات محتوا وی‌پی‌ان | @batmhtvavipian_bot | content |
| کارخانه بومبلند | @bombland_factory_bot_bot | bombland |
| سنگ کاغذ قیچی | @rps_duel_game_bot_bot | duel |
| بازی فراوانی | @favaani_game_bot_bot | favaani |
| لینک‌ساز | @shlinks_shortener_botbot | shlinks |
| کی منو دیده | @whoseemee_bot | whoseeme |
| چت ناشناس | @anonychatg_bot | anonychat |
| تپ‌کلیک | @tapearnc_bot | tapearn |
| فال روزانه | @faal_bakht_bot | faal |
| مربی هوشمند من | @smartcoatch_bot | coach |

**نکات اجرایی ثبت‌شده**:
- خروجی rsync را **بیرون از پایپ** چک کنید (خطای گذرا SSH ممکن است در لوله پنهان شود و deploy روی کد قدیمی برود)؛ قبل از `deploy.sh` وجود فایلهای جدید روی سرور را grep بزنید — و بعد از build داخل خود کانتینر هم verify کنید: `docker exec sadbot-backend strings /app/sadbot | grep <نماد_جدید>`.
- **rsync تک‌فایلی مسیر را flatten میکند**: `rsync a/b.go c/d.go host:/dest/` هر دو را در `/dest/` می‌ریزد (بدون والدین). کل دایرکتوری بفرستید، یا `--relative`، یا بعدش `mv` کنید (۲۰۲۶-۱۰-۱۸ پیش آمد و deploy بی‌صدا روی کد قدیمی رفت).
- `grep -c` روی صفر خروجی exit=1 میگیرد و زنجیرهٔ `&&` را می‌شکند — برای verify از الگویی استفاده کنید که میدانید هست، یا exit code را جدا چک کنید.
- اگر SSH با `Permission denied` رد شد ۳۰-۶۰ ثانیه بعد retry کنید — auth زیر فشار اتصالهای پشت‌سرهم موقتاً رد میشود (ssh/rsyncهای سریع متوالی این‌طوری میشوند).
- تست بات زنده: از اکانت MTProto پنل (`docker exec -i -e PYTHONPATH=/app sadbot-tgsidecar python3 -`) — دکمه‌های reply خودشان متن هستند؛ دکمه‌های inline با درخواست خام `GetBotCallbackAnswerRequest(peer, msg_id, data=b"act:...")` قابل فشردن‌اند (شیء دکمهٔ wrapper متد `click()` ندارد؛ callback data در `btn.type.data`). هنگام تست کارت مرور، آخرین پیام دارای `reply_markup` را بگیرید — کارتهای قدیمی در history با دکمه می‌مانند.

### هارنس E2E (`deploy/e2e/`)

تست‌های End-to-End واقعی با اکانت MTProto پنل (DA / `9d65f63e…`) که **داخل کانتینر `sadbot-tgsidecar`** اجرا میشوند — اسکریپت‌ها از stdin پایپ میشوند:

```bash
cat deploy/e2e/explore_bots.py | /tmp/sb-ssh root@212.87.199.140 \
  "docker exec -i -e PYTHONPATH=/app sadbot-tgsidecar python3 -"
```

| اسکریپت | نقش |
|---|---|
| `harness.py` | درایور مشترک `BotDriver`: ارسال متن، جمع‌آوری پاسخ‌ها، فشردن دکمه‌های inline با `GetBotCallbackAnswerRequest` |
| `explore_bots.py` | کاوشگر عمومی دکمه‌ها — هر دکمه را میفشارد، پاسخ/ویرایش کارت را ثبت میکند؛ کلیدواژه‌های خرید/برداشت/درگاه را skip میکند (`SAFE_SKIP`) |
| `flow_dating.py` | جریان کامل دیتینگ (send-minimal: یک send در هر بخش، بقیه با callback) |
| `flow_duel.py` | یک راند کامل سنگ‌کاغذ‌قیچی: بازی → حرکت → نتیجه → تبدیل/برداشت → رتبه‌بندی |
| `flow_billing.py` | دیوار پرداخت مربی در دو فاز: `plan` (سهمیهٔ دو برنامهٔ رایگان تمام → پیام خرید ۲۵۰٬۰۰۰ تومانی → پرداخت dev → ساخت برنامه با اعتبار خریداری‌شده) و `revise` (۲ اصلاح رایگان مصرف‌شده → بستهٔ ۱۵۰٬۰۰۰ تومانی → اصلاح با اعتبار جدید). سهمیه را قبل از هر فاز با SQL صفر/پر کنید (دستور داخل فایل) |
| `flow_coach.py` | جریان کامل مربی هوشمند: `/start` → ۱۱ پاسخ پرسش‌نامه → مرحلهٔ برنامه‌های قبلی (شامل آپلود PDF با `mime_type` + `DocumentAttributeFilename`) → خلاصه → تایید → انتظار برنامهٔ AI → اصلاح با «فشار خون دارم» → بررسی دکمه‌های «👤 پروفایل من» و «💳 اشتراک من»، بخش «ارتقا اشتراک» (`account-upgrade`) و صفحهٔ «👥 افراد» (`members-screen` / `members-add-button`) → `/history` (هر فراخوانی مدل تا ۱۲۰ ثانیه صبر می‌کند؛ ۲۶ چک) |
| `live_cross_platform.py` | مچ و رلهٔ دوطرفهٔ تلگرام↔کت: `/start` → «🔗 غریبه» → انتظار «وصلت انجام شد» → متن → **PNG واقعی** با `send_file(..., force_document=False)` (پی‌لود جعلی به‌صورت document تحویل می‌شود و شاخهٔ عکس را رد می‌کند). کاربر کت باید از قبل در صف باشد؛ نتیجه را در `bot_user_events` و فید پنل چک کنید |
| `scratchpad/e2e_nav_check.py` | nav-escape هدفمند @ashnadbot: برچسب‌های منوی home باید از promptهای ویرایش پروفایل (سن/نام) فرار کنند — اثبات زندهٔ رفع‌باگ ۲۰۲۶-۱۰-۲۶ |

نکات: session اکانت داخل کانتینر قفل است — اسکریپت‌ها اول `cp /data/sessions/<id>.session /tmp/` میکنند (کانتینر هنگام recreate ولوم `/tmp` را پاک میکند). callback data دکمه‌ها `act:*` است اما موتور پیشوند را قبل از `HandleAction` میبرد (باگ رفع‌شدهٔ ۲۰۲۶-۱۰-۲۶ — همهٔ دکمه‌های inline بازی‌ها مرده بودند). `explore_bots.py` پیام‌های خروجی خودمان را نادیده میگیرد و ویرایش کارت‌ها را با diff اسنپ‌شات تشخیص میدهد.

### runbook

| سناریو | اقدام |
|---|---|
| ری‌استارت استک | `docker compose -f docker-compose.prod.yml --env-file .env restart` |
| لاگ بک‌اند | `docker logs -f sadbot-backend` |
| وضعیت کانتینرها | `docker compose ... ps` |
| پشتیبان از دیتابیس | `docker exec sadbot-db pg_dump -U sadbot sadbot > backup_$(date +%F).sql` |
| بازگردانی | `docker exec -i sadbot-db psql -U sadbot sadbot < backup.sql` |
| توقف یک بات از پنل | دکمهٔ «توقف» در صفحهٔ بات (یا `POST /bots/{id}/stop`) |
| بات در status=error | `last_error` را در صفحهٔ بات ببینید؛ معمولاً توکن نامعتبر — توکن جدید بدهید |
| بات بعد از deploy «stopped» شد | (از ۲۰۲۶-۱۰-۱۸ دیگر عادی نیست — StopAll دیگر status را تغییر نمیدهد) اگر دیدید: `docker logs sadbot-backend \| grep runtime` + چک status در دیتابیس؛ در صورت نیاز `UPDATE bots SET status='running'` + ری‌استارت backend |
| پیام منقضی-شد تکرار میرفت | (2026-10-17 رفع شد) سوییپر با مقدار `expired` که CHECK رد میکند → ردیف برای همیشه pending → اسپم هر دقیقه. حالا CAS با `failed` + اطلاع فقط یک بار؛ 남اگرده: `UPDATE payments SET status='failed' WHERE status='pending' AND created_at < now()-interval '15 minutes'` |
| برای دیدن لاگ سوییپر | `docker logs sadbot-backend \| grep payment` |
| سهمیه و پرداخت مربی | `docker exec -i sadbot-db psql -U sadbot -d sadbot -At -F '\|' -c "SELECT id, kind, status, amount_rials, coins, created_at FROM payments WHERE kind LIKE 'coach_%' ORDER BY created_at DESC LIMIT 20"` |
| سهمیهٔ یک کاربر مربی | `docker exec -i sadbot-db psql -U sadbot -d sadbot -At -c "SELECT state->'data'->'quotas' FROM bot_end_users WHERE bot_id='8d0af4c2-ab81-4a3a-946d-bce3df2ceb33' AND id=<userID>"` |
| پنل کاربران مربی | در پنل: بات coach → تب «👥 کاربران» (جدول + کشوی جزئیات + دکمه‌های `+۱ برنامه` / `+۱۰ اصلاح`). برای کاربر چندنفره، جدول `👥 N نفر · نام فعال` و کشو کارت «👥 افراد تحت مدیریت» دارد. APIها: `GET /api/v1/bots/{id}/coach/users` (با `member_count` / `active_member`) و `GET /api/v1/bots/{id}/coach/users/{userID}` (با `members[]`) |
| افراد یک کاربر مربی | `docker exec -i sadbot-db psql -U sadbot -d sadbot -At -c "SELECT jsonb_pretty(state->'data'->'members') FROM bot_end_users WHERE bot_id='8d0af4c2-ab81-4a3a-946d-bce3df2ceb33' AND id=<userID>"` — نفر فعال در فیلدهای بالای `state->'data'` است، نه در snapshot |
| بازسازی snapshot افراد | اگر پنل برنامهٔ قدیمی نشان داد، نفر را در بات یک‌بار جابه‌جا کنید تا `saveActiveMember` فیلدهای زنده را در `members` بنویسد؛ نفر فعال در پنل همیشه از فیلدهای flat خوانده می‌شود |
| تغییر قیمت/سقف مربی | تب «🎛 تنظیمات عددی» بات: `coach_free_plans`، `coach_plan_price`، `coach_max_revisions`، `coach_revision_pack_price`، `coach_revision_pack_size` |
| آپلود PDF مربی: «این فایل رو نتونستم تحلیل کنم» | یعنی مدل فایل بلوک `file` را رد کرده. `COACH_FILE_LLM_MODEL` را روی مدلی بگذارید که PDF می‌خواند (تست‌شده: `google/gemini-2.5-flash-lite`، `openai/gpt-4o-mini`). مدل‌های `deepseek/*` فعلاً درگاه بلوک فایل را برایشان به `input_file` تبدیل می‌کند و 502 می‌دهند |
| خرید اشتراک/برنامه در بات کار نمی‌کند («سرویس پرداخت در دسترس نیست») | اول لاگ: `docker logs sadbot-backend \| grep "create payment"`. خطای `SQLSTATE 23514` یعنی `payments.kind` آن نوع را قبول نمی‌کند → مایگریشن `0018_payment_kinds` باید اعمال شده باشد (`SELECT version FROM schema_migrations`). اگر پرداخت ساخته شد ولی اعتبار اضافه نشد، مطمئن شوید بعد از verify وضعیت با `ReloadState` تازه می‌شود (وگرنه `SaveState` عکس قدیمی اعتبار را پاک می‌کند) |
| E2E مربی بعد از دو اجرا به دیوار پرداخت می‌خورد | هر اجرای E2E یک برنامهٔ رایگان مصرف می‌کند. برای کاربر تست یکی از این دو: از پنل «+۱ برنامه» بدهید، یا `UPDATE bot_end_users SET state = jsonb_set(state, '{data,quotas,free_plans_used}', '0'::jsonb) WHERE bot_id='8d0af4c2-ab81-4a3a-946d-bce3df2ceb33' AND telegram_id=906919989;` |
| لاگ حذف تبلیغ توسط گیت محتوا | `docker logs sadbot-backend \| grep 'promo/ad dropped'` — با `hit "…"` نشانهٔ برخوردکرده را می‌گوید |
| حذف پست‌های تبلیغی از کانال | اول dry-run (پیش‌فرض): `cat deploy/ops/scrub_promo_posts.py \| /tmp/sb-ssh root@… "docker exec -i -e PYTHONPATH=/app -e SCRUB_LIMIT=2000 sadbot-tgsidecar python3 -"`؛ بعد از دیدن idها همان را با `-e APPLY=1` اجرا کنید |
| دیدن متن چند پیام کانال (قبل از حذف) | `PREVIEW_CHANNEL=@mr_trader_here PREVIEW_IDS=3179,3948` یا `PREVIEW_GREP='طوفان\|TOFAN'` با `deploy/ops/preview_messages.py` |
| اصلاح متن یک پیام | `EDIT_CHANNEL=… EDIT_ID=… EDIT_TEXT_B64=$(printf '%s' 'متن جدید' \| base64)` با `deploy/ops/edit_message.py` |

### پاکسازی پست‌های تبلیغی (`deploy/ops/scrub_promo_posts.py`)

اسکریپت داخل کانتینر `sadbot-tgsidecar` اجرا می‌شود (از stdin پایپ می‌شود)، سشن MTProto را کپی می‌کند (سشن زنده قفل است)، پیام‌های کانال را اسکن و متن را با `norm` (حذف ZWNJ، تبدیل ي/ك عربی، ارقام فارسی/عربی به ASCII) نرمال می‌کند. امضاهای حذف: «بلک‌فرایدی»، «دربی بت»، «کسب سود روزانه با فوتبال»، Giveaway توبیت (`toobit/tوبیت` + جایزه/کوپن/بونس)، فروش دوره/ربات («نقشه سودگیری»/«ربات نوسان»)، تبلیغ شرط‌بندی/تبانی («تبانی» یا «صد درصد» + «شرط»)، CTA کانال سیگنال («چنل» + «عضو»، «سیگنال/تحلیل + رایگان») و **empty-body** (پستی که بعد از حذف خط تبلیغ برند متن دیگری ندارد).

همچنین خط اعتبار منبع را بازنویسی می‌کند: «اختصاصی از تیم طوفان 🌪 TOFAN CHANNEL» → «اختصاصی از تیم {BRAND_CREDIT}» با `edit_message`؛ اگر `BRAND_CREDIT` خالی باشد خط حذف می‌شود. اعتبار انگلیسی درون‌خطی («BTC 4h analysis by eman from TOFAN TEAM») هم حذف و با اعتبار برند جایگزین می‌شود؛ اگر متن با خط تبلیغ برند تمام شود، اعتبار بالای آن درج می‌شود.

- `SCRUB_LIMIT` — تعداد پیام آخر برای اسکن (پیش‌فرض ۳۰۰؛ برای پوشش چند هفته `2000` بدهید)
- `SCRUB_CHANNEL` — پیش‌فرض `@mr_vpn_here` (برای کانال تریدر `@mr_trader_here`)
- `BRAND_CREDIT` — نام فارسی برند برای بازنویسی اعتبار (مثلاً `آقای تریدر`)
- `SCRUB_DELETE_IDS` — فهرست id صریح برای حذف، علاوه بر امضاها (برای کمپین‌هایی که امضا ندارند؛ اول با `preview_messages.py` متن‌شان را ببینید)
- `APPLY` — پیش‌فرض `0` (dry-run)؛ برای حذف/ویرایش `APPLY=1`
- جدول `content_posts` را **دست نزنید**؛ رکوردهای published همان dedup کالکتور هستند و حذفشان باعث بازانتشار همان پیام‌های منبع می‌شود.

ابزارهای همراه:

- `deploy/ops/preview_messages.py` — فقط-خواندنی؛ با `PREVIEW_IDS=…` متن کامل چند پیام یا با `PREVIEW_GREP='طوفان|TOFAN|توبیت'` همهٔ پیام‌های ۲۰۰۰ پیام آخر که با regex می‌خوانند را نشان می‌دهد (برای تصمیم حذف/ویرایش قبل از `APPLY=1`).
- `deploy/ops/edit_message.py` — ویرایش متن یک پیام با `EDIT_ID` و `EDIT_TEXT_B64` (base64 برای عبور امن از پوسته)؛ برای اصلاح موردی پس از اسکراب.
- `deploy/ops/repair_config_headers.py` — برمی‌گرداندن هدر «✅ اختصاصی کانال 🔱» روی پست‌های کانفیگی که با باگ ریبرندِ نسخهٔ اول خراب شده بودند (`REPAIR_IDS` = id پیام‌های **کانال**، نه پیام منبع).
- `deploy/ops/botfather_token.py` — پیدا کردن توکن یک بات از چت BotFather (سشن MTProto)، با `BOFA_TARGET_NAME`؛ توکن چاپ نمی‌شود و فقط در `/tmp/botfather_token.json` داخل کانتینر نوشته می‌شود (بعد از استفاده پاک کنید).
- `deploy/ops/bot_identity.py` — نام نمایشی/یوزرنیم تلگرامی یک بات (`BOT_USERNAME`) برای تأیید اینکه توکن به بات درست تعلق دارد.
- `deploy/ops/botfather_setname.py` — تغییر نام نمایشی بات از طریق BotFather (`BOT_USERNAME`, `NEW_BOT_NAME`؛ با `BOFA_COMMAND=/setusername` برای یوزرنیم).
- `deploy/ops/username_available.py` — چک آزاد/گرفته‌بودن یوزرنیم‌ها (`CHECK_USERNAMES=a,b`).

نمونهٔ اجرای واقعی (۲۰۲۶-۱۱-۲۵، `@mr_vpn_here`): ۴۰ پیام (۲۷+۱۲+۱) حذف شد و اسکن بعدی صفر مورد برگرداند. نمونهٔ کانال تریدر (همان روز: ۱۳ حذف + ۱۳ ریبرند، اسکن دوم صفر):

```bash
# روی سرور، از /opt/sadbot
cd /opt/sadbot && docker exec -i -e PYTHONPATH=/app \
  -e SCRUB_CHANNEL=@mr_trader_here -e SCRUB_LIMIT=2000 \
  -e BRAND_CREDIT='آقای تریدر' -e APPLY=0 \
  -e SCRUB_DELETE_IDS=2510,2511,2832,2833,3169,3179,3948,4022,4050,4158,4177,4329,4331 \
  sadbot-tgsidecar python3 - < deploy/ops/scrub_promo_posts.py
```

### نکات ایمنی

- backend و db هیچ پورت میزبان ندارند؛ فقط از طریق nginx فرانت در دسترس‌اند.
- رمز عبور SSH را در اسکریپت‌ها هاردکد نکنید؛ از sshpass موقت یا کلید استفاده کنید (کلید نصب‌شده موجود، اما احراز با publickey توسط این سرور رد می‌شود — مسیر رمز پایدار است).
- به nginx/Mailu سرور دست نزنید؛ تغییر مسیر دامنه باید با شناسایی config موجود و با احتیاط انجام شود.

## ۲. دیپلوی محلی (توسعه)

```bash
# دیتابیس (Docker یا brew)
docker compose up -d          # یا: brew services start postgresql@16 && createdb sadbot

cd backend
cp .env.example .env          # DATABASE_URL، JWT_SECRET، TOKEN_ENCRYPTION_KEY
migrate -path migrations -database "$DATABASE_URL" up
go run ./cmd/sadbot           # :8080

cd frontend
npm install && npm run dev    # :5173 — proxy /api → :8080
```

تست‌ها:

```bash
# همه با هم (همان گیت قبل از دیپلوی):
bash deploy/preflight.sh

# یا جداگانه:
cd backend
go test ./...                 # unit + flow dating (نیازمند DATABASE_URL برای flow)
go vet ./...
cd ../frontend
npm test                      # vitest (utils + صفحهٔ ورود)
npx tsc -b
npm run lint
```

## ۳. ساختار فایل‌های داکر

| فایل | نقش |
|---|---|
| `docker-compose.prod.yml` | استک production (db + backend + frontend) |
| `backend/Dockerfile` | multi-stage: `golang:1.27-alpine` build → `alpine:3.20` runtime |
| `backend/deploy/entrypoint.sh` | انتظار db → migrate → اجرای sadbot |
| `backend/cmd/migrate/` | کلاینت مایگریشن با درایور postgres (جایگزین CLI رسمی که درایور ندارد) |
| `frontend/Dockerfile` | `node:22-alpine` build → `nginx:1.27-alpine` |
| `frontend/deploy/nginx.conf` | SPA + proxy `/api/` به `backend:8080` (با resolver دینامیک برای مقاومت به ری‌استارت) |
| `deploy/server.env.sh` | تولید `.env` با اسرار رندوم روی سرور |
| `deploy/deploy.sh` | build + up + health روی سرور |

> نکته: در `Dockerfile` بک‌اند، `golang:1.27-alpine` الزامی است چون `go.mod` نسخهٔ go 1.27.1 را می‌خواهد.

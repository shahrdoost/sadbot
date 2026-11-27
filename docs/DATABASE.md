# اسکیمای دیتابیس

> PostgreSQL 16 — مایگریشن‌ها: `backend/migrations/0001_init` تا `0018_payment_kinds`
> قواعد کلی:
> - پول: `BIGINT` (هرگز float)؛ نمایش تومان در UI (÷۱۰).
> - هر سطر bot-scoped دارای `bot_id UUID` با FK به `bots` (`ON DELETE CASCADE`).
> - شناسه‌های موجودیت‌های پلتفرم `UUID`؛ سطرهای پر ترافیک `bigserial`.

## نقشهٔ جدول‌ها

```
admins ──< admin_bot_access >── bots ──< bot_configs (1:1)
                │                 ├──< bot_end_users ──< bot_user_events
                │                 ├──< payments ──< subscriptions
                │                 │
                │                 ├──< dating_profiles / dating_search_requests
                │                 │   dating_msg_refs / dating_pending_rates
                │                 │   dating_block_pairs / dating_likes
                │                 │
                │                 ├──< bombland_players / bombland_referrals
                │                 ├──< duel_players / duel_withdrawals / duel_pools
                │                 ├──< favaani_users / favaani_challenges / favaani_referrals
                │                 ├──< shlinks_users / shlinks_links / shlinks_clicks / shlinks_withdrawals
                │                 ├──< whoseeme_users / whoseeme_links / whoseeme_clicks
                │                 │   whoseeme_tasks / whoseeme_withdrawals
                │                 ├──< faal_users / faal_fortunes
                │                 ├──< anonychat_users / anonychat_reports
                │                 └──< tapearn_users / tapearn_taps

telegram_accounts (MTProto)
content_posts (content ledger)
support_tickets ──< support_ticket_messages
outbound_retries (cross-platform retry queue)
audit_logs
```

## پلتفرم

### `admins`
| فیلد | نوع | توضیح |
|---|---|---|
| id | uuid PK | |
| email | citext UNIQUE | |
| password_hash | text | bcrypt |
| display_name | text | |
| role | `superadmin` \| `admin` | |
| status | `active` \| `disabled` | |

### `admin_bot_access`
`admin_id + bot_id` UNIQUE — `permissions: text[]` (`bot:read`, `bot:users`, `bot:config`, `bot:finance`, `bot:runtime`)

### `support_tickets` / `support_ticket_messages`
تیکت پشتیبانی: `support_tickets` پیام آغازین + `status` (`open`|`answered`|`closed`) + `admin_reply` (آخرین پاسخ، برای سازگاری)؛ `support_ticket_messages` کل گفتگو (`sender` = `user`|`admin`، `body`، `created_at`). بستن تیکت با `status=closed`.

### `audit_logs`
`action`, `target_type`, `target_id`, `details jsonb`, `ip`

### `telegram_accounts`
`admin_id`, `label`, `tg_user_id`, `phone`, `sidecar_account_id`

## بات‌ها

### `bots`
| فیلد | توضیح |
|---|---|
| name | نام نمایشی |
| telegram_username | مثل `@mybot` |
| token_encrypted | bytea — AES-GCM |
| kat_token_encrypted / kat_username | توکن و نام کاربری قلوهٔ کت (cr0.ir) — اختیاری؛ خالی = فقط تلگرام |
| template_key | `welcome_menu` \| `dating` \| `content` \| `bombland` \| `duel` \| `favaani` \| `shlinks` \| `whoseeme` \| `faal` \| `anonychat` \| `tapearn` \| `coach` |
| status | `stopped` \| `starting` \| `running` \| `error` |

### `bot_configs` (۱:۱)
`texts`, `menus`, `feature_flags`, `prices` (JSONB) + `version` (optimistic lock)

## کاربران هر بات

### `bot_end_users`
`(bot_id, platform, telegram_id)` UNIQUE (migration 0013 — شماره‌ها بین پلتفرم‌ها ممکن است برخورد کنند) — `platform text` (`telegram`|`kat`)، `state jsonb` (scene/step/data), `is_blocked`, `first_seen_at`, `last_seen_at`

### `bot_user_events`
`kind`: `inbound_message` | `outbound_message` | `callback` | `command` | `user_start` | `state_change`
ریتنشن: پیام‌ها ۹۰ روز، بقیه ۳۶۵ روز

## مالی

### `payments`
`user_id`, `amount_rials BIGINT`, `kind` (`manual`|`coin_package`|`subscription`|`coach_plan`|`coach_revisions`), `gateway` (`manual`|`catroom.ir`), `status` (`pending`|`verified`|`failed`|`refunded`)

### `subscriptions`
`plan`, `status` (`active`|`cancelled`|`expired`), `amount_rials`, `started_at`, `expires_at`

## تمپلیت دوستیابی

### `dating_profiles` — PK مرکب `(bot_id, user_id)`
`name`, `gender`, `age`, `province`, `city`, `interests text[]`, `status`, `partner_user_id`, `rating`, `coins`, `photo_file_id`, `is_ghost`, `streak_count`, `blocked_at`, `platform` (`telegram`|`kat` — آدرس چت برای relay بین‌پلتفرمی)

### `dating_search_requests`
`(bot_id, user_id)` UNIQUE — `filters jsonb`, `created_at`

### `dating_msg_refs`
`(bot_id, viewer_user_id, viewer_msg_id)` → `partner_user_id, partner_msg_id`

### `dating_pending_rates`
امتیاز عقب‌افتاده — PK `(bot_id, user_id)`

### `dating_block_pairs`
بلاک دوطرفهٔ ۳۰ روزه

### `dating_likes`
`kind` (`like`|`super`|`pass`), `notified_at` — زمان ارسال اعلان «یکی شمارو لایک کرد» برای گیرنده (migration 0019)؛ ردیف‌های `notified_at IS NULL` لایک‌های اعلان‌نشده‌اند و در اعلان بعدی جمع می‌شوند.

### `outbound_retries` — صف ماندگار ارسال بین‌پلتفرمی (migration 0016)
`kind` (`text`\|`photo`\|`match`), `platform`, `chat_id`, `target` (متن، یا file_id مبدأ برای عکس), `source_platform`, `attempts` (سقف ۵), `next_at`, `last_error`. ایندکس جزئی `WHERE attempts < 5` روی `next_at`. ردیف در موفقیت (و در رسیدن به سقف) حذف می‌شود.

## بازی‌ها (migration 0011 + 0012)

### `bombland_players` — کارخانه بومبلند
| فیلد | توضیح |
|---|---|
| bombs | تعداد بمب‌ها |
| money | پول (سکه) |
| auto_lvl | سطح تولید خودکار |
| last_auto | آخرین تولید خودکار |
| invited_by | کاربر دعوت‌کننده |

### `bombland_referrals`
`(bot_id, inviter_id, invited_id)`

### `duel_players` — سنگ‌کاغذ‌قیچی
| فیلد | توضیح |
|---|---|
| score | امتیاز (پیش‌فرض ۱۰۰۰) |
| energy | انرژی (پیش‌فرض ۱۰) |
| black_opal | اپال مشکی |
| candy / chocolate / soda | آیتم‌های جایزه |
| total_spent_toman / total_withdrawn_toman | آمار مالی |
| is_bot | بازیکن ربات (برای مچ سریع) |

### `duel_withdrawals`
`amount_mg numeric(12,4)`, `amount_toman bigint`, `kind` (`cash`|`physical`), `status` (`pending`|`approved`|`rejected`|`paid`)

### `duel_pools`
`total_toman`, `total_distributed` — استخر جایزه

### `favaani_users` — بازی فراوانی
`day`, `score`, `streak`, `total_spent`, `referral_code`, `referred_by`

### `favaani_challenges`
`day`, `amount`, `spend_log` — چالش‌های روزانه

### `favaani_referrals`
`(bot_id, inviter_id, invited_id)`

### `shlinks_users` — لینک‌ساز
`balance numeric(14,2)`, `total_earned`, `total_withdrawn`

### `shlinks_links`
`short_code`, `target_url`, `total_clicks`, `valid_clicks`, `total_earned`

### `shlinks_clicks`
`ip`, `user_agent`, `valid` — کلیک‌های هر لینک

### `shlinks_withdrawals`
`amount`, `status` (`pending`|`approved`|`rejected`|`paid`)

### `whoseeme_users` — کی منو دیده
`balance`, `total_earned`, `referral_code`

### `whoseeme_links`
`token`, `target_url`, `title`, `total_clicks`, `unique_clicks`

### `whoseeme_clicks`
`ip`, `user_agent`, `referrer` — بازدیدکنندگان

### `whoseeme_tasks`
`type`, `reward`, `completed_at` — وظایف (دعوت، اشتراک‌گذاری و...)

### `whoseeme_withdrawals`
`amount`, `status`

### `faal_users` — فال روزانه
`total_fortunes`, `last_fortune_date`

### `faal_fortunes`
`day`, `type` (`daily`|`love`|`money`|`health`), `text` — فال‌های گرفته‌شده

### `anonychat_users` — چت ناشناس
`gender`, `age`, `status` (`idle`|`searching`|`chatting`), `partner_user_id`, `report_count`

### `anonychat_reports`
`reporter_id`, `reported_id`, `reason` — گزارش‌ها

### `tapearn_users` — تپ‌کلیک
`money`, `energy`, `max_energy`, `tap_power`, `last_recharge`

### `tapearn_taps`
`earned`, `energy_used` — لاگ تپ‌ها

## مایگریشن‌ها

| # | عنوان | اضافه‌شده |
|---|---|---|
| 0001 | init | admins, bots, bot_configs, bot_end_users, bot_user_events, payments, subscriptions, audit_logs |
| 0002 | telegram_accounts | جدول اکانت‌های MTProto |
| 0003 | dating_economy | سکه، پکیج، اشتراک یکتا |
| 0004 | dating_browse | آواتار، dating_likes |
| 0005 | dating_phase3 | گوست، نوتیفیکیشن، confessions، support_tickets |
| 0006 | discount_broadcast | discount_codes، broadcast_runs |
| 0007 | growth | streak، boost، ویرایش پروفایل |
| 0008 | admin_ops | blocked_at، blocked_reason |
| 0009 | broadcast_media | photo، footer |
| 0010 | content | content_posts (ledger) |
| 0011 | game_templates | bombland_players، bombland_referrals، duel_players، duel_withdrawals، duel_pools |
| 0012 | more_bots | favaani_*، shlinks_*، whoseeme_*، faal_*، anonychat_*، tapearn_* |
| 0013 | kat_platform | پلتفرم کت (cr0.ir): `bots.kat_token_encrypted/kat_username`، `platform` روی `bot_end_users` و `dating_profiles`، UNIQUE سه‌تایی هویت |
| 0014 | dating_deactivated | `dating_profiles.deactivated_at` — حذف نرم (۳ سکه)؛ کاربر غیرفعال از دکهٔ مرور/مچ حذف میشود (auto-applied at boot) |
| 0015 | ticket_thread | `support_ticket_messages` — گفتگوی تیکت پشتیبانی (هر نوبت کاربر/ادمین)؛ پاسخ‌های قدیمی به رشته backfill می‌شوند |
| 0016 | outbound_retries | صف ماندگار ارسال بین‌پلتفرمی: `kind` (`text`\|`photo`\|`match`)، `platform`/`chat_id`، `target` (متن یا file_id مبدأ)، `source_platform`، `attempts`/`next_at` — ری‌استارت صف را پاک نمی‌کند |
| 0017 | coach | افزودن `coach` به CHECK قالب‌ها؛ پروفایل و برنامهٔ تمرینی در `bot_end_users.state` نگه‌داری می‌شود (بدون جدول جدید) |
| 0018 | payment_kinds | افزودن `coach_plan` و `coach_revisions` به CHECK ستون `payments.kind` (بدون این، خرید برنامه/بستهٔ اصلاح با خطای 23514 شکست می‌خورد) |
| 0019 | like_notify | `dating_likes.notified_at` + ایندکس جزئی اعلان‌های در انتظار — اعلان بی‌نام «یکی شمارو لایک کرد» و دکمهٔ چت ۳ سکه‌ای با لایک‌کننده |

## الگوهای اتمیک

**مچینگ** (dating):
```sql
SELECT ... FROM dating_profiles WHERE status='searching' FOR UPDATE SKIP LOCKED;
UPDATE dating_profiles SET status='chatting', partner_user_id=$p
  WHERE bot_id=$b AND user_id=$u AND status='searching';  -- CAS
DELETE FROM dating_search_requests WHERE user_id IN ($a,$b);
COMMIT;
```

**پرداخت** (payment):
```sql
UPDATE payments SET status='verified' WHERE id=$1 AND status='pending';  -- CAS
-- سپس GameCreditor.AddCoins
```

**تپ‌کلیک**:
```sql
UPDATE tapearn_users SET energy=energy-1, money=money+$earned
  WHERE bot_id=$1 AND user_id=$2 AND energy>0;  -- CAS
```

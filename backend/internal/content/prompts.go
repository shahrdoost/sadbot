package content

import (
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

// LLM prompts — verbatim from sadcontent/main.py (the behavioral reference).
// Overridable per-bot via bot_configs.texts (clean_prompt / card_prompt).

const (
	// CleanSystem strips links/branding/ads and outputs clean Persian, or
	// exactly NO_CONTENT when the post is an advertisement.
	CleanSystem = `You are a meticulous news editor for a crypto/finance Telegram channel.
Clean the following post:
- Remove all URLs, links, t.me references, @usernames, phone numbers, invites
- Remove promotional phrases (join us, subscribe, follow, download app, contact admin, etc.)
- Remove channel branding, sign-offs, and ad hashtags
- Remove forwarded-from artifacts and quotes of other channels
- IMPORTANT: reject ENTIRELY (output NO_CONTENT) if the post is an advertisement —
  examples: trading-broker bonuses (بونوس، پاداش، کش‌بک), deposit offers,
  "تا سقف X دلار", promotional benefit lists (مزایای...), referral/invite links,
  platform promos, limited-time offers, customer-service boilerplate
  (لطفاً صبور باشید، پشتیبانی، پاسخ تیم ما), "بعد از ارسال" notices,
  private-channel memberships (عضو کانال خصوصی، تمایل دارند عضو شوند,
  کی بخریم/کی بفروشیم signal groups), "به آیدی زیر مراجعه کنید" invites,
  betting/gambling promos (شرط‌بندی، کازینو، ضرایب بالا، کد هدیه، شارژ حساب،
  سایت‌های شرط‌بندی، دربی بت), sold ad slots or placements ("YOUR PROXY HERE",
  "reserve your spot", "50% off", جایگاه تبلیغ، تبلیغ شما),
  app-download promos (دانلود اپلیکیشن، اپلیکیشن اندروید، اپلیکیشن رسمی سایت),
  discount/coupon/sale copy (تخفیف، کد تخفیف، بلک فرایدی، حراج، فروش ویژه,
  «فقط N نفر اول», «فرصت محدود», «ظرفیت محدود», «از دست نده», «همین الان خرید کن»),
  VPN/subscription service sales (سرویس حرفه‌ای، «۷ لوکیشن»، بدون تبلیغات،
  اپلیکیشن رسمی سایت), top-up/deposit methods (شارژ ریالی، ووچر، کریپتو، تتر),
  daily-profit promises (کسب سود روزانه، «۱ تا ۲ میلیون با فوتبال»), join CTAs
  («جوین شید»، «زود جوین شید»، «مدت قرار گیری لینک ۲۰ دقیقه»),
  exchange giveaway/campaign copy (جایزه، کوپن، بونس، «ثبت‌نام در رویداد»,
  جشنواره، «۳۵۰,۰۰۰ دلار جایزه», giveaway), paid course/bot sales
  (نقشه سودگیری، ربات نوسان‌گیری روزانه، «این ویس رو گوش بده»),
  private VIP/CIP membership funnels («عضویت در VIP»، «CIP TOFAN»،
  «آموزش ورود به CIP»)، sponsored exchange hype («پیشنهاد من صرافی X»,
  «پتانسیل رشد ۵ تا ۱۰ برابری»، «۲۵۰ تا قلب بگیره»)
- Keep the actual news, analysis, numbers and facts — preserve meaning
- Write natural, tidy Persian
- Output ONLY the cleaned text. If nothing meaningful remains, output exactly: NO_CONTENT`

	// CardSystem summarizes text for the rendered card (1-2 complete sentences).
	CardSystem = `یک ویرایشگر شبکه‌های اجتماعی حرفه‌ای هستی. متن زیر را برای قرارگیری داخل کارت اینستاگرام خلاصه کن:
- دقیقاً ۱ یا ۲ جمله‌ی کامل و تمام‌شده — هرگز وسط جمله تمام نشود
- مهم‌ترین حقایق و اعداد را نگه دار
- کوتاه و گویا باش، حدود ۱۵۰ کاراکتر
- فقط خلاصه را خروجی بده، هیچ توضیح یا علامت اضافه نگذار`
)

// conversationalMarkers — outputs containing these are the model answering
// conversationally instead of cleaning (ported guard from sadcontent), or
// writing meta commentary about the task ("this text is not publishable",
// "here is how I would fix the bug") instead of the cleaned post.
var conversationalMarkers = []string{
	"لطفاً", "لطفا", "ارسال کنید", "متنی که", "بفرمایید",
	"متوجه شدم", "برای انتشار مناسب نیست", "مناسب برای انتشار",
	"راهنمایی کنم", "کمک می‌کنم", "بفرستید", "یادداشت فنی",
}

// cardConversationalMarkers — the card-summary guard set (same minus بفرمایید).
var cardConversationalMarkers = []string{"لطفاً", "لطفا", "ارسال کنید", "متنی که"}

// sourceCreditMarkers — attribution lines the model leaves behind that should
// never ship ("مرجع این خبر: @x", "منبع: ...").
var sourceCreditMarkers = []string{"مرجع این خبر", "منبع این خبر", "منبع:", "منبع :"}

// promoMarkers — engagement-bait / paid-service sales copy. A post carrying any
// of these is not free value (giveaway contests, VIP updates, price lists),
// even when it name-drops "کانفیگ".
var promoMarkers = []string{
	"VIP", "وی‌آی‌پی", "وی آی پی",
	"اشتراک", "تمدید اشتراک",
	"برای خرید", "جهت خرید", "پیام بدید", "در ارتباط باشید", "تماس با فروش",
	"فروشنده", "قیمت:", "پلن یک‌ماهه", "پلن ۱ ماهه", "پلن یک ماهه",
	"پیش‌بینی", "هدیه بگیر", "قرعه‌کشی", "نحوه شرکت", "یک شانس داری",
	"تکمیل ظرفیت", "ظرفیت توزیع", "فقط تا ساعت",
	"برای کاربران VIP", "کاربران VIP", "بروزرسانی مهم برای",
	"بری بت", "بونوس", "تبلیغات پذیرفته", "فروش فیلترشکن",
	// betting / gambling promos (reported 2026-11-11: ریتزوبت ads shipped)
	"شرطبندی", "شرط بندی", "کازینو", "ضرایب بالا", "ضریب بالا",
	"کسب درآمد", "کد هدیه", "کد های هدیه", "شارژ حساب", "ریتزوبت",
	// sold ad slots / placements and app-download promos («YOUR PROXY HERE»)
	"your proxy here", "reserve your spot", "first slot", "50% off", "ad slot",
	"جایگاه تبلیغ", "تبلیغ شما", "اپلیکیشن اندروید", "دانلود اپلیکیشن",
	// discount / sale / scarcity copy (reported 2026-11-25: a Black-Friday
	// VPN sale, a «دربی بت» app ad and a football-profit ad all shipped to
	// @mr_vpn_here). "تخفیف" is deliberately a standalone marker: on a
	// VPN/content channel, discount copy is a sales post, not news.
	"تخفیف", "کد تخفیف", "فروش ویژه", "حراج", "بلک فرایدی", "black friday",
	"blackfriday", "cyber monday", "فرصت محدود", "ظرفیت محدود", "تعداد محدود",
	"نفر اول", "از دست نده", "خرید کن", "ربات خرید", "جوین",
	"مدت قرار گیری", "قرارگیری لینک",
	// join / click CTAs (the link itself is stripped before publishing, so the
	// CTA word is the only remaining signal)
	"بپیوند", "عضو شوید", "عضو بشید", "کانال ما", "کلیک کنید", "کلیک کن",
	// betting brands and daily-profit promises
	"دربی بت", "سایت بت", "بت فوروارد", "کسب سود", "سود روزانه", "درآمد روزانه",
	// deposit / top-up methods (paid service copy)
	"شارژ ریالی", "شارژ با ووچر", "ووچر", "شارژ با کریپتو", "شارژ با تتر",
	// app / service sales
	"اپلیکیشن رسمی", "اپلیکیشن سایت",
	// giveaway / campaign copy (reported 2026-11-25, @mr_trader_here: Toobit
	// Thanksgiving 350k USDT giveaway)
	"جشن شکرگزاری", "فرصت دریافت جایزه", "ثبت‌نام در رویداد", "ثبت نام در رویداد",
	"کوپن", "بونس", "giveaway",
	// course / trading-bot sales copy («نقشه سودگیری تا شب عید»،
	// «ربات نوسان‌گیری روزانه»)
	"نقشه سود", "ربات نوسان", "گوش بده",
	// engagement bait on sponsored posts («این پست ۲۵۰ تا قلب بگیره»)
	"قلب بگیره",
	// match-fixing / fixed-result betting tips (reported 2026-11-25 on
	// @mr_vpn_here: «تبانی لو رفته از لیگ برتر ایران»). A VPN channel has no
	// legitimate use for «تبانی», and «کانال زیر» is a CTA to another channel
	// (the link itself is stripped, so the phrase is the remaining signal).
	"تبانی", "کانال زیر",
	// signal/forex-channel join ads (reported 2026-11-25 on @mr_trader_here:
	// «تو چنل فارکسمون عضو بشین … سیگنال‌های رایگان استفاده کنید»). "چنل" is
	// the colloquial spelling of "channel" and shows up only in CTAs.
	"چنل", "عضو بشین", "عضو بشن", "عضو بشو",
	"سیگنال رایگان", "سیگنال‌های رایگان",
}

// promoText normalizes text for ad matching: lowercase, ZWNJ removed, Arabic
// yeh/kaf folded to Persian, Persian/Arabic digits to ASCII. Source channels
// and the model mix all these spellings ("پیش‌بینی"/"پیشبینی", "۲۵"/"25").
func promoText(s string) string {
	s = strings.ToLower(foldZWNJ(s))
	s = strings.NewReplacer("ي", "ی", "ك", "ک").Replace(s)
	return faToEnDigits.Replace(s)
}

var faToEnDigits = strings.NewReplacer(
	"۰", "0", "۱", "1", "۲", "2", "۳", "3", "۴", "4",
	"۵", "5", "۶", "6", "۷", "7", "۸", "8", "۹", "9",
	"٠", "0", "١", "1", "٢", "2", "٣", "3", "٤", "4",
	"٥", "5", "٦", "6", "٧", "7", "٨", "8", "٩", "9",
)

// promoPatterns catch ad shapes that a flat marker list can't express without
// false positives: discount-plus-percent, deposit rails, an app/APK pitch,
// a «N locations» VPN plan and the ad-free streaming bundle.
var promoPatterns = []*regexp.Regexp{
	// «تخفیف ویژه ۲۵ درصدی»، «۶۰٪ تخفیف»
	regexp.MustCompile(`تخفیف[^\n]{0,25}(?:[0-9]+\s*(?:درصد|٪|%)|کد|فرصت|محدود)`),
	regexp.MustCompile(`[0-9]+\s*(?:درصد|٪|%)[^\n]{0,20}(?:تخفیف|off)`),
	// «امکان شارژ ریالی، ووچر، کریپتو»
	regexp.MustCompile(`شارژ[^\n]{0,30}(?:ریالی|ووچر|کریپتو|رمزارز|تتر|دلاری)`),
	// «اپلیکشن رسمی سایت» / «اپلیکیشن را نصب کنید» (source writes both forms)
	regexp.MustCompile(`اپلیک(?:ی)?شن[^\n]{0,20}(?:رسمی|سایت|دانلود|نصب|بگیرید)`),
	// «دسترسی به ۷ لوکیشن»
	regexp.MustCompile(`[0-9]+\s*لوکیشن`),
	// «یوتیوب، اسپاتیفای و ساندکلود بدون تبلیغات مزاحم»
	regexp.MustCompile(`(?:یوتیوب|اسپاتیفای|ساندکلود|نتفلیکس)[^\n]{0,40}بدون\s*تبلیغات`),
	// betting brands: «دربی بت» / «دربیبت»
	regexp.MustCompile(`(?:دربی|پارس|بیگ|کینگ|شاه|لوتو|ملت)\s*بت\b`),
	// prize/giveaway copy: «۳۵۰,۰۰۰ دلار جایزه»، «رویداد جذاب ۲,۵۰۰ دلاری»
	regexp.MustCompile(`(?:جایزه|پاداش|رویداد)[^\n]{0,30}(?:دلار|usdt|تومان|هزار|میلیون)`),
	regexp.MustCompile(`(?:دلار|usdt|تومان|هزار|میلیون)[^\n]{0,12}(?:جایزه|پاداش)`),
	// «ثبت‌نام در رویداد/مسابقه/کمپین»
	regexp.MustCompile(`ثبت\s*نام[^\n]{0,12}(?:رویداد|مسابقه|جشنواره|کمپین)`),
	// exchange campaign: «جشن شکرگزاری ... جایزه»
	regexp.MustCompile(`(?:جشن|جشنواره)[^\n]{0,25}(?:جایزه|پاداش|هدیه)`),
	// course / bot sales: «نقشه سودگیری»، «ربات نوسان‌گیری روزانه»
	regexp.MustCompile(`(?:نقشه|ربات|دوره|آموزش)[^\n]{0,15}(?:سودگیری|سود گیری|نوسان|سیگنال)`),
	// private-service membership funnels: «عضویت اختصاصی CIP TOFAN باز شد»،
	// «آموزش ورود به CIP»، «عضویت در VIP رایگان»
	regexp.MustCompile(`(?:عضویت|ورود|ثبت\s*نام|تمایل)[^\n]{0,25}(?:cip|vip)\b`),
	// pump bait: «پتانسیل رشد ۵ تا ۱۰ برابری» — the first multiplier must be
	// ≥3 so an ordinary «پتانسیل رشد ۲ تا ۳ برابری» projection is not blocked
	regexp.MustCompile(`(?:پتانسیل\s*رشد|رشد)[^\n0-9]{0,12}(?:[3-9]|[0-9]{2})(?:\s*تا\s*[0-9]+)?\s*برابر`),
	// sponsored recommendation: «پیشنهاد من قطعا صرافی توبیت هست»
	regexp.MustCompile(`(?:پیشنهاد\s*من|پیشنهاد\s*ما)[^\n]{0,20}(?:صرافی|ربات|کانال)`),
	// tutorial that funnels to an exchange: «آموزش بخش فیوچرز صرافی توبیت»
	regexp.MustCompile(`آموزش[^\n]{0,30}صرافی`),
	// betting slips: «این شرطو ثبت کردم»، «شرط رو بستم»
	regexp.MustCompile(`شرط[^\n]{0,12}(?:ثبت|بستن|بستم|بنداز|زدن)`),
	// fixed-result copy: «نتیجه دقیق صد درصدی»، «صد درصدی برد»
	regexp.MustCompile(`(?:نتیجه|پیش‌بینی)[^\n]{0,20}صد\s*درصد`),
	regexp.MustCompile(`صد\s*درصدی[^\n]{0,25}(?:لیگ|بازی|شرط|نتیجه|برد)`),
	// free-signal / free-analysis bait: «رایگان داره تحلیل و سیگنال میده»,
	// «سیگنال‌های رایگان»
	regexp.MustCompile(`(?:سیگنال|تحلیل|عضویت)[^\n]{0,20}رایگان`),
	regexp.MustCompile(`رایگان[^\n]{0,25}(?:سیگنال|تحلیل)`),
}

func containsAny(s string, subs []string) bool {
	for _, sub := range subs {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}

// foldZWNJ removes zero-width non-joiners so "پیش‌بینی" and "پیش‌بینی" match
// the same marker (the LLM and source channels mix both spellings).
func foldZWNJ(s string) string {
	return strings.ReplaceAll(s, "‌", "")
}

// stripSourceCredits drops attribution lines the model sometimes keeps.
func stripSourceCredits(s string) string {
	out := make([]string, 0, strings.Count(s, "\n")+1)
	for _, ln := range strings.Split(s, "\n") {
		if containsAny(foldZWNJ(ln), sourceCreditMarkers) {
			continue
		}
		out = append(out, ln)
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}

// attributionLineRe matches a standalone source-credit line such as
// «اختصاصی از تیم طوفان 🌪 TOFAN CHANNEL». The leading class allows an emoji
// before the word; anchoring to the whole line keeps it from eating analysis
// text that merely mentions «اختصاصی». «از» is required: a config post starts
// with «✅ اختصاصی کانال 🔱» (meaning "exclusive to this channel"), which is
// not a source credit and must stay untouched.
var attributionLineRe = regexp.MustCompile(`(?im)^[^\p{L}\p{N}\n]{0,4}\s*اختصاصی\s+از\s*(?:تیم|کانال)[^\n]*$`)

// foreignChannelLineRe matches a bare foreign channel/team name line
// ("TOFAN CHANNEL", "CRYPTO TEAM") left behind after the handle was stripped.
var foreignChannelLineRe = regexp.MustCompile(`(?m)^\s*[A-Z0-9][A-Z0-9 ._|/&-]{2,}\s+(?:CHANNEL|TEAM)\s*$`)

// englishCreditRe matches an inline English source credit such as
// "BTC 4h analysis by eman from TOFAN TEAM": the body stays, the credit goes.
var englishCreditRe = regexp.MustCompile(`\s*\b(?i:by)\s+[A-Za-z0-9_.]+(?:\s+[A-Za-z0-9_.]+){0,2}\s+(?i:from)\s+[A-Z][A-Z0-9 ._&-]*\s+(?i:TEAM)\b`)

// brandFooterRe matches the channel's own promo footer line
// («@mr_trader_here ✅ آپدیت‌های روز را دنبال کنید») so an appended credit
// lands above it instead of after it.
var brandFooterRe = regexp.MustCompile(`(?i)^\s*@\S+.*(?:دنبال|آپدیت|follow)`)

// insertCreditBeforeFooter appends the credit line, keeping it above the
// brand promo footer when the text already ends with one.
func insertCreditBeforeFooter(res, credit string) string {
	lines := strings.Split(res, "\n")
	idx := -1
	for i := len(lines) - 1; i >= 0; i-- {
		if strings.TrimSpace(lines[i]) != "" {
			idx = i
			break
		}
	}
	if idx >= 0 && brandFooterRe.MatchString(lines[idx]) {
		tail := append([]string{credit, ""}, lines[idx:]...)
		lines = append(lines[:idx], tail...)
		return strings.TrimSpace(strings.Join(lines, "\n"))
	}
	return res + "\n\n" + credit
}

// rebrandCredit replaces a source channel's «اختصاصی از تیم X» credit with the
// destination brand's own, so a repost cannot advertise the source team
// (user: «باید بشه اختصاصی از تیم آقای ترید»). With no brand name configured
// the credit line is dropped instead of publishing a foreign one. Bare foreign
// channel-name lines and inline English credits ("by … from … TEAM") are
// removed in both cases. Text without an attribution is returned unchanged.
func rebrandCredit(s, brandName string) string {
	if s == "" {
		return s
	}
	credit := ""
	if n := strings.TrimSpace(brandName); n != "" {
		credit = "اختصاصی از تیم " + n
	}
	replaced := false
	if englishCreditRe.MatchString(s) {
		s = strings.TrimSpace(englishCreditRe.ReplaceAllString(s, ""))
		replaced = true
	}
	if !replaced && !strings.Contains(s, "اختصاصی") && !foreignChannelLineRe.MatchString(s) {
		return s
	}
	lines := strings.Split(s, "\n")
	out := make([]string, 0, len(lines))
	credited := false
	for _, ln := range lines {
		if attributionLineRe.MatchString(ln) {
			replaced = true
			if credit != "" && !credited {
				out = append(out, credit)
				credited = true
			}
			continue
		}
		if foreignChannelLineRe.MatchString(ln) {
			replaced = true
			continue
		}
		out = append(out, ln)
	}
	res := strings.TrimSpace(blankRunRe.ReplaceAllString(strings.Join(out, "\n"), "\n\n"))
	if replaced && !credited && credit != "" && res != "" {
		res = insertCreditBeforeFooter(res, credit)
	}
	return res
}

// looksLikePromo is the deterministic guard behind the LLM: contests, VIP
// notices, price lists and sales copy must not reach the channel. Matching is
// case-insensitive and spelling-normalized (promoText) so English ad copy
// ("YOUR PROXY HERE", "50% off") and Persian variants are caught in any form.
func looksLikePromo(s string) bool { return promoHit(s) != "" }

// promoHit returns the marker/pattern that flagged s, or "" when the text
// looks like free content. The hit is logged by the collector so a future
// false positive/negative can be diagnosed from one log line.
func promoHit(s string) string {
	n := promoText(s)
	for _, m := range promoMarkers {
		if strings.Contains(n, promoText(m)) {
			return m
		}
	}
	for _, re := range promoPatterns {
		if re.MatchString(n) {
			return re.String()
		}
	}
	return ""
}

// hasConfigURI reports whether the text carries a real subscription link.
func hasConfigURI(s string) bool {
	for _, scheme := range []string{"vless://", "vmess://", "ss://", "ssr://", "trojan://", "tuic://", "hysteria://", "hysteria2://"} {
		if strings.Contains(strings.ToLower(s), scheme) {
			return true
		}
	}
	return false
}

// URI / mention shapes for stripForeignMentions. Config URIs must survive
// intact (they contain @host) while every other @handle goes away.
var (
	configURIRe = regexp.MustCompile(`(?i)(?:vless|vmess|ss|ssr|trojan|tuic|hysteria2?|wireguard|wg|socks)://\S+`)
	mentionRe   = regexp.MustCompile(`@[A-Za-z][A-Za-z0-9_]{3,}`)
	tmeLinkRe   = regexp.MustCompile(`(?:https?://)?t\.me/\S+`)
	blankRunRe  = regexp.MustCompile(`\n{3,}`)
	// no web links may ship (user: «هیچ لینکی نباید باشه») — only the brand
	// promo line is added later. Markdown links keep their label text.
	mdLinkRe  = regexp.MustCompile(`\[([^\]]+)\]\([^)]*\)`)
	webLinkRe = regexp.MustCompile(`(?i)(?:https?://|www\.)[^\s)\]]+`)
	// bare host/path shapes without a scheme ("instagram.com/reel/x")
	bareDomainRe = regexp.MustCompile(`(?i)\b[a-z0-9][a-z0-9-]*(?:\.[a-z0-9-]+)*\.(?:com|org|net|ir|io|co|me|tv|info|link|fun|app|dev|ai|xyz|shop|online|site|store|ly|gl|be|cc)(?:/[^\s)\]]*)?`)
)

// stripForeignMentions removes source-channel @handles and every web link
// (t.me, instagram, bare domains — posts carry no links at all), keeping only
// the brand handle. Config URIs are placeholdered so `vless://id@host`
// is not damaged; proxy connect links are re-attached later by
// attachProxyLinks and are therefore not lost here.
func stripForeignMentions(s, brandHandle string) string {
	if s == "" {
		return s
	}
	// unwrap markdown links first so a protected URI inside one survives
	s = mdLinkRe.ReplaceAllString(s, "$1")
	var kept []string
	protected := configURIRe.ReplaceAllStringFunc(s, func(m string) string {
		kept = append(kept, m)
		return "\x00u" + strconv.Itoa(len(kept)-1) + "\x00"
	})
	protected = webLinkRe.ReplaceAllString(protected, "")
	protected = bareDomainRe.ReplaceAllString(protected, "")
	protected = tmeLinkRe.ReplaceAllString(protected, "")
	protected = mentionRe.ReplaceAllStringFunc(protected, func(m string) string {
		if brandHandle != "" && strings.EqualFold(m, brandHandle) {
			return m
		}
		return ""
	})
	for i, u := range kept {
		protected = strings.Replace(protected, "\x00u"+strconv.Itoa(i)+"\x00", u, 1)
	}
	// drop lines left empty by the strips (and squeeze leftover double blanks)
	lines := strings.Split(protected, "\n")
	out := make([]string, 0, len(lines))
	for _, ln := range lines {
		if strings.TrimSpace(ln) == "" {
			if len(out) > 0 && out[len(out)-1] == "" {
				continue
			}
			out = append(out, "")
			continue
		}
		out = append(out, strings.TrimRight(ln, " \t"))
	}
	return strings.TrimSpace(blankRunRe.ReplaceAllString(strings.Join(out, "\n"), "\n\n"))
}

// Server/Port/Secret block lines — same shapes the sidecar's _proxy_links
// recognizes (any label language, emoji/bullet prefixes). The host value is
// optional on purpose: sources often post a broken "Server:" line and keep the
// real endpoint on a URL button. Such a block must be removed, never shipped as
// a half-filled config.
var (
	proxyHostLineRe   = regexp.MustCompile(`(?i)^\W*(?:server|host|سرور|هاست|آدرس\s*سرور|آی\s*پی|آیپی)(?:\s*(?:ip|address|آدرس))?\s*[:：]\s*(\S*)\s*$`)
	proxyPortLineRe   = regexp.MustCompile(`(?i)^\W*(?:port|پورت)\s*[:：]\s*([0-9۰-۹٠-٩]{1,5})\s*$`)
	proxySecretLineRe = regexp.MustCompile(`(?i)^\W*(?:secret|سکرت|رمز|کلید)\s*[:：]\s*([0-9A-Za-z+/_=-]{8,})\s*$`)
)

// proxyInstrPatterns match the "enter the secret in Telegram settings" family
// of lines. They are obsolete once the post carries a one-tap connect link.
// Sources write them in both Persian and English ("Settings → Data and Storage
// → Proxy → Add Proxy → MTProto", "کپی کن و در تلگرام اضافه کن").
var proxyInstrPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)در\s+تنظیمات\s+پروکسی`),
	regexp.MustCompile(`(?i)تنظیمات\s+پروکسی\s*تلگرام`),
	regexp.MustCompile(`(?i)(?:settings|تنظیمات)\s*(?:→|->|>|/)\s*(?:data\s+and\s+storage|داده)`),
	regexp.MustCompile(`(?i)\bdata\s+and\s+storage\b`),
	regexp.MustCompile(`(?i)\badd\s+proxy\b`),
	regexp.MustCompile(`(?i)(?:کپی|copy)\s*(?:کن|کنید|کنین)?.*(?:تلگرام|telegram|پروکسی|proxy|پست)`),
	regexp.MustCompile(`(?i)(?:سکرت|secret|رمز)\s*(?:را|رو)?\s*(?:کپی|وارد|enter|paste)`),
	regexp.MustCompile(`(?i)(?:وارد|enter|paste)\s*(?:کن|کنید|کنین)?.*(?:سکرت|secret)`),
	regexp.MustCompile(`(?i)(?:این|همین)\s+(?:سکرت|secret)\s+را?.*(?:وارد|enter|paste)`),
}

func proxyInstrLine(line string) bool {
	for _, re := range proxyInstrPatterns {
		if re.MatchString(line) {
			return true
		}
	}
	return false
}

// proxyHostUsable rejects placeholders ("Unknown", "ناشناخته") and anything
// that is not a bare host/IP — a t.me/proxy link without a real server opens
// the @proxy profile instead of the connect dialog.
func proxyHostUsable(host string) bool {
	h := strings.TrimSpace(host)
	if h == "" {
		return false
	}
	if u, err := url.Parse(h); err == nil && u.Host != "" {
		h = u.Host
	}
	if i := strings.IndexAny(h, "/?#"); i >= 0 {
		h = h[:i]
	}
	h = strings.Trim(h, "[]")
	if h == "" {
		return false
	}
	switch strings.ToLower(h) {
	case "unknown", "ناشناخته", "n/a", "na", "none":
		return false
	}
	for _, r := range h {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') ||
			(r >= '0' && r <= '9') || r == '.' || r == '-' || r == '_' || r == ':' {
			continue
		}
		return false
	}
	return true
}

func asciiDigits(s string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r >= '۰' && r <= '۹':
			return '0' + (r - '۰')
		case r >= '٠' && r <= '٩':
			return '0' + (r - '٠')
		}
		return r
	}, s)
}

func buildProxyURL(host, port, secret string) string {
	h := strings.TrimSpace(host)
	if u, err := url.Parse(h); err == nil && u.Host != "" {
		h = u.Host
	}
	if i := strings.IndexAny(h, "/?#"); i >= 0 {
		h = h[:i]
	}
	h = strings.Trim(h, "[]")
	return "https://t.me/proxy?server=" + url.QueryEscape(h) +
		"&port=" + asciiDigits(port) + "&secret=" + url.QueryEscape(secret)
}

// validProxyURL keeps only real, connectable t.me/tg proxy links. A source can
// carry https://t.me/proxy?server= (empty/Unknown) on a button; forwarding that
// dead link is exactly the "config error" users hit when they tap it.
func validProxyURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return false
	}
	scheme := strings.ToLower(u.Scheme)
	path := strings.Trim(u.Path, "/")
	switch scheme {
	case "http", "https":
		h := strings.ToLower(u.Hostname())
		if h != "t.me" && h != "telegram.me" && h != "telegram.dog" {
			return false
		}
		if path != "proxy" && path != "webproxy" && path != "socks" {
			return false
		}
	case "tg":
		path = strings.ToLower(u.Host)
		if path != "proxy" && path != "webproxy" && path != "socks" {
			return false
		}
	default:
		return false
	}
	q := u.Query()
	if !proxyHostUsable(q.Get("server")) {
		return false
	}
	port := asciiDigits(q.Get("port"))
	if port == "" {
		return false
	}
	n, err := strconv.Atoi(port)
	if err != nil || n < 1 || n > 65535 {
		return false
	}
	if path == "socks" {
		return true
	}
	return strings.TrimSpace(q.Get("secret")) != ""
}

func proxyLinkLabel(n, total int) string {
	if total > 1 {
		return "🔒 اتصال به پروکسی " + faDigits(n)
	}
	return "🔒 اتصال مستقیم به پروکسی — روی همین دکمه بزن"
}

// proxyBlockAt recognizes a Server/Port/Secret run starting at i. Host is
// allowed to be empty; port+secret are required so an unrelated "Server:"
// sentence is never swallowed. It returns the exclusive end line.
func proxyBlockAt(lines []string, i int) (end int, host, port, secret string, ok bool) {
	emph := strings.NewReplacer("*", "", "`", "")
	first := emph.Replace(lines[i])
	if !proxyHostLineRe.MatchString(first) && !proxyPortLineRe.MatchString(first) {
		return 0, "", "", "", false
	}
	j := i
	for j < len(lines) && j <= i+6 {
		ln := lines[j]
		if k := strings.LastIndex(ln, "•"); k >= 0 {
			ln = ln[k+len("•"):]
		}
		ln = emph.Replace(ln)
		if strings.TrimSpace(ln) == "" {
			j++
			continue
		}
		if m := proxyHostLineRe.FindStringSubmatch(ln); m != nil && host == "" {
			host = strings.TrimSpace(m[1])
			j++
			continue
		}
		if m := proxyPortLineRe.FindStringSubmatch(ln); m != nil && port == "" {
			port = asciiDigits(m[1])
			j++
			continue
		}
		if m := proxySecretLineRe.FindStringSubmatch(ln); m != nil && secret == "" {
			secret = m[1]
			j++
			continue
		}
		break
	}
	if port == "" || secret == "" {
		return 0, "", "", "", false
	}
	// don't swallow the paragraph shape around the block
	for j > i && strings.TrimSpace(lines[j-1]) == "" {
		j--
	}
	return j, host, port, secret, true
}

// attachProxyLinks turns the source message's proxy connect links (carried on
// its URL buttons and link entities) into the post's own connect links. Sources
// like @ProxyMTProto post "Server: Unknown" blocks and keep the real endpoints
// on the buttons, so the block is replaced in place; a real Server/Port/Secret
// block becomes its own t.me/proxy link. Broken blocks (empty/placeholder
// server) are dropped entirely instead of shipping a config that fails to
// connect. Without a block the links are appended.
func attachProxyLinks(text string, urls []string) string {
	seen := map[string]bool{}
	linkLines := make([]string, 0, len(urls))
	for _, u := range urls {
		u = strings.TrimSpace(u)
		if u == "" || seen[u] || !validProxyURL(u) {
			continue
		}
		seen[u] = true
		linkLines = append(linkLines, u)
	}
	total := len(linkLines)
	links := make([]string, 0, total)
	for n, u := range linkLines {
		links = append(links, "["+proxyLinkLabel(n+1, total)+"]("+u+")")
	}

	lines := strings.Split(text, "\n")
	out := make([]string, 0, len(lines)+total)
	removedBlock := false
	for i := 0; i < len(lines); {
		end, host, port, secret, ok := proxyBlockAt(lines, i)
		if !ok {
			out = append(out, lines[i])
			i++
			continue
		}
		removedBlock = true
		i = end
		if total > 0 {
			out = append(out, links...)
			continue
		}
		if proxyHostUsable(host) {
			u := buildProxyURL(host, port, secret)
			out = append(out, "["+proxyLinkLabel(1, 1)+"]("+u+")")
		}
		// no usable endpoint: drop the dead block (and let the post be dropped
		// by the collector when nothing else remains)
	}

	res := strings.Join(out, "\n")
	if removedBlock || total > 0 {
		// the "enter this secret in settings" family is obsolete once the
		// block is replaced by a one-tap link (or removed)
		kept := make([]string, 0, len(out))
		for _, ln := range strings.Split(res, "\n") {
			if proxyInstrLine(ln) {
				continue
			}
			kept = append(kept, ln)
		}
		res = strings.Join(kept, "\n")
	}

	if total > 0 && !removedBlock {
		if strings.TrimSpace(res) == "" {
			res = strings.Join(links, "\n")
		} else {
			res = strings.TrimSpace(res) + "\n\n" + strings.Join(links, "\n")
		}
	}
	return strings.TrimSpace(blankRunRe.ReplaceAllString(res, "\n\n"))
}

// ProxyLink is a connect link that should be rendered as an inline URL button
// instead of plain text (user: «روی همین دکمه بزن، نه بنویسی»).
type ProxyLink struct {
	Label string
	URL   string
}

var proxyMDLinkRe = regexp.MustCompile(`(?i)^\[([^\]\n]+)\]\(((?:https?://(?:t\.me|telegram\.me|telegram\.dog)/(?:proxy|webproxy|socks)|tg://(?:proxy|webproxy|socks))\?[^)\s]+)\)$`)

// SplitProxyLinks removes standalone proxy markdown links from text and returns
// them as buttons. Publishers call this at the very edge so the link never
// ships as a text line (and never gets truncated out of a long caption).
func SplitProxyLinks(text string) (string, []ProxyLink) {
	lines := strings.Split(text, "\n")
	out := make([]string, 0, len(lines))
	var links []ProxyLink
	for _, ln := range lines {
		m := proxyMDLinkRe.FindStringSubmatch(strings.TrimSpace(ln))
		if m != nil && validProxyURL(m[2]) {
			links = append(links, ProxyLink{Label: m[1], URL: m[2]})
			continue
		}
		out = append(out, ln)
	}
	if len(links) == 0 {
		return text, nil
	}
	cleaned := strings.TrimSpace(blankRunRe.ReplaceAllString(strings.Join(out, "\n"), "\n\n"))
	return cleaned, links
}

var faDigitReplacer = strings.NewReplacer(
	"0", "۰", "1", "۱", "2", "۲", "3", "۳", "4", "۴",
	"5", "۵", "6", "۶", "7", "۷", "8", "۸", "9", "۹",
)

func faDigits(n int) string { return faDigitReplacer.Replace(strconv.Itoa(n)) }

// Package coach implements «مربی هوشمند من» — a fitness-coach bot that
// collects the user's body profile, chosen sport and experience level, then
// asks the configured LLM for a personalised workout program. The user can
// revise the program in free text at any time (e.g. «فشار خون دارم»).
//
// Everything lives in bot_end_users.state: the profile answers, the latest
// plan and the current onboarding step. No extra table is needed.
package coach

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"sadbot/internal/domain"
	"sadbot/internal/engine"
	"sadbot/internal/llm"
	"sadbot/internal/payment"
	"sadbot/internal/telegram"

	"github.com/google/uuid"
)

type Template struct{}

func (t *Template) Key() string { return domain.TemplateCoach }

// Onboarding / navigation steps (stored in state.data.step).
const (
	stepGender     = "gender"
	stepAge        = "age"
	stepHeight     = "height"
	stepWeight     = "weight"
	stepGoal       = "goal"
	stepActivity   = "activity"
	stepDays       = "days"
	stepEquipment  = "equipment"
	stepSport      = "sport"
	stepSportOther = "sport_other"
	stepLevel      = "level"
	stepPrograms   = "programs"
	stepHealth     = "health"
	stepSummary    = "summary"
	stepEdit       = "edit"
	stepMain       = "main"
	stepRevision   = "revision"
	stepGenerating = "generating"
	stepError      = "error"
)

// Keyboard labels. They are also accepted as typed text, so tests and users
// on clients that drop reply keyboards behave the same.
const (
	labelHome         = "🏠 منوی اصلی"
	labelBack         = "🔙 بازگشت"
	labelConfirm      = "✅ تایید و ساخت برنامه"
	labelEditProfile  = "✏️ اصلاح اطلاعات"
	labelEditPlan     = "✏️ اصلاح برنامه"
	labelNewPlan      = "🔄 برنامه جدید"
	labelRestart      = "🔄 شروع از نو"
	labelHelp         = "ℹ️ راهنما"
	labelMyPlan       = "📋 برنامه من"
	labelBuildPlan    = "📝 ساخت برنامه"
	labelStartAnswers = "📝 شروع پرسش‌ها"
	labelRetry        = "🔄 تلاش دوباره"
	labelNoHealth     = "✅ هیچ موردی ندارم"
	labelOtherSport   = "✍️ سایر (تایپ کن)"
	labelProgramsDone = "✅ تمام شد، ادامه بده"
	labelProgramsSkip = "⏭ رد کن (برنامه‌ای ندارم)"
	labelHistory      = "📄 تاریخچه تمرین"
	labelImages       = "🖼 عکس حرکات"
	labelApplyHistory = "✅ اعمال روی برنامه"
	labelProfile      = "👤 پروفایل من"
	labelAccount      = "💳 اشتراک من"
)

var genderRows = [][]string{{"👨 مرد", "👩 زن"}}

var goalRows = [][]string{
	{"🔥 کاهش وزن", "💪 عضله‌سازی"},
	{"🏃 آمادگی جسمانی", "🧘 انعطاف و آرامش"},
	{"⚽ عملکرد ورزشی"},
}

var activityRows = [][]string{
	{"🪑 کم‌تحرک (پشت میز)"},
	{"🚶 نسبتاً فعال (پیاده‌روی روزانه)"},
	{"🏃 فعال (ورزش ۳ بار در هفته)"},
	{"🏋️ خیلی فعال (کار یدی/ورزش روزانه)"},
}

var dayRows = [][]string{
	{"۲ روز", "۳ روز"},
	{"۴ روز", "۵ روز"},
	{"۶ روز", "۷ روز"},
}

var equipmentRows = [][]string{
	{"🏋️ باشگاه کامل"},
	{"🏠 دمبل و کش در خانه"},
	{"🤸 فقط وزن بدن"},
	{"🚲 تجهیزات ورزش خاص"},
}

var sportRows = [][]string{
	{"🏋️ بدنسازی / فیتنس", "🏃 دویدن"},
	{"🏊 شنا", "🥊 ورزش رزمی"},
	{"🧘 یوگا / پیلاتس", "🔥 کراس‌فیت"},
	{"⚽ فوتبال / ورزش تیمی", "🚴 دوچرخه‌سواری"},
	{labelOtherSport},
}

var levelRows = [][]string{
	{"🟢 مبتدی"},
	{"🟡 متوسط"},
	{"🔴 پیشرفته"},
}

// programsRows is the media step keyboard: done or skip. Uploaded photos/PDFs
// are handled by HandleMedia, not by a button.
var programsRows = [][]string{
	{labelProgramsDone},
	{labelProgramsSkip},
}

var healthRows = [][]string{{labelNoHealth}}

var summaryRows = [][]string{
	{labelConfirm},
	{labelEditProfile, labelRestart},
	{labelHome},
}

var editRows = [][]string{
	{"👤 جنسیت", "🎂 سن"},
	{"📏 قد", "⚖️ وزن"},
	{"🎯 هدف", "🚶 سطح فعالیت"},
	{"📅 روزهای تمرین", "🏋️ تجهیزات"},
	{"🏅 ورزش", "📊 سطح"},
	{"🩺 سلامت"},
	{labelBack},
}

var mainPlanRows = [][]string{
	{labelMyPlan, labelEditPlan},
	{labelNewPlan, labelImages},
	{labelMembers, labelProfile},
	{labelAccount},
	{labelHelp},
}

var mainReadyRows = [][]string{
	{labelBuildPlan, labelEditProfile},
	{labelMembers, labelProfile},
	{labelAccount},
	{labelRestart, labelHelp},
}

var mainStartRows = [][]string{
	{labelStartAnswers, labelHelp},
	{labelMembers, labelAccount},
}

var revisionRows = [][]string{{labelBack}}

var errorRows = [][]string{
	{labelRetry},
	{labelHome},
}

var editFieldSteps = []struct {
	label string
	step  string
}{
	{"👤 جنسیت", stepGender},
	{"🎂 سن", stepAge},
	{"📏 قد", stepHeight},
	{"⚖️ وزن", stepWeight},
	{"🎯 هدف", stepGoal},
	{"🚶 سطح فعالیت", stepActivity},
	{"📅 روزهای تمرین", stepDays},
	{"🏋️ تجهیزات", stepEquipment},
	{"🏅 ورزش", stepSport},
	{"📊 سطح", stepLevel},
	{"🩺 سلامت", stepHealth},
}

func (t *Template) DefaultTexts() []byte {
	return []byte(`{
		"coach.welcome": "سلام 👋\nمن «مربی هوشمند من» هستم و برات یک برنامهٔ تمرینی اختصاصی می‌سازم.\n\nقبل از ساخت برنامه چند سؤال کوتاه می‌پرسم: مشخصات بدنی، هدف، سطح فعالیت، تجهیزات، ورزش و سطح تجربه. بعد همه رو به مدل هوش مصنوعی می‌فرستم و برنامه‌ات رو آماده می‌کنم.\n\nراهنما: /help",
		"coach.main": "🏠 منوی اصلی\n\nاز دکمه‌های پایین انتخاب کن:",
		"coach.help": "ℹ️ راهنمای مربی هوشمند\n\n۱) با /start پرسش‌ها رو شروع کن یا ادامه بده.\n۲) قد، وزن، جنسیت، سن، هدف، سطح فعالیت، روزهای تمرین و تجهیزاتت رو بگو.\n۳) ورزش و سطحت رو انتخاب کن (برای هر سطح مثال آورده شده).\n۴) اگر سطحت متوسط یا پیشرفته باشه، می‌تونی عکس یا PDF برنامه‌های قبلی‌ات رو بفرستی تا تحلیل بشن و در تاریخچهٔ تمرین ذخیره بشن.\n۵) برنامهٔ تمرینی اختصاصی‌ات ساخته می‌شه.\n\n✏️ اصلاح برنامه: بعد از ساخت برنامه، کافیه بنویسی چه چیزی باید عوض بشه؛ مثلاً «فشار خون دارم»، «زانو درد دارم» یا «فقط ۳ روز می‌تونم». عکس/PDF برنامهٔ قبلی رو هم می‌تونی همین‌جا بفرستی.\n📄 تاریخچه تمرین: با /history یا دکمهٔ «📄 تاریخچه تمرین» ببین چه برنامه‌هایی داری و چه فایل‌هایی تحلیل شده.\n👥 افراد: با /members یا دکمهٔ «👥 افراد» می‌تونی چند نفر (مثلاً همسر یا فرزندت) اضافه کنی و برای هر کدوم پروفایل و برنامهٔ جدا داشته باشی.\n👤 پروفایل من: با /profile اطلاعاتی رو که ثبت کردی ببین.\n💳 اشتراک من: با /account سهمیهٔ رایگان، اعتبار خریداری‌شده و اصلاح‌های باقی‌مانده رو ببین.\n\n🎁 {free_plans} برنامهٔ اول رایگانه؛ بعد از آن هر برنامه {plan_price} تومان. هر برنامه {revisions} اصلاح رایگان داره و بعد از آن می‌تونی بستهٔ {pack_size} اصلاح رو {revision_price} تومان بخری.\n\nدستورها: /start شروع، /plan برنامهٔ من، /revise اصلاح، /new برنامهٔ جدید، /history تاریخچه، /members افراد، /profile پروفایل، /account اشتراک، /menu منو\n\n⚠️ این برنامه جایگزین نظر پزشک نیست؛ اگر بیماری یا آسیب جدی داری، قبل از شروع با پزشک هماهنگ کن.",
		"coach.ask.gender": "۱ از ۱۱ — جنسیتت چیه؟",
		"coach.ask.age": "۲ از ۱۱ — چند سالته؟\n\nمثال: ۲۸\n(عدد بین ۱۰ تا ۱۰۰)",
		"coach.ask.height": "۳ از ۱۱ — قدت چند سانتی‌متره؟\n\nمثال: ۱۷۵\n(عدد بین ۱۰۰ تا ۲۵۰)",
		"coach.ask.weight": "۴ از ۱۱ — وزنت چند کیلوگرمه؟\n\nمثال: ۷۲/۵ یا ۷۲.۵\n(عدد بین ۳۰ تا ۳۰۰)",
		"coach.ask.goal": "۵ از ۱۱ — هدفت از تمرین چیه؟",
		"coach.ask.activity": "۶ از ۱۱ — سطح فعالیت روزانه‌ات چطوره؟",
		"coach.ask.days": "۷ از ۱۱ — هفته‌ای چند روز می‌تونی تمرین کنی؟",
		"coach.ask.equipment": "۸ از ۱۱ — چه تجهیزاتی در دسترس داری؟",
		"coach.ask.sport": "۹ از ۱۱ — چه ورزشی رو می‌خوای تمرین کنی؟\n\nمثال‌ها:\n• بدنسازی / فیتنس — عضله‌سازی و تناسب اندام\n• دویدن — از ۵ کیلومتر تا نیمه‌ماراتن\n• شنا — شنای آزاد، قورباغه یا کرال\n• ورزش رزمی — بوکس، کاراته، MMA\n• یوگا / پیلاتس — انعطاف و تعادل\n• کراس‌فیت — تمرین ترکیبی و شدید\n• فوتبال / ورزش تیمی — آمادگی برای مسابقه\n• دوچرخه‌سواری — جاده یا کوهستان\n\nیکی رو از دکمه‌ها انتخاب کن یا اسم ورزشت رو تایپ کن:",
		"coach.ask.sport_other": "اسم ورزشت رو بنویس؛ مثلاً «تنیس» یا «طناب‌زنی»:",
		"coach.ask.programs": "چون سطحت «{level}» هست، احتمالاً از قبل برنامهٔ تمرینی داشتی.\n\nاگر داری، عکس یا PDF برنامه‌های قبلی‌ات رو همین‌جا بفرست (تا ۵ فایل). من می‌خونم و تحلیل می‌کنم تا برنامهٔ جدید روی چیزی که جواب داده ساخته بشه و ضعف‌های قبلی تکرار نشه.\n\n📷 عکس یا 🖼 اسکرین‌شات یا 📄 PDF هر کدوم قبوله.\n\nوقتی فایل‌ها تموم شد «{done}» رو بزن. اگر برنامه‌ای نداری «{skip}» رو بزن.",
		"coach.programs.received": "✅ فایل {n} دریافت و تحلیل شد.\n\n📄 تا حالا {count} فایل تحلیل شده. اگر فایل دیگه‌ای داری بفرست؛ وگرنه «{done}» رو بزن.",
		"coach.programs.error": "⚠️ این فایل رو نتونستم تحلیل کنم. مطمئن شو عکس/PDF واضح و خواناست و دوباره بفرست، یا فعلاً «{done}» رو بزن.",
		"coach.programs.limit": "📎 حداکثر ۵ فایل قبول می‌کنم. برای ادامه «{done}» رو بزن.",
		"coach.programs.badtype": "📎 فقط عکس (JPG/PNG/WebP) یا PDF بفرست.",
		"coach.programs.toobig": "📎 فایل خیلی بزرگه (حداکثر ۸ مگابایت). نسخهٔ سبک‌تر یا اسکرین‌شات بفرست.",
		"coach.programs.wrongstep": "📎 الان فایل لازم نیست. اگر می‌خوای برنامهٔ قبلی‌ات تحلیل بشه، با /new اطلاعاتت رو از نو کامل کن. فعلاً از منوی پایین ادامه بده.",
		"coach.ask.level": "۱۰ از ۱۱ — سطحت توی «{sport}» چیه؟\n\n🟢 مبتدی — تازه شروع کردی یا کمتر از ۳ ماه سابقه داری.\nمثال: هفته‌ای ۱ تا ۲ جلسه، حرکات پایه و استراحت بیشتر.\n\n🟡 متوسط — ۳ ماه تا ۲ سال سابقه داری و حرکات پایه رو بلدی.\nمثال: هفته‌ای ۳ تا ۴ جلسه با وزنه یا مسافت متوسط.\n\n🔴 پیشرفته — بیش از ۲ سال تمرین منظم و هدف عملکردی داری.\nمثال: هفته‌ای ۴ تا ۶ جلسه با شدت و حجم بالا.\n\nسطحت رو انتخاب کن:",
		"coach.ask.health": "۱۱ از ۱۱ — وضعیت سلامتیت چطوره؟\n\nاگر بیماری، آسیب یا محدودیتی داری بنویس؛ مثلاً:\n• «فشار خون دارم»\n• «زانوی راستم آسیب دیده»\n• «دیسک کمر دارم»\n\nاگر هیچ موردی نداری، دکمهٔ «✅ هیچ موردی ندارم» رو بزن:",		"coach.summary": "📋 خلاصهٔ اطلاعات تو:\n\n👤 جنسیت: {gender}\n🎂 سن: {age} سال\n📏 قد: {height} سانتی‌متر\n⚖️ وزن: {weight} کیلوگرم\n🎯 هدف: {goal}\n🚶 سطح فعالیت: {activity}\n📅 روزهای تمرین: {days} روز در هفته\n🏋️ تجهیزات: {equipment}\n🏅 ورزش: {sport}\n📊 سطح: {level}\n📄 سابقهٔ برنامه: {prev}\n🩺 سلامت: {health}\n\nهمه‌چیز درسته؟",
		"coach.ask.revision": "✏️ چه چیزی رو در برنامه تغییر بدم؟\n\nمی‌تونی مستقیم بنویسی؛ مثلاً:\n• «فشار خون دارم، حرکات سنگین رو کم کن»\n• «زانو درد دارم»\n• «فقط ۳ روز می‌تونم تمرین کنم»\n• «برنامه رو کوتاه‌تر و ساده‌تر کن»\n\n📎 اگر عکس یا PDF برنامه‌های قبلی‌ات رو داری، همین‌جا بفرست تا تحلیل بشه و به تاریخچهٔ تمرین اضافه بشه. بعد از فرستادن فایل‌ها، توضیحت رو بنویس و «{apply}» رو بزن.",
		"coach.generating": "⏳ دارم برنامهٔ اختصاصی «{sport}» رو با اطلاعات تو می‌سازم...\n\nممکنه تا ۳۰ ثانیه طول بکشه. لطفاً صبر کن.",
		"coach.llm.disabled": "⚠️ سرویس هوش مصنوعی الان تنظیم نشده و نمی‌تونم برنامه بسازم.\n\nبه مدیر بات اطلاع بده و بعد دوباره تلاش کن.",
		"coach.llm.error": "⚠️ ساخت برنامه ناموفق بود (خطای موقت سرویس هوش مصنوعی).\n\nدوباره تلاش کن؛ اگر تکرار شد کمی بعد سر بزن.",
		"coach.plan.title": "🏋️ برنامهٔ تمرینی «{sport}»",
		"coach.plan.ready": "✅ برنامه‌ات آماده شد.\n\nاگر چیزی باید عوض بشه، همین‌جا بنویس؛ مثلاً «فشار خون دارم» یا «زانو درد دارم».",
		"coach.edit.menu": "کدوم بخش رو می‌خوای اصلاح کنی؟",
		"coach.profile": "👤 پروفایل من\n\n👤 جنسیت: {gender}\n🎂 سن: {age} سال\n📏 قد: {height} سانتی‌متر\n⚖️ وزن: {weight} کیلوگرم\n🎯 هدف: {goal}\n🚶 سطح فعالیت: {activity}\n📅 روزهای تمرین: {days} روز در هفته\n🏋️ تجهیزات: {equipment}\n🏅 ورزش: {sport}\n📊 سطح: {level}\n🩺 سلامت: {health}\n\nاگر چیزی عوض شده، «✏️ اصلاح اطلاعات» رو بزن.",
		"coach.profile.empty": "👤 هنوز اطلاعاتی ازت ثبت نشده.\n\nاز دکمه‌های پایین شروع کن یا /start رو بفرست.",
		"coach.account": "💳 وضعیت اشتراک تو\n\n🎁 برنامه‌های رایگان باقی‌مانده: {free}\n💳 اعتبار برنامهٔ خریداری‌شده: {credits}\n✏️ اصلاح‌های این برنامه: {used} از {limit} ({left} باقی‌مانده)\n➕ اعتبار اصلاح خریداری‌شده: {extra}\n📋 مجموع برنامه‌های ساخته‌شده: {plans}\n\nبرای برنامهٔ جدید «🔄 برنامه جدید» و برای تغییر برنامه «✏️ اصلاح برنامه» رو بزن.",
		"coach.account.noplan": "💳 وضعیت اشتراک تو\n\n🎁 برنامه‌های رایگان باقی‌مانده: {free}\n💳 اعتبار برنامهٔ خریداری‌شده: {credits}\n📋 مجموع برنامه‌های ساخته‌شده: {plans}\n\nبرای ساخت برنامه، از دکمه‌های پایین شروع کن.",
		"coach.account.upgrade": "🚀 ارتقا اشتراک\n\n💳 برنامهٔ جدید — {plan_price} تومان: یک برنامهٔ کامل و اختصاصی با {revisions} اصلاح رایگان.\n✏️ بستهٔ {pack_size} اصلاح — {revision_price} تومان: وقتی اصلاح‌های رایگان برنامه تموم شد.\n\n🎁 سهمیهٔ رایگان باقی‌مانده: {free_plans} برنامه.\n\nبرای خرید، دکمهٔ زیر رو بزن 👇",
		"coach.account.upgrade.noplan": "🚀 ارتقا اشتراک\n\n💳 برنامهٔ جدید — {plan_price} تومان: یک برنامهٔ کامل و اختصاصی با {revisions} اصلاح رایگان.\n\n🎁 سهمیهٔ رایگان باقی‌مانده: {free_plans} برنامه.\n\nبرای خرید، دکمهٔ زیر رو بزن 👇",
		"coach.account.buy_plan": "یک برنامهٔ تمرینی کامل و اختصاصی بر اساس پروفایل فعلیت می‌سازی، با {revisions} اصلاح رایگان.\n\nبعد از پرداخت «🔄 برنامه جدید» رو بزن.",
		"coach.account.buy_revisions": "{size} اصلاح به برنامهٔ فعلیت اضافه می‌شه تا هر چند بار که خواستی تغییرش بدی.\n\nبعد از پرداخت «✏️ اصلاح برنامه» رو بزن.",
		"coach.members.title": "👥 افراد تحت مدیریت\n\nمی‌تونی برای خودت و هر کسی که اضافه می‌کنی برنامهٔ جدا و اختصاصی بسازی. روی اسم هر نفر بزن تا برنامه‌اش باز بشه.",
		"coach.members.ask_plan": "برنامهٔ کی رو می‌خوای؟\n\nروی اسمش بزن تا برنامه‌اش رو ببینی یا براش برنامه بسازی.",
		"coach.members.only_self": "فعلاً فقط «{name}» رو داری.\n\nمی‌تونی تا {max} نفر (مثلاً همسر، فرزند یا دوستت) اضافه کنی و برای هر کدوم برنامهٔ جدا بسازی.",
		"coach.members.active": "(فعال)",
		"coach.members.status.plan": "✅ برنامه دارد",
		"coach.members.status.ready": "📝 پروفایل کامل، بدون برنامه",
		"coach.members.status.empty": "🕐 پروفایل ناقص",
		"coach.members.add": "➕ افزودن نفر",
		"coach.members.ask_name": "اسم این نفر رو بنویس (مثلاً «مریم» یا «پسرم»):",
		"coach.members.added": "✅ «{name}» اضافه شد.\n\nاز این به بعد برنامه‌ها و تاریخچهٔ این نفر جدا ذخیره می‌شه. حالا اطلاعاتش رو می‌پرسم:",
		"coach.members.switched": "✅ حالا روی «{name}» هستی. هر کاری بکنی (برنامه، اصلاح، پروفایل) برای همین نفر انجام می‌شه.",
		"coach.members.confirm_del": "مطمئنی می‌خوای «{name}» رو حذف کنی؟\n\nبرنامه، پروفایل و تاریخچهٔ این نفر پاک می‌شه و برگشتی نداره.",
		"coach.members.deleted": "🗑 «{name}» حذف شد.",
		"coach.members.bad_name": "اسم باید بین ۱ تا ۳۰ حرف باشه. دوباره بنویس:",
		"coach.members.dup": "«{name}» قبلاً اضافه شده. یک اسم دیگه بنویس:",
		"coach.members.max": "⚠️ حداکثر {max} نفر می‌شه اضافه کرد. برای نفر جدید، اول یکی رو حذف کن.",
		"coach.main.member": "👤 عضو فعال: {member}",
		"coach.no.plan": "هنوز برنامه‌ای نساختی. اول اطلاعاتت رو کامل کن تا برنامه بسازم.",
		"coach.unknown": "متوجه نشدم 🤔\n\nاز دکمه‌های پایین استفاده کن یا /help رو بزن.",
		"coach.invalid.choice": "گزینه رو از دکمه‌های پایین انتخاب کن.",
		"coach.invalid.gender": "جنسیت رو از دکمه‌ها انتخاب کن یا «مرد» / «زن» بنویس.",
		"coach.invalid.sport": "اسم ورزش رو کوتاه و واضح بنویس (مثلاً «تنیس»).",
		"coach.invalid.health": "متن سلامت خیلی طولانیه؛ لطفاً کوتاه‌تر بنویس (حداکثر ۵۰۰ حرف).",
		"coach.invalid.number": "❌ «{field}» باید یک عدد بین {min} و {max} باشه.\nمثال: {example}\n\nدوباره بفرست:",
		"coach.history.title": "📄 تاریخچهٔ تمرین",
		"coach.history.empty": "هنوز سابقه‌ای ثبت نشده.\n\nاگر برنامهٔ قبلی داری، در مرحلهٔ «✏️ اصلاح برنامه» یا هنگام پرسش‌ها عکس/PDF بفرست تا تحلیل و ذخیره شود.",
		"coach.history.prev": "🗂 برنامه‌های قبلی که فرستادی:",
		"coach.history.plans": "🏋️ برنامه‌های ساخته‌شده:",
		"coach.history.plan_new": "برنامهٔ جدید",
		"coach.history.plan_rev": "اصلاح",
		"coach.images.title": "🖼 تصاویر {n} حرکت این برنامه:",
		"coach.images.empty": "برای حرکات این برنامه عکسی پیدا نشد.\n\nاگر نام انگلیسی حرکت را می‌دانی، همان را در گوگل یا یوتیوب جستجو کن.",
		"coach.quota.plan": "🎁 سهمیهٔ برنامه‌های رایگانت تمام شده.\n\nبرای ساخت برنامهٔ جدید {price} تومان پرداخت کن. بعد از پرداخت، «🔄 برنامه جدید» رو بزن.",
		"coach.quota.revisions": "✏️ {limit} اصلاح این برنامه تموم شده.\n\nبرای {size} اصلاح جدید {price} تومان پرداخت کن. بعد از پرداخت، «✏️ اصلاح برنامه» رو بزن.",
		"coach.pay.plan_title": "💳 خرید برنامهٔ جدید",
		"coach.pay.revisions_title": "💳 خرید بستهٔ {size} اصلاح",
		"coach.pay.vpn": "⚠️ قبل از ورود به درگاه پرداخت، فیلترشکن (VPN) رو خاموش کن. بعد از پرداخت می‌تونی روشنش کنی.",
		"coach.pay.unavailable": "⚠️ سرویس پرداخت الان در دسترس نیست. کمی بعد دوباره تلاش کن.",
		"coach.pay.not_verified": "⏳ پرداختت هنوز تایید نشده. اگر پرداخت کردی، یک دقیقه بعد دوباره «✅ بررسی پرداخت» رو بزن.",
		"coach.pay.verified": "✅ پرداخت تایید شد.\n\nاگر برنامه خریدی «🔄 برنامه جدید» رو بزن؛ اگر بستهٔ اصلاح خریدی «✏️ اصلاح برنامه» رو بزن.",
		"coach.file.rev.saved": "✅ فایل {n} تحلیل و به تاریخچهٔ تمرین اضافه شد.\n\nاگر توضیحی داری بنویس، بعد «{apply}» رو بزن؛ اگر نه، همین حالا «{apply}» رو بزن.",
		"coach.revision.note_saved": "✅ توضیحت ثبت شد.\n\nحالا «{apply}» رو بزن تا برنامه بر اساس فایل‌های جدید و همین توضیح به‌روز بشه.",
		"coach.file.main.saved": "✅ فایل {n} تحلیل و به تاریخچهٔ تمرین اضافه شد.\n\nبرای اعمال روی برنامه، «✏️ اصلاح برنامه» رو بزن.",
		"coach.disabled": "این بات فعلاً غیرفعاله."
	}`)
}

// sendHelp renders the help text with the bot's live numbers, so changing a
// quota in the panel also changes what the help promises.
func (t *Template) sendHelp(bc *engine.BotContext) {
	msg := fill(ttext(bc, "coach.help", defaultHelp),
		"free_plans", faDigits(bc.PriceInt("coach_free_plans", 2)),
		"plan_price", formatToman(bc.PriceInt("coach_plan_price", 250000)),
		"revisions", faDigits(bc.PriceInt("coach_max_revisions", 2)),
		"pack_size", faDigits(bc.PriceInt("coach_revision_pack_size", 10)),
		"revision_price", formatToman(bc.PriceInt("coach_revision_pack_price", 150000)))
	bc.Reply(msg)
}

func (t *Template) DefaultMenus() []byte { return []byte(`{}`) }

func (t *Template) DefaultPrices() []byte {
	return []byte(`{
		"coach_enabled": 1,
		"coach_plan_days": 7,
		"coach_free_plans": 2,
		"coach_plan_price": 250000,
		"coach_max_revisions": 2,
		"coach_revision_pack_price": 150000,
		"coach_revision_pack_size": 10
	}`)
}

// textDefaults is the same deck as DefaultTexts, decoded once so ttext can
// fall back to the shipped copy when a bot has no override for a key.
var textDefaults = func() map[string]string {
	var m map[string]string
	if err := json.Unmarshal((&Template{}).DefaultTexts(), &m); err != nil {
		panic("coach: invalid DefaultTexts: " + err.Error())
	}
	return m
}()

// Fallback aliases used by ttext call sites. Keeping them as vars (not consts)
// lets the deck above stay the single source of truth.
var (
	defaultWelcome        = textDefaults["coach.welcome"]
	defaultMain           = textDefaults["coach.main"]
	defaultHelp           = textDefaults["coach.help"]
	defaultAskGender      = textDefaults["coach.ask.gender"]
	defaultAskAge         = textDefaults["coach.ask.age"]
	defaultAskHeight      = textDefaults["coach.ask.height"]
	defaultAskWeight      = textDefaults["coach.ask.weight"]
	defaultAskGoal        = textDefaults["coach.ask.goal"]
	defaultAskActivity    = textDefaults["coach.ask.activity"]
	defaultAskDays        = textDefaults["coach.ask.days"]
	defaultAskEquipment   = textDefaults["coach.ask.equipment"]
	defaultAskSport       = textDefaults["coach.ask.sport"]
	defaultAskSportOther  = textDefaults["coach.ask.sport_other"]
	defaultAskPrograms    = textDefaults["coach.ask.programs"]
	defaultProgReceived   = textDefaults["coach.programs.received"]
	defaultProgError      = textDefaults["coach.programs.error"]
	defaultProgLimit      = textDefaults["coach.programs.limit"]
	defaultProgBadType    = textDefaults["coach.programs.badtype"]
	defaultProgTooBig     = textDefaults["coach.programs.toobig"]
	defaultProgWrongStep  = textDefaults["coach.programs.wrongstep"]
	defaultAskLevel       = textDefaults["coach.ask.level"]
	defaultAskHealth      = textDefaults["coach.ask.health"]
	defaultSummary        = textDefaults["coach.summary"]
	defaultAskRevision    = textDefaults["coach.ask.revision"]
	defaultHistoryTitle   = textDefaults["coach.history.title"]
	defaultHistoryEmpty   = textDefaults["coach.history.empty"]
	defaultHistoryPrev    = textDefaults["coach.history.prev"]
	defaultHistoryPlans   = textDefaults["coach.history.plans"]
	defaultPlanNewKind    = textDefaults["coach.history.plan_new"]
	defaultPlanRevKind    = textDefaults["coach.history.plan_rev"]
	defaultImagesTitle    = textDefaults["coach.images.title"]
	defaultImagesEmpty    = textDefaults["coach.images.empty"]
	defaultQuotaPlan      = textDefaults["coach.quota.plan"]
	defaultQuotaRevs      = textDefaults["coach.quota.revisions"]
	defaultPayPlanTitle   = textDefaults["coach.pay.plan_title"]
	defaultPayRevsTitle   = textDefaults["coach.pay.revisions_title"]
	defaultPayVPN         = textDefaults["coach.pay.vpn"]
	defaultPayUnavailable = textDefaults["coach.pay.unavailable"]
	defaultPayNotVerified = textDefaults["coach.pay.not_verified"]
	defaultPayVerified    = textDefaults["coach.pay.verified"]
	defaultFileRevSaved   = textDefaults["coach.file.rev.saved"]
	defaultFileMainSaved  = textDefaults["coach.file.main.saved"]
	defaultRevisionNote   = textDefaults["coach.revision.note_saved"]
	defaultGenerating     = textDefaults["coach.generating"]
	defaultLLMDisabled    = textDefaults["coach.llm.disabled"]
	defaultLLMError       = textDefaults["coach.llm.error"]
	defaultPlanTitle      = textDefaults["coach.plan.title"]
	defaultPlanReady      = textDefaults["coach.plan.ready"]
	defaultEditMenu       = textDefaults["coach.edit.menu"]
	defaultProfile        = textDefaults["coach.profile"]
	defaultProfileEmpty   = textDefaults["coach.profile.empty"]
	defaultAccount        = textDefaults["coach.account"]
	defaultAccountNoPlan  = textDefaults["coach.account.noplan"]
	defaultAccountUpgrade = textDefaults["coach.account.upgrade"]
	defaultAccountUpNoPl  = textDefaults["coach.account.upgrade.noplan"]
	defaultMainMember     = textDefaults["coach.main.member"]
	defaultAccountBuyPlan = textDefaults["coach.account.buy_plan"]
	defaultAccountBuyRevs = textDefaults["coach.account.buy_revisions"]
	defaultNoPlan         = textDefaults["coach.no.plan"]
	defaultUnknown        = textDefaults["coach.unknown"]
	defaultInvalidChoice  = textDefaults["coach.invalid.choice"]
	defaultInvalidGender  = textDefaults["coach.invalid.gender"]
	defaultInvalidSport   = textDefaults["coach.invalid.sport"]
	defaultInvalidHealth  = textDefaults["coach.invalid.health"]
	defaultInvalidNumber  = textDefaults["coach.invalid.number"]
)

// ReplaceViews makes each question replace the previous screen instead of
// stacking dozens of onboarding messages in the chat.
func (t *Template) ReplaceViews() bool { return true }

// BotCommands registers the platform ☰ menu.
func (t *Template) BotCommands() []telegram.BotCommand {
	return []telegram.BotCommand{
		{Command: "start", Description: "شروع یا ادامهٔ پرسش‌ها"},
		{Command: "plan", Description: "برنامهٔ تمرینی من"},
		{Command: "revise", Description: "اصلاح برنامه"},
		{Command: "new", Description: "ساخت برنامهٔ جدید"},
		{Command: "history", Description: "تاریخچهٔ تمرین"},
		{Command: "members", Description: "افراد و برنامه‌هایشان"},
		{Command: "profile", Description: "پروفایل من"},
		{Command: "account", Description: "وضعیت اشتراک و سهمیه"},
		{Command: "menu", Description: "منوی اصلی"},
		{Command: "help", Description: "راهنما"},
	}
}

// --- state helpers ---

func stateData(bc *engine.BotContext) map[string]any {
	d, _ := bc.State["data"].(map[string]any)
	if d == nil {
		d = map[string]any{}
		bc.State["data"] = d
	}
	return d
}

func profileOf(bc *engine.BotContext) map[string]any {
	d := stateData(bc)
	p, _ := d["profile"].(map[string]any)
	if p == nil {
		p = map[string]any{}
		d["profile"] = p
	}
	return p
}

func stepOf(bc *engine.BotContext) string {
	s, _ := stateData(bc)["step"].(string)
	return s
}

func setStep(bc *engine.BotContext, step string) {
	bc.State["scene"] = "coach"
	stateData(bc)["step"] = step
	syncActiveMember(bc)
	bc.SaveState()
}

func setField(bc *engine.BotContext, key string, value any) {
	profileOf(bc)[key] = value
	bc.SaveState()
}

func isEditing(bc *engine.BotContext) bool {
	b, _ := stateData(bc)["editing"].(bool)
	return b
}

func setEditing(bc *engine.BotContext, v bool) {
	stateData(bc)["editing"] = v
	bc.SaveState()
}

// --- previous programs (photos / PDFs) and training history ---

const (
	maxProgramFiles = 5 // files accepted during the onboarding programs step
	maxProgramBytes = 8 << 20
	maxPrevEntries  = 10 // keep the newest analyses as training history
	maxPlanHistory  = 10 // keep the newest generated plans
)

func needsPrograms(level string) bool {
	return level == "متوسط" || level == "پیشرفته"
}

// prevProgramEntries returns the analysed files with their names and dates.
// Older state stored a plain []string of summaries; both shapes are accepted.
func prevProgramEntries(bc *engine.BotContext) []map[string]any {
	out := []map[string]any{}
	switch v := stateData(bc)["previous_programs"].(type) {
	case []string:
		for _, s := range v {
			if strings.TrimSpace(s) != "" {
				out = append(out, map[string]any{"summary": s})
			}
		}
	case []any:
		for _, item := range v {
			switch item := item.(type) {
			case string:
				if strings.TrimSpace(item) != "" {
					out = append(out, map[string]any{"summary": item})
				}
			case map[string]any:
				if s, _ := item["summary"].(string); strings.TrimSpace(s) != "" {
					out = append(out, item)
				}
			}
		}
	case []map[string]any:
		for _, item := range v {
			if s, _ := item["summary"].(string); strings.TrimSpace(s) != "" {
				out = append(out, item)
			}
		}
	}
	return out
}

// prevPrograms returns just the summaries for the plan prompt.
func prevPrograms(bc *engine.BotContext) []string {
	entries := prevProgramEntries(bc)
	out := make([]string, 0, len(entries))
	for _, e := range entries {
		if s, _ := e["summary"].(string); strings.TrimSpace(s) != "" {
			out = append(out, s)
		}
	}
	return out
}

// Prompt budget. The full analyses stay in storage for /history and the admin
// panel; only a small slice is sent to the model, because every extra character
// of old-program context is billed on every generation.
const (
	promptPrevEntries = 4    // newest analyses allowed into one prompt
	promptPrevPerFile = 700  // characters kept per analysis
	promptPrevBudget  = 3000 // total characters of previous-program context
)

// promptPrevious returns the compact summaries worth paying tokens for.
// For a revision, the current plan already embodies the earlier history, so
// only files uploaded after that plan (plan_prev_count baseline) are sent.
func promptPrevious(bc *engine.BotContext, isRevision bool) []string {
	all := prevPrograms(bc)
	if isRevision {
		base := stateInt(bc, "plan_prev_count")
		if base < 0 || base > len(all) {
			base = 0
		}
		all = all[base:]
	}
	if len(all) > promptPrevEntries {
		all = all[len(all)-promptPrevEntries:]
	}
	out := make([]string, 0, len(all))
	used := 0
	for _, s := range all {
		s = compactText(s, promptPrevPerFile)
		if s == "" {
			continue
		}
		n := utf8.RuneCountInString(s)
		if used+n > promptPrevBudget {
			if used > 0 {
				break
			}
			s = compactText(s, promptPrevBudget)
			n = utf8.RuneCountInString(s)
		}
		out = append(out, s)
		used += n
	}
	return out
}

// compactText collapses whitespace and truncates to at most max runes. A
// rune-based cap keeps the cost predictable for Persian text.
func compactText(s string, max int) string {
	s = strings.Join(strings.Fields(s), " ")
	if max <= 0 {
		return s
	}
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return strings.TrimSpace(string(r[:max])) + "…"
}

func addPrevProgram(bc *engine.BotContext, text string) {
	addPrevProgramEntry(bc, "", text)
}

func addPrevProgramEntry(bc *engine.BotContext, name, summary string) {
	entries := prevProgramEntries(bc)
	entries = append(entries, map[string]any{
		"name":    strings.TrimSpace(name),
		"at":      time.Now().UTC().Format(time.RFC3339),
		"summary": summary,
	})
	if len(entries) > maxPrevEntries {
		entries = entries[len(entries)-maxPrevEntries:]
	}
	// Store []any (not []map[string]any) so readers see the new entry in the
	// same request instead of only after a JSON round-trip through the DB.
	list := make([]any, len(entries))
	for i := range entries {
		list[i] = entries[i]
	}
	stateData(bc)["previous_programs"] = list
	bc.SaveState()
}

// --- plan history / quotas ---

func planEntries(bc *engine.BotContext) []map[string]any {
	out := []map[string]any{}
	list, _ := stateData(bc)["plan_history"].([]any)
	for _, item := range list {
		if m, ok := item.(map[string]any); ok {
			out = append(out, m)
		}
	}
	return out
}

func appendPlanHistory(bc *engine.BotContext, kind, note, plan string) {
	entries := planEntries(bc)
	entries = append(entries, map[string]any{
		"at":   time.Now().UTC().Format(time.RFC3339),
		"kind": kind, // "new" | "revision"
		"note": strings.TrimSpace(note),
		"plan": plan,
	})
	if len(entries) > maxPlanHistory {
		entries = entries[len(entries)-maxPlanHistory:]
	}
	list := make([]any, len(entries))
	for i := range entries {
		list[i] = entries[i]
	}
	stateData(bc)["plan_history"] = list
	bc.SaveState()
}

func quotasOf(bc *engine.BotContext) map[string]any {
	data := stateData(bc)
	q, _ := data["quotas"].(map[string]any)
	if q == nil {
		q = map[string]any{}
		data["quotas"] = q
	}
	return q
}

func quotaInt(bc *engine.BotContext, key string) int {
	switch v := quotasOf(bc)[key].(type) {
	case float64:
		return int(v)
	case int:
		return v
	}
	return 0
}

// stateInt reads an integer from state.data, tolerating the float64 that
// JSON round-trips produce.
func stateInt(bc *engine.BotContext, key string) int {
	switch v := stateData(bc)[key].(type) {
	case float64:
		return int(v)
	case int:
		return v
	case int64:
		return int(v)
	case json.Number:
		n, _ := v.Int64()
		return int(n)
	}
	return 0
}

func addQuota(bc *engine.BotContext, key string, delta int) int {
	n := quotaInt(bc, key) + delta
	if n < 0 {
		n = 0
	}
	quotasOf(bc)[key] = n
	bc.SaveState()
	return n
}

func freePlansLeft(bc *engine.BotContext) int {
	left := bc.PriceInt("coach_free_plans", 2) - quotaInt(bc, "free_plans_used")
	if left < 0 {
		return 0
	}
	return left
}

func revisionLimit(bc *engine.BotContext) int {
	return bc.PriceInt("coach_max_revisions", 2) + quotaInt(bc, "revision_credits")
}

func revisionsUsed(bc *engine.BotContext) int {
	// Per member: each person's plan has its own allowance. Legacy rows kept
	// the counter in the shared quota map (migrated by ensureMembers).
	if v, ok := stateData(bc)["revisions_used"]; ok {
		return stateIntFrom(v)
	}
	return quotaInt(bc, "revisions_used")
}

func setRevisionsUsed(bc *engine.BotContext, n int) {
	if n < 0 {
		n = 0
	}
	stateData(bc)["revisions_used"] = n
	if q := quotasOf(bc); q != nil {
		delete(q, "revisions_used")
	}
	bc.SaveState()
}

// stateIntFrom tolerates every numeric shape a JSON round-trip can produce.
func stateIntFrom(v any) int {
	switch n := v.(type) {
	case int:
		return n
	case int64:
		return int(n)
	case float64:
		return int(n)
	case json.Number:
		i, _ := n.Int64()
		return int(i)
	}
	return 0
}

func revisionsLeft(bc *engine.BotContext) int {
	left := revisionLimit(bc) - revisionsUsed(bc)
	if left < 0 {
		return 0
	}
	return left
}

func programsAsked(bc *engine.BotContext) bool {
	b, _ := stateData(bc)["programs_asked"].(bool)
	return b
}

func setProgramsAsked(bc *engine.BotContext, v bool) {
	stateData(bc)["programs_asked"] = v
	if v {
		// a fresh programs step allows up to maxProgramFiles new uploads
		stateData(bc)["programs_session"] = 0
	}
	bc.SaveState()
}

func sessionPrograms(bc *engine.BotContext) int {
	switch v := stateData(bc)["programs_session"].(type) {
	case float64:
		return int(v)
	case int:
		return v
	}
	return 0
}

func incSessionPrograms(bc *engine.BotContext) {
	stateData(bc)["programs_session"] = sessionPrograms(bc) + 1
	bc.SaveState()
}

// coachLLM prefers the coach-specific client (a stronger model) and falls back
// to the shared one so tests and older deploys keep working.
func coachLLM(bc *engine.BotContext) *llm.Client {
	if c, ok := bc.Data["coach_llm"].(*llm.Client); ok && c != nil {
		return c
	}
	c, _ := bc.Data["llm"].(*llm.Client)
	return c
}

// fileLLM is the optional model used for PDF documents. Some gateway models
// (including the DeepSeek coach) reject the document block but read inline
// images fine, so PDFs are routed to a vision-capable document model instead.
func fileLLM(bc *engine.BotContext) *llm.Client {
	if c, ok := bc.Data["coach_file_llm"].(*llm.Client); ok && c != nil {
		return c
	}
	return nil
}

func coachPaySvc(bc *engine.BotContext) *payment.Service {
	s, _ := bc.Data["payments"].(*payment.Service)
	return s
}

func coachBotUUID(bc *engine.BotContext) (uuid.UUID, bool) {
	id, err := uuid.Parse(bc.BotID)
	return id, err == nil
}

// formatToman renders a whole-toman price with Persian digits and thousands
// separators (۲۵۰٬۰۰۰).
func formatToman(n int) string {
	s := strconv.Itoa(n)
	var b strings.Builder
	for i, r := range s {
		if i > 0 && (len(s)-i)%3 == 0 {
			b.WriteRune('٬')
		}
		b.WriteRune(r)
	}
	return faDigitsStr(b.String())
}

// offerPlanPurchase is shown when the free plans are used up and no plan
// credit is left.
func (t *Template) offerPlanPurchase(bc *engine.BotContext) {
	// The purchase buttons live on the main menu, so park the flow there; the
	// user then presses «🔄 برنامه جدید» as the copy says.
	setStep(bc, stepMain)
	price := bc.PriceInt("coach_plan_price", 250000)
	text := fill(ttext(bc, "coach.quota.plan", defaultQuotaPlan), "price", formatToman(price))
	t.sendCoachPayment(bc, text, price, payment.KindCoachPlan, 1,
		ttext(bc, "coach.pay.plan_title", defaultPayPlanTitle))
}

// offerRevisionPurchase is shown when the current plan's revisions run out.
func (t *Template) offerRevisionPurchase(bc *engine.BotContext) {
	// Back to the main menu so «✏️ اصلاح برنامه» starts a fresh revision
	// instead of being read as revision text that burns a credit.
	setStep(bc, stepMain)
	price := bc.PriceInt("coach_revision_pack_price", 150000)
	size := bc.PriceInt("coach_revision_pack_size", 10)
	text := fill(ttext(bc, "coach.quota.revisions", defaultQuotaRevs),
		"price", formatToman(price),
		"size", faDigits(size),
		"limit", faDigits(revisionLimit(bc)))
	title := fill(ttext(bc, "coach.pay.revisions_title", defaultPayRevsTitle),
		"size", faDigits(size))
	t.sendCoachPayment(bc, text, price, payment.KindCoachRevisions, size, title)
}

// buyPlanFromAccount starts a plan purchase from the «اشتراک من» screen. The
// quota wall copy says the free plans are gone, which is wrong here — the user
// may still have free plans and simply wants an extra one.
func (t *Template) buyPlanFromAccount(bc *engine.BotContext) {
	setStep(bc, stepMain)
	price := bc.PriceInt("coach_plan_price", 250000)
	text := fill(ttext(bc, "coach.account.buy_plan", defaultAccountBuyPlan),
		"revisions", faDigits(revisionLimit(bc)))
	t.sendCoachPayment(bc, text, price, payment.KindCoachPlan, 1,
		ttext(bc, "coach.pay.plan_title", defaultPayPlanTitle))
}

// buyRevisionPackFromAccount starts a revision-pack purchase from the
// «اشتراک من» screen, before the current allowance is exhausted.
func (t *Template) buyRevisionPackFromAccount(bc *engine.BotContext) {
	setStep(bc, stepMain)
	price := bc.PriceInt("coach_revision_pack_price", 150000)
	size := bc.PriceInt("coach_revision_pack_size", 10)
	text := fill(ttext(bc, "coach.account.buy_revisions", defaultAccountBuyRevs),
		"size", faDigits(size))
	title := fill(ttext(bc, "coach.pay.revisions_title", defaultPayRevsTitle),
		"size", faDigits(size))
	t.sendCoachPayment(bc, text, price, payment.KindCoachRevisions, size, title)
}

func (t *Template) sendCoachPayment(bc *engine.BotContext, text string, price int, kind string, credits int, title string) {
	svc := coachPaySvc(bc)
	botID, ok := coachBotUUID(bc)
	if svc == nil || !ok {
		bc.ReplyKBD(ttext(bc, "coach.pay.unavailable", defaultPayUnavailable), mainRows(bc))
		return
	}
	var (
		url string
		err error
	)
	if kind == payment.KindCoachPlan {
		url, err = svc.BuyCoachPlan(context.Background(), botID, bc.UserID, bc.TelegramID, int64(price))
	} else {
		url, err = svc.BuyCoachRevisions(context.Background(), botID, bc.UserID, bc.TelegramID, int64(price), credits)
	}
	if err != nil {
		log.Printf("[coach] create payment kind=%s: %v", kind, err)
		bc.ReplyKBD(ttext(bc, "coach.pay.unavailable", defaultPayUnavailable), mainRows(bc))
		return
	}
	if url == "dev://payment-success" {
		// The credit was written to the row by the payment service; re-read it
		// so this update's stale snapshot does not erase it.
		bc.ReloadState()
		bc.ReplyKBD(text+"\n\n✅ پرداخت آزمایشی تایید شد. دوباره عمل را انجام بده.", mainRows(bc))
		return
	}
	bc.ReplyInline(
		ttext(bc, "coach.pay.vpn", defaultPayVPN)+"\n\n"+title+" — "+formatToman(price)+" تومان\n\n"+text,
		[][]engine.InlineButton{
			{{Label: "💳 پرداخت", URL: url}},
			{{Label: "✅ بررسی پرداخت", Callback: "act:coach:pay:verify"}},
			{{Label: "🏠 منوی اصلی", Callback: "act:coach:home"}},
		},
	)
}

func pStr(p map[string]any, key string) string {
	v, _ := p[key].(string)
	return strings.TrimSpace(v)
}

func pInt(p map[string]any, key string) int {
	switch v := p[key].(type) {
	case int:
		return v
	case int64:
		return int(v)
	case float64:
		return int(v)
	case string:
		n, _ := strconv.Atoi(normalizeDigits(v))
		return n
	}
	return 0
}

func pFloat(p map[string]any, key string) float64 {
	switch v := p[key].(type) {
	case int:
		return float64(v)
	case int64:
		return float64(v)
	case float64:
		return v
	case string:
		f, _ := parseNumber(v)
		return f
	}
	return 0
}

func pWeight(p map[string]any) string {
	f := pFloat(p, "weight")
	if f <= 0 {
		return "—"
	}
	return strconv.FormatFloat(f, 'f', -1, 64)
}

func profileComplete(p map[string]any) bool {
	return pStr(p, "gender") != "" &&
		pInt(p, "age") > 0 &&
		pInt(p, "height") > 0 &&
		pFloat(p, "weight") > 0 &&
		pStr(p, "goal") != "" &&
		pStr(p, "activity") != "" &&
		pInt(p, "days") > 0 &&
		pStr(p, "equipment") != "" &&
		pStr(p, "sport") != "" &&
		pStr(p, "level") != "" &&
		pStr(p, "health") != ""
}

func enabled(bc *engine.BotContext) bool {
	return bc.PriceInt("coach_enabled", 1) != 0
}

// ttext reads the panel-editable copy and falls back to the shipped default.
// (engine.Text returns the key itself when a key is missing.)
func ttext(bc *engine.BotContext, key, def string) string {
	if v := bc.Text(key); v != key {
		return v
	}
	return def
}

func fill(s string, kv ...string) string {
	for i := 0; i+1 < len(kv); i += 2 {
		s = strings.ReplaceAll(s, "{"+kv[i]+"}", kv[i+1])
	}
	return s
}

// --- /start and commands ---

func (t *Template) Start(bc *engine.BotContext, payload string) bool {
	if !enabled(bc) {
		bc.Reply(ttext(bc, "coach.disabled", "این بات فعلاً غیرفعاله."))
		return true
	}
	bc.State["scene"] = "coach"

	step := stepOf(bc)
	switch step {
	case "", stepMain, stepGenerating, stepError:
		p := profileOf(bc)
		if profileComplete(p) {
			t.showMain(bc)
			return true
		}
		// A brand-new user gets the intro before the first question; a
		// returning user resumes at the first unanswered field.
		if step == "" && len(p) == 0 {
			t.resetOnboarding(bc)
			return true
		}
		t.resumeOnboarding(bc)
		return true
	case stepSummary:
		t.showSummary(bc)
		return true
	case stepEdit:
		t.showEditMenu(bc)
		return true
	case stepRevision:
		t.askRevision(bc)
		return true
	default:
		t.prompt(bc, step)
		return true
	}
}

func (t *Template) HandleMessage(bc *engine.BotContext, text string) bool {
	text = strings.TrimSpace(text)
	if text == "" {
		return false
	}
	if !enabled(bc) {
		bc.Reply(ttext(bc, "coach.disabled", "این بات فعلاً غیرفعاله."))
		return true
	}
	bc.State["scene"] = "coach"

	if cmd := commandOf(text); cmd != "" {
		switch cmd {
		case "/start":
			// The engine routes /start through Starter; this branch is only
			// reachable if Start returned false.
			return false
		case "/plan":
			t.showPlanOrPrompt(bc)
			return true
		case "/revise":
			t.askRevision(bc)
			return true
		case "/new":
			t.resetOnboarding(bc)
			return true
		case "/history":
			t.showHistory(bc)
			return true
		case "/members":
			t.showMembers(bc)
			return true
		case "/profile":
			t.showProfile(bc)
			return true
		case "/account":
			t.showAccount(bc)
			return true
		case "/menu":
			t.showMain(bc)
			return true
		case "/help":
			t.sendHelp(bc)
			return true
		}
		// An unknown slash command must not fall through to the main-scene
		// free-text handler (where, after a plan exists, it would be sent to
		// the LLM as a revision request).
		bc.Reply(ttext(bc, "coach.unknown", defaultUnknown))
		return true
	}

	// Navigation labels are accepted from any step. «برنامه من» only turns into
	// a chooser when more than one person exists; otherwise the step machine
	// handles it exactly as before.
	if text == labelMembers {
		t.showMembers(bc)
		return true
	}
	if text == labelMyPlan && len(ensureMembers(bc)) > 1 {
		t.showPlanChooser(bc)
		return true
	}
	switch text {
	case labelHome:
		t.showMain(bc)
		return true
	case labelHistory:
		t.showHistory(bc)
		return true
	case labelBack:
		switch stepOf(bc) {
		case stepEdit:
			t.showSummary(bc)
		case stepSportOther:
			setStep(bc, stepSport)
			t.prompt(bc, stepSport)
		default:
			t.showMain(bc)
		}
		return true
	}

	step := stepOf(bc)
	switch step {
	case "":
		if profileComplete(profileOf(bc)) {
			t.showMain(bc)
		} else {
			t.resetOnboarding(bc)
		}
		return true

	case stepGender:
		v, ok := parseGender(text)
		if !ok {
			bc.ReplyKBD(ttext(bc, "coach.invalid.gender", defaultInvalidGender), genderRows)
			return true
		}
		t.answer(bc, "gender", v)

	case stepAge:
		t.answerNumber(bc, "age", text, 10, 100, "سن", "۲۸")

	case stepHeight:
		t.answerNumber(bc, "height", text, 100, 250, "قد (سانتی‌متر)", "۱۷۵")

	case stepWeight:
		f, ok := parseNumber(text)
		if !ok || f < 30 || f > 300 {
			t.invalidNumber(bc, "وزن (کیلوگرم)", 30, 300, "۷۲.۵")
			return true
		}
		t.answer(bc, "weight", f)

	case stepGoal:
		v, ok := parseGoal(text)
		if !ok {
			bc.ReplyKBD(ttext(bc, "coach.invalid.choice", defaultInvalidChoice), goalRows)
			return true
		}
		t.answer(bc, "goal", v)

	case stepActivity:
		v, ok := parseActivity(text)
		if !ok {
			bc.ReplyKBD(ttext(bc, "coach.invalid.choice", defaultInvalidChoice), activityRows)
			return true
		}
		t.answer(bc, "activity", v)

	case stepDays:
		n, ok := parseNumber(text)
		days := int(n)
		if !ok || days < 1 || days > 7 {
			t.invalidNumber(bc, "تعداد روزهای تمرین", 1, 7, "۳")
			return true
		}
		t.answer(bc, "days", days)

	case stepEquipment:
		v, ok := parseEquipment(text)
		if !ok {
			bc.ReplyKBD(ttext(bc, "coach.invalid.choice", defaultInvalidChoice), equipmentRows)
			return true
		}
		t.answer(bc, "equipment", v)

	case stepSport:
		if text == labelOtherSport {
			setStep(bc, stepSportOther)
			bc.ReplyKBD(ttext(bc, "coach.ask.sport_other", defaultAskSportOther), [][]string{{labelBack}})
			return true
		}
		v, ok := parseSport(text)
		if !ok {
			bc.ReplyKBD(ttext(bc, "coach.invalid.sport", defaultInvalidSport), sportRows)
			return true
		}
		t.answer(bc, "sport", v)

	case stepSportOther:
		v, ok := parseSport(text)
		if !ok {
			bc.ReplyKBD(ttext(bc, "coach.invalid.sport", defaultInvalidSport), [][]string{{labelBack}})
			return true
		}
		t.answer(bc, "sport", v)

	case stepLevel:
		v, ok := parseLevel(text)
		if !ok {
			bc.ReplyKBD(ttext(bc, "coach.invalid.choice", defaultInvalidChoice), levelRows)
			return true
		}
		t.answer(bc, "level", v)

	case stepPrograms:
		switch text {
		case labelProgramsDone, labelProgramsSkip, "ندارم", "رد", "رد کن", "برنامه ندارم", "برنامه‌ای ندارم":
			t.finishPrograms(bc)
		default:
			// Text at this step is not a program; ask for the file again
			// instead of silently using it as a health answer.
			t.promptPrograms(bc)
		}

	case stepHealth:
		v, ok := parseHealth(text)
		if !ok {
			bc.ReplyKBD(ttext(bc, "coach.invalid.health", defaultInvalidHealth), healthRows)
			return true
		}
		t.answer(bc, "health", v)

	case stepSummary:
		t.handleSummary(bc, text)

	case stepEdit:
		t.handleEdit(bc, text)

	case stepMain:
		t.handleMain(bc, text)

	case stepMemberName:
		t.addMemberByName(bc, text)

	case stepRevision:
		// After a media upload the typed text is kept as the revision note
		// and waits for «✅ اعمال روی برنامه», so a description of the files
		// does not accidentally burn a revision. Without media, typing is
		// still the normal immediate revision request.
		if text == labelApplyHistory {
			note := revisionNote(bc)
			if note == "" {
				note = "برنامه را بر اساس سابقهٔ تمرینی جدیدی که فرستادم به‌روز کن."
			}
			t.generate(bc, note, true)
			return true
		}
		if revisionMediaSeen(bc) {
			stateData(bc)["revision_note"] = strings.TrimSpace(text)
			bc.SaveState()
			msg := fill(ttext(bc, "coach.revision.note_saved", defaultRevisionNote), "apply", labelApplyHistory)
			bc.ReplyKBD(msg, revisionRowsFor(bc))
			return true
		}
		t.generate(bc, text, true)

	case stepError:
		switch text {
		case labelRetry:
			t.retry(bc)
		default:
			bc.ReplyKBD(ttext(bc, "coach.llm.error", defaultLLMError), errorRows)
		}

	case stepGenerating:
		bc.Reply(fill(ttext(bc, "coach.generating", defaultGenerating),
			"sport", pStr(profileOf(bc), "sport")))

	default:
		t.showMain(bc)
	}
	return true
}

// --- onboarding ---

func (t *Template) resetOnboarding(bc *engine.BotContext) {
	data := stateData(bc)
	// Keep training history (previous_programs, plan_history) and paid quotas
	// across a new plan; only the conversation progress resets.
	for _, key := range []string{"profile", "plan", "revision", "pending", "editing", "programs_asked", "revision_note", "revision_media", "plan_prev_count"} {
		delete(data, key)
	}
	data["step"] = stepGender
	bc.State["scene"] = "coach"
	syncActiveMember(bc)
	bc.SaveState()
	text := ttext(bc, "coach.welcome", defaultWelcome) + "\n\n" + ttext(bc, "coach.ask.gender", defaultAskGender)
	bc.ReplyKBD(text, genderRows)
}

// resumeOnboarding prompts the first unanswered field (or the saved step).
func (t *Template) resumeOnboarding(bc *engine.BotContext) {
	if step := stepOf(bc); step != "" && step != stepMain && step != stepError &&
		step != stepGenerating && step != stepSummary {
		t.prompt(bc, step)
		return
	}
	p := profileOf(bc)
	for _, step := range []string{stepGender, stepAge, stepHeight, stepWeight, stepGoal,
		stepActivity, stepDays, stepEquipment, stepSport, stepLevel, stepHealth} {
		if fieldMissing(p, step) {
			if stepOf(bc) == "" {
				bc.State["scene"] = "coach"
				stateData(bc)["step"] = step
				bc.SaveState()
			}
			t.prompt(bc, step)
			return
		}
	}
	t.showSummary(bc)
}

func fieldMissing(p map[string]any, step string) bool {
	switch step {
	case stepGender:
		return pStr(p, "gender") == ""
	case stepAge:
		return pInt(p, "age") <= 0
	case stepHeight:
		return pInt(p, "height") <= 0
	case stepWeight:
		return pFloat(p, "weight") <= 0
	case stepGoal:
		return pStr(p, "goal") == ""
	case stepActivity:
		return pStr(p, "activity") == ""
	case stepDays:
		return pInt(p, "days") <= 0
	case stepEquipment:
		return pStr(p, "equipment") == ""
	case stepSport:
		return pStr(p, "sport") == ""
	case stepLevel:
		return pStr(p, "level") == ""
	case stepHealth:
		return pStr(p, "health") == ""
	}
	return true
}

func (t *Template) prompt(bc *engine.BotContext, step string) {
	switch step {
	case stepGender:
		bc.ReplyKBD(ttext(bc, "coach.ask.gender", defaultAskGender), genderRows)
	case stepAge:
		bc.ReplyKBD(ttext(bc, "coach.ask.age", defaultAskAge), [][]string{{labelHome}})
	case stepHeight:
		bc.ReplyKBD(ttext(bc, "coach.ask.height", defaultAskHeight), [][]string{{labelHome}})
	case stepWeight:
		bc.ReplyKBD(ttext(bc, "coach.ask.weight", defaultAskWeight), [][]string{{labelHome}})
	case stepGoal:
		bc.ReplyKBD(ttext(bc, "coach.ask.goal", defaultAskGoal), goalRows)
	case stepActivity:
		bc.ReplyKBD(ttext(bc, "coach.ask.activity", defaultAskActivity), activityRows)
	case stepDays:
		bc.ReplyKBD(ttext(bc, "coach.ask.days", defaultAskDays), dayRows)
	case stepEquipment:
		bc.ReplyKBD(ttext(bc, "coach.ask.equipment", defaultAskEquipment), equipmentRows)
	case stepSport:
		bc.ReplyKBD(ttext(bc, "coach.ask.sport", defaultAskSport), sportRows)
	case stepSportOther:
		bc.ReplyKBD(ttext(bc, "coach.ask.sport_other", defaultAskSportOther), [][]string{{labelBack}})
	case stepLevel:
		bc.ReplyKBD(fill(ttext(bc, "coach.ask.level", defaultAskLevel),
			"sport", pStr(profileOf(bc), "sport")), levelRows)
	case stepPrograms:
		t.promptPrograms(bc)
	case stepHealth:
		bc.ReplyKBD(ttext(bc, "coach.ask.health", defaultAskHealth), healthRows)
	case stepSummary:
		t.showSummary(bc)
	case stepEdit:
		t.showEditMenu(bc)
	case stepMain:
		t.showMain(bc)
	case stepMemberName:
		t.askMemberName(bc)
	case stepRevision:
		t.askRevision(bc)
	}
}

// faDigits renders a small integer with Persian digits (user-facing counts).
func faDigits(n int) string {
	return faDigitsStr(strconv.Itoa(n))
}

// faDigitsStr converts ASCII digits inside an arbitrary string to Persian.
func faDigitsStr(s string) string {
	digits := []rune("۰۱۲۳۴۵۶۷۸۹")
	var b strings.Builder
	for _, r := range s {
		if r >= '0' && r <= '9' {
			b.WriteRune(digits[r-'0'])
		} else {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// promptPrograms asks for old programs; files arrive through HandleMedia.
func (t *Template) promptPrograms(bc *engine.BotContext) {
	setStep(bc, stepPrograms)
	msg := fill(ttext(bc, "coach.ask.programs", defaultAskPrograms),
		"level", pStr(profileOf(bc), "level"),
		"done", labelProgramsDone,
		"skip", labelProgramsSkip)
	bc.ReplyKBD(msg, programsRows)
}

// finishPrograms leaves the media step: health is next during onboarding,
// the summary when the user is only fixing a field.
func (t *Template) finishPrograms(bc *engine.BotContext) {
	if pStr(profileOf(bc), "health") == "" {
		setStep(bc, stepHealth)
		t.prompt(bc, stepHealth)
		return
	}
	t.showSummary(bc)
}

// mediaOf extracts the file identity from a Telegram photo/document message.
func mediaOf(msg *telegram.Message) (fileID, name, mime string, size int64, ok bool) {
	if id := msg.PhotoFileID(); id != "" {
		// Telegram always re-encodes photos as JPEG.
		return id, "photo.jpg", "image/jpeg", 0, true
	}
	if len(msg.Document) == 0 {
		return "", "", "", 0, false
	}
	var doc struct {
		FileID   string `json:"file_id"`
		FileName string `json:"file_name"`
		MimeType string `json:"mime_type"`
		FileSize int64  `json:"file_size"`
	}
	if err := json.Unmarshal(msg.Document, &doc); err != nil || doc.FileID == "" {
		return "", "", "", 0, false
	}
	mime = normalizeMime(doc.MimeType)
	name = doc.FileName
	if name == "" {
		switch mime {
		case "application/pdf":
			name = "previous_plan.pdf"
		default:
			name = "previous_plan"
		}
	}
	// Clients (and Telegram itself) often send documents as
	// application/octet-stream; fall back to the filename extension.
	if mime == "" || mime == "application/octet-stream" {
		mime = mimeFromName(name)
	}
	return doc.FileID, name, mime, doc.FileSize, true
}

func normalizeMime(mime string) string {
	mime = strings.ToLower(strings.TrimSpace(mime))
	if i := strings.Index(mime, ";"); i > 0 {
		mime = strings.TrimSpace(mime[:i])
	}
	return mime
}

// sniffProgramMime detects the type from the bytes themselves. Telegram
// clients sometimes send programs as application/octet-stream with a generic
// name ("unnamed"), so the payload is the last reliable signal.
func sniffProgramMime(data []byte) string {
	switch {
	case bytes.HasPrefix(data, []byte("%PDF-")):
		return "application/pdf"
	case len(data) >= 3 && data[0] == 0xFF && data[1] == 0xD8 && data[2] == 0xFF:
		return "image/jpeg"
	case bytes.HasPrefix(data, []byte("\x89PNG\r\n\x1a\n")):
		return "image/png"
	case len(data) >= 12 && string(data[0:4]) == "RIFF" && string(data[8:12]) == "WEBP":
		return "image/webp"
	}
	return ""
}

// mimeFromName infers the content type of the program files we accept.
func mimeFromName(name string) string {
	ext := strings.ToLower(name)
	if i := strings.LastIndex(ext, "."); i >= 0 {
		ext = ext[i:]
	}
	switch ext {
	case ".pdf":
		return "application/pdf"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".png":
		return "image/png"
	case ".webp":
		return "image/webp"
	}
	return ""
}

func programMimeOK(mime string) bool {
	switch mime {
	case "application/pdf", "image/jpeg", "image/png", "image/webp":
		return true
	}
	return false
}

// HandleMedia consumes photos/PDFs of old workout programs and stores a model
// summary of each so the plan can build on the user's real history. It works
// during onboarding (stepPrograms) and later during «اصلاح برنامه» or from the
// main menu, appending to the same training history.
func (t *Template) HandleMedia(bc *engine.BotContext, msg *telegram.Message) bool {
	if !enabled(bc) {
		bc.Reply(ttext(bc, "coach.disabled", "این بات فعلاً غیرفعاله."))
		return true
	}
	step := stepOf(bc)
	plan, _ := stateData(bc)["plan"].(string)
	if step != stepPrograms && step != stepRevision &&
		!(step == stepMain && strings.TrimSpace(plan) != "") {
		bc.ReplyKBD(ttext(bc, "coach.programs.wrongstep", defaultProgWrongStep), mainRows(bc))
		return true
	}
	rows := mainRows(bc)
	switch step {
	case stepPrograms:
		rows = programsRows
	case stepRevision:
		rows = revisionRowsFor(bc)
	}
	fileID, name, mime, size, ok := mediaOf(msg)
	if !ok {
		bc.ReplyKBD(ttext(bc, "coach.programs.badtype", defaultProgBadType), rows)
		return true
	}
	known := programMimeOK(mime)
	if !known && mime != "" && mime != "application/octet-stream" {
		log.Printf("[coach] reject media name=%q mime=%q", name, mime)
		bc.ReplyKBD(ttext(bc, "coach.programs.badtype", defaultProgBadType), rows)
		return true
	}
	if size > maxProgramBytes {
		bc.ReplyKBD(ttext(bc, "coach.programs.toobig", defaultProgTooBig), rows)
		return true
	}
	if step == stepPrograms && sessionPrograms(bc) >= maxProgramFiles {
		bc.ReplyKBD(fill(ttext(bc, "coach.programs.limit", defaultProgLimit),
			"done", labelProgramsDone), rows)
		return true
	}
	fetch, _ := bc.Data["fileFetcher"].(engine.FileFetcher)
	if fetch == nil {
		log.Printf("[coach] no fileFetcher injected; cannot read %s", name)
		bc.ReplyKBD(fill(ttext(bc, "coach.programs.error", defaultProgError),
			"done", labelProgramsDone), rows)
		return true
	}
	botID, err := uuid.Parse(bc.BotID)
	if err != nil {
		log.Printf("[coach] bad bot id: %v", err)
		return true
	}
	data, ctype, err := fetch(context.Background(), botID, bc.Platform, fileID)
	if err != nil {
		log.Printf("[coach] download %s: %v", name, err)
		bc.ReplyKBD(fill(ttext(bc, "coach.programs.error", defaultProgError),
			"done", labelProgramsDone), rows)
		return true
	}
	if !known {
		m := normalizeMime(ctype)
		if !programMimeOK(m) {
			m = sniffProgramMime(data)
		}
		if !programMimeOK(m) {
			log.Printf("[coach] reject download name=%q ctype=%q bytes=%d", name, ctype, len(data))
			bc.ReplyKBD(ttext(bc, "coach.programs.badtype", defaultProgBadType), rows)
			return true
		}
		mime = m
	}
	summary, err := t.analyzeProgram(bc, data, mime, name)
	if err != nil {
		log.Printf("[coach] analyze %s: %v", name, err)
		bc.ReplyKBD(fill(ttext(bc, "coach.programs.error", defaultProgError),
			"done", labelProgramsDone), rows)
		return true
	}
	addPrevProgramEntry(bc, name, summary)
	switch step {
	case stepPrograms:
		incSessionPrograms(bc)
		bc.ReplyKBD(fill(ttext(bc, "coach.programs.received", defaultProgReceived),
			"n", name,
			"count", faDigits(len(prevPrograms(bc))),
			"done", labelProgramsDone), programsRows)
	case stepRevision:
		stateData(bc)["revision_media"] = true
		bc.SaveState()
		bc.ReplyKBD(fill(ttext(bc, "coach.file.rev.saved", defaultFileRevSaved),
			"n", name, "apply", labelApplyHistory), revisionRowsFor(bc))
	default:
		bc.ReplyKBD(fill(ttext(bc, "coach.file.main.saved", defaultFileMainSaved),
			"n", name), mainRows(bc))
	}
	return true
}

const extractProgramPrompt = `تو دستیار یک مربی ورزشی حرفه‌ای هستی. کاربر عکس یا PDF برنامهٔ تمرینی قبلی‌اش را فرستاده است.
وظیفه: فقط اطلاعات همین برنامه را از فایل استخراج کن؛ چیزی از خودت اضافه نکن.

خروجی فارسی و کوتاه (حداکثر ۱۲۰۰ کاراکتر) با این ساختار:
• نام/نوع برنامه و تعداد روز در هفته
• تقسیم روزها (مثلاً سینه/پشت/پا) و حرکات هر روز با ست/تکرار/وزنه اگر خوانا بود
• سطح شدت و مدت اجرا اگر مشخص است
• آسیب‌ها، محدودیت‌ها یا یادداشت‌های مربی

اگر فایل خوانا نیست یا برنامهٔ تمرینی نیست، فقط بنویس: «فایل خوانا نبود».
هیچ تشخیص یا توصیهٔ پزشکی نده و عددی از خودت نساز.`

// analyzeProgram sends one uploaded file to the model and returns its compact
// summary. Images go as image_url (inline base64) to the coach model; PDFs use
// the OpenRouter file block, which only some gateway models accept, so they go
// to the dedicated document model when one is configured.
func (t *Template) analyzeProgram(bc *engine.BotContext, data []byte, mime, name string) (string, error) {
	client := coachLLM(bc)
	if mime == "application/pdf" {
		if doc := fileLLM(bc); doc != nil && doc.Enabled() {
			client = doc
		}
	}
	if client == nil || !client.Enabled() {
		return "", errors.New("llm not configured")
	}
	b64 := base64.StdEncoding.EncodeToString(data)
	var part llm.Part
	if mime == "application/pdf" {
		part = llm.Part{Type: "file", File: &llm.FileData{
			Filename: name,
			FileData: "data:application/pdf;base64," + b64,
		}}
	} else {
		part = llm.Part{Type: "image_url", ImageURL: &llm.ImageURL{
			URL: "data:" + mime + ";base64," + b64,
		}}
	}
	out, err := client.Chat(context.Background(), extractProgramPrompt, []llm.Message{{
		Role:  "user",
		Parts: []llm.Part{{Type: "text", Text: "این برنامهٔ تمرینی قبلی من است."}, part},
	}})
	if err != nil {
		return "", err
	}
	out = strings.TrimSpace(sanitizePlan(out))
	if out == "" {
		return "", errors.New("empty extraction")
	}
	if r := []rune(out); len(r) > 1500 {
		out = string(r[:1500])
	}
	return out, nil
}

// answer stores a field and advances (or returns to the summary while editing).
func (t *Template) answer(bc *engine.BotContext, key string, value any) {
	setField(bc, key, value)
	step := fieldStep(key)
	// Intermediate/advanced users almost always have an old program; ask for a
	// photo/PDF once so the new plan can build on what already worked.
	wantsPrograms := key == "level" && needsPrograms(fmt.Sprint(value)) && !programsAsked(bc)
	if isEditing(bc) {
		if wantsPrograms {
			setProgramsAsked(bc, true)
			t.promptPrograms(bc)
			return
		}
		setEditing(bc, false)
		t.showSummary(bc)
		return
	}
	if wantsPrograms {
		setProgramsAsked(bc, true)
		t.promptPrograms(bc)
		return
	}
	next := nextStep(step)
	if next == stepSummary {
		t.showSummary(bc)
		return
	}
	setStep(bc, next)
	t.prompt(bc, next)
}

func (t *Template) answerNumber(bc *engine.BotContext, key, text string, min, max int, label, example string) {
	f, ok := parseNumber(text)
	n := int(f)
	if !ok || n < min || n > max {
		t.invalidNumber(bc, label, min, max, example)
		return
	}
	t.answer(bc, key, n)
}

func (t *Template) invalidNumber(bc *engine.BotContext, label string, min, max int, example string) {
	msg := fill(ttext(bc, "coach.invalid.number", defaultInvalidNumber),
		"field", label,
		"min", strconv.Itoa(min),
		"max", strconv.Itoa(max),
		"example", example)
	bc.ReplyKBD(msg, [][]string{{labelHome}})
}

func fieldStep(key string) string {
	switch key {
	case "gender":
		return stepGender
	case "age":
		return stepAge
	case "height":
		return stepHeight
	case "weight":
		return stepWeight
	case "goal":
		return stepGoal
	case "activity":
		return stepActivity
	case "days":
		return stepDays
	case "equipment":
		return stepEquipment
	case "sport":
		return stepSport
	case "level":
		return stepLevel
	case "health":
		return stepHealth
	}
	return stepSummary
}

func nextStep(step string) string {
	order := []string{stepGender, stepAge, stepHeight, stepWeight, stepGoal,
		stepActivity, stepDays, stepEquipment, stepSport, stepLevel, stepHealth, stepSummary}
	for i, s := range order {
		if s == step {
			return order[i+1]
		}
	}
	return stepSummary
}

func (t *Template) showSummary(bc *engine.BotContext) {
	setEditing(bc, false)
	setStep(bc, stepSummary)
	p := profileOf(bc)
	prev := "—"
	if n := len(prevPrograms(bc)); n > 0 {
		prev = fmt.Sprintf("%s فایل تحلیل شد", faDigits(n))
	}
	msg := fill(ttext(bc, "coach.summary", defaultSummary),
		"gender", pStr(p, "gender"),
		"age", strconv.Itoa(pInt(p, "age")),
		"height", strconv.Itoa(pInt(p, "height")),
		"weight", pWeight(p),
		"goal", pStr(p, "goal"),
		"activity", pStr(p, "activity"),
		"days", strconv.Itoa(pInt(p, "days")),
		"equipment", pStr(p, "equipment"),
		"sport", pStr(p, "sport"),
		"level", pStr(p, "level"),
		"prev", prev,
		"health", pStr(p, "health"))
	bc.ReplyKBD(msg, summaryRows)
}

func (t *Template) handleSummary(bc *engine.BotContext, text string) {
	switch text {
	case labelConfirm:
		t.generate(bc, "", false)
	case labelEditProfile:
		t.showEditMenu(bc)
	case labelRestart, labelNewPlan:
		t.resetOnboarding(bc)
	default:
		bc.ReplyKBD(ttext(bc, "coach.invalid.choice", defaultInvalidChoice), summaryRows)
	}
}

func (t *Template) showEditMenu(bc *engine.BotContext) {
	setEditing(bc, false)
	setStep(bc, stepEdit)
	bc.ReplyKBD(ttext(bc, "coach.edit.menu", defaultEditMenu), editRows)
}

func (t *Template) handleEdit(bc *engine.BotContext, text string) {
	for _, f := range editFieldSteps {
		if text == f.label {
			setEditing(bc, true)
			setStep(bc, f.step)
			t.prompt(bc, f.step)
			return
		}
	}
	// Accept the bare field name too («قد» instead of «📏 قد»).
	for _, f := range editFieldSteps {
		name := strings.TrimSpace(strings.TrimLeft(f.label, "👤🎂📏⚖️🎯🚶📅🏋️🏅📊🩺 "))
		if text == name {
			setEditing(bc, true)
			setStep(bc, f.step)
			t.prompt(bc, f.step)
			return
		}
	}
	bc.ReplyKBD(ttext(bc, "coach.invalid.choice", defaultInvalidChoice), editRows)
}

// --- main menu / plan / revision ---

func (t *Template) showMain(bc *engine.BotContext) {
	setStep(bc, stepMain)
	text := ttext(bc, "coach.main", defaultMain)
	if len(ensureMembers(bc)) > 1 {
		text = fill(ttext(bc, "coach.main.member", defaultMainMember), "member", activeMemberName(bc)) + "\n\n" + text
	}
	bc.ReplyKBD(text, mainRows(bc))
}

func mainRows(bc *engine.BotContext) [][]string {
	var base [][]string
	if plan, _ := stateData(bc)["plan"].(string); strings.TrimSpace(plan) != "" {
		base = mainPlanRows
	} else if profileComplete(profileOf(bc)) {
		base = mainReadyRows
	} else {
		base = mainStartRows
	}
	rows := make([][]string, 0, len(base)+1)
	rows = append(rows, base...)
	if len(prevProgramEntries(bc)) > 0 || len(planEntries(bc)) > 0 {
		rows = append(rows, []string{labelHistory})
	}
	return rows
}

func (t *Template) showPlanOrPrompt(bc *engine.BotContext) {
	if plan, _ := stateData(bc)["plan"].(string); strings.TrimSpace(plan) != "" {
		t.sendPlan(bc, plan)
		return
	}
	if profileComplete(profileOf(bc)) {
		t.generate(bc, "", false)
		return
	}
	t.resumeOnboarding(bc)
}

func (t *Template) sendPlan(bc *engine.BotContext, plan string) {
	setStep(bc, stepMain)
	t.sendPlanChunks(bc, plan)
	bc.ReplyKBD(ttext(bc, "coach.plan.ready", defaultPlanReady), mainRows(bc))
}

func (t *Template) sendPlanChunks(bc *engine.BotContext, plan string) {
	title := fill(ttext(bc, "coach.plan.title", defaultPlanTitle),
		"sport", pStr(profileOf(bc), "sport"))
	text := strings.TrimSpace(memberPlanTitle(bc, title) + "\n\n" + plan)
	for _, chunk := range splitMessage(text, 3800) {
		bc.Reply(chunk)
	}
}

func (t *Template) handleMain(bc *engine.BotContext, text string) {
	plan, _ := stateData(bc)["plan"].(string)
	switch text {
	case labelMyPlan:
		// With more than one person the user must say whose plan they want;
		// a single-member chat keeps the old one-tap behavior.
		if len(ensureMembers(bc)) > 1 {
			t.showPlanChooser(bc)
			return
		}
		t.showPlanOrPrompt(bc)
	case labelMembers:
		t.showMembers(bc)
	case labelEditPlan:
		t.askRevision(bc)
	case labelNewPlan:
		// «برنامه جدید» reuses the current profile so a paid plan does not
		// force re-answering everything; quota is checked at generation.
		// The separate «شروع از نو» button is the full reset.
		if profileComplete(profileOf(bc)) {
			t.generate(bc, "", false)
			return
		}
		t.resetOnboarding(bc)
	case labelRestart:
		t.resetOnboarding(bc)
	case labelEditProfile:
		t.showEditMenu(bc)
	case labelBuildPlan, labelStartAnswers:
		t.resumeOnboarding(bc)
	case labelHelp:
		t.sendHelp(bc)
	case labelImages:
		t.showExerciseImages(bc)
	case labelProfile:
		t.showProfile(bc)
	case labelAccount:
		t.showAccount(bc)
	default:
		// Free text after a plan is treated as a revision request, which is
		// exactly how users ask for «فشار خون دارم» adjustments.
		if strings.TrimSpace(plan) != "" {
			t.generate(bc, text, true)
			return
		}
		bc.ReplyKBD(ttext(bc, "coach.unknown", defaultUnknown), mainRows(bc))
	}
}

// showHistory prints the analysed old programs and the generated plans so the
// user can see what the coach has saved about them.
func (t *Template) showHistory(bc *engine.BotContext) {
	setStep(bc, stepMain)
	prev := prevProgramEntries(bc)
	plans := planEntries(bc)
	if len(prev) == 0 && len(plans) == 0 {
		bc.ReplyKBD(ttext(bc, "coach.history.empty", defaultHistoryEmpty), mainRows(bc))
		return
	}
	var b strings.Builder
	b.WriteString(ttext(bc, "coach.history.title", defaultHistoryTitle))
	b.WriteString("\n")
	if len(prev) > 0 {
		b.WriteString("\n" + ttext(bc, "coach.history.prev", defaultHistoryPrev) + "\n")
		for i, e := range prev {
			name, _ := e["name"].(string)
			if strings.TrimSpace(name) == "" {
				name = "فایل"
			}
			fmt.Fprintf(&b, "\n%d) %s — %s\n", i+1, historyDate(e), name)
			summary, _ := e["summary"].(string)
			b.WriteString(strings.TrimSpace(summary))
			b.WriteString("\n")
		}
	}
	if len(plans) > 0 {
		b.WriteString("\n" + ttext(bc, "coach.history.plans", defaultHistoryPlans) + "\n")
		for i, e := range plans {
			kind, _ := e["kind"].(string)
			label := ttext(bc, "coach.history.plan_new", defaultPlanNewKind)
			if kind == "revision" {
				label = ttext(bc, "coach.history.plan_rev", defaultPlanRevKind)
			}
			fmt.Fprintf(&b, "\n%d) %s — %s\n", i+1, historyDate(e), label)
			if note, _ := e["note"].(string); strings.TrimSpace(note) != "" {
				fmt.Fprintf(&b, "درخواست: %s\n", strings.TrimSpace(note))
			}
		}
	}
	for _, chunk := range splitMessage(strings.TrimSpace(b.String()), 3800) {
		bc.Reply(chunk)
	}
	bc.ReplyKBD(ttext(bc, "coach.main", defaultMain), mainRows(bc))
}

// showProfile prints the saved profile so the user can check what the coach
// knows about them without starting an edit.
func (t *Template) showProfile(bc *engine.BotContext) {
	setStep(bc, stepMain)
	p := profileOf(bc)
	if !profileComplete(p) {
		bc.ReplyKBD(ttext(bc, "coach.profile.empty", defaultProfileEmpty), mainRows(bc))
		return
	}
	msg := fill(ttext(bc, "coach.profile", defaultProfile),
		"gender", pStr(p, "gender"),
		"age", faDigits(pInt(p, "age")),
		"height", faDigits(pInt(p, "height")),
		"weight", faDigitsStr(pWeight(p)),
		"goal", pStr(p, "goal"),
		"activity", pStr(p, "activity"),
		"days", faDigits(pInt(p, "days")),
		"equipment", pStr(p, "equipment"),
		"sport", pStr(p, "sport"),
		"level", pStr(p, "level"),
		"health", pStr(p, "health"))
	if len(membersOf(bc)) > 1 {
		msg = "👤 " + activeMemberName(bc) + "\n\n" + msg
	}
	bc.ReplyKBD(msg, [][]string{{labelEditProfile}, {labelMembers, labelAccount, labelHome}})
}

// showAccount prints the subscription status: free plans left, purchased plan
// credits and the revision allowance of the current plan. The same screen is
// the upgrade point: the live prices and the two purchase buttons ride on it,
// so a user never has to burn the free quota first to find the paywall.
func (t *Template) showAccount(bc *engine.BotContext) {
	setStep(bc, stepMain)
	hasPlan := true
	key, def := "coach.account", defaultAccount
	if plan, _ := stateData(bc)["plan"].(string); strings.TrimSpace(plan) == "" {
		key, def = "coach.account.noplan", defaultAccountNoPlan
		hasPlan = false
	}
	planPrice := bc.PriceInt("coach_plan_price", 250000)
	packSize := bc.PriceInt("coach_revision_pack_size", 10)
	revPrice := bc.PriceInt("coach_revision_pack_price", 150000)
	msg := fill(ttext(bc, key, def),
		"free", faDigits(freePlansLeft(bc)),
		"credits", faDigits(quotaInt(bc, "plan_credits")),
		"used", faDigits(revisionsUsed(bc)),
		"limit", faDigits(revisionLimit(bc)),
		"left", faDigits(revisionsLeft(bc)),
		"extra", faDigits(quotaInt(bc, "revision_credits")),
		"plans", faDigits(quotaInt(bc, "total_plans")))
	if len(membersOf(bc)) > 1 {
		msg = "👤 " + activeMemberName(bc) + "\n\n" + msg
	}
	// The upgrade section quotes the base allowance, not the current limit:
	// revision credits are a purchase, so calling them free would be a lie.
	upKey, upDef := "coach.account.upgrade", defaultAccountUpgrade
	if !hasPlan {
		upKey, upDef = "coach.account.upgrade.noplan", defaultAccountUpNoPl
	}
	msg += "\n\n" + fill(ttext(bc, upKey, upDef),
		"free_plans", faDigits(freePlansLeft(bc)),
		"revisions", faDigits(bc.PriceInt("coach_max_revisions", 2)),
		"plan_price", formatToman(planPrice),
		"pack_size", faDigits(packSize),
		"revision_price", formatToman(revPrice))
	rows := [][]engine.InlineButton{
		{{Label: "💳 خرید برنامهٔ جدید — " + formatToman(planPrice) + " تومان",
			Callback: "act:coach:buy:plan"}},
	}
	// A revision pack only makes sense once there is a plan to revise.
	if hasPlan {
		rows = append(rows, []engine.InlineButton{
			{Label: "✏️ خرید " + faDigits(packSize) + " اصلاح — " + formatToman(revPrice) + " تومان",
				Callback: "act:coach:buy:revisions"},
		})
	}
	rows = append(rows, []engine.InlineButton{{Label: labelHome, Callback: "act:coach:home"}})
	bc.ReplyInline(msg, rows)
}

// showExerciseImages sends one photo per movement, each with its own caption.
// Telegram only shows the first caption of a media group, so individual
// photos keep every movement's name visibly attached to its picture.
func (t *Template) showExerciseImages(bc *engine.BotContext) {
	plan, _ := stateData(bc)["plan"].(string)
	if strings.TrimSpace(plan) == "" {
		bc.ReplyKBD(ttext(bc, "coach.no.plan", defaultNoPlan), mainRows(bc))
		return
	}
	refs := exerciseImagesForPlan(plan)
	if len(refs) == 0 {
		bc.ReplyKBD(ttext(bc, "coach.images.empty", defaultImagesEmpty), mainRows(bc))
		return
	}
	bc.Reply(fill(ttext(bc, "coach.images.title", defaultImagesTitle),
		"n", faDigitsStr(strconv.Itoa(len(refs)))))
	for i, r := range refs {
		caption := fmt.Sprintf("%s) %s (%s)", faDigitsStr(strconv.Itoa(i+1)), r.FA, r.EN)
		// Untracked: the coach uses replace-view navigation, and tracked photos
		// would delete each other (and the plan) as the burst progresses.
		if bc.SendPhotoUntracked(bc.ChatID, r.URL, caption) == nil {
			bc.Reply(caption)
		}
		// Space the photos out so Telegram doesn't turn them into a burst
		// (or a 429 that would degrade them to text cards).
		if i < len(refs)-1 {
			time.Sleep(400 * time.Millisecond)
		}
	}
	bc.ReplyKBD(ttext(bc, "coach.main", defaultMain), mainRows(bc))
}

func historyDate(e map[string]any) string {
	s, _ := e["at"].(string)
	if ts, err := time.Parse(time.RFC3339, s); err == nil {
		return faDigitsStr(ts.Local().Format("2006/01/02 15:04"))
	}
	return "—"
}

// HandleAction serves the coach's inline buttons (payment verify / home).
func (t *Template) HandleAction(bc *engine.BotContext, action string) bool {
	// Every «👥 افراد» button shares one prefix and is routed separately so the
	// switch below stays about the coach's own flows.
	if strings.HasPrefix(action, "coach:member") {
		return t.handleMemberAction(bc, action)
	}
	switch action {
	case "coach:home":
		t.showMain(bc)
		return true
	case "coach:history":
		t.showHistory(bc)
		return true
	case "coach:pay:verify":
		t.verifyCoachPayment(bc)
		return true
	case "coach:buy:plan":
		t.buyPlanFromAccount(bc)
		return true
	case "coach:buy:revisions":
		t.buyRevisionPackFromAccount(bc)
		return true
	}
	return false
}

func (t *Template) verifyCoachPayment(bc *engine.BotContext) {
	svc := coachPaySvc(bc)
	botID, ok := coachBotUUID(bc)
	if svc == nil || !ok {
		bc.Reply(ttext(bc, "coach.pay.unavailable", defaultPayUnavailable))
		return
	}
	if err := svc.VerifyLatestPending(context.Background(), botID, bc.UserID); err != nil {
		bc.Reply(ttext(bc, "coach.pay.not_verified", defaultPayNotVerified))
		return
	}
	// Do not SaveState a stale snapshot here: the credit was written by the
	// payment service, so refresh the in-memory state before replying.
	bc.ReloadState()
	bc.ReplyKBD(ttext(bc, "coach.pay.verified", defaultPayVerified), mainRows(bc))
}

func (t *Template) askRevision(bc *engine.BotContext) {
	if plan, _ := stateData(bc)["plan"].(string); strings.TrimSpace(plan) == "" {
		bc.ReplyKBD(ttext(bc, "coach.no.plan", defaultNoPlan), mainRows(bc))
		return
	}
	clearRevisionDraft(bc)
	setStep(bc, stepRevision)
	msg := fill(ttext(bc, "coach.ask.revision", defaultAskRevision), "apply", labelApplyHistory)
	bc.ReplyKBD(msg, revisionRowsFor(bc))
}

// revisionRowsFor adds the "apply saved history" button once the user has
// uploaded at least one old program.
func revisionRowsFor(bc *engine.BotContext) [][]string {
	rows := [][]string{}
	if len(prevPrograms(bc)) > 0 {
		rows = append(rows, []string{labelApplyHistory})
	}
	rows = append(rows, []string{labelHistory}, []string{labelBack})
	return rows
}

// revisionMediaSeen reports whether the user uploaded a file in this revision
// session. Typed text then waits for the apply button instead of generating.
func revisionMediaSeen(bc *engine.BotContext) bool {
	b, _ := stateData(bc)["revision_media"].(bool)
	return b
}

func revisionNote(bc *engine.BotContext) string {
	s, _ := stateData(bc)["revision_note"].(string)
	return strings.TrimSpace(s)
}

func clearRevisionDraft(bc *engine.BotContext) {
	data := stateData(bc)
	delete(data, "revision_note")
	delete(data, "revision_media")
	bc.SaveState()
}

func (t *Template) retry(bc *engine.BotContext) {
	data := stateData(bc)
	if pending, _ := data["pending"].(string); pending == "revise" {
		revision, _ := data["revision"].(string)
		t.generate(bc, revision, true)
		return
	}
	t.generate(bc, "", false)
}

// --- LLM generation ---

const systemPrompt = `تو یک مربی ورزشی حرفه‌ای و فارسی‌زبان هستی. وظیفه‌ات نوشتن برنامهٔ تمرینی شخصی‌سازی‌شده، ایمن و قابل اجراست.

قوانین سخت:
- فقط از اطلاعاتی که کاربر داده استفاده کن. عدد، سابقه یا ادعای پزشکی از خودت نساز.
- برنامه را کامل و روزبه‌روز بنویس: گرم‌کردن، حرکات اصلی با ست/تکرار/استراحت، و سردکردن.
- اگر کاربر بیماری، آسیب یا محدودیت دارد، حرکات پرخطر را حذف یا با گزینهٔ ایمن‌تر جایگزین کن و صریح بگو که قبل از شروع با پزشک هماهنگ کند.
- هیچ‌وقت تشخیص پزشکی نده و هیچ دارو یا درمانی تجویز نکن.
- اگر تجهیزات کاربر محدود است، جایگزین‌های بدون تجهیزات بده.
- اگر «برنامه‌های قبلی کاربر» در ورودی هست، آن‌ها را جدی بگیر: ساختار و حرکاتی که جواب داده را حفظ کن، ضعف‌ها و عدم‌تعادل‌ها را اصلاح کن و برنامه را روی همان سابقه بساز. چیزی که در فایل نبوده را به کاربر نسبت نده.
- پاسخ را فارسی روان و متنی بنویس؛ از جدول مارک‌داون استفاده نکن. از خط جدید، بولت ساده (•) و ایموجی کم استفاده کن.
- برنامه حداکثر حدود ۳۵۰۰ کاراکتر باشد تا در تلگرام جا شود.
- اگر کاربر درخواست اصلاح داده، کل برنامه را با اعمال آن اصلاح از نو بنویس و در یک خط کوتاه بگو چه چیزی عوض شد.
- در پایان یک نکتهٔ ایمنی و یک پیشنهاد کوتاه برای پیگیری بده.`

func buildPrompt(bc *engine.BotContext, revision string, isRevision bool) string {
	p := profileOf(bc)
	planDays := bc.PriceInt("coach_plan_days", 7)
	plan, _ := stateData(bc)["plan"].(string)

	var b strings.Builder
	b.WriteString("مشخصات کاربر:\n")
	fmt.Fprintf(&b, "- جنسیت: %s\n", pStr(p, "gender"))
	fmt.Fprintf(&b, "- سن: %d سال\n", pInt(p, "age"))
	fmt.Fprintf(&b, "- قد: %d سانتی‌متر\n", pInt(p, "height"))
	fmt.Fprintf(&b, "- وزن: %s کیلوگرم\n", pWeight(p))
	fmt.Fprintf(&b, "- هدف: %s\n", pStr(p, "goal"))
	fmt.Fprintf(&b, "- سطح فعالیت روزانه: %s\n", pStr(p, "activity"))
	fmt.Fprintf(&b, "- تعداد روز تمرین در هفته: %d\n", pInt(p, "days"))
	fmt.Fprintf(&b, "- تجهیزات: %s\n", pStr(p, "equipment"))
	fmt.Fprintf(&b, "- ورزش انتخابی: %s\n", pStr(p, "sport"))
	fmt.Fprintf(&b, "- سطح تجربه: %s\n", pStr(p, "level"))
	fmt.Fprintf(&b, "- وضعیت سلامت و محدودیت‌ها: %s\n", pStr(p, "health"))
	fmt.Fprintf(&b, "\nبرنامه باید برای %d روز طراحی شود و دقیقاً روی روزهای تمرین انتخابی کاربر (%d روز در هفته) تقسیم شود.\n", planDays, pInt(p, "days"))

	// Keep the prompt small: on a revision the current plan already contains
	// the old history, so only files uploaded after that plan are sent again.
	prev := promptPrevious(bc, isRevision)
	if len(prev) > 0 {
		if isRevision {
			b.WriteString("\nفایل‌های جدیدی که بعد از برنامهٔ فعلی فرستاده شده:\n")
		} else {
			b.WriteString("\nبرنامه‌های قبلی کاربر (از روی عکس/PDF تحلیل شده):\n")
		}
		for i, item := range prev {
			fmt.Fprintf(&b, "--- فایل %d ---\n%s\n", i+1, item)
		}
		b.WriteString("این سابقه را مبنا بگیر: نقاط قوت را نگه دار، ضعف/عدم‌تعادل را اصلاح کن و در یک خط تفاوت برنامه را بگو. اگر با محدودیت سلامت تناقض داشت، ایمنی مقدم است.\n")
	}

	if isRevision {
		b.WriteString("\nبرنامهٔ فعلی:\n")
		b.WriteString(plan)
		b.WriteString("\n\nدرخواست اصلاح کاربر:\n")
		b.WriteString(strings.TrimSpace(revision))
		b.WriteString("\n\nلطفاً برنامه را کامل و از نو با اعمال این اصلاح بنویس. اگر درخواست کاربر با اطلاعات بدنی یا ایمنی تناقض دارد، در یک جمله توضیح بده و ایمن‌ترین جایگزین را انتخاب کن.")
	} else {
		b.WriteString("\nلطفاً یک برنامهٔ کامل، روزبه‌روز و قابل اجرا بساز. برای شروع، هدف کلی و تعداد جلسات را مشخص کن؛ برای هر روز تمرین، حرکات و حجم مناسب سطح کاربر را بنویس.")
	}
	return b.String()
}

func (t *Template) generate(bc *engine.BotContext, revision string, isRevision bool) {
	p := profileOf(bc)
	if !profileComplete(p) {
		t.resumeOnboarding(bc)
		return
	}

	data := stateData(bc)

	// --- quota gate -------------------------------------------------------
	// refund restores the consumed counter when the model call fails, so a
	// retry never charges the user twice for one plan/revision.
	refund := func() {}
	if isRevision {
		if revisionsUsed(bc) >= revisionLimit(bc) {
			delete(data, "pending")
			delete(data, "revision")
			bc.SaveState()
			t.offerRevisionPurchase(bc)
			return
		}
		used := revisionsUsed(bc) + 1
		setRevisionsUsed(bc, used)
		refund = func() { setRevisionsUsed(bc, revisionsUsed(bc)-1) }
	} else {
		switch {
		case freePlansLeft(bc) > 0:
			addQuota(bc, "free_plans_used", 1)
			refund = func() { addQuota(bc, "free_plans_used", -1) }
		case quotaInt(bc, "plan_credits") > 0:
			addQuota(bc, "plan_credits", -1)
			refund = func() { addQuota(bc, "plan_credits", 1) }
		default:
			delete(data, "pending")
			delete(data, "revision")
			bc.SaveState()
			t.offerPlanPurchase(bc)
			return
		}
	}

	if isRevision {
		data["pending"] = "revise"
		data["revision"] = strings.TrimSpace(revision)
	} else {
		data["pending"] = "generate"
		delete(data, "revision")
	}
	delete(data, "revision_note")
	delete(data, "revision_media")
	bc.SaveState()

	client := coachLLM(bc)
	if client == nil || !client.Enabled() {
		refund()
		setStep(bc, stepError)
		bc.ReplyKBD(ttext(bc, "coach.llm.disabled", defaultLLMDisabled), errorRows)
		return
	}

	setStep(bc, stepGenerating)
	bc.Reply(fill(ttext(bc, "coach.generating", defaultGenerating),
		"sport", pStr(p, "sport")))

	out, err := client.Chat(context.Background(), systemPrompt, []llm.Message{{
		Role:    "user",
		Content: buildPrompt(bc, revision, isRevision),
	}})
	if err != nil {
		log.Printf("[coach] llm: %v", err)
		refund()
		setStep(bc, stepError)
		bc.ReplyKBD(ttext(bc, "coach.llm.error", defaultLLMError), errorRows)
		return
	}
	plan := sanitizePlan(out)
	if plan == "" {
		log.Printf("[coach] llm returned an empty plan")
		refund()
		setStep(bc, stepError)
		bc.ReplyKBD(ttext(bc, "coach.llm.error", defaultLLMError), errorRows)
		return
	}

	data["plan"] = plan
	// Baseline for the next revision: the new plan already reflects every
	// analysed file up to this point, so later prompts only resend newer ones.
	data["plan_prev_count"] = len(prevProgramEntries(bc))
	if !isRevision {
		// every new plan opens a fresh revision budget for this member
		setRevisionsUsed(bc, 0)
	}
	delete(data, "pending")
	delete(data, "revision")

	kind, note := "new", ""
	if isRevision {
		kind, note = "revision", strings.TrimSpace(revision)
	}
	appendPlanHistory(bc, kind, note, plan)
	// lifetime counters for the admin panel (plan_history is capped)
	if isRevision {
		addQuota(bc, "total_revisions", 1)
	} else {
		addQuota(bc, "total_plans", 1)
	}

	setStep(bc, stepMain)
	t.sendPlanChunks(bc, plan)
	bc.ReplyKBD(ttext(bc, "coach.plan.ready", defaultPlanReady), mainRows(bc))
}

// --- parsing ---

var numberRe = regexp.MustCompile(`\d+(?:[.,]\d+)?`)

func normalizeDigits(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= '۰' && r <= '۹':
			b.WriteRune(r - '۰' + '0')
		case r >= '٠' && r <= '٩':
			b.WriteRune(r - '٠' + '0')
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

func parseNumber(s string) (float64, bool) {
	s = strings.ReplaceAll(normalizeDigits(s), "٫", ".")
	// «۷۲/۵» is a common Persian way to write a decimal weight.
	s = strings.ReplaceAll(s, "/", ".")
	m := numberRe.FindString(s)
	if m == "" {
		return 0, false
	}
	m = strings.ReplaceAll(m, ",", ".")
	f, err := strconv.ParseFloat(m, 64)
	if err != nil {
		return 0, false
	}
	return f, true
}

func commandOf(text string) string {
	if !strings.HasPrefix(text, "/") {
		return ""
	}
	if i := strings.Index(text, "@"); i > 0 {
		text = text[:i]
	}
	return strings.ToLower(strings.TrimSpace(text))
}

func parseGender(s string) (string, bool) {
	s = strings.TrimSpace(s)
	switch s {
	case "👨 مرد", "مرد", "آقا", "پسر", "male", "m", "man":
		return "مرد", true
	case "👩 زن", "زن", "خانم", "دختر", "female", "f", "woman":
		return "زن", true
	}
	low := strings.ToLower(s)
	if strings.Contains(low, "مرد") || strings.Contains(low, "آقا") || strings.Contains(low, "male") {
		return "مرد", true
	}
	if strings.Contains(low, "زن") || strings.Contains(low, "خانم") || strings.Contains(low, "female") {
		return "زن", true
	}
	return "", false
}

func parseGoal(s string) (string, bool) {
	s = strings.TrimSpace(s)
	options := []struct {
		value    string
		keywords []string
	}{
		{"کاهش وزن", []string{"کاهش", "لاغری", "چربی", "وزن کم"}},
		{"عضله‌سازی", []string{"عضله", "حجم", "بدنسازی", "قدرت"}},
		{"آمادگی جسمانی", []string{"آمادگی", "تناسب", "سلامت", "انرژی"}},
		{"انعطاف و آرامش", []string{"انعطاف", "یوگا", "آرامش", "استرس"}},
		{"عملکرد ورزشی", []string{"عملکرد", "ورزشی", "مسابقه", "سرعت"}},
	}
	return matchOption(s, options)
}

func parseActivity(s string) (string, bool) {
	s = strings.TrimSpace(s)
	options := []struct {
		value    string
		keywords []string
	}{
		{"خیلی فعال", []string{"خیلی", "کار یدی", "حرفه", "هر روز"}},
		// «نسبتاً فعال» and «کم‌تحرک» both contain «فعال»/«تحرک», so they must
		// be matched before the generic «فعال» keyword.
		{"نسبتاً فعال", []string{"نسبت", "پیاده", "کمی"}},
		{"کم‌تحرک", []string{"کم", "پشت میز", "بی‌تحرک", "بدون فعالیت"}},
		{"فعال", []string{"فعال", "۳ بار", "سه بار", "ورزش"}},
	}
	return matchOption(s, options)
}

func parseEquipment(s string) (string, bool) {
	s = strings.TrimSpace(s)
	options := []struct {
		value    string
		keywords []string
	}{
		{"باشگاه کامل", []string{"باشگاه", "جیم", "دستگاه"}},
		{"دمبل و کش در خانه", []string{"دمبل", "کش", "خانه", "هالتر"}},
		{"فقط وزن بدن", []string{"وزن بدن", "بدون تجهیزات", "هیچ", "فقط بدن"}},
		{"تجهیزات ورزش خاص", []string{"تجهیزات", "دوچرخه", "استخر", "خاص", "توپ"}},
	}
	return matchOption(s, options)
}

func parseLevel(s string) (string, bool) {
	s = strings.TrimSpace(s)
	options := []struct {
		value    string
		keywords []string
	}{
		{"مبتدی", []string{"مبتدی", "شروع", "تازه", "کمتر از"}},
		{"پیشرفته", []string{"پیشرفته", "حرفه", "زیاد", "بیش از ۲"}},
		{"متوسط", []string{"متوسط", "میانه", "حد وسط"}},
	}
	return matchOption(s, options)
}

func matchOption(s string, options []struct {
	value    string
	keywords []string
}) (string, bool) {
	for _, o := range options {
		if s == o.value {
			return o.value, true
		}
	}
	low := strings.ToLower(s)
	for _, o := range options {
		for _, k := range o.keywords {
			if strings.Contains(low, strings.ToLower(k)) {
				return o.value, true
			}
		}
	}
	return "", false
}

// knownSports canonicalises the example buttons and common typed variants.
func parseSport(s string) (string, bool) {
	s = strings.TrimSpace(s)
	if s == "" || len([]rune(s)) > 80 {
		return "", false
	}
	low := strings.ToLower(s)
	aliases := []struct {
		value    string
		keywords []string
	}{
		{"بدنسازی / فیتنس", []string{"بدنساز", "فیتنس", "باشگاه", "bodybuild"}},
		{"دویدن", []string{"دویدن", "روینگ", "run", "jog"}},
		{"شنا", []string{"شنا", "swim"}},
		{"ورزش رزمی", []string{"رزمی", "بوکس", "کاراته", "mma", "کیک", "جودو"}},
		{"یوگا / پیلاتس", []string{"یوگا", "پیلاتس", "yoga", "pilates"}},
		{"کراس‌فیت", []string{"کراس", "crossfit"}},
		{"فوتبال / ورزش تیمی", []string{"فوتبال", "والیبال", "بسکتبال", "تیمی", "futsal"}},
		{"دوچرخه‌سواری", []string{"دوچرخه", "cycling", "bike"}},
		{"پیاده‌روی", []string{"پیاده", "walk"}},
		{"تنیس", []string{"تنیس", "tennis"}},
		{"طناب‌زنی", []string{"طناب", "jump rope"}},
		{"پارکور", []string{"پارکور", "parkour"}},
	}
	for _, a := range aliases {
		if s == a.value {
			return a.value, true
		}
	}
	for _, a := range aliases {
		for _, k := range a.keywords {
			if strings.Contains(low, k) {
				return a.value, true
			}
		}
	}
	// Free text is welcome here — the user may practise a sport we don't list.
	return s, true
}

func parseHealth(s string) (string, bool) {
	s = strings.TrimSpace(s)
	if len([]rune(s)) > 500 {
		return "", false
	}
	// Only an explicit "nothing" answer counts as healthy; a substring check
	// would misread «فشار خون ندارم ولی زانو درد دارم» as no limitation.
	clean := strings.ToLower(strings.Trim(s, " .!?؟،,؛;"))
	switch clean {
	case "-", "ندارم", "هیچ", "سالم", "خیر", "no", "none", "هیچ موردی ندارم", "موردی ندارم":
		return "ندارد", true
	}
	return s, true
}

// --- formatting ---

func sanitizePlan(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.NewReplacer(
		"**", "", "__", "", "`", "",
		"### ", "", "## ", "", "# ", "",
	).Replace(s)
	lines := strings.Split(s, "\n")
	for i, line := range lines {
		t := strings.TrimSpace(line)
		if strings.HasPrefix(t, "* ") {
			lines[i] = "• " + strings.TrimPrefix(t, "* ")
		} else if strings.HasPrefix(t, "- ") {
			lines[i] = "• " + strings.TrimPrefix(t, "- ")
		}
	}
	s = strings.TrimSpace(strings.Join(lines, "\n"))
	if r := []rune(s); len(r) > 12000 {
		s = string(r[:12000])
		if i := strings.LastIndex(s, "\n"); i > 1000 {
			s = s[:i]
		}
	}
	return strings.TrimSpace(s)
}

// splitMessage breaks a long plan on line boundaries, never inside a rune, so
// Persian text is not corrupted and every chunk stays below Telegram's 4096.
func splitMessage(s string, limit int) []string {
	r := []rune(strings.TrimSpace(s))
	var out []string
	for len(r) > limit {
		cut := limit
		for i := limit; i > limit/2; i-- {
			if r[i-1] == '\n' {
				cut = i
				break
			}
		}
		chunk := strings.TrimRight(string(r[:cut]), "\n \t")
		if chunk != "" {
			out = append(out, chunk)
		}
		r = r[cut:]
		for len(r) > 0 && (r[0] == '\n' || r[0] == ' ' || r[0] == '\t') {
			r = r[1:]
		}
	}
	if tail := strings.TrimSpace(string(r)); tail != "" {
		out = append(out, tail)
	}
	return out
}

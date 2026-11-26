package coach

import (
	"strings"
	"testing"
)

func TestExerciseDataLoads(t *testing.T) {
	loadExerciseIndex()
	if len(exerciseIndex) < 200 {
		t.Fatalf("exercise aliases = %d, want a curated index", len(exerciseIndex))
	}
	ids := map[string]bool{}
	for _, a := range exerciseIndex {
		if a.ref.ID == "" || a.ref.FA == "" || a.ref.EN == "" || a.ref.URL == "" {
			t.Fatalf("incomplete exercise entry: %+v", a.ref)
		}
		if !strings.HasPrefix(a.ref.URL, "https://cdn.jsdelivr.net/gh/yuhonas/free-exercise-db@") {
			t.Fatalf("unexpected image host: %s", a.ref.URL)
		}
		ids[a.ref.ID] = true
	}
	if len(ids) < 130 {
		t.Fatalf("distinct exercises = %d, want >= 130", len(ids))
	}
}

func TestMatchExerciseFromPlanLines(t *testing.T) {
	cases := []struct{ segment, want string }{
		{"پرس سینه با هالتر (Barbell Bench Press): ۴ ست × ۸", "Barbell_Bench_Press_-_Medium_Grip"},
		{"پرس سینه دمبل ۴×۱۰", "Dumbbell_Bench_Press"},
		{"پارویی دمبل تک‌دست (Single-Arm Dumbbell Row) ۳×۱۲", "One-Arm_Dumbbell_Row"},
		{"لگ کرل دستگاه (Leg Curl) ۳×۱۵", "Lying_Leg_Curls"},
		{"پلانک جانبی (Side Plank) ۳×۳۰ ثانیه", "Side_Bridge"},
		{"اسکات گابلت دمبل (Goblet Squat) ۳×۱۲", "Goblet_Squat"},
		{"هیپ تراست با هالتر (Barbell Hip Thrust) ۴×۸", "Barbell_Hip_Thrust"},
		{"ساق پا ایستاده (Standing Calf Raise) ۴×۱۵", "Standing_Calf_Raises"},
		{"پشت بازو طناب (Triceps Rope Pushdown) ۳×۱۵", "Triceps_Pushdown_-_Rope_Attachment"},
		{"بالا آوردن پا آویزان (Hanging Leg Raise) ۳×۱۲", "Hanging_Leg_Raise"},
		{"طناب زدن ۵ دقیقه", "Rope_Jumping"},
		// Real-plan aliases that previously resolved to the wrong movement.
		{"۳. فلای سینه کابل از بالا (High to Low): ۳×۱۵", "Incline_Cable_Flye"},
		{"۲. زیربغل قایقی: ۳×۱۲", "Seated_Cable_Rows"},
		{"رومانین ددلیفت ۳×۱۰", "Romanian_Deadlift"},
		{"۷. پشت بازو دمبل بالای سر دو دست ۳×۱۲", "Seated_Triceps_Press"},
		{"۹. جلو بازو سیم‌کش ۳×۱۲", "Standing_Biceps_Cable_Curl"},
		{"۳. فلای سینه کابل ۳×۱۵", "Flat_Bench_Cable_Flyes"},
		{"۴. فیس پول (Face Pull) ۳×۱۵", "Face_Pull"},
		{"۳. زیربغل دمبل یک‌دست روی نیمکت ۳×۱۲", "One-Arm_Dumbbell_Row"},
		{"۷. ابداکتور ماشین (خارج ران) ۳×۱۵", "Thigh_Abductor"},
		{"۸. دیپ روی دستگاه (Assisted) یا شنای الماسی ۳×۱۰", "Dip_Machine"},
		{"کشش ساق ۳۰ ثانیه هر طرف", "Calf_Stretch_Hands_Against_Wall"},
		// The English name must beat a generic Persian heading.
		{"پشت بازو (Rope Extension) ۳×۱۵", "Triceps_Pushdown_-_Rope_Attachment"},
		// Generic body words alone must not become an exercise.
		{"طناب ۲ دقیقه", ""},
		{"ساق ۱۵ تکرار", ""},
		// Headings and rest notes must not produce bogus exercises.
		{"روز ۱: سینه و پشت بازو", ""},
		{"استراحت ۶۰ ثانیه", ""},
		{"گرم کردن: ۵ دقیقه دوچرخه", "Recumbent_Bike"},
	}
	for _, c := range cases {
		got, ok := matchExercise(c.segment)
		if c.want == "" {
			if ok {
				t.Errorf("%q matched %s, want no match", c.segment, got.ID)
			}
			continue
		}
		if !ok {
			t.Errorf("%q did not match, want %s", c.segment, c.want)
			continue
		}
		if got.ID != c.want {
			t.Errorf("%q matched %s, want %s", c.segment, got.ID, c.want)
		}
	}
}

func TestExerciseImagesForPlanDedupesAndKeepsOrder(t *testing.T) {
	plan := `روز ۱ — سینه و پشت بازو
• پرس سینه با هالتر (Barbell Bench Press): ۴×۸
• فلای کابل (Cable Fly): ۳×۱۲
• پرس سینه با هالتر (Barbell Bench Press): ۳×۱۰
روز ۲ — پا
• اسکات گابلت (Goblet Squat): ۳×۱۲`
	refs := exerciseImagesForPlan(plan)
	want := []string{"Barbell_Bench_Press_-_Medium_Grip", "Flat_Bench_Cable_Flyes", "Goblet_Squat"}
	if len(refs) != len(want) {
		t.Fatalf("refs = %d (%+v), want %d", len(refs), refs, len(want))
	}
	for i := range want {
		if refs[i].ID != want[i] {
			t.Errorf("refs[%d] = %s, want %s", i, refs[i].ID, want[i])
		}
	}
}

func TestExerciseImagesOnlyUseMainSection(t *testing.T) {
	plan := `📅 روز ۱ — سینه
گرم‌کردن (۱۰ دقیقه):
• ۷ دقیقه تردمیل
• چرخش شانه ۲۰ بار
حرکات اصلی:
۱. پرس سینه دمبل
۲. فلای سینه کابل از بالا (High to Low)
کاردیو پایانی:
• ۲۵ دقیقه تردمیل
سردکردن:
• کشش سینه

📅 روز ۲ — پا
گرم‌کردن:
• ۵ دقیقه الپتیکال
حرکات اصلی:
۱. اسکات گابلت (Goblet Squat)
• ۳ ست × ۱۲
سردکردن:
• کشش چهارسر`
	refs := exerciseImagesForPlan(plan)
	want := []string{"Dumbbell_Bench_Press", "Incline_Cable_Flye", "Goblet_Squat"}
	if len(refs) != len(want) {
		t.Fatalf("refs = %d (%+v), want %d", len(refs), refs, len(want))
	}
	for i := range want {
		if refs[i].ID != want[i] {
			t.Errorf("refs[%d] = %s, want %s", i, refs[i].ID, want[i])
		}
	}
}

func TestExerciseImagesFallBackWithoutMainSection(t *testing.T) {
	plan := `روز ۱: اسکات ۳×۱۰، پرس سینه دمبل ۳×۸`
	refs := exerciseImagesForPlan(plan)
	if len(refs) != 2 {
		t.Fatalf("refs = %d (%+v), want 2", len(refs), refs)
	}
}

func TestImagesButtonSendsOnePhotoPerMovement(t *testing.T) {
	stub := &llmStub{reply: func(int, string) string {
		return "🔥 برنامهٔ تست\n\nروز ۱: اسکات ۳×۱۰، پرس سینه دمبل ۳×۸"
	}}
	eng, sender, _, bot := newFixture(t, stub)

	onboard(t, eng, sender, bot, "ندارم")
	send(eng, sender, bot, labelImages)

	sender.mu.Lock()
	photos := append([]recPhoto(nil), sender.photos...)
	albums := len(sender.albums)
	deleted := append([]int64(nil), sender.deleted...)
	texts := make([]string, 0, len(sender.sent))
	for _, m := range sender.sent {
		texts = append(texts, m.Text)
	}
	sender.mu.Unlock()

	if albums != 0 {
		t.Errorf("sent %d albums, want individual photos", albums)
	}
	if len(photos) != 2 {
		t.Fatalf("sent %d photos (%+v), want 2", len(photos), photos)
	}
	if !strings.Contains(photos[0].Caption, "۱) اسکات") {
		t.Errorf("first caption = %q, want numbered squat", photos[0].Caption)
	}
	if !strings.Contains(photos[1].Caption, "۲) پرس سینه دمبل") {
		t.Errorf("second caption = %q, want numbered dumbbell press", photos[1].Caption)
	}
	for _, p := range photos {
		if !strings.HasPrefix(p.URL, "https://cdn.jsdelivr.net/gh/yuhonas/free-exercise-db@") {
			t.Errorf("photo URL = %q, want free-exercise-db CDN", p.URL)
		}
	}
	for _, text := range texts {
		if strings.Contains(text, "حرکات ۱ تا") {
			t.Errorf("legend list must not be sent, got %q", text)
		}
	}
	// Replace-view must not delete the photos as the burst progresses.
	for _, id := range deleted {
		if id >= 2000 {
			t.Errorf("photo message %d was deleted by view tracking", id)
		}
	}
}

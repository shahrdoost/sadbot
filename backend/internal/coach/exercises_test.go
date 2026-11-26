package coach

import (
	"strings"
	"testing"

	"sadbot/internal/engine"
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
	if len(ids) < 80 {
		t.Fatalf("distinct exercises = %d, want >= 80", len(ids))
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

func TestImagesButtonSendsAlbum(t *testing.T) {
	stub := &llmStub{reply: func(int, string) string {
		return "🔥 برنامهٔ تست\n\nروز ۱: اسکات ۳×۱۰، پرس سینه دمبل ۳×۸"
	}}
	eng, sender, _, bot := newFixture(t, stub)

	onboard(t, eng, sender, bot, "ندارم")
	send(eng, sender, bot, labelImages)

	sender.mu.Lock()
	albums := make([][]engine.PhotoItem, len(sender.albums))
	copy(albums, sender.albums)
	sender.mu.Unlock()
	if len(albums) == 0 {
		t.Fatalf("no album sent for %q", labelImages)
	}
	var joined strings.Builder
	for _, it := range albums[0] {
		joined.WriteString(it.Caption)
		joined.WriteString("\n")
	}
	for _, want := range []string{"اسکات", "پرس سینه دمبل"} {
		if !strings.Contains(joined.String(), want) {
			t.Errorf("album captions missing %q: %s", want, joined.String())
		}
	}
}

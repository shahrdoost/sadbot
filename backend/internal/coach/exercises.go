package coach

import (
	_ "embed"
	"encoding/json"
	"regexp"
	"sort"
	"strings"
	"sync"
	"unicode/utf8"
)

// Exercise images come from the public-domain free-exercise-db dataset. The
// list is curated: only movements the coach actually prescribes (plus common
// warm-up/stretch variants) are mapped, so matching stays precise.
//
//go:embed data/exercises.json
var exerciseDataJSON []byte

const maxExerciseImages = 30

type exerciseEntry struct {
	ID      string   `json:"id"`
	FA      string   `json:"fa"`
	EN      string   `json:"en"`
	Image   string   `json:"image"`
	Aliases []string `json:"aliases"`
}

type exerciseDataFile struct {
	Source    string          `json:"source"`
	Base      string          `json:"base"`
	Exercises []exerciseEntry `json:"exercises"`
}

// exerciseRef is a resolved movement with its public image URL.
type exerciseRef struct {
	ID      string
	FA      string
	EN      string
	URL     string
	Aliases []string
}

type exerciseAlias struct {
	key string
	ref exerciseRef
}

var (
	exerciseOnce  sync.Once
	exerciseIndex []exerciseAlias // longest alias first
)

func loadExerciseIndex() {
	exerciseOnce.Do(func() {
		var f exerciseDataFile
		if err := json.Unmarshal(exerciseDataJSON, &f); err != nil {
			return
		}
		seen := map[string]bool{}
		for _, e := range f.Exercises {
			ref := exerciseRef{ID: e.ID, FA: e.FA, EN: e.EN, URL: f.Base + e.Image, Aliases: e.Aliases}
			for _, a := range append([]string{e.FA, e.EN}, e.Aliases...) {
				key := normalizeExercise(a)
				if key == "" || seen[key] {
					continue
				}
				seen[key] = true
				exerciseIndex = append(exerciseIndex, exerciseAlias{key: key, ref: ref})
			}
		}
		sort.SliceStable(exerciseIndex, func(i, j int) bool {
			return utf8.RuneCountInString(exerciseIndex[i].key) > utf8.RuneCountInString(exerciseIndex[j].key)
		})
	})
}

var (
	exerciseParen   = regexp.MustCompile(`\(([^()]*)\)`)
	exerciseNoise   = regexp.MustCompile(`[^\p{L}\p{N}]+`)
	exerciseLeadQty = regexp.MustCompile(`^[0-9۰-۹]+(?:\s*[-–]\s*[0-9۰-۹]+)?\s*(?:دقیقه|ثانیه|بار|ست|دور|قدم|کیلومتر)?\s+`)
	exerciseStripRe = strings.NewReplacer(
		"ي", "ی", "ك", "ک", "ۀ", "ه", "ة", "ه",
		"\u200c", " ", "ـ", "",
		"–", " ", "—", " ",
	)
)

// normalizeExercise makes Persian/English spellings comparable: lower case,
// Arabic yeh/kaf to Persian, ZWNJ removed, punctuation collapsed to spaces.
func normalizeExercise(s string) string {
	s = strings.ToLower(s)
	s = exerciseStripRe.Replace(s)
	s = exerciseNoise.ReplaceAllString(s, " ")
	return strings.Join(strings.Fields(s), " ")
}

// planExerciseSegments splits a plan into movement-sized pieces. Persian
// commas, semicolons and pipes separate movements on one line. Dashes are
// kept because «روز ۱ — سینه» headers would otherwise leak muscle-group words
// into the matcher.
func planExerciseSegments(plan string) []string {
	var out []string
	for _, line := range strings.Split(plan, "\n") {
		for _, part := range strings.FieldsFunc(line, func(r rune) bool {
			switch r {
			case '،', ',', ';', '؛', '|':
				return true
			}
			return false
		}) {
			part = strings.TrimSpace(part)
			if part != "" {
				out = append(out, part)
			}
		}
	}
	return out
}

var exerciseSkipPrefixes = []string{
	"روز", "هفته", "جلسه", "برنامه", "هدف", "نکته", "توجه",
	"گرم کردن", "سرد کردن", "استراحت", "مدت", "زمان", "تکرار",
	"ست", "دقیقه", "ثانیه", "تمپو", "شدت", "RIR",
}

func exerciseCandidate(segment string) string {
	head := segment
	if i := strings.IndexAny(head, ":："); i >= 0 {
		head = head[:i]
	}
	head = exerciseParen.ReplaceAllString(head, " ")
	head = strings.TrimSpace(head)
	head = strings.TrimLeft(head, "•*+–—‌ \t")
	// «۱۵ دقیقه تردمیل» / «۱۰ بار لانچ» / «۱ ست پرس سرشانه» → movement name.
	for i := 0; i < 4; i++ {
		trimmed := exerciseLeadQty.ReplaceAllString(head, "")
		if trimmed == head {
			break
		}
		head = strings.TrimSpace(trimmed)
	}
	head = strings.TrimLeft(head, " .)("+"0123456789۰۱۲۳۴۵۶۷۸۹")
	head = strings.TrimSpace(head)
	return head
}

func skippedExerciseHead(head string) bool {
	n := normalizeExercise(head)
	if n == "" {
		return true
	}
	if len([]rune(n)) < 2 {
		return true
	}
	for _, p := range exerciseSkipPrefixes {
		p = normalizeExercise(p)
		if n == p || strings.HasPrefix(n, p+" ") {
			return true
		}
	}
	return false
}

func hasSetCue(s string) bool {
	if strings.Contains(s, "×") || strings.Contains(s, "ست") {
		return true
	}
	return strings.ContainsAny(s, "0123456789۰۱۲۳۴۵۶۷۸۹")
}

// matchExercise resolves one plan segment to a known movement. The English
// name in parentheses is tried first (the model usually includes it), then the
// Persian heading. Aliases are indexed longest-first, so «پرس سینه دمبل» wins
// over «پرس سینه».
func matchExercise(segment string) (exerciseRef, bool) {
	loadExerciseIndex()
	if len(exerciseIndex) == 0 {
		return exerciseRef{}, false
	}
	head := exerciseCandidate(segment)
	candidates := []string{}
	if !skippedExerciseHead(head) {
		candidates = append(candidates, head)
	}
	// «روز ۱: اسکات ۳×۱۰» — keep the exercise after a day header, but ignore
	// day themes like «روز ۱: سینه و پشت بازو» that carry no sets.
	if i := strings.IndexAny(segment, ":："); i >= 0 {
		tail := strings.TrimSpace(segment[i+1:])
		if skippedExerciseHead(head) && hasSetCue(tail) {
			candidates = append(candidates, tail)
		}
	}
	for _, m := range exerciseParen.FindAllStringSubmatch(segment, -1) {
		if strings.TrimSpace(m[1]) != "" {
			candidates = append(candidates, m[1])
		}
	}
	for _, c := range candidates {
		key := normalizeExercise(c)
		if key == "" {
			continue
		}
		for _, a := range exerciseIndex {
			if strings.Contains(" "+key+" ", " "+a.key+" ") {
				return a.ref, true
			}
		}
	}
	return exerciseRef{}, false
}

// exerciseImagesForPlan returns the distinct movements of a plan, in order,
// capped so one tap never floods the chat with dozens of photos.
func exerciseImagesForPlan(plan string) []exerciseRef {
	seen := map[string]bool{}
	out := make([]exerciseRef, 0, 12)
	for _, segment := range planExerciseSegments(plan) {
		ref, ok := matchExercise(segment)
		if !ok || seen[ref.ID] {
			continue
		}
		seen[ref.ID] = true
		out = append(out, ref)
		if len(out) >= maxExerciseImages {
			break
		}
	}
	return out
}

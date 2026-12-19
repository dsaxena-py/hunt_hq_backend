package apply

import (
	"context"
	"fmt"
	"strings"
	"unicode"

	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
	"gorm.io/gorm"
)

// MaxSavedAnswers is how many answers one user's bank can hold.
const MaxSavedAnswers = 300

// QuestionKey normalizes a question for matching saved answers: lowercase
// words without punctuation, required marks or "(optional)".
func QuestionKey(q string) string {
	q = strings.ToLower(q)
	q = strings.ReplaceAll(q, "(optional)", " ")
	var b strings.Builder
	for _, r := range q {
		switch {
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			b.WriteRune(r)
		case r == '\'' || r == '’':
			// "what's" and "whats" match
		default:
			b.WriteRune(' ')
		}
	}
	return strings.Join(strings.Fields(b.String()), " ")
}

// Words that don't tell questions apart.
var stopWords = map[string]bool{
	"a": true, "an": true, "the": true, "is": true, "are": true, "do": true, "does": true, "you": true,
	"your": true, "to": true, "of": true, "for": true, "in": true, "at": true, "on": true, "and": true,
	"or": true, "with": true, "this": true, "that": true, "us": true, "we": true, "our": true, "be": true,
	"please": true, "can": true, "will": true, "would": true, "have": true, "has": true, "if": true,
	"any": true, "what": true, "whats": true, "how": true, "why": true, "tell": true, "about": true,
	"describe": true, "briefly": true, "share": true, "provide": true, "let": true, "know": true,
	"here": true, "it": true, "as": true, "by": true, "me": true, "my": true, "i": true, "am": true,
	"youre": true, "were": true, "im": true, "ive": true, "weve": true, "youve": true, "theyre": true,
}

func contentWords(key string) map[string]bool {
	out := map[string]bool{}
	for _, w := range strings.Fields(key) {
		if !stopWords[w] {
			out[strings.TrimSuffix(w, "s")] = true
		}
	}
	return out
}

// similarity is the overlap of two questions' content words (Jaccard).
func similarity(a, b map[string]bool) float64 {
	if len(a) == 0 || len(b) == 0 {
		return 0
	}
	inter := 0
	for w := range a {
		if b[w] {
			inter++
		}
	}
	return float64(inter) / float64(len(a)+len(b)-inter)
}

// Bank is the user's saved answers, ready for matching.
type Bank struct {
	items []bankItem
}

type bankItem struct {
	id       uint
	question string
	answer   string
	key      string
	words    map[string]bool
}

// LoadBank reads the user's answer bank.
func LoadBank(ctx context.Context, db *gorm.DB, userID uint) (*Bank, error) {
	var rows []models.SavedAnswer
	if err := db.WithContext(ctx).Where("user_id = ?", userID).Order("updated_at DESC").Find(&rows).Error; err != nil {
		return nil, err
	}
	b := &Bank{}
	for _, r := range rows {
		if strings.TrimSpace(r.Answer) == "" {
			continue
		}
		b.items = append(b.items, bankItem{r.ID, r.Question, r.Answer, r.Key, contentWords(r.Key)})
	}
	return b, nil
}

// closeEnough is how similar a differently worded question must be to use
// a saved answer (which the user is then asked to check).
const closeEnough = 0.75

// find returns the saved answer for a question and whether it is for the
// same question (rather than a similar one).
func (b *Bank) find(label string) (*bankItem, bool) {
	key := QuestionKey(label)
	if key == "" {
		return nil, false
	}
	words := contentWords(key)
	var best *bankItem
	bestScore := 0.0
	for i := range b.items {
		it := &b.items[i]
		if it.key == key {
			return it, true
		}
		// Short questions ("Name") only match exactly.
		if len(words) < 2 || len(it.words) < 2 {
			continue
		}
		if s := similarity(words, it.words); s > bestScore {
			best, bestScore = it, s
		}
	}
	if bestScore >= closeEnough {
		return best, false
	}
	return nil, false
}

// Fill answers empty questions from the bank and returns the ids of the
// saved answers it used. Self-identification questions, files and consent
// checkboxes are never filled from it. Answers to a similar (not the same)
// question are marked for review.
func (b *Bank) Fill(answers []models.Answer) []uint {
	if b == nil || len(b.items) == 0 {
		return nil
	}
	var used []uint
	for i := range answers {
		q := &answers[i]
		if q.Value != "" || q.Sensitive || q.Type == models.FieldFile || isConsent(*q) {
			continue
		}
		it, exact := b.find(q.Label)
		if it == nil {
			continue
		}
		v := strings.TrimSpace(it.answer)
		if len(q.Options) > 0 {
			if v = matchOption(q.Options, v); v == "" {
				continue
			}
		}
		q.Value, q.Source = v, models.AnswerBank
		if !exact {
			q.NeedsReview = true
			q.Note = fmt.Sprintf("From your answer bank, saved for a similar question: %q", truncateRunes(it.question, 120))
		}
		used = append(used, it.id)
	}
	return used
}

// isConsent reports whether a question is a checkbox that agrees to
// something; those are always the user's call.
func isConsent(q models.Answer) bool {
	l := strings.ToLower(q.Label)
	return len(q.Options) <= 1 && (strings.Contains(l, "agree") || strings.Contains(l, "consent") ||
		strings.Contains(l, "acknowledge") || strings.Contains(l, "certify") || strings.Contains(l, "privacy"))
}

// countUses records that saved answers filled an application.
func countUses(ctx context.Context, db *gorm.DB, ids []uint) {
	if len(ids) == 0 {
		return
	}
	db.WithContext(ctx).Model(&models.SavedAnswer{}).Where("id IN ?", ids).
		UpdateColumn("uses", gorm.Expr("uses + 1"))
}

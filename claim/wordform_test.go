package claim

import (
	"cmp"
	"slices"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"
)

// TestWordFormRetrieval measures whether a second pass helps empty searches.
func TestWordFormRetrieval(t *testing.T) {
	scores := RunRetrievalOracle(t, recallWordForms)
	if scores["paraphrase"].complete < 3 || scores["unknown"].empty < 2 {
		t.Error("lost paraphrase coverage or added matches to unanswered questions")
	}
}

// recallWordForms keeps exact results and tries related spellings only on a miss.
func recallWordForms(s *Store, ns Namespace, text string, limit int, exclude ...string) ([]Match, error) {
	matches, err := s.Recall(ns, text, limit, exclude...)
	if err != nil || len(matches) > 0 || limit < 1 {
		return matches, err
	}
	live, err := s.Live(ns)
	if err != nil {
		return nil, err
	}
	query := words(text)
	for c := range live {
		if slices.Contains(exclude, c.ID) {
			continue
		}
		score := 0
		for term := range query {
			for word := range wordSeq(c.Text) {
				if relatedSpelling(term, word) {
					score++
					break
				}
			}
		}
		if score == 0 {
			continue
		}
		m := Match{Claim: c, Score: score}
		i, _ := slices.BinarySearchFunc(matches, m, func(a, b Match) int {
			return cmp.Or(cmp.Compare(b.Score, a.Score), cmp.Compare(b.Claim.AsOf, a.Claim.AsOf), cmp.Compare(a.Claim.ID, b.Claim.ID))
		})
		if i < limit {
			matches = slices.Insert(matches, i, m)
			if len(matches) > limit {
				matches = matches[:limit]
			}
		}
	}
	return matches, nil
}

// relatedSpelling allows one changed ending on a stem of at least four letters.
func relatedSpelling(a, b string) bool {
	if utf8.RuneCountInString(a) > utf8.RuneCountInString(b) {
		a, b = b, a
	}
	if len(a) < 4 || strings.IndexFunc(a, nonLetter) >= 0 || strings.IndexFunc(b, nonLetter) >= 0 {
		return false
	}
	if !strings.HasPrefix(b, a) {
		_, n := utf8.DecodeLastRuneInString(a)
		a = a[:len(a)-n]
	}
	return utf8.RuneCountInString(a) >= 4 && strings.HasPrefix(b, a)
}

// nonLetter excludes numbers and mixed identifiers from approximate matching.
func nonLetter(r rune) bool { return !unicode.IsLetter(r) }

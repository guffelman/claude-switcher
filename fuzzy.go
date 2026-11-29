package main

import (
	"strings"
	"unicode"
)

const (
	matchScore   = 16
	runBonus     = 12
	startBonus   = 10
	prefixBonus  = 20
	gapPenalty   = 1
	maxGapCharge = 8
)

// fuzzyMatch reports whether every rune of pattern appears in text in
// order, ignoring case, with a score that favors runs of consecutive
// matches and matches at the start of words. pos holds the matched rune
// indexes in text.
func fuzzyMatch(pattern, text string) (score int, pos []int, ok bool) {
	p := []rune(strings.ToLower(pattern))
	t := []rune(text)
	if len(p) == 0 {
		return 0, nil, true
	}
	lower := []rune(strings.ToLower(text))
	if len(lower) != len(t) {
		lower = t
	}

	j, last := 0, -1
	for i := 0; i < len(lower) && j < len(p); i++ {
		if lower[i] != p[j] {
			continue
		}
		score += matchScore
		switch {
		case i == 0:
			score += prefixBonus
		case last == i-1:
			score += runBonus
		case wordStart(t, i):
			score += startBonus
		}
		if last >= 0 {
			score -= min((i-last-1)*gapPenalty, maxGapCharge)
		}
		pos = append(pos, i)
		last = i
		j++
	}
	if j < len(p) {
		return 0, nil, false
	}
	return score, pos, true
}

func wordStart(t []rune, i int) bool {
	prev, cur := t[i-1], t[i]
	return !unicode.IsLetter(prev) && !unicode.IsDigit(prev) || unicode.IsLower(prev) && unicode.IsUpper(cur)
}

// searchScore ranks an item for a query. Each word of the query must match
// fuzzily in the title, directory, machine or id, or appear as plain text in
// the summaries or first prompt. titlePos are the title runes to highlight.
func searchScore(it *item, query string) (score int, titlePos []int, ok bool) {
	title := it.title()
	short := []struct {
		text   string
		weight int
	}{{title, 3}, {shortDir(it.s.Cwd), 2}, {it.s.Machine, 1}, {it.s.ID, 1}, {it.s.Branch, 1}}
	long := strings.ToLower(it.s.FirstPrompt)
	if it.sum != nil {
		long += " " + strings.ToLower(it.sum.Text+" "+it.sum.Recent)
	}

	seen := map[int]bool{}
	for _, word := range strings.Fields(query) {
		best := 0
		for i, f := range short {
			s, pos, hit := fuzzyMatch(word, f.text)
			if !hit || s*f.weight <= best {
				continue
			}
			best = s * f.weight
			if i == 0 {
				for _, p := range pos {
					seen[p] = true
				}
			}
		}
		if best == 0 && strings.Contains(long, strings.ToLower(word)) {
			best = matchScore
		}
		if best == 0 {
			return 0, nil, false
		}
		score += best
	}
	for p := range seen {
		titlePos = append(titlePos, p)
	}
	return score, titlePos, true
}

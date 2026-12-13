package recall

import (
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	maxWordTokenRunes   = 64
	maxQueryTokensPerOp = 24
)

// Unicode simple lowercasing preserves the number of code points, so matching
// on folded text never changes source offsets (unlike byte-based slicing).
func fold(text string) string { return strings.Map(unicode.ToLower, text) }

func isCJK(r rune) bool {
	if r < 0x3000 {
		return false
	}
	return unicode.Is(unicode.Han, r) ||
		unicode.Is(unicode.Hiragana, r) ||
		unicode.Is(unicode.Katakana, r) ||
		unicode.Is(unicode.Hangul, r)
}

func isWordRune(r rune) bool {
	if r < utf8.RuneSelf {
		return (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9')
	}
	return !isCJK(r) && (unicode.IsLetter(r) || unicode.IsDigit(r))
}

func isASCIIUpper(r rune) bool { return r >= 'A' && r <= 'Z' }
func isASCIILower(r rune) bool { return r >= 'a' && r <= 'z' }

// tokenizeForIndex converts text into whitespace-separated tokens for SQLite
// FTS5 unicode61: contiguous CJK runs emit adjacent bigrams (or a unigram for
// an isolated single CJK rune), while non-CJK alphanumeric runs emit the folded
// token plus camelCase sub-tokens.
func tokenizeForIndex(text string) string {
	if text == "" {
		return ""
	}
	var out strings.Builder
	out.Grow(len(text) + len(text)/4)
	writeTok := func(s string) {
		if s == "" {
			return
		}
		if out.Len() > 0 {
			out.WriteByte(' ')
		}
		out.WriteString(s)
	}

	var prevCJK rune
	cjkLen := 0
	flushCJK := func() {
		if cjkLen == 1 {
			if out.Len() > 0 {
				out.WriteByte(' ')
			}
			out.WriteRune(prevCJK)
		}
		cjkLen = 0
		prevCJK = 0
	}

	var wordBuf [maxWordTokenRunes]rune
	var origBuf [maxWordTokenRunes]rune
	wordLen := 0
	wordHasUpper := false
	wordHasLower := false
	flushWord := func() {
		if wordLen == 0 {
			return
		}
		if out.Len() > 0 {
			out.WriteByte(' ')
		}
		for i := range wordLen {
			out.WriteRune(wordBuf[i])
		}
		if wordHasUpper && wordHasLower && wordLen >= 3 {
			// Emit camelCase sub-tokens (e.g. parseTokenBudget -> parse token budget)
			// so natural word queries match code identifiers.
			start := 0
			for i := 1; i < wordLen; i++ {
				curUpper := isASCIIUpper(origBuf[i])
				prevUpper := isASCIIUpper(origBuf[i-1])
				nextLower := i+1 < wordLen && isASCIILower(origBuf[i+1])
				split := (curUpper && !prevUpper) || (curUpper && prevUpper && nextLower)
				if split {
					if i-start >= 2 {
						var sub strings.Builder
						for j := start; j < i; j++ {
							sub.WriteRune(wordBuf[j])
						}
						writeTok(sub.String())
					}
					start = i
				}
			}
			if start > 0 && wordLen-start >= 2 {
				var sub strings.Builder
				for j := start; j < wordLen; j++ {
					sub.WriteRune(wordBuf[j])
				}
				writeTok(sub.String())
			}
		}
		wordLen = 0
		wordHasUpper = false
		wordHasLower = false
	}

	for _, r := range text {
		switch {
		case isCJK(r):
			flushWord()
			lr := unicode.ToLower(r)
			if cjkLen > 0 {
				if out.Len() > 0 {
					out.WriteByte(' ')
				}
				out.WriteRune(prevCJK)
				out.WriteRune(lr)
			}
			prevCJK = lr
			cjkLen++
		case isWordRune(r):
			flushCJK()
			if wordLen < maxWordTokenRunes {
				origBuf[wordLen] = r
				wordBuf[wordLen] = unicode.ToLower(r)
				if isASCIIUpper(r) {
					wordHasUpper = true
				} else if isASCIILower(r) {
					wordHasLower = true
				}
				wordLen++
			}
		default:
			flushCJK()
			flushWord()
		}
	}
	flushCJK()
	flushWord()
	return out.String()
}

type queryToken struct {
	text   string
	prefix bool
}

// queryTokens extracts FTS5 match tokens for a single literal search term.
// Returns nil when the term has no selective FTS tokens (e.g. single CJK char,
// single ASCII char, or punctuation/emoji only), signaling exact scan fallback.
func queryTokens(term string) []queryToken {
	if term == "" {
		return nil
	}
	var cjkBigram []queryToken
	var wordLong []queryToken
	var wordShort []queryToken

	var prevCJK rune
	cjkLen := 0
	var word strings.Builder
	wordRunes := 0

	flushWord := func() {
		if wordRunes == 0 {
			return
		}
		tok := word.String()
		if wordRunes >= 3 {
			wordLong = append(wordLong, queryToken{text: tok, prefix: true})
		} else if wordRunes == 2 {
			wordShort = append(wordShort, queryToken{text: tok, prefix: true})
		}
		word.Reset()
		wordRunes = 0
	}

	for _, r := range term {
		switch {
		case isCJK(r):
			flushWord()
			lr := unicode.ToLower(r)
			if cjkLen > 0 {
				cjkBigram = append(cjkBigram, queryToken{text: string([]rune{prevCJK, lr})})
			}
			prevCJK = lr
			cjkLen++
		case isWordRune(r):
			cjkLen = 0
			prevCJK = 0
			if wordRunes < maxWordTokenRunes {
				word.WriteRune(unicode.ToLower(r))
				wordRunes++
			}
		default:
			cjkLen = 0
			prevCJK = 0
			flushWord()
		}
	}
	flushWord()

	tokens := make([]queryToken, 0, len(cjkBigram)+len(wordLong)+len(wordShort))
	tokens = append(tokens, cjkBigram...)
	tokens = append(tokens, wordLong...)
	if len(tokens) == 0 {
		// Use 2-char ASCII prefix tokens only when there are no longer tokens
		// in this term (e.g. searching "go" or "ip"), avoiding broad scans on
		// multi-token paths like "foo_bar/a_b".
		tokens = append(tokens, wordShort...)
	}
	if len(tokens) == 0 {
		return nil
	}
	slices.SortFunc(tokens, func(a, b queryToken) int {
		if a.text != b.text {
			return strings.Compare(a.text, b.text)
		}
		if a.prefix == b.prefix {
			return 0
		}
		if a.prefix {
			return 1
		}
		return -1
	})
	tokens = slices.Compact(tokens)
	if len(tokens) > maxQueryTokensPerOp {
		tokens = tokens[:maxQueryTokensPerOp]
	}
	return tokens
}

// buildFTSQuery builds a safe FTS5 MATCH expression for normalized terms.
// Returns "" if FTS5 cannot guarantee zero false negatives for this query.
func buildFTSQuery(terms []string, matchMode string) string {
	clauses := make([]string, 0, len(terms))
	for _, term := range terms {
		toks := queryTokens(term)
		if len(toks) == 0 {
			if matchMode == "any" {
				// Any unindexable OR branch requires exact scan fallback.
				return ""
			}
			continue
		}
		parts := make([]string, 0, len(toks))
		for _, tok := range toks {
			quoted := `"` + strings.ReplaceAll(tok.text, `"`, `""`) + `"`
			if tok.prefix {
				quoted += "*"
			}
			parts = append(parts, quoted)
		}
		if len(parts) == 1 {
			clauses = append(clauses, parts[0])
		} else {
			clauses = append(clauses, "("+strings.Join(parts, " ")+")")
		}
	}
	if len(clauses) == 0 {
		return ""
	}
	if matchMode == "any" {
		return strings.Join(clauses, " OR ")
	}
	return strings.Join(clauses, " AND ")
}

func scopedFTSQuery(ftsExpr, scope string) string {
	if ftsExpr == "" {
		return ""
	}
	switch scope {
	case "dialogue", "tool", "event":
		return scope + " : (" + ftsExpr + ")"
	default:
		return ftsExpr
	}
}

// ftsQueryIsExact reports whether every FTS5 candidate returned by
// buildFTSQuery(terms, matchMode) is guaranteed to satisfy matchesTerms.
// Because blocks_fts only stores tokens extracted directly from blocks.text,
// pure 2..64-char ASCII alphanumeric words and 2-char Han terms have zero FTS
// false positives when case-insensitive and non-phrase.
func ftsQueryIsExact(terms []string, matchMode string, caseSensitive bool) bool {
	if caseSensitive || matchMode == "phrase" || len(terms) == 0 {
		return false
	}
	for _, term := range terms {
		if !isExactFTSTerm(term) {
			return false
		}
	}
	return true
}

func isExactFTSTerm(term string) bool {
	if term == "" {
		return false
	}
	allASCIIWord := len(term) >= 2 && len(term) <= maxWordTokenRunes
	if allASCIIWord {
		for i := 0; i < len(term); i++ {
			c := term[i]
			if (c < 'a' || c > 'z') && (c < '0' || c > '9') {
				allASCIIWord = false
				break
			}
		}
		if allASCIIWord {
			return true
		}
	}
	hanCount := 0
	for _, r := range term {
		if !unicode.Is(unicode.Han, r) {
			return false
		}
		hanCount++
		if hanCount > 2 {
			return false
		}
	}
	return hanCount == 2
}

// headTailRunes returns text unchanged if it fits within head+tail runes;
// otherwise it joins the first head runes and last tail runes with a newline
// separator so FTS indexes both command/path headers and trailing errors.
func headTailRunes(text string, head, tail int) string {
	if len(text) <= head+tail {
		// Fast ASCII-bound check: rune count <= byte count.
		return text
	}
	if utf8.RuneCountInString(text) <= head+tail {
		return text
	}
	var headEnd int
	count := 0
	for idx := range text {
		if count == head {
			headEnd = idx
			break
		}
		count++
	}
	tailStart := len(text)
	for count = 0; count < tail && tailStart > headEnd; count++ {
		_, size := utf8.DecodeLastRuneInString(text[:tailStart])
		tailStart -= size
	}
	if tailStart <= headEnd {
		return text
	}
	return text[:headEnd] + "\n" + text[tailStart:]
}

func matchesTerms(body string, terms []string, matchMode string, caseSensitive bool) (string, bool) {
	haystack := body
	if !caseSensitive {
		haystack = fold(body)
	}
	if matchMode == "any" {
		for _, term := range terms {
			if strings.Contains(haystack, term) {
				return haystack, true
			}
		}
		return haystack, false
	}
	for _, term := range terms {
		if !strings.Contains(haystack, term) {
			return haystack, false
		}
	}
	return haystack, true
}

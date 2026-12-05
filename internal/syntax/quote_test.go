package syntax

import (
	"strconv"
	"testing"
)

func TestQuoteMatchesGoForCommonText(t *testing.T) {
	for _, s := range []string{
		"", "plain", `say "hi"`, `back\slash`, "tab\tnew\nline\r", "bell\a\x00\x7f",
		"café", "naïve", "日本語", "emoji 🎉", "\u0085", "\u2028", "\ufeff",
	} {
		if got, want := Quote(s), strconv.Quote(s); got != want {
			t.Errorf("Quote(%s) = %s, want %s", want, got, want)
		}
	}
}

func TestQuoteRune(t *testing.T) {
	for _, r := range []rune{'a', '\'', '"', '\n', 'é', 0} {
		if got, want := QuoteRune(r), strconv.QuoteRune(r); got != want {
			t.Errorf("QuoteRune(%s) = %s, want %s", want, got, want)
		}
	}
}

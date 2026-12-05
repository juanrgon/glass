package syntax

import (
	"fmt"
	"strings"
)

// Quote writes s as a Go string literal. It is like strconv.Quote, but
// with a short, fixed list of characters to escape, so the compiler
// written in Glass can give the same text.
func Quote(s string) string {
	var sb strings.Builder
	sb.WriteByte('"')
	for _, r := range s {
		sb.WriteString(escapeRune(r, '"'))
	}
	sb.WriteByte('"')
	return sb.String()
}

// QuoteRune writes r as a Go rune literal, like Quote.
func QuoteRune(r rune) string {
	return "'" + escapeRune(r, '\'') + "'"
}

// printable says whether Quote writes r as itself.
func printable(r rune) bool {
	switch {
	case r < 32 || r == 127:
		return false
	case r >= 128 && r < 160:
		return false
	case r == 173 || r == 8232 || r == 8233 || r == 65279:
		return false
	case r >= 55296 && r <= 57343:
		return false
	}
	return r < 65529 || r > 65531
}

func escapeRune(r rune, quote rune) string {
	if r == quote || r == '\\' {
		return `\` + string(r)
	}
	if printable(r) {
		return string(r)
	}
	switch r {
	case 7:
		return `\a`
	case 8:
		return `\b`
	case 12:
		return `\f`
	case 10:
		return `\n`
	case 13:
		return `\r`
	case 9:
		return `\t`
	case 11:
		return `\v`
	}
	switch {
	case r < 128:
		return fmt.Sprintf(`\x%02x`, r)
	case r < 65536:
		return fmt.Sprintf(`\u%04x`, r)
	}
	return fmt.Sprintf(`\U%08x`, r)
}

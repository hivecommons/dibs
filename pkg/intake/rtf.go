package intake

import (
	"strings"
	"unicode/utf8"

	"golang.org/x/text/encoding/charmap"
)

// StripRTF reduces RTF to its text, dropping control words and the groups
// rtfSkippedDestination reports. A raw CR or LF is source formatting and yields
// nothing. The control symbols \~ and \_ yield U+00A0 and U+2011, \ before a
// line break yields a newline, and \- and any other symbol yield nothing. The
// control words in rtfCharacterWords yield their Unicode character. \uN yields its Unicode character; an \'xx byte
// >= 0x80 is decoded in the code page of the document-level \ansicpgN, or
// Windows-1252 when there is none. Per-font \fcharset is not honoured, and a
// code page rtfCodepageDecoder cannot decode, such as the double-byte
// 932/936/949/950, yields U+FFFD.
func StripRTF(s string) string {
	var b strings.Builder
	// Word, WordPad and LibreOffice always emit exactly one fallback unit
	// after \uN, so group-scoped \uc tracking is unnecessary.
	ucSkip := 1
	var highSurrogate rune
	decodeByte := windows1252Rune
	for i := 0; i < len(s); {
		c := s[i]
		switch c {
		case '{':
			if rtfSkippedDestination(s, i+1) {
				i = skipRTFGroup(s, i)
				continue
			}
			i++
		case '}':
			i++
		case '\\':
			i++
			if i >= len(s) {
				break
			}
			if s[i] == '\\' || s[i] == '{' || s[i] == '}' {
				b.WriteByte(s[i])
				i++
				continue
			}
			if s[i] == '\'' && i+2 < len(s) {
				if v, ok := parseHexByte(s[i+1], s[i+2]); ok {
					if v >= 0x80 {
						b.WriteRune(decodeByte(v))
					} else {
						b.WriteByte(v)
					}
				}
				i += 3
				continue
			}
			if sym := s[i]; sym < utf8.RuneSelf && !(sym >= 'a' && sym <= 'z') && !(sym >= 'A' && sym <= 'Z') {
				// A control symbol: one character, no parameter or delimiter.
				switch sym {
				case '~':
					b.WriteRune('\u00a0')
				case '_':
					b.WriteRune('\u2011')
				case '\r', '\n':
					b.WriteByte('\n')
					if sym == '\r' && i+1 < len(s) && s[i+1] == '\n' {
						i++
					}
				}
				i++
				continue
			}
			wordStart := i
			for i < len(s) && ((s[i] >= 'a' && s[i] <= 'z') || (s[i] >= 'A' && s[i] <= 'Z')) {
				i++
			}
			word := s[wordStart:i]
			hasParam, neg, n := false, false, 0
			if i < len(s) && (s[i] == '-' || (s[i] >= '0' && s[i] <= '9')) {
				if s[i] == '-' {
					neg = true
				} else {
					hasParam, n = true, int(s[i]-'0')
				}
				i++
				for i < len(s) && s[i] >= '0' && s[i] <= '9' {
					hasParam = true
					if n < 1<<20 {
						n = n*10 + int(s[i]-'0')
					}
					i++
				}
			}
			if neg {
				n = -n
			}
			if i < len(s) && s[i] == ' ' {
				i++
			}
			switch word {
			case "uc":
				if hasParam && n >= 0 {
					ucSkip = n
				}
			case "ansicpg":
				if hasParam {
					decodeByte = rtfCodepageDecoder(n)
				}
			case "u":
				if !hasParam {
					b.WriteByte(' ')
					break
				}
				if n < 0 {
					n += 65536
				}
				r := rune(n)
				switch {
				case r >= 0xD800 && r <= 0xDBFF:
					highSurrogate = r
				case r >= 0xDC00 && r <= 0xDFFF && highSurrogate != 0:
					b.WriteRune(0x10000 + (highSurrogate-0xD800)<<10 + (r - 0xDC00))
					highSurrogate = 0
				default:
					highSurrogate = 0
					b.WriteRune(r)
				}
				for k := 0; k < ucSkip && i < len(s); k++ {
					// Raw line breaks are not part of the fallback.
					for i < len(s) && (s[i] == '\r' || s[i] == '\n') {
						i++
					}
					if i >= len(s) {
						break
					}
					if s[i] == '\\' && i+3 < len(s) && s[i+1] == '\'' {
						i += 4
					} else if s[i] != '\\' && s[i] != '{' && s[i] != '}' {
						i++
					} else {
						break
					}
				}
			case "par", "line", "sect", "page":
				b.WriteByte('\n')
			default:
				if r, ok := rtfCharacterWords[word]; ok {
					b.WriteRune(r)
				} else {
					b.WriteByte(' ')
				}
			}
		case '\r', '\n':
			i++
		default:
			r, size := utf8.DecodeRuneInString(s[i:])
			b.WriteRune(r)
			i += size
		}
	}
	return b.String()
}

// rtfCharacterWords are the control words that stand for one character.
var rtfCharacterWords = map[string]rune{
	"lquote": '\u2018', "rquote": '\u2019',
	"ldblquote": '\u201c', "rdblquote": '\u201d',
	"endash": '\u2013', "emdash": '\u2014', "bullet": '\u2022',
}

var windows1252High = [32]rune{
	0x20AC, 0x81, 0x201A, 0x0192, 0x201E, 0x2026, 0x2020, 0x2021,
	0x02C6, 0x2030, 0x0160, 0x2039, 0x0152, 0x8D, 0x017D, 0x8F,
	0x90, 0x2018, 0x2019, 0x201C, 0x201D, 0x2022, 0x2013, 0x2014,
	0x02DC, 0x2122, 0x0161, 0x203A, 0x0153, 0x9D, 0x017E, 0x0178,
}

// windows1252Rune decodes a byte >= 0x80 from Windows-1252.
func windows1252Rune(v byte) rune {
	if v < 0xA0 {
		return windows1252High[v-0x80]
	}
	return rune(v)
}

// rtfCodepages are the single-byte code pages an RTF \ansicpgN may name,
// besides 1252, which windows1252Rune handles.
var rtfCodepages = map[int]*charmap.Charmap{
	437: charmap.CodePage437, 850: charmap.CodePage850, 852: charmap.CodePage852,
	866: charmap.CodePage866, 874: charmap.Windows874,
	1250: charmap.Windows1250, 1251: charmap.Windows1251, 1253: charmap.Windows1253,
	1254: charmap.Windows1254, 1255: charmap.Windows1255, 1256: charmap.Windows1256,
	1257: charmap.Windows1257, 1258: charmap.Windows1258,
	10000: charmap.Macintosh, 10007: charmap.MacintoshCyrillic,
	20866: charmap.KOI8R, 21866: charmap.KOI8U,
}

// rtfCodepageDecoder returns the \'xx decoder for an \ansicpgN document. A
// code page it cannot decode, such as the double-byte 932/936/949/950,
// yields U+FFFD rather than another code page's letters.
func rtfCodepageDecoder(cp int) func(byte) rune {
	if cp == 1252 {
		return windows1252Rune
	}
	if cm, ok := rtfCodepages[cp]; ok {
		return cm.DecodeByte
	}
	return func(byte) rune { return utf8.RuneError }
}

var rtfSkippedDestinations = map[string]bool{
	"fonttbl": true, "colortbl": true, "stylesheet": true, "listtable": true,
	"listoverridetable": true, "info": true, "pict": true, "object": true,
	"header": true, "headerl": true, "headerr": true, "headerf": true,
	"footer": true, "footerl": true, "footerr": true, "footerf": true,
	"fldinst": true, "datastore": true, "themedata": true,
	"colorschememapping": true, "latentstyles": true, "xmlnstbl": true,
	"rsidtbl": true, "generator": true,
}

// rtfSkippedDestination reports whether the group whose first byte after the
// opening brace is at i is a destination that holds no document text.
func rtfSkippedDestination(s string, i int) bool {
	if i+1 >= len(s) || s[i] != '\\' {
		return false
	}
	if s[i+1] == '*' {
		return true
	}
	j := i + 1
	for j < len(s) && ((s[j] >= 'a' && s[j] <= 'z') || (s[j] >= 'A' && s[j] <= 'Z')) {
		j++
	}
	return rtfSkippedDestinations[s[i+1:j]]
}

// skipRTFGroup returns the index just past the group opened at s[i],
// honouring escaped braces and nested groups.
func skipRTFGroup(s string, i int) int {
	depth := 0
	for i < len(s) {
		switch s[i] {
		case '\\':
			i += 2
			continue
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return i + 1
			}
		}
		i++
	}
	return len(s)
}

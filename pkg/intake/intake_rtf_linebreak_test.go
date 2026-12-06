package intake

import "testing"

func TestStripRTFLineBreaksAndCharacterWords(t *testing.T) {
	for _, tc := range []struct {
		name, in, want string
	}{
		{"raw CRLF dropped", "an exam\r\nple.", "an example."},
		{"raw CR and LF dropped", "a\rb\nc", "abc"},
		{"escaped line break kept", "a\\\r\nb\\\nc", "a\nb\nc"},
		{"line break before unicode fallback", "\\u233\r\n?x", "\u00e9x"},
		{"line break before hex fallback", "\\u233\n\\'e9x", "\u00e9x"},
		{"line break at end after unicode", "\\u233\r\n", "\u00e9"},
		{"line break between fallback units", "\\uc2\\u233 ?\r\n?x", "\u00e9x"},
		{"single quotes", `\lquote a\rquote t`, "\u2018a\u2019t"},
		{"double quotes", `\ldblquote a\rdblquote `, "\u201ca\u201d"},
		{"dashes and bullet", `a\emdash b\endash c\bullet d`, "a\u2014b\u2013c\u2022d"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := StripRTF(tc.in); got != tc.want {
				t.Fatalf("StripRTF(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

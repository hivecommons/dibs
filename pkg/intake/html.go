package intake

import (
	"slices"
	"strings"

	nethtml "golang.org/x/net/html"
)

// StripTags reduces HTML to its text. Comments and the contents of
// htmlSkippedElements are dropped as a whole, since they are not rendered
// text and a "Save as HTML" page is mostly inline CSS and JS.
func StripTags(s string) string {
	var b strings.Builder
	z := nethtml.NewTokenizer(strings.NewReader(s))
	spacePending := false
	skip := ""
	depth := 0
	for {
		tt := z.Next()
		if tt == nethtml.ErrorToken {
			return b.String()
		}
		switch tt {
		case nethtml.StartTagToken, nethtml.EndTagToken, nethtml.SelfClosingTagToken:
			name, _ := z.TagName()
			n := string(name)
			spacePending = true
			if skip == "" {
				if tt != nethtml.EndTagToken && slices.Contains(htmlSkippedElements, n) {
					skip, depth = n, 1
				}
				continue
			}
			if n != skip {
				continue
			}
			// Only template can nest; the others are raw text.
			switch tt {
			case nethtml.StartTagToken:
				depth++
			case nethtml.EndTagToken:
				depth--
			}
			if depth == 0 {
				skip = ""
			}
		case nethtml.TextToken:
			if skip != "" {
				continue
			}
			if spacePending {
				if b.Len() > 0 {
					b.WriteByte(' ')
				}
				spacePending = false
			}
			b.Write(z.Text())
		case nethtml.CommentToken, nethtml.DoctypeToken:
			spacePending = true
		}
	}
}

// htmlSkippedElements hold no rendered document text.
var htmlSkippedElements = []string{"script", "style", "noscript", "template"}

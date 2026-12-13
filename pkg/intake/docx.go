package intake

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"strings"
)

func ExtractDOCX(data []byte) (string, error) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return "", err
	}
	for _, f := range zr.File {
		if f.Name != "word/document.xml" {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return "", err
		}
		defer rc.Close()
		// The rune cap below bounds what is KEPT, not what the decoder must
		// hold: xml.Decoder.Token materializes a whole CharData node before
		// returning it, and the zip entry's decompressed size is unchecked,
		// so one deflate-packed text node would inflate ~1000:1 into the
		// heap before the cap is ever consulted. Budget the decompressed
		// bytes instead; the decoder then sees EOF at the budget and the
		// text gathered so far is returned, as with the rune cap.
		lr := &io.LimitedReader{R: rc, N: maxDOCXXMLBytes}
		dec := xml.NewDecoder(lr)
		var b strings.Builder
		runes := 0
		for {
			tok, err := dec.Token()
			if err == io.EOF {
				break
			}
			if err != nil {
				if lr.N <= 0 {
					return b.String(), nil
				}
				return "", err
			}
			switch t := tok.(type) {
			case xml.CharData:
				runes += writeLimitedRunes(&b, string(t), extractRunesLimit-runes)
			case xml.EndElement:
				if t.Name.Local == "p" || t.Name.Local == "br" || t.Name.Local == "tab" {
					runes += writeLimitedRunes(&b, "\n", extractRunesLimit-runes)
				}
			}
			if runes >= extractRunesLimit {
				return b.String(), nil
			}
		}
		return b.String(), nil
	}
	return "", fmt.Errorf("word/document.xml not found")
}

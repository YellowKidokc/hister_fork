package research

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/PuerkitoBio/goquery"
	"golang.org/x/net/html/charset"
	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/encoding/unicode"

	"github.com/asciimoo/nogon/config"
	"github.com/asciimoo/nogon/files/extract"
)

// cleanText makes a string storable in PostgreSQL text and JSON columns, which
// reject NUL bytes and invalid UTF-8.
func cleanText(s string) string {
	return strings.ReplaceAll(strings.ToValidUTF8(s, "\uFFFD"), "\x00", "")
}

// decodeBOM removes a byte order mark, converting UTF-16 to UTF-8.
func decodeBOM(raw []byte) []byte {
	if bytes.HasPrefix(raw, []byte{0xff, 0xfe}) || bytes.HasPrefix(raw, []byte{0xfe, 0xff}) {
		if out, err := unicode.UTF16(unicode.LittleEndian, unicode.ExpectBOM).NewDecoder().Bytes(raw); err == nil {
			return out
		}
	}
	return bytes.TrimPrefix(raw, []byte("\ufeff"))
}

// decodeText converts older text encodings to UTF-8 for extraction. Content
// that does not look like text is returned unchanged, so the extractor still
// reports it as binary.
func decodeText(ext string, raw []byte) []byte {
	isHTML := ext == ".html" || ext == ".htm"
	if !isHTML && !slices.Contains([]string{".txt", ".md", ".markdown", ".org", ".csv", ".tsv", ".srt", ".vtt"}, ext) {
		return raw
	}
	raw = decodeBOM(raw)
	if utf8.Valid(raw) || bytes.ContainsFunc(raw, func(r rune) bool { return r < ' ' && !strings.ContainsRune("\t\n\v\f\r", r) }) {
		return raw
	}
	enc := charmap.Windows1252.NewDecoder()
	if isHTML {
		e, _, _ := charset.DetermineEncoding(raw, "text/html")
		enc = e.NewDecoder()
	}
	out, err := enc.Bytes(raw)
	if err != nil {
		return raw
	}
	return out
}

const htmlBlocks = "address,article,aside,blockquote,br,dd,div,dl,dt,figcaption,figure,footer,h1,h2,h3,h4,h5,h6,header,hr,li,main,nav,ol,p,pre,section,table,td,th,tr,ul"

// ExtractText extracts searchable text from source bytes, including the visible
// text and title of HTML pages. The source bytes are never modified.
func ExtractText(ctx context.Context, parser config.PDFParser, name string, raw []byte) (extract.Result, error) {
	ext := strings.ToLower(filepath.Ext(name))
	if ext != ".pdf" && bytes.HasPrefix(raw, []byte("%PDF-")) {
		name += ".pdf"
	} else {
		raw = decodeText(ext, raw)
	}
	result, err := extract.New(parser).Extract(ctx, name, raw)
	if err != nil {
		return extract.Result{}, err
	}
	if result.Text == "" && result.HTML != "" {
		page, err := goquery.NewDocumentFromReader(strings.NewReader(result.HTML))
		if err != nil {
			return extract.Result{}, err
		}
		page.Find("script,style,noscript").Remove()
		if result.Title == "" {
			result.Title = page.Find("title").First().Text()
		}
		// Without a separator the last word of one block joins the next.
		page.Find(htmlBlocks).AfterHtml("\n")
		result.Text = page.Find("body").Text()
	}
	result.Title = strings.TrimSpace(cleanText(result.Title))
	result.Text = cleanText(result.Text)
	if strings.TrimSpace(result.Text) == "" {
		return extract.Result{}, errors.New("no extractable text")
	}
	return result, nil
}

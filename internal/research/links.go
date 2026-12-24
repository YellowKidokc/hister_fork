package research

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/csv"
	"encoding/xml"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"
)

// AnyPublicHost in TP_URL_HOSTS allows downloads from every public website.
// Hostnames that resolve to private, loopback or link-local addresses stay
// blocked at connection time, so a link list cannot reach the home network.
const AnyPublicHost = "*"

func allowsAnyPublicHost(allowed []string) bool {
	for _, h := range allowed {
		if strings.TrimSpace(h) == AnyPublicHost {
			return true
		}
	}
	return false
}

var carrierGradeNAT = &net.IPNet{IP: net.IPv4(100, 64, 0, 0), Mask: net.CIDRMask(10, 32)}

// publicIP reports whether ip is a globally routable unicast address.
func publicIP(ip net.IP) bool {
	return ip != nil && ip.IsGlobalUnicast() && !ip.IsPrivate() && !ip.IsLoopback() &&
		!ip.IsLinkLocalUnicast() && !carrierGradeNAT.Contains(ip)
}

// publicOnlyDial refuses connections to non-public addresses after DNS
// resolution, which also covers DNS rebinding.
func publicOnlyDial(ctx context.Context, network, address string) (net.Conn, error) {
	d := &net.Dialer{Timeout: 15 * time.Second, Control: func(_, addr string, _ syscall.RawConn) error {
		host, _, err := net.SplitHostPort(addr)
		if err != nil {
			return err
		}
		if !publicIP(net.ParseIP(host)) {
			return errors.New("source address is not a public internet address")
		}
		return nil
	}}
	return d.DialContext(ctx, network, address)
}

// Fetching is opt-in for exact public hostnames (or "*" for any public host),
// including every redirect host.
// This also works through the inherited cloud proxy; it never changes TLS trust.
func ValidateSourceURL(raw string, allowed []string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u == nil {
		return nil, errors.New("invalid URL")
	}
	host := strings.ToLower(u.Hostname())
	if (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || host == "" || u.Opaque != "" {
		return nil, errors.New("use an HTTP(S) URL without credentials")
	}
	// A fragment only selects a position in the page and is never sent.
	u.Fragment, u.RawFragment = "", ""
	if u.Port() != "" && u.Port() != "80" && u.Port() != "443" {
		return nil, errors.New("source URL uses an unsupported port")
	}
	if host == "localhost" || strings.HasSuffix(host, ".localhost") || strings.HasSuffix(host, ".local") || net.ParseIP(host) != nil || !strings.Contains(host, ".") {
		return nil, errors.New("URL import requires an allowlisted public hostname")
	}
	if allowsAnyPublicHost(allowed) {
		return u, nil
	}
	for _, h := range allowed {
		if host == strings.ToLower(strings.TrimSpace(h)) {
			return u, nil
		}
	}
	return nil, errors.New("source hostname is not enabled in TP_URL_HOSTS")
}
func SourceHTTP(allowed []string) *http.Client {
	c := &http.Client{Timeout: 45 * time.Second, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= 5 {
			return errors.New("too many redirects")
		}
		_, err := ValidateSourceURL(req.URL.String(), allowed)
		return err
	}}
	if allowsAnyPublicHost(allowed) {
		// Connect directly so the address check sees the real destination.
		c.Transport = &http.Transport{
			DialContext:           publicOnlyDial,
			TLSHandshakeTimeout:   15 * time.Second,
			ResponseHeaderTimeout: 30 * time.Second,
			MaxIdleConns:          20,
			IdleConnTimeout:       60 * time.Second,
		}
	}
	return c
}

var linkPattern = regexp.MustCompile(`(?i)https?://[^\s<>"]+`)

// LinksInText pulls every http(s) link out of free text such as a pasted
// list or a .txt file. Commas and parentheses are kept when they belong to the
// link, as in https://en.wikipedia.org/wiki/Grace_(theology).
func LinksInText(text string) []string {
	out := []string{}
	for _, match := range linkPattern.FindAllString(text, -1) {
		for match != "" {
			link := match
			match = ""
			// "https://a,https://b" is two links.
			if i := strings.Index(strings.ToLower(link), ",http"); i >= 0 && linkPattern.MatchString(link[i+1:]) {
				link, match = link[:i], link[i+1:]
			}
			link = trimLink(link)
			if u, err := url.Parse(link); err == nil && u.Hostname() != "" {
				out = append(out, link)
			}
		}
	}
	return out
}

// trimLink drops punctuation that surrounds a link instead of belonging to it.
func trimLink(link string) string {
	for link != "" {
		last := link[len(link)-1]
		unbalanced := (last == ')' && strings.Count(link, ")") > strings.Count(link, "(")) ||
			(last == ']' && strings.Count(link, "]") > strings.Count(link, "["))
		if !unbalanced && !strings.ContainsRune(",;'", rune(last)) {
			break
		}
		link = link[:len(link)-1]
	}
	return link
}

// SpreadsheetURLs reads links from a plain text list, or CSV/TSV or XLSX cells and hyperlink targets, with
// independent ZIP expansion bounds. Formulas/macros are never evaluated.
func SpreadsheetURLs(name string, raw []byte) ([]string, error) {
	cells := []string{}
	if strings.EqualFold(filepath.Ext(name), ".xlsx") {
		z, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
		if err != nil {
			return nil, errors.New("invalid XLSX")
		}
		if len(z.File) > 2000 {
			return nil, errors.New("spreadsheet has too many ZIP entries")
		}
		remaining := int64(16 << 20)
		for _, f := range z.File {
			if !strings.HasPrefix(f.Name, "xl/") || !(strings.HasSuffix(f.Name, ".xml") || strings.HasSuffix(f.Name, ".rels")) {
				continue
			}
			if f.UncompressedSize64 > uint64(remaining) {
				return nil, errors.New("spreadsheet expanded content exceeds 16 MiB")
			}
			r, e := f.Open()
			if e != nil {
				return nil, e
			}
			b, e := io.ReadAll(io.LimitReader(r, remaining+1))
			r.Close()
			remaining -= int64(len(b))
			if e != nil || remaining < 0 {
				return nil, errors.New("spreadsheet expanded content exceeds 16 MiB")
			}
			dec := xml.NewDecoder(bytes.NewReader(b))
			for {
				tok, e := dec.Token()
				if e == io.EOF {
					break
				}
				if e != nil {
					return nil, errors.New("invalid spreadsheet XML")
				}
				switch t := tok.(type) {
				case xml.CharData:
					cells = append(cells, string(t))
				case xml.StartElement:
					for _, a := range t.Attr {
						if a.Name.Local == "Target" {
							cells = append(cells, a.Value)
						}
					}
				}
				if len(cells) > 200000 {
					return nil, errors.New("spreadsheet has too many cells")
				}
			}
		}
	} else if strings.EqualFold(filepath.Ext(name), ".txt") {
		cells = LinksInText(string(decodeBOM(raw)))
	} else {
		// Excel exports start with a byte order mark, and titles often contain
		// unescaped quotes.
		r := csv.NewReader(bytes.NewReader(decodeBOM(raw)))
		r.LazyQuotes = true
		r.FieldsPerRecord = -1
		if strings.EqualFold(filepath.Ext(name), ".tsv") {
			r.Comma = '\t'
		}
		for {
			row, e := r.Read()
			if e == io.EOF {
				break
			}
			if e != nil {
				return nil, e
			}
			cells = append(cells, row...)
			if len(cells) > 200000 {
				return nil, errors.New("spreadsheet has too many cells")
			}
		}
	}
	result := []string{}
	seen := map[string]bool{}
	for _, cell := range cells {
		cell = strings.TrimSpace(cell)
		u, e := url.Parse(cell)
		if e != nil || !(u.Scheme == "https" || u.Scheme == "http") || u.Hostname() == "" {
			continue
		}
		if !seen[cell] {
			result = append(result, cell)
			seen[cell] = true
		}
		if len(result) > 5000 {
			return nil, errors.New("spreadsheet exceeds 5000 links")
		}
	}
	if len(result) == 0 {
		return nil, errors.New("no HTTP(S) links found in spreadsheet cells")
	}
	return result, nil
}

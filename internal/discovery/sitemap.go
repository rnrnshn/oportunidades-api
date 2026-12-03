package discovery

import (
	"encoding/xml"
	"strings"
	"time"
)

type SitemapEntry struct {
	URL     string
	LastMod *time.Time
}

type sitemapXML struct {
	XMLName  xml.Name
	URLs     []sitemapLoc `xml:"url"`
	Sitemaps []sitemapLoc `xml:"sitemap"`
}

type sitemapLoc struct {
	Loc     string `xml:"loc"`
	LastMod string `xml:"lastmod"`
}

// ParseSitemap returns page entries for a urlset, or child sitemap entries for a sitemapindex.
func ParseSitemap(body []byte) (entries []SitemapEntry, isIndex bool, err error) {
	var doc sitemapXML
	if err := xml.Unmarshal(body, &doc); err != nil {
		return nil, false, err
	}
	isIndex = doc.XMLName.Local == "sitemapindex"
	source := doc.URLs
	if isIndex {
		source = doc.Sitemaps
	}
	for _, item := range source {
		loc := strings.TrimSpace(item.Loc)
		if loc == "" {
			continue
		}
		entries = append(entries, SitemapEntry{URL: loc, LastMod: parseLastMod(item.LastMod)})
	}
	return entries, isIndex, nil
}

func parseLastMod(value string) *time.Time {
	value = strings.TrimSpace(value)
	for _, layout := range []string{time.RFC3339, "2006-01-02T15:04:05Z0700", time.DateOnly} {
		if parsed, err := time.Parse(layout, value); err == nil {
			return &parsed
		}
	}
	return nil
}

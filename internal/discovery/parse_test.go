package discovery

import (
	"strings"
	"testing"
	"time"
)

func TestRobotsUsesBotGroupOrWildcard(t *testing.T) {
	wildcard := ParseRobots("User-agent: Googlebot\nDisallow: /\n\nUser-agent: *\nDisallow: /wp-admin/\nAllow: /wp-admin/admin-ajax.php\nDisallow: /*.pdf$\n")
	cases := map[string]bool{
		"/vaga/contabilista/":      true,
		"/wp-admin/options.php":    false,
		"/wp-admin/admin-ajax.php": true,
		"/files/cv.pdf":            false,
		"/files/cv.pdf?x=1":        true,
	}
	for path, want := range cases {
		if got := wildcard.Allowed(path); got != want {
			t.Errorf("Allowed(%q) = %v, want %v", path, got, want)
		}
	}

	ours := ParseRobots("User-agent: *\nAllow: /\n\nUser-agent: OportunidadesBot\nUser-agent: OtherBot\nDisallow: /\n")
	if ours.Allowed("/vaga/x") {
		t.Fatal("group naming our bot was not applied")
	}
	linkedin := ParseRobots("User-agent: LinkedInBot\nAllow: /\n\nUser-agent: *\nDisallow: /\n")
	if linkedin.Allowed("/jobs") {
		t.Fatal("Disallow: / for * was not applied")
	}
	if !ParseRobots("").Allowed("/anything") {
		t.Fatal("empty robots.txt must allow everything")
	}
}

func TestParseSitemapIndexAndURLSet(t *testing.T) {
	index := `<?xml version="1.0"?><sitemapindex xmlns="http://www.sitemaps.org/schemas/sitemap/0.9">
<sitemap><loc>https://njobs.co.mz/vaga-sitemap.xml</loc><lastmod>2026-12-02T15:36:15+00:00</lastmod></sitemap></sitemapindex>`
	entries, isIndex, err := ParseSitemap([]byte(index))
	if err != nil || !isIndex || len(entries) != 1 || entries[0].URL != "https://njobs.co.mz/vaga-sitemap.xml" {
		t.Fatalf("index: %v %v %+v", err, isIndex, entries)
	}

	urlset := `<urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9">
<url><loc> https://njobs.co.mz/vaga/gestor/ </loc><lastmod>2026-12-02</lastmod></url><url><loc>https://njobs.co.mz/vaga/b/</loc></url></urlset>`
	entries, isIndex, err = ParseSitemap([]byte(urlset))
	if err != nil || isIndex || len(entries) != 2 {
		t.Fatalf("urlset: %v %v %+v", err, isIndex, entries)
	}
	if entries[0].URL != "https://njobs.co.mz/vaga/gestor/" || entries[0].LastMod == nil || !entries[0].LastMod.Equal(time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC)) || entries[1].LastMod != nil {
		t.Fatalf("entries = %+v", entries)
	}
}

func TestSourcesAreConsistent(t *testing.T) {
	seen := map[string]bool{}
	for _, source := range Sources {
		if seen[source.Key] {
			t.Fatalf("duplicate key %s", source.Key)
		}
		seen[source.Key] = true
		if !strings.HasPrefix(source.BaseURL, "https://") || len(source.AllowedHosts) == 0 {
			t.Fatalf("%s: base URL must be HTTPS and hosts listed", source.Key)
		}
		if len(source.Sitemaps) > 0 && source.Vacancy == nil {
			t.Fatalf("%s: sitemaps without a vacancy pattern", source.Key)
		}
	}
	if !Sources[1].Vacancy.MatchString("https://njobs.co.mz/vaga/supervisor-de-armazem-2/") || Sources[1].Vacancy.MatchString("https://njobs.co.mz/sobre/") {
		t.Fatal("njobs vacancy pattern")
	}
	if _, ok := SourceByKey("linkedin"); ok {
		t.Fatal("LinkedIn must not be a source")
	}
}

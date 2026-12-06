package discovery

import "testing"

// mmo's vacancies live on emprego.mmo.co.mz; www.mmo.co.mz only links to them from daily digests.
func TestMMOSourceRules(t *testing.T) {
	source, ok := SourceByKey("mmo")
	if !ok {
		t.Fatal("mmo source missing")
	}
	if !source.ChildSitemap.MatchString("https://emprego.mmo.co.mz/job_listing-sitemap.xml") || source.ChildSitemap.MatchString("https://emprego.mmo.co.mz/company-sitemap1.xml") {
		t.Error("child sitemap rule must keep job_listing sitemaps only")
	}
	for url, want := range map[string]bool{
		"https://emprego.mmo.co.mz/vaga/rig-mechanic-saipem/":                         true,
		"https://emprego.mmo.co.mz/vagas/":                                            false,
		"https://www.mmo.co.mz/vagas/vagas-de-emprego-do-dia-04-de-dezembro-de-2026/": false,
	} {
		if got := source.Vacancy.MatchString(url); got != want {
			t.Errorf("Vacancy(%q) = %v, want %v", url, got, want)
		}
	}
}

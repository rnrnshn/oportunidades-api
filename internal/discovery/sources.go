package discovery

import (
	"regexp"
	"time"
)

// Source is a job site Oportunidades may read. The list is fixed in code: adding a
// source needs a code change and a terms-of-use review (docs/plans/student-matching.md).
// robots.txt was checked on 2026-12-03; every source starts inactive.
type Source struct {
	Key          string
	Name         string
	BaseURL      string
	AllowedHosts []string
	// Sitemaps are read in order. An index is followed one level, only to child
	// sitemaps whose URL matches ChildSitemap.
	Sitemaps     []string
	ChildSitemap *regexp.Regexp
	// Vacancy selects the sitemap URLs that are single job vacancies.
	Vacancy *regexp.Regexp
	// MaxAge skips sitemap entries whose lastmod is older.
	MaxAge time.Duration
	// Unverified means the URL rules are a first guess; check them during the terms review.
	Unverified bool
}

const defaultMaxAge = 60 * 24 * time.Hour

var Sources = []Source{
	{
		Key: "emprego_co_mz", Name: "emprego.co.mz", BaseURL: "https://www.emprego.co.mz",
		AllowedHosts: []string{"emprego.co.mz", "www.emprego.co.mz"},
		Sitemaps:     []string{"https://www.emprego.co.mz/sitemap_index.xml"},
		ChildSitemap: regexp.MustCompile(`/job-sitemap\d*\.xml$`),
		Vacancy:      regexp.MustCompile(`^https://www\.emprego\.co\.mz/vaga/[^/]+/?$`),
		MaxAge:       defaultMaxAge,
	},
	{
		Key: "njobs", Name: "nJOBS", BaseURL: "https://njobs.co.mz",
		AllowedHosts: []string{"njobs.co.mz", "www.njobs.co.mz"},
		Sitemaps:     []string{"https://njobs.co.mz/sitemap_index.xml"},
		ChildSitemap: regexp.MustCompile(`/vaga-sitemap\d*\.xml$`),
		Vacancy:      regexp.MustCompile(`^https://njobs\.co\.mz/vaga/[^/]+/?$`),
		MaxAge:       defaultMaxAge,
	},
	{
		// The vacancies live on emprego.mmo.co.mz; www.mmo.co.mz only posts daily digests that link there.
		Key: "mmo", Name: "MMO Emprego", BaseURL: "https://emprego.mmo.co.mz",
		AllowedHosts: []string{"emprego.mmo.co.mz"},
		Sitemaps:     []string{"https://emprego.mmo.co.mz/sitemap_index.xml"},
		ChildSitemap: regexp.MustCompile(`/job_listing-sitemap\d*\.xml$`),
		Vacancy:      regexp.MustCompile(`^https://emprego\.mmo\.co\.mz/vaga/[^/]+/?$`),
		MaxAge:       defaultMaxAge,
	},
	{
		Key: "trovagas", Name: "Trovagas", BaseURL: "https://www.trovagas.com",
		AllowedHosts: []string{"trovagas.com", "www.trovagas.com"},
		Sitemaps:     []string{"https://www.trovagas.com/sitemap.xml"},
		ChildSitemap: regexp.MustCompile(`sitemap`),
		Vacancy:      regexp.MustCompile(`^https://www\.trovagas\.com/.*(vaga|emprego|job).*$`),
		MaxAge:       defaultMaxAge, Unverified: true,
	},
	{
		Key: "vagasempregos", Name: "Vagas & Empregos", BaseURL: "https://vagasempregos.co.mz",
		AllowedHosts: []string{"vagasempregos.co.mz", "www.vagasempregos.co.mz"},
		// sitemap-vagas.xml was empty on 2026-12-03.
		Sitemaps:     []string{"https://vagasempregos.co.mz/sitemap.xml"},
		ChildSitemap: regexp.MustCompile(`/sitemap-vagas\.xml$`),
		Vacancy:      regexp.MustCompile(`^https://vagasempregos\.co\.mz/vagas?/[^/]+/?$`),
		MaxAge:       defaultMaxAge, Unverified: true,
	},
	{
		Key: "contact", Name: "CONTACT", BaseURL: "https://contact.co.mz",
		AllowedHosts: []string{"contact.co.mz", "www.contact.co.mz"},
		// No sitemap found on 2026-12-03; needs a listing-page rule before activation.
		Unverified: true,
	},
	{
		Key: "sdo", Name: "SDO Moçambique", BaseURL: "https://sdo.co.mz",
		AllowedHosts: []string{"sdo.co.mz", "www.sdo.co.mz"},
		Sitemaps:     []string{"https://sdo.co.mz/sitemap_index.xml"},
		ChildSitemap: regexp.MustCompile(`/post-sitemap\d*\.xml$`),
		Vacancy:      regexp.MustCompile(`^https://sdo\.co\.mz/[^/]*(vaga|recrutamento|concurso)[^/]*/?$`),
		MaxAge:       defaultMaxAge, Unverified: true,
	},
	{
		Key: "inep", Name: "INEP, IP (Portal de Emprego)", BaseURL: "https://inep.gov.mz",
		AllowedHosts: []string{"inep.gov.mz", "www.inep.gov.mz"},
		// The site timed out on 2026-12-03; robots.txt not checked.
		Unverified: true,
	},
}

func SourceByKey(key string) (Source, bool) {
	for _, source := range Sources {
		if source.Key == key {
			return source, true
		}
	}
	return Source{}, false
}

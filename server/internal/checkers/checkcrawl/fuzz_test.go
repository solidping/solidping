package checkcrawl

import (
	"net/url"
	"regexp"
	"strings"
	"testing"
)

// FuzzExtractRefs covers the HTML of a crawled page.
func FuzzExtractRefs(f *testing.F) {
	f.Add([]byte(`<base href="/a/"><a href="b">b</a><img srcset="c 1x, d 2x"><link rel="canonical" href="//acme.com">`))

	page := &url.URL{Scheme: "https", Host: "acme.com", Path: "/"}

	f.Fuzz(func(_ *testing.T, body []byte) {
		_ = extractRefs(body, page)
	})
}

// FuzzParseSitemap covers a sitemap or a sitemap index.
func FuzzParseSitemap(f *testing.F) {
	f.Add([]byte(`<urlset><url><loc>https://acme.com/</loc></url></urlset>`))
	f.Add([]byte(`<sitemapindex><sitemap><loc>https://acme.com/a.xml</loc></sitemap></sitemapindex>`))

	f.Fuzz(func(_ *testing.T, body []byte) {
		_, _ = parseSitemap(body)
	})
}

// FuzzRobots covers robots.txt, and compares the pattern matching with the
// regular expression the pattern stands for.
func FuzzRobots(f *testing.F) {
	f.Add([]byte("User-agent: *\nDisallow: /a\nAllow: /a/ok\nSitemap: https://acme.com/s.xml"), "/*.php$", "/a.php")
	f.Add([]byte("Disallow: *"), "/a*b*$", "/a/b/c")
	f.Add([]byte("Disallow: *"), "/*.php$", "/a.php/b.php")

	f.Fuzz(func(t *testing.T, body []byte, pattern, path string) {
		_ = parseRobots(body)

		text, anchored := strings.CutSuffix(pattern, "$")
		expression := "(?s)^" + strings.ReplaceAll(regexp.QuoteMeta(text), `\*`, ".*")

		if anchored {
			expression += "$"
		}

		// A regular expression reads characters, the matching reads bytes: they only
		// agree on ASCII. A backslash before a star would be read as quoted.
		if strings.ContainsFunc(text+path, func(char rune) bool { return char > 0x7e || char == '\\' }) {
			return
		}

		if want, got := regexp.MustCompile(expression).MatchString(path), robotsMatch(pattern, path); got != want {
			t.Fatalf("pattern %q on %q: %v, want %v", pattern, path, got, want)
		}
	})
}

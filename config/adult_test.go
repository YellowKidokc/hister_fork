// SPDX-License-Identifier: AGPL-3.0-or-later

package config

import "testing"

func TestAdultSitesSkippedByDefault(t *testing.T) {
	for _, u := range []string{"https://www.pornhub.com/x", "https://xvideos.com", "http://foo.onlyfans.com/a", "https://sex.com/"} {
		if !IsAdult(u) || !(&Rules{}).IsSkip(u) {
			t.Errorf("%s not blocked", u)
		}
	}
	for _, u := range []string{"https://www.essex.ac.uk", "https://example.com/porn-addiction-research", "https://arxiv.org", "https://middlesex.edu", "https://unisex.com"} {
		if IsAdult(u) || (&Rules{}).IsSkip(u) {
			t.Errorf("%s wrongly blocked", u)
		}
	}
	off := false
	if (&Rules{BlockAdult: &off}).IsSkip("https://pornhub.com") {
		t.Error("block_adult=false still blocks")
	}
}

func TestDefaultIgnoresRobots(t *testing.T) {
	if !CreateDefaultConfig().Crawler.NoRobots {
		t.Fatal("default crawler should ignore robots.txt")
	}
}

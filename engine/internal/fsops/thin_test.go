package fsops

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"testing"
	"time"
)

func TestThin(t *testing.T) {
	now := time.Date(2026, 12, 23, 15, 30, 0, 0, time.UTC) // a Wednesday
	ago := func(d time.Duration) savedVersion { return savedVersion{id: d.String(), at: now.Add(-d)} }
	const day = 24 * time.Hour
	for name, c := range map[string]struct{ versions, gone []savedVersion }{
		"nothing": {},
		"the last hour": {
			versions: []savedVersion{ago(time.Second), ago(2 * time.Second), ago(59 * time.Minute)},
		},
		"the last of each hour": {
			// 13:10, 13:50, 12:05, 12:06
			versions: []savedVersion{ago(140 * time.Minute), ago(100 * time.Minute), ago(205 * time.Minute), ago(204 * time.Minute)},
			gone:     []savedVersion{ago(140 * time.Minute), ago(205 * time.Minute)},
		},
		"the last of each day": {
			versions: []savedVersion{ago(3 * day), ago(3*day + time.Hour), ago(4 * day)},
			gone:     []savedVersion{ago(3*day + time.Hour)},
		},
		"the last of each week": {
			// Mondays are 11-16 and 11-23.
			versions: []savedVersion{ago(31 * day), ago(37 * day), ago(38 * day), ago(41 * day)},
			gone:     []savedVersion{ago(37 * day), ago(41 * day)},
		},
	} {
		t.Run(name, func(t *testing.T) {
			var want []string
			for _, v := range c.gone {
				want = append(want, v.id)
			}
			got := thin(c.versions, now)
			slices.Sort(want)
			slices.Sort(got)
			if !slices.Equal(got, want) {
				t.Errorf("deleted %v, want %v", got, want)
			}
		})
	}
}

// remaining is what is left of versions.
func remaining(versions []savedVersion, now time.Time) []savedVersion {
	gone := thin(versions, now)
	return slices.DeleteFunc(slices.Clone(versions), func(v savedVersion) bool { return slices.Contains(gone, v.id) })
}

func TestAutosavesDontPushOutHistory(t *testing.T) {
	now := time.Date(2026, 12, 23, 15, 30, 0, 0, time.UTC)
	var versions []savedVersion
	for i := range 100 { // one a week
		versions = append(versions, savedVersion{id: fmt.Sprint("week ", i), at: now.Add(-time.Duration(100-i) * 7 * 24 * time.Hour)})
	}
	for i := range 700 { // one every 5 seconds
		versions = append(versions, savedVersion{id: fmt.Sprint("auto ", i), at: now.Add(-time.Duration(700-i) * 5 * time.Second)})
	}
	versions[len(versions)-1].keep = true
	left := remaining(versions, now)
	if len(left) != MaxVersions {
		t.Fatalf("%d left", len(left))
	}
	weeks := 0
	for _, v := range left {
		if v.id[:4] == "week" {
			weeks++
		}
	}
	if weeks != 100 || left[len(left)-1].id != "auto 699" {
		t.Errorf("%d weeks left, and last %s", weeks, left[len(left)-1].id)
	}
}

func TestProtectedVersionsStay(t *testing.T) {
	now := time.Now()
	var versions []savedVersion
	for i := range 2 * MaxVersions {
		versions = append(versions, savedVersion{id: fmt.Sprint(i), at: now.Add(-time.Duration(i) * time.Minute), keep: i%3 != 0})
	}
	left := map[string]bool{}
	for _, v := range remaining(versions, now) {
		left[v.id] = true
	}
	for _, v := range versions {
		if v.keep && !left[v.id] {
			t.Fatalf("%s is gone", v.id)
		}
	}
}

// Thinning after every save keeps as much as thinning once would, give or take.
func TestThinningOverTime(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	end := now.Add(200 * 24 * time.Hour)
	var versions []savedVersion
	for i := 0; now.Before(end); i++ {
		now = now.Add(time.Duration(r.IntN(120)) * time.Minute)
		if len(versions) > 0 {
			versions[len(versions)-1].keep = false
		}
		versions = append(versions, savedVersion{id: fmt.Sprint(i), at: now, keep: true})
		versions = remaining(versions, now)
	}
	var days, weeks int
	for _, v := range versions {
		switch age := now.Sub(v.at); {
		case age > 30*24*time.Hour:
			weeks++
		case age > 24*time.Hour:
			days++
		}
	}
	if days < 29 || days > 31 || weeks < 23 || weeks > 26 {
		t.Errorf("%d days and %d weeks of %d versions", days, weeks, len(versions))
	}
}

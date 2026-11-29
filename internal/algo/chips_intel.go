package algo

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/fantasypl/mcp/internal/fpl"
)

// Community intel is scraped from articles, so it is noisy in three ways
// the fixture list can correct:
//
//  1. Team names: the alias table covers every club that has been in the
//     Premier League recently, so a page can name a club that has since
//     been relegated (WHU, SOU and WOL are not in the 2026-27 league).
//  2. Team lists: a mention picks up every club named within a few hundred
//     characters, so a paragraph listing a whole round of fixtures reads as
//     "18 of 20 teams blank in GW34".
//  3. Status: one confirm word nearby, or an official source, marks a
//     mention "confirmed", even when FPL's own fixture list says otherwise.
//
// validateCommunityIntel applies those corrections before chip strategy
// uses the intel, and says what it changed.

// maxIntelTeamsPerMention is the most clubs one double or blank mention may
// name and still be believed. Real doubles and blanks involve a handful of
// clubs; ten or more reads as a list of fixtures picked up by the text
// window, not a prediction.
const maxIntelTeamsPerMention = 10

// validateCommunityIntel returns a copy of ci keeping only what the current
// season supports, plus notes saying what was left out or downgraded:
//
//   - teams not in this season's bootstrap are removed;
//   - gameweeks before nextGW, with no team left, or naming more than
//     maxIntelTeamsPerMention teams are dropped;
//   - "confirmed" stands only when the fixture list agrees (every named
//     team plays twice for a double, or not at all for a blank). Otherwise
//     the status becomes "predicted" and SourceStatus keeps the source's
//     word.
func validateCommunityIntel(ci *CommunityIntel, teams map[int]*fpl.Team, fixtures []fpl.Fixture, nextGW int) (*CommunityIntel, []string) {
	if ci == nil {
		return nil, nil
	}
	shortToID := make(map[string]int, len(teams))
	for id, t := range teams {
		if t != nil {
			shortToID[t.ShortName] = id
		}
	}

	out := &CommunityIntel{
		DGWs:           map[string]SourcedMention{},
		BGWs:           map[string]SourcedMention{},
		SourcesChecked: ci.SourcesChecked,
		Errors:         ci.Errors,
	}
	unknown := map[string]bool{}
	var notes []string
	var downgraded []string

	validate := func(kind string, in map[string]SourcedMention, dst map[string]SourcedMention, scheduled func(counts map[int]int, id int) bool) {
		for _, gwStr := range sortedGWKeys(in) {
			m := in[gwStr]
			gw, err := strconv.Atoi(gwStr)
			if err != nil || gw < nextGW {
				continue
			}
			var kept []string
			for _, short := range m.Teams {
				if _, ok := shortToID[short]; ok {
					kept = append(kept, short)
				} else {
					unknown[short] = true
				}
			}
			switch {
			case len(kept) == 0:
				notes = append(notes, fmt.Sprintf("GW%d %s left out: the source names no club in this season's Premier League.", gw, kind))
				continue
			case len(kept) > maxIntelTeamsPerMention:
				notes = append(notes, fmt.Sprintf("GW%d %s left out: the source names %d clubs, which reads as a list of fixtures rather than a %s.", gw, kind, len(kept), kind))
				continue
			}

			v := SourcedMention{Teams: kept, Status: "predicted", Sources: m.Sources}
			if m.Status == "confirmed" {
				counts := teamFixtureCounts(fixtures, gw)
				agrees := true
				for _, short := range kept {
					if !scheduled(counts, shortToID[short]) {
						agrees = false
						break
					}
				}
				if agrees {
					v.Status = "confirmed"
				} else {
					v.SourceStatus = "confirmed"
					downgraded = append(downgraded, fmt.Sprintf("GW%d %s", gw, kind))
				}
			}
			dst[gwStr] = v
		}
	}
	validate("double", ci.DGWs, out.DGWs, func(counts map[int]int, id int) bool { return counts[id] >= 2 })
	validate("blank", ci.BGWs, out.BGWs, func(counts map[int]int, id int) bool { return counts[id] == 0 })

	if len(unknown) > 0 {
		names := setKeys(unknown)
		notes = append([]string{fmt.Sprintf("%s named by a source but not in this season's Premier League, so left out.", strings.Join(names, ", "))}, notes...)
	}
	if len(downgraded) > 0 {
		notes = append(notes, fmt.Sprintf("%s: a source says confirmed, but FPL's fixture list does not show it yet, so the status is predicted (source_status keeps the source's word).", strings.Join(downgraded, ", ")))
	}
	return out, notes
}

// sortedGWKeys returns a gameweek-keyed map's keys in numeric order.
func sortedGWKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		a, _ := strconv.Atoi(keys[i])
		b, _ := strconv.Atoi(keys[j])
		return a < b
	})
	return keys
}

// seasonTagPattern finds a season written as "25-26" in a URL.
var seasonTagPattern = regexp.MustCompile(`(?:^|[^0-9])(\d{2})-(\d{2})(?:[^0-9]|$)`)

// seasonOf names the FPL season a moment falls in, e.g. "2026-27". A season
// starts in July.
func seasonOf(t time.Time) string {
	y := t.Year()
	if t.Month() < time.July {
		y--
	}
	return fmt.Sprintf("%d-%02d", y, (y+1)%100)
}

// otherSeasonInURL returns the season a URL names, such as "2025-26", when it
// names one that is not current. It returns "" when the URL names no
// season, or the current one.
func otherSeasonInURL(url, current string) string {
	for _, m := range seasonTagPattern.FindAllStringSubmatch(url, -1) {
		a, _ := strconv.Atoi(m[1])
		b, _ := strconv.Atoi(m[2])
		if (a+1)%100 != b {
			continue // not a season, e.g. a date range
		}
		season := fmt.Sprintf("20%02d-%02d", a, b)
		if season != current {
			return season
		}
	}
	return ""
}

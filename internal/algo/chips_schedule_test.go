package algo

import (
	"context"
	"strings"
	"testing"

	"github.com/fantasypl/mcp/internal/fpl"
)

// Tool bug 15: chip_plays_by_gw is a JSON object, so its keys come out in
// string order (1, 10, 2, ...). chip_plays lists the same data by
// gameweek number.
func TestChipPlaysAreOrderedByGameweek(t *testing.T) {
	e := newChipsEngine(t)
	b := e.client.(*StubClient).bootstrap
	for i := range b.Events {
		if b.Events[i].ID <= 12 {
			b.Events[i].Finished = true
			b.Events[i].ChipPlays = []fpl.ChipPlay{{ChipName: "bboost", NumPlayed: b.Events[i].ID}}
		}
	}
	got, err := e.ChipStrategy(context.Background(), 999001)
	if err != nil {
		t.Fatal(err)
	}
	plays := got.(*ChipStrategyResult).ChipPlays
	if len(plays) < 12 {
		t.Fatalf("got %d chip_plays rows, want at least 12", len(plays))
	}
	for i := 1; i < len(plays); i++ {
		if plays[i].Gameweek <= plays[i-1].Gameweek {
			t.Fatalf("chip_plays out of order at %d: GW%d after GW%d", i, plays[i].Gameweek, plays[i-1].Gameweek)
		}
	}
}

// Tool request 18: with first-half chips about to expire, the result
// warns how many gameweeks are left for them, and gives one schedule
// with every chip in its own gameweek.
func TestChipUseOrLoseAndSchedule(t *testing.T) {
	e := newChipsEngine(t)
	// Next gameweek is GW16: four gameweeks left, four chips.
	b := e.client.(*StubClient).bootstrap
	for i := range b.Events {
		ev := &b.Events[i]
		ev.IsCurrent, ev.IsNext = ev.ID == 15, ev.ID == 16
		ev.Finished = ev.ID <= 15
	}
	stub := e.client.(*StubClient)
	stub.picks[picksKey{999001, 15}] = stub.picks[picksKey{999001, 1}]
	stub.history[999001].Chips = nil

	got, err := e.ChipStrategy(context.Background(), 999001)
	if err != nil {
		t.Fatal(err)
	}
	r := got.(*ChipStrategyResult)
	if r.UseOrLose == nil {
		t.Fatal("use_or_lose missing before the GW19 deadline")
	}
	if r.UseOrLose.DeadlineGameweek != 19 || r.UseOrLose.GameweeksLeft != 4 || len(r.UseOrLose.ChipsLeft) != 4 {
		t.Errorf("use_or_lose = %+v, want deadline 19, 4 gameweeks and 4 chips left", r.UseOrLose)
	}
	if !strings.Contains(r.UseOrLose.Warning, "every remaining gameweek") {
		t.Errorf("warning = %q, want it to say every remaining gameweek needs a chip", r.UseOrLose.Warning)
	}
	if len(r.Schedule) != 4 {
		t.Fatalf("schedule = %+v, want 4 entries", r.Schedule)
	}
	seen := map[int]bool{}
	for i, s := range r.Schedule {
		if seen[s.Gameweek] {
			t.Errorf("GW%d scheduled twice", s.Gameweek)
		}
		seen[s.Gameweek] = true
		if s.Gameweek > 19 {
			t.Errorf("%s scheduled in GW%d, after the deadline", s.Chip, s.Gameweek)
		}
		if i > 0 && s.Gameweek < r.Schedule[i-1].Gameweek {
			t.Error("schedule is not in gameweek order")
		}
	}
}

// After the deadline the second-half chips are not under the GW19
// deadline, so there is no use_or_lose block.
func TestNoUseOrLoseInTheSecondHalf(t *testing.T) {
	e := newChipsEngine(t)
	b := e.client.(*StubClient).bootstrap
	for i := range b.Events {
		ev := &b.Events[i]
		ev.IsCurrent, ev.IsNext = ev.ID == 24, ev.ID == 25
		ev.Finished = ev.ID <= 24
	}
	stub := e.client.(*StubClient)
	stub.picks[picksKey{999001, 24}] = stub.picks[picksKey{999001, 1}]
	got, err := e.ChipStrategy(context.Background(), 999001)
	if err != nil {
		t.Fatal(err)
	}
	if u := got.(*ChipStrategyResult).UseOrLose; u != nil {
		t.Errorf("use_or_lose = %+v, want none after GW19", u)
	}
}

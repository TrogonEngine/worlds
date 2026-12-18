package life_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"slices"
	"testing"

	"github.com/trogonengine/core"
	"github.com/trogonengine/core/world"
	"github.com/trogonengine/procedural"
	"github.com/trogonengine/worlds/life"
)

func workshop(t *testing.T) life.Config {
	n := network(t, 42)
	station := life.Station{ID: "bench", Slots: []procedural.Cell{n.Landmarks[1].Cell}, UseSeconds: 10}
	return life.Config{Network: n, Options: life.Options{Routines: true, Roaming: true},
		Stations: []life.Station{station}, Residents: []life.Resident{
			{ID: "B", Home: n.Landmarks[1].Name, Shifts: []life.Shift{{Activity: "forge", Station: "bench"}}},
			{ID: "A", Home: "hub", Shifts: []life.Shift{{Activity: "forge", Station: "bench"}}},
		},
	}
}

func campaign(t *testing.T, cfg life.Config) *life.Town {
	t.Helper()
	w, err := life.NewCampaign(cfg)
	check(t, err)
	return w
}

func TestStationQueue(t *testing.T) {
	cfg := workshop(t)
	w := campaign(t, cfg)
	start := cfg.Network.Landmarks[0].Cell
	slot := cfg.Stations[0].Slots[0]
	steps := uint32(len(w.Route(start, slot)) - 1)
	a, b := actor(t, w, "A"), actor(t, w, "B")
	if !a.Travelling || a.UsingStation() || !b.Booking.Waiting() || a.Booking.Until != uint64(steps+10) {
		t.Fatal("bad first claim", a, b)
	}
	w.Advance(steps / 2)
	slices.Reverse(cfg.Residents)
	copy := campaign(t, cfg)
	check(t, copy.Restore(save(t, w)))
	copy.SetRegion(procedural.Region{})
	copy.Advance(steps - steps/2)
	if !actor(t, copy, "A").UsingStation() || actor(t, copy, "B").UsingStation() {
		t.Fatal("wrong user on arrival")
	}
	copy.Advance(9)
	before := save(t, copy)
	check(t, w.Restore(before))
	w.Advance(1)
	copy.Advance(1)
	if !bytes.Equal(save(t, w), save(t, copy)) || !actor(t, w, "B").UsingStation() || !actor(t, w, "A").Booking.Waiting() {
		t.Fatal("expired slot not handed off")
	}
	check(t, w.Respond("B", "alarm", "hub", 3))
	if actor(t, w, "B").Booking.Station != "" || !actor(t, w, "A").UsingStation() {
		t.Fatal("interruption kept slot")
	}
	w.Advance(3)
	if !actor(t, w, "B").Booking.Waiting() {
		t.Fatal("failed to rejoin")
	}
	check(t, w.SetRoadBlocked(slot, true))
	for _, id := range []string{"A", "B"} {
		if !actor(t, w, id).Booking.Waiting() {
			t.Fatal("closed slot in use", id)
		}
	}
	check(t, copy.Restore(save(t, w)))
	check(t, copy.SetRoadBlocked(slot, false))
	if actor(t, copy, "A").Booking.Waiting() && actor(t, copy, "B").Booking.Waiting() {
		t.Fatal("never reopened")
	}
}

func TestStationBatchMatchesTicks(t *testing.T) {
	cfg := workshop(t)
	cfg.Residents[0].Shifts = append(cfg.Residents[0].Shifts, life.Shift{Second: 190, Activity: "free"}, life.Shift{Second: 319, Activity: "rest", Place: "hub"})
	cfg.Residents[1].Shifts = append(cfg.Residents[1].Shifts, life.Shift{Second: 250, Activity: "rest", Place: "hub"})
	cfg.StartSecond = life.Day - 15
	a, b := campaign(t, cfg), campaign(t, cfg)
	for _, n := range []uint32{15, 10, 86, 131, 20, 90, life.Day - 337, 300} {
		a.Advance(n)
		for range n {
			b.Advance(1)
			if actor(t, b, "A").UsingStation() && actor(t, b, "B").UsingStation() {
				t.Fatal("double booking", b.Time())
			}
		}
		if !bytes.Equal(save(t, a), save(t, b)) {
			t.Fatal("time skip diverged", a.Time(), actor(t, a, "A"), actor(t, b, "A"))
		}
		check(t, b.Restore(save(t, a)))
	}
}

func TestStationSlotsAndValidation(t *testing.T) {
	cfg := workshop(t)
	hub := cfg.Network.Landmarks[0].Cell
	cfg.Stations[0].Slots = append(cfg.Stations[0].Slots, hub)
	w := campaign(t, cfg)
	for _, id := range []string{"A", "B"} {
		a := actor(t, w, id)
		if !a.UsingStation() || a.Booking.Slot != a.Position {
			t.Fatal("did not choose nearest", a)
		}
	}
	cfg.Stations[0].Slots[0] = hub
	if _, err := life.NewCampaign(cfg); err == nil {
		t.Fatal("overlapping slots accepted")
	}
	cfg.Options.Routines = false
	disabled := campaign(t, cfg)
	if actor(t, disabled, "A").Booking.Station != "" {
		t.Fatal("inactive routine got slot")
	}
	before := save(t, w)
	var slot struct {
		World, Checksum [32]byte
		Data            json.RawMessage
	}
	check(t, json.Unmarshal(before, &slot))
	// Forge a structurally valid snapshot with a matching checksum.
	var data map[string]json.RawMessage
	check(t, json.Unmarshal(slot.Data, &data))
	var people []struct{ Booking life.Booking }
	check(t, json.Unmarshal(data["People"], &people))
	old, _ := json.Marshal(people[1].Booking)
	dup, _ := json.Marshal(people[0].Booking)
	slot.Data = bytes.Replace(slot.Data, old, dup, 1)
	slot.Checksum = sha256.Sum256(slot.Data)
	corrupt, err := json.Marshal(slot)
	check(t, err)
	if w.Restore(corrupt) == nil || !bytes.Equal(before, save(t, w)) {
		t.Fatal("duplicate booking committed")
	}
}

func TestStationCheckpoint(t *testing.T) {
	cfg := workshop(t)
	gate := cfg.Stations[0].Slots[0]
	plugin := life.NewPlugin(cfg)
	cfg.Stations[0].Slots[0] = procedural.Cell{X: cfg.Network.Region.MaxX}
	app := engine(t, world.NewSimulation(), plugin)
	w := create(t, app, "station", core.WorldPlay)
	a, _ := life.Of(w)
	step(t, app, w, 1)
	hash := w.StateHash()
	check(t, a.SetRoadBlocked(gate, true))
	if hash == w.StateHash() {
		t.Fatal("gate missing from hash")
	}
	closed := w.StateHash()
	cp, err := w.CheckpointResources()
	check(t, err)
	for range 2 {
		check(t, a.SetRoadBlocked(gate, false))
		a.Advance(900)
		check(t, w.RestoreResources(cp))
		if w.StateHash() != closed || !a.RoadBlocked(gate) || !actor(t, a, "B").Booking.Waiting() {
			t.Fatal("checkpoint changed")
		}
	}
}

func TestSingleSecondUseAtFixedRate(t *testing.T) {
	cfg := workshop(t)
	cfg.Stations[0].UseSeconds = 1
	w := campaign(t, cfg)
	until := actor(t, w, "A").Booking.Until
	for range (until - 1) * 4 {
		w.Step(4)
	}
	for range 4 {
		if !actor(t, w, "A").UsingStation() {
			t.Fatal("lost use time after arrival")
		}
		w.Step(4)
	}
	if !actor(t, w, "B").UsingStation() {
		t.Fatal("missed handoff")
	}
}

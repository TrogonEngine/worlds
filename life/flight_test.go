package life_test

import (
	"bytes"
	"errors"
	"path/filepath"
	"testing"

	"github.com/trogonengine/core"
	cw "github.com/trogonengine/core/contracts/world"
	"github.com/trogonengine/core/world"
	"github.com/trogonengine/procedural"
	"github.com/trogonengine/worlds/life"
)

func carried(id string) life.Item {
	return life.Item{ID: id, Kind: "stone", Count: 1, Owner: life.Player, Holder: life.Player, Condition: 84}
}

func TestThrowRestoresFractionalFlight(t *testing.T) {
	cfg := buildings(t)
	cfg.Items = []life.Item{carried("stone")}
	start := func() *life.Town {
		w := campaign(t, cfg)
		_, err := w.EnterInterior("mill", cfg.Network.Landmarks[0].Cell)
		check(t, err)
		release := life.Placement{Interior: "mill", Cell: procedural.Cell{X: 4, Z: 3}, OffsetCM: [3]int32{50, 122, 50}, Rotation: [3]int32{0, 2000, 0}}
		check(t, w.Throw(life.Player, "stone", release, [3]int32{-400, 0, 0}))
		return w
	}
	a := start()
	for range 17 {
		a.Step(73)
	}
	it, _ := a.FindItem("stone")
	if !a.Airborne(it.ID) || it.Placement.Cell.X != 3 || it.Placement.OffsetCM[1] >= 122 || a.PickUp(life.Player, it.ID, it.Placement.Cell) == nil {
		t.Fatal("invalid flight", it)
	}
	path := filepath.Join(t.TempDir(), "flight.json")
	check(t, a.SaveFile(path))
	b := campaign(t, cfg)
	check(t, b.LoadFile(path))
	for range 30 {
		a.Step(73)
		b.Step(73)
		if !bytes.Equal(save(t, a), save(t, b)) {
			t.Fatal("substep drift after restore")
		}
	}
	it, _ = b.FindItem("stone")
	if b.Airborne(it.ID) || it.Placement.Cell.X != 2 || it.Placement.OffsetCM != [3]int32{50, 0, 50} || it.Placement.Rotation[1] != 2000 || it.Condition != 84 {
		t.Fatal("wrong landing", it)
	}
	for _, rate := range []int{1, 24, 60, 120, 144, 1000} {
		w := start()
		w.SetRegion(procedural.Region{})
		for range rate {
			w.Step(rate)
		}
		if !bytes.Equal(save(t, w), save(t, b)) {
			t.Fatal("tick rate changed landing", rate)
		}
	}
	c := start()
	c.Advance(3600)
	if !bytes.Equal(save(t, c), save(t, b)) || c.Time() != 0 {
		t.Fatal("objects-only time skip diverged")
	}
	check(t, c.PickUp(life.Player, "stone", it.Placement.Cell))
}

func TestInteriorWallsAndDoors(t *testing.T) {
	cfg := buildings(t)
	cfg.Items = []life.Item{carried("stone")}
	l := cfg.Interiors[0].Layout
	var open, locked bool
	for _, door := range l.Doors {
		if door.Lock < 0 && open || door.Lock >= 0 && locked {
			continue
		}
		open = open || door.Lock < 0
		locked = locked || door.Lock >= 0
		for _, center := range []bool{true, false} {
			w := campaign(t, cfg)
			_, err := w.EnterInterior("mill", cfg.Network.Landmarks[0].Cell)
			check(t, err)
			s := l.RoomSize
			c := procedural.Cell{X: door.A.X * s, Z: door.A.Z * s}
			velocity := [3]int32{}
			if door.B.X != door.A.X {
				c.X += s - 1
				if center {
					c.Z += s / 2
				}
				velocity[0] = 400
			} else {
				c.Z += s - 1
				if center {
					c.X += s / 2
				}
				velocity[2] = 400
			}
			check(t, w.Throw(life.Player, "stone", life.Placement{Interior: "mill", Cell: c, OffsetCM: [3]int32{50, 122, 50}}, velocity))
			w.Advance(1)
			it, _ := w.FindItem("stone")
			got := it.Placement.Cell
			room := procedural.Cell{X: got.X / s, Z: got.Z / s}
			want := door.A
			if door.Lock < 0 && center {
				want = door.B
			}
			if room != want || w.Airborne("stone") {
				t.Fatal("crossed wrong wall", door, center, it)
			}
		}
	}
	if !open || !locked {
		t.Fatal("expected both open and locked doors")
	}
}

func TestThrowGateAndSettlement(t *testing.T) {
	cfg := buildings(t)
	cfg.Options.Roaming = true
	cfg.Items = []life.Item{carried("a"), carried("b")}
	w := campaign(t, cfg)
	a := cfg.Network.Landmarks[0].Cell
	gate := w.Route(a, cfg.Network.Landmarks[1].Cell)[1]
	check(t, w.SetRoadBlocked(gate, true))
	vel := [3]int32{(gate.X - a.X) * 900, 0, (gate.Z - a.Z) * 900}
	release := life.Placement{Cell: a, OffsetCM: [3]int32{50, 200, 50}}
	before := save(t, w)
	if w.Throw(life.Player, "a", release, [3]int32{4000, 0, 0}) == nil || !bytes.Equal(before, save(t, w)) {
		t.Fatal("invalid throw took inventory")
	}
	check(t, w.Throw(life.Player, "b", release, vel))
	check(t, w.Throw(life.Player, "a", release, vel))
	w.Step(60)
	contact := life.Placement{Cell: a, OffsetCM: [3]int32{25, 94, 75}}
	check(t, w.Settle("a", contact))
	w.Advance(5)
	it, _ := w.FindItem("a")
	if it.Placement != contact || w.Airborne("a") {
		t.Fatal("manual settlement lost")
	}
	it, _ = w.FindItem("b")
	if it.Placement.Cell != a || it.Placement.OffsetCM[1] != 0 || w.Airborne("b") {
		t.Fatal("closed gate bypassed", it)
	}
	if err := town(t, nil, life.Options{}, nil).Throw(life.Player, "a", release, vel); !errors.Is(err, life.ErrDisabled) {
		t.Fatal(err)
	}
}

func TestFlightProjectionAndRewind(t *testing.T) {
	cfg := buildings(t)
	cfg.Items = []life.Item{carried("stone")}
	app := engine(t, world.NewSimulation(), life.NewPlugin(cfg))
	w := create(t, app, "throws", core.WorldPlay)
	a, _ := life.Of(w)
	s, _ := cw.StoreOf(w)
	_, err := a.EnterInterior("mill", cfg.Network.Landmarks[0].Cell)
	check(t, err)
	a.SetRegion(procedural.Region{MaxX: 4, MaxZ: 8})
	check(t, a.Throw(life.Player, "stone", life.Placement{Interior: "mill", Cell: procedural.Cell{X: 2, Z: 2}, OffsetCM: [3]int32{50, 122, 50}}, [3]int32{400, 0, 0}))
	step(t, app, w, 5)
	cp, err := w.CheckpointResources()
	check(t, err)
	hash, tick := w.StateHash(), w.Tick()
	e, ok := s.Lookup(life.ItemEntity("stone"))
	if !ok {
		t.Fatal("missing flying item")
	}
	pos := s.Get(e, cw.TransformComponentID).(*cw.Transform).Position
	step(t, app, w, 1)
	next := s.Get(e, cw.TransformComponentID).(*cw.Transform).Position
	if next[0] <= pos[0] || next[1] >= pos[1] {
		t.Fatal("stale flying transform", pos, next)
	}
	step(t, app, w, 30)
	if s.Len() != 0 || a.Airborne("stone") {
		t.Fatal("offscreen landing failed")
	}
	check(t, w.RestoreResources(cp))
	check(t, w.SetTick(tick))
	if w.StateHash() != hash || !a.Airborne("stone") {
		t.Fatal("flight checkpoint lost")
	}
	a.SetRegion(procedural.Region{MaxX: 8, MaxZ: 8})
	step(t, app, w, 31)
	e, ok = s.Lookup(life.ItemEntity("stone"))
	if !ok || s.Len() != 1 || s.Get(e, cw.TransformComponentID).(*cw.Transform).Position[1] != 1.5 {
		t.Fatal("landing projection wrong")
	}
}

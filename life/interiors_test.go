package life_test

import (
	"bytes"
	"errors"
	"path/filepath"
	"slices"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core"
	cw "github.com/trogonengine/core/contracts/world"
	"github.com/trogonengine/core/world"
	"github.com/trogonengine/procedural"
	"github.com/trogonengine/worlds"
	"github.com/trogonengine/worlds/life"
)

func buildings(t *testing.T) life.Config {
	t.Helper()
	gen, err := worlds.NewInteriors(worlds.DefaultInteriorConfig())
	check(t, err)
	layout, err := gen.Generate(t.Context(), 42)
	check(t, err)
	return life.Config{Options: life.Options{PersistentDrops: true}, Network: network(t, 42),
		Interiors: []life.Interior{
			{ID: "mill", Entrance: "hub", Layout: layout, FloorCM: 150},
			{ID: "shop", Entrance: "landmark/0", Layout: layout, FloorCM: -250},
		},
	}
}

func TestInteriorIsolationAndRestart(t *testing.T) {
	cfg := buildings(t)
	n := cfg.Network
	hub, shop := n.Landmarks[0].Cell, n.Landmarks[1].Cell
	cell := procedural.Cell{X: 2, Z: 3}
	for _, id := range []string{"mill", "shop", ""} {
		cfg.Items = append(cfg.Items, life.Item{ID: "tool-" + id, Kind: "tool", Count: 1, Condition: 82, Placement: life.Placement{Interior: id, Cell: cell}})
	}
	w := campaign(t, cfg)
	if _, err := w.EnterInterior("shop", hub); err == nil {
		t.Fatal("remote entry")
	}
	spawn, err := w.EnterInterior("mill", hub)
	check(t, err)
	if _, err := w.EnterInterior("shop", shop); err == nil {
		t.Fatal("nested transition")
	}
	if _, err := w.ExitInterior(procedural.Cell{X: -1}); err == nil {
		t.Fatal("remote exit")
	}
	if w.PickUp(life.Player, "tool-shop", cell) == nil || w.PickUp(life.Player, "tool-", cell) == nil {
		t.Fatal("picked up across spaces")
	}
	if w.Settle("tool-shop", life.Placement{Cell: cell, Interior: "mill"}) == nil {
		t.Fatal("settled across spaces")
	}
	check(t, w.PickUp(life.Player, "tool-mill", cell))
	if w.Drop(life.Player, "tool-mill", life.Placement{Cell: cell}) == nil {
		t.Fatal("dropped outside from inside")
	}
	door, err := w.ExitInterior(spawn)
	check(t, err)
	if door != hub {
		t.Fatal("wrong return point")
	}
	spawn, err = w.EnterInterior("shop", shop)
	check(t, err)
	spot := life.Placement{Cell: cell, Interior: "shop", OffsetCM: [3]int32{14, 50, 98}, Rotation: [3]int32{0, -19000, 1700}}
	check(t, w.Drop(life.Player, "tool-mill", spot))
	path := filepath.Join(t.TempDir(), "slot")
	check(t, w.SaveFile(path))
	slices.Reverse(cfg.Interiors)
	reopened := campaign(t, cfg)
	check(t, reopened.LoadFile(path))
	if reopened.ActiveInterior() != "shop" || !bytes.Equal(save(t, w), save(t, reopened)) {
		t.Fatal("wrong active building or state")
	}
	room, ok := cfg.Interiors[0].RoomRegion(procedural.Cell{})
	if !ok || len(reopened.GroundItems(room)) != 2 || len(reopened.GroundItemsIn("mill", room)) != 0 || len(reopened.GroundItemsIn("", room)) != 1 {
		t.Fatal("items duplicated or lost")
	}
	if it, ok := reopened.FindItem("tool-mill"); !ok || it.Placement != spot || it.Condition != 82 {
		t.Fatal("lost pose", it)
	}
	check(t, reopened.PickUp(life.Player, "tool-mill", cell))
	if len(reopened.GroundItems(room)) != 1 {
		t.Fatal("pickup affected other item")
	}
	door, err = reopened.ExitInterior(spawn)
	check(t, err)
	if door != shop || reopened.ActiveInterior() != "" || len(reopened.GroundItems(room)) != 1 {
		t.Fatal("wrong outdoor state")
	}
}

func TestInteriorProjectionAndCheckpoint(t *testing.T) {
	cfg := buildings(t)
	cfg.Options.Roaming = true
	cfg.Residents = residents()
	cell := procedural.Cell{X: 2, Z: 3}
	for _, in := range cfg.Interiors {
		cfg.Items = append(cfg.Items, life.Item{ID: in.ID, Kind: "book", Count: 1, Placement: life.Placement{Interior: in.ID, Cell: cell, OffsetCM: [3]int32{50, 25, 75}}})
	}
	p := life.NewPlugin(cfg)
	cfg.Interiors[0].Layout.RoomSize = 1
	app := engine(t, world.NewSimulation(), p)
	w := create(t, app, "interiors", core.WorldPlay)
	a, _ := life.Of(w)
	s, _ := cw.StoreOf(w)
	step(t, app, w, 1)
	if s.Len() != 2 {
		t.Fatal("leaked indoor entities")
	}
	old := actor(t, a, "Rui").Position
	entrance := cfg.Network.Landmarks[0].Cell
	spawn, err := a.EnterInterior("mill", entrance)
	check(t, err)
	step(t, app, w, 60)
	if actor(t, a, "Rui").Position == old {
		t.Fatal("outdoor simulation froze")
	}
	e, ok := s.Lookup(life.ItemEntity("mill"))
	if !ok || s.Len() != 1 {
		t.Fatal("expected one indoor item")
	}
	tr := s.Get(e, cw.TransformComponentID).(*cw.Transform)
	if tr.Position != (mgl32.Vec3{2.5, 1.75, 3.75}) {
		t.Fatal(tr.Position)
	}
	a.SetRegion(procedural.Region{MaxX: 8, MaxZ: 8})
	step(t, app, w, 1)
	hash, tick := w.StateHash(), w.Tick()
	cp, err := w.CheckpointResources()
	check(t, err)
	for range 2 {
		a.SetRegion(procedural.Region{})
		step(t, app, w, 1)
		if s.Len() != 0 {
			t.Fatal("room did not unload")
		}
		_, err = a.ExitInterior(spawn)
		check(t, err)
		_, err = a.EnterInterior("shop", cfg.Network.Landmarks[1].Cell)
		check(t, err)
		step(t, app, w, 1)
		if _, ok := s.Lookup(life.ItemEntity("shop")); !ok || s.Len() != 1 {
			t.Fatal("wrong interior projection")
		}
		check(t, w.RestoreResources(cp))
		check(t, w.SetTick(tick))
		if a.ActiveInterior() != "mill" || w.StateHash() != hash {
			t.Fatal("interior checkpoint lost")
		}
		step(t, app, w, 1)
		if _, ok := s.Lookup(life.ItemEntity("mill")); !ok || s.Len() != 1 {
			t.Fatal("stale room after rewind")
		}
	}
}

func TestInteriorErrand(t *testing.T) {
	cfg := buildings(t)
	cfg.Residents = residents()
	cfg.Options.Errands = true
	hub, door := cfg.Network.Landmarks[0].Cell, cfg.Network.Landmarks[1].Cell
	cell := procedural.Cell{X: 2, Z: 3}
	cfg.Items = []life.Item{{ID: "journal", Kind: "book", Count: 1, Owner: "Rui", Placement: life.Placement{Cell: cell, Interior: "shop"}}}
	w := campaign(t, cfg)
	j, err := w.Request("Rui", hub)
	check(t, err)
	if c, ok := w.Objective(j); !ok || c != door || j.ItemID != "journal" {
		t.Fatal("wrong waypoint")
	}
	if id, c, ok := w.ObjectiveLocation(j); !ok || id != "shop" || c != cell {
		t.Fatal("wrong objective")
	}
	spawn, err := w.EnterInterior("shop", door)
	check(t, err)
	if c, _ := w.Objective(j); c != cell {
		t.Fatal("lost local target")
	}
	check(t, w.PickUp(life.Player, j.ItemID, cell))
	if c, _ := w.Objective(j); c != spawn || w.Deliver(j, hub) == nil {
		t.Fatal("remote delivery")
	}
	_, err = w.ExitInterior(spawn)
	check(t, err)
	check(t, w.Deliver(j, hub))
}

func TestInteriorValidation(t *testing.T) {
	if _, err := town(t, nil, life.Options{}, nil).EnterInterior("mill", procedural.Cell{}); !errors.Is(err, life.ErrDisabled) {
		t.Fatal(err)
	}
	cfg := buildings(t)
	w := campaign(t, cfg)
	if err := w.AddItem(life.Item{ID: "a", Kind: "tool", Count: 1, Placement: life.Placement{Interior: "mill", Cell: procedural.Cell{X: 48}}}); err == nil {
		t.Fatal("accepted out of bounds")
	}
	cfg.Interiors[0].FloorCM++
	other := campaign(t, cfg)
	if w.Restore(save(t, other)) == nil {
		t.Fatal("incompatible building accepted")
	}
	cfg.Interiors[0].ID = "shop"
	if _, err := life.NewCampaign(cfg); err == nil {
		t.Fatal("duplicate id")
	}
}

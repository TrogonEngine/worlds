package life_test

import (
	"bytes"
	"cmp"
	"fmt"
	"math/rand/v2"
	"slices"
	"testing"

	"github.com/trogonengine/core"
	cw "github.com/trogonengine/core/contracts/world"
	"github.com/trogonengine/core/world"
	"github.com/trogonengine/procedural"
	"github.com/trogonengine/worlds/life"
)

func TestSpatialIndexAgainstFullScan(t *testing.T) {
	cfg := objectConfig(t, 2000)
	w := campaign(t, cfg)
	items := cfg.Items
	rng := rand.New(rand.NewPCG(42, 11))
	cell := func() procedural.Cell {
		return procedural.Cell{X: int32(rng.IntN(128) - 64), Z: int32(rng.IntN(128) - 64)}
	}
	var buf []life.Item
	for i := range 3000 {
		j := rng.IntN(len(items))
		it := &items[j]
		switch {
		case i%19 == 0:
			add := life.Item{ID: fmt.Sprintf("extra-%06d", 3000-i), Kind: "tool", Count: 1, Placement: life.Placement{Cell: cell()}}
			check(t, w.AddItem(add))
			items = append(items, add)
		case it.Holder != "":
			it.Holder = ""
			it.Placement = life.Placement{Cell: cell()}
			check(t, w.Drop(life.Player, it.ID, it.Placement))
		case i%4 == 0:
			check(t, w.PickUp(life.Player, it.ID, it.Placement.Cell))
			it.Holder, it.Placement = life.Player, life.Placement{}
		default:
			it.Placement.Cell = cell()
			check(t, w.Settle(it.ID, it.Placement))
		}
		if i%500 == 499 {
			check(t, w.Restore(save(t, w)))
		}
		if i%17 != 0 {
			continue
		}
		at := cell()
		r := procedural.Region{MinX: at.X, MinZ: at.Z, MaxX: at.X + int32(rng.IntN(37)), MaxZ: at.Z + int32(rng.IntN(37))}
		if i%289 == 0 {
			r = procedural.Region{MinX: -1 << 31, MinZ: -1 << 31, MaxX: 1<<31 - 1, MaxZ: 1<<31 - 1}
		}
		var want []life.Item
		for _, item := range items {
			c := item.Placement.Cell
			if item.Holder == "" && c.X >= r.MinX && c.Z >= r.MinZ && c.X < r.MaxX && c.Z < r.MaxZ {
				want = append(want, item)
			}
		}
		slices.SortFunc(want, func(a, b life.Item) int { return cmp.Compare(a.ID, b.ID) })
		buf = w.AppendGroundItems(buf[:0], r)
		if !slices.Equal(buf, want) {
			t.Fatalf("index mismatch at iteration %d: got %d want %d", i, len(buf), len(want))
		}
	}
}

func TestObjectHashInvalidationAndOrder(t *testing.T) {
	cfg := objectConfig(t, 256)
	cfg.Options.Errands = true
	cfg.Residents = residents()
	for i := range cfg.Items {
		cfg.Items[i].Owner = "Rui"
	}
	cfg.Items[0].Placement.Cell = cfg.Network.Landmarks[1].Cell
	items := cfg.Items
	cfg.Items = nil
	app := engine(t, world.NewSimulation(), life.NewPlugin(cfg))
	wa, wb := create(t, app, "a", core.WorldPlay), create(t, app, "b", core.WorldPlay)
	a, _ := life.Of(wa)
	b, _ := life.Of(wb)
	for i, it := range items {
		check(t, a.AddItem(it))
		check(t, b.AddItem(items[len(items)-i-1]))
		wa.StateHash()
		wb.StateHash()
	}
	equal := func() {
		t.Helper()
		if wa.StateHash() != wb.StateHash() || !bytes.Equal(save(t, a), save(t, b)) {
			t.Fatal("registration order changed hash or save")
		}
	}
	equal()
	diff := func() {
		t.Helper()
		if wa.StateHash() == wb.StateHash() {
			t.Fatal("mutation not reflected in hash")
		}
	}
	check(t, a.AllowPickup("Rui", items[2].ID, life.Player))
	diff()
	check(t, b.AllowPickup("Rui", items[2].ID, life.Player))
	equal()
	hub := cfg.Network.Landmarks[0].Cell
	j, err := a.Request("Rui", hub)
	check(t, err)
	jb, err := b.Request("Rui", hub)
	check(t, err)
	if j != jb || j.ItemID != items[0].ID {
		t.Fatal("owner selection depends on insertion order", j, jb)
	}
	check(t, a.PickUp(life.Player, j.ItemID, items[0].Placement.Cell))
	diff()
	check(t, b.PickUp(life.Player, j.ItemID, items[0].Placement.Cell))
	equal()
	check(t, a.Deliver(j, hub))
	check(t, b.Restore(save(t, a)))
	equal()
	spot := items[1].Placement
	spot.OffsetCM[1] = 52
	check(t, a.Settle(items[1].ID, spot))
	diff()
	check(t, b.Restore(save(t, a)))
	equal()
}

func TestSpawnBudgetRewindAndRegionChange(t *testing.T) {
	cfg := objectConfig(t, 1000)
	cfg.ItemSpawnBudget = 7
	var spawned int
	cfg.OnSpawn = func(_ *cw.CommandBuffer, _ cw.Ref, _ life.Spawn) { spawned++ }
	app := engine(t, world.NewSimulation(), life.NewPlugin(cfg))
	w := create(t, app, "budget", core.WorldPlay)
	a, _ := life.Of(w)
	store, _ := cw.StoreOf(w)
	tick := func() {
		t.Helper()
		spawned = 0
		step(t, app, w, 1)
		if spawned > 7 {
			t.Fatal("exceeded spawn budget", spawned)
		}
	}
	a.SetRegion(localWindow)
	tick()
	if store.Len() != 7 || a.PendingItemSpawns() != 57 {
		t.Fatal("initial batch", store.Len(), a.PendingItemSpawns())
	}
	cp, err := w.CheckpointResources()
	check(t, err)
	at := w.Tick()
	var after uint64
	for i := range 2 {
		tick()
		if store.Len() != 14 {
			t.Fatal("second batch")
		}
		if i == 0 {
			after = w.StateHash()
		} else if after != w.StateHash() {
			t.Fatal("rewind reordered queue")
		}
		check(t, w.RestoreResources(cp))
		check(t, w.SetTick(at))
	}
	// Collect a queued item. It must not materialize later.
	it := cfg.Items[70]
	check(t, a.PickUp(life.Player, it.ID, it.Placement.Cell))
	for range 12 {
		tick()
	}
	if _, ok := store.Lookup(life.ItemEntity(it.ID)); ok || store.Len() != 63 || a.PendingItemSpawns() != 0 {
		t.Fatal("stale queued pickup")
	}
	a.SetRegion(cfg.Network.Region)
	tick()
	if a.PendingItemSpawns() == 0 {
		t.Fatal("no queued work")
	}
	a.SetRegion(procedural.Region{})
	tick()
	if store.Len() != 0 || a.PendingItemSpawns() != 0 {
		t.Fatal("stale batch after leaving")
	}
	a.SetRegion(localWindow)
	for range 10 {
		tick()
	}
	if store.Len() != 63 {
		t.Fatal("incomplete return")
	}
}

func TestLargeCampaignStreaming(t *testing.T) {
	if testing.Short() {
		t.Skip("large campaign")
	}
	cfg := objectConfig(t, 100000)
	app := engine(t, world.NewSimulation(), life.NewPlugin(cfg))
	w := create(t, app, "large", core.WorldPlay)
	a, _ := life.Of(w)
	s, _ := cw.StoreOf(w)
	a.SetRegion(localWindow)
	step(t, app, w, 3)
	if s.Len() != 64 {
		t.Fatal("unexpected live count", s.Len())
	}
	buf := a.AppendGroundItems(nil, localWindow)
	if alloc := testing.AllocsPerRun(50, func() { buf = a.AppendGroundItems(buf[:0], localWindow) }); alloc != 0 {
		t.Fatal("steady query allocated", alloc)
	}
	changes := s.Changes()
	step(t, app, w, 5)
	if s.Changes() != changes {
		t.Fatal("idle tick dirtied the world")
	}
	// Destroyed projections must heal on the next engine step.
	id := life.ItemEntity(buf[0].ID)
	e, ok := s.Lookup(id)
	if !ok {
		t.Fatal("missing root")
	}
	check(t, s.Destroy(e))
	step(t, app, w, 1)
	if _, ok := s.Lookup(id); !ok || s.Len() != 64 {
		t.Fatal("missing replacement")
	}
	for i := range 50 {
		r := localWindow
		if i%2 == 0 {
			r.MinX++
			r.MaxX++
		}
		a.SetRegion(r)
		step(t, app, w, 1)
		if s.Len() != 64 {
			t.Fatal("wrong live count", i, s.Len())
		}
		for _, it := range a.GroundItems(r) {
			if _, ok := s.Lookup(life.ItemEntity(it.ID)); !ok {
				t.Fatal("missing root after pan", it.ID)
			}
		}
	}
}

func TestCheckpointPagesAcrossBranches(t *testing.T) {
	cfg := objectConfig(t, 385)
	items := cfg.Items
	cfg.Items = nil
	app := engine(t, world.NewSimulation(), life.NewPlugin(cfg))
	w := create(t, app, "branches", core.WorldPlay)
	town, _ := life.Of(w)
	town.SetRegion(localWindow)
	capture := func() func() {
		t.Helper()
		tick, hash := w.Tick(), w.StateHash()
		want, ground := save(t, town), town.GroundItems(localWindow)
		cp, err := w.CheckpointResources()
		check(t, err)
		return func() {
			t.Helper()
			check(t, w.RestoreResources(cp))
			check(t, w.SetTick(tick))
			if hash != w.StateHash() || !bytes.Equal(want, save(t, town)) || !slices.Equal(ground, town.GroundItems(localWindow)) {
				t.Fatal("rewind changed saved data, hash or spatial index")
			}
		}
	}
	empty := capture()
	for i := len(items) - 1; i >= 0; i-- {
		check(t, town.AddItem(items[i]))
	}
	step(t, app, w, 2)
	initial := capture()
	for _, i := range []int{0, 127, 128, 384} {
		check(t, town.PickUp(life.Player, items[i].ID, items[i].Placement.Cell))
	}
	check(t, town.Settle(items[160].ID, items[1].Placement))
	// Capture between a gameplay change and its projection into the store.
	changed := capture()
	step(t, app, w, 1)
	projected := capture()
	// Loading the save sorts physical slots but keeps the same item count.
	check(t, town.Restore(save(t, town)))
	step(t, app, w, 1)
	sorted := capture()
	for range 2 {
		initial()
		changed()
		step(t, app, w, 1)
		store, _ := cw.StoreOf(w)
		if store.Len() != 64 {
			t.Fatal("lost pending membership changes", store.Len())
		}
		projected()
		sorted()
		check(t, town.AddItem(carried("new")))
		changed()
		empty()
		check(t, town.AddItem(items[0]))
		initial()
	}
}

package life_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/trogonengine/procedural"
	"github.com/trogonengine/worlds"
	"github.com/trogonengine/worlds/life"
)

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
func network(t *testing.T, seed uint64) *worlds.Network {
	t.Helper()
	terrain, err := worlds.New(worlds.DefaultConfig())
	check(t, err)
	roads, err := terrain.Roads(worlds.DefaultRoadConfig())
	check(t, err)
	n, err := roads.Generate(t.Context(), seed, 1)
	check(t, err)
	return n
}
func residents() []life.Resident {
	return []life.Resident{
		{ID: "Rui", Home: "hub", Shifts: []life.Shift{
			{Second: 0, Activity: "work", Place: "landmark/1"},
			{Second: 500, Activity: "break"},
			{Second: 1000, Activity: "sleep", Place: "hub"},
		}},
		{ID: "Lua", Home: "landmark/0"},
	}
}
func town(t *testing.T, n *worlds.Network, o life.Options, people []life.Resident) *life.Town {
	t.Helper()
	w, err := life.New(n, o, people)
	check(t, err)
	return w
}
func actor(t *testing.T, w *life.Town, id string) life.Actor {
	t.Helper()
	a, ok := w.Lookup(id)
	if !ok {
		t.Fatal(id)
	}
	return a
}
func save(t *testing.T, w *life.Town) []byte {
	t.Helper()
	s, err := w.Save()
	check(t, err)
	return s
}

func TestOptIn(t *testing.T) {
	w := town(t, nil, life.Options{}, nil)
	before := save(t, w)
	w.Advance(life.Day)
	if !bytes.Equal(before, save(t, w)) {
		t.Fatal("disabled simulation changed")
	}
	n := network(t, 42)
	for mask := range 16 {
		o := life.Options{Routines: mask&1 != 0, Roaming: mask&2 != 0, Errands: mask&4 != 0, PersistentDrops: mask&8 != 0}
		w := town(t, n, o, residents())
		checkFlag := func(err error, enabled bool) {
			t.Helper()
			if enabled && err != nil || !enabled && !errors.Is(err, life.ErrDisabled) {
				t.Fatalf("mask %d: %v", mask, err)
			}
		}
		checkFlag(w.AddItem(life.Item{ID: "a", Kind: "ring", Count: 1, Holder: life.Player}), o.PersistentDrops)
		_, err := w.Request("Rui", n.Landmarks[0].Cell)
		checkFlag(err, o.Errands)
		checkFlag(w.Respond("Rui", "alert", "hub", 2), o.Routines)
		w.Advance(3)
		if o != (life.Options{}) {
			r := actor(t, w, "Rui")
			if (r.Activity == "work") != o.Routines || (actor(t, w, "Lua").Activity == "roam") != o.Roaming {
				t.Fatal(mask, r)
			}
		}
		restored := town(t, n, o, residents())
		check(t, restored.Restore(save(t, w)))
		if !bytes.Equal(save(t, w), save(t, restored)) {
			t.Fatal("roundtrip", mask)
		}
	}
}

func TestScheduleInterruptionAndMidnight(t *testing.T) {
	n := network(t, 42)
	w := town(t, n, life.Options{Routines: true}, residents())
	w.Advance(499)
	if actor(t, w, "Rui").Position != n.Landmarks[2].Cell {
		t.Fatal("did not reach work")
	}
	check(t, w.Respond("Rui", "shelter", "hub", 510))
	w.Advance(2)
	if actor(t, w, "Rui").Activity != "shelter" {
		t.Fatal("shift interrupted alarm")
	}
	w.Advance(508)
	r := actor(t, w, "Rui")
	if r.Activity != "sleep" || r.Position != n.Landmarks[0].Cell {
		t.Fatal(r)
	}
	w.Advance(life.Day - 1009)
	if actor(t, w, "Rui").Activity != "work" {
		t.Fatal("midnight")
	}
}

func TestOffscreenMovementAndDelivery(t *testing.T) {
	n := network(t, 42)
	opts := life.Options{Roaming: true, Errands: true}
	w := town(t, n, opts, residents())
	a := actor(t, w, "Rui")
	b := actor(t, w, "Lua")
	job, err := w.Request(a.ID, a.Position)
	check(t, err)
	w.Advance(1)
	if w.Deliver(job, b.Position) == nil {
		t.Fatal("stale delivery position accepted")
	}
	other := residents()
	slices.Reverse(other)
	copy := town(t, network(t, 42), opts, other)
	check(t, copy.Restore(save(t, w)))
	w.Advance(2000)
	seen := map[string]bool{}
	for range 2000 {
		prev := actor(t, copy, b.ID).Position
		copy.Advance(1)
		x := actor(t, copy, b.ID)
		seen[x.Destination] = true
		dx, dz := x.Position.X-prev.X, x.Position.Z-prev.Z
		if dx*dx+dz*dz > 1 || !n.Road(x.Position) {
			t.Fatal("jump or off-road", prev, x)
		}
	}
	if len(seen) < 2 || !bytes.Equal(save(t, w), save(t, copy)) {
		t.Fatal("roaming diverged", seen)
	}
	now := actor(t, copy, job.To)
	check(t, copy.Deliver(job, now.Position))
	if copy.Deliver(job, now.Position) == nil {
		t.Fatal("double completion")
	}
	if _, err := copy.Request(a.ID, actor(t, copy, a.ID).Position); err == nil {
		t.Fatal("no cooldown")
	}
}

func TestPersistentDropsAcrossRestart(t *testing.T) {
	n := network(t, 42)
	opts := life.Options{PersistentDrops: true}
	w := town(t, n, opts, nil)
	item := life.Item{ID: "ring-17", Kind: "ring", Count: 2, Owner: life.Player, Holder: life.Player, Condition: 71}
	check(t, w.AddItem(item))
	if w.AddItem(item) == nil {
		t.Fatal("duplicate ID")
	}
	c := n.Landmarks[0].Cell
	spot := life.Placement{Cell: c, OffsetCM: [3]int32{51, 9, 72}, Rotation: [3]int32{1000, 90000, -23000}}
	check(t, w.Drop(life.Player, item.ID, spot))
	if w.Drop(life.Player, item.ID, spot) == nil {
		t.Fatal("duplicate drop")
	}
	r := procedural.Region{MinX: c.X, MinZ: c.Z, MaxX: c.X + 1, MaxZ: c.Z + 1}
	path := filepath.Join(t.TempDir(), "campaign.json")
	check(t, os.WriteFile(path, save(t, w), 0600))
	other := town(t, network(t, 42), opts, nil)
	blob, err := os.ReadFile(path)
	check(t, err)
	check(t, other.Restore(blob))
	if len(other.GroundItems(procedural.Region{})) != 0 {
		t.Fatal("visible outside region")
	}
	dropped := item
	dropped.Holder = ""
	dropped.Placement = spot
	for range 3 {
		if !slices.Equal(other.GroundItems(r), []life.Item{dropped}) {
			t.Fatal("changed drop")
		}
	}
	if other.PickUp(life.Player, item.ID, n.Landmarks[1].Cell) == nil {
		t.Fatal("remote pickup")
	}
	check(t, other.PickUp(life.Player, item.ID, c))
	check(t, w.Restore(save(t, other)))
	got, ok := w.FindItem(item.ID)
	if !ok || got != item || len(w.GroundItems(r)) != 0 || w.PickUp(life.Player, item.ID, c) == nil {
		t.Fatal("duplicated on reload", got)
	}
}

func TestRejectInvalidSaveWithoutChangingLiveState(t *testing.T) {
	o := life.Options{PersistentDrops: true}
	w := town(t, network(t, 42), o, nil)
	check(t, w.AddItem(life.Item{ID: "a", Kind: "tool", Count: 1, Holder: life.Player}))
	before := save(t, w)
	var s map[string]any
	check(t, json.Unmarshal(before, &s))
	d := s["Data"].(map[string]any)
	d["Objects"] = append(d["Objects"].([]any), d["Objects"].([]any)[0])
	dup, err := json.Marshal(s)
	check(t, err)
	for _, invalid := range [][]byte{dup, before[:len(before)/2], save(t, town(t, network(t, 43), o, nil)), save(t, town(t, nil, life.Options{}, nil))} {
		if w.Restore(invalid) == nil || !bytes.Equal(before, save(t, w)) {
			t.Fatal("bad save committed")
		}
	}
}

func TestBatchAcrossScheduleAlarmAndMidnight(t *testing.T) {
	n := network(t, 42)
	opts := life.Options{Routines: true, Roaming: true, Errands: true}
	makeTown := func() *life.Town {
		w, err := life.NewAt(n, opts, residents(), life.Day-30)
		check(t, err)
		check(t, w.Respond("Rui", "alarm", "landmark/2", 45))
		return w
	}
	single, bulk := makeTown(), makeTown()
	for _, seconds := range []uint32{30, 15, 500, 520, 3200} {
		bulk.Advance(seconds)
		for range seconds {
			single.Advance(1)
		}
		if !bytes.Equal(save(t, bulk), save(t, single)) {
			t.Fatalf("batch differs at %d", bulk.Time())
		}
		check(t, bulk.Restore(save(t, bulk)))
	}
}

func TestRecoveryFollowsOriginalInstance(t *testing.T) {
	n := network(t, 42)
	opts := life.Options{Roaming: true, Errands: true, PersistentDrops: true}
	w := town(t, n, opts, residents())
	hub, lost, moved := n.Landmarks[0].Cell, n.Landmarks[1].Cell, n.Landmarks[2].Cell
	ring := life.Item{ID: "wedding", Kind: "ring", Owner: "Rui", Count: 1, Condition: 45, Placement: life.Placement{Cell: lost}}
	check(t, w.AddItem(ring))
	check(t, w.AddItem(life.Item{ID: "decoy", Kind: "ring", Holder: life.Player, Count: 1}))
	if _, err := w.RequestNear("Rui", moved); err == nil {
		t.Fatal("remote request")
	}
	near := hub
	near.X++
	j, err := w.RequestNear("Rui", near)
	check(t, err)
	if j.ItemID != ring.ID || w.DeliverNear(j, near) == nil {
		t.Fatal("wrong instance accepted")
	}
	if c, ok := w.Objective(j); !ok || c != lost {
		t.Fatal("missing initial marker")
	}
	check(t, w.Settle(ring.ID, life.Placement{Cell: moved}))
	if c, ok := w.Objective(j); !ok || c != moved {
		t.Fatal("stale marker")
	}
	check(t, w.PickUp(life.Player, ring.ID, moved))
	if w.Settle(ring.ID, ring.Placement) == nil {
		t.Fatal("stale contact moved inventory")
	}
	w.Advance(20)
	copy := town(t, n, opts, residents())
	check(t, copy.Restore(save(t, w)))
	owner := actor(t, copy, "Rui").Position
	if c, ok := copy.Objective(j); !ok || c != owner {
		t.Fatal("marker missed moving owner")
	}
	repeated, err := copy.Request("Rui", owner)
	check(t, err)
	if repeated != j {
		t.Fatal("rerolled")
	}
	check(t, copy.Deliver(j, owner))
	ring.Holder, ring.Placement = "Rui", life.Placement{}
	if got, ok := copy.FindItem(ring.ID); !ok || got != ring {
		t.Fatal("changed item", got)
	}
	if _, ok := copy.Objective(j); ok || copy.Deliver(j, owner) == nil {
		t.Fatal("double completion")
	}
	check(t, w.Restore(save(t, copy)))
}

func TestOwnerFindsLostItem(t *testing.T) {
	n := network(t, 42)
	w := town(t, n, life.Options{Errands: true, PersistentDrops: true}, residents())
	hub, away := n.Landmarks[0].Cell, n.Landmarks[1].Cell
	check(t, w.AddItem(life.Item{ID: "a", Kind: "book", Count: 1, Owner: "Rui", Placement: life.Placement{Cell: away}}))
	j, err := w.Request("Rui", hub)
	check(t, err)
	check(t, w.Settle("a", life.Placement{Cell: hub}))
	check(t, w.PickUp("Rui", "a", hub))
	if !w.Errands()[0].Done || w.Deliver(j, hub) == nil {
		t.Fatal("owner already found the item")
	}
}

func TestRoamingPolicyAndLocalAlert(t *testing.T) {
	n := network(t, 42)
	people := residents()
	people[1].RoamPlaces = []string{"hub", "landmark/0"}
	people[1].RestSeconds = 37
	opts := life.Options{Roaming: true, Routines: true}
	w := town(t, n, opts, people)
	people[1].RoamPlaces[0] = "missing"
	if _, err := life.New(n, opts, people); err == nil {
		t.Fatal("missing destination")
	}
	hub, away := n.Landmarks[0].Cell, n.Landmarks[1].Cell
	area := procedural.Region{MinX: away.X, MinZ: away.Z, MaxX: away.X + 1, MaxZ: away.Z + 1}
	w.SetRegion(procedural.Region{})
	count, err := w.Alert(area, "shelter", "", 3)
	check(t, err)
	if count != 1 || actor(t, w, "Lua").Activity != "shelter" || actor(t, w, "Rui").Activity != "work" {
		t.Fatal("wrong recipients")
	}
	w.Advance(3)
	if actor(t, w, "Lua").Activity != "roam" {
		t.Fatal("failed to resume")
	}
	w.Advance(uint32(len(n.Route(away, hub)) - 1))
	check(t, w.Restore(save(t, w)))
	w.Advance(37)
	if actor(t, w, "Lua").Position != hub {
		t.Fatal("wrong rest or roam target")
	}
	w.Advance(1)
	a := actor(t, w, "Lua")
	if a.Position == hub || a.Destination != "landmark/0" {
		t.Fatal("wrong return route", a)
	}
}

func TestPickupPermissionAndOffer(t *testing.T) {
	n := network(t, 42)
	w := town(t, n, life.Options{PersistentDrops: true, Errands: true}, residents())
	hub := n.Landmarks[0].Cell
	check(t, w.AddItem(life.Item{ID: "saw", Kind: "tool", Owner: life.Player, Count: 1, Placement: life.Placement{Cell: hub}}))
	if w.PickUp("Rui", "saw", hub) == nil || w.AllowPickup("Lua", "saw", "Rui") == nil {
		t.Fatal("unauthorized pickup")
	}
	check(t, w.AllowPickup(life.Player, "saw", "Rui"))
	check(t, w.Restore(save(t, w)))
	check(t, w.PickUp("Rui", "saw", hub))
	check(t, w.Restore(save(t, w)))
	if it, _ := w.FindItem("saw"); it.Owner != life.Player || it.Holder != "Rui" || it.PickupBy != "" {
		t.Fatal("ownership or permission changed", it)
	}
	check(t, w.Drop("Rui", "saw", life.Placement{Cell: hub}))
	if w.PickUp("Rui", "saw", hub) == nil {
		t.Fatal("permission reused")
	}
	j, err := w.Offer("Rui", hub)
	check(t, err)
	if len(w.Errands()) != 0 {
		t.Fatal("preview accepted")
	}
	w.Advance(life.Day)
	if w.Accept(j, hub) == nil {
		t.Fatal("stale offer")
	}
	j, err = w.Offer("Rui", hub)
	check(t, err)
	check(t, w.Accept(j, hub))
	check(t, w.Abandon(j))
	if w.Deliver(j, actor(t, w, j.To).Position) == nil {
		t.Fatal("abandoned delivery")
	}
}

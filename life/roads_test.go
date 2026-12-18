package life_test

import (
	"bytes"
	"errors"
	"slices"
	"testing"

	"github.com/trogonengine/procedural"
	"github.com/trogonengine/worlds/life"
)

func TestRoadDetourAndRestore(t *testing.T) {
	// This generated road has a loop. Close the shorter branch once a
	// resident is already walking along a cached route.
	n := network(t, 45)
	to, _ := n.Landmark("landmark/4")
	from := n.Landmarks[0].Cell
	original := n.Route(from, to.Cell)
	people := []life.Resident{{ID: "A", Home: "hub", Shifts: []life.Shift{{Activity: "work", Place: to.Name}}}}
	makeTown := func() *life.Town { return town(t, n, life.Options{Routines: true}, people) }
	a, b := makeTown(), makeTown()
	a.Advance(1)
	var gate procedural.Cell
	var detour []procedural.Cell
	for _, c := range original[2 : len(original)-1] {
		detour = n.RouteAvoiding(original[1], to.Cell, func(v procedural.Cell) bool { return v == c })
		if len(detour) > 0 {
			gate = c
			break
		}
	}
	if len(detour) == 0 {
		t.Fatal("missing alternate road")
	}
	check(t, a.SetRoadBlocked(gate, true))
	check(t, a.SetRoadBlocked(gate, true))
	if !a.RoadBlocked(gate) || slices.Contains(a.Route(original[1], to.Cell), gate) || !slices.Equal(b.Route(from, to.Cell), original) {
		t.Fatal("closure isolated incorrectly")
	}
	check(t, b.Restore(save(t, a)))
	for _, c := range detour[1:] {
		a.Advance(1)
		if actor(t, a, "A").Position != c || c == gate {
			t.Fatal("walked through gate or skipped a step")
		}
	}
	b.Advance(uint32(len(detour) - 1))
	if !bytes.Equal(save(t, a), save(t, b)) {
		t.Fatal("restored walk diverged")
	}
	check(t, a.SetRoadBlocked(gate, false))
	if !slices.Equal(a.Route(from, to.Cell), original) {
		t.Fatal("road stayed closed")
	}
}

func TestClosuresAffectRoamingAndOffers(t *testing.T) {
	n := network(t, 42)
	hub, other := n.Landmarks[0], n.Landmarks[1]
	people := []life.Resident{{ID: "A", Home: hub.Name, RoamPlaces: []string{other.Name}}, {ID: "B", Home: other.Name, RoamPlaces: []string{other.Name}}}
	w := town(t, n, life.Options{Roaming: true, Errands: true}, people)
	check(t, w.SetRoadBlocked(other.Cell, true))
	if _, err := w.Offer("A", hub.Cell); err == nil {
		t.Fatal("offered unreachable target")
	}
	w.Advance(1000)
	if actor(t, w, "A").Position != hub.Cell {
		t.Fatal("crossed a closed road")
	}
	check(t, w.SetRoadBlocked(other.Cell, false))
	if _, err := w.Offer("A", hub.Cell); err != nil {
		t.Fatal(err)
	}
	w.Advance(1)
	if actor(t, w, "A").Position == hub.Cell {
		t.Fatal("stayed stuck after reopening")
	}
	if err := w.SetRoadBlocked(procedural.Cell{X: n.Region.MaxX}, true); err == nil {
		t.Fatal("off-map closure")
	}
	if err := town(t, nil, life.Options{}, nil).SetRoadBlocked(hub.Cell, true); !errors.Is(err, life.ErrDisabled) {
		t.Fatal(err)
	}
}

func TestRangeAfterWork(t *testing.T) {
	n := network(t, 42)
	home, work := n.Landmarks[0], n.Landmarks[1]
	dist := len(n.Route(home.Cell, work.Cell)) - 1
	people := []life.Resident{{ID: "A", Home: home.Name, RoamRadius: 2, RoamPlaces: []string{work.Name}, Shifts: []life.Shift{
		{Activity: "work", Place: work.Name}, {Second: dist, Activity: "free"},
	}}}
	makeTown := func() *life.Town { return town(t, n, life.Options{Roaming: true, Routines: true}, people) }
	w := makeTown()
	w.Advance(uint32(dist))
	if actor(t, w, "A").Position != work.Cell {
		t.Fatal("radius constrained work")
	}
	w.Advance(2)
	other := makeTown()
	check(t, other.Restore(save(t, w)))
	w.Advance(uint32(dist + 50))
	for range dist + 50 {
		other.Advance(1)
	}
	if !bytes.Equal(save(t, w), save(t, other)) {
		t.Fatal("restored return path diverged")
	}
	c := actor(t, w, "A").Position
	dx, dz := c.X-home.Cell.X, c.Z-home.Cell.Z
	if dx*dx+dz*dz > 4 {
		t.Fatal("out of range", c)
	}
}

func TestRoamingFallsBackWhenGoalCloses(t *testing.T) {
	n := network(t, 42)
	w := town(t, n, life.Options{Roaming: true}, []life.Resident{{ID: "A", Home: "hub"}})
	w.Advance(1)
	a := actor(t, w, "A")
	dest, _ := n.Landmark(a.Destination)
	check(t, w.SetRoadBlocked(dest.Cell, true))
	w.Advance(1)
	b := actor(t, w, "A")
	if b.Position == a.Position || b.Destination == "" || b.Destination == dest.Name {
		t.Fatal("failed to find another route", b)
	}
}

func TestHomeShiftDuringReturnToRange(t *testing.T) {
	n := network(t, 42)
	home, work := n.Landmarks[0], n.Landmarks[1]
	dist := len(n.Route(home.Cell, work.Cell)) - 1
	people := []life.Resident{{ID: "A", Home: home.Name, RoamRadius: 4, Shifts: []life.Shift{
		{Activity: "work", Place: work.Name}, {Second: dist, Activity: "free"}, {Second: dist + 2, Activity: "sleep", Place: home.Name},
	}}}
	w := town(t, n, life.Options{Routines: true, Roaming: true}, people)
	w.Advance(uint32(dist*2 + 1))
	if actor(t, w, "A").Position != home.Cell {
		t.Fatal("home shift stopped at roaming boundary")
	}
}

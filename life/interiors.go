package life

import (
	"cmp"
	"errors"
	"fmt"
	"slices"

	"github.com/trogonengine/procedural"
	"github.com/trogonengine/worlds"
)

// Interior binds a generated room layout to a named outdoor landmark.
// ID names this instance, even when several buildings share one layout.
// Positions use local metre cells aligned with worlds.Interior.Instances.
type Interior struct {
	ID, Entrance string
	Layout       *worlds.Interior
	FloorCM      int32
}

// RoomRegion converts room-grid coordinates to local metre bounds.
func (in Interior) RoomRegion(room procedural.Cell) (procedural.Region, bool) {
	l := in.Layout
	if l == nil || room.X < 0 || room.Z < 0 || room.X >= l.Width || room.Z >= l.Depth {
		return procedural.Region{}, false
	}
	s := l.RoomSize
	return procedural.Region{MinX: room.X * s, MinZ: room.Z * s, MaxX: (room.X + 1) * s, MaxZ: (room.Z + 1) * s}, true
}

func (in Interior) bounds() procedural.Region {
	l := in.Layout
	return procedural.Region{MaxX: l.Width * l.RoomSize, MaxZ: l.Depth * l.RoomSize}
}

func (in Interior) spawnCell() procedural.Cell {
	s := in.Layout.RoomSize
	c := in.Layout.Spawn
	return procedural.Cell{X: c.X*s + s/2, Z: c.Z*s + s/2}
}

func cloneInteriors(defs []Interior) []Interior {
	out := slices.Clone(defs)
	for i, in := range out {
		if in.Layout == nil {
			continue
		}
		l := *in.Layout
		l.Rooms = slices.Clone(l.Rooms)
		l.Doors = slices.Clone(l.Doors)
		l.Keys = slices.Clone(l.Keys)
		l.Route = slices.Clone(l.Route)
		out[i].Layout = &l
	}
	return out
}

func (t *Town) initInteriors(defs []Interior) error {
	if len(defs) == 0 {
		return nil
	}
	t.interiors = cloneInteriors(defs)
	slices.SortFunc(t.interiors, func(a, b Interior) int { return cmp.Compare(a.ID, b.ID) })
	for i, in := range t.interiors {
		l := in.Layout
		if in.ID == "" || i > 0 && t.interiors[i-1].ID == in.ID {
			return fmt.Errorf("life: invalid or duplicate interior %q", in.ID)
		}
		if _, ok := t.net.Landmark(in.Entrance); !ok {
			return fmt.Errorf("life: missing entrance for %q", in.ID)
		}
		if l == nil || l.Width < 1 || l.Depth < 1 || l.Width > 64 || l.Depth > 64 || l.RoomSize < 1 || l.RoomSize > 1<<16 || len(l.Rooms) != int(l.Width*l.Depth) {
			return fmt.Errorf("life: invalid layout for %q", in.ID)
		}
		if _, err := l.Solve(); err != nil {
			return fmt.Errorf("life: interior %q: %w", in.ID, err)
		}
	}
	return nil
}

func (t *Town) interior(id string) *Interior {
	i, ok := slices.BinarySearchFunc(t.interiors, id, func(in Interior, id string) int { return cmp.Compare(in.ID, id) })
	if !ok {
		return nil
	}
	return &t.interiors[i]
}

// ActiveInterior is the player's current building. Empty means outdoors.
func (t *Town) ActiveInterior() string { return t.data.Interior }

// EnterInterior checks the player's outdoor cell and returns the local spawn.
// The game owns player movement and loading the layout's architecture.
func (t *Town) EnterInterior(id string, at procedural.Cell) (procedural.Cell, error) {
	if len(t.interiors) == 0 {
		return procedural.Cell{}, ErrDisabled
	}
	in := t.interior(id)
	if in == nil || t.data.Interior != "" {
		return procedural.Cell{}, errors.New("life: invalid interior transition")
	}
	door, _ := t.net.Landmark(in.Entrance)
	if door.Cell != at || t.RoadBlocked(at) {
		return procedural.Cell{}, errors.New("life: entrance unavailable")
	}
	t.data.Interior = id
	t.indoorRegion = in.bounds()
	t.itemsDirty = true
	return in.spawnCell(), nil
}

// ExitInterior returns the outdoor landmark cell and resumes the previous
// outdoor streaming window. A closed entrance still permits leaving.
func (t *Town) ExitInterior(at procedural.Cell) (procedural.Cell, error) {
	if len(t.interiors) == 0 {
		return procedural.Cell{}, ErrDisabled
	}
	in := t.interior(t.data.Interior)
	if in == nil || at != in.spawnCell() {
		return procedural.Cell{}, errors.New("life: return to the interior entrance first")
	}
	door, _ := t.net.Landmark(in.Entrance)
	t.data.Interior = ""
	t.indoorRegion = procedural.Region{}
	t.itemsDirty = true
	return door.Cell, nil
}

func (t *Town) floor(id string, c procedural.Cell) (int32, bool) {
	if id == "" {
		h, _, ok := t.net.Ground(c)
		return h, ok
	}
	in := t.interior(id)
	if in == nil {
		return 0, false
	}
	return in.FloorCM, contains(in.bounds(), c)
}

// The player's space changes through portals. Residents remain outdoors
// and continue simulating even when the player is inside a building.
func (t *Town) actorSpace(actor string) string {
	if actor == Player {
		return t.data.Interior
	}
	return ""
}

func (t *Town) activeRegion() procedural.Region {
	if t.data.Interior != "" {
		return t.indoorRegion
	}
	return t.region
}

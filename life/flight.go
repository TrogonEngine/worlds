package life

import (
	"cmp"
	"errors"
	"math"
	"slices"

	"github.com/trogonengine/procedural"
)

// 120 Hz ballistic integration, in centimetres. Keeping fractional position
// and velocity in integer units makes a short tick and a long skip agree.
const (
	flightHz = 120
	gravity  = 981
	subCM    = 2 * flightHz * flightHz
	maxSpeed = 3000
)

type flight struct {
	ID          string
	Velocity    [3]int32 // cm/s multiplied by flightHz
	Fraction    [3]int32 // positive remainder in units of 1/subCM cm
	Rate, Phase int      // fractional substep when the app runs at another rate
}

func (t *Town) flightIndex(id string) (int, bool) {
	return slices.BinarySearchFunc(t.data.Flights, id, func(f flight, id string) int { return cmp.Compare(f.ID, id) })
}

// Airborne reports whether the loose item is still moving.
func (t *Town) Airborne(id string) bool {
	_, ok := t.flightIndex(id)
	return ok
}

// Throw releases an inventory instance at the actor's cell. Velocity is
// XYZ in cm/s, with +Y up. Zero velocity drops it vertically. The object's
// pivot is its floor contact. A settled Drop skips flight entirely.
func (t *Town) Throw(actor, id string, release Placement, velocityCM [3]int32) error {
	if !t.opts.PersistentDrops {
		return ErrDisabled
	}
	if release.OffsetCM[1] < 0 || release.OffsetCM[1] > 10000 {
		return errors.New("life: release height outside 0..100 metres")
	}
	f := flight{ID: id}
	for i, v := range velocityCM {
		if v < -maxSpeed || v > maxSpeed {
			return errors.New("life: throw velocity outside bounds")
		}
		f.Velocity[i] = v * flightHz
	}
	if err := t.Drop(actor, id, release); err != nil {
		return err
	}
	i, _ := t.flightIndex(id)
	t.data.Flights = slices.Insert(t.data.Flights, i, f)
	return nil
}

func (t *Town) validateFlights() error {
	for i, f := range t.data.Flights {
		it := t.item(f.ID)
		if it == nil || it.Holder != "" || it.Placement.OffsetCM[1] < 0 || i > 0 && t.data.Flights[i-1].ID >= f.ID ||
			f.Rate < 0 || f.Rate > 10000 || f.Phase < 0 || f.Phase >= max(1, f.Rate) {
			return errors.New("life: invalid airborne item")
		}
		for axis, v := range f.Velocity {
			// Falling from a height can exceed the launch speed.
			if v > maxSpeed*flightHz || axis != 1 && v < -maxSpeed*flightHz || v < -300000000 || f.Fraction[axis] < 0 || f.Fraction[axis] >= subCM {
				return errors.New("life: invalid flight vector")
			}
		}
	}
	return nil
}

// advanceFlights consumes either a single fixed tick (rate>0) or a whole
// number of game seconds. Only moving instances require integration.
func (t *Town) advanceFlights(rate int, seconds uint32) {
	active := t.data.Flights[:0]
	for _, f := range t.data.Flights {
		steps := uint64(seconds) * flightHz
		if rate > 0 {
			if f.Rate != rate {
				f.Phase = f.Phase * rate / max(f.Rate, 1)
				f.Rate = rate
			}
			f.Phase += flightHz
			steps = uint64(f.Phase / rate)
			f.Phase %= rate
		}
		it := t.item(f.ID)
		old := *it
		landed := false
		for range steps {
			if t.moveFlight(&f, &it.Placement) {
				landed = true
				break
			}
		}
		if !landed {
			active = append(active, f)
		}
		if old.Placement != it.Placement {
			t.moved(old, it)
		}
	}
	if len(active) == 0 {
		active = nil
	}
	t.data.Flights = active
}

// Division rounds toward the lower cell even at negative coordinates.
func divFloor(x, d int32) (int32, int32) {
	q, r := x/d, x%d
	if r < 0 {
		return q - 1, r + d
	}
	return q, r
}

// moveFlight integrates one constant-acceleration step. At most 25 cm
// per horizontal axis per step, so no one-metre cell can be skipped.
func (t *Town) moveFlight(f *flight, p *Placement) bool {
	prev := *p
	var delta [3]int32
	for i, v := range f.Velocity {
		d := 2*v + f.Fraction[i]
		if i == 1 {
			d -= gravity
			f.Velocity[i] -= gravity
		}
		delta[i], f.Fraction[i] = divFloor(d, subCM)
	}
	dx, x := divFloor(p.OffsetCM[0]+delta[0], 100)
	dz, z := divFloor(p.OffsetCM[2]+delta[2], 100)
	p.Cell.X += dx
	p.Cell.Z += dz
	p.OffsetCM[0], p.OffsetCM[2] = x, z
	height := int64(prev.OffsetCM[1]) + int64(delta[1])
	if prev.Cell != p.Cell {
		oldFloor, _ := t.floor(prev.Interior, prev.Cell)
		newFloor, ok := t.floor(p.Interior, p.Cell)
		newHeight := height + int64(oldFloor) - int64(newFloor)
		if !ok || newHeight > 1<<31-1 || newHeight < 0 && newFloor > oldFloor || !t.passable(prev.Interior, prev.Cell, p.Cell) {
			// Solid side contact absorbs horizontal motion. Continue falling
			// on the near side instead of tunnelling or losing the item.
			*p = prev
			f.Velocity[0], f.Velocity[2] = 0, 0
			f.Fraction[0], f.Fraction[2] = 0, 0
		} else {
			height = newHeight
		}
	}
	if t.space != nil && p.Interior == t.data.Interior && contains(t.activeRegion(), prev.Cell) {
		p.OffsetCM[1] = int32(min(height, 1<<31-1))
		if hit, landed := t.castFlight(f, prev, p); hit {
			return landed
		}
	}
	if height < 0 || height == 0 && f.Fraction[1] == 0 && f.Velocity[1] <= 0 {
		p.OffsetCM[1] = 0
		return true
	}
	p.OffsetCM[1] = int32(min(height, 1<<31-1))
	return false
}

// Sweep the contact pivot against the previous physics step's scenery.
// An upward-facing hit supports the item. Walls stop horizontal motion
// and a ceiling cancels ascent. Quantize contacts to the saved centimetres.
func (t *Town) castFlight(f *flight, prev Placement, p *Placement) (hit, landed bool) {
	from := t.placement(prev).Position
	delta := t.placement(*p).Position.Sub(from)
	if delta.LenSqr() == 0 {
		return false, false
	}
	h, ok := t.space.RayCast(from, delta, delta.Len(), t.throwMask)
	if !ok {
		return false, false
	}
	if h.Normal[1] >= 0.7 && delta[1] < 0 {
		// Resolve local offsets relative to the old cell, avoiding loss of
		// precision when converting large signed world coordinates to cm.
		dx, x := divFloor(int32(math.Round((float64(h.Point[0])-float64(prev.Cell.X))*100)), 100)
		dz, z := divFloor(int32(math.Round((float64(h.Point[2])-float64(prev.Cell.Z))*100)), 100)
		c := procedural.Cell{X: prev.Cell.X + dx, Z: prev.Cell.Z + dz}
		if c != prev.Cell && c != p.Cell {
			c, x, z = prev.Cell, prev.OffsetCM[0], prev.OffsetCM[2]
		}
		y, _ := t.floor(p.Interior, c)
		p.Cell = c
		p.OffsetCM = [3]int32{x, int32(min(max(int64(math.Round(float64(h.Point[1])*100))-int64(y), 0), 1<<31-1)), z}
		return true, true
	}
	if h.Normal[1] < -0.7 && delta[1] > 0 {
		*p = prev
		f.Velocity[1], f.Fraction[1] = 0, 0
		return true, false
	}
	// Keep falling at the last clear X/Z. A release inside a collider
	// must still be able to reach the terrain rather than freeze in air.
	p.Cell = prev.Cell
	p.OffsetCM[0], p.OffsetCM[2] = prev.OffsetCM[0], prev.OffsetCM[2]
	f.Velocity[0], f.Velocity[2] = 0, 0
	f.Fraction[0], f.Fraction[2] = 0, 0
	y, _ := t.floor(prev.Interior, prev.Cell)
	remaining := int64(math.Round(float64(from[1]+delta[1])*100)) - int64(y)
	p.OffsetCM[1] = int32(min(max(remaining, 0), 1<<31-1))
	return true, remaining <= 0 && f.Velocity[1] <= 0
}

// A diagonal crossing must clear both sides of the corner. Indoor walls
// allow passage only at an open doorway in the generated room layout.
func (t *Town) passable(id string, from, to procedural.Cell) bool {
	if from.X != to.X && from.Z != to.Z {
		a, b := procedural.Cell{X: from.X, Z: to.Z}, procedural.Cell{X: to.X, Z: from.Z}
		return t.passable(id, from, a) && t.passable(id, a, to) && t.passable(id, from, b) && t.passable(id, b, to)
	}
	if id == "" {
		return !t.RoadBlocked(to)
	}
	l := t.interior(id).Layout
	s := l.RoomSize
	a := procedural.Cell{X: from.X / s, Z: from.Z / s}
	b := procedural.Cell{X: to.X / s, Z: to.Z / s}
	if a == b {
		return true
	}
	if a.X != b.X && from.Z%s != s/2 || a.Z != b.Z && from.X%s != s/2 {
		return false
	}
	if compareCell(a, b) > 0 {
		a, b = b, a
	}
	for _, door := range l.Doors {
		if door.A == a && door.B == b {
			return door.Lock < 0
		}
	}
	return false
}

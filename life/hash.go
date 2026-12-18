package life

import (
	"github.com/trogonengine/core"
	"github.com/trogonengine/procedural"
)

// Hash mutable state in record order. The plugin hashes the immutable
// network and authored definitions once when the world is created.
func (t *Town) hash(h *core.StateHasher) {
	cell := func(c procedural.Cell) { h.Uint32(uint32(c.X)); h.Uint32(uint32(c.Z)) }
	r := t.region
	cell(procedural.Cell{X: r.MinX, Z: r.MinZ})
	cell(procedural.Cell{X: r.MaxX, Z: r.MaxZ})
	d := &t.data
	h.String(d.Interior)
	if d.Interior != "" {
		cell(procedural.Cell{X: t.indoorRegion.MinX, Z: t.indoorRegion.MinZ})
		cell(procedural.Cell{X: t.indoorRegion.MaxX, Z: t.indoorRegion.MaxZ})
	}
	h.Uint64(d.Second)
	h.Uint32(uint32(d.SubTick))
	h.Uint32(uint32(d.TickRate))
	h.Uint64(uint64(len(d.Closed)))
	for _, c := range d.Closed {
		cell(c)
	}
	h.Uint64(uint64(len(d.People)))
	for _, p := range d.People {
		h.String(p.ID)
		cell(p.At)
		cell(p.Previous)
		h.String(p.Stop)
		h.Uint64(p.Visit)
		h.Uint32(uint32(p.Wait))
		h.Uint64(p.ResponseUntil)
		h.String(p.Response)
		h.String(p.Refuge)
		h.String(p.Booking.Station)
		h.Uint64(p.Booking.Since)
		cell(p.Booking.Slot)
		h.Uint64(p.Booking.Until)
	}
	h.Uint64(uint64(len(d.Objects)))
	if len(d.Objects) > 0 {
		h.Uint64(t.objectHash())
	}
	h.Uint64(uint64(len(d.Flights)))
	for _, f := range d.Flights {
		h.String(f.ID)
		h.Uint32(uint32(f.Rate))
		h.Uint32(uint32(f.Phase))
		for _, v := range f.Velocity {
			h.Uint32(uint32(v))
		}
		for _, v := range f.Fraction {
			h.Uint32(uint32(v))
		}
	}
	h.Uint64(uint64(len(d.Jobs)))
	for _, j := range d.Jobs {
		h.String(j.From)
		h.String(j.To)
		h.String(j.ItemID)
		h.Uint64(j.Day)
		h.Bool(j.Done)
	}
}

// Fixed ID partitions let replay hashing revisit only changed records'
// partitions. Neither physical slot order nor the history of moves matters.
type objectHashes struct {
	groups [256]objectGroup
	dirty  bool
	sum    uint64
}
type objectGroup struct {
	slots           []int
	dirty, unsorted bool
	sum             uint64
}

func partition(id string) byte {
	// FNV-1a, folded to one byte for the partition selector.
	var v uint32 = 2166136261
	for i := range len(id) {
		v = (v ^ uint32(id[i])) * 16777619
	}
	return byte(v ^ (v >> 16))
}
func (o *objectHashes) add(slot int, id string) {
	g := &o.groups[partition(id)]
	g.slots = append(g.slots, slot)
	g.dirty, g.unsorted, o.dirty = true, true, true
}
func (o *objectHashes) invalidate(id string) {
	o.groups[partition(id)].dirty = true
	o.dirty = true
}

func (t *Town) objectHash() uint64 {
	o := t.objects.hashes
	if o == nil {
		o = new(objectHashes)
		t.objects.hashes = o
		// Reserve one shared block on large loads. Full slice expressions
		// prevent a growing group from overwriting a neighbouring group.
		if n := len(t.data.Objects) / len(o.groups); n > 0 {
			slots := make([]int, n*len(o.groups))
			for i := range o.groups {
				o.groups[i].slots = slots[:0:n]
				slots = slots[n:]
			}
		}
		for i := range t.data.Objects {
			o.add(i, t.data.Objects[i].ID)
		}
	}
	if !o.dirty {
		return o.sum
	}
	total := core.NewStateHasher(0)
	for i := range o.groups {
		g := &o.groups[i]
		if g.dirty {
			if g.unsorted && t.objects.unordered {
				t.sortSlots(g.slots)
			}
			part := core.NewStateHasher(uint64(i))
			for _, slot := range g.slots {
				hashObject(&part, &t.data.Objects[slot])
			}
			g.sum = part.Sum64()
			g.dirty, g.unsorted = false, false
		}
		total.Uint64(g.sum)
	}
	o.sum, o.dirty = total.Sum64(), false
	return o.sum
}

func hashObject(h *core.StateHasher, it *Item) {
	h.String(it.ID)
	h.String(it.Kind)
	h.String(it.Owner)
	h.String(it.Holder)
	h.String(it.PickupBy)
	h.Uint32(it.Count)
	h.Uint32(uint32(it.Condition))
	h.String(it.Placement.Interior)
	h.Uint32(uint32(it.Placement.Cell.X))
	h.Uint32(uint32(it.Placement.Cell.Z))
	for _, n := range it.Placement.OffsetCM {
		h.Uint32(uint32(n))
	}
	for _, n := range it.Placement.Rotation {
		h.Uint32(uint32(n))
	}
}

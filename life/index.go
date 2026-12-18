package life

import (
	"cmp"
	"slices"

	"github.com/trogonengine/procedural"
)

// Physical object slots never move during play. Saves, queries, hashes
// and ECS creation use logical ID order, independent of registration order.
type objectIndex struct {
	byID      map[string]int
	byOwner   map[string][]int
	bins      map[bin][]int
	offset    []int // position in the object's bin, for swap removal
	unordered bool
	scratch   []int
	hashes    *objectHashes
	pages     []*itemPage
}

type bin struct {
	space string
	x, z  int32
}

const binShift = 3 // 8 metres. Arithmetic shift rounds negative cells down.

func binOf(p Placement) bin { return bin{p.Interior, p.Cell.X >> binShift, p.Cell.Z >> binShift} }

func (t *Town) indexObject(i int) {
	it := &t.data.Objects[i]
	idx := &t.objects
	if idx.byID == nil {
		idx.byID = make(map[string]int, cap(t.data.Objects))
		idx.bins = make(map[bin][]int)
		idx.offset = make([]int, 0, cap(t.data.Objects))
	}
	if i > 0 && it.ID < t.data.Objects[i-1].ID {
		idx.unordered = true
	}
	if i/pageSize < len(idx.pages) {
		idx.pages[i/pageSize] = nil
	}
	idx.byID[it.ID] = i
	idx.offset = append(idx.offset, 0)
	if it.Holder == "" {
		idx.addToBin(i, it.Placement)
	}
	if t.opts.Errands && it.Owner != "" && it.Owner != Player {
		if idx.byOwner == nil {
			idx.byOwner = make(map[string][]int)
		}
		idx.byOwner[it.Owner] = append(idx.byOwner[it.Owner], i)
	}
	if idx.hashes != nil {
		idx.hashes.add(i, it.ID)
	}
}

func (idx *objectIndex) addToBin(i int, p Placement) {
	k := binOf(p)
	list := idx.bins[k]
	idx.offset[i] = len(list)
	idx.bins[k] = append(list, i)
}

func (idx *objectIndex) removeFromBin(i int, p Placement) {
	k := binOf(p)
	list := idx.bins[k]
	j := idx.offset[i]
	last := len(list) - 1
	list[j] = list[last]
	idx.offset[list[j]] = j
	if last == 0 {
		delete(idx.bins, k)
	} else {
		idx.bins[k] = list[:last]
	}
}

// Call after a placement or custody change, including substeps ending in
// another region. Only crossing a bin boundary needs an index update.
func (t *Town) moved(old Item, it *Item) {
	idx := &t.objects
	i := idx.byID[it.ID]
	if old.Holder == "" && (it.Holder != "" || binOf(old.Placement) != binOf(it.Placement)) {
		idx.removeFromBin(i, old.Placement)
	}
	if it.Holder == "" && (old.Holder != "" || binOf(old.Placement) != binOf(it.Placement)) {
		idx.addToBin(i, it.Placement)
	}
	t.markItem(it.ID)
	if t.projection != nil && !t.itemsDirty {
		was, now := t.visibleItem(old), t.visibleItem(*it)
		if was || now {
			t.queueItem(i, was != now)
		}
	}
}

func (t *Town) markItem(id string) {
	if len(t.objects.pages) > 0 {
		if page := t.objects.byID[id] / pageSize; page < len(t.objects.pages) {
			t.objects.pages[page] = nil
		}
	}
	if h := t.objects.hashes; h != nil {
		h.invalidate(id)
	}
}

func (t *Town) sortSlots(slots []int) {
	if t.objects.unordered {
		slices.SortFunc(slots, func(a, b int) int { return cmp.Compare(t.data.Objects[a].ID, t.data.Objects[b].ID) })
	} else {
		slices.Sort(slots)
	}
}

// Select locally unless a sparse or enormous request would probe more
// empty bins than a single sequential pass. Never iterate a map for order.
func (t *Town) groundSlots(dst []int, space string, r procedural.Region) []int {
	if r.MinX >= r.MaxX || r.MinZ >= r.MaxZ || len(t.objects.bins) == 0 {
		return dst
	}
	x0, x1 := r.MinX>>binShift, (r.MaxX-1)>>binShift
	z0, z1 := r.MinZ>>binShift, (r.MaxZ-1)>>binShift
	if int64(x1-x0+1)*int64(z1-z0+1) > int64(len(t.data.Objects)/4+8) {
		for i := range t.data.Objects {
			it := &t.data.Objects[i]
			if it.Holder == "" && it.Placement.Interior == space && contains(r, it.Placement.Cell) {
				dst = append(dst, i)
			}
		}
		if t.objects.unordered {
			t.sortSlots(dst)
		}
		return dst
	}
	for z := z0; z <= z1; z++ {
		for x := x0; x <= x1; x++ {
			for _, i := range t.objects.bins[bin{space, x, z}] {
				if contains(r, t.data.Objects[i].Placement.Cell) {
					dst = append(dst, i)
				}
			}
		}
	}
	t.sortSlots(dst)
	return dst
}

// AppendGroundItems appends ID-ordered copies in the active space. Pass
// a reused buffer sliced to zero for allocation-free repeated queries.
func (t *Town) AppendGroundItems(dst []Item, r procedural.Region) []Item {
	return t.appendGroundItems(dst, t.data.Interior, r)
}

func (t *Town) appendGroundItems(dst []Item, space string, r procedural.Region) []Item {
	slots := t.groundSlots(t.objects.scratch[:0], space, r)
	t.objects.scratch = slots
	dst = slices.Grow(dst, len(slots))
	for _, i := range slots {
		dst = append(dst, t.data.Objects[i])
	}
	return dst
}

func (t *Town) queueItem(i int, membershipChanged bool) {
	v := t.projection
	if v.budget > 0 {
		if membershipChanged {
			t.itemsDirty = true
			return
		}
		// A queued item will use its latest pose when admitted.
		if v.head < len(v.queue) {
			if _, ok := v.find(t.data.Objects[i].ID); !ok {
				return
			}
		}
	}
	// Membership edits shift the sorted slice. Pose updates only require
	// a binary search, so allow a larger batch in a dense live region.
	limit := 64
	if !membershipChanged {
		limit = max(limit, len(v.visible)/4)
	}
	if len(v.pending) >= limit {
		t.itemsDirty = true
		return
	}
	v.pending = append(v.pending, i)
}

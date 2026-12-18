package life

import "slices"

// Checkpoints live in one world and share immutable pages. The live array
// is always separate. Mutations invalidate the affected page, never the
// copy retained by an earlier checkpoint.
const pageSize = 128

type itemPage [pageSize]Item

func (t *Town) capturePages() []*itemPage {
	n := (len(t.data.Objects) + pageSize - 1) / pageSize
	pages := t.objects.pages
	if n > len(pages) {
		pages = append(pages, make([]*itemPage, n-len(pages))...)
	}
	for i, page := range pages {
		if page == nil {
			page = new(itemPage)
			copy(page[:], t.data.Objects[i*pageSize:])
			pages[i] = page
		}
	}
	t.objects.pages = pages
	return slices.Clone(pages)
}

// An external slot load can put different IDs or owners at the same
// physical indices. Check only changed pages before reusing the index.
func (t *Town) sameSlots(pages []*itemPage, count int) bool {
	if len(t.data.Objects) != count || len(t.objects.pages) != len(pages) {
		return false
	}
	for i, page := range pages {
		if page == t.objects.pages[i] {
			continue
		}
		for j := range min(pageSize, count-i*pageSize) {
			it := &t.data.Objects[i*pageSize+j]
			if it.ID != page[j].ID || it.Owner != page[j].Owner {
				return false
			}
		}
	}
	return true
}

func (t *Town) restorePages(pages []*itemPage, count int) {
	if count == 0 {
		t.objects = objectIndex{}
		t.data.Objects = nil
		return
	}
	if !t.sameSlots(pages, count) {
		t.objects = objectIndex{}
		t.data.Objects = make([]Item, count)
		for i, page := range pages {
			copy(t.data.Objects[i*pageSize:], page[:])
		}
		for i := range t.data.Objects {
			t.indexObject(i)
		}
	} else {
		for i, page := range pages {
			if page == t.objects.pages[i] {
				continue
			}
			for j := range min(pageSize, count-i*pageSize) {
				it := &t.data.Objects[i*pageSize+j]
				if *it != page[j] {
					old := *it
					*it = page[j]
					t.moved(old, it)
				}
			}
		}
	}
	t.objects.pages = slices.Clone(pages)
}

// Immutable resident definitions and remaining route slices are safe to
// share. Travel consumes a suffix and never writes the underlying cells.
func (d state) copyActors() state {
	d.People = slices.Clone(d.People)
	d.Jobs = slices.Clone(d.Jobs)
	d.Closed = slices.Clone(d.Closed)
	d.Flights = slices.Clone(d.Flights)
	d.Objects = nil
	return d
}

func (t *Town) checkpoint() (func() error, error) {
	d := t.data.copyActors()
	pages, count := t.capturePages(), len(t.data.Objects)
	region, indoor := t.region, t.indoorRegion
	v := t.projection
	visible := slices.Clone(v.visible)
	queue := slices.Clone(v.queue[v.head:])
	pending := slices.Clone(v.pending)
	dirty := t.itemsDirty
	return func() error {
		t.itemsDirty = true
		t.restorePages(pages, count)
		next := d.copyActors()
		next.Objects = t.data.Objects
		t.data = next
		t.region, t.indoorRegion = region, indoor
		// The world store is restored from the same boundary. Validate
		// its roots on the next tick and resume precisely the saved queue.
		v.visible = slices.Clone(visible)
		v.queue, v.head = slices.Clone(queue), 0
		v.pending = slices.Clone(pending)
		v.retry = true
		t.itemsDirty = dirty
		return nil
	}, nil
}

package life

import (
	"cmp"
	"errors"
	"slices"

	"github.com/trogonengine/procedural"
)

// Player is reserved for the local player's inventory.
const Player = "@player"

// Placement stores the current transform. Offsets are centimetres from the
// cell's lower corner and local ground, rotations are millidegrees XYZ.
type Placement struct {
	Interior           string // instance ID, empty outdoors
	Cell               procedural.Cell
	OffsetCM, Rotation [3]int32
}

// Item is one unique instance or stack. Owner is independent of custody.
// An empty Holder means the instance is loose at Placement.
type Item struct {
	ID, Kind, Owner, Holder string
	PickupBy                string // one-use permission for a non-owner
	Count                   uint32
	Condition               uint16
	Placement               Placement
}

func (t *Town) actor(id string) bool { return id == Player || t.resident(id) != nil }

func (t *Town) validSpot(p Placement) bool {
	_, ok := t.floor(p.Interior, p.Cell)
	return ok && p.OffsetCM[0] >= 0 && p.OffsetCM[0] < 100 && p.OffsetCM[2] >= 0 && p.OffsetCM[2] < 100
}

// AddItem registers initial inventory or a placed object once. IDs belong to
// the game, not a scene's transient entity handles.
func (t *Town) AddItem(it Item) error {
	if err := t.validateItem(it); err != nil {
		return err
	}
	i := len(t.data.Objects)
	t.data.Objects = append(t.data.Objects, it)
	t.indexObject(i)
	if t.projection != nil && !t.itemsDirty && t.visibleItem(it) {
		t.queueItem(i, true)
	}
	return nil
}

func compareItems(a, b Item) int { return cmp.Compare(a.ID, b.ID) }

// loadObjects takes ownership of the slice, only on a fresh candidate town.
func (t *Town) loadObjects(items []Item) error {
	if len(items) == 0 {
		return nil
	}
	if !slices.IsSortedFunc(items, compareItems) {
		slices.SortFunc(items, compareItems)
	}
	t.data.Objects = items
	for i, it := range items {
		if err := t.validateItem(it); err != nil {
			return err
		}
		t.indexObject(i)
	}
	t.itemsDirty = true
	return nil
}

func (t *Town) validateItem(it Item) error {
	if !t.opts.PersistentDrops {
		return ErrDisabled
	}
	if it.ID == "" || it.Kind == "" || it.Count == 0 || (it.Owner != "" && !t.actor(it.Owner)) {
		return errors.New("life: invalid item")
	}
	if it.PickupBy != "" && (it.Owner == "" || it.Holder != "" || it.PickupBy == it.Owner || !t.actor(it.PickupBy)) {
		return errors.New("life: invalid pickup permission")
	}
	if it.Holder == "" {
		if !t.validSpot(it.Placement) {
			return errors.New("life: invalid placement")
		}
	} else if !t.actor(it.Holder) || it.Placement != (Placement{}) {
		return errors.New("life: invalid inventory")
	}
	if _, ok := t.objects.byID[it.ID]; ok {
		return errors.New("life: duplicate item")
	}
	return nil
}

func (t *Town) item(id string) *Item {
	i, ok := t.objects.byID[id]
	if !ok {
		return nil
	}
	return &t.data.Objects[i]
}

// FindItem returns a copy of an instance in an inventory or on the ground.
func (t *Town) FindItem(id string) (Item, bool) {
	it := t.item(id)
	if it == nil {
		return Item{}, false
	}
	return *it, true
}

// GroundItems projects persistent records into a streamed region. Leaving
// the region discards the projection, never the original records.
func (t *Town) GroundItems(region procedural.Region) []Item {
	return t.GroundItemsIn(t.data.Interior, region)
}

// GroundItemsIn queries an explicit building or the outdoors without
// streaming it or changing the player's location.
func (t *Town) GroundItemsIn(interior string, region procedural.Region) []Item {
	return t.appendGroundItems(nil, interior, region)
}

func (t *Town) present(actor string, c procedural.Cell) bool {
	if actor == Player {
		_, ok := t.floor(t.data.Interior, c)
		return ok
	}
	p := t.resident(actor)
	return p != nil && p.At == c
}

// Drop transfers custody after the host resolves the landing pose. The
// host supplies the player's position and validates the physics interaction.
func (t *Town) Drop(actor, id string, spot Placement) error {
	if !t.opts.PersistentDrops {
		return ErrDisabled
	}
	it := t.item(id)
	if it == nil || it.Holder != actor || spot.Interior != t.actorSpace(actor) || !t.validSpot(spot) || !t.present(actor, spot.Cell) {
		return errors.New("life: invalid drop")
	}
	old := *it
	it.Holder = ""
	it.Placement = spot
	t.moved(old, it)
	return nil
}

// AllowPickup grants one person permission to collect an owned loose item.
// An empty collector revokes the grant. Custody never changes ownership.
func (t *Town) AllowPickup(owner, id, collector string) error {
	if !t.opts.PersistentDrops {
		return ErrDisabled
	}
	it := t.item(id)
	if it == nil || owner == "" || it.Owner != owner || it.Holder != "" || collector == owner || (collector != "" && !t.actor(collector)) {
		return errors.New("life: invalid pickup permission")
	}
	it.PickupBy = collector
	t.markItem(id)
	return nil
}

func (t *Town) authorized(actor string, it *Item) bool {
	if it.Owner == "" || it.Owner == actor || it.PickupBy == actor {
		return true
	}
	return actor == Player && slices.ContainsFunc(t.data.Jobs, func(j Errand) bool { return !j.Done && j.ItemID == it.ID })
}

// PickUp moves an entire instance back into exactly one inventory.
func (t *Town) PickUp(actor, id string, cell procedural.Cell) error {
	if !t.opts.PersistentDrops {
		return ErrDisabled
	}
	it := t.item(id)
	if it == nil || it.Holder != "" || it.Placement.Interior != t.actorSpace(actor) || it.Placement.Cell != cell || t.Airborne(id) || !t.present(actor, cell) {
		return errors.New("life: invalid pickup")
	}
	if !t.authorized(actor, it) {
		return errors.New("life: pickup requires permission")
	}
	old := *it
	it.PickupBy = ""
	it.Holder = actor
	it.Placement = Placement{}
	t.moved(old, it)
	// Lost property found by its owner closes the request without a reward.
	if actor == it.Owner && actor != Player {
		for i, j := range t.data.Jobs {
			if !j.Done && j.ItemID == id {
				t.closeJob(i)
			}
		}
	}
	return nil
}

// Settle updates a loose instance after physics or a world interaction
// has moved it. Inventory items cannot be moved by a stale contact.
func (t *Town) Settle(id string, spot Placement) error {
	if !t.opts.PersistentDrops {
		return ErrDisabled
	}
	it := t.item(id)
	if it == nil || it.Holder != "" || it.Placement.Interior != spot.Interior || !t.validSpot(spot) {
		return errors.New("life: invalid settlement")
	}
	if i, ok := t.flightIndex(id); ok {
		t.data.Flights = slices.Delete(t.data.Flights, i, i+1)
		if len(t.data.Flights) == 0 {
			t.data.Flights = nil
		}
	}
	old := *it
	it.Placement = spot
	t.moved(old, it)
	return nil
}

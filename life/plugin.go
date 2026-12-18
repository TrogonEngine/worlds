package life

import (
	"cmp"
	"crypto/sha256"
	"math"
	"slices"
	"uuid"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core"
	"github.com/trogonengine/core/contracts/physics"
	"github.com/trogonengine/core/contracts/world"
	"github.com/trogonengine/procedural"
	"github.com/trogonengine/worlds"
)

const (
	PluginID   = "worlds.life"
	SystemStep = "worlds.life.step"
)

// Config seeds an independent campaign in each matching play world.
// Network is shared read-only. WorldName, if nonempty, restricts installation.
// OnSpawn may queue additional components (e.g. mesh or collider) on a new
// root. It must be deterministic and may be called again after streaming.
type Config struct {
	Options     Options
	Network     *worlds.Network
	WorldName   string
	StartSecond uint64
	Residents   []Resident
	Stations    []Station
	Interiors   []Interior
	Items       []Item
	// ItemSpawnBudget limits newly spawned item entities per fixed tick.
	// Zero loads the full region immediately. It never changes custody.
	ItemSpawnBudget uint32
	ThrowMask       uint32 // optional physics layers for scenery hit by airborne items
	OnSpawn         func(*world.CommandBuffer, world.Ref, Spawn)
}

// Spawn identifies exactly one resident or ground item by its campaign ID.
type Spawn struct {
	ResidentID string
	Item       Item
}

// Plugin drives one campaign per enabled play world.
type Plugin struct {
	core.BasePlugin
	cfg Config
}

// NewPlugin takes a copy of the authored definitions and initial inventory.
func NewPlugin(cfg Config) *Plugin {
	if cfg.Options == (Options{}) {
		return &Plugin{}
	}
	cfg.Residents = slices.Clone(cfg.Residents)
	for i := range cfg.Residents {
		cfg.Residents[i].Shifts = slices.Clone(cfg.Residents[i].Shifts)
		cfg.Residents[i].RoamPlaces = slices.Clone(cfg.Residents[i].RoamPlaces)
	}
	cfg.Items = slices.Clone(cfg.Items)
	cfg.Stations = cloneStations(cfg.Stations)
	cfg.Interiors = cloneInteriors(cfg.Interiors)
	return &Plugin{cfg: cfg}
}

func (*Plugin) ID() string { return PluginID }
func (p *Plugin) Requires() []core.Capability {
	if p.cfg.Options == (Options{}) {
		return nil
	}
	if p.cfg.Options.PersistentDrops && p.cfg.ThrowMask != 0 {
		return []core.Capability{world.Capability, physics.Capability}
	}
	return []core.Capability{world.Capability}
}

func (p *Plugin) Build(app *core.App) error {
	if p.cfg.Options == (Options{}) {
		return nil
	}
	if err := app.AddWorldHooks(core.WorldHooks{
		Owner: PluginID, Create: p.create,
		Destroy: func(w *core.World) error {
			if _, ok := Of(w); ok {
				w.RemoveResource[*Town]()
			}
			return nil
		},
	}); err != nil {
		return err
	}
	return app.MustResource[world.Systems]().AddSystem(core.FixedUpdate, world.System{
		Decl: core.System{
			Name:      SystemStep,
			Before:    []string{"world.propagate", "world.flush"},
			Writes:    core.Types(core.T[world.Transform]()),
			WritesRes: core.Types(core.T[*Town](), core.T[*world.CommandBuffer]()),
		}, Run: p.step,
	})
}

// Of retrieves the campaign on the world-driving goroutine.
func Of(w *core.World) (*Town, bool) { return w.Resource[*Town]() }

func (p *Plugin) create(w *core.World) error {
	cfg := p.cfg
	if w.Mode() != core.WorldPlay || cfg.WorldName != "" && cfg.WorldName != w.Name() {
		return nil
	}
	space, _ := physics.SpaceOf(w)
	t, err := newCampaign(cfg, space)
	if err != nil {
		return err
	}
	t.projection = &projection{budget: cfg.ItemSpawnBudget}
	// Build the initial partitions at load time instead of stalling
	// gameplay at the first automatic replay hash.
	if w.StateHashInterval() > 0 && len(t.data.Objects) > 0 {
		t.objectHash()
	}
	for _, r := range t.data.People {
		t.projection.people = append(t.projection.people, ResidentEntity(r.ID))
	}
	key := t.identity()
	identity := string(key[:])
	if err := w.AddStateHashSource(PluginID, func(h *core.StateHasher) {
		h.String(identity)
		h.Uint32(t.projection.budget)
		t.hash(h)
	}); err != nil {
		return err
	}
	w.SetCheckpointResource[*Town](t, t.checkpoint)
	return nil
}

// SetRegion limits live entities, never travel, item custody or quests.
// An empty region unloads all projections. Initially the full network is live.
func (t *Town) SetRegion(region procedural.Region) {
	if t.activeRegion() != region {
		if t.data.Interior != "" {
			t.indoorRegion = region
		} else {
			t.region = region
		}
		t.itemsDirty = true
	}
}

func contains(r procedural.Region, c procedural.Cell) bool {
	return c.X >= r.MinX && c.X < r.MaxX && c.Z >= r.MinZ && c.Z < r.MaxZ
}

// ResidentEntity and ItemEntity reserve disjoint stable IDs for plugin-owned
// roots. Look up these IDs in the current store after world.flush.
func ResidentEntity(id string) uuid.UUID { return entityID("worlds.life/resident/" + id) }
func ItemEntity(id string) uuid.UUID     { return entityID("worlds.life/item/" + id) }

func entityID(key string) uuid.UUID {
	sum := sha256.Sum256([]byte(key))
	id := uuid.UUID(sum[:16])
	id[6] = id[6]&15 | 0x80
	id[8] = id[8]&63 | 0x80
	return id
}

func (t *Town) center(c procedural.Cell) mgl32.Vec3 {
	y, _, _ := t.net.Ground(c)
	return mgl32.Vec3{float32(c.X) + .5, float32(y) / 100, float32(c.Z) + .5}
}

func (t *Town) placement(spot Placement) world.Transform {
	tr := world.IdentityTransform()
	y, _ := t.floor(spot.Interior, spot.Cell)
	tr.Position = mgl32.Vec3{float32(spot.Cell.X), float32(y) / 100, float32(spot.Cell.Z)}
	for i, v := range spot.OffsetCM {
		tr.Position[i] += float32(v) / 100
		if a := spot.Rotation[i] % 360000; a != 0 {
			var axis mgl32.Vec3
			axis[i] = 1
			tr.Rotation = mgl32.QuatRotate(float32(a)*(math.Pi/180000), axis).Mul(tr.Rotation)
		}
	}
	return tr
}

type projection struct {
	people        []uuid.UUID
	visible, next []groundEntity // sorted by item ID
	pending       []int
	budget        uint32
	queue         []int // still to admit, in ascending ID order
	head          int
	retry         bool
	changes       uint64
}

type groundEntity struct {
	key       string
	index     int
	id        uuid.UUID
	transform world.Transform
}

// PendingItemSpawns is the number of new item roots still queued after
// the last tick. A region change is reconciled on the next tick.
func (t *Town) PendingItemSpawns() int {
	if t.projection == nil {
		return 0
	}
	return len(t.projection.queue) - t.projection.head
}

func (v *projection) find(id string) (int, bool) {
	return slices.BinarySearchFunc(v.visible, id, func(e groundEntity, id string) int { return cmp.Compare(e.key, id) })
}

func (t *Town) visibleItem(it Item) bool {
	return it.Holder == "" && it.Placement.Interior == t.data.Interior && contains(t.activeRegion(), it.Placement.Cell)
}

func (p *Plugin) step(ctx *core.SystemCtx, w *core.World, s world.Store) {
	t, ok := Of(w)
	if !ok {
		return
	}
	t.Step(ctx.Time().TickRate)
	b := world.Commands(ctx, w)
	view := t.projection
	verify := s.Changes() != view.changes || view.retry
	view.retry = false
	var spawned uint32
	residents := t.opts.Routines || t.opts.Roaming || t.opts.Errands
	if !residents && !verify && !t.itemsDirty && len(view.pending) == 0 && view.head == len(view.queue) {
		return
	}
	// A write view would mark the store as changed even for a completely
	// stationary scene. Touch only when the projected pose really changes.
	ctx.CheckWrite(core.AccessKey{Kind: core.AccessComponent, Type: core.T[world.Transform]()})
	project := func(id uuid.UUID, visible bool, spawn Spawn, tr world.Transform) {
		e, exists := s.Lookup(id)
		if !visible {
			if exists {
				b.Destroy(world.RefID(id))
			}
			return
		}
		if exists {
			if local, ok := s.Get(e, world.TransformComponentID).(*world.Transform); ok {
				if local.Position != tr.Position || spawn.Item.ID != "" && local.Rotation != tr.Rotation {
					local.Position = tr.Position
					if spawn.Item.ID != "" {
						local.Rotation = tr.Rotation
					}
					s.Touch()
				}
				return
			}
		}
		ref := world.RefID(id)
		if !exists {
			// Also respect the cap when an external system removes entities.
			if spawn.Item.ID != "" && view.budget > 0 {
				if spawned >= view.budget {
					view.retry = true
					return
				}
				spawned++
			}
			ref = b.SpawnID(id)
		}
		b.Add(ref, world.TransformComponentID)
		for _, field := range [...]core.FieldID{1, 2} {
			v, _ := tr.GetField(field)
			b.Set(ref, world.TransformComponentID, field, v)
		}
		if !exists && p.cfg.OnSpawn != nil {
			p.cfg.OnSpawn(b, ref, spawn)
		}
	}
	if residents {
		f := t.Fraction(0)
		for i := range t.data.People {
			r := &t.data.People[i]
			tr := world.IdentityTransform()
			from, to := t.center(r.Previous), t.center(r.At)
			tr.Position = from.Add(to.Sub(from).Mul(f))
			project(t.projection.people[i], t.data.Interior == "" && contains(t.region, r.At), Spawn{ResidentID: r.ID}, tr)
		}
	}
	t.syncItems(verify, project)
	view.changes = s.Changes()
}

func (t *Town) syncItems(verify bool, project func(uuid.UUID, bool, Spawn, world.Transform)) {
	v := t.projection
	if t.itemsDirty {
		// Merge the two local ID lists. Retire only entities previously
		// projected by this plugin, even when loading an older save.
		v.pending = t.groundSlots(v.pending[:0], t.data.Interior, t.activeRegion())
		old := v.visible
		v.queue, v.head = v.queue[:0], 0
		size := len(v.pending)
		if v.budget != 0 {
			size = int(min(uint64(size), uint64(len(old))+uint64(v.budget)))
		}
		next := slices.Grow(v.next[:0], size)
		var admitted uint32
		for _, i := range v.pending {
			it := &t.data.Objects[i]
			for len(old) > 0 && old[0].key < it.ID {
				project(old[0].id, false, Spawn{}, world.Transform{})
				old = old[1:]
			}
			e := groundEntity{key: it.ID, index: i}
			if len(old) > 0 && old[0].key == it.ID {
				e.id = old[0].id
				old = old[1:]
			} else {
				if v.budget > 0 && admitted >= v.budget {
					v.queue = append(v.queue, i)
					continue
				}
				admitted++
				e.id = ItemEntity(it.ID)
			}
			e.transform = t.placement(it.Placement)
			next = append(next, e)
		}
		for _, e := range old {
			project(e.id, false, Spawn{}, world.Transform{})
		}
		clear(v.visible)
		v.visible, v.next = next, v.visible[:0]
		t.itemsDirty = false
		verify = true
	} else if len(v.pending) > 0 || v.head < len(v.queue) {
		// Drain only the next batch. A changed region discards the entire
		// old queue before any stale entity can be spawned.
		end := int(min(uint64(len(v.queue)), uint64(v.head)+uint64(v.budget)))
		v.pending = append(v.pending, v.queue[v.head:end]...)
		v.head = end
		// A few changes can update a large live set without a new query.
		t.sortSlots(v.pending)
		for _, i := range slices.Compact(v.pending) {
			it := t.data.Objects[i]
			j, found := v.find(it.ID)
			if !t.visibleItem(it) {
				if found {
					project(v.visible[j].id, false, Spawn{}, world.Transform{})
					v.visible = slices.Delete(v.visible, j, j+1)
				}
				continue
			}
			if !found {
				v.visible = slices.Insert(v.visible, j, groundEntity{key: it.ID, id: ItemEntity(it.ID), index: i})
			}
			e := &v.visible[j]
			e.transform = t.placement(it.Placement)
			if !verify {
				project(e.id, true, Spawn{Item: it}, e.transform)
			}
		}
	}
	v.pending = v.pending[:0]
	if verify {
		for _, e := range v.visible {
			project(e.id, true, Spawn{Item: t.data.Objects[e.index]}, e.transform)
		}
	}
}

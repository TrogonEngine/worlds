# Optional world simulation

Import `github.com/trogonengine/worlds/life` and pass `life.NewPlugin` to the engine. All four options default to false. With every option off, the plugin registers no hooks, systems, resources or hash sources.

| Option | What the engine runs |
| --- | --- |
| Routines | Daily shifts, shared workstation reservations, temporary responses and regional alerts |
| Roaming | Autonomous walks between landmarks during free time, with per-resident destinations, radius and rest times |
| Errands | Offers, acceptance, moving objectives, delivery, abandonment and daily cooldowns |
| PersistentDrops | Stable instances, interior storage, throws, ownership, one-use pickup grants and inventory custody |

## Install in a play world

Given a generated `*worlds.Network` called `roads` with the default landmarks, the following config starts one campaign at 08:00. Keep the network immutable.

~~~go
app := trogon.NewSimulation(life.NewPlugin(life.Config{
    WorldName: "campaign",
    Network: roads,
    StartSecond: 8 * 3600,
    Options: life.Options{
        Routines: true, Roaming: true, Errands: true, PersistentDrops: true,
    },
    Residents: []life.Resident{
        {ID: "smith", Home: "hub", Shifts: []life.Shift{
            {Second: 7*3600, Activity: "work", Place: "landmark/0"},
            {Second: 17*3600, Activity: "free"},
            {Second: 21*3600, Activity: "sleep", Place: "hub"},
        }},
        {ID: "courier", Home: "landmark/1",
            RoamPlaces: []string{"hub", "landmark/1"}, RestSeconds: 30},
    },
    Items: []life.Item{
        {ID: "hammer-03", Kind: "hammer", Owner: life.Player,
            Holder: life.Player, Count: 1, Condition: 87},
    },
}))
if err := app.Start(); err != nil { return err }
defer app.Shutdown()
w, err := app.CreateWorld(core.WorldConfig{Name: "campaign", Mode: core.WorldPlay})
if err != nil { return err }
town, ok := life.Of(w)
if !ok { return errors.New("campaign is disabled") }
// Use town on the world-driving goroutine. The app advances it automatically.
~~~

An empty WorldName gives each play world its own state. Edit worlds are skipped. The plugin also works with `core.NewApp(world.NewSimulation(), life.NewPlugin(cfg))`. A game system that modifies the town declares `*life.Town` in WritesRes and orders itself before `life.SystemStep` for same-tick projection. The plugin runs before transform propagation and physics. The world command buffer applies spawns and removals at `world.flush`.

## Entities and streaming

Use `life.ResidentEntity(id)` and `life.ItemEntity(id)` with the world's store Lookup method. These UUIDs are reserved for plugin-owned root entities. Runtime handles change across unloads. The plugin supplies transforms. Set Config.OnSpawn to queue game-specific components such as meshes and colliders on the supplied reference. The callback can run again when an entity returns. Keep it deterministic and limit it to queuing components.

Call `town.SetRegion(region)` as the loaded area changes. Bounds include the minimum and exclude the maximum. The initial region covers the entire network. An empty region removes all projected entities on the next tick. Travel and custody continue offscreen. Streaming uses one rectangular area in the active space. Entering a building preserves the outdoor window for the return trip.

### Large item populations

For a large campaign, call `SetRegion` before the first fixed tick. Keep the window near the player and include a margin for travel. Items outside that window remain in memory and keep their identities, positions and ownership. Only loose items in the window need live entities. Each interior has its own spatial index.

Set `cfg.ItemSpawnBudget` before calling `life.NewPlugin(cfg)` to limit how many new item roots the plugin creates per fixed tick. For example, a budget of 32 admits 128 new items in four ticks in a stationary scene. Zero admits the entire region immediately. The budget applies to item roots only. It leaves residents, removals, physics steps and the work done by your spawn callback unrestricted.

New items enter in stable ID order. A new region or pickup replaces stale requests on the next tick. Read `town.PendingItemSpawns()` after a tick for the remaining admission queue. An item can be available to gameplay before its entity, mesh or collider exists. Use the world store after `world.flush` to check for an actual root.

Use `GroundItems` for a fresh list or reuse a buffer in a frequent query. Both return copies of the matching items in ID order, including items still queued. Keep the buffer in the calling system.

~~~go
nearby = town.AppendGroundItems(nearby[:0], region)
~~~

The first in-memory checkpoint copies the item population. Later checkpoints share unchanged 128-item pages and preserve the streaming queue. Disk saves still write a complete campaign. See [object performance measurements](PERFORMANCE.md) for the workloads, limitations and reproduction command.

## Schedules and world events

Shifts use seconds since midnight in ascending order. The last shift carries into the next day. Residents walk one road edge per game second. A shift with both Place and Station empty permits roaming. Without shifts, a roaming resident is free all day. Empty RoamPlaces allows every landmark. The default rest is 15 seconds. Check `town.Lookup(id)` for the current Activity, Destination and Travelling flag before starting an activity animation.

Use `town.Respond` for one resident or `town.Alert(area, "shelter", "", 90)` to send residents inside an area home. A named refuge sends them to a shared landmark. At expiry they resume the current shift. The host supplies the event area. Only the residents inside that area when the alert fires respond.

Use `town.Advance(seconds)` to skip time, including across shift boundaries. This clears the fractional step. For standalone simulation, pass the same Config to `life.NewCampaign` and call Step once per fixed tick. For custom rendering interpolate Actor.Previous to Actor.Position with Fraction(alpha).

## Closed roads and roaming limits

Use `town.SetRoadBlocked(gateCell, true)` when a gate closes and pass false when it opens. The cell must be on a road. Closures belong to one campaign. `town.Route(from, to)` respects them while the underlying network stays unchanged. An actor inside a closed cell may leave. A scheduled traveller takes the shortest open road or waits until the route reopens. A roaming resident can choose another reachable destination. New errands skip unreachable targets. A closure leaves existing accepted errands intact.

Set `Resident.RoamRadius` in cells to constrain voluntary walks around Home. Zero allows unlimited range. The restriction applies to every step, including detours. A scheduled shift or emergency can take a resident farther away. At the start of free time the resident follows the road home until back in range.

The game supplies road closures. The plugin does not detect moving obstacles or prevent passing residents from sharing a cell.

## Shared workstations

Enable Routines and supply stations in Config. Each station has one or more distinct road cells, one per simultaneous user. Give a shift either a Station ID or a Place. This configuration assigns two workers to a single bench.

~~~go
bench, _ := roads.Landmark("landmark/0")
work := []life.Shift{
    {Second: 7*3600, Activity: "forge", Station: "anvil"},
    {Second: 17*3600, Activity: "free"},
}
cfg := life.Config{
    Network: roads, Options: life.Options{Routines: true},
    Stations: []life.Station{
        {ID: "anvil", Slots: []procedural.Cell{bench.Cell}, UseSeconds: 120},
    },
    Residents: []life.Resident{
        {ID: "smith", Home: "hub", Shifts: work},
        {ID: "apprentice", Home: "landmark/1", Shifts: work},
    },
}
~~~

Residents queue in arrival order with ties broken by resident ID. Each gets the closest reachable free slot by walking distance. Equal distances use the declared slot order. A reservation covers travel plus UseSeconds at the slot. Waiting residents head home until a slot opens. At expiry, residents still on that shift rejoin the queue. Switching away, an alarm or losing access releases the slot. A longer detour adjusts travel time without reducing time at work.

Read `actor.Booking.Waiting()` to show a pending turn, `actor.Booking.Slot` and `actor.Booking.Until` for an allocated position and deadline, and `actor.UsingStation()` to start work on logical arrival. A station grants exclusive use of a resource. Other residents can still cross its road cell. Omitting Stations keeps independent travel and requires no queue updates.

## Dynamic errands

Offer previews work without changing the journal. Accept rechecks the terms against live state. Decline by discarding the offer. Request and RequestNear combine these steps. Each issuer has one active job. Objective tracks its target even outside the loaded region. For a recovery in another space, it points to the current exit, then the building entrance, then the item. ObjectiveLocation returns the actual interior ID and cell regardless of the active view.

An issuer first seeks a settled possession on a reachable road cell elsewhere or inside a building with a reachable entrance. ItemID identifies the exact instance. Picking up a lookalike cannot satisfy the request. Once the player holds it, Objective follows the owner. Delivery transfers the original stack back. If the owner finds it first, the request closes without a reward. With no eligible lost property, the issuer selects a reachable resident elsewhere for a message.

Request and Deliver require the player's exact cell. Their Near variants and Offer and Accept also allow neighbouring cells. Supply the real player cell. Grant rewards only on successful Deliver or DeliverNear. Abandon closes work without a reward. Closed jobs stay in Errands until replaced on a later game day.

## Multiple interiors

Bind each generated interior to an outdoor landmark in Config. The ID identifies one building. Two buildings can use the same generated layout and metre coordinates.

~~~go
cfg.Interiors = []life.Interior{
    {ID: "forge", Entrance: "hub", Layout: layout, FloorCM: 0},
    {ID: "inn", Entrance: "landmark/0", Layout: layout, FloorCM: 120},
}
~~~

Use a `*worlds.Interior` from the generator as layout. `town.EnterInterior("inn", playerCell)` checks the entrance and returns the local spawn cell. The host places the player there and loads the architecture. `town.ExitInterior(playerCell)` requires the spawn cell and returns the outdoor entrance. Outdoor NPCs continue their schedules. They cannot speak to the player or take indoor objects through a wall.

Use one-metre local cells for Placement.Cell. For a room-grid coordinate, `cfg.Interiors[1].RoomRegion(room)` returns the metre bounds accepted by SetRegion. Heights are centimetres relative to the building floor. Use `town.ActiveInterior()` as Placement.Interior. The empty ID always means outdoors. Drop and PickUp check the actor's space. Settle can reposition a loose object within the same space. Carry an object through the entrance in inventory to transfer it between spaces.

GroundItems queries loose instances in the active space, including moving items. GroundItemsIn takes a specific ID and a region without changing the loaded space. A campaign save stores the active interior, item poses and ownership. Save the player position alongside the campaign. The host rebuilds the visible region on load.

## Persistent objects and saves

For items alone, set only PersistentDrops and omit Residents. The NPC clock stays idle. Supply initial inventory in Config.Items or use AddItem for new instances. An empty Holder means a ground object. Count, Condition, Owner and Holder belong to one record. Drop and PickUp move the whole stack. An owned item requires its owner, a one-use grant from AllowPickup or an active player recovery assignment. An empty collector revokes a grant.

~~~go
spot := life.Placement{Cell: playerCell, OffsetCM: [3]int32{25, 0, 40}}
if err := town.Drop(life.Player, "hammer-03", spot); err != nil { return err }
if err := town.SaveFile(path); err != nil { return err }
~~~

Offsets are centimetres from the lower corner of the cell and local ground. Rotation is XYZ in millidegrees. Drop stores a resolved pose immediately. No timer deletes dropped items.

### Throwing and settling

For motion, call Throw instead of Drop on an inventory item.

~~~go
release := life.Placement{
    Interior: town.ActiveInterior(), Cell: playerCell,
    OffsetCM: [3]int32{50, 140, 50},
}
if err := town.Throw(life.Player, "hammer-03", release, [3]int32{350, 170, 0}); err != nil {
    return err
}
~~~

Velocity is XYZ in centimetres per second with positive Y up. A zero vector drops the item vertically. Release height is 0 to 100 metres and each velocity component is limited to 30 metres per second. The plugin integrates gravity at 120 Hz independently of the app tick rate. Airborne items cannot be picked up. Use `town.Airborne(id)` to check, or `town.Settle(id, contact)` to finish a throw at a host-resolved contact. Time skips and unloaded areas still simulate flight. Saves preserve fractional movement and velocity.

Terrain, map edges, closed road cells, building floors, walls and the generated layout's locked doors work without physics. Open doors admit a throw through the central metre. For loaded props, set `Config.ThrowMask` to the physics layers used by scenery in the plugin. This requires the physics plugin, included by trogon.NewSimulation. Leave it zero for standalone campaigns. Exclude characters and dropped objects from those layers. The engine casts the object's contact point through the last physics step's colliders in the active region. Ensure scenery is loaded before advancing a restored flight. Unloaded areas use the generated geometry alone. The solver keeps the release rotation and does not simulate rigid-body bounce, spin or stacking.

### Save slots

SaveFile atomically writes a campaign slot and refuses to overwrite damaged or incompatible data. Use a single writer per path. LoadFile validates the full state before replacement. Use the same network, residents, stations, interiors, collision mask and options. When saving other game data together with the campaign, embed the bytes from Save and validate Restore on a candidate session before publishing it. The slot includes the fractional clock, residents, responses, closures, station queues, active reservations, errands, interiors, items and flights. The host supplies the current loaded region after restart. The plugin also participates in engine state hashes and reusable in-memory world checkpoints, including the loaded region.

## Verification

Run `go test ./...` in the worlds module. The tests cover the 16 option combinations, independent worlds, movement, offscreen travel, detours, roaming limits, station handoffs, regional alerts, moving objectives, pickup permissions, disk reload, interior isolation, cross-space quests, flight at different tick rates, physics contacts, entity streaming and checkpoint rewind.

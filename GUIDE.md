# Trogon Worlds

Generate terrain, roads and interiors from a seed. The same seed and coordinates give the same heights in any chunk order. It needs no renderer.

[Documentation](https://trogonengine.github.io/docs/worlds/) · [All modules](https://trogonengine.github.io/docs/#modules) · [Changelog](CHANGELOG.md)

## Install

```sh
go get github.com/trogonengine/worlds@latest
```

Needs Go 1.27 or later.

## Try it

Run these commands from the repository root.

```sh
go run ./cmd/worlds -seed 42
go run ./cmd/worlds -seed 42 -json > terrain.jsonl
go run ./cmd/worlds -seed 42 -roads
```

The terrain preview covers 64 × 21 metres. It marks water (`~`), grass (`.`), trees (`T`), rock (`^`) and the path (`=`). The JSON Lines export contains the same 1,344 cells in row order. With seed 42, the first line describes grass at a height of 241 cm.

```json
{"x":-32,"z":-10,"height_cm":241,"material":"grass"}
```

The road preview covers 128 × 128 metres. Look for the hub (`@`), landmarks (`0` to `4`), roads (`=`) and forest (`,`). The `-roads` flag always selects the text map, even with `-json`.

## Terrain

Start with [`worlds.New(worlds.DefaultConfig())`](terrain.go). X and Z are in metres, heights in centimetres. A [`procedural.Region`](https://github.com/TrogonEngine/procedural) includes the minimum coordinates and excludes the maximum. For example, `MinX: -32, MaxX: 32` covers columns −32 through 31.

For **tiles**, `Terrain.Walk` emits one `Cell` per square metre. The default path follows Z = 0 at 80 cm. A `tree` material marks a placement. `TreePercent` controls how often trees appear on grass.

For **meshes**, call [`Terrain.Patches(seed, size, region)`](patches.go) with a power of two from 2 to 128 metres, then `Update(ctx, workers)`. Patches classify forest from moisture. `Mesh` returns vertices in metres and shared, read-only indices. Level 0 spaces vertices one metre apart. Each higher level doubles that spacing. Pass neighbouring levels in the order −X, +X, −Z, +Z to keep edges aligned.

For **local edits**, pass `Patches.Stamp` a slice of `worlds.Stamp` values. Each entry sets one cell's height in centimetres and can mark it as a path. Supply the entire set of edits each time, with each cell listed at most once. Pass `nil` to restore the generated terrain. Call `Update` and rebuild the returned patches, including neighbours whose edge normals depend on changed samples.

For **streaming**, create a [`Terrain.Window(seed, size)`](window.go) and call `Move(ctx, cells, workers)` with all the patch coordinates to keep. It generates new or edited patches, reuses unchanged patches and drops those no longer requested. A cancelled move preserves the previous set. The [window example](window_test.go) follows a player with two patches. With the same seed, size and stamps, `Window` gives the same samples and meshes as `Patches`.

See [terrain costs](docs/terrain-costs.md) for mesh sizes and timings.

## Roads

Call [`Terrain.Roads(worlds.DefaultRoadConfig())`](roads.go), then `Generate(ctx, seed, workers)`. A road region can contain up to 1,048,576 square metres. The generator copies authored landmarks when it builds the configuration. Edit a copy from `Roads.Config()` and build a new generator to change them.

The generator places the hub and generated landmarks on dry ground. The road search avoids excluded biomes, deep water and steps above `RiseCM`. It grades roads to `GradeCM`, cuts or fills shoulders at up to `ShoulderCM` per metre, stamps both into the terrain and checks the result against the player's `Character` limits. Props stay outside the road corridors.

Call `patches.Stamp(network.Stamps())` and then `Update` to make your meshes follow the roads. Use the same seed and terrain configuration, with patches covering the network. For a moving window, call `window.Stamp(network.Stamps())` before `Move`. Use [`roadtest`](roadtest) to walk to [named landmarks](roadtest/testdata/scenarios) in a [playtest](https://github.com/TrogonEngine/playtest) scenario.

If a destination is unreachable, inspect the `*worlds.Unreachable` error. `Check` identifies the road search or the walk check. `Rule` identifies slope, water or biome. The error also records the seed, landmark, layout node and blocked step. Other failures, such as too few candidate sites, return ordinary errors.

## Interiors

The [interior example](interiors_test.go) calls [`NewInteriors(DefaultInteriorConfig())`](interiors.go), then `Generate(ctx, 42)`. The result has 36 rooms, three keys and a shortest route of 19 rooms. `Instances()` places the room modules, doors, keys, spawn and objective in world metres.

The generator connects rooms through a tree of doors, places keys before their locks and adds loops that preserve the locks. Each room uses an end, corridor, corner, tee or cross rotated to fit its doors.

The generator copies authored key positions and checks the finished layout with [`Solve`](solve.go). If the objective is unreachable, generation returns a `*worlds.Diagnostic` with the seed, target, blocked room, lock and layout node. Check `Rule` for a missing connection (`connected`), a key behind a lock (`key-order`) or too many locks for the route (`lock-count`). For hand-built interiors, `Solve` allows up to 4,194,304 rooms and as many combinations of room and keys held.

## World simulation

The [optional life plugin](life/README.md) adds NPC schedules, roaming, dynamic errands and persistent items. Enable each feature separately.

## In a game

The [`terrain`](terrain) plugin puts the ground, roads and props in a running Trogon App. The [headless example](terrain/example_test.go) starts with a world and a terrain plugin. Import `github.com/trogonengine/core/world` as `worldplugin`.

```go
cfg := terrain.DefaultConfig()
app := core.NewApp(worldplugin.New(), terrain.New(cfg))
```

For a game, include your physics, render and scene renderer plugins in `core.NewApp`. To add trees, set `cfg.Props` before calling `terrain.New`, using your own mesh, material and collider.

```go
cfg.Props = map[string]terrain.Prop{"tree": {Mesh: treeMesh, Material: bark, Collider: &trunk}}
```

Give one entity a `worlds.terrain` component with the seed, distances, collision layer and roads. Give each player a `worlds.terrain_focus` component.

- Before each `physics.step`, the patches within the physics distance of a focus are grounds in the world's `physics.Space`. They follow from the world state alone, so replays and restored checkpoints match. Without physics this part is skipped.
- Each frame, the patches around the camera are drawn, coarser with distance. New meshes upload a few a frame while the old ones stay drawn. Water is an opaque flat surface at height 0. Without a renderer nothing is drawn.
- Road props are ordinary entities, placed once and saved with the world. Destroyed props stay gone. Changing the terrain's seed, patch size, path or roads replaces them all.

Use `m, ok := terrain.Of(w)` to get the map. When `ok` is true, query `m.Height(x, z)` in metres, `m.Biome(x, z)` or `m.Network()`. The landmark named `worlds.HubName` is a good place to start. If terrain generation fails, the plugin logs the error once and `m.Err()` returns it with the entity's ID.

## Test

```sh
GOWORK=off CGO_ENABLED=0 go test ./...
```

## Releases and license

Trogon is before 1.0, so a release can change an API or a file format in place. Each module has its own [version](VERSION) and tag. The [SDK](https://github.com/TrogonEngine/trogon) tests updates before it adopts them. See the [release policy](https://github.com/TrogonEngine/trogon/blob/main/docs/versions.md).

[MIT](LICENSE).

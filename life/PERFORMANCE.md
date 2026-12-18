# Persistent object performance

Measured on Linux amd64 with an Intel Core i7-12700 and Go 1.27.1. Times are medians of three runs with one Go execution thread. These are headless simulation benchmarks. They exclude drawing, GPU uploads, asset loading and disk I/O. They measure this engine against its own earlier implementation.

## Moving through a populated world

An 8 × 8 metre window contains 64 loose items. A one-metre pan exchanges eight of them. Other items are outside the window. The generated network has a fixed size, so some distant items share cells at higher counts. Item count measures persistent records, not simultaneous onscreen meshes.

| Campaign items | Pan before | Pan after | Pickup and drop after | Move one after |
| ---: | ---: | ---: | ---: | ---: |
| 1,000 | 103.70 µs | 13.64 µs | 10.70 µs | 3.82 µs |
| 10,000 | 980.13 µs | 13.78 µs | 10.81 µs | 3.82 µs |
| 100,000 | 9,247.54 µs | 14.16 µs | 11.15 µs | 4.07 µs |

Pan and movement include a fixed tick. Pickup and drop include two ticks. Each uses the world simulation and life plugins, no extra physics components and the default automatic state hash interval. The earlier 100,000-item pickup and drop took 18,495 µs and moving one took 9,362 µs. A short run may finish before the first periodic hash. These averages cannot predict worst-case frame time.

Loose items are indexed by interior and 8 × 8 metre bin. Queries sort local matches by stable ID. Large sparse queries can switch to a sequential pass. The active region controls the live entity count. See [streaming controls](README.md#large-item-populations).

## Dense scenes

All 4,096 item entities are loaded before timing. Each row measures a fixed tick. The static box test attaches one collider to every entity and checks a ray hit before timing. The moving test changes 128 item transforms each tick with Settle. It has the physics plugin enabled and no colliders.

| Scene | Before | After |
| --- | ---: | ---: |
| Stationary transforms | 273.69 µs | 92.14 µs |
| Stationary transforms with physics enabled | 267.21 µs | 92.64 µs |
| Static box colliders | 1,793.00 µs | 982.76 µs |
| Moving subset | 492.70 µs | 287.81 µs |

For each row the baseline precedes its specific optimization. Physics-enabled measurements started after the regional index was in place. The collider baseline already included read-only transform scans. The moving baseline preceded the larger batch size for pose changes. The gains overlap and should not be added together.

Physics still visits every loaded collider. It compares the shapes in cached entity order and sorts indices again on a mismatch. A change to static geometry can rebuild the collision tree. Many moving rigid bodies, moving mesh colliders, and character crowds need separate measurements.

## Queries, hashing and checkpoints

These rows use 100,000 records and the same 64-item window. The checkpoint baseline was recorded after the index changes and before page sharing.

| Operation | Before | After | Allocated per operation after |
| --- | ---: | ---: | ---: |
| GroundItems | 395.43 µs | 2.76 µs | 9,472 B |
| AppendGroundItems with reused storage | — | 0.72 µs | 0 B |
| Unchanged world state hash | 3,332.33 µs | 6.89 µs | 0 B |
| Move one item and capture another in-memory checkpoint | 141,144.44 µs | 24.46 µs | 47,958 B |

The first hash builds 256 ID partitions. Worlds with automatic hashing build them during loading. A write invalidates the affected partition. The first checkpoint copies all items. Subsequent captures copy a page reference list and any changed pages. Other resources, including the live entity store, have their own capture costs. Initial loading, first capture, large region changes and saving a complete campaign can still take significant time.

Loading 10,000 records in reverse ID order into a standalone campaign took 1.45 ms, down from 285.63 ms. The index reduced allocated bytes from 5.65 MB to 2.08 MB but increased the number of allocations from 20 to 1,192 during construction.

## Reproduce

Run from the workspace root with the local physics and worlds modules enabled.

```sh
CGO_ENABLED=0 go test -run '^$' -bench '^Benchmark(ObjectScale|DenseObjects|ReverseLoad|CheckpointObjects|AppendGroundItems|DenseWithPhysics|DenseColliders|DenseMoving)$' -benchmem -benchtime=250ms -count=3 -cpu=1 ./worlds/life
```

The benchmark source is in [scale_test.go](scale_test.go). The command measures the current checkout. Use the same settings for future comparisons. Startup and warm-up are outside the timed loops except for the explicit campaign construction benchmark.

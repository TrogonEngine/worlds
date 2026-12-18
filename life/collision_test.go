package life_test

import (
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core"
	cp "github.com/trogonengine/core/contracts/physics"
	cw "github.com/trogonengine/core/contracts/world"
	"github.com/trogonengine/core/world"
	"github.com/trogonengine/physics"
	"github.com/trogonengine/worlds/life"
)

func TestThrowLandsOnPhysicsSurface(t *testing.T) {
	cfg := buildings(t)
	cfg.Items = []life.Item{carried("tool")}
	cfg.ThrowMask = 4
	app := engine(t, world.NewSimulation(), physics.New(), life.NewPlugin(cfg))
	w := create(t, app, "physics", core.WorldPlay)
	town, _ := life.Of(w)
	c := cfg.Network.Landmarks[0].Cell
	y, _, _ := cfg.Network.Ground(c)
	s, _ := cw.StoreOf(w)
	addBox := func(layer uint32, offset float32) {
		e, err := s.Spawn(cw.DeriveID(12, uint64(layer)))
		check(t, err)
		raw, err := s.Add(e, cw.TransformComponentID)
		check(t, err)
		raw.(*cw.Transform).Position = mgl32.Vec3{float32(c.X) + .5, float32(y)/100 + offset, float32(c.Z) + .5}
		raw, err = s.Add(e, cp.ColliderComponentID)
		check(t, err)
		box := raw.(*cp.Collider)
		box.Layer = layer
		box.HalfExtents = mgl32.Vec3{.5, .1, .5}
	}
	addBox(4, .65)
	addBox(2, 1.2)
	step(t, app, w, 1)
	check(t, town.Throw(life.Player, "tool", life.Placement{Cell: c, OffsetCM: [3]int32{50, 170, 50}}, [3]int32{50, 0, 0}))
	step(t, app, w, 10)
	cpWorld, err := w.CheckpointResources()
	check(t, err)
	tick := w.Tick()
	for range 2 {
		step(t, app, w, 60)
		it, _ := town.FindItem("tool")
		if town.Airborne("tool") || it.Placement.OffsetCM[1] != 75 || it.Placement.OffsetCM[0] < 70 || it.Placement.OffsetCM[0] > 74 {
			t.Fatalf("missed table: %+v", it)
		}
		check(t, town.Restore(save(t, town)))
		check(t, w.RestoreResources(cpWorld))
		check(t, w.SetTick(tick))
	}
}

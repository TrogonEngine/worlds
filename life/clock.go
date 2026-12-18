package life

import (
	"errors"
	"os"

	"github.com/trogonengine/core"
	"github.com/trogonengine/procedural"
)

// Step consumes one fixed update. The plugin calls it automatically.
// Headless callers can also drive it at any engine tick rate.
func (t *Town) Step(rate int) {
	if t.opts == (Options{}) {
		return
	}
	if rate < 1 || rate > 10000 {
		panic("life: invalid tick rate")
	}
	t.advanceFlights(rate, 0)
	if !t.opts.Routines && !t.opts.Roaming && !t.opts.Errands {
		return
	}
	d := &t.data
	if d.TickRate != rate {
		d.SubTick = d.SubTick * rate / max(1, d.TickRate)
		d.TickRate = rate
	}
	d.SubTick++
	if d.SubTick < rate {
		return
	}
	d.SubTick = 0
	for i := range d.People {
		p := &d.People[i]
		p.Previous = p.At
	}
	t.advance(1)
}

// Fraction interpolates from Actor.Previous to Actor.Position. alpha is
// the render fraction since the last fixed update, or zero during a tick.
func (t *Town) Fraction(alpha float32) float32 {
	if t.data.TickRate == 0 {
		return 1
	}
	return (float32(t.data.SubTick) + min(max(alpha, 0), 1)) / float32(t.data.TickRate)
}

func adjacent(a, b procedural.Cell) bool {
	dx, dz := int64(a.X)-int64(b.X), int64(a.Z)-int64(b.Z)
	return dx >= -1 && dx <= 1 && dz >= -1 && dz <= 1
}

// SaveFile atomically replaces a compatible campaign slot. A corrupt or
// unrelated existing destination is left alone.
func (t *Town) SaveFile(path string) error {
	data, err := t.Save()
	if err != nil {
		return err
	}
	return core.WriteFileAtomicChecked(path, data, func() error {
		probe := *t
		probe.projection = nil
		err := probe.LoadFile(path)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	})
}

// LoadFile validates the entire campaign before changing live state.
// The plugin reconciles entities at the next fixed update.
func (t *Town) LoadFile(path string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return t.Restore(data)
}

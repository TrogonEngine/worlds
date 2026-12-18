package life

import (
	"cmp"
	"errors"
	"fmt"
	"slices"

	"github.com/trogonengine/procedural"
)

// Station is a shared resource for scheduled activities. Each slot is one
// distinct use position on a road. UseSeconds begins on arrival.
type Station struct {
	ID         string
	Slots      []procedural.Cell
	UseSeconds uint32
}

// Booking is a resident's place in a station queue or an exclusive claim.
// Until is the first second the slot is free. A queued resident has no slot.
type Booking struct {
	Station string
	Since   uint64
	Slot    procedural.Cell
	Until   uint64
}

func (b Booking) Waiting() bool { return b.Station != "" && b.Until == 0 }

// UsingStation distinguishes actual use from queuing or walking to a slot.
func (a Actor) UsingStation() bool {
	return a.Booking.Until != 0 && !a.Travelling && a.Position == a.Booking.Slot
}

func cloneStations(stations []Station) []Station {
	out := slices.Clone(stations)
	for i := range out {
		out[i].Slots = slices.Clone(out[i].Slots)
	}
	return out
}

func (t *Town) station(id string) *Station {
	i, ok := slices.BinarySearchFunc(t.stations, id, func(s Station, id string) int { return cmp.Compare(s.ID, id) })
	if !ok {
		return nil
	}
	return &t.stations[i]
}

func (t *Town) initStations(defs []Station) error {
	if !t.opts.Routines || len(defs) == 0 {
		return nil
	}
	t.stations = cloneStations(defs)
	slices.SortFunc(t.stations, func(a, b Station) int { return cmp.Compare(a.ID, b.ID) })
	seen := make(map[procedural.Cell]bool)
	for i, s := range t.stations {
		if s.ID == "" || i > 0 && t.stations[i-1].ID == s.ID || len(s.Slots) == 0 || s.UseSeconds == 0 {
			return fmt.Errorf("life: invalid station %q", s.ID)
		}
		for _, c := range s.Slots {
			if seen[c] || !t.net.Road(c) {
				return fmt.Errorf("life: invalid or duplicate slot %v for %q", c, s.ID)
			}
			seen[c] = true
		}
	}
	return nil
}

func deadline(now uint64, steps int, use uint32) uint64 {
	return now + min(^uint64(0)-now, uint64(steps)+uint64(use))
}

// Reconcile at shift changes, expiry, interruptions and road changes.
// Release all invalid claims before processing the queue. Earlier waiters
// win, then resident ID. Ties in walking cost follow the author's slot order.
func (t *Town) assignStations(roadsChanged bool) {
	if len(t.stations) == 0 {
		return
	}
	now := t.data.Second
	used := make(map[procedural.Cell]bool)
	var queue []*person
	for i := range t.data.People {
		p := &t.data.People[i]
		id := p.shift(now).Station
		b := &p.Booking
		if id != b.Station || b.Until != 0 && b.Until <= now {
			p.resetWalk("")
			*b = Booking{}
			if id != "" {
				*b = Booking{Station: id, Since: now}
			}
		}
		if id == "" {
			continue
		}
		if roadsChanged && b.Until != 0 {
			path := t.Route(p.At, b.Slot)
			if t.RoadBlocked(b.Slot) || len(path) == 0 {
				*b = Booking{Station: id, Since: now}
			} else if p.At != b.Slot {
				p.route = path[1:]
				b.Until = deadline(now, len(p.route), t.station(id).UseSeconds)
			}
		}
		if b.Waiting() {
			queue = append(queue, p)
		} else {
			used[b.Slot] = true
		}
	}
	slices.SortStableFunc(queue, func(a, b *person) int { return cmp.Compare(a.Booking.Since, b.Booking.Since) })
	for _, p := range queue {
		s := t.station(p.Booking.Station)
		if now == ^uint64(0) {
			continue
		}
		var best []procedural.Cell
		for _, c := range s.Slots {
			if used[c] || t.RoadBlocked(c) {
				continue
			}
			path := t.Route(p.At, c)
			if len(path) > 0 && (best == nil || len(path) < len(best)) {
				best = path
			}
		}
		if len(best) == 0 {
			continue
		}
		p.route = best[1:]
		p.Booking.Slot = best[len(best)-1]
		p.Booking.Until = deadline(now, len(p.route), s.UseSeconds)
		used[p.Booking.Slot] = true
	}
}

// Advance everyone to the next event affecting access to a station.
// The result is independent of how a caller divides a long time skip.
func (t *Town) advanceStations(end uint64) {
	for t.data.Second < end {
		now := t.data.Second
		until := end
		for i := range t.data.People {
			p := &t.data.People[i]
			until = p.nextChange(now, until)
			if p.Booking.Until != 0 {
				until = min(until, p.Booking.Until)
			}
		}
		reassign := false
		for i := range t.data.People {
			p := &t.data.People[i]
			b := p.Booking
			if b.Station == "" {
				t.travel(p, now, until-now)
			} else if b.Waiting() {
				// Leave the previous user's spot clear between turns.
				home, _ := t.net.Landmark(p.Home)
				if p.At != home.Cell && len(p.route) == 0 && !p.stuck {
					path := t.Route(p.At, home.Cell)
					if len(path) > 1 {
						p.route = path[1:]
					} else {
						p.stuck = true
					}
				}
				p.walk(until - now)
			} else {
				p.walk(until - now)
			}
			if b.Until == until || b.Station != p.shift(until).Station {
				reassign = true
			}
		}
		t.data.Second = until
		if reassign {
			t.assignStations(false)
		}
	}
}

// Rebuild derived walks without issuing a new lease or changing queue order.
func (t *Town) restoreBookings() error {
	used := make(map[procedural.Cell]bool)
	now := t.data.Second
	for i := range t.data.People {
		p := &t.data.People[i]
		b := p.Booking
		if b.Station != p.shift(now).Station || b.Since > now {
			return errors.New("life: booking outside shift")
		}
		if b.Station == "" {
			if b != (Booking{}) {
				return errors.New("life: orphan booking")
			}
			continue
		}
		s := t.station(b.Station)
		if s == nil || p.Stop != "" || p.Wait != 0 {
			return errors.New("life: invalid station intent")
		}
		if b.Waiting() {
			if b.Slot != (procedural.Cell{}) {
				return errors.New("life: queued resident has a slot")
			}
			continue
		}
		if used[b.Slot] || !slices.Contains(s.Slots, b.Slot) || t.RoadBlocked(b.Slot) || b.Until <= now {
			return errors.New("life: invalid station claim")
		}
		path := t.Route(p.At, b.Slot)
		if len(path) == 0 {
			return errors.New("life: unreachable station")
		}
		limit := deadline(now, len(path)-1, s.UseSeconds)
		if b.Until > limit || len(path) > 1 && b.Until != limit {
			return errors.New("life: invalid station deadline")
		}
		p.route = path[1:]
		used[b.Slot] = true
	}
	return nil
}

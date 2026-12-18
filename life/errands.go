package life

import (
	"errors"
	"slices"

	"github.com/trogonengine/procedural"
)

// Errand identifies an active or completed assignment. A nonempty ItemID
// means the issuer wants that exact instance back. Otherwise carry a message.
type Errand struct {
	From, To string
	ItemID   string
	Day      uint64
	Done     bool
}

// Errands includes completed entries for cooldowns. Each issuer occupies
// at most one slot, even over a long campaign.
func (t *Town) Errands() []Errand { return slices.Clone(t.data.Jobs) }

// Request meets the issuer on the player's cell. A reachable lost item
// takes priority over sending a message. Active work is never rerolled.
func (t *Town) Request(from string, playerAt procedural.Cell) (Errand, error) {
	return t.request(from, playerAt, false, true)
}

// RequestNear also permits talking from a neighbouring cell.
func (t *Town) RequestNear(from string, playerAt procedural.Cell) (Errand, error) {
	return t.request(from, playerAt, true, true)
}

// Offer previews a request in dialogue. Declining needs no mutation.
// Accept rechecks availability, proximity and the exact proposed terms.
func (t *Town) Offer(from string, playerAt procedural.Cell) (Errand, error) {
	return t.request(from, playerAt, true, false)
}

func (t *Town) Accept(offer Errand, playerAt procedural.Cell) error {
	current, err := t.Offer(offer.From, playerAt)
	if err != nil {
		return err
	}
	if current != offer {
		return errors.New("life: offer changed")
	}
	t.record(offer)
	return nil
}

// Abandon closes an active assignment without delivery or reward. The
// issuer can offer new work the next day. Already collected items stay put.
func (t *Town) Abandon(job Errand) error {
	if !t.opts.Errands {
		return ErrDisabled
	}
	i := slices.Index(t.data.Jobs, job)
	if i < 0 || job.Done {
		return errors.New("life: no active errand")
	}
	t.closeJob(i)
	return nil
}

func (t *Town) canTalk(p *person, at procedural.Cell, near bool) bool {
	return t.data.Interior == "" && p != nil && (p.At == at || near && adjacent(p.At, at) && t.present(Player, at))
}

func (t *Town) request(from string, playerAt procedural.Cell, near, commit bool) (Errand, error) {
	if !t.opts.Errands {
		return Errand{}, ErrDisabled
	}
	p := t.resident(from)
	if !t.canTalk(p, playerAt, near) {
		return Errand{}, errors.New("life: meet the issuer first")
	}
	day := t.data.Second / Day
	i := slices.IndexFunc(t.data.Jobs, func(j Errand) bool { return j.From == from })
	if i >= 0 {
		old := t.data.Jobs[i]
		if !old.Done {
			return old, nil
		}
		if old.Day >= day {
			return Errand{}, errors.New("life: already closed today")
		}
	}
	job := Errand{From: from, Day: day}
	owned := t.objects.byOwner[from]
	if t.objects.unordered {
		t.sortSlots(owned)
	}
	for _, i := range owned {
		it := &t.data.Objects[i]
		if it.Holder != "" || t.Airborne(it.ID) {
			continue
		}
		goal := it.Placement.Cell
		if in := t.interior(it.Placement.Interior); in != nil {
			door, _ := t.net.Landmark(in.Entrance)
			goal = door.Cell
			if t.RoadBlocked(goal) {
				continue
			}
		} else if goal == p.At {
			continue
		}
		if len(t.Route(p.At, goal)) > 0 {
			job.To, job.ItemID = from, it.ID
			break
		}
	}
	if job.ItemID == "" {
		n := len(t.data.People)
		start := int((t.net.Seed + day) % uint64(n))
		for offset := range n {
			q := t.data.People[(start+offset)%n]
			if q.At != p.At && len(t.Route(p.At, q.At)) > 0 {
				job.To = q.ID
				break
			}
		}
	}
	if job.To == "" {
		return Errand{}, errors.New("life: no eligible objective")
	}
	if commit {
		t.record(job)
	}
	return job, nil
}

func (t *Town) record(job Errand) {
	i := slices.IndexFunc(t.data.Jobs, func(j Errand) bool { return j.From == job.From })
	if i < 0 {
		t.data.Jobs = append(t.data.Jobs, job)
	} else {
		t.data.Jobs[i] = job
	}
}

// Objective gives the next waypoint in the active space. For an item
// in another building this is the current exit, then the target entrance.
func (t *Town) Objective(job Errand) (procedural.Cell, bool) {
	space, at, ok := t.ObjectiveLocation(job)
	if !ok || space == t.data.Interior {
		return at, ok
	}
	if in := t.interior(t.data.Interior); in != nil {
		return in.spawnCell(), true
	}
	door, _ := t.net.Landmark(t.interior(space).Entrance)
	return door.Cell, true
}

// ObjectiveLocation follows the instance, its custodian or the moving
// recipient even when unloaded. An empty space means the outdoor map.
func (t *Town) ObjectiveLocation(job Errand) (space string, at procedural.Cell, ok bool) {
	if job.Done || !slices.Contains(t.data.Jobs, job) {
		return "", procedural.Cell{}, false
	}
	target := job.To
	if job.ItemID != "" {
		it := t.item(job.ItemID)
		if it.Holder == "" {
			return it.Placement.Interior, it.Placement.Cell, true
		}
		if it.Holder != Player {
			target = it.Holder
		}
	}
	return "", t.resident(target).At, true
}

// Deliver succeeds once at the current recipient. Grant rewards only on
// success. Returning an object transfers the original stack atomically.
func (t *Town) Deliver(job Errand, playerAt procedural.Cell) error {
	return t.deliver(job, playerAt, false)
}

// DeliverNear also permits handoff from a neighbouring cell.
func (t *Town) DeliverNear(job Errand, playerAt procedural.Cell) error {
	return t.deliver(job, playerAt, true)
}

func (t *Town) deliver(job Errand, playerAt procedural.Cell, near bool) error {
	if !t.opts.Errands {
		return ErrDisabled
	}
	i := slices.Index(t.data.Jobs, job)
	if i < 0 || job.Done || !t.canTalk(t.resident(job.To), playerAt, near) {
		return errors.New("life: invalid delivery")
	}
	if job.ItemID != "" {
		it := t.item(job.ItemID)
		if it.Holder != Player {
			return errors.New("life: missing requested item")
		}
		it.Holder = job.To
		t.markItem(it.ID)
	}
	t.closeJob(i)
	return nil
}

func (t *Town) closeJob(i int) {
	t.data.Jobs[i].Done = true
	t.data.Jobs[i].Day = t.data.Second / Day
}

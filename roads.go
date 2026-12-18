package worlds

import (
	"cmp"
	"container/heap"
	"context"
	"fmt"
	"maps"
	"math"
	"slices"
	"strings"

	"github.com/trogonengine/procedural"
)

// Rules that an Unreachable reports as broken.
const (
	// RuleSlope: a step between adjacent cells rises or drops more than
	// the limit: RiseCM for the road search, Character.StepCM for a walk.
	RuleSlope = "slope"
	// RuleWater: the cell is water deeper than Character.WadeCM.
	RuleWater = "water"
	// RuleBiome: the cell's biome is in RoadConfig.Exclude.
	RuleBiome = "biome"
)

// Checks that report an unreachable landmark.
const (
	// CheckRoad: the road search on the sampled terrain found no way.
	CheckRoad = "road"
	// CheckWalk: a character with the play limits cannot walk the graded
	// ground from the hub to the landmark.
	CheckWalk = "walk"
)

// Layout nodes, named in diagnostics as the rule that placed a landmark.
const (
	nodeSites = "sites" // generated hub and landmarks
	nodeTrees = "trees" // props scattered after the roads
)

// HubName names the landmark every road leads back to.
const HubName = "hub"

// Character holds the traversal limits of the player character in play.
// Generated roads are validated against them.
type Character struct {
	// StepCM is the highest rise or drop between adjacent one-metre cells.
	StepCM int64
	// WadeCM is the deepest water the character can wade through.
	WadeCM int64
}

// RoadConfig places required landmarks on the terrain and joins them by
// roads. Cells are one metre; heights are in centimetres.
type RoadConfig struct {
	Region    procedural.Region
	PatchSize int32 // terrain patch size, as for Terrain.Patches
	// Landmarks is the number of generated required landmarks besides the
	// hub. They are named "landmark/0", "landmark/1" and so on.
	Landmarks int
	// Spacing is the distance between landmark candidate sites.
	Spacing int32
	// Authored adds required landmarks by hand, by name. They are placed
	// as given; the road search and the walk check them like generated
	// ones.
	Authored  map[string]procedural.Cell
	Character Character
	// RiseCM is the steepest step of the sampled terrain that a road may
	// cross; grading spreads it out. Steeper ground is a cliff.
	RiseCM int64
	// GradeCM is the steepest step between adjacent road cells after
	// grading. It must not exceed Character.StepCM for roads to be
	// walkable.
	GradeCM int64
	// ShoulderCM is the steepest step of the shoulders, the banks cut or
	// filled beside a road so that it meets the terrain without a cliff.
	// Terrain already that close to the road keeps its height. Between
	// two roads closer than such banks allow, the ground takes the middle
	// of both banks and the step off a road can be steeper.
	ShoulderCM int64
	// Exclude lists biomes that roads and generated landmarks avoid.
	Exclude []Biome
	// ClearM reserves a corridor this many metres to each side of a road,
	// where no props are scattered.
	ClearM int32
	// PropSpacing spaces the trees scattered on forest outside the
	// corridors. Zero scatters none.
	PropSpacing int32
}

// DefaultRoadConfig joins a hub and five landmarks on 128 by 128 m of
// terrain around the origin, avoiding rock.
func DefaultRoadConfig() RoadConfig {
	return RoadConfig{
		Region:      procedural.Region{MinX: -64, MinZ: -64, MaxX: 64, MaxZ: 64},
		PatchSize:   32,
		Landmarks:   5,
		Spacing:     16,
		Character:   Character{StepCM: 40, WadeCM: 40},
		RiseCM:      60,
		GradeCM:     25,
		ShoulderCM:  40,
		Exclude:     []Biome{Rock},
		ClearM:      1,
		PropSpacing: 3,
	}
}

// Roads generates road networks from one terrain and configuration. It
// can be shared by concurrent Generate calls.
type Roads struct {
	terrain  *Terrain
	cfg      RoadConfig
	plan     *procedural.Plan
	authored []Landmark // by name
}

// maxRoadCells bounds the region.
const maxRoadCells = 1 << 20

// Roads validates the configuration and compiles the layout of candidate
// sites and props.
func (t *Terrain) Roads(c RoadConfig) (*Roads, error) {
	if t == nil || t.field == nil {
		return nil, fmt.Errorf("missing terrain")
	}
	r := c.Region
	w, d := int64(r.MaxX)-int64(r.MinX), int64(r.MaxZ)-int64(r.MinZ)
	switch {
	case w <= 0 || d <= 0 || w > maxRoadCells/d:
		return nil, fmt.Errorf("region must hold 1..%d cells", maxRoadCells)
	case c.PatchSize < 2 || c.PatchSize > 128 || c.PatchSize&(c.PatchSize-1) != 0:
		return nil, fmt.Errorf("patch size %d is not a power of two from 2 to 128", c.PatchSize)
	case c.Landmarks < 0 || c.Landmarks == 0 && len(c.Authored) == 0:
		return nil, fmt.Errorf("expected at least one required landmark")
	case int64(c.Landmarks) >= w*d:
		return nil, fmt.Errorf("%d cells cannot fit the hub and %d generated landmarks", w*d, c.Landmarks)
	case c.Spacing < 1 || c.PropSpacing < 0 || c.ClearM < 0:
		return nil, fmt.Errorf("expected a positive spacing and no negative prop spacing or clearance")
	case c.Character.StepCM <= 0 || c.Character.WadeCM < 0 || c.RiseCM <= 0 || c.GradeCM <= 0 || c.ShoulderCM <= 0:
		return nil, fmt.Errorf("expected positive step, rise, grade and shoulder limits and no negative wade depth")
	}
	g := &Roads{terrain: t, cfg: c}
	g.cfg.Exclude = slices.Clone(c.Exclude)
	for name, cell := range c.Authored {
		if name == "" || name == HubName || strings.HasPrefix(name, "landmark/") {
			return nil, fmt.Errorf("authored landmark name %q is empty or reserved", name)
		}
		if cell.X < r.MinX || cell.X >= r.MaxX || cell.Z < r.MinZ || cell.Z >= r.MaxZ {
			return nil, fmt.Errorf("authored landmark %q at %d,%d outside the region", name, cell.X, cell.Z)
		}
		g.authored = append(g.authored, Landmark{Name: name, Cell: cell, Node: nodeAuthored})
	}
	g.cfg.Authored = maps.Clone(c.Authored)
	slices.SortFunc(g.authored, func(a, b Landmark) int { return cmp.Compare(a.Name, b.Name) })
	area := procedural.Value{Type: procedural.Bounds, Box: procedural.Box{
		Min: [3]int32{r.MinX, 0, r.MinZ}, Max: [3]int32{r.MaxX, 1, r.MaxZ},
	}}
	nodes := []procedural.Call{
		{ID: "area", Value: area},
		{ID: "spacing", Value: procedural.Value{Type: procedural.Scalar, Scalar: int64(c.Spacing)}},
		{ID: nodeSites, Op: "sites", Inputs: []string{"area", "spacing"}},
	}
	outputs := []string{nodeSites}
	if c.PropSpacing > 0 {
		nodes = append(nodes,
			procedural.Call{ID: "prop-spacing", Value: procedural.Value{Type: procedural.Scalar, Scalar: int64(c.PropSpacing)}},
			procedural.Call{ID: nodeTrees, Op: "scatter", Inputs: []string{"area", "prop-spacing"}})
		outputs = append(outputs, nodeTrees)
	}
	plan, err := procedural.CompileLayout(procedural.Layout{
		Ops:     []procedural.Op{sitesOp, procedural.Scatter},
		Nodes:   nodes,
		Outputs: outputs,
	})
	if err != nil {
		return nil, err
	}
	g.plan = plan
	return g, nil
}

// Config returns an independent copy of the configuration the roads were built with.
func (g *Roads) Config() RoadConfig {
	c := g.cfg
	c.Authored = maps.Clone(c.Authored)
	c.Exclude = slices.Clone(c.Exclude)
	return c
}

// sitesOp scatters candidate sites and ranks them in a seeded order.
var sitesOp = procedural.Op{
	Name: "sites",
	In:   []procedural.Pin{{Name: "area", Type: procedural.Bounds}, {Name: "spacing", Type: procedural.Scalar}},
	Out:  procedural.Points,
	Eval: func(c procedural.Context, in []procedural.Value) (procedural.Value, error) {
		v, err := procedural.Scatter.Eval(c, in)
		if err != nil {
			return v, err
		}
		v.Points = slices.Clone(v.Points)
		rank := func(p procedural.Point) uint64 { return c.RandomAt(p.X, p.Z, 2) }
		slices.SortFunc(v.Points, func(a, b procedural.Point) int {
			return cmp.Or(cmp.Compare(rank(a), rank(b)), cmp.Compare(a.Z, b.Z), cmp.Compare(a.X, b.X))
		})
		return v, nil
	},
}

// Landmark is a required destination. Node names the layout rule that
// placed it.
type Landmark struct {
	Name     string
	Cell     procedural.Cell
	HeightCM int32 // on the graded ground
	Node     string
}

// Road runs from a cell already on the network, or the hub, to its
// landmark, through 4-adjacent cells.
type Road struct {
	Landmark string
	Cells    []procedural.Cell
}

// Network is a generated road network whose required landmarks a
// character with the play limits can walk to from the hub. Generate
// returns one only when every required landmark is reachable.
type Network struct {
	Seed   uint64
	Region procedural.Region
	// Landmarks lists the hub, the generated landmarks in order and the
	// authored ones by name.
	Landmarks []Landmark
	// Roads holds one road per landmark after the hub, in build order.
	Roads []Road
	// Props are trees on forest, scattered after the roads reserved
	// their corridors.
	Props []procedural.Instance

	ground   *ground // stamped: graded roads and their shoulders
	stamps   []Stamp
	road     []bool
	reserved []bool
}

// Unreachable explains why a required landmark cannot be reached. Generate
// returns it in place of the network.
type Unreachable struct {
	Seed     uint64
	Landmark string
	At       procedural.Cell
	// Node is the layout rule that placed the landmark.
	Node string
	// Check is CheckRoad or CheckWalk, the pass that found no way.
	Check string
	// From is the last reachable cell on the way; Blocked is the adjacent
	// cell the way cannot enter, with its biome.
	From    procedural.Cell
	Blocked procedural.Cell
	Biome   Biome
	// Rule is the generation rule the step breaks. Value is the step
	// height or water depth in centimetres and Limit the rule's limit.
	Rule         string
	Value, Limit int64
}

func (u *Unreachable) Error() string {
	why := u.Biome.String() + " is excluded"
	switch u.Rule {
	case RuleSlope:
		why = fmt.Sprintf("%d cm step, limit %d cm", u.Value, u.Limit)
	case RuleWater:
		why = fmt.Sprintf("water %d cm deep, limit %d cm", u.Value, u.Limit)
	}
	return fmt.Sprintf("seed %d: landmark %q at %d,%d (node %q) is unreachable by %s: blocked at cell %d,%d from %d,%d by rule %s (%s)",
		u.Seed, u.Landmark, u.At.X, u.At.Z, u.Node, u.Check, u.Blocked.X, u.Blocked.Z, u.From.X, u.From.Z, u.Rule, why)
}

// Generate samples the terrain patches on workers goroutines, places the
// hub and landmarks, routes and grades a road to each landmark, stamps
// the roads and their shoulders into the patches, checks that a character
// can walk the stamped terrain to every landmark and scatters props off
// the roads. The result does not depend on workers. When a required
// landmark is out of reach, the error is an *Unreachable and no network
// is returned.
func (g *Roads) Generate(ctx context.Context, seed uint64, workers int) (*Network, error) {
	p, err := g.terrain.Patches(seed, g.cfg.PatchSize, g.cfg.Region)
	if err != nil {
		return nil, err
	}
	if _, err := p.Update(ctx, workers); err != nil {
		return nil, err
	}
	raw := newGround(g.cfg.Region)
	for i := range raw.height {
		c := raw.cell(int32(i))
		raw.height[i], raw.biome[i] = p.sample(c.X, c.Z)
	}
	out, err := g.plan.Run(ctx, seed)
	if err != nil {
		return nil, err
	}
	n := &Network{Seed: seed, Region: g.cfg.Region}
	if n.Landmarks, err = g.place(raw, out[0].Points); err != nil {
		return nil, fmt.Errorf("seed %d: %w", seed, err)
	}
	// Reserve the road corridors on the sampled terrain.
	n.road = make([]bool, len(raw.height))
	hub := raw.at(n.Landmarks[0].Cell)
	n.road[hub] = true
	network := []int32{hub}
	roadRule := g.roadRule(raw)
	for _, l := range n.Landmarks[1:] {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		cells, reached := g.route(raw, n.road, network, raw.at(l.Cell))
		if cells == nil {
			from, blocked := raw.diagnose(reached, raw.at(l.Cell), roadRule)
			return nil, raw.unreachable(seed, l, CheckRoad, from, blocked, roadRule)
		}
		r := Road{Landmark: l.Name, Cells: make([]procedural.Cell, len(cells))}
		for i, c := range cells {
			r.Cells[i] = raw.cell(c)
			if !n.road[c] {
				n.road[c] = true
				network = append(network, c)
			}
		}
		n.Roads = append(n.Roads, r)
	}

	// Grade the roads, cut or fill their shoulders, stamp both into the
	// patches and walk the result with the play limits.
	graded := raw.graded(n.road, g.cfg.GradeCM)
	for i, h := range raw.shoulders(graded, n.road, g.cfg.ShoulderCM) {
		if n.road[i] || h != raw.height[i] {
			n.stamps = append(n.stamps, Stamp{Cell: raw.cell(int32(i)), HeightCM: h, Path: n.road[i]})
		}
	}
	if err := p.Stamp(n.stamps); err != nil {
		return nil, err
	}
	if _, err := p.Update(ctx, workers); err != nil {
		return nil, err
	}
	n.ground = newGround(g.cfg.Region)
	for i := range n.ground.height {
		c := n.ground.cell(int32(i))
		n.ground.height[i], n.ground.biome[i] = p.sample(c.X, c.Z)
	}
	walkRule := g.walkRule(n.ground)
	reached := n.ground.flood([]int32{hub}, walkRule)
	for _, l := range n.Landmarks {
		if reached[raw.at(l.Cell)] {
			continue
		}
		// The road itself breaks a play limit: report its first bad step.
		route := n.Route(n.Landmarks[0].Cell, l.Cell)
		for i := 1; i < len(route); i++ {
			a, b := raw.at(route[i-1]), raw.at(route[i])
			if walkRule(a, b).rule != "" {
				return nil, n.ground.unreachable(seed, l, CheckWalk, a, b, walkRule)
			}
		}
		return nil, fmt.Errorf("seed %d: %s is off the walk but its road is walkable", seed, l.Name)
	}
	for i := range n.Landmarks {
		n.Landmarks[i].HeightCM = n.ground.height[raw.at(n.Landmarks[i].Cell)]
	}

	// Scatter props outside the reserved corridors.
	n.reserved = n.ground.dilate(n.road, g.cfg.ClearM)
	if len(out) > 1 {
		for _, p := range out[1].Points {
			i, ok := n.ground.index(procedural.Cell{X: p.X, Z: p.Z})
			if !ok || n.reserved[i] || n.ground.biome[i] != Forest {
				continue
			}
			p.Y = n.ground.height[i]
			n.Props = append(n.Props, procedural.Instance{Point: p, Asset: "tree"})
		}
	}
	return n, nil
}

// place picks the hub and the generated landmarks among the candidate
// sites on dry, allowed ground, in their seeded order. The hub is the
// first site of the area that the road rules connect to the most sites,
// and its landmarks come first from that area. Authored landmarks follow.
func (g *Roads) place(raw *ground, sites []procedural.Point) ([]Landmark, error) {
	taken := map[int32]bool{}
	for _, l := range g.authored {
		taken[raw.at(l.Cell)] = true
	}
	var cands []int32
	for _, p := range sites {
		i, ok := raw.index(procedural.Cell{X: p.X, Z: p.Z})
		if !ok || taken[i] || !g.site(raw, i) {
			continue
		}
		taken[i] = true
		cands = append(cands, i)
	}
	if len(cands) < 1+g.cfg.Landmarks {
		return nil, fmt.Errorf("%d landmark sites for the hub and %d landmarks", len(cands), g.cfg.Landmarks)
	}
	area := make([]int32, len(raw.height))
	for i := range area {
		area[i] = -1
	}
	count := map[int32]int{}
	r := g.roadRule(raw)
	for _, c := range cands {
		if area[c] < 0 {
			raw.mark([]int32{c}, r, area, c)
		}
		count[area[c]]++
	}
	best := area[cands[0]]
	for _, c := range cands {
		if count[area[c]] > count[best] {
			best = area[c]
		}
	}
	ordered := slices.Clone(cands)
	slices.SortStableFunc(ordered, func(a, b int32) int {
		return cmp.Compare(boolInt(area[a] != best), boolInt(area[b] != best))
	})
	out := []Landmark{{Name: HubName, Cell: raw.cell(ordered[0]), Node: nodeSites}}
	for k, c := range ordered[1 : 1+g.cfg.Landmarks] {
		out = append(out, Landmark{Name: fmt.Sprintf("landmark/%d", k), Cell: raw.cell(c), Node: nodeSites})
	}
	return append(out, g.authored...), nil
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// site reports whether a generated landmark may stand on cell i: grass or
// forest that no rule excludes.
func (g *Roads) site(raw *ground, i int32) bool {
	b := raw.biome[i]
	return (b == Grass || b == Forest) && !slices.Contains(g.cfg.Exclude, b)
}

// blockage names the rule a step breaks; an empty rule allows it.
type blockage struct {
	rule         string
	value, limit int64
}

// rule checks the step from cell a into the adjacent cell b.
type rule func(a, b int32) blockage

// roadRule allows a road into cells that are not excluded or deep water,
// up steps of at most RiseCM.
func (g *Roads) roadRule(gr *ground) rule {
	ch := Character{StepCM: g.cfg.RiseCM, WadeCM: g.cfg.Character.WadeCM}
	return func(a, b int32) blockage {
		if slices.Contains(g.cfg.Exclude, gr.biome[b]) {
			return blockage{rule: RuleBiome}
		}
		r, v, l := ch.Step(gr.height[a], gr.height[b], gr.biome[b])
		return blockage{r, v, l}
	}
}

// walkRule allows the steps that the character can take.
func (g *Roads) walkRule(gr *ground) rule {
	return func(a, b int32) blockage {
		r, v, l := g.cfg.Character.Step(gr.height[a], gr.height[b], gr.biome[b])
		return blockage{r, v, l}
	}
}

// Step checks a step from ground at fromCM onto the adjacent cell at toCM
// with biome to. It returns the rule the step breaks, with the measured
// water depth or step height and the rule's limit in centimetres, or an
// empty rule when the character can take the step.
func (ch Character) Step(fromCM, toCM int32, to Biome) (rule string, value, limit int64) {
	if depth := -int64(toCM); to == Water && depth > ch.WadeCM {
		return RuleWater, depth, ch.WadeCM
	}
	if d := abs64(int64(toCM) - int64(fromCM)); d > ch.StepCM {
		return RuleSlope, d, ch.StepCM
	}
	return "", 0, 0
}

// stepCost prefers existing roads, then flat dry ground.
func stepCost(gr *ground, road []bool, a, b int32) int64 {
	if road[b] {
		return 10
	}
	c := 100 + 4*abs64(int64(gr.height[b])-int64(gr.height[a]))
	switch gr.biome[b] {
	case Path:
		c -= 50
	case Forest:
		c += 100
	case Water:
		c += 300
	}
	return c
}

// route returns the cheapest road from any network cell to target under
// the road rules, junction first. When there is none it returns nil and
// the cells reachable from the network.
func (g *Roads) route(raw *ground, road []bool, network []int32, target int32) ([]int32, []bool) {
	dist := make([]int64, len(raw.height))
	parent := make([]int32, len(raw.height))
	for i := range dist {
		dist[i], parent[i] = math.MaxInt64, -1
	}
	q := &queue{}
	for _, s := range network {
		dist[s] = 0
		heap.Push(q, item{0, s})
	}
	r := g.roadRule(raw)
	var nb [4]int32
	for q.Len() > 0 {
		it := heap.Pop(q).(item)
		if it.cost > dist[it.i] {
			continue
		}
		if it.i == target {
			var path []int32
			for c := target; c >= 0; c = parent[c] {
				path = append(path, c)
			}
			slices.Reverse(path)
			return path, nil
		}
		for _, b := range raw.neighbours(it.i, &nb) {
			if r(it.i, b).rule != "" {
				continue
			}
			if c := it.cost + stepCost(raw, road, it.i, b); c < dist[b] {
				dist[b], parent[b] = c, it.i
				heap.Push(q, item{c, b})
			}
		}
	}
	reached := make([]bool, len(dist))
	for i, d := range dist {
		reached[i] = d != math.MaxInt64
	}
	return nil, reached
}

// ground holds the height and biome of each cell of a region, row by row.
type ground struct {
	r      procedural.Region
	w      int32
	height []int32
	biome  []Biome
}

func newGround(r procedural.Region) *ground {
	w, d := r.MaxX-r.MinX, r.MaxZ-r.MinZ
	return &ground{r: r, w: w, height: make([]int32, w*d), biome: make([]Biome, w*d)}
}

func (gr *ground) index(c procedural.Cell) (int32, bool) {
	if c.X < gr.r.MinX || c.X >= gr.r.MaxX || c.Z < gr.r.MinZ || c.Z >= gr.r.MaxZ {
		return 0, false
	}
	return (c.Z-gr.r.MinZ)*gr.w + c.X - gr.r.MinX, true
}

// at indexes a cell known to be inside the region.
func (gr *ground) at(c procedural.Cell) int32 {
	i, _ := gr.index(c)
	return i
}

func (gr *ground) cell(i int32) procedural.Cell {
	return procedural.Cell{X: gr.r.MinX + i%gr.w, Z: gr.r.MinZ + i/gr.w}
}

// neighbours lists the 4-adjacent cells inside the region in the order
// -X, +X, -Z, +Z.
func (gr *ground) neighbours(i int32, buf *[4]int32) []int32 {
	out := buf[:0]
	x := i % gr.w
	if x > 0 {
		out = append(out, i-1)
	}
	if x < gr.w-1 {
		out = append(out, i+1)
	}
	if i >= gr.w {
		out = append(out, i-gr.w)
	}
	if i+gr.w < int32(len(gr.height)) {
		out = append(out, i+gr.w)
	}
	return out
}

// mark sets mark to id on every unmarked cell that r lets the walk reach
// from src.
func (gr *ground) mark(src []int32, r rule, mark []int32, id int32) {
	queue := slices.Clone(src)
	for _, s := range src {
		mark[s] = id
	}
	var nb [4]int32
	for i := 0; i < len(queue); i++ {
		a := queue[i]
		for _, b := range gr.neighbours(a, &nb) {
			if mark[b] < 0 && r(a, b).rule == "" {
				mark[b] = id
				queue = append(queue, b)
			}
		}
	}
}

// flood returns the cells that r lets the walk reach from src.
func (gr *ground) flood(src []int32, r rule) []bool {
	m := make([]int32, len(gr.height))
	for i := range m {
		m[i] = -1
	}
	gr.mark(src, r, m, 0)
	reached := make([]bool, len(m))
	for i, v := range m {
		reached[i] = v == 0
	}
	return reached
}

// unreachable reports a landmark that check could not reach because the
// step from one cell into blocked breaks r.
func (gr *ground) unreachable(seed uint64, l Landmark, check string, from, blocked int32, r rule) *Unreachable {
	b := r(from, blocked)
	return &Unreachable{
		Seed: seed, Landmark: l.Name, At: l.Cell, Node: l.Node, Check: check,
		From: gr.cell(from), Blocked: gr.cell(blocked), Biome: gr.biome[blocked],
		Rule: b.rule, Value: b.value, Limit: b.limit,
	}
}

// diagnose finds the way from the reached cells to target that breaks
// the fewest steps, ties going to lower cell indices, and returns its
// last reached cell and the cell it cannot enter.
func (gr *ground) diagnose(reached []bool, target int32, r rule) (from, blocked int32) {
	n := len(gr.height)
	dist := make([]int64, n)
	parent := make([]int32, n)
	q := &queue{}
	for i := range n {
		dist[i], parent[i] = math.MaxInt64, -1
		if reached[i] {
			dist[i] = 0
			heap.Push(q, item{0, int32(i)})
		}
	}
	var nb [4]int32
	for q.Len() > 0 {
		it := heap.Pop(q).(item)
		if it.cost > dist[it.i] {
			continue
		}
		if it.i == target {
			break
		}
		for _, c := range gr.neighbours(it.i, &nb) {
			cost := it.cost
			if r(it.i, c).rule != "" {
				cost++
			}
			if cost < dist[c] {
				dist[c], parent[c] = cost, it.i
				heap.Push(q, item{cost, c})
			}
		}
	}
	blocked = target
	for !reached[parent[blocked]] {
		blocked = parent[blocked]
	}
	return parent[blocked], blocked
}

// graded returns a copy of the ground with the road cells turned to path
// and graded so that adjacent road cells differ by at most grade. Each
// road cell takes the midpoint of the lowest and highest heights that
// keep that limit while never cutting below or filling above any road
// cell's own ground: the least earthwork that is fair to both.
func (gr *ground) graded(road []bool, grade int64) *ground {
	out := &ground{r: gr.r, w: gr.w, height: slices.Clone(gr.height), biome: slices.Clone(gr.biome)}
	cut := gr.envelope(road, road, grade, 1)
	fill := gr.envelope(road, road, grade, -1)
	for i, ok := range road {
		if ok {
			// Floor division keeps the midpoint within grade.
			out.height[i] = int32((cut[i] - fill[i]) >> 1)
			out.biome[i] = Path
		}
	}
	return out
}

// envelope returns, for each cell v that through lets a walk reach from
// a src cell, the minimum over src cells u of sign*height(u) +
// grade*d(u, v), with d the number of steps between them through cells
// that through holds, or any cells when through is nil. Other cells hold
// math.MaxInt64.
func (gr *ground) envelope(src, through []bool, grade, sign int64) []int64 {
	v := make([]int64, len(src))
	q := &queue{}
	for i, ok := range src {
		v[i] = math.MaxInt64
		if ok {
			v[i] = sign * int64(gr.height[i])
			heap.Push(q, item{v[i], int32(i)})
		}
	}
	var nb [4]int32
	for q.Len() > 0 {
		it := heap.Pop(q).(item)
		if it.cost > v[it.i] {
			continue
		}
		for _, b := range gr.neighbours(it.i, &nb) {
			if (through == nil || through[b]) && it.cost+grade < v[b] {
				v[b] = it.cost + grade
				heap.Push(q, item{v[b], b})
			}
		}
	}
	return v
}

// banks returns, for every cell, the band that banks no steeper than
// bank per step leave it beside the roads at their heights: lo is the
// highest road height less bank per step away from that road, and hi the
// lowest plus bank per step, steps counted between 4-adjacent cells. Both
// change by at most bank per step. Where two roads are closer than banks
// that steep allow, the band is pinched: lo is above hi.
func (gr *ground) banks(road []bool, bank int64) (lo, hi []int64) {
	hi = gr.envelope(road, nil, bank, 1)
	lo = gr.envelope(road, nil, bank, -1)
	for i := range lo {
		lo[i] = -lo[i]
	}
	return lo, hi
}

// shoulders returns the height of every cell once the banks beside the
// graded roads are cut or filled. Road cells keep their graded height.
// Any other cell takes its own height clamped into its band, so terrain
// already within the band stays as it is, or the middle of a pinched
// band. A step between two cells off the roads then grows to no more than
// the larger of bank and the step it replaces, and a step off a road to
// no more than bank plus half the pinch at the road cell.
func (gr *ground) shoulders(graded *ground, road []bool, bank int64) []int32 {
	lo, hi := graded.banks(road, bank)
	out := make([]int32, len(gr.height))
	for i, h := range gr.height {
		switch {
		case road[i]:
			out[i] = graded.height[i]
		case lo[i] > hi[i]:
			out[i] = int32((lo[i] + hi[i]) >> 1)
		default:
			out[i] = int32(min(max(int64(h), lo[i]), hi[i]))
		}
	}
	return out
}

// dilate marks every cell within m cells of a set cell on X and Z.
func (gr *ground) dilate(set []bool, m int32) []bool {
	out := make([]bool, len(set))
	for i, ok := range set {
		if !ok {
			continue
		}
		c := gr.cell(int32(i))
		for z := c.Z - m; z <= c.Z+m; z++ {
			for x := c.X - m; x <= c.X+m; x++ {
				if j, ok := gr.index(procedural.Cell{X: x, Z: z}); ok {
					out[j] = true
				}
			}
		}
	}
	return out
}

func abs64(v int64) int64 {
	if v < 0 {
		return -v
	}
	return v
}

// queue is a min-heap of cells by cost, then index, so equal costs pop
// in a fixed order.
type item struct {
	cost int64
	i    int32
}

type queue []item

func (q queue) Len() int { return len(q) }
func (q queue) Less(i, j int) bool {
	return cmp.Or(cmp.Compare(q[i].cost, q[j].cost), cmp.Compare(q[i].i, q[j].i)) < 0
}
func (q queue) Swap(i, j int) { q[i], q[j] = q[j], q[i] }
func (q *queue) Push(x any)   { *q = append(*q, x.(item)) }
func (q *queue) Pop() any {
	old := *q
	it := old[len(old)-1]
	*q = old[:len(old)-1]
	return it
}

// Ground returns the height and biome of a cell on the stamped terrain:
// road cells are path at their graded height, and the shoulders beside
// them are cut or filled to banks of at most ShoulderCM per metre. Patches
// stamped with Stamps hold the same samples.
func (n *Network) Ground(c procedural.Cell) (heightCM int32, b Biome, ok bool) {
	i, ok := n.ground.index(c)
	if !ok {
		return 0, 0, false
	}
	return n.ground.height[i], n.ground.biome[i], true
}

// Stamps returns the road cells, as path at their graded height, and the
// shoulder cells whose height the banks change, in row order. Stamp them
// into patches of the same terrain and seed that cover the region, of any
// patch size (Patches.Stamp), so the meshes follow the roads. Cells
// outside the region keep their generated heights.
func (n *Network) Stamps() []Stamp { return slices.Clone(n.stamps) }

// Road reports whether a road runs through the cell.
func (n *Network) Road(c procedural.Cell) bool {
	i, ok := n.ground.index(c)
	return ok && n.road[i]
}

// Reserved reports whether the cell lies in a road corridor, where props
// must not stand.
func (n *Network) Reserved(c procedural.Cell) bool {
	i, ok := n.ground.index(c)
	return ok && n.reserved[i]
}

// Landmark returns the landmark with the given name.
func (n *Network) Landmark(name string) (Landmark, bool) {
	i := slices.IndexFunc(n.Landmarks, func(l Landmark) bool { return l.Name == name })
	if i < 0 {
		return Landmark{}, false
	}
	return n.Landmarks[i], true
}

// Route returns a shortest walk along road cells from one road cell to
// another, both included, or nil when either is off the roads.
func (n *Network) Route(from, to procedural.Cell) []procedural.Cell {
	return n.RouteAvoiding(from, to, nil)
}

// RouteAvoiding finds a shortest road route without entering a blocked cell.
// A walker already in a closed cell may leave it. The predicate must remain
// stable during the search. A nil predicate leaves all roads open.
func (n *Network) RouteAvoiding(from, to procedural.Cell, blocked func(procedural.Cell) bool) []procedural.Cell {
	a, okA := n.ground.index(from)
	b, okB := n.ground.index(to)
	if !okA || !okB || !n.road[a] || !n.road[b] {
		return nil
	}
	if a == b {
		return []procedural.Cell{from}
	}
	parent := make([]int32, len(n.road))
	for i := range parent {
		parent[i] = -1
	}
	parent[a] = a
	queue := []int32{a}
	var nb [4]int32
	for i := 0; i < len(queue) && parent[b] < 0; i++ {
		for _, c := range n.ground.neighbours(queue[i], &nb) {
			if n.road[c] && parent[c] < 0 && (blocked == nil || !blocked(n.ground.cell(c))) {
				parent[c] = queue[i]
				queue = append(queue, c)
			}
		}
	}
	if parent[b] < 0 {
		return nil
	}
	var out []procedural.Cell
	for c := b; ; c = parent[c] {
		out = append(out, n.ground.cell(c))
		if c == a {
			break
		}
	}
	slices.Reverse(out)
	return out
}

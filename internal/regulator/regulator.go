// Package regulator keeps the mirrors of a telescope slightly above the air
// by choosing the power of their heaters.
package regulator

import (
	"context"
	"fmt"
	"math"
	"sync"
	"time"

	"github.com/getastrolabe/serein/internal/pwi4"
)

// Device is what the regulator needs from PWI4.
type Device interface {
	Status(context.Context) (pwi4.Status, error)
	SetPower(context.Context, pwi4.Mirror, int) error
	SetFans(context.Context, bool) error
}

// State says where one mirror stands.
type State string

const (
	Watching   State = "watching"   // reads, never orders
	Starting   State = "starting"   // asked for 0 %, waiting to see it
	Regulating State = "regulating" // in charge of the power
	Lost       State = "lost"       // no usable reading, heating cut
	TakenOver  State = "taken-over" // something else changed the power
	Refused    State = "refused"    // an order was not followed
	NoEffect   State = "no-effect"  // heating without any rise
)

const (
	lostAfter    = 60 * time.Second // without a usable reading
	orderEvery   = 60 * time.Second // between two changes of power
	confirmAfter = 20 * time.Second // before an order is sent again
	orderTries   = 3
	foreignReads = 2                // readings of another power before yielding
	effectAfter  = 45 * time.Minute // at full power, colder than wanted
	effectRise   = 0.2
	fansEvery    = 5 * time.Minute // between two changes, whoever made the last
	fansTries    = 3

	fallOver    = 10 * time.Minute // over which the fall of the air is measured
	fallMost    = 1.5              // degrees per hour that M1 follows without the fans
	settleAfter = 5 * time.Minute  // for the probe of M1 to read the glass again
	keptFor     = 10 * time.Minute // without readings before the PID starts afresh
)

// Settings of the whole program that the regulator uses.
type Settings struct {
	Active  bool                            `json:"active"`
	Mirrors map[pwi4.Mirror]*MirrorSettings `json:"mirrors"`
	Fans    FanSettings                     `json:"fans"`
}

// FanSettings drive the fans of the primary mirror, the only way to cool it.
type FanSettings struct {
	Enabled bool `json:"enabled"`
	// Degrees over the wanted temperature that start the fans, and under it
	// that stop them once the air no longer falls fast. The probe of M1 reads
	// too cold in the moving air within a minute or two: alone, it would stop
	// them while the glass is still warm.
	Over  float64 `json:"over"`
	Under float64 `json:"under"`
}

// MirrorView is what is shown of one mirror. A missing reading is nil.
type MirrorView struct {
	State       State    `json:"state"`
	Temperature *float64 `json:"temperature"`
	Power       *int     `json:"power"`
	Wanted      int      `json:"wanted"`
	Problem     string   `json:"problem,omitempty"`
}

// View is a picture of the regulator after a reading.
type View struct {
	At        time.Time                  `json:"at"`
	Active    bool                       `json:"active"`
	Reachable bool                       `json:"reachable"`
	Connected bool                       `json:"connected"`
	Error     string                     `json:"error,omitempty"`
	Version   string                     `json:"version,omitempty"`
	Ambient   *float64                   `json:"ambient"`
	Backplate *float64                   `json:"backplate"`
	Mirrors   map[pwi4.Mirror]MirrorView `json:"mirrors"`
	Fans      *bool                      `json:"fans"`
	FansStuck bool                       `json:"fansStuck,omitempty"`
}

type channel struct {
	pid       pid
	state     State
	problem   string
	wanted    int
	ordered   int
	before    int // power before the last new order
	orderedAt time.Time
	confirmed bool
	tries     int
	foreign   int
	lastGood  time.Time
	fullSince time.Time
	fullAbove float64
}

type fans struct {
	seen    *bool
	changed time.Time // last change seen or asked for
	stopped time.Time // last stop seen
	tries   int       // orders without effect
}

type reading struct {
	at    time.Time
	value float64
}

// Regulator is driven by Tick.
type Regulator struct {
	dev Device
	log func(string, ...any)

	mu       sync.Mutex // one tick or one change of settings at a time
	settings Settings
	ch       map[pwi4.Mirror]*channel
	last     time.Time
	fans     fans
	air      []reading // ambient, over the last fallOver

	viewMu sync.Mutex
	view   View
}

var mirrors = []pwi4.Mirror{pwi4.M1, pwi4.M2}

func New(dev Device, s Settings, logf func(string, ...any)) *Regulator {
	r := &Regulator{dev: dev, log: logf, settings: s, ch: map[pwi4.Mirror]*channel{}}
	for _, m := range mirrors {
		r.ch[m] = &channel{state: Watching}
	}
	r.engage()
	return r
}

func (r *Regulator) wants(m pwi4.Mirror) bool {
	return r.settings.Active && r.settings.Mirrors[m] != nil && r.settings.Mirrors[m].Enabled
}

// engage puts each mirror in the state its settings ask for.
func (r *Regulator) engage() {
	for _, m := range mirrors {
		c := r.ch[m]
		switch {
		case r.wants(m) && c.state == Watching:
			*c = channel{state: Starting}
		case !r.wants(m):
			*c = channel{state: Watching}
		}
	}
}

// Apply changes the settings. A mirror that is no longer regulated goes to 0 %.
func (r *Regulator) Apply(ctx context.Context, s Settings) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	before := map[pwi4.Mirror]bool{}
	for _, m := range mirrors {
		before[m] = r.owns(m)
	}
	r.settings = s
	var failed error
	for _, m := range mirrors {
		if before[m] && !r.wants(m) {
			if err := r.zero(ctx, m); err != nil {
				failed = err
			}
		}
	}
	r.engage()
	return failed
}

// Resume clears a problem and takes the mirrors back.
func (r *Regulator) Resume() {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, m := range mirrors {
		if r.wants(m) && r.ch[m].state != Regulating {
			*r.ch[m] = channel{state: Starting}
		}
	}
}

// Stop cuts what the regulator was heating.
func (r *Regulator) Stop(ctx context.Context) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	var failed error
	for _, m := range mirrors {
		if r.owns(m) {
			if err := r.zero(ctx, m); err != nil {
				failed = err
			}
		}
		*r.ch[m] = channel{state: Watching}
	}
	return failed
}

// owns says whether the present power is the regulator's own.
func (r *Regulator) owns(m pwi4.Mirror) bool {
	s := r.ch[m].state
	return s != Watching && s != TakenOver
}

func (r *Regulator) zero(ctx context.Context, m pwi4.Mirror) error {
	err := r.dev.SetPower(ctx, m, 0)
	if err != nil {
		r.log("%s: 0 %% could not be sent: %v", m, err)
	}
	return err
}

// View returns the last picture.
func (r *Regulator) View() View {
	r.viewMu.Lock()
	defer r.viewMu.Unlock()
	return r.view
}

// Tick reads PWI4 once and orders what is needed.
func (r *Regulator) Tick(ctx context.Context, now time.Time) {
	r.mu.Lock()
	defer r.mu.Unlock()
	minutes := 0.0
	if !r.last.IsZero() {
		minutes = min(1, max(0, now.Sub(r.last).Minutes()))
	}
	r.last = now

	st, err := r.dev.Status(ctx)
	v := View{At: now, Active: r.settings.Active, Reachable: err == nil, Mirrors: map[pwi4.Mirror]MirrorView{}}
	if err != nil {
		v.Error = err.Error()
	} else {
		v.Connected, v.Version = st.Connected, st.Version
		if st.Connected {
			v.Ambient, v.Backplate = known(st.Ambient), known(st.Backplate)
		}
	}
	if err == nil && st.Connected {
		v.Fans = st.Fans
		r.look(now, v)
	}
	for _, m := range mirrors {
		c := r.ch[m]
		mv := MirrorView{}
		if err == nil && st.Connected {
			mv.Temperature = known(st.Mirrors[m])
			if h, ok := st.Heaters[m]; ok {
				mv.Power = &h.Power
			}
		}
		if r.wants(m) {
			r.drive(ctx, now, minutes, m, c, v, mv)
		}
		mv.State, mv.Problem, mv.Wanted = c.state, c.problem, c.wanted
		v.Mirrors[m] = mv
	}
	if err == nil && st.Connected {
		r.blow(ctx, now, v)
		v.FansStuck = r.fans.tries >= fansTries
	}
	r.viewMu.Lock()
	r.view = v
	r.viewMu.Unlock()
}

func (r *Regulator) drive(ctx context.Context, now time.Time, minutes float64, m pwi4.Mirror, c *channel, v View, mv MirrorView) {
	s := *r.settings.Mirrors[m]
	switch c.state {
	case TakenOver:
		return
	case Refused, NoEffect:
		// Zero is asked again until it is read.
		if (mv.Power == nil || *mv.Power != 0) && now.Sub(c.orderedAt) >= confirmAfter {
			c.orderedAt = now
			_ = r.zero(ctx, m)
		}
		return
	}

	usable := v.Ambient != nil && mv.Temperature != nil && mv.Power != nil &&
		(s.CutBackplate <= 0 || v.Backplate != nil)
	if !usable {
		if c.lastGood.IsZero() {
			c.lastGood = now
		}
		if now.Sub(c.lastGood) >= lostAfter {
			if c.state != Lost {
				r.log("%s: no usable reading for %s, heating cut", m, lostAfter)
				c.state, c.problem, c.wanted = Lost, "no usable reading", 0
				c.orderedAt = time.Time{}
			}
			if now.Sub(c.orderedAt) >= confirmAfter {
				c.orderedAt = now
				_ = r.zero(ctx, m)
			}
		}
		return
	}
	if c.state == Lost {
		r.log("%s: readings are back", m)
		back := channel{state: Starting}
		if now.Sub(c.lastGood) <= keptFor {
			back.pid.integral = c.pid.integral
		}
		*c = back
	}
	c.lastGood = now

	if c.state == Starting && c.orderedAt.IsZero() {
		r.order(ctx, now, m, c, 0)
		return
	}
	if !c.confirmed {
		if *mv.Power == c.ordered {
			c.confirmed, c.tries, c.foreign = true, 0, 0
			if c.state == Starting {
				r.log("%s: regulating", m)
				c.state = Regulating
				c.orderedAt = time.Time{} // the first power does not wait
			}
		} else if c.state == Regulating && *mv.Power != c.before && r.foreign(m, c, *mv.Power) {
			return
		} else if now.Sub(c.orderedAt) >= confirmAfter {
			if c.tries >= orderTries {
				r.log("%s: %d %% ordered, %d %% read after %d tries, heating cut", m, c.ordered, *mv.Power, c.tries)
				c.state, c.wanted = Refused, 0
				c.problem = fmt.Sprintf("%d %% ordered, %d %% read", c.ordered, *mv.Power)
				c.orderedAt = now
				_ = r.zero(ctx, m)
				return
			}
			r.order(ctx, now, m, c, c.ordered)
		}
		return
	}
	if *mv.Power != c.ordered {
		r.foreign(m, c, *mv.Power)
		return
	}
	c.foreign = 0

	above := *mv.Temperature - *v.Ambient
	cooling := m == pwi4.M1 && r.settings.Fans.Enabled && v.Fans != nil &&
		(*v.Fans || !r.fans.stopped.IsZero() && now.Sub(r.fans.stopped) < settleAfter)
	if cooling || above >= s.CutAbove || s.CutBackplate > 0 && *v.Backplate-*v.Ambient >= s.CutBackplate {
		c.pid.reset()
		c.wanted = 0
	} else {
		c.wanted = round(c.pid.step(s, minutes, above))
	}

	if c.ordered >= s.MaxPower && s.MaxPower > 0 && above < s.Offset-0.5 {
		if c.fullSince.IsZero() {
			c.fullSince, c.fullAbove = now, above
		}
		if above >= c.fullAbove+effectRise {
			c.fullSince, c.fullAbove = now, above
		} else if now.Sub(c.fullSince) >= effectAfter {
			r.log("%s: %s at %d %% without any rise, heating cut", m, effectAfter, c.ordered)
			c.state, c.wanted, c.orderedAt = NoEffect, 0, now
			c.problem = fmt.Sprintf("no rise after %.0f min at %d %%", effectAfter.Minutes(), c.ordered)
			_ = r.zero(ctx, m)
			return
		}
	} else {
		c.fullSince = time.Time{}
	}

	if c.wanted == c.ordered {
		return
	}
	// A cut never waits.
	if c.wanted == 0 || now.Sub(c.orderedAt) >= orderEvery {
		r.order(ctx, now, m, c, c.wanted)
	}
}

// look keeps what the fans and the ambient probe say.
func (r *Regulator) look(now time.Time, v View) {
	f := &r.fans
	if f.seen != nil && v.Fans != nil && *f.seen != *v.Fans {
		f.changed, f.tries = now, 0
		if !*v.Fans {
			f.stopped = now
		}
	}
	f.seen = v.Fans
	if v.Ambient != nil {
		r.air = append(r.air, reading{now, *v.Ambient})
	}
	for len(r.air) > 0 && now.Sub(r.air[0].at) > fallOver {
		r.air = r.air[1:]
	}
}

// falling says whether the air falls faster than M1 follows without the fans,
// or whether it is too early to tell.
func (r *Regulator) falling(now time.Time) bool {
	if len(r.air) < 3 || now.Sub(r.air[0].at) < fallOver*9/10 {
		return true
	}
	var t, a, tt, ta float64
	for _, p := range r.air {
		x := now.Sub(p.at).Hours()
		t, a, tt, ta = t+x, a+p.value, tt+x*x, ta+x*p.value
	}
	n := float64(len(r.air))
	return (n*ta-t*a)/(n*tt-t*t) > fallMost // x goes back in time
}

// blow starts the fans when M1 is too warm and stops them once it has cooled
// and can follow the air without them. M1 is not heated meanwhile. A change
// made elsewhere is left alone for a while, like its own.
func (r *Regulator) blow(ctx context.Context, now time.Time, v View) {
	f := &r.fans
	if v.Fans == nil {
		return
	}
	t := v.Mirrors[pwi4.M1].Temperature
	if !r.wants(pwi4.M1) || !r.settings.Fans.Enabled || v.Ambient == nil || t == nil {
		f.tries = 0
		return
	}
	over := *t - *v.Ambient - r.settings.Mirrors[pwi4.M1].Offset
	want := *v.Fans && (over > -r.settings.Fans.Under || r.falling(now)) || over >= r.settings.Fans.Over
	if want == *v.Fans {
		f.tries = 0
		return
	}
	if !f.changed.IsZero() && now.Sub(f.changed) < fansEvery {
		return
	}
	f.changed = now
	f.tries++
	name := map[bool]string{true: "on", false: "off"}[want]
	if err := r.dev.SetFans(ctx, want); err != nil {
		r.log("fans: %s could not be sent: %v", name, err)
		return
	}
	r.log("fans: %s, M1 %+.2f from the wanted temperature", name, over)
}

// foreign yields once a power that was never ordered has been read twice.
func (r *Regulator) foreign(m pwi4.Mirror, c *channel, power int) bool {
	if c.foreign++; c.foreign < foreignReads {
		return false
	}
	r.log("%s: the power is %d %% without an order from here, left as it is", m, power)
	c.state, c.wanted = TakenOver, 0
	c.problem = fmt.Sprintf("power set to %d %% elsewhere", power)
	return true
}

func (r *Regulator) order(ctx context.Context, now time.Time, m pwi4.Mirror, c *channel, power int) {
	if power != c.ordered {
		c.before = c.ordered
	}
	c.ordered, c.orderedAt, c.confirmed = power, now, false
	c.tries++
	if err := r.dev.SetPower(ctx, m, power); err != nil {
		r.log("%s: %d %% could not be sent: %v", m, power, err)
		return
	}
	r.log("%s: %d %%", m, power)
}

func known(v float64) *float64 {
	if math.IsNaN(v) {
		return nil
	}
	return &v
}

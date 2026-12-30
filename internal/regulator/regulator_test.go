package regulator_test

import (
	"context"
	"encoding/csv"
	"math"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/getastrolabe/serein/internal/config"
	"github.com/getastrolabe/serein/internal/pwi4"
	"github.com/getastrolabe/serein/internal/regulator"
	"github.com/getastrolabe/serein/internal/sim"
)

type bench struct {
	t   *testing.T
	s   *sim.Sim
	r   *regulator.Regulator
	now time.Time
	air float64 // degrees per hour
}

func start(t *testing.T, m sim.Model) *bench {
	set := config.Default().Regulation
	set.Active = true
	s := sim.New(m, 10)
	b := &bench{t: t, s: s, now: time.Unix(0, 0)}
	b.r = regulator.New(s, set, t.Logf)
	return b
}

func (b *bench) run(d time.Duration, each func()) {
	for end := b.now.Add(d); b.now.Before(end); b.now = b.now.Add(10 * time.Second) {
		b.s.Advance(10*time.Second, b.air)
		b.r.Tick(context.Background(), b.now)
		if each != nil {
			each()
		}
	}
}

func (b *bench) state(m pwi4.Mirror, want regulator.State) {
	b.t.Helper()
	if v := b.r.View().Mirrors[m]; v.State != want {
		b.t.Fatalf("%s is %s (%s), want %s", m, v.State, v.Problem, want)
	}
}

func (b *bench) power(m pwi4.Mirror, want int) {
	b.t.Helper()
	if b.s.Power[m] != want {
		b.t.Fatalf("%s heats at %d %%, want %d", m, b.s.Power[m], want)
	}
}

// The mirrors must settle on several telescopes, since the figures of the
// model are only known roughly.
func TestSettlesWhateverTheTelescope(t *testing.T) {
	for name, change := range map[string]func(*sim.Model){
		"fitted":      func(*sim.Model) {},
		"quick M2":    func(m *sim.Model) { m.M2Tau = 8 },
		"slow M2":     func(m *sim.Model) { m.M2Tau = 25 },
		"weak M2":     func(m *sim.Model) { m.M2Points = [][2]float64{{0, -1.2}, {100, 18.8}} },
		"strong M2":   func(m *sim.Model) { m.M2Points = [][2]float64{{0, -1.2}, {100, 78.8}} },
		"weak M1":     func(m *sim.Model) { m.PlateHeat *= 0.6 },
		"strong M1":   func(m *sim.Model) { m.PlateHeat *= 1.8 },
		"sluggish M1": func(m *sim.Model) { m.M1Plate *= 0.6; m.M1Air[0] *= 0.6; m.M1Air[1] *= 0.6 },
	} {
		for _, air := range []float64{0, -1, 0.5} {
			t.Run(name, func(t *testing.T) {
				m := sim.Default()
				change(&m)
				b := start(t, m)
				b.air = air
				worst := map[string]float64{}
				b.run(10*time.Hour, func() {
					worst["M2 peak"] = max(worst["M2 peak"], b.s.M2-b.s.Ambient)
					worst["M1 peak"] = max(worst["M1 peak"], b.s.M1-b.s.Ambient)
					worst["plate"] = max(worst["plate"], b.s.Plate-b.s.Ambient)
					if b.now.Unix() > 4*3600 {
						worst["M2 error"] = max(worst["M2 error"], math.Abs(b.s.M2-b.s.Ambient-0.5))
						worst["M1 error"] = max(worst["M1 error"], math.Abs(b.s.M1-b.s.Ambient-0.5))
					}
				})
				t.Logf("air %+.1f/h %.2v orders %d power %v", air, worst, b.s.Orders, b.s.Power)
				b.state(pwi4.M1, regulator.Regulating)
				b.state(pwi4.M2, regulator.Regulating)
				if worst["M2 error"] > 0.3 || worst["M1 error"] > 0.4 || worst["M2 peak"] > 1.2 || worst["M1 peak"] > 1.2 || worst["plate"] > 5 {
					t.Errorf("not held: %.2v", worst)
				}
			})
		}
	}
}

// Nothing may build up during hours at the limit.
func TestNoOvershootAfterLongCold(t *testing.T) {
	b := start(t, sim.Default())
	b.air = 4
	b.run(3*time.Hour, nil)
	b.air = 0
	peak := 0.0
	b.run(3*time.Hour, func() { peak = max(peak, b.s.M2-b.s.Ambient) })
	if peak > 1.3 {
		t.Fatalf("M2 reached %.2f above the air", peak)
	}
}

func TestWatchingNeverOrders(t *testing.T) {
	s := sim.New(sim.Default(), 10)
	s.Power[pwi4.M2] = 9
	r := regulator.New(s, config.Default().Regulation, t.Logf)
	r.Tick(context.Background(), time.Unix(0, 0))
	r.Resume()
	r.Tick(context.Background(), time.Unix(100, 0))
	if err := r.Stop(context.Background()); err != nil || s.Orders != 0 || s.Power[pwi4.M2] != 9 {
		t.Fatalf("orders %d, power %d, %v", s.Orders, s.Power[pwi4.M2], err)
	}
}

func TestReadingsLostThenBack(t *testing.T) {
	b := start(t, sim.Default())
	b.run(30*time.Minute, nil)
	if b.s.Power[pwi4.M2] == 0 {
		t.Fatal("M2 should be heating")
	}
	b.s.With(func(s *sim.Sim) { s.NoAmbient = true })
	b.run(2*time.Minute, nil)
	b.state(pwi4.M2, regulator.Lost)
	b.power(pwi4.M1, 0)
	b.power(pwi4.M2, 0)
	b.s.With(func(s *sim.Sim) { s.NoAmbient = false })
	b.run(time.Minute, nil)
	b.state(pwi4.M2, regulator.Regulating)
}

// The Delta-T keeps its last power while PWI4 is away: the first thing to do
// when it comes back is to cut.
func TestPWI4GoneThenBack(t *testing.T) {
	b := start(t, sim.Default())
	b.run(30*time.Minute, nil)
	b.s.With(func(s *sim.Sim) { s.Down = true })
	b.run(5*time.Minute, nil)
	b.state(pwi4.M2, regulator.Lost)
	b.s.With(func(s *sim.Sim) { s.Down = false })
	b.s.Advance(time.Second, 0)
	b.r.Tick(context.Background(), b.now)
	b.power(pwi4.M2, 0)
	b.run(time.Minute, nil)
	b.state(pwi4.M2, regulator.Regulating)
}

func TestAnotherHandOnTheHeater(t *testing.T) {
	b := start(t, sim.Default())
	b.run(30*time.Minute, nil)
	b.s.With(func(s *sim.Sim) { s.Power[pwi4.M2] = 40 })
	b.run(5*time.Minute, nil)
	b.state(pwi4.M2, regulator.TakenOver)
	b.state(pwi4.M1, regulator.Regulating)
	b.power(pwi4.M2, 40)
	b.r.Resume()
	b.run(time.Minute, nil)
	b.state(pwi4.M2, regulator.Regulating)
}

func TestOrderNotFollowed(t *testing.T) {
	b := start(t, sim.Default())
	b.run(30*time.Minute, nil)
	b.s.With(func(s *sim.Sim) { s.Deaf = true; s.M2 -= 2 })
	b.run(10*time.Minute, nil)
	b.state(pwi4.M2, regulator.Refused)
	b.s.With(func(s *sim.Sim) { s.Deaf = false })
	b.run(time.Minute, nil)
	b.power(pwi4.M2, 0)
}

func TestDeadHeater(t *testing.T) {
	b := start(t, sim.Default())
	b.s.Dead[pwi4.M2] = true
	b.run(3*time.Hour, nil)
	b.state(pwi4.M2, regulator.NoEffect)
	b.power(pwi4.M2, 0)
	b.state(pwi4.M1, regulator.Regulating)
}

func TestStopAndSwitchOffCut(t *testing.T) {
	for _, off := range []func(*bench) error{
		func(b *bench) error { return b.r.Stop(context.Background()) },
		func(b *bench) error { return b.r.Apply(context.Background(), config.Default().Regulation) },
	} {
		b := start(t, sim.Default())
		b.run(30*time.Minute, nil)
		if err := off(b); err != nil {
			t.Fatal(err)
		}
		b.power(pwi4.M1, 0)
		b.power(pwi4.M2, 0)
	}
}

// Same thing through HTTP, with the real client.
func TestThroughHTTP(t *testing.T) {
	s := sim.New(sim.Default(), 10)
	srv := httptest.NewServer(s)
	defer srv.Close()
	set := config.Default().Regulation
	set.Active = true
	r := regulator.New(pwi4.New(srv.URL), set, t.Logf)
	for i := range 90 {
		s.Advance(10*time.Second, 0)
		r.Tick(context.Background(), time.Unix(int64(i*10), 0))
	}
	v := r.View()
	if !v.Connected || v.Mirrors[pwi4.M2].State != regulator.Regulating || s.Power[pwi4.M2] == 0 || *v.Mirrors[pwi4.M2].Power != s.Power[pwi4.M2] {
		t.Fatalf("%+v %v", v.Mirrors[pwi4.M2], s.Power)
	}
}

// Air falling as it did on the first evening: M1 must follow with the fans,
// which must not switch all the time.
func TestFansCoolM1(t *testing.T) {
	left := map[bool]float64{}
	for _, on := range []bool{false, true} {
		b := start(t, sim.Default())
		set := config.Default().Regulation
		set.Active, set.Fans.Enabled = true, on
		if err := b.r.Apply(context.Background(), set); err != nil {
			t.Fatal(err)
		}
		b.run(2*time.Hour, nil)
		b.air = -4
		b.run(2*time.Hour, nil)
		left[on] = b.s.M1 - b.s.Air
		if on != b.s.Fans {
			t.Errorf("fans allowed %v, running %v", on, b.s.Fans)
		}
		b.air = 0
		b.run(3*time.Hour, nil)
		if b.s.Fans || b.s.FanOrders > 2 {
			t.Errorf("fans allowed %v: running %v after %d orders", on, b.s.Fans, b.s.FanOrders)
		}
		t.Logf("fans %v: %.2f above the air, %d orders", on, left[on], b.s.FanOrders)
	}
	if left[true] > left[false]-0.4 {
		t.Errorf("fans bring little: %v", left)
	}
}

func TestFansLeftToAHandForAWhile(t *testing.T) {
	b := start(t, sim.Default())
	b.run(time.Hour, nil)
	b.s.With(func(s *sim.Sim) { s.Fans = true; s.M1 = s.Ambient + 0.2 })
	b.run(4*time.Minute, nil)
	if !b.s.Fans {
		t.Fatal("switched off at once")
	}
	if b.s.Power[pwi4.M1] != 0 {
		t.Error("heated while the fans run")
	}
	b.run(3*time.Minute, nil)
	if b.s.Fans {
		t.Fatal("still running below the wanted temperature")
	}
}

func TestFansStuck(t *testing.T) {
	b := start(t, sim.Default())
	b.run(time.Hour, nil)
	b.s.With(func(s *sim.Sim) { s.Deaf = true })
	b.air = -6
	b.run(80*time.Minute, nil)
	if !b.r.View().FansStuck {
		t.Fatal("nothing said about fans that do not start")
	}
}

// An evening replayed: the open air, and where the telescope started.
type evening struct {
	file                    string
	ambient, m1, m2, plate  float64
	starts, minutes, travel int // fans started and running, sixteenths of a degree M1 went up and down
	heatedEarly             bool
	lowest                  float64 // M1 above the ambient probe while the fans run
	late                    float64 // largest gap to the wanted temperature after the fourth hour
}

func (e *evening) run(t *testing.T, change func(*sim.Model)) {
	f, err := os.Open(filepath.Join("testdata", e.file))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	rows, err := csv.NewReader(f).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	air := make([]float64, 0, len(rows))
	for _, row := range rows[1:] {
		v, err := strconv.ParseFloat(row[1], 64)
		if err != nil {
			t.Fatal(err)
		}
		air = append(air, v)
	}
	m := sim.Default()
	change(&m)
	b := start(t, m)
	b.s.With(func(s *sim.Sim) {
		s.Air, s.Ambient, s.M1, s.Probe, s.M2, s.Plate = air[0], e.ambient, e.m1, e.m1, e.m2, e.plate
	})
	e.starts, e.minutes, e.travel, e.heatedEarly, e.lowest, e.late = 0, 0, 0, false, math.Inf(1), 0
	var before float64
	var running bool
	var stopped time.Time
	for i := range (len(air) - 1) * 5 {
		k, part := i/5, float64(i%5)/5
		b.s.With(func(s *sim.Sim) { s.Air = air[k] + (air[k+1]-air[k])*part })
		b.run(time.Minute, func() {
			if running && !b.s.Fans {
				stopped = b.now
			}
			running = b.s.Fans
			if b.s.Power[pwi4.M1] > 0 && (running || !stopped.IsZero() && b.now.Sub(stopped) < 5*time.Minute) {
				e.heatedEarly = true
			}
		})
		v := b.r.View()
		gap := *v.Mirrors[pwi4.M1].Temperature - *v.Ambient
		if i > 0 {
			e.travel += int(math.Abs(gap-before) * 16)
		}
		before = gap
		if running {
			e.minutes++
			e.lowest = min(e.lowest, gap)
		}
		if i > 240 {
			e.late = max(e.late, math.Abs(b.s.M1-b.s.Ambient-0.5))
		}
	}
	e.starts = (b.s.FanOrders + 1) / 2
	b.state(pwi4.M1, regulator.Regulating)
	b.state(pwi4.M2, regulator.Regulating)
}

// On 28 December 2026 the fans started eight times in two hours, because the
// probe of M1 falls as soon as they blow. One run must do, on this telescope
// and on others like it.
func TestFansRunOnce(t *testing.T) {
	for _, e := range []evening{
		{file: "evening-2026-12-28.csv", ambient: 15.25, m1: 16.3, m2: 15.1, plate: 17.1},
		{file: "evening-2026-12-26.csv", ambient: 9.25, m1: 10.55, m2: 9.9, plate: 8.8},
	} {
		for name, change := range map[string]func(*sim.Model){
			"fitted":         func(*sim.Model) {},
			"late air":       func(m *sim.Model) { m.AmbientAir[0] *= 0.6; m.AmbientAir[1] *= 0.6 },
			"quick air":      func(m *sim.Model) { m.AmbientAir[0] *= 1.5; m.AmbientAir[1] *= 1.5 },
			"weak fans":      func(m *sim.Model) { m.M1Air[1] *= 0.6 },
			"strong fans":    func(m *sim.Model) { m.M1Air[1] *= 1.6 },
			"faithful probe": func(m *sim.Model) { m.Probe = 0.8 },
			"fooled probe":   func(m *sim.Model) { m.Probe = 0.2 },
		} {
			t.Run(e.file+" "+name, func(t *testing.T) {
				e.run(t, change)
				t.Logf("EVENING %d starts, %d min, travel %d, lowest %+.2f, late %.2f", e.starts, e.minutes, e.travel, e.lowest, e.late)
				if e.starts != 1 || e.heatedEarly || e.lowest < -0.5 || e.late > 0.4 {
					t.Errorf("%+v", e)
				}
			})
		}
	}
}

// PWI4 restarted on the same evening: M2 went back to 0 % and stayed under the
// wanted temperature for half an hour.
func TestShortAbsenceKeepsThePower(t *testing.T) {
	for away, kept := range map[time.Duration]bool{4 * time.Minute: true, 20 * time.Minute: false} {
		b := start(t, sim.Default())
		b.run(3*time.Hour, nil)
		before := b.s.Power[pwi4.M2]
		b.s.With(func(s *sim.Sim) { s.Down = true })
		b.run(away, nil)
		b.state(pwi4.M2, regulator.Lost)
		b.s.With(func(s *sim.Sim) { s.Down = false })
		b.run(10*time.Second, nil)
		b.power(pwi4.M2, 0)
		b.run(40*time.Second, nil)
		if got := b.s.Power[pwi4.M2]; (got >= before-2 && got > 0) != kept {
			t.Errorf("away %s: %d %% before, %d %% after", away, before, got)
		}
	}
}

// Package sim is a PWI4 with a Delta-T and two mirrors that warm up and cool
// down. The heating figures were fitted on two weeks of real readings, those of
// the air and of the fans on the evenings of 26 and 28 December 2026.
package sim

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/getastrolabe/serein/internal/pwi4"
)

// Model holds the thermal figures, in degrees, percent and minutes. Of a pair,
// the second figure holds while the fans run.
type Model struct {
	M2Tau    float64      // time constant of M2
	M2Points [][2]float64 // power, settled temperature above the ambient probe

	// The air around the ambient probe follows the open air late, much later
	// when nothing moves it, and M1 warms it.
	AmbientAir [2]float64
	AmbientM1  float64
	Open       float64 // share of the open air in what reaches M1 and the backplate

	PlateAir           [2]float64
	PlateM1, PlateHeat float64
	M1Air              [2]float64
	M1Plate            float64
	M1Sky              float64 // cooling of M1 towards the sky, per minute

	Probe    float64    // share of the glass in what the probe of M1 reads in moving air
	ProbeLag [2]float64 // of the same probe
}

func Default() Model {
	return Model{
		M2Tau:      15,
		M2Points:   [][2]float64{{0, -1.2}, {9, 0.9}, {15, 4.9}, {30, 14.9}, {100, 60}},
		AmbientAir: [2]float64{0.013, 0.045}, AmbientM1: 0.045, Open: 0.2,
		PlateAir: [2]float64{0.051, 0.8}, PlateM1: 0.02, PlateHeat: 0.0035,
		M1Air: [2]float64{0.001, 0.036}, M1Plate: 0.0149, M1Sky: 0.0124,
		Probe: 0.49, ProbeLag: [2]float64{1.76, 0.64},
	}
}

func (m Model) m2Settled(p float64) float64 {
	for i := 1; i < len(m.M2Points); i++ {
		a, b := m.M2Points[i-1], m.M2Points[i]
		if p <= b[0] {
			return a[1] + (b[1]-a[1])*(p-a[0])/(b[0]-a[0])
		}
	}
	return m.M2Points[len(m.M2Points)-1][1]
}

// Sim answers like PWI4. The exported fields inject faults.
type Sim struct {
	mu    sync.Mutex
	model Model

	Air                    float64 // open air, which no probe reads
	Ambient, M1, M2, Plate float64
	Probe                  float64 // what the probe of M1 reads
	Power                  map[pwi4.Mirror]int
	Orders                 int
	Fans                   bool
	FanOrders              int

	Down         bool                 // PWI4 does not answer
	Disconnected bool                 // the Delta-T link is lost
	Deaf         bool                 // orders are accepted, nothing changes
	NoAmbient    bool                 // the ambient probe gives nothing
	Dead         map[pwi4.Mirror]bool // a heater that no longer heats
}

func New(m Model, air float64) *Sim {
	return &Sim{model: m, Air: air, Ambient: air, M1: air, M2: air - 1, Plate: air, Probe: air,
		Power: map[pwi4.Mirror]int{pwi4.M1: 0, pwi4.M2: 0}, Dead: map[pwi4.Mirror]bool{}}
}

// With runs f while nothing else touches the simulator.
func (s *Sim) With(f func(*Sim)) { s.mu.Lock(); defer s.mu.Unlock(); f(s) }

// Advance moves the time forward with the air drifting at the given rate, in
// degrees per hour.
func (s *Sim) Advance(d time.Duration, airPerHour float64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	const step = 0.05
	heat := func(m pwi4.Mirror) float64 {
		if s.Dead[m] {
			return 0
		}
		return float64(s.Power[m])
	}
	for left := d.Minutes(); left > 1e-9; left -= step {
		dt := math.Min(step, left)
		s.Air += airPerHour / 60 * dt
		m, f := s.model, 0
		if s.Fans {
			f = 1
		}
		near := m.Open*s.Air + (1-m.Open)*s.Ambient
		da := m.AmbientAir[f]*(s.Air-s.Ambient) + m.AmbientM1*(s.M1-s.Ambient)
		dp := m.PlateAir[f]*(near-s.Plate) + m.PlateM1*(s.M1-s.Plate) + m.PlateHeat*heat(pwi4.M1)
		d1 := m.M1Air[f]*(near-s.M1) + m.M1Plate*(s.Plate-s.M1) - m.M1Sky
		d2 := (s.Ambient + m.m2Settled(heat(pwi4.M2)) - s.M2) / m.M2Tau
		seen := s.M1
		if s.Fans { // the moving air cools the probe more than the glass
			seen = near + m.Probe*(s.M1-near)
		}
		s.Ambient += da * dt
		s.Plate += dp * dt
		s.M1 += d1 * dt
		s.M2 += d2 * dt
		s.Probe += (seen - s.Probe) * dt / m.ProbeLag[f]
	}
}

var errDown = errors.New("PWI4 does not answer")

// Status gives the readings with the sixteenth of a degree of the real probes.
func (s *Sim) Status(context.Context) (pwi4.Status, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.Down {
		return pwi4.Status{}, errDown
	}
	q := func(v float64) float64 { return math.Round(v*16) / 16 }
	st := pwi4.Status{Connected: !s.Disconnected, Ambient: q(s.Ambient), Backplate: q(s.Plate), Version: "simulated",
		Mirrors: map[pwi4.Mirror]float64{pwi4.M1: q(s.Probe), pwi4.M2: q(s.M2)}, Heaters: map[pwi4.Mirror]pwi4.Heater{}}
	fans := s.Fans
	st.Fans = &fans
	if s.NoAmbient {
		st.Ambient = math.NaN()
	}
	for m, p := range s.Power {
		st.Heaters[m] = pwi4.Heater{On: p > 0, Power: p}
	}
	return st, nil
}

// SetFans switches the fans of M1.
func (s *Sim) SetFans(_ context.Context, on bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.Down {
		return errDown
	}
	s.FanOrders++
	if !s.Deaf {
		s.Fans = on
	}
	return nil
}

func (s *Sim) SetPower(_ context.Context, m pwi4.Mirror, p int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.Down {
		return errDown
	}
	s.Orders++
	if !s.Deaf {
		s.Power[m] = p
	}
	return nil
}

// ServeHTTP answers /status and /heaters/set in the format of PWI4.
func (s *Sim) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/heaters/set" {
		p, err := strconv.Atoi(r.FormValue("power"))
		m := pwi4.Mirror(r.FormValue("role"))
		if err != nil || p < 0 || p > 100 || (m != pwi4.M1 && m != pwi4.M2) {
			http.Error(w, "bad role or power", http.StatusBadRequest)
			return
		}
		if err := s.SetPower(r.Context(), m, p); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
	} else if r.URL.Path == "/fans/on" || r.URL.Path == "/fans/off" {
		if err := s.SetFans(r.Context(), r.URL.Path == "/fans/on"); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
	} else if r.URL.Path != "/status" {
		http.NotFound(w, r)
		return
	}
	st, err := s.Status(r.Context())
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	fmt.Fprintf(w, "pwi4.version=%s\nheater.is_connected=%t\nheater.num_heaters=2\n", st.Version, st.Connected)
	fmt.Fprintf(w, "fan.is_connected=%t\nfan.num_fans=1\nfan.fan1.role=M1Fans\nfan.fan1.is_on=%t\n", st.Connected, *st.Fans)
	for i, h := range []struct {
		role string
		m    pwi4.Mirror
	}{{"M1Heater", pwi4.M1}, {"M2Heater", pwi4.M2}} {
		fmt.Fprintf(w, "heater.heater%d.role=%s\nheater.heater%d.is_on=%t\nheater.heater%d.power_pct=%d\n", i+1, h.role, i+1, st.Heaters[h.m].On, i+1, st.Heaters[h.m].Power)
	}
	for i, t := range []struct {
		role string
		v    float64
	}{{"Ambient", st.Ambient}, {"M1Mirror", st.Mirrors[pwi4.M1]}, {"M2Mirror", st.Mirrors[pwi4.M2]}, {"Backplate", st.Backplate}} {
		fmt.Fprintf(w, "temperature.sensor%d.role=%s\n", i+1, t.role)
		if !math.IsNaN(t.v) {
			fmt.Fprintf(w, "temperature.sensor%d.temperature_c=%g\n", i+1, t.v)
		}
	}
}

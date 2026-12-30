package regulator

import "math"

// MirrorSettings are the choices for one mirror. Temperatures are differences
// with the ambient air, in degrees Celsius.
type MirrorSettings struct {
	Enabled  bool    `json:"enabled"`
	Offset   float64 `json:"offset"`   // wanted above the air
	MaxPower int     `json:"maxPower"` // percent
	Kp       float64 `json:"kp"`       // percent per degree
	Ki       float64 `json:"ki"`       // percent per degree and minute
	Kd       float64 `json:"kd"`       // percent per degree per minute
	// Safeties, outside the PID: heating is off beyond these.
	CutAbove     float64 `json:"cutAbove"`     // mirror above the air
	CutBackplate float64 `json:"cutBackplate"` // backplate above the air, zero: not watched
}

// derivativeFilter smooths the sixteenth of a degree steps of the probes, in
// minutes.
const derivativeFilter = 2

// pid is a standard PID: the derivative is taken on the measurement and
// filtered, the output is limited, and the integral stops at the limits.
type pid struct {
	integral   float64
	filtered   float64
	derivative float64
	started    bool
}

func (p *pid) reset() { *p = pid{} }

func (p *pid) step(s MirrorSettings, minutes, measured float64) float64 {
	if !p.started {
		p.filtered, p.started = measured, true
	}
	if minutes > 0 {
		before := p.filtered
		p.filtered += (measured - p.filtered) * minutes / (derivativeFilter + minutes)
		p.derivative = (p.filtered - before) / minutes
	}
	e := s.Offset - measured
	limit := float64(s.MaxPower)
	pd := s.Kp*e - s.Kd*p.derivative
	next := p.integral + s.Ki*e*minutes
	if out := pd + next; (out < limit || e < 0) && (out > 0 || e > 0) {
		p.integral = next
	}
	p.integral = min(limit, max(0, p.integral))
	return min(limit, max(0, pd+p.integral))
}

func round(v float64) int { return int(math.Round(v)) }

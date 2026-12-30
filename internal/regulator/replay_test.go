package regulator_test

import (
	"encoding/csv"
	"math"
	"os"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/getastrolabe/serein/internal/pwi4"
	"github.com/getastrolabe/serein/internal/sim"
)

// Replays the air of a real log: SEREIN_REPLAY names a CSV file whose first
// columns are the minute (2006-01-02T15:04) and the ambient temperature.
func TestReplay(t *testing.T) {
	path := os.Getenv("SEREIN_REPLAY")
	if path == "" {
		t.Skip("SEREIN_REPLAY is not set")
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	rd := csv.NewReader(f)
	rd.FieldsPerRecord = -1
	rows, err := rd.ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	b := start(t, sim.Default())
	var last, began time.Time
	diff := map[pwi4.Mirror][]float64{}
	for _, row := range rows {
		at, err := time.Parse("2006-01-02T15:04", row[0])
		if err != nil {
			continue
		}
		air, err := strconv.ParseFloat(row[1], 64)
		if err != nil {
			continue
		}
		if at.Sub(last) > 10*time.Minute {
			b = start(t, sim.Default())
			b.s.With(func(s *sim.Sim) { s.Air, s.Ambient, s.M1, s.M2, s.Plate, s.Probe = air, air, air, air-1, air, air })
			began = at
		}
		last = at
		b.s.With(func(s *sim.Sim) { s.Air, s.Ambient = air, air })
		b.run(time.Minute, nil)
		if at.Sub(began) > 2*time.Hour {
			diff[pwi4.M1] = append(diff[pwi4.M1], b.s.M1-b.s.Ambient)
			diff[pwi4.M2] = append(diff[pwi4.M2], b.s.M2-b.s.Ambient)
		}
	}
	for _, m := range []pwi4.Mirror{pwi4.M1, pwi4.M2} {
		d := diff[m]
		slices.Sort(d)
		q := func(p float64) float64 { return math.Round(d[int(p*float64(len(d)-1))]*100) / 100 }
		t.Logf("RESULT %s minutes %d above the air: min %v, 5%% %v, median %v, 95%% %v, max %v", m, len(d), q(0), q(.05), q(.5), q(.95), q(1))
	}
}

package pwi4

import (
	"math"
	"os"
	"testing"
)

// The file is a real answer of PWI4 4.1.9 beta 25.
func TestParse(t *testing.T) {
	b, err := os.ReadFile("testdata/status.txt")
	if err != nil {
		t.Fatal(err)
	}
	st, err := Parse(string(b))
	if err != nil {
		t.Fatal(err)
	}
	if !st.Connected || len(st.Heaters) != 2 || !st.Heaters[M2].On || st.Heaters[M2].Power != 9 {
		t.Errorf("heaters: %+v", st)
	}
	if st.Fans == nil || !*st.Fans {
		t.Errorf("fans: %v", st.Fans)
	}
	for name, v := range map[string]float64{"air": st.Ambient, "backplate": st.Backplate, "m1": st.Mirrors[M1], "m2": st.Mirrors[M2]} {
		if math.IsNaN(v) {
			t.Errorf("%s is missing", name)
		}
	}
}

func TestParseRejects(t *testing.T) {
	if _, err := Parse("<html>"); err == nil {
		t.Error("a page is not a status")
	}
	st, err := Parse("pwi4.version=x\ntemperature.sensor0.role=Ambient\ntemperature.sensor0.temperature_c=-127")
	if err != nil || !math.IsNaN(st.Ambient) {
		t.Errorf("-127 is a broken probe: %v %v", st.Ambient, err)
	}
}

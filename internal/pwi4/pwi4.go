// Package pwi4 talks to the HTTP server of PWI4: temperatures and heaters only.
package pwi4

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Mirror names a heater the way /heaters/set does.
type Mirror string

const (
	M1 Mirror = "m1"
	M2 Mirror = "m2"
)

// Heater is what PWI4 says of one heater.
type Heater struct {
	On    bool
	Power int
}

// Status holds the readings. A temperature PWI4 does not give is NaN.
type Status struct {
	Connected bool
	Ambient   float64
	Backplate float64
	Mirrors   map[Mirror]float64
	Heaters   map[Mirror]Heater
	Fans      *bool // of the primary mirror, nil when PWI4 has none
	Version   string
}

// Client reaches one PWI4.
type Client struct {
	base string
	http *http.Client
}

func New(base string) *Client {
	return &Client{base: strings.TrimRight(base, "/"), http: &http.Client{Timeout: 3 * time.Second}}
}

func (c *Client) get(ctx context.Context, path string, q url.Values) (string, error) {
	u := c.base + path
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return "", err
	}
	res, err := c.http.Do(req)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	body, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if err != nil {
		return "", err
	}
	if res.StatusCode != http.StatusOK {
		return "", fmt.Errorf("PWI4 answered %d to %s: %s", res.StatusCode, path, strings.TrimSpace(string(body)))
	}
	return string(body), nil
}

// Status reads /status.
func (c *Client) Status(ctx context.Context) (Status, error) {
	body, err := c.get(ctx, "/status", nil)
	if err != nil {
		return Status{}, err
	}
	return Parse(body)
}

// SetPower asks for a heater power in percent.
func (c *Client) SetPower(ctx context.Context, m Mirror, percent int) error {
	_, err := c.get(ctx, "/heaters/set", url.Values{"role": {string(m)}, "power": {strconv.Itoa(percent)}})
	return err
}

// SetFans switches the fans of the primary mirror.
func (c *Client) SetFans(ctx context.Context, on bool) error {
	path := "/fans/off"
	if on {
		path = "/fans/on"
	}
	_, err := c.get(ctx, path, url.Values{"roles": {string(M1)}})
	return err
}

// Parse reads the key=value lines of /status.
func Parse(body string) (Status, error) {
	kv := map[string]string{}
	sc := bufio.NewScanner(strings.NewReader(body))
	for sc.Scan() {
		if k, v, ok := strings.Cut(sc.Text(), "="); ok {
			kv[strings.TrimSpace(k)] = strings.TrimSpace(v)
		}
	}
	if err := sc.Err(); err != nil {
		return Status{}, err
	}
	if kv["pwi4.version"] == "" {
		return Status{}, fmt.Errorf("the answer is not a PWI4 status")
	}
	st := Status{
		Connected: strings.EqualFold(kv["heater.is_connected"], "true"),
		Ambient:   math.NaN(), Backplate: math.NaN(),
		Mirrors: map[Mirror]float64{M1: math.NaN(), M2: math.NaN()},
		Heaters: map[Mirror]Heater{},
		Version: kv["pwi4.version"],
	}
	for k, role := range kv {
		switch {
		case strings.HasPrefix(k, "temperature.sensor") && strings.HasSuffix(k, ".role"):
			v := celsius(kv[strings.TrimSuffix(k, ".role")+".temperature_c"])
			switch role {
			case "Ambient":
				st.Ambient = v
			case "Backplate":
				st.Backplate = v
			case "M1Mirror":
				st.Mirrors[M1] = v
			case "M2Mirror":
				st.Mirrors[M2] = v
			}
		case strings.HasPrefix(k, "fan.fan") && strings.HasSuffix(k, ".role"):
			if role == "M1Fans" && strings.EqualFold(kv["fan.is_connected"], "true") {
				on := strings.EqualFold(kv[strings.TrimSuffix(k, ".role")+".is_on"], "true")
				st.Fans = &on
			}
		case strings.HasPrefix(k, "heater.heater") && strings.HasSuffix(k, ".role"):
			p := strings.TrimSuffix(k, ".role")
			pct, err := strconv.ParseFloat(kv[p+".power_pct"], 64)
			if err != nil {
				continue
			}
			h := Heater{On: strings.EqualFold(kv[p+".is_on"], "true"), Power: int(math.Round(pct))}
			switch role {
			case "M1Heater":
				st.Heaters[M1] = h
			case "M2Heater":
				st.Heaters[M2] = h
			}
		}
	}
	return st, nil
}

// celsius rejects what no telescope reads outdoors: a broken probe often
// answers an absurd value rather than none.
func celsius(s string) float64 {
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || v < -60 || v > 80 {
		return math.NaN()
	}
	return v
}
